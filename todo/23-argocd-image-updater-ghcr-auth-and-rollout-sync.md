# TODO-23: ArgoCD Image Updater の GHCR 認証エラー復旧と自動ロールアウト同期

- **ステータス**: **完了（2026-12-05 復旧・`v1.32.0` / `stg-20261205024808` 稼働確認済み）**
- **解決内容**:
  - `argocd/ghcr-secret`（作成日 2026-11-02）の PAT 失効により、2026-12-02 13:51Z 以降 `ghcr.io/token` が `HTTP 403 denied: denied` を返していたことを特定。
  - パッケージ `taite-board` / `taite-board-monitor` はパブリック公開（匿名トークン取得 HTTP 200）であるため、`k8s-cluster` PR #44 にて `argocd-image-updater` Helm values から期限切れのグローバル `credentials: secret:argocd/ghcr-secret#creds` 指定を除去し、コントローラを再起動して自動更新を復旧。
  - `argocd-image-updater` ステータスが `ReconcileSucceeded` (`errors=0`, `images_updated=3`) に戻り、`taite-board`（`v1.32.0`）、`taite-timetree-sync`（`v1.32.0`）、`taite-board-staging`（`stg-20261205024808`）が稼働したことを確認。
- **優先度**: 最高（新機能のクラスタ反映が停止中）
- **現象（実測事実）**:
  - GitHub Actions（`Deploy ribonclock` / `Preview` / `Staging`）は最新イメージ（例: `v1.32.0`、`stg-*`）を GHCR に Push しているが、`argocd-image-updater-controller` のログで全 3 イメージのタグ取得が `401/denied` で失敗している。
  - ログ抜粋（2026-12-05T03:06:55Z）:
    - `Could not get tags from registry: Get "https://ghcr.io/v2/aobaiwaki123/taite-board/tags/list": denied: denied`
    - `Could not get tags from registry: Get "https://ghcr.io/v2/aobaiwaki123/taite-board-monitor/tags/list": denied: denied`
  - 結果として、本番 Pod（`ribonclock-785d9f6587-b94f6`）および `taite-timetree-sync` CronJob が `v1.31.1`、Staging Pod が `stg-20261202084344` のまま更新されず、PR #255・#257（上書き登録機能・タイムテーブル重複排除強化等）がクラスタ上に未反映となっている。

## 対応方針

1. **原因特定（GHCR パッケージ公開設定 / Image Updater Pull Secret）**:
   - `ghcr.io/aobaiwaki123/taite-board` および `taite-board-monitor` の Package Visibility（Public か Private か）と、`argocd` 名前空間上の GHCR 認証 Secret（期限切れ PAT 等）を確認する。
2. **恒久修復**:
   - Public 運用であれば Image Updater が匿名プル／トークン不要で動作するか確認し、Private またはレート・リスト API 上トークン必須であれば有効な `read:packages` 権限 Secret を `argocd-image-updater.argoproj.io/*.pull-secret`（またはクラスタ側レジストリ設定）へ再設定する。
   - あわせて GitOps 検証ルール（リリース後に `kubectl get pod` の稼働イメージタグまで確認する手順）を点検する。

## 検証条件

- [x] `kubectl logs -n argocd deployment/argocd-image-updater-controller` から `denied: denied` が消え、`images_updated` または最新 SemVer (`v1.32.0` 以降) / `stg-*` への追従が確認できること。
- [x] `ribonclock` 本番 Pod・`taite-timetree-sync` CronJob・`ribonclock-staging` Pod がそれぞれ最新のリリースイメージ／ステージングイメージで `Running` になっていること。
