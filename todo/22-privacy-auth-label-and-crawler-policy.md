# TODO-22: 匿名アクセス集計のログイン状態区分追加とクローラー対処方針の整理

- **ステータス**: 未着手（2026-12-05 アクセスログ確認議論より起票）
- **優先度**: 低〜中（緊急変更不要・次の可観測性改善サイクルで対応）
- **背景**: 直近のアクセスログ集計において、1) 同一秒内に複数ドメインの `document` のみを取得するクローラー的アクセス、2) ご本人による未ログイン操作か第三者の閲覧かを切り分けたいニーズ、の 2 点が挙がった。

## 論点と設計方針

### 1. クローラーパターンへの対応（誤爆ブロック回避）
- `document` のみを複数サブドメインへアクセスする挙動は、悪性スクレイパーだけでなく **Googlebot（検索クロール）・SNS OGP フェッチャー（X / LINE / Discord）・外部監視** でも発生する。
- [deploy/nginx.conf](../deploy/nginx.conf) やアプリ側で「`document` 連続アクセス・Cookie なし」等を条件に一律ブロックすると、**Google インデックスやリンクプレビューを誤遮断するリスク** がある。
- **採用方針**: アプリ側（Nginx）ではブロックせず、前面の **Cloudflare 側**（Bot Fight Mode / Managed WAF Rules の Verified Bots 許可、および Web Analytics での実閲覧確認）で運用分離する。

### 2. Prometheus へのログイン有無区分（`auth` ラベル）追加
- 現在は [internal/syncapi/handler.go](../internal/syncapi/handler.go) が発行する HttpOnly セッション Cookie（`taite_session`、有効期限 30 日）がある。
- [deploy/nginx.conf](../deploy/nginx.conf) にて Cookie の「値そのもの・ユーザー識別子・UID」を一切記録せず、**有無のみの低カーディナリティ 2 値**（`auth` / `anon` 等）へ正規化する案を検討する。
  - 例: `map $cookie_taite_session $privacy_auth { default anon; ~.+ auth; }`
  - `privacy_json` へ `"auth":"$privacy_auth"` を追加し、[internal/monitor/collector.go](../internal/monitor/collector.go) の `ribonclock_http_requests_total`（および [scripts/prom-report.mjs](../scripts/prom-report.mjs)）で「ログインセッション保有操作」と「未ログイン閲覧・ボット」を切り分け集計できるようにする。
  - ※ 旧形式ログや移行期間の互換性のため、欠損時は `unknown`（または `anon`）として安全にフォールバックする。
  - ※ 偽造 Cookie 値では `auth` になり得る点・未ログイン端末でのご本人閲覧は `anon` に分類される前提をドキュメントに明記する。

### 3. プライバシーポリシー文言との整合確認
- 個人を特定する情報や Cookie 値自体は記録しないため新規の同意取得や大幅改定は不要だが、現行の [apps/web/public/privacy-policy.html](../apps/web/public/privacy-policy.html) 第 5 項は
  - 「アクセス日時、固定されたルート分類、HTTPステータスを含む短期の匿名ログを処理します」
  - 「IPアドレス、User-Agent、Referer、Cookie、リクエストURLやクエリ文字列は本サービスのアクセスログに記録しません」
  と厳格に限定列挙している。
- 実装とポリシー文言の透明性（Zero Telemetry の厳密一致）を保つため、機能導入時は「ドメイン種別およびログイン状態の有無区分（Cookie の値自体は非記録）」を 1 句追記して公開する（[docs/privacy-preserving-access-counting.md](../docs/privacy-preserving-access-counting.md) の「実装公開前のポリシー整合」原則に準拠）。

## 検証条件

- [ ] `auth` ラベル追加時に Nginx のログ出力に `taite_session` 生値や識別子が一切含まれず、`auth` / `anon`（および許容外値に対するデフォルト）のみが出力されるテストが [internal/monitor/collector_test.go](../internal/monitor/collector_test.go) に追加されること。
- [ ] [apps/web/public/privacy-policy.html](../apps/web/public/privacy-policy.html) 第 5 項および [docs/deployment.md](../docs/deployment.md) の `privacy_json` 例と実装が一致していること。
- [ ] `./scripts/verify.sh` および `go test -race -count=1 ./...` が通過すること。
