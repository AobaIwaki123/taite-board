# TODO-26: バックエンド肥大化ファイル分割・CI キャッシュ警告解消・Worktree/TODO 衛生整理

- **ステータス**: 未着手（2026-12-05 セルフレビューで検知）
- **優先度**: 低〜中（コード可読性・メンテナンス性・リポジトリ衛生）
- **発見事実（2026-12-05 棚卸し）**:
  1. **主要ファイルの肥大化**:
     - [internal/monitor/server.go](../internal/monitor/server.go): `1,599` 行（Intake・Promote・Patch・Scrape・Reconcile・Sessions・Stats・Dashboard HTML が単一関数 `NewHandlerWithConfig` 内に集約）
     - [apps/web/src/components/AdminView.tsx](../apps/web/src/components/AdminView.tsx): `1,650` 行
     - [internal/schedule/reconcile.go](../internal/schedule/reconcile.go): `818` 行
  2. **GitHub Actions CI のキャッシュ警告**:
     - [.github/workflows/ci.yml](../.github/workflows/ci.yml) で `actions/setup-go@v5` が毎回 `Restore cache failed: Dependencies file is not found ... Supported file pattern: go.sum` の警告を出している（外部依存ゼロの Go 標準構成のため `go.sum` がなく、`cache-dependency-path: go.mod` または `cache: false` にすると警告が消える）。
  3. **完了済み Worktree と陳腐化 TODO の残存**:
     - `.worktrees/` 配下に 4 本（計約 `168 MB`: `fix/` `152M`, `feat/` `8.4M`, `docs/` `7.7M`）および親ワークスペース `.worktrees/taite-board-design` の計 5 つの古い Worktree が残存している。
     - [todo/README.md](README.md) において、既に実装済みの [TODO-02](02-deterministic-upsert-and-media-link-priority.md) や [TODO-03](03-arch-schema-and-tenant-verification.md) のステータスが「完了・残課題整理」へ更新されていない。
  4. **パーサー構造見直しの残カウント監視**:
     - [note/18_edgecase_shot_fix_log.md](../note/18_edgecase_shot_fix_log.md) の未エスカレーション件数が **`3 / 5`** に到達（残り 2 件で [TODO-21](21-dual-path-parser-and-ai-discretion.md) の二系統パース設計へ移行判定）。

## 対応方針

1. **段階的モジュール分割（挙動不変リファクタ）**:
   - `internal/monitor/server.go` をルート群ごと（`handlers_intake.go`, `handlers_admin.go`, `handlers_dashboard.go` 等）へ、`AdminView.tsx` をサブコンポーネント（`QueueItemCard.tsx`, `SessionManager.tsx` 等）へ段階分割する。
2. **CI 警告解消とリポジトリ掃除**:
   - `.github/workflows/ci.yml` の `setup-go` `cache-dependency-path: go.mod` 指定（または `cache: false`）で無駄なキャッシュ探索警告をなくす。
   - マージ済みブランチに対応する古い `.worktrees/` を `git worktree remove` で整理する。
   - `todo/02`・`todo/03` の実装済み項目を棚卸しし、`todo/README.md` のステータスを実態へ合わせる。

## 検証条件

- [ ] ファイル分割後も既存の `go test -race -count=1 ./...` および `./scripts/verify.sh` が全件変更なしで通過すること。
- [ ] GitHub Actions `CI` ログから `go.sum not found` 警告が解消していること。
