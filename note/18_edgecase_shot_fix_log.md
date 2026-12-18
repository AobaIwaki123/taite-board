# エッジケース ショット修正・恒久対応ログ

本番運用中に取り込みパーサー・スケジュール生成の想定外フォーマット（エッジケース）を踏んだ際の本番ショット修正履歴と恒久対策を記録する。

## エスカレーションルール（5件スタック時）

- **トリガー条件**: 構造的見直し未実施のインシデントが **5 件** 蓄積した時点（`現在の未エスカレーション件数: 4 / 5`）で、個別の正規表現・ヒューリスティック追加をいったん止め、パイプライン全体の構造的恒久対応（例: AI パーサー強制検証ゲート、取込時サニティルールによる自動 Pending 退避、通知アラート強化等）の設計レビューと TODO 起票を実施する。
- **運用手順**: 毎回 [.agents/skills/taite-edgecase-triage/SKILL.md](../.agents/skills/taite-edgecase-triage/SKILL.md) に従って「生データ・画像確認 → GCS CAS ショット修正 → 恒久修正＋回帰テスト → 本ログ追記 → カウンタ確認」を一貫実行する。

## インシデント記録一覧

| # | 日付 | 対象グループ / Session ID | 発生事象（概要） | 原因分類 | ショット修正 | 恒久対応・回帰テスト | 状態 |
|---|---|---|---|---|---|---|---|
| 1 | 2026-11-30 | `ribonclock` / `20261206-1` (`神楽あゆ生誕祭`) | 前物販 `16:30〜17:30` が `live` に誤吸出しされ、`🎤開演：18:30〜`・`📸特典会：20:00〜`・前物販注記が欠落 | プレ物販行への `genericTimeRegex` フォールバック誤吸出し / 片側開放時刻・`🎤開演` 未対応 | GCS CAS で `live: 18:30〜`・`benefit: 終演後 20:00〜`・`special_notes` 補完（gen `1796025695068810` 基準で更新・`taite validate` 通過） | `internal/resolve/resolver.go`・`notes.go` 修正 + `TestResolve_Regression_1206PreMerchAndOpenStart` | 完了（PR 反映） |
| 2 | 2026-12-02 | `ribonclock` / `20261202-1` (`POLAROID - FREE -`) | TimeTree と X を併用登録した際、同一のタイムテーブル画像が TimeTree 版 (`attachments.timetreeapp.com`) と X 版 (`pbs.twimg.com`) で二重掲載 | `dHash` が斜めストライプ/細線テーブルの再圧縮で `ham=17` となり視覚重複判定漏れ（`MAE16=2.35`, `corr=0.987`）+ `dedupeImages` の `image_url`/メタデータ非追従・TimeTree `ライブ@` プレースホルダ判定漏れ | GCS CAS で重複 TimeTree 画像を除去し X 版フライヤー＋タイムテーブル 2 枚へ整理（gen `1796199276084508` 基準で更新・`taite validate` 通過） | `visual_dedupe.go` へ高相関 `Grid16` フォトメトリック一致判定・`image_url` 同期追加、`reconcile.go` / `timetreesync/sync.go` 修正＋回帰テスト一式 | 完了（PR 反映） |
| 3 | 2026-12-05 | `ribonclock` / `20261205-1` (`はなまるっ Vol.162～全組30分SP～`) | お礼+次回予告ポスト (`2128098420611248131`) で `20261205-1` が `POLAROID - FREE -`/`原宿RUIDO`/12/2集合写真で汚染され、当日投稿 (`2128987719636238345`) の登録が時刻重複 `422` で失敗し上書き不可 | 終演後お礼ポストの `次回のライブはこちら！` 以前から題名・会場を誤抽出＋`/api/intake/promote` と管理画面に既存枠の上書き置換モードがなく別会場・同一時刻登録が `validate` 重複エラー (`422`) | GCS CAS で `20261205-1` を `はなまるっ Vol.162` @ `浅草VAMPKIN`・撮可 `1曲目『歌は甘い砂糖菓子』`・画像 2 枚へ補正（gen `1796378545489476` 基準・`taite validate` 通過） | `resolver.go` `scopeToNextLiveSection` 追加＋`add.go`・`server.go`・`AdminView.tsx` へ `Overwrite`（上書き登録機能）実装＋回帰テスト・ゴールデンケース追加 | 完了（PR 反映） |
| 4 | 2026-12-18 | `ribonclock` / 8 公演一括（`20261219-1`〜`20270116-1`、誤重複 `20260116-1` 削除） | 年末年始 X 公式告知 8 件の一括取込時に、(1) 翌年 1 月日付 (`1/11`, `1/16`) の年ズレ誤登録 (`20260111-1`, `20260116-1`)、(2) `開場/開演` のみ先行告知のフィルタ除外、(3) 仮時刻 `10:00` 既存枠への確定時刻 `17:05` 投入時の別枠増殖 (`20261227-3`)、(4) 旧 X・TimeTree・TicketDive 画像との視覚重複（12/19, 12/23, 1/16）が発生 | 年またぎ日付推論の欠陥 / 前処理キーワードフィルタの先行告知除外 / 仮時刻→確定時刻更新時の同一イベント名寄せ漏れ / 手動パッチ時の画像重複保持 | GCS CAS で 8 公演すべてを最新公式告知へ反映・`20260116-1` 削除（gen `1797426610933412` 基準）、続いて 12/19・12/23・1/16 の重複画像を視覚確認のうえ除去（gen `1797599933609370` 基準・両回 `taite validate` 通過） | PR #299 (`#296`: 先行告知構造フィルタ)、PR #300 (`#295`: 年またぎ推論 + 追補テスト)、PR #301 (`#297`: 仮時刻→確定時刻名寄せ＋同会場名整合) | 完了（PR 反映） |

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

