# TODO-18: ドメイン別アクセス負荷メトリクスの簡素化と AI ベース Prometheus 解析基盤

- **ステータス**: 完了（`domain` ラベル付与・旧ログ互換・`scripts/prom-report.mjs` 実装済み）
- **優先度**: 中（運用負荷把握・観測基盤スリム化）
- **目的**: 詳細なリソース・パス種別単位の監視（`dashboard.html` 閲覧含む）ではなく、「どのドメインが何回叩かれており、Pod・GCS・バックエンドにどれだけ負荷がかかっているか」を Prometheus へ集約し、AI が 1 コマンドで現状・スパイク・異常を解析できるようにする。

## 設計観点（実測に基づく整理）

1. **入口トラフィック量（Nginx → Prometheus）**:
   - 現行の [deploy/nginx.conf](../deploy/nginx.conf)（`privacy_json`）と [internal/monitor/collector.go](../internal/monitor/collector.go) は `route`（`document` / `schedule` / `asset` / `sync` / `admin` / `other`）と `status` のみを記録しており、`ribonclock.iorin.net` / `dollykiss.iorin.net` / `taite.iorin.net` のドメイン別集計ができない。
   - 生 IP・UA・生 URL を記録しないプライバシー方針は維持しつつ、`$host` を固定列挙値（例: `ribonclock` / `dollykiss` / `portal` / `other`）へ正規化した **`domain` ラベル** を付与し、カーディナリティ爆発を防ぎながらドメイン別の総リクエスト数・RPS・エラー件数を取得できるようにする。
2. **インフラ実負荷（既存 `kube-prometheus-stack` メトリクス活用）**:
   - `container_cpu_usage_seconds_total`、`container_memory_working_set_bytes`（特に 64Mi 上限の `monitor` コンテナ）、`container_network_transmit_bytes_total` はすでに Prometheus（`kube-prometheus-stack-prometheus.observability.svc:9090`）に収集されており、追加実装は不要。
3. **AI ベース解析用ワンコマンド集計ツール**:
   - Pod ログを直接読む前提の旧 [scripts/report_access_counts.py](../scripts/report_access_counts.py) を置き換える（または統合する）形で、Prometheus HTTP API から直近のドメイン別リクエスト数・ピーク RPS・4xx/5xx エラー数・Pod リソース使用量を JSON / Markdown サマリとして 1 コマンドで出力するスクリプトを整備する。

## 検討・実装項目

1. **`deploy/nginx.conf` と `internal/monitor/collector.go` への固定 `domain` ラベル追加**:
   - Nginx `map $host $privacy_domain` で既知ドメインと `other` に正規化し、`privacy_json` ログへ `"domain":"$privacy_domain"` を出力する。
   - `collector.go` の構造体・Prometheus 出力（`ribonclock_http_requests_total` または整理した負荷メトリクス）で `domain` を集計し、後方互換（旧形式ログ行は `domain="unknown"` 等で安全にパース）とユニットテストを追加する。
2. **AI 解析用 Prometheus 集計 CLI の追加 (`scripts/`)**:
   - `kube-prometheus-stack-prometheus.observability.svc:9090`（ポートフォワードまたは `kubectl exec` 経由）へクエリし、時間窓別（`1h` / `6h` / `24h` / `7d`）のドメイン別ヒット数、ステータス異常、Pod CPU/メモリ上限比を構造化出力するスクリプトを追加する。

## 検証条件

- [ ] Nginx ログパーサと `PrometheusMetrics()` のユニットテスト（`domain` ラベル付与・旧形式フォールバック含む）が `go test -count=1 ./...` で通過すること。
- [ ] `./scripts/verify.sh` が通過すること。
- [ ] クラスタの Prometheus からドメイン別の直近アクセス数および Pod 実負荷を 1 コマンドで取得し、AI 解析できること。
