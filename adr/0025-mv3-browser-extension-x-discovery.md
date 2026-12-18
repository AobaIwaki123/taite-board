# ADR-0025: Manifest V3 ブラウザ拡張による X 新着告知 URL パッシブ収集アーキテクチャ

## ステータス

Accepted

## 決定日

2026-12-18

## 対象コンポーネント

- `apps/extension/`（新設: Manifest V3 Chrome 拡張機能）
- `internal/syncapi/handler.go`（拡張 Origin 許可・Bearer 認証 CSRF 境界）
- `internal/monitor/server_ops.go`（既存 `POST /api/admin/scrape/run` の再利用）
- `docs/extension-architecture.md`（詳細設計・セキュリティ仕様書）

---

## コンテキストと課題 (Context & Problem Statement)

taite-board では、TimeTree（`taite-timetree-sync`）および TicketDive（`taite-ticketdive-sync`）の定期自動同期が Kubernetes CronJob で稼働している。一方、直前のタイムテーブル画像・撮影可能曲・入場特典・衣装告知などの一次情報は各グループ公式 X アカウントにのみ投稿される。

単一 X ポストの本文・画像取得は `internal/source/x/x.go`（FxTwitter API + oEmbed / Syndication フォールバック）により課金ゼロ・ログイン不要で安定稼働しているが、「どの新着 Status ID が投稿されたかを発見する（Discovery）レイヤー」に関して以下の課題が発生していた。

1. **サーバー側ヘッドレス巡回（ADR-0018）の運用障壁**:
   - X は未ログイン状態でのタイムライン取得を制限しており、最新順取得にはセッション Cookie（`auth_token` / `ct0`）の注入が必要となる。
   - 2026 年時点では、検証用サブアカウントでのログイン時に生体・顔認証等の本人確認が要求されるケースがあり、サーバー側への Cookie 保持はプライバシーリスクおよび定期更新の保守負荷が高い。
2. **公式 X API v2 のコスト制約**:
   - `internal/scrape/source.go` に `XAPISource` を実装済みだが、タイムライン読取には有料プランまたは従量課金が必要であり、ゼロコスト運用方針と相反する。
3. **手動 URL コピペの運用負荷**:
   - 現状は人間が X から 1 件ずつ URL をコピーし、管理画面 `/admin` を開いて貼り付け・グループ選択・送信を繰り返す必要があり、年末年始など告知が集中する時期に作業負荷が高い。

---

## 決定要因・評価軸 (Decision Drivers)

1. **課金ゼロ・サーバー側 X 認証情報ゼロ (Zero API Cost & Zero Server-Side X Cookies)**:
   - X API 課金およびサーバー側への X セッション Cookie 保管を不要とすること。
2. **既存パイプラインの完全再利用 (Single Ingestion Pipeline)**:
   - 新規のパース・重複排除ロジックを拡張側へ持たせず、既存の `POST /api/admin/scrape/run`（FxTwitter 取得・前処理フィルタ・決定論的パース・Vision AI・視覚重複排除・GCS CAS 書き込み）へ URL リストを渡す責務に徹すること。
3. **Manifest V3 セキュリティ境界とステートレス設計**:
   - Chrome Developers 公式 Manifest V3 ガイドラインに従い、短命トークンのメモリ隔離、最小権限、Service Worker のステートレス実行、およびサーバー側での厳格な Origin 検証を両立すること。
4. **外部依存・ビルド負荷の極小化**:
   - 拡張機能本体はビルド工程や外部フレームワークに依存しない Vanilla JS + Manifest V3 で構成し、ローカル開発・更新を即座に行えること。

---

## 検討した選択肢 (Considered Options)

### 選択肢 1: 公式 X API v2 + Kubernetes CronJob（既存 `XAPISource` 利用）
- **概要**: `X_BEARER_TOKEN` を取得し、定期 CronJob から `GET /2/users/:id/tweets` をポーリングする。
- **メリット (Pros)**: 完全無人で安定稼働し、実装済みクライアントをそのまま使える。
- **デメリット (Cons)**: API 利用料金が発生する。