---

### #2: 2026-12-02 POLAROID - FREE - (`20261202-1`)

- **発生時刻 / 発見経緯**: 2026-12-02 ユーザー報告（「12.2の画像データのバグがある / TimeTree と X の link を投入した際の考慮漏れがありそう」）
- **一次ソース**:
  - X 投稿 1: `https://x.com/Ribbon_Clock/status/2124480514828415477`（フライヤー `HXuoS23agAArPHA.jpg` + タイムテーブル `HXuoSrhb0AAPe6Y.jpg`、`1448x2048`）
  - TimeTree: `https://timetr.ee/p/ribbon_clock/3072473058519965659`（フライヤー `0-1795004002673.jpg` `1359x1920` + タイムテーブル `0-1795510049855.jpg` `1358x1920`）
  - X 投稿 2（前日告知）: `https://x.com/ribbon_clock/status/2127689164066046033`（フライヤー `HYYP0AHakAA16Ul.jpg` + タイムテーブル `HYYPz_1bYAA9bh-.jpg`、`1448x2048`）
- **本番データ上の症状**:
  - `images` に `[HXuoS23agAArPHA (Xフライヤー), 0-1795510049855.jpg (TimeTreeタイテ), HYYPz_1bYAA9bh- (Xタイテ)]` が並び、同一タイムテーブル画像が 2 重に表示されていた。
