---
name: taite-edgecase-triage
description: Handles taite-board live schedule edge cases end-to-end: inspects live GCS and raw X/TimeTree sources (including flyer images), applies an immediate optimistic-CAS GCS shot fix, implements a permanent Go/Web root-cause fix with regression tests, appends to the incident log with a 5-case escalation check, and ships via PR + release promotion.
---

# taite-edgecase-triage

`taite-board` で特定公演日の表示・時刻・特典・画像・特記事項にエッジケースを踏んだ際、本番の即時復旧（ショット修正）から原因コードの恒久修正・回帰テスト・記録・5 件蓄積エスカレーション判定までを一気通貫で実施する手順（`taite-board` リポジトリルートで実行する）。

---

## 実行手順（必ずこの順で進める）

### Step 1. 一次情報と本番データの突合（推測禁止）
1. **本番 GCS データの取得**:
   - `curl -s "https://storage.googleapis.com/taite-board-data/data/groups/<group>/schedule.json?t=$(date +%s)"` で対象日・対象 `session_id` の現状 JSON を確認する。
2. **一次ソースの実物取得**:
   - `source_refs` にある X URL（`https://api.fxtwitter.com/<user>/status/<id>`）と TimeTree（`https://lumitree.aooba.net/api/v1/calendars/<cal>/events` 各ページ）から原文を取得する。
   - **添付画像（フライヤー・タイテ画像）は必ずダウンロードして視覚確認する**: テキストに省略された `前物販`・`OPEN/START`・`終演後`・出演枠・条件差分が画像側にのみ書かれているケースが多いため。

### Step 2. 本番ショット修正（GCS CAS 更新）
原因解析を待つ間に本番が壊れたままにならないよう、まず確定済みの正しい値へ安全に上書きする。
1. 現行世代の取得:
   `gcloud storage objects describe gs://taite-board-data/data/groups/<group>/schedule.json --format="value(generation)"`
2. `/tmp/` 上で対象セッションのみ最小限にパッチし、`generated_at` を JST 現在時刻に更新する。
3. スキーマ検証を必ず通す:
   `go run ./cmd/taite validate --file /tmp/fixed_schedule.json`
4. Optimistic Lock（`--if-generation-match=<gen>`）と `Cache-Control: no-cache, max-age=0` でアップロードする:
   `gcloud storage cp --cache-control="no-cache, max-age=0" --if-generation-match=<gen> /tmp/fixed_schedule.json gs://taite-board-data/data/groups/<group>/schedule.json`
5. `curl -s "https://<group>.iorin.net/data/groups/<group>/schedule.json?t=verify"` で公開反映を確認する。

### Step 3. 原因特定と恒久修正＋徹底したゴールデン/エッジケーステスト（AI ダブルチェック）
1. 誤抽出・欠落を発生させた箇所を特定する:
   - テキスト抽出・セクション分割: `internal/resolve/` (`resolver.go`, `notes.go`, `multi.go`, `ticket.go`)
   - AI パース・キャッシュ: `internal/parser/` (`gemini.go`)
   - 統合・重複排除・永続化: `internal/schedule/` (`add.go`, `reconcile.go`, `visual_dedupe.go`), `internal/scrape/`, `internal/monitor/`
2. **「**無理なものは無理**」のフォールバック設計を優先する**:
   - ポストの形式は無限大であり、曖昧・非定型・情報欠落のある文面に対して過剰な正規表現で無理やり確定抽出すると別の正常ポストを破壊する。機械的ルールで安全に切り分けられないものは「パース不能・要 AI / 要人間確認 (`needsAI = true` / Pending / Overwrite 対応)」へ逃がす判定・ガードを設計すること。
3. 当該事象を修正すると同時に、**他パターン（対バンの `OPEN/START` 誤認や既存テスト仕様）を壊さないガード**を入れる。
4. **エッジケース対応時はテストを徹底的に作り込む**:
   - 再現ケース 1 件だけのテストで済ませず、正例（対象エッジケースのバリエーション）、負例・非回帰ガード（似た文字列で誤抽出してはならないパターン）、境界値（時刻・複数行・複数会場・空文字・装飾記号）、および `internal/resolve/testdata/cases/*.json` のゴールデンフィクスチャを網羅的に追加する。
3. **期待値 JSON フィクスチャのキャプチャ＋ダブルチェック**:
   - Step 2 でショット修正した本番 GCS セッションと元投稿から期待値の雛形を機械生成する:
     `go run ./cmd/taite capture-case --session <session_id> --group <group>`
   - 生成された `internal/resolve/testdata/cases/<session_id>.json`（`review_required: true`）を開き、**Step 1 で見た原文およびフライヤー画像と突き合わせて AI が期待値をダブルチェック**する（ショット修正漏れ・不要項目・`assert_empty_live_end` / `assert_empty_benefit_end` の要否を確認し、確定後 `review_required` を消す）。
   - `go test -v ./internal/resolve -run TestResolve_GoldenCases` と `./scripts/verify.sh`（Go テスト＋スクリプト＋Web テスト一式）を通過させる。

### Step 4. 対応ログへの追記と 5 件スタック判定
1. [note/18_edgecase_shot_fix_log.md](../../../note/18_edgecase_shot_fix_log.md) の一覧表および詳細ログに、事象・一次ソース URL・原因分類・ショット修正・恒久修正を追記し、未エスカレーション件数カウンタを `+1` する。
2. **5 件スタックエスカレーションチェック**:
   - カウンタが **5 件以上** に達した場合は、単なる個別パッチで終わらせず、ユーザーへ報告した上で **構造的な恒久対策**（例: 例外パターンの自動 Pending 退避ガード、Cloud Run AI パーサー二重確認強制、管理画面の事前警告表示など）を TODO（`todo/`）として起票する。

### Step 5. 出荷・本番昇格
1. `./scripts/ship.sh` で `main` へ PR 作成・検証・Squash マージ（Staging UI に変更がある場合は `stg-ribonclock.iorin.net` で確認）。
2. バックエンド（`monitor` / `timetree-sync` 等）を含む恒久修正を本番へ適用するため、`./scripts/promote.sh` で `main` -> `release` へ Merge PR を通す。
3. `kubectl get application taite-board -n argocd` と対象 Pod イメージ更新を確認する。
