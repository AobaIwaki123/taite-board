# 運用・QA 長期記憶ナレッジベース (Ops & QA Memory)

本ファイルは、日々の運用観測・本番ショット修正・PR 監査から蓄積した **taite-board 固有の運用前提・過去の地雷・QA チェック観点** を構造化して保持します。運用エージェントの日次判断および開発時の QA レビュー双方で参照されます。

---

## 1. スケジュールデータ・パーサー固有の QA 地雷

1. **年またぎ日付推論（11〜12 月投稿の 1〜3 月公演）**:
   - 年なしの `M/D` 表記を同年扱いすると過去日付セッション（例: `20260116-1`）が誤生成される。必ず基準日時と曜日整合を確認すること（PR #300, #307）。
2. **先行ライブ告知（`開場 / 開演` のみ）の前処理フィルタ除外**:
   - `出演` や `タイテ` を含まない先行告知をノイズ扱いすると会場・料金・特典・画像が取り込めない。`開場/開演` + `会場` + `チケット/特典` の構造判定とノイズ負例ガードの両立を維持すること（PR #299）。
3. **仮時刻（`start_time` のみ）から確定時刻へのアップグレード名寄せ**:
   - 既存枠の `end_time` / `benefit.start_time` が空の仮時刻に対して確定時刻が来た際、15 分ガードで別枠増殖しやすい。一方で同日 2 部制（`1部` vs `2部`）を誤マージしてはならない（PR #301）。
4. **同一会場の `canonical_id` 差異**:
   - `entities.json` 登録前の `venue:日本語名` と登録後の `venue:english-slug` が混在すると別会場誤認が起きる。`venue.name` 一致も考慮すること（PR #301）。
5. **クロスソース画像重複（X / TimeTree / TicketDive）**:
   - 再圧縮やリサイズで URL もバイト列も異なる同一フライヤー・タイテ画像が混入しやすい。`visual_dedupe.go` の知覚ハッシュ + フォトメトリック一致判定を維持すること（`note/18` #2, #4）。

---

## 2. インフラ・セキュリティ・運用前提

1. **本番正本は GCS (`gs://taite-board-data`)**:
   - ライブ予定は `data/groups/<group>/schedule.json`、広告・バナーは独立した `data/groups/<group>/promotions.json`（`/api/admin/promotions` から管理画面 CRUD）を正本とし、Git 側の `schedule.json` で丸ごと上書きしないこと。CAS（楽観的ロック）を徹底する（`AGENTS.md` セクション 15、#291）。
2. **本番 ArgoCD は `main` ブランチ直結（Trunk-Based CD）**:
   - `deploy.yml` のイメージビルド（SemVer タグ）と `k8s/argocd/application.yaml` のマニフェスト追従をともに `main` へ統一済み（旧 `release` ブランチ・`promote.sh` は廃止）。`main` へマージされたコード・マニフェストはそのまま本番へ自動同期される。
3. **Chrome 拡張の CSRF / Origin 境界**:
   - `ALLOWED_EXTENSION_ORIGINS` は Fail-Closed・完全一致のみ許可（ワイルドカード禁止）。Cookie 混入リクエストは常に `403` で遮断すること（PR #305）。
4. **MV3 拡張のステートレス性とメッセージ境界**:
   - 短命 `id_token` は `chrome.storage.session`（`TRUSTED_CONTEXTS` 限定）、`refresh_token` は `chrome.storage.local` に分離。長時間処理（自動スクロール等）は `sendResponse` を開けっ放しにせず即時完了または `chrome.scripting.executeScript` で直接実行する（PR #304, #313, #314）。

---

## 3. 自律実装エージェント (`taite-implementer`) の傾向と QA 重点ポイント

- **得意**: 単一パッケージ完結・入出力明確なタスク（PR #299, #300, #305 は高品質で一発通過）。
- **注意すべき癖（PR レビュー時の必須チェック）**:
  1. デバッグ出力（`fmt.Printf("DEBUG: ...")` 等）の残存（PR #301 で発生）。
  2. 既存テストの前提を読まずに変更し、非回帰テストを壊すケース（PR #301）。
  3. 関数内での `regexp.MustCompile` 毎回実行や、Issue に記載された関連ファイル（例: `multi.go`）の確認漏れ（PR #300）。
