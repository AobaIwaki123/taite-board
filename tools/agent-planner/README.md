# Personal Devin Agent Harness (`tools/agent-planner`)

Cloud Run Jobs (`taite-planner` / `taite-implementer`) で稼働する自律計画・実装エージェント本体のソースコードです。

## 主な安全装置・ハーネス設計 (#321)

1. **本番データ正本 (`schedule.json`) 編集ガード**: `write_file` / `edit_file` および PR 作成前 diff 監査で Git 側 `schedule.json` への意図しない大規模編集をブロックします（本番正本は GCS）。
2. **PR 作成前のハードゲート**:
   - `stop_reason != "completed"`（予算上限・ターン上限到達）時は壊れた PR を作らず Issue コメントへ途中経過を報告して終了します。
   - 追加行の `DEBUG` 出力残存（`fmt.Printf("DEBUG...")` / `console.log("DEBUG...")`）や保護対象データの大規模変更を自動ブロックします。
   - Push 前に `./scripts/verify.sh`（または `go test -race ./...`）を強制実行し、全通過時のみ PR を作成します。
3. **コスト精度・トークン圧縮**:
   - `usageMetadata.thoughts_token_count` を出力単価として予算計算・構造化ログ (`agent_run`) へ合算します。
   - 直近 4 ターンより前の大きなツール出力を自動圧縮し、後半ターンの入力トークン膨張 ($O(T^2)$) を抑制します。
   - 異常終了時も `finally` で `agent_run` 構造化ログを必ず出力します。

## テストとビルド・デプロイ

```bash
# ローカル単体テスト（標準ライブラリのみで実行可能）
python3 -m unittest discover -s tools/agent-planner -v

# Cloud Build でイメージをビルド＆Artifact Registry へプッシュ
gcloud builds submit tools/agent-planner \
  --project=aoba-personal-devin-202612 \
  --region=asia-northeast1 \
  --tag=asia-northeast1-docker.pkg.dev/aoba-personal-devin-202612/agent-planner/planner:latest
```
