# 運用・QA 統合エージェント (`ops-qa-agent`) 設計仕様書

本ドキュメントは、日次の運用観測・改善提案（Discord コミュニケーション）と、蓄積したコンテキストを用いた開発時 QA レビューを統合する運用エージェントの最小構成（Phase 1: Discord Webhook）および段階的拡張計画を定める。

---

## 1. 目的と設計原則

1. **システム通知ではなく会話として届く可視性**:
   - エラーコードやメトリクスの羅列ではなく、「観測した事実 -> 解釈 -> 次の提案」を自然なチームメイト調の日本語で毎朝 1 回 Discord へ届ける。
   - 1 日の話題は **最大 3 件** に絞り、異常や特筆事項がない日は無理に提案をひねり出さず 2〜3 行で終了する。
2. **見る対象を運用しながら育てる (`watchlist` 外部化)**:
   - 観察項目や既知ノイズをコードやプロンプトにハードコードせず、[`docs/ops-agent-watchlist.md`](ops-agent-watchlist.md) を毎回読み込む。人間が 1 行追記・削除するだけでエージェントの着眼点を即座に調整できる。
3. **運用の記憶を開発 QA へ還流させる 2 層記憶**:
   - 日次観測で見つかったプロダクト固有の前提・地雷・実装エージェントの癖を [`docs/ops-qa-memory.md`](ops-qa-memory.md) に構造化して蓄積し、将来の PR QA（`MODE=qa`）や設計レビューの入力として再利用する。
4. **日次ベースライン + 曜日別フォーカス**:
   - 毎日すべての領域を浅く総花的に見るのではなく、共通の軽量ヘルスチェックに加えて 1 日 1 テーマの深掘りローテーションを行う。

---

## 2. 曜日別フォーカスローテーション (JST)

| 曜日 | 深掘りテーマ | 主な観察対象 |
| --- | --- | --- |
| 月・木 | メトリクス・利用傾向・UX 改善 | 公開スケジュール鮮度、アクセス傾向（Phase 2 で Prometheus 連携）、導線改善アイデア |
| 火・金 | コード・実装の考慮漏れ監査 | 直近マージ PR の差分、エッジケース・テスト抜け・設計の歪み |
| 水 | 実装エージェント (`taite-implementer`) 改善 | `agent:generated` ラベル付き PR の成功率・失敗パターン・ハーネス改善案 |
| 土・日 | 週末ライブ前のデータ品質集中チェック | 当週末〜翌週の公演時刻、画像重複、仮時刻放置、特記・特典欠落 |

---

## 3. 段階導入ロードマップ

| Phase | 構成 | できること |
| --- | --- | --- |
| **Phase 1 (本 MVP)** | GitHub Actions (`ops-agent.yml`) + `scripts/ops-agent-daily.mjs` + Vertex AI (WIF) + Discord Webhook | 毎日 JST 09:00（および手動 `workflow_dispatch`）に公開 `/healthz`・全グループ `schedule.json`・直近 PR (`agent:generated`)・Open Issue を収集し、`watchlist.md` と `ops-qa-memory.md` を踏まえて会話調の朝会メッセージを Discord Webhook へ投稿する。 |
| **Phase 2 (完了)** | Prometheus 日次メトリクス連携（`taite metrics-export` CronJob -> `gs://taite-board-state/ops/metrics/latest.json`）+ 直近マージ PR 差分監査 + 14 日短期記憶 (`ops/history.json`) | ドメイン別アクセス数・ピーク RPS・4xx/5xx 推移・前日比/先週比トレンド・直近マージ PR のファイル差分と異常フラグを日次レポートと改善検討に組み込む。 |
| **Phase 3 (PR QA 稼働中)** | PR 自動 QA レビュー (`.github/workflows/qa-review.yml` + `scripts/qa-agent-review.mjs`) + 将来の双方向 Discord 連携 | PR 作成・更新時に `docs/ops-qa-memory.md`・`docs/ops-agent-watchlist.md`・`note/18_edgecase_shot_fix_log.md` を参照し、機械チェック（`DEBUG` 出力残存・Git 側 `schedule.json` 大規模変更・関数内 `regexp.MustCompile`）と Vertex AI によるプロダクト固有 QA コメントを冪等投稿する。 |

---

## 4. セキュリティ・コスト境界

- **読み取り専用・最小権限（＋上限付き Issue 起票・種別に応じたラベル振り分け）**: Phase 1 の日次運用エージェントは本番 GCS や本番コードへの直接書き込みを行わず、観測・要約・重複防止付き GitHub Issue 起票（1 日最大 2 件）・Discord Webhook 投稿を行う。
  - **コード修正系**（`fix(resolve|filter|schedule|syncapi|web|extension|monitor|scrape|parser|api|ui|cli|ci|ops-agent|qa):`、`feat(...):`、`ci:` 等）のみ `ops:auto` + `agent:implement` を付与し、`AGENT_GITHUB_TOKEN` 経由で `agent-dev.yml` を連鎖起動する。
  - **本番データ・インフラ・運用系**（`fix(data):`、`fix(ops):`、`past-year-*`、`dup-img-*`、`health-*` 等）およびスコープが曖昧な課題は `ops:auto` のみを付与し、`taite-implementer` が GCS 権限不足でローカル JSON を書き換えて暴走するのを防ぐ。
- **Webhook 保護**: `DISCORD_WEBHOOK_URL` は GitHub Actions Secrets で管理し、ログへ出力しない。
- **コスト抑制**: 1 日 1 回・軽量モデル（`gemini-3.5-flash`）での要約生成のため、月額コストは数十円〜数百円の範囲に収まる。
