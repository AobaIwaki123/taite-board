# Manifest V3 ブラウザ拡張 (`apps/extension/`) 設計仕様書

本ドキュメントは、[ADR-0025](../adr/0025-mv3-browser-extension-x-discovery.md) に基づき、X（旧 Twitter）の公式アカウント閲覧時に新着告知 URL を自動収集し、`taite-board` の既存インテークパイプラインへ送信する Chrome 拡張機能のアーキテクチャ・セキュリティ境界・実装契約を定める。

---

## 1. ディレクトリ構成とビルド方針

外部フレームワークやバンドラーへ依存しない純粋な Vanilla JS + Manifest V3 で構成し、`chrome://extensions` の「パッケージ化されていない拡張機能を読み込む」から直接ロード可能とする。

```text
apps/extension/
├── manifest.json          # MV3 マニフェスト（最小権限・CSP 明示）
├── background.js          # Service Worker（全 HTTP 通信・認証・状態永続化）
├── content.js             # X プロフィール画面用 untrusted センサー（DOM 抽出・デバウンス）
├── extractor.js           # URL・DOM 抽出および正規化の純粋関数（Node 単体テスト対象）
├── popup.html             # ログイン・設定・手動実行・履歴表示 UI
├── popup.js               # ポップアップ UI ロジック（Service Worker へのメッセージ送信のみ）
├── popup.css              # ポップアップスタイル
├── icons/                 # 16 / 48 / 128px PNG アイコン
└── extractor.test.mjs     # Node 標準テストランナー (`node --test`) による単体テスト
```

---

## 2. Manifest V3 権限・CSP 契約

不要な権限やワイルドカードホスト権限（`<all_urls>`, `https://*.iorin.net/*`）を禁止し、以下の最小セットに固定する。

| 項目 | 設定値 | 理由 |
| --- | --- | --- |
| `manifest_version` | `3` | Chrome 現行標準 |
| `permissions` | `["storage", "tabs"]` | 設定・既送信 ID 保持、および「全グループを開く」タブ操作のみ |
| `host_permissions` | `["https://ribonclock.iorin.net/*"]` | `groups.json`・`/api/sync/*`・`/api/admin/scrape/run` は単一管理ホストで完結する |
| `content_scripts.matches` | `["https://x.com/*"]` | X プロフィール画面の DOM 監視のみ |
| `content_security_policy.extension_pages` | `"script-src 'self'; object-src 'self'"` | インラインスクリプトおよびリモートコード実行の完全禁止 |

---

## 3. 信頼境界・トークン保管・ステートレス設計

### 3.1 コンポーネント間の責務と信頼境界

```mermaid
flowchart LR
  CS["content.js (Untrusted / x.com)"] -->|"sendMessage: status URLs"| SW["background.js (Trusted Service Worker)"]
  POP["popup.js (Trusted UI)"] -->|"sendMessage: login / manual-sync / open-all"| SW
  SW -->|"id_token (in-memory only)"| SS["chrome.storage.session (TRUSTED_CONTEXTS)"]
  SW -->|"refresh_token / sent_ids / history / settings"| SL["chrome.storage.local"]
  SW -->|"HTTPS POST (Bearer, credentials: omit)"| API["ribonclock.iorin.net/api/admin/scrape/run"]
```

1. **Content Script (`content.js`) は Untrusted とみなす**:
   - トークン・設定・外部 API へ直接アクセスさせない。
   - 責務は「対象プロフィール画面の DOM から本人投稿 URL を抽出し、ページ内デバウンス（1500ms）後に `chrome.runtime.sendMessage` で渡すこと」のみに限定する。
2. **Service Worker (`background.js`) の完全ステートレス化**:
   - MV3 の Service Worker は約 30 秒のアイドルで強制終了するため、グローバル変数や `setTimeout` に送信キュー・認証状態を持たない。
   - `chrome.runtime.onMessage`・`chrome.runtime.onInstalled` 等のイベントリスナーはすべてファイルトップレベルで同期登録する。
   - メッセージ受信時は必ず `sender.id === chrome.runtime.id` を検証し、受け取った URL 配列を `^https://x\.com/[A-Za-z0-9_]+/status/\d+$` で再検証する。
3. **トークン保管の階層分離**:
   - **`id_token`**（短命・約 1 時間）: ディスクへ書き込まれない **`chrome.storage.session`** に保管する。アクセスレベルはデフォルトの `TRUSTED_CONTEXTS` を維持し、Content Script からの読取を物理的に遮断する。
   - **`refresh_token`**（永続）: 再起動後のログイン維持のため `chrome.storage.local` に保管する（パスワード平文は一切保存しない）。
   - `POST /api/admin/scrape/run` が HTTP `401` を返した場合は、`refresh_token` で `POST /api/sync/refresh` を 1 回だけ実行し、新しい `id_token` を `chrome.storage.session` へ保存してリトライする。リフレッシュ失敗時は両ストレージからトークンを破棄し、ポップアップへ再ログイン要求を表示する。
4. **すべての外部通信は Service Worker 経由かつ `credentials: "omit"`**:
   - 拡張機能からの `fetch()` はすべて `background.js` に集約し、ブラウザ Cookie を送らず `Authorization: Bearer <id_token>` のみで認証する。

