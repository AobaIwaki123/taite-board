# TODO-28: 新規グループ LEVEL7 (`level7`) 追加と TimeTree 独自表記・ticket 対応

- **ステータス**: **完了（TimeTree 独自表記パーサー・注意事項抑止・`buzz-ticket.com` 対応・`level7` テナント追加済み）**
- **優先度**: 中（実データの書式差分を事前吸収してからグループ登録を実施）
- **対象 TimeTree URL**: `https://timetreeapp.com/public_calendars/level7`

## 事前調査で判明したメタ情報（`lumitree` API 実測）

- **グループ ID**: `level7`（サブドメイン `level7.iorin.net`）
- **表示名**: `LEVEL7`
- **TimeTree ID**: `level7`（Calendar internal ID `163747`）
- **公式 X アカウント**: `LEVEL7_koshiki`（カレンダー `snsLinks.twitter` より確認）
- **カバー画像例**: `https://attachments.timetreeapp.com/public_calendar/6e78/2026-04-30/0-1777544341474.jpg`

## 事前実装・調整が必要なパーサー考慮漏れ（`level7` 実イベントより検知）

`lumitree` 経由で取得した直近イベント（`2026-12-05 GOTANDA G3`, `2026-12-06 生誕祭`, `2026-12-07 💫渋谷VIDENT`, `2026-12-11 ライブ予定【日暮里】`）には、既存の [timetreesync/extract.go](../internal/timetreesync/extract.go) で未対応の表記パターンが含まれている。グループ本登録前に以下を解消する。

1. **絵文字後置キーワード形式の抽出**:
   - `ライブ🎤14:50〜15:10` / `特典会📸15:20〜16:20(A)` のようにキーワードの後ろに `🎤`/`📸`/`🎁` が来る表記。
   - 現行 `extract.go` は行頭 `🎤` または `出演`/`出番`/`LIVE` 先頭のみを判定しているため **`ライブ🎤...` の出演時刻が欠落する**。`ライブ` 接頭辞＋絵文字後置の時刻・ブース・`指名入場特典🎁...`（＋次行 `さらに！...` 継続）・`※指定曲のみ写真・動画撮影可能📸` の抽出に対応する。
2. **イベントタイトルが `event.title` ではなく本文にある形式＋仮タイトル拡張**:
   - `level7` の TimeTree `event.title` は `"GOTANDA G3"` や `"💫渋谷VIDENT"`・`"ライブ予定【日暮里】"` と会場名になっており、イベント名（`POP IN FESTIVAL 2026` や `【イベント】\nアイドル道場 Vol. 74`）は `『...』` なしで `description` 内に記述されている。
   - [extract.go](../internal/timetreesync/extract.go) のイベント名抽出フォールバック（日付行の次行 / `【イベント】` 次行）と [reconcile.go](../internal/schedule/reconcile.go) `isPlaceholderTitle` の `ライブ予定` / 絵文字付き会場タイトル判定を拡張する。
3. **チケットサイト `buzz-ticket.com` 対応**:
   - `https://buzz-ticket.com/e/vderpzvrzq` が登場するため、[extract.go](../internal/timetreesync/extract.go) `ticketLink`・[resolver.go](../internal/resolve/resolver.go) `ticketURLRegex`・[add.go](../internal/schedule/add.go) `detectTicketPlatform` に追加する。
4. **主催者定型注意事項長文（`【注意事項とご協力のお願い】` 等）の特記事項抑止**:
   - 会場共通・汎用注意事項が長文で末尾に付くため、[notes.go](../internal/resolve/notes.go) で定型注意事項ブロックを検閲・省略し、公演固有情報（`OPEN/START`・`生誕祭では入場特典が使用不可` 等）のみ残るように調整する。

## 追加作業手順（改修後）

1. 上記パーサー・チケット・注意事項改修および `level7` 実イベントフィクスチャの単体テストを追加する。
2. [.agents/skills/taite-tenant-scaffold/SKILL.md](../.agents/skills/taite-tenant-scaffold/SKILL.md) に従い、`add-group` CLI で全設定一括登録・GCS 同期・初回 TimeTree 取得を実行する（テーマ色・ヒーロー画像は `LEVEL7` 用に調整）:
   - `go run ./cmd/taite add-group --id level7 --name "LEVEL7" --timetree "https://timetreeapp.com/public_calendars/level7" --gcs --sync`
3. `./scripts/verify.sh`、`go test -race -count=1 ./...`、`./scripts/ship.sh` および `./scripts/promote.sh` を通し、`level7.iorin.net` とポータル一覧（[PortalView.tsx](../apps/web/src/components/PortalView.tsx)）表示を確認する。
