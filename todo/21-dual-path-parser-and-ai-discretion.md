# TODO-21: 雑なフロー（仮抽出）＋ 正確なフロー（厳格確定・AI 裁量拡大）の二系統パースアーキテクチャ

- **ステータス**: 未着手（12/6 事例と設計議論により起票）
- **優先度**: 中〜高（5 件蓄積エスカレーション時の構造的恒久対応候補）
- **背景**: 現行の [internal/resolve/resolver.go](../internal/resolve/resolver.go)（L460-L468）は `LiveStartRaw == "" || LiveEndRaw == ""` の場合のみ `needsAI = true` とするため、`genericTimeRegex` 等のフォールバック推測でたまたま 2 時刻が埋まると **画像を読める Gemini Vision AI が呼ばれず、さらに [internal/scrape/runner.go](../internal/scrape/runner.go) の `AutoUpsert` で即本番確定してしまう**。

## 設計方針（2 系統＋正確優先アービトレーション）

1. **雑なフロー（Heuristic / Fast Draft）**:
   - 明示ラベルなしの時刻範囲推測・曖昧表現・片側解放表現などは「低信頼の仮値」として抽出し、**これだけで主要項目が埋まった場合は `needsAI` を閉じず、自動確定（`AutoUpsert`）も抑止する**（`Pending` 保留または AI 再検証へ回す）。
   - **「**無理なものは無理**」の明示的諦め基準**: 特典告知・挨拶文・非定型自由記述など、決定論的パターンで曖昧さなく切り出せない文面は無理に regex へ押し込まず、空のまま `needsAI = true` / Pending へ逃がして手動レビュー・Overwrite または Vision AI に委ねる。
2. **正確なフロー（Strict Rules ＋ Multimodal Vision AI）**:
   - 高信頼の明示ラベル一致（`confidence >= 0.9` 等）のみで主要項目が揃った定番対バン投稿は `$0` で即時確定する。
   - 判断基準が不明瞭・非定型フォーマット・画像ありの場合は、テキストとフライヤー画像の両方を参照できる Gemini Vision AI に裁量を持たせて解析する。
3. **採用ルール（Exact Wins）**:
   - 厳格確定値または AI 解析結果（正確なフロー）が存在する項目では **無条件に正確なフロー側を採用** し、雑なフローの結果で上書き・ショートサーキットさせない。

## 検証条件

- [ ] 雑フォールバック（`genericTimeRegex` 等）のみにヒットしかつ添付画像がある場合、`needsAI = true` が維持され `AutoUpsert` で無検証本番反映されないユニットテストが通過すること。
- [ ] 明示ラベル完全一致時は AI 呼び出しなし（`$0`）のまま従来通り通過し、ゴールデンテスト（`TestResolve_GoldenCases`）が全件通過すること。
