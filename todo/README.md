# taite-board 改善タスク一覧 (todo/)

本ディレクトリは、別セッションや並列 Worktree から過去の会話コンテキストなしで独立して調査・実装できるよう、現状の課題・再現箇所・設計方針・検証条件を自己完結した形でまとめたタスク仕様書を管理します。

## タスク一覧と並列着手の可否

| ID | ドキュメント | 概要 | 他セッションでの並列着手 | 主な変更対象 |
| --- | --- | --- | --- | --- |
| **01** | [`01-calendar-view-selection-and-today.md`](01-calendar-view-selection-and-today.md) | カレンダー選択時の白縁取り・拡大廃止と「今日」の日付表示追加 | **完了（選択枠・拡大廃止、当日アンダーライン強調実装済み）** | `apps/web/src/components/CalendarView.tsx` |
| **02** | [`02-deterministic-upsert-and-media-link-priority.md`](02-deterministic-upsert-and-media-link-priority.md) | 新規/既存更新トグル廃止に向けた決定論的 Upsert 統合、画像 ID 重複排除、代表リンク優先順位付け | **完了（決定論的 Upsert・メディア重複排除・出典優先度実装済み）** | `internal/schedule/`, `internal/resolve/`, `internal/monitor/server.go`, `internal/reconcile/` |
| **03** | [`03-arch-schema-and-tenant-verification.md`](03-arch-schema-and-tenant-verification.md) | システム構成・テナント分離レベルの JSON スキーマ化、設定ドリフト検証スクリプト整備、既知ズレ修正 | **完了（schema/architecture + system-graph 検証統合済み）** | `schema/`, `scripts/`, `docs/architecture.md`, `apps/web/src/config/group.ts`, `k8s/manifests/` |
| **04** | [`04-mobile-admin-ui-redesign.md`](04-mobile-admin-ui-redesign.md) | 管理画面（`/admin`）の `apps/web/` デザインシステム統合、情報削減、モバイル縦積み最適化 | **完了（UI/UX刷新・`/admin`統合済み）** | `apps/web/`, `deploy/nginx.conf` |
| **05** | [`05-timetree-automatic-intake.md`](05-timetree-automatic-intake.md) | lumitree による公開カレンダーの定期取得と、確定済み情報を保護した自動同期 | **実装済み（本番稼働中）** | `internal/source/timetree/`, `internal/timetreesync/`, 定期実行基盤 |
| **06** | [`06-ticket-price-extraction.md`](06-ticket-price-extraction.md) | チケット料金（`ticket.prices`）の抽出・保持パイプライン整備と家計簿連携改善 | **完了（全抽出・補完・編集経路統合済み）** | `internal/resolve/`, `internal/parser/`, `internal/schedule/`, `internal/monitor/`, `AdminView.tsx` |
| **07** | [`07-expense-memo-drink-input-and-privacy-notice.md`](07-expense-memo-drink-input-and-privacy-notice.md) | 家計簿ドリンク代の任意金額入力対応とプライバシー非共有の注意書き明記 | **完了（任意入力＋注意書き反映済み）** | `apps/web/src/utils/expense.ts`, `ExpenseMemoCard.tsx`, `SyncAccountModal.tsx` |
| **08** | [`08-google-calendar-export.md`](08-google-calendar-export.md) | 公演詳細からの Google カレンダー登録導線（時間・会場・URL 出力）追加 | **完了（CockpitView 導線追加済み）** | `apps/web/src/utils/calendar.ts`, `CockpitView.tsx` |
| **09** | [`09-special-notes-visibility.md`](09-special-notes-visibility.md) | 特記事項（`special_notes`）の表示欠落解消と視認性強化 | **完了（Cockpit/List 表示強化済み）** | `apps/web/src/components/CockpitView.tsx`, `ListView.tsx` |
| **10** | [`10-timetree-x-image-dedupe.md`](10-timetree-x-image-dedupe.md) | TimeTree 既存予定への X 追加時における画像重複とソース優先順位の解消 | **完了（単一セッション走査化・`/patch` 適用・X 優先保持）** | `internal/schedule/visual_dedupe.go`, `internal/monitor/server.go`, `internal/reconcile/` |
| **11** | [`11-admin-auth-rbac-hardening.md`](11-admin-auth-rbac-hardening.md) | 管理者権限（RBAC）・認証境界・入力防御のハードニング（`:8082` 露出・`Secure` Cookie・CSRF・`fixture_path`・`AdminAuthGate` 統一） | **完了（RBAC統一・CSRF・Secure Cookie・入力制限実装済み）** | `cmd/monitor/main.go`, `internal/syncapi/handler.go`, `internal/monitor/server.go`, `deploy/nginx.conf`, `k8s/manifests/` |
| **12** | [`12-gcs-concurrency-and-store-consolidation.md`](12-gcs-concurrency-and-store-consolidation.md) | バックエンド書込競合の根絶（世代ロック統一・並列反映防止）と GCS・レガシーミラー・State ストア統合整理 | **完了（CAS 統一・ミラー廃止・TTL キャッシュ実装済み）** | `internal/gcs/`, `internal/monitor/`, `internal/reconcile/`, `internal/scrape/`, `internal/schedule/` |
| **13** | [`13-unused-paths-and-legacy-surface-cleanup.md`](13-unused-paths-and-legacy-surface-cleanup.md) | 可視化構成に基づく無駄なパス・ポート・レガシー HTML・休止 CronJob・冗長 Nginx 設定の廃止整理 | **完了（レガシー HTML・休止 CronJob・冗長 Nginx 定義廃止済み）** | `deploy/nginx.conf`, `internal/monitor/`, `k8s/manifests/`, `docs/system-graph.yaml` |
| **14** | [`14-ui-ux-reliability-fixes.md`](14-ui-ux-reliability-fixes.md) | UI/UX の実不具合修正（`PortalView` 静的データ・バージョンズレ解消、一括反映直列化、`AdminAuthGate` 統一） | **完了（Portal 動的取得・一括反映直列化実装済み）** | `apps/web/src/App.tsx`, `PortalView.tsx`, `AdminView.tsx` |
| **15** | [`15-special-notes-parser-audit.md`](15-special-notes-parser-audit.md) | 特記事項（`special_notes`）の実データ検査と必要に応じたパーサー・マージ処理の修正 | **完了（抽出・重複排除マージ実装済み）** | `internal/resolve/`, `internal/parser/`, `internal/timetreesync/`, `internal/schedule/` |
| **16** | [`16-image-overlap-deduplication.md`](16-image-overlap-deduplication.md) | 微妙に異なる重複画像・再圧縮画像の視覚重複排除強化（`cmd/monitor` 注入漏れ解消・`dist=9` 対策） | **完了（本番注入・判定強化・スクレイプ統合済み）** | `cmd/monitor/`, `internal/schedule/visual_dedupe.go`, `internal/scrape/` |
| **17** | [`17-multi-event-post-and-parser-coverage.md`](17-multi-event-post-and-parser-coverage.md) | 1投稿複数イベント解析・自由記述 X ポスト網羅性強化と管理画面・名寄せ対応 | **完了（複数分割・画像選択UI・自由記述拡充実装済み）** | `internal/resolve/`, `internal/parser/`, `internal/scrape/`, `AdminView.tsx` |
| **18** | [`18-domain-access-load-and-ai-prometheus.md`](18-domain-access-load-and-ai-prometheus.md) | ドメイン別アクセス負荷メトリクス（`domain` ラベル）整理と AI 解析用 Prometheus 集計基盤 | **完了（`domain` ラベル・`prom-report.mjs` 実装済み）** | `deploy/nginx.conf`, `internal/monitor/collector.go`, `scripts/` |
| **19** | [`19-lightweight-release-branch-and-ui-staging.md`](19-lightweight-release-branch-and-ui-staging.md) | 軽量 `release` ブランチ運用と UI 専用 Staging（`stg-ribonclock.iorin.net`）導入 | **完了（Staging・`release` 分離・`promote.sh` 構築済み）** | `.github/workflows/`, `k8s/`, `scripts/` |
| **20** | [`20-minimal-group-addition-and-gcs-registry.md`](20-minimal-group-addition-and-gcs-registry.md) | 最小グループ追加（3入力・TimeTree ID/URL パース）・GCS 優先 `groups.json` 統一と段階的自動化 | **MVP完了（Phase 2 GitHub Actions 自動化は後続）** | `internal/source/timetree/`, `internal/groups/`, `cmd/timetree-sync/`, `cmd/taite/`, `internal/scrape/`, `internal/filter/` |
| **21** | [`21-dual-path-parser-and-ai-discretion.md`](21-dual-path-parser-and-ai-discretion.md) | 雑なフロー（仮抽出）＋正確なフロー（厳格・AI裁量拡大）の二系統パースと正確優先採用 | **可能（5件エスカレーション時の構造的恒久対応候補）** | `internal/resolve/`, `internal/scrape/`, `internal/parser/` |
| **22** | [`22-privacy-auth-label-and-crawler-policy.md`](22-privacy-auth-label-and-crawler-policy.md) | 匿名アクセス集計の急増検知維持とクローラー対処方針（`auth` ラベル追加見送り確定） | **確定（急増検知維持・必要時 Cloudflare 制御）** | `deploy/nginx.conf`, `scripts/prom-report.mjs` |
| **23** | [`23-argocd-image-updater-ghcr-auth-and-rollout-sync.md`](23-argocd-image-updater-ghcr-auth-and-rollout-sync.md) | ArgoCD Image Updater の GHCR `denied: denied` 認証エラー復旧と最新リリース反映 | **完了（`k8s-cluster#44` で匿名プル復旧・`v1.32.0` 稼働済み）** | `k8s-cluster` (`argocd-image-updater`) |
| **24** | [`24-scheduled-sync-reconcile-and-gcs-registry-drift.md`](24-scheduled-sync-reconcile-and-gcs-registry-drift.md) | GCS `groups.json` の `ribonclock.timetree_id` 欠落解消、TimeTree 4 件衝突対応、`reconcile` 定期実行の K8s 集約 | **完了（GCS同期・別TimeTree枠分離・reconcile CronJob化済み）** | `groups/registry.go`, `schedule/add.go`, `timetreesync/`, `k8s/manifests/reconcile-cronjob.yaml` |
| **25** | [`25-web-bundle-lazy-admin-and-ui-ux-backlog.md`](25-web-bundle-lazy-admin-and-ui-ux-backlog.md) | `AdminView` の遅延読込化、`ArchView` チャンク削減、既存セッション編集・削除 UI、TODO-01 整理 | **完了（遅延読込・`vendor-three` 分割・セッション保守 UI 実装済み）** | `apps/web/src/App.tsx`, `AdminSessionsTab.tsx`, `vite.config.ts` |
| **26** | [`26-backend-modularization-ci-cache-and-repo-hygiene.md`](26-backend-modularization-ci-cache-and-repo-hygiene.md) | `server.go`/`AdminView.tsx` 分割、CI `go.sum` 警告解消、旧 Worktree・完了 TODO の衛生整理 | **完了（ファイル分割・`cache: false`・Worktree 5 本削除・TODO 棚卸し済み）** | `internal/monitor/`, `.github/workflows/ci.yml`, `todo/` |
| **27** | [`27-admission-bonus-patch-post-and-title-guard.md`](27-admission-bonus-patch-post-and-title-guard.md) | 特典・当日券追記パッチ投稿（`2129048121539989663`）での特典名誤タイトル防止・複数行特典抽出・パッチ専用UI強化 | **完了（タイトル誤認ガード・複数行特典・`/intake/patch`連携済み）** | `internal/resolve/`, `adminForm.ts`, `AdminView.tsx` |
| **28** | [`28-add-group-level7-and-timetree-format-support.md`](28-add-group-level7-and-timetree-format-support.md) | 新規グループ `LEVEL7` (`level7`) 追加＋絵文字後置時刻 (`ライブ🎤`)・会場名タイトル・`buzz-ticket.com` 対応 | **完了（パーサー対応＋`level7` テナント登録・テスト追加済み）** | `internal/timetreesync/`, `internal/resolve/`, `data/groups.json`, `apps/web/`, `k8s/` |