---

## 4. X プロフィール DOM 抽出ルールと誤爆防止ガード

ホームタイムラインや他人のリポスト元・引用元を誤って吸い上げる事故を防ぐため、DOM 抽出は以下の厳格条件を満たす要素のみを対象とする。

1. **対象ページの限定**:
   - 現在の `location.pathname` が登録済みグループの `x_account`（`https://ribonclock.iorin.net/data/groups.json` から取得・キャッシュ）に一致するプロフィールページ（`/<account>` または `/<account>/media`、大文字小文字無視）である場合のみ抽出を実行する。
   - ホーム（`/home`）、検索、他アカウントページでは自動送信を行わない。
2. **本人投稿のみの構造抽出（クラス名非依存）**:
   - `article` 要素内の `<time>` 要素を内包する親 `<a href="...">` のみを走査する。
   - `href` が `/<account>/status/<digits>` に一致し、かつ `<account>` が現在閲覧中の対象グループアカウントと大文字小文字無視で一致する場合のみ採用する（リポスト元アカウントの投稿や、本文内リンク・引用元リンクを構造的に除外）。
3. **URL 正規化と既送信スキップ**:
   - クエリパラメータ（`?s=20`, `?a=...`）や `/photo/1` を除去し、`https://x.com/<canonical_account>/status/<id>` へ正規化する。
   - `chrome.storage.local` にグループ別の既送信 Status ID リングバッファ（最新 200 件）を保持し、未送信の ID だけを API へ送信する。

---

## 5. バックエンド契約 (`internal/syncapi/handler.go`)

現行の `withCSRFSameOriginProtection` は、Cookie ベースのクロスサイト POST を防ぐために `Origin` ヘッダとリクエストホストの一致を強制している。Chrome 拡張の Service Worker は `Origin: chrome-extension://<extension-id>` を送信するため、CSRF 防御強度を落とさずに以下を追加する。

1. **環境変数 `ALLOWED_EXTENSION_ORIGINS` による明示ホワイトリスト**:
   - カンマ区切りで許可する拡張 Origin（例: `chrome-extension://<fixed-id>`）を指定可能にする（未設定時は拡張 Origin を一切許可しない、Fail-Closed 設計）。
   - `chrome-extension://*` のようなワイルドカード許可は行わない。
2. **許可するリクエスト条件**:
   - `Origin` が `ALLOWED_EXTENSION_ORIGINS` に完全一致すること。
   - かつ以下のいずれかを満たすこと：
     - `Authorization: Bearer <token>` ヘッダを持ち、Cookie 認証に依存しないリクエスト（`/api/admin/*` 等）。
     - 認証トークン取得エンドポイント（`POST /api/sync/login`, `POST /api/sync/refresh`）かつ `Cookie` ヘッダを含まないリクエスト。
3. **既存の Cookie ベース CSRF 防御の非回帰**:
   - 上記条件を満たさないクロスサイト POST（通常の Web サイトや未登録拡張からのリクエスト）は、従来どおり HTTP `403 Forbidden` で遮断する。

---

## 6. API リクエスト・レスポンス契約

### 6.1 グループ一覧取得
- `GET https://ribonclock.iorin.net/data/groups.json`
- 各グループの `id` と `x_account` を抽出し、`chrome.storage.local` に 1 時間キャッシュする。

### 6.2 新着 URL 一括投入（既存エンドポイント再利用）
- `POST https://ribonclock.iorin.net/api/admin/scrape/run`
- Headers:
  - `Content-Type: application/json`
  - `Authorization: Bearer <id_token>`
- Body:
  ```json
  {
    "group": "ribonclock",
    "urls": [
      "https://x.com/Ribbon_Clock/status/2133879965443608727"
    ],
    "auto_upsert": true
  }
  ```
- レスポンスの `auto_upserted_count`・`staged_count`・`skipped_count` をポップアップの履歴（直近 20 件）および拡張アイコンバッジへ反映する。

---

## 7. 実装フェーズと検証計画

| Phase | スコープ | 主な成果物・検証条件 |
| --- | --- | --- |
| **Phase 1: バックエンド拡張 Origin 対応** | `internal/syncapi/handler.go`, `handler_test.go`, `k8s/manifests/base/` | `ALLOWED_EXTENSION_ORIGINS` 実装。許可 Origin + Bearer / login 通過、未許可 Origin・Cookie 混入・別拡張 Origin の `403` 拒否テスト。`go test -race -count=1 ./internal/syncapi/...` および `./scripts/verify.sh` 通過。 |
| **Phase 2: 拡張機能本体と単体テスト** | `apps/extension/` | `manifest.json`, `extractor.js`, `content.js`, `background.js`, `popup.*` 実装。`extractor.test.mjs` で本人投稿抽出・リポスト除外・引用除外・URL 正規化・既送信差分を検証。 |
| **Phase 3: 実機ロード・E2E 検証** | ローカル Chrome + 本番 `ribonclock.iorin.net` | Unpacked 読み込み → 拡張 ID を `ALLOWED_EXTENSION_ORIGINS` へ登録 → 管理者ログイン → `@Ribbon_Clock` 閲覧で自動送信・既送信スキップ・リロード後再送信なしを確認。 |
