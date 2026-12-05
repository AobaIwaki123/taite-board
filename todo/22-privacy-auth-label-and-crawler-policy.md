# TODO-22: 匿名アクセス集計の急増検知維持とクローラー対処方針

- **ステータス**: 設計確定（`auth` ラベル追加・プライバシーポリシー改定は見送り）
- **優先度**: 低（現状維持・必要時のみ運用対応）
- **背景**: 2026-12-05 のアクセスログ確認において、1) クローラー的 `document` 連続取得への扱い、2) セッション有無の Prometheus 計測可否を検討した。Cookie 値非保存の `auth`/`anon` ラベルであっても現行 [apps/web/public/privacy-policy.html](../apps/web/public/privacy-policy.html) 第 5 項（「Cookie は記録しない」＋項目限定列挙）との文言整合が必要になるため、**ポリシー改定を要する追加計測は見送り、現状の匿名急増検知のみで運用する**方針とした。

## 確定方針

1. **アクセス負荷・急増検知（現行維持）**:
   - 現行の [deploy/nginx.conf](../deploy/nginx.conf)（`ts`, `domain`, `route`, `status`）および [scripts/prom-report.mjs](../scripts/prom-report.mjs) による `1h` / `24h` / `7d` 集計でトラフィック急増・`4xx`/`5xx`・Pod 負荷の監視を継続する。
   - キャッシュ込みの純粋な外部訪問者数を見たい場合は、アプリ側計測を追加せず Cloudflare ダッシュボードの Web Analytics / Traffic を参照する。
2. **クローラーパターンへの対応（アプリ側一律ブロック禁止）**:
   - 複数ドメインの `document` のみを連続取得するパターンは、検索エンジン（Googlebot）や SNS OGP フェッチャー（X / LINE / Discord）でも発生するため、Nginx 側で一律遮断は行わない。
   - 不要ボット・AI スクレイパー抑制が必要な場合は、Cloudflare 側の Bot Fight Mode / Managed WAF（Verified Bots 自動許可）および `robots.txt` で制御する。
