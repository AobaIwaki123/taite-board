# TODO-24: 定期実行スケジュール統一・GCS groups.json ドリフト解消・TimeTree 衝突解消導線

- **ステータス**: **完了（PR #263 にて実装・GCS 同期・K8s CronJob 化済み）**
- **優先度**: 高（本番自動同期が一部グループで空振り＋衝突滞留中）
- **実装内容**:
  1. `gs://taite-board-data/data/groups.json` を CAS 更新し `ribonclock.timetree_id = "ribbon_clock"` / `dollykiss.heroImage` を同期。加えて `groups.Load`（[internal/groups/registry.go](../internal/groups/registry.go)）で GCS 側の空欄メタデータをローカル設定から補完するドリフト防止を実装。
  2. `dollykiss` の 4 日付（`2026-12-20`, `12-29`, `12-30`, `2027-01-30`）衝突は、同日内に既に別の有効な `timetree_event` ID に紐付くセッションが存在する別予定（回し公演等の「ライブ予定」2枠目）がフォールバック曖昧判定に巻き込まれていたため、`IncomingTimeTreeEventID` + `ActiveTimeTreeEventIDs` による安全分離（[internal/schedule/add.go](../internal/schedule/add.go), [internal/timetreesync/sync.go](../internal/timetreesync/sync.go)）と未紐付 X/削除予定ガードを実装。また `cmd/timetree-sync` の Discord 通知へ保留件詳細（上限付き）を追加。
  3. [deploy/monitor.Dockerfile](../deploy/monitor.Dockerfile) に `/bin/reconcile` を同梱し、自宅 K8s 用の毎日 `04:00 JST` 名寄せ CronJob（[k8s/manifests/reconcile-cronjob.yaml](../k8s/manifests/reconcile-cronjob.yaml)）を追加。
- **発見事実（2026-12-05 実環境調査）**:
  1. **GCS `groups.json` の `ribonclock.timetree_id` 欠落（先祖返り）**:
     - リポジトリ内 [data/groups.json](../data/groups.json) には `"timetree_id": "ribbon_clock"` が定義されている一方、本番 GCS（`gs://taite-board-data/data/groups.json`）では `"timetree_id": ""` となっており、K8s `taite-timetree-sync` CronJob（`0 3,13 * * *`、所要約 `8s`）が **`dollykiss` しか同期せず `ribonclock` をスキップ** していた。
  2. **`dollykiss` で 4 件の TimeTree 衝突が毎回解消されず放置**:
     - `taite-timetree-sync` ログ上、`dollykiss` で `ambiguous sessions; specify target session`（`2026-12-20`, `2026-12-29`, `2026-12-30`, `2027-01-30`）が毎実行 4 件発生し、`written: false` のまま通知・Pending 化されずに再発し続けている。
  3. **`taite-reconcile` 定期実行の停止と基盤分散**:
     - Cloud Run Job `taite-reconcile` の最終実行が `2026-11-26 00:41 UTC` で止まっており、`cloudscheduler.googleapis.com` も無効のまま定期実行が存在しない。
     - 一方、自宅 K8s の `ribonclock` 関連 Pod 負荷は極めて軽量（常駐 `web+monitor` 合計 CPU `2m` / Memory `15Mi`、GCS `taite-board-data` `291 KB`・`taite-board-state` `92 KB`・AR `8.03 MB`）。

## 対応方針

1. **GCS `groups.json` 即時同期とドリフト防止**:
   - `go run ./cmd/taite sync-groups --id ribonclock --timetree ribbon_clock`（または CI/起動時確認）で GCS 側の `timetree_id` を同期し、`taite-timetree-sync` が `ribonclock` と `dollykiss` の両方を処理する状態にする。
2. **TimeTree 衝突（`ambiguous`）の解消＋アラート／Pending 連携**:
   - `dollykiss` の上記 4 件の曖昧セッション（または抽出元の 1部/2部・同日複数枠判定）を確認して解消するとともに、`timetreesync` で `conflicts` が発生した場合はサイレント終了せず Discord Webhook 警告（重複抑制付き）または管理画面の巡回候補へ載せる。
3. **定期バッチ実行の K8s 集約と頻度適正化**:
   - `taite-timetree-sync`（現在 1 日 2 回 `0 3,13 * * *`・実行時間 `8s`）の頻度は適切なので維持しつつ、未稼働の Cloud Run `taite-reconcile`（名寄せ＋`VisualDedupeScheduleBytes`）相当を自宅 K8s 側の低頻度 CronJob（例: 毎日 `04:00 JST` = `0 19 * * *`）として配置するか `timetree-sync` 完了後フックへ統合する。

## 検証条件

- [x] K8s `taite-timetree-sync` 実行ロジック・ユニットテストで `ribonclock` と `dollykiss` の双方が `processed > 0`・`conflicts: []` で完了できること（リリース後に実 Job 実行で確認）。
- [x] `taite-reconcile` 相当の定期実行（名寄せ・視覚画像重複排除）が K8s `CronJob/taite-reconcile` として配置され、`taite validate` 通過状態が保たれること。