### 選択肢 2: 自宅 k8s Playwright クローラー再接続（ADR-0018 継続）
- **概要**: `crawler/index.mjs` にサブアカウントの `auth_token` / `ct0` を注入して 1 日 2〜3 回巡回する。
- **メリット (Pros)**: API 課金ゼロで完全無人巡回が可能。
- **デメリット (Cons)**: サブアカウント作成・ログイン時の顔認証要求やアカウントロックリスク、Cookie 失効時の手動更新、Chromium イメージ（約 300MB）の保守負荷が発生する。

### 選択肢 3: Manifest V3 ブラウザ拡張によるパッシブ URL 収集 + 既存 `/api/admin/scrape/run` 連携（採用案）
- **概要**: 普段すでにログインしている PC ブラウザ上で対象公式アカウントを閲覧した際、Manifest V3 拡張がプロフィール画面上の本人投稿 URL のみを抽出し、Service Worker 経由で `POST /api/admin/scrape/run` へ未送信分を自動（またはワンクリック）送信する。
- **メリット (Pros)**:
  - API 課金ゼロ、サーバー側 X Cookie ゼロ、顔認証・アカウントロックリスクが構造的に発生しない。
  - `groups.json` を動的取得するため、対象グループ追加時に拡張側の改修が不要。
  - 既存の `scrape` パイプラインと管理者認証（Identity Platform）をそのまま再利用できる。
- **デメリット (Cons)**:
  - 完全無人ではなく、ブラウザで対象ページを開くトリガー（またはポップアップの「全グループを一括で開く」操作）が必要。
  - バックエンドの CSRF ミドルウェアに、許可済み拡張 Origin かつ Bearer 認証リクエストを通す最小拡張が必要。

---

## 決定事項 (Decision Outcome)

選択肢 3（Manifest V3 ブラウザ拡張によるパッシブ URL 収集）を採用する。

- 拡張機能本体は `apps/extension/` にビルド不要の純粋 Manifest V3 として配置し、詳細仕様・セキュリティ境界・DOM 抽出ルールは [`docs/extension-architecture.md`](../docs/extension-architecture.md) を正本とする。
- なお、サーバー側の `XAPISource`（選択肢 1）は将来的に API 課金運用へ切り替えたくなった際の選択肢として引き続き保持し、ADR-0018 のサーバー側クローラー方針は本 ADR により実運用上の優先手段として置き換える（`crawler/index.mjs` は参照資産として維持）。

---

## 影響とトレードオフ (Consequences)

### 正の影響 (Positive)
1. **コピペ作業の解消**: 普段の X 閲覧または 1 クリックの全グループタブ巡回だけで新着告知が自動投入される。
2. **運用リスクの極小化**: サーバー側に X 認証情報やヘッドレスブラウザを持たないため、認証失効・IP ブロック・重いコンテナ保守から解放される。
3. **セキュリティ境界の維持**: `id_token` を `chrome.storage.session`（`TRUSTED_CONTEXTS` 限定）へ隔離し、サーバー側も `ALLOWED_EXTENSION_ORIGINS`＋Bearer 認証に限定することで既存の Cookie CSRF 防御を損なわない。

### 負の影響とリスク (Negative & Mitigations)
1. **X の DOM 構造変更リスク**:
   - *リスク*: X のフロントエンド改修により投稿リンクの DOM セレクタが変化する可能性がある。
   - *緩和策*: クラス名に依存せず、セマンティック要素（`article`, `time`, `a[href*="/status/"]`）のみで本人投稿を抽出する。
2. **完全リアルタイムではない点**:
   - *リスク*: ブラウザを開かない間は新着が取り込まれない。
   - *緩和策*: TimeTree / TicketDive の無人 CronJob 同期は継続稼働させ、X 一次情報のみをポップアップの「全グループを開く」ボタン等で 1 日 1〜2 回補完する運用とする。

---

## 参考文献・一次ソース

- [Chrome Developers: Extension Service Worker Lifecycle (Manifest V3)](https://developer.chrome.com/docs/extensions/develop/concepts/service-workers/lifecycle)
- [Chrome Developers: `chrome.storage` API (`storage.session` & `AccessLevel`)](https://developer.chrome.com/docs/extensions/reference/api/storage)
- [Chrome Developers: Cross-Origin Network Requests in Extensions](https://developer.chrome.com/docs/extensions/develop/concepts/network-requests)
- [Chrome Developers: Content Scripts & Security Boundaries](https://developer.chrome.com/docs/extensions/develop/concepts/content-scripts)
