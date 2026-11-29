# TODO-19: 軽量 release ブランチ運用と UI 専用 Staging (stg-ribonclock.iorin.net) 導入

- **ステータス**: 完了（UI 専用 Staging `stg-ribonclock.iorin.net`・`release` ブランチ・`promote.sh`・Staging `noindex` 実装済み）
- **優先度**: 高（本番安定リリース制御・公開後デプロイ分離）
- **目的**: サービス一般公開に伴い、試行錯誤中の UI 変更が即本番（`ribonclock.iorin.net` 等）へ波及するのを防ぎつつ、GCS・監視・定期バッチまで二重化する過剰な負債を避けた **UI 専用の軽量 Staging 環境** と **`release` ブランチベースの本番リリース運用** を確立する。

## 設計方針（最小構成・負荷ゼロ原則）

1. **GCS・バックエンドを分離しない割り切り**:
   - スケジュールへのショット運用修正（管理画面パッチや X 取り込み）を遅らせないため、Staging 専用の GCS バケット・`monitor` コンテナ・定期 `CronJob`（`timetree-sync` 等）は **作成しない**。
   - Staging 環境は **`web` コンテナ（Nginx ＋ 静的フロントエンドバンドル）のみ** で構成し、データ取得（`/schedule.json`・`/data/*`）は本番 GCS バケット（`taite-board-data`）を read-only 参照する（[deploy/nginx.conf](../deploy/nginx.conf) 既存構成を活用）。
   - 未公開変更の検証 URL が検索インデックスへ載らないよう、Staging では `X-Robots-Tag: noindex, nofollow` を付与する。
2. **UI 専用 Staging (`stg-ribonclock.iorin.net`)**:
   - 主に開発・検証対象となっているリボンクロックを基準に、Staging ドメインは `stg-ribonclock.iorin.net` の 1 ホストのみを用意する（グループ切替遷移やマルチドメイン重複の複雑さを持ち込まない）。
   - `main` ブランチへのマージをトリガーに UI イメージ（`:sha-<7>` 等）をビルドし、Staging 側の軽量 Kustomize オーバーレイ／ArgoCD アプリケーションへ自動反映する。
3. **`release` ブランチによる本番デプロイ制御**:
   - 本番用 ArgoCD アプリ（[k8s/argocd/application.yaml](../k8s/argocd/application.yaml)）の `spec.source.targetRevision` を `main` から `release` へ変更する。
   - [deploy.yml](../.github/workflows/deploy.yml) の SemVer タグ発行・本番イメージ（`:vX.Y.Z`）ビルドトリガーを `main` から `release` ブランチへ移す。
   - **バージョニング整合ルール**: [scripts/next-version.sh](../scripts/next-version.sh) は `git log BASE_TAG..HEAD --format=%s` のコミットメッセージから `feat:` / `feat!:` を自動判定して SemVer を算出するため、`main` から `release` への昇格 PR は Squash ではなく **Merge commit（`gh pr merge --merge`）** を厳守する（ヒューマンエラー防止用の昇格スクリプト整備も検討する）。

## 検討・実装項目

1. **Staging マニフェストとデプロイ基盤追加 (`k8s/`, `.github/workflows/`)**:
   - `web` コンテナのみの軽量 Staging マニフェスト（Deployment / Service / `stg-ribonclock.iorin.net` Ingress）と ArgoCD 設定を追加する。
   - Staging 用に Nginx の admin/sync バックエンド不在時の振る舞い確認（read-only 表示用途の徹底）と `X-Robots-Tag: noindex, nofollow` ヘッダ付与を確認する。
2. **Workflow / ブランチ / スクリプト切替**:
   - `main` 用 Staging CI/CD と `release` 用本番 CI/CD（[deploy.yml](../.github/workflows/deploy.yml)）を分離する。
   - GitHub 上で `release` ブランチを作成・保護し、ArgoCD `taite-board` の `targetRevision: release` を反映する。
   - `main` → `release` 昇格用の補助スクリプト（または運用手順）を追加し、Squash 禁止を保証する。

## 検証条件

- [ ] `main` への PR マージで `stg-ribonclock.iorin.net` のみが `:sha-<7>` で更新され、本番 `ribonclock.iorin.net` のイメージとタグが変化しないこと。
- [ ] `main` → `release` の Merge PR 後にのみ [deploy.yml](../.github/workflows/deploy.yml) が動き、SemVer タグ（`:vX.Y.Z`）発行と本番 Rollout 更新が行われること。
- [ ] `next-version.sh` が Merge PR 後の履歴から期待通りの `feat:` / `fix:` バンプを算出すること。
- [ ] `./scripts/verify.sh` が通過すること。
