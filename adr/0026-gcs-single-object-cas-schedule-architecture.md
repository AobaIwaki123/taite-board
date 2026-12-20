# ADR-0026: GCS 単一オブジェクト正本＋楽観的 CAS による予定データの安全な更新・配信構成の確定

## ステータス
Accepted

## 決定日
2026-12-20

## 対象コンポーネント
- `internal/gcs/cas.go`
- `internal/monitor/` (`server_helpers.go`, `server_intake.go`, `server_sessions.go`, `server_promotions.go`)
- `internal/reconcile/runner.go`
- `internal/timetreesync/sync.go`
- `internal/ticketdivesync/sync.go`
- `internal/xsync/xsync.go`
- `deploy/nginx.conf`
- GCS バケット `gs://taite-board-data`

## コンテキストと課題 (Context & Problem Statement)
Issue #220 起票時点（2026-11-26）では、以下の懸念が指摘されていた。

1. **並行更新時の上書き消失（Lost Update）**: 管理画面の登録・名寄せ処理が通常の `PutObject` でファイル全体を上書きしており、TimeTree / TicketDive 同期や別リクエストと衝突する可能性があった。
2. **複数配信先への順次書き込みによる不整合**: リボンクロック用に `schedule.json`・`mock_schedule.json`・`data/groups/ribonclock/schedule.json` へ順次書き込む構成だったため、途中失敗で配信先間に差分が生じる懸念があった。
3. **バックアップ・復元手段の未整備**: `gs://taite-board-data` で Object Versioning が無効であり、誤上書き時の即時ロールバック経路がなかった。

2026-12-20 時点で全更新経路・配信経路・実測サイズを棚卸しした結果、以下の事実を確認した。

### 全更新・配信経路の棚卸し結果（2026-12-20 実測）

| 経路 | 実装箇所 | 現在の排他・整合性機構 | 状態 |
| --- | --- | --- | --- |
| 管理画面 登録・パッチ | `internal/monitor/server_intake.go` -> `updateGroupSchedule` | グループ別 Mutex + `gcs.UpdateObjectWithGeneration` (5 回 CAS リトライ) + スキーマ検証 | CAS 適用済 |
| 管理画面 削除・画像削除 | `internal/monitor/server_sessions.go` -> `updateGroupSchedule` | グループ別 Mutex + `gcs.UpdateObjectWithGeneration` (5 回 CAS リトライ) | CAS 適用済 |
| 管理画面 広告 CRUD | `internal/monitor/server_promotions.go` | グループ別 Mutex + `gcs.UpdateObjectWithGeneration`（独立 `promotions.json`、#291） | CAS 適用済 |
| Reconcile CronJob | `internal/reconcile/runner.go` | `gcs.UpdateObjectWithGeneration` (5 回 CAS リトライ) | CAS 適用済 |
| TimeTree 同期 CronJob | `internal/timetreesync/sync.go` | `PutObjectIfGeneration` (CAS) | CAS 適用済 |
| TicketDive 同期 CronJob | `internal/ticketdivesync/sync.go` | `PutObjectIfGeneration` (CAS) | CAS 適用済 |
| X 同期 | `internal/xsync/xsync.go` | `PutObjectIfGeneration` (CAS) | CAS 適用済 |
| グループ登録辞書 | `internal/groups/registry.go` | `gcs.UpdateObjectWithGeneration` (CAS) | CAS 適用済 |
| 配信プロキシ | `deploy/nginx.conf` | `/schedule.json`, `/mock_schedule.json`, `/data/groups/ribonclock/schedule.json` の全 3 パスが単一 GCS オブジェクトへ直接プロキシ | 単一正本化済 |
| レガシー手動 CLI | `cmd/taite/gcs.go` (`taite gcs push`) | 20% 以上のセッション減少ガード（PR #292）。手動ショット修正時は `gcloud storage cp --if-generation-match` を運用規約化（`AGENTS.md` §15） | ガード済 |

### 実測データ規模・コスト（2026-12-20）
- 対象グループ数: 3 グループ（`ribonclock`, `dollykiss`, `level7`）
- 最大オブジェクトサイズ: `ribonclock/schedule.json` = **140.8 KiB（65 公演）**、`promotions.json` = **2.8 KiB（5 件）**
- 更新頻度: 日次 10〜30 回程度（CronJob 定期同期＋管理画面/Chrome 拡張からの取り込み）
- GCS 運用コスト: `asia-northeast1` Standard でストレージ・Class A/B 操作ともに実質 **¥0〜数円/月**

## 決定要因・評価軸 (Decision Drivers)
- **更新競合の確実な防止**: 並行実行時（CronJob vs 管理画面 vs Chrome 拡張）にサイレント上書きが発生しないこと。
- **表示レイテンシと可用性**: 公開画面はデータベースのコールドスタートやクエリ負荷を受けず、静的 JSON 配信の高速性を維持すること。
- **コストと運用シンプルさ**: 個人運用（GCP 月額予算枠内）で追加マネージド DB・同期パイプラインの保守コストを増やさないこと。
- **即時復旧可能性**: 誤った更新が入った際に任意の過去世代へ数秒でロールバックできること。

## 検討した選択肢 (Considered Options)

