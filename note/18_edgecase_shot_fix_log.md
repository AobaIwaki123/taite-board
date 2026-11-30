# エッジケース ショット修正・恒久対応ログ

本番運用中に取り込みパーサー・スケジュール生成の想定外フォーマット（エッジケース）を踏んだ際の本番ショット修正履歴と恒久対策を記録する。

## エスカレーションルール（5件スタック時）

- **トリガー条件**: 構造的見直し未実施のインシデントが **5 件** 蓄積した時点（`現在の未エスカレーション件数: 1 / 5`）で、個別の正規表現・ヒューリスティック追加をいったん止め、パイプライン全体の構造的恒久対応（例: AI パーサー強制検証ゲート、取込時サニティルールによる自動 Pending 退避、通知アラート強化等）の設計レビューと TODO 起票を実施する。
- **運用手順**: 毎回 [.agents/skills/taite-edgecase-triage/SKILL.md](../../../.agents/skills/taite-edgecase-triage/SKILL.md) に従って「生データ・画像確認 → GCS CAS ショット修正 → 恒久修正＋回帰テスト → 本ログ追記 → カウンタ確認」を一貫実行する。

## インシデント記録一覧

| # | 日付 | 対象グループ / Session ID | 発生事象（概要） | 原因分類 | ショット修正 | 恒久対応・回帰テスト | 状態 |
|---|---|---|---|---|---|---|---|
| 1 | 2026-11-30 | `ribonclock` / `20261206-1` (`神楽あゆ生誕祭`) | 前物販 `16:30〜17:30` が `live` に誤吸出しされ、`🎤開演：18:30〜`・`📸特典会：20:00〜`・前物販注記が欠落 | プレ物販行への `genericTimeRegex` フォールバック誤吸出し / 片側開放時刻・`🎤開演` 未対応 | GCS CAS で `live: 18:30〜`・`benefit: 終演後 20:00〜`・`special_notes` 補完（gen `1796025695068810` 基準で更新・`taite validate` 通過） | `internal/resolve/resolver.go`・`notes.go` 修正 + `TestResolve_Regression_1206PreMerchAndOpenStart` | 完了（PR 反映） |

---

## 詳細ログ

### #1: 2026-12-06 神楽あゆ生誕祭 (`20261206-1`)

- **発生時刻 / 発見経緯**: 2026-11-30 ユーザー報告（「12.6 のライブでエッジケースを踏んだ」）
- **一次ソース**:
  - X 投稿: `https://x.com/ribbon_clock/status/2127311671094091937`
  - 添付画像: `HYWxYyPaEAA9s2H.jpg`（全体告知）・`HYWxYyLbEAAJo0r.jpg`（タイムスケジュール詳細：`前物販 16:30〜17:30 入場無料!!`、`OPEN 18:00`、`START 18:30`、`特典会 終演後20:00〜`、`あゆ: 21:00以降列途切れ次第終了 / あゆ以外: 21:00まで`）
  - TimeTree: `https://timetr.ee/p/ribbon_clock/3072473384341888478`（終日予定のみ）
- **本番データ上の症状**:
  - `live`: `{ start_time: "16:30", end_time: "17:30" }`（本来は前物販の時間）
  - `benefit`: `{ type: "並行", start_time: "--:--", end_time: "" }`
  - `special_notes`: `"あゆ以外のメンバーの特典会は、21:00までとなります。"` のみで、前物販時間帯・OPEN 時刻・1D・発売開始日時が欠落
- **原因**:
  1. `📸前物販（あゆのみ）：16:30〜17:30` はキーワードと `:` の間に `（あゆのみ）` があるため `benefitTimeRegex` に引っかからず、`🎤開演：18:30〜` も `liveTimeRegex`・`liveStartOnlyRegex` の対象外だった結果、フォールバックの `genericTimeRegex` が本文最初の時刻範囲 `16:30〜17:30` を `live` として誤取得していた。
  2. `📸特典会：20:00〜`（終了時刻なし）用の抽出正規表現がなかった。
  3. [internal/resolve/notes.go](file:///Users/aobaiwaki/ai-workspace/space/taite-board/internal/resolve/notes.go) が `📸` で始まる行をすべてメタデータ行として除外していたため、`前物販（あゆのみ）：16:30〜17:30` が `special_notes` からも落ちていた。
- **ショット修正内容**:
  - Live GCS `gs://taite-board-data/data/groups/ribonclock/schedule.json` を `--if-generation-match=1796025695068810` 付きで CAS 更新し、`live` (`18:30〜`)・`benefit` (`終演後 20:00〜`)・`special_notes`（前物販・OPEN・特典会終了差分・+1D・発売時刻）へ補正。
- **恒久対応内容**:
  - [internal/resolve/resolver.go](file:///Users/aobaiwaki/ai-workspace/space/taite-board/internal/resolve/resolver.go): `genericTimeRegex` フォールバックから `前物販|物販|特典会|販売開始|発売開始|チケ発|OPEN|開場|受付` 行を除外。`🎤` 付きの `開演`/`START` 抽出（対バンの単なる `OPEN/START` 誤認は引き続きガード）と、前物販以外の開放型 `特典会：HH:MM〜`（括弧注記付き対応）を追加。
  - [internal/resolve/notes.go](file:///Users/aobaiwaki/ai-workspace/space/taite-board/internal/resolve/notes.go): `前物販` を含む行は `📸` 接頭辞であってもスキップせず `special_notes` へ保持。
  - [internal/resolve/multi_test.go](file:///Users/aobaiwaki/ai-workspace/space/taite-board/internal/resolve/multi_test.go): 実投稿テキストをそのまま用いた `TestResolve_Regression_1206PreMerchAndOpenStart` を追加。