## 共通の開発ルール・前提

各タスクに着手する前に、必ずリポジトリ直下の [`AGENTS.md`](../AGENTS.md) を確認してください。要点は以下のとおりです。

1. **PR-Only Workflow と機械化出荷**:
   - `main` ブランチへの直接プッシュは行わず、ブランチを切って [`./scripts/ship.sh`](../scripts/ship.sh) で検証・PR作成・Squash マージ・`main` 同期を行います。
   - 事前検証は `./scripts/verify.sh`（または `make verify`）と関連 Go テスト（`go test ./internal/...`）を実行します。
2. **表記・ドキュメント規約**:
   - コミットメッセージ、PR 本文、ドキュメント、コードコメントに絵文字を使用しないでください。
   - Markdown の太字（`**`）が全角鉤括弧と密着してレンダリング崩れを起こさないよう、鉤括弧の内側を囲む（例: `「**重要**」`）か半角スペースを空けてください。
3. **エッジケース対応とフォールバック方針（「**無理なものは無理**」の原則 + 徹底的なテスト）**:
   - ポストの記法・形式は無限大であり、自由記述や曖昧な表現に対して正規表現を無理に当てはめて誤爆（例: 特典名や挨拶文をタイトル・会場・時刻に誤抽出すること）させるくらいなら、「**機械的な確定パースが困難な入力は無理に確定せず、Pending / `needsAI = true` / 手動レビュー・上書きへ安全にフォールバックする**」設計を徹底します。
   - 逆に、構造化ルールやヒューリスティックで対応すると決めたエッジケースについては、単一ケースの確認だけで終わらせず、**肯定ケース（正例）・非回帰ガード（負例・誤爆防止）・境界値・結合/ゴールデンテストまで徹底的にテストを作り込む**ことを必須とします。
4. **タスク完了時の後処理**:
   - 該当タスクを完了・マージした際は、同じ PR または後続コミットで該当 `todo/*.md` のステータス更新（または削除）と必要に応じた [`discussion.md`](../discussion.md) 更新を行ってください。
