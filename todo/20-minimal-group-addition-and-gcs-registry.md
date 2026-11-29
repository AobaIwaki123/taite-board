# TODO-20: 最小グループ追加・GCS 優先グループレジストリ統一と段階的自動化

- **ステータス**: MVP 完了（TimeTree ID/URL パーサー・GCS 優先読み込み統一・`taite add-group`/`sync-groups` 実装済み。Phase 2 GitHub Actions 自動化は任意・未着手）
- **優先度**: 高（運用拡張性・設定のオンライン化）
- **目的**: 新規アイドルグループの追加コスト（ファイル修正・TimeTree 初期設定）を最小入力（`id`・`name`・任意 `timetree` ID または URL）まで削ぎ落とし、グループ設定の正本を GCS へ寄せつつ、MVP ではローカル補助スクリプト＋スキルで簡潔に運用できるようにする。

## アーキテクチャ方針（段階的アプローチ）

### 前提原則
- **1 グループ ＝ 1 サブドメインの維持**: 同一グループを別ドメインとパスパラメータ（例: `/g/<id>`）で重複公開すると、`localStorage` の分断や `canonical` / OGP の不整合を生むため、パスパラメータ方式は採用せず既存の `<id>.iorin.net` サブドメイン方式を維持する。
- **Want 項目の徹底排除**: `short_name` / `aliases` / `theme` / `heroImage` / `x_account` などは追加時の必須入力から外し、スクリプト側で安全な初期値を補完する（`short_name = name`、`aliases = [id, name]`、`theme = { primary: "rose", accent: "sky" }` 等）。

### MVP スコープ（先行着手：GitHub Actions 連携は含めない）
1. **TimeTree ID / URL パーサー実装 ([internal/source/timetree/timetree.go](../internal/source/timetree/timetree.go))**:
   - カレンダー ID 単体（例: `ribbon_clock`）に加え、次の URL 形式からカレンダー ID を抽出する関数（例: `ParseCalendarID`）とユニットテストを追加する。
     - `https://timetreeapp.com/public_calendars/<id>`（配下の `/events/...` やクエリ付きも許容）
     - `https://timetr.ee/pc/<id>` / `https://timetr.ee/p/<id>/...`
     - `https://lumitree.aooba.net/api/v1/calendars/<id>/events`
2. **GCS ファーストの `data/groups.json` 読み込み統一**:
   - 現状ローカルファイル [data/groups.json](../data/groups.json) のみを読んでいる [cmd/timetree-sync/main.go](../cmd/timetree-sync/main.go)・[internal/scrape/runner.go](../internal/scrape/runner.go)・[internal/filter/filter.go](../internal/filter/filter.go)・[internal/monitor/server.go](../internal/monitor/server.go) について、**GCS（`taite-board-data/data/groups.json`）を優先読み込みし、未配置・ローカル実行時のみローカルファイルへフォールバック** するよう統一する。
   - [cmd/timetree-sync/main.go](../cmd/timetree-sync/main.go) や [internal/monitor/notify.go](../internal/monitor/notify.go) に残っている `ribonclock` / `dollykiss` の固定 `switch` 表示名も `groups.json` の `name` から動的解決する。
   - これにより、既存グループの TimeTree ID や表示名・X 設定変更は PR や再デプロイなしにオンライン側（GCS）で完結できる。
3. **最小入力のグループ追加コマンド＋スキル整備**:
   - `id`（DNS サブドメインに使える英小文字・数字・ハイフン）・`name`・任意 `timetree`（ID または URL）の **3 入力だけ** で、次の手順を一貫実行するコマンド（`cmd/taite` サブコマンドまたは `scripts/`）と [taite-tenant-scaffold](../../../.agents/skills/taite-tenant-scaffold/SKILL.md) の更新を行う。
     - [data/groups.json](../data/groups.json)（および可能なら GCS 上の `data/groups.json`）追記
     - [apps/web/src/config/group.ts](../apps/web/src/config/group.ts) / [docs/architecture.manifest.json](../docs/architecture.manifest.json) / [k8s/manifests/ingress.yaml](../k8s/manifests/ingress.yaml) 更新
     - 初期空スケジュール生成（`data/groups/<id>/schedule.json`・`apps/web/public/data/groups/<id>/schedule.json`）と `scripts/gen-d2.mjs --render` 実行
     - `timetree` 指定時はそのまま `timetreesync` による初回取得を実行（または `dry-run` 確認）
     - `./scripts/verify.sh` 通過を確認して PR 作成までを最短化。

### Phase 2 スコープ（余裕があれば後続で着手：GitHub Actions 自動化）
- 管理画面（`/admin`）に 3 入力フォームを設置し、既存の **`h.requireAdmin`** 認証配下（[internal/syncapi/handler.go](../internal/syncapi/handler.go#L140)）の `POST /api/admin/groups` から以下を実行する。
  1. サーバー側で `id` 検証・TimeTree ID/URL パース → GCS `data/groups.json` CAS 更新 → 空 `schedule.json` 作成 → TimeTree 指定時は即初回同期。
  2. K8s Secret（環境変数 `GITHUB_ACTIONS_DISPATCH_TOKEN`、`optional: true`、最小権限 `Actions: Read & write` の Fine-grained PAT）を用いて `.github/workflows/add-group.yml`（`workflow_dispatch`）を起動し、`verify.sh` 通過済み PR を自動起票する。

## 検証条件

- [ ] TimeTree カレンダー ID・各 URL 形式（`timetreeapp.com` / `timetr.ee` / `lumitree`）・不正入力に対するユニットテストが `go test -count=1 ./...` で通過すること。
- [ ] `timetree-sync`・`scrape`・`filter` が GCS 上の `data/groups.json` を優先読み込みし、未存在時はローカルファイルへフォールバックするテストが通ること。
- [ ] MVP 追加コマンド（最小 3 入力）実行後に [architecture.test.ts](../apps/web/src/config/architecture.test.ts) を含む `./scripts/verify.sh` が一発で通過すること。