- **原因**:
  1. TimeTree 再圧縮＋リサイズ（`1448x2048` -> `1358x1920`）されたタイムテーブル（白基調表＋斜めストライプ背景）は、`9x8 dHash` ハミング距離が `17` となり、従来上限（`12`）を超えて別画像と誤判定されていた（一方 `16x16` 輝度平均誤差 `MAE16` は `2.350`、最大セル差 `14.73`、Pearson 相関 `0.9872`、縦横比差 `0.0003`）。
  2. `dedupeImages`（[internal/schedule/reconcile.go](file:///Users/aobaiwaki/ai-workspace/space/taite-board/internal/schedule/reconcile.go)）が同一 `imageKey` の低画質側（`?name=small` 等）を高画質側へ置換した際に `image_url` や `timetable` メタデータを追従させておらず、`VisualDedupeSession` でも `images` 外や `dedupeImages` 後の `image_url` 整合に漏れがあった。
  3. TimeTree 単独仮タイトル形式（`ライブ@<会場>`）が `isPlaceholderTitle` に含まれず、後続の X 正式イベント名で自動上書きされない経路があった。
  4. `internal/timetreesync/sync.go` がイベント 1 件ごとに `VisualDedupeScheduleBytes` で全セッションを再スキャンしていた。
- **ショット修正内容**:
  - Live GCS `gs://taite-board-data/data/groups/ribonclock/schedule.json` を `--if-generation-match=1796199276084508` 付きで CAS 更新し、`20261202-1` の重複 `0-1795510049855.jpg` を除去して X 版 2 枚（`HXuoS23agAArPHA.jpg?name=large` + `HYYPz_1bYAA9bh-.jpg?name=large`）へ整理。
- **恒久対応内容**:
  - [internal/schedule/visual_dedupe.go](file:///Users/aobaiwaki/ai-workspace/space/taite-board/internal/schedule/visual_dedupe.go): `gridMetrics16` による高相関フォトメトリック一致判定（`dist<=28 && arDelta<=0.025 && mae<=4.0 && maxCell<=22.0 && corr>=0.96`）を追加し、斜めストライプ・表画像のリサイズ重複を確実に統合。`dedupeImagesWithReplacements` / `image_url` 同期および 1 枚整合時の高速スキップも実装。
  - [internal/schedule/reconcile.go](file:///Users/aobaiwaki/ai-workspace/space/taite-board/internal/schedule/reconcile.go): `imageKey` の `4096x4096` 対応、`dedupeImagesWithReplacements` によるメタデータ・`image_url` 引継ぎ、`isPlaceholderTitle` への `ライブ@` 追加。
  - [internal/timetreesync/sync.go](file:///Users/aobaiwaki/ai-workspace/space/taite-board/internal/timetreesync/sync.go): 対象セッション限定の `VisualDedupeSessionByIDBytes` へ変更。
  - テスト一式追加: `TestIsVisuallyDuplicate_DiagonalStripeTimetableResize`, `TestIsVisuallyDuplicate_PhotometricAgreementHighHamming1202`, `TestVisualDedupeSession_SyncsPrimaryURLOnVariantAndStaleTimeTree`, `TestApplyAddSession_TimeTreeAndXLinkMergesCleanly`, `TestServer_Promote_TimeTreeAndXLinksDeduplicateAcrossOrders`, ゴールデンフィクスチャ `20261202-1.json` / `20261202-1-followup-x2.json`。

---

### #3: 2026-12-05 はなまるっ Vol.162～全組30分SP～ (`20261205-1`)

- **発生時刻 / 発見経緯**: 2026-12-05 ユーザー報告（「`2128987719636238345` 登録処理でエラーがでて気がついたが、上書き登録機能が必要そう」）
- **一次ソース**:
  - 前回お礼＋次回予告ポスト（汚染源）: `https://x.com/ribbon_clock/status/2128098420611248131`
  - 当日告知ポスト: `https://x.com/Ribbon_Clock/status/2128987719636238345`（フライヤー `HYt6aY5aEAAloBC.jpg` + タイムテーブル `HYt6aY3bgAABXPU.jpg`）
  - TimeTree: `https://timetr.ee/p/ribbon_clock/3110953278780366755`
- **本番データ上の症状**:
  - `20261205-1` が前回公演の `POLAROID - FREE -` / `原宿RUIDO` / 12/2 写真のまま時刻だけ `14:35-15:05` で登録されており、正しい 12/5 告知（`はなまるっ Vol.162` @ `浅草VAMPKIN`）を登録しようとすると HTTP `422`（`live.start_time (14:35) overlaps with previous session 20261205-1 benefit.end_time (16:10)`）で弾かれていた。
- **原因**:
  1. `internal/resolve/resolver.go` が終演後お礼文＋`次回のライブはこちら！` を含む投稿で、区切り前の前回公演タイトル・会場名を優先取得していた。
  2. `internal/schedule/add.go`・`internal/monitor/server.go`・`apps/web/src/components/AdminView.tsx` に「既存セッションのタイトル・会場・画像・出典を丸ごと置き換える上書き登録（Overwrite）」手段がなく、別会場扱いの再登録は `validate` の時間重複チェック（`422`）に、対象明示マージは既存確定値保護に阻まれていた。
- **ショット修正内容**:
  - Live GCS `gs://taite-board-data/data/groups/ribonclock/schedule.json` を `--if-generation-match=1796378545489476` 付きで CAS 更新し、`20261205-1` を `はなまるっ Vol.162～全組30分SP～` @ `浅草VAMPKIN`・撮可 `1曲目『歌は甘い砂糖菓子』`・特典/チケット/X+TimeTree リンク・画像 2 枚へ補正。
- **恒久対応内容**:
  - [internal/resolve/resolver.go](file:///Users/aobaiwaki/ai-workspace/space/taite-board/internal/resolve/resolver.go): `scopeToNextLiveSection` を追加し、`次回のライブはこちら` 以降のブロックが日付・公演詳細を備える場合は後段のみを解析対象に限定。
  - [internal/schedule/add.go](file:///Users/aobaiwaki/ai-workspace/space/taite-board/internal/schedule/add.go)・[internal/monitor/server.go](file:///Users/aobaiwaki/ai-workspace/space/taite-board/internal/monitor/server.go)・[apps/web/src/components/AdminView.tsx](file:///Users/aobaiwaki/ai-workspace/space/taite-board/apps/web/src/components/AdminView.tsx): `Overwrite` フラグ・`buildSessionMap` 共通ヘルパ・`/api/intake/promote` `action="overwritten"`・管理画面の `422` 詳細自動展開＋上書き登録チェックボックスを実装。
  - テスト・ゴールデンケース追加: `TestApplyAddSession_OverwriteReplacesCorruptedSessionFieldsAndImages`, `TestServer_Promote_OverwriteResolvesConflictAndReplacesCorruptedSession`, [20261205-1.json](file:///Users/aobaiwaki/ai-workspace/space/taite-board/internal/resolve/testdata/cases/20261205-1.json), [20261205-recap-2128098420611248131.json](file:///Users/aobaiwaki/ai-workspace/space/taite-board/internal/resolve/testdata/cases/20261205-recap-2128098420611248131.json)。

---

### #4: 2026-12-18 年末年始 8 公演一括ショット反映および画像重複除去 (`20261219-1`〜`20270116-1`)

- **発生時刻 / 発見経緯**: 2026-12-18 ユーザーより `@Ribbon_Clock` 公式 X 告知 URL 8 件の一括反映依頼があり、`taite scrape --auto-upsert` のドライラン検証および本番反映後の画像目視確認にて複数のエッジケースを検知。
- **一次ソース**:
  - `20261219-1` (`ギガ盛りMAX LIVE - TWIN STAGE - DAY1`): `https://x.com/Ribbon_Clock/status/2133879965443608727`（画像 3 枚: フライヤー・タイムテーブル・衣装＆髪型チェンジ案内、全曲撮影可能）
  - `20261223-1` (`NEO IDOLEGION FREELIVE Vol.155 クリスマススペシャル`): `https://x.com/Ribbon_Clock/status/2133479816061948182`
  - `20261224-1` (`絵夢ころん生誕祭`): `https://x.com/Ribbon_Clock/status/2133849766031495498`（会場 `ANTHEM AKIBA`、開演 `18:30〜`、終演後特典会 `20:00〜`）
  - `20261225-1` (`Color Groove 〜X'mas Special Edition〜`): `https://x.com/Ribbon_Clock/status/2132762598839869584`
  - `20261226-1` (`KAWAII PARTY X'mas!!`): `https://x.com/Ribbon_Clock/status/2133864872014405798`
  - `20261227-1` (`IDOL PRIME -powered by gekimori- Vol.15`): `https://x.com/Ribbon_Clock/status/2132792787569459648`（出演 `17:05〜17:35`、特典会 `17:45〜18:45 並行A`）
  - `20270111-1` (`Girls Face in SUB`): `https://x.com/Ribbon_Clock/status/2133876216084267125`（会場 `SUB TOKYO`、成人式振袖参加）
  - `20270116-1` (`MARQUEE祭mini Vol.368`): `https://x.com/Ribbon_Clock/status/2128768775545831708`（お目当て特典・招待特典）
- **本番データ・パイプライン実行上の症状**:
  1. 12 月時点で `1/11(月祝)`・`1/16(土)` と記載されたポストが翌年（2027 年）ではなく同年（`2026-01-11`, `2026-01-16`）へ解決され、本番 GCS 上にも誤日付重複セッション `20260116-1` が残存していた。
  2. `開場 / 開演` のみ記載の先行告知ポスト（12/23, 12/26）が `taite scrape` の前処理キーワードフィルタで `SKIPPED` 扱いとなった。
  3. `20261227-1` に仮時刻 `10:00` が入っていた状態で確定時刻 `17:05〜17:35` の告知を流したところ、既存枠の更新ではなく別枠 `20261227-3` として重複生成された。
  4. 1 回目のショット反映時、既存画像を温存マージした結果、`20261219-1`（旧 X フライヤー＋TimeTree タイテの 2 枚重複）、`20261223-1`（TicketDive webp 重複）、`20270116-1`（主催 X・TimeTree の 2 枚重複）で同一画像が二重表示された。
- **ショット修正内容**:
  1. 1 回目 CAS 更新（`--if-generation-match=1797426610933412`）: 全 8 公演の時刻・会場・料金・特典・特記事項・`photo`・公式告知 URL・画像を反映し、誤日付重複 `20260116-1` を削除（66 -> 65 セッション、`taite validate` 通過）。
  2. 2 回目 CAS 更新（`--if-generation-match=1797599933609370`）: 全対象画像をダウンロードして目視確認のうえ、`20261219-1`（5 -> 3 枚、タイテ種別 `timetable` 設定）、`20261223-1`（2 -> 1 枚）、`20270116-1`（4 -> 2 枚）の重複画像を除去（`taite validate` 通過、`https://ribonclock.iorin.net/data/groups/ribonclock/schedule.json` 反映確認済み）。
- **恒久対応内容**:
  - PR #299（Issue #296）: `internal/filter/filter.go` に先行ライブ告知の構造判定を追加し、正例・負例テストを拡充。
  - PR #300（Issue #295）＋追補修正: `internal/resolve/resolver.go` に基準日と曜日整合を用いた年またぎ推論（`Y-1, Y, Y+1` スコアリング）を追加、`weekdayTailRegex` の事前コンパイル化と `ResolveMulti` 複数イベント年またぎ回帰テストを追加。
  - PR #301（Issue #297）: `internal/schedule/add.go`・`reconcile.go` にて `candidate` の時刻・チケット URL 受け渡し、仮時刻→確定時刻の厳格なアップグレード判定、および同一会場名時の `canonical_id` 差異吸収を実装。
  - なお、本件で未エスカレーション件数は `4 / 5`。次回インシデント発生時は 5 件到達のため、パイプライン全体の構造的見直しを起票する。