### 選択肢 1: GCS 単一オブジェクト正本＋楽観的 CAS（`IfGenerationMatch`）＋ Object Versioning（採用）
- **概要**: グループごとに `data/groups/<group>/schedule.json` と `promotions.json` を単一 GCS オブジェクトとして管理し、全自動書き込み経路で世代番号による条件付き更新（CAS）を徹底する。`gs://taite-board-data` に Object Versioning とライフサイクル保持（直近 20 世代 / 30 日）を有効化する。
- **メリット (Pros)**:
  - 既存の全 8 自動更新経路と単一オブジェクト Nginx プロキシがすでに稼働済みで、追加インフラ・移行リスクがゼロ。
  - 配信は静的 JSON 直接プロキシのため高速かつ障害点が極小。
  - ストレージ・API 費用は実質 ¥0/月（Object Versioning 20 世代分でも約 3 MB 未満）。
  - 誤更新時は `gcloud storage cp gs://taite-board-data/...#<old-generation> gs://taite-board-data/...` で即時ロールバック可能。
- **デメリット (Cons)**:
  - 1 グループあたり数千公演・高頻度同時書き込み（毎分 10 回超）になると、JSON 全体再書き込みの CAS リトライ衝突率が増える。
  - サーバー側での複合検索や部分フィールド更新クエリには向かない。

### 選択肢 2: Cloud Firestore を公演単位の正本とし、変更時に GCS JSON を再生成配信
- **概要**: 各公演（`Session`）を Firestore ドキュメントとして保存し、トランザクションで更新した後、Cloud Run / Worker で `schedule.json` を再生成して GCS へ配信する。
- **メリット (Pros)**:
  - 公演単位の行ロック・トランザクションにより、大規模同時編集時でも競合が起きにくい。
  - 公演横断の複雑なクエリや履歴監査テーブルを作りやすい。
- **デメリット (Cons)**:
  - Firestore -> GCS 間の配信パイプライン（イベント駆動または同期再生成）が新たな障害点・遅延要因になる。
  - Firestore の Read/Write 課金監視、ローカルテスト用エミュレータ、スキーマ変換層の保守負荷が増える。
  - 現行規模（3 グループ・140 KiB・日次数十回更新）に対して明確なオーバーエンジニアリングとなる。

## 決定事項 (Decision Outcome)
**選択肢 1（GCS 単一オブジェクト正本＋楽観的 CAS＋Object Versioning）を正式な恒久アーキテクチャとして採用する。**

- 公開配信は `deploy/nginx.conf` 経由の単一 GCS オブジェクト直結を維持し、広告データは #291 で分離した `promotions.json` へ独立させることで、複数コピー不整合と Git 二重正本を完全に解消した。
- `gs://taite-board-data` に Object Versioning および非現行バージョンの自動削除ライフサイクル（最新 20 世代超過または 30 日経過で削除）を有効化し、誤更新時の復元手順を整備した。
- 残存する補助経路（`internal/monitor/server_helpers.go` の `writeGroupSchedule` や `cmd/taite/groups.go` の新規初期化）は、必要時に read-modify-write 変換または `generation="0"` 作成専用 CAS へ統一する。

### 復元（ロールバック）手順
誤更新が発生した場合、以下のコマンドで世代一覧を確認し、直前の正常世代へ CAS 付きで復元する。

```bash
# 1. 過去世代の一覧確認
gcloud storage ls -a gs://taite-board-data/data/groups/ribonclock/schedule.json

# 2. 現行世代番号を確認して過去世代から復元
gcloud storage cp --if-generation-match=<CURRENT_GEN> --cache-control="no-cache, max-age=0" \
  "gs://taite-board-data/data/groups/ribonclock/schedule.json#<PREVIOUS_GEN>" \
  gs://taite-board-data/data/groups/ribonclock/schedule.json
```

### 再評価トリガー（Firestore 移行を再検討する条件）
以下のいずれかを超えた場合のみ、新規 ADR で Firestore 等のドキュメント DB 正本化を再評価する。
- 管理グループ数が 50 を超える、または 1 グループの `schedule.json` が 2 MiB（約 1,000 公演超）を超える場合。
- 同一グループに対する同時書き込み頻度が毎分 10 回を超え、CAS リトライ上限（5 回）失敗が定常化する場合。

## 影響とトレードオフ (Consequences)
### 正の影響 (Positive)
- 追加 DB コストゼロ・最小構成のまま、全自動更新経路の Lost Update 防止・単一正本配信・20 世代/30 日ロールバックをすべて達成できた。
- 既存の `schedule.json` スキーマ・フロントエンドオフラインキャッシュ（ADR-0008）との 100% 互換性を維持できた。

### 負の影響とリスク (Negative & Mitigations)
- **手動 CLI / ショット修正時の不注意な上書きリスク**: `AGENTS.md` §15 の `--if-generation-match` 規約、PR #292 の 20% 縮小防止ガード、および今回有効化した Object Versioning による即時復元で多層防御する。

## 参考資料 (Authoritative References)
- [Google Cloud Storage: Request preconditions (`ifGenerationMatch`)](https://cloud.google.com/storage/docs/request-preconditions)
- [Google Cloud Storage: Object Versioning](https://cloud.google.com/storage/docs/object-versioning)
- [Google Cloud Storage: Object Lifecycle Management](https://cloud.google.com/storage/docs/lifecycle)
- [Google Cloud Firestore: Pricing](https://cloud.google.com/firestore/pricing)
