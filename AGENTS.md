# Ribbon Clock (taite-board) 開発規約 (AGENTS.md)

本ドキュメントは、Ribbon Clock（taite-board）の開発・運用において、AIエージェントおよび開発者が遵守すべきアーキテクチャ方針、コーディング規約、データ管理プロトコル、およびPR運用ルールを定めます。

---

## 1. システム概要と非機能要件

### 1.1 システム概要
Ribbon Clock は、アイドルグループ「リボンクロック」のライブ出演情報およびタイムテーブルを集約し、静的配信JSONとモバイルWebクライアントを通じて提供するシステムです。

### 1.2 非機能要件・技術的制約
1. **完全なプライバシー保護 (Zero Telemetry)**:
   - ユーザーのトラッキング、Cookie、アクセス解析用外部タグ、識別用UUIDの発行を行わない。
2. **オフライン耐性**:
   - スケジュールデータ取得後は `localStorage` にキャッシュし、次回以降およびオフライン時にも同一データを即座に復元・表示する。
3. **データ整合性の検証**:
   - `schema/schedule.schema.json`（Draft-07）に完全準拠し、スキーマ違反や時刻逆転などの矛盾データはビルド・配信パイプラインで自動検知して配信を遮断する。

---

## 2. ディレクトリ構成と責務分離

ADR-0007 および ADR-0010 に基づき、各ディレクトリの責務を厳格に分離しています。

```text
space/taite-board/
├── apps/
│   └── web/              # フロントエンド正本 (Preact + TypeScript + Tailwind CSS)
├── cmd/
│   └── taite/            # データパイプライン統合 Go CLI
├── data/                 # 5層データパイプライン (data/README.md 参照)
│   ├── input/            # クローラー巡回対象定義
│   ├── raw/              # 不変生スナップショット (runs/<run-id>/)
│   ├── candidate/        # 自動抽出中間データ
│   ├── curated/          # 人間管理マスター (entities.json, overrides.json)
│   └── generated/        # 公開配信確定成果物 (schedule.json)
├── deploy/
│   └── nginx.conf        # Kubernetes Nginx 設定 (port 8080, /healthz)
├── docs/                 # 開発・アーキテクチャドキュメント (ビルド成果物の混入禁止)
├── internal/             # Go CLI 内部実装パッケージ
├── k8s/                  # Kubernetes / GitOps (ArgoCD) マニフェスト
├── schema/
│   └── schedule.schema.json # スケジュールデータ標準スキーマ (Draft-07)
├── scripts/              # 開発・ビルド・自動化スクリプト (verify.sh, ship.sh 等)
├── adr/                  # アーキテクチャ決定記録 (adr/README.md 参照)
├── Makefile              # 開発タスク定義
└── Dockerfile            # マルチステージコンテナビルド定義
```

> **禁止事項**: `docs/` に HTML、JS、CSS、画像などのビルド生成物をコミットすることは禁止します。生成物は `apps/web/dist/` にのみ出力され、Docker マルチステージビルドを通じて本番コンテナへ配置されます。

---

## 3. Git & PR 運用ルール (PR-Only Workflow & Mechanical Shipping)

本リポジトリは、保護された `main` ブランチへの直接Pushを禁止し、**PR-Only Workflow** を適用します。
AI対話時における「コマンドを打つたびに処理が停止するオーバーヘッド」を排除するため、検証と出荷は**単一スクリプト（ワンライナー機械化パイプライン）で実行**します。

1. **ブランチ命名規則**:
   - `feat/<topic>`, `fix/<topic>`, `refactor/<topic>`, `docs/<topic>`
2. **事前ローカル検証（単一コマンド）**:
   - 個別の検証コマンドを都度手動実行するのではなく、以下の統合コマンドで一括機械検証します（実行時間約2〜3秒）。
   ```bash
   make verify
   # または ./scripts/verify.sh
   ```
   - 内部で以下の処理が連続実行されます:
     1. スケジュールJSONのWeb公開ディレクトリへの自動同期（`sync-schedule.sh`）
     2. JSON Schema スキーマ検証（`go run ./cmd/taite validate`）
     3. Web 単体テスト（`npm --prefix apps/web test`）
     4. TypeScript 型検査（`npm --prefix apps/web run typecheck`）
     5. Web プロダクションビルド（`npm --prefix apps/web run build`）
   - ※ 凍結済みの Swift 版（`apps/ios/`）のテストは実行しません。
3. **作業後出荷の完全機械化 (`scripts/ship.sh`)**:
   - 作業完了後は、以下の単一コマンドを1回実行するだけで、検証 -> コミット -> プッシュ -> PR作成 -> Squashマージ -> ローカルmain同期 までをノンストップで完了させます。
   ```bash
   ./scripts/ship.sh "<commit/PR title>" "<PR body>"
   # 例: ./scripts/ship.sh "feat(schedule): update photo rules" "Summary of changes"
   ```
   - 途中で対話型コマンドを複数回打つことを禁止し、出荷パイプラインに処理を委譲します。
4. **自動バージョニングとビルド時焼き込み (ADR-0023)**:
   - `main` への PR マージ時に GitHub Actions（`.github/workflows/deploy.yml`）が `scripts/next-version.sh` を用いて直近の `v*` タグと Conventional Commits（`feat!:`/`BREAKING CHANGE` -> major、`feat:` -> minor、その他 -> patch）から次バージョンを自動算出します。
   - 算出されたバージョンは `VERSION` ファイル書き換えコミットを行わずに `--build-arg APP_VERSION=...` および Go `-ldflags` で全コンテナイメージ・バイナリ・OCI ラベルへ焼き込まれ、Push 完了後に Git タグ（`vX.Y.Z`）と GitHub Release が自動発行されます（手動リリース時は `./scripts/release.sh` または `workflow_dispatch` を利用可能）。

---

## 4. ドキュメント・文章規約

1. **客観的事実の記述**:
   - 個人の主観、情緒的な比喩、誇張表現、宣伝文句（「超低摩擦」「過酷な環境」「0.5秒で把握」「計器盤」「コックピット」など）を排除し、システムの仕様・技術的根拠・事実のみを論理的に記述します。
2. **絵文字の完全不使用**:
   - コミットメッセージ、PR本文、ドキュメント、コードコメントにおいて絵文字を使用しません。
3. **チャット本文への生 Mermaid 出力の禁止**:
   - チャット返答本文に生の Mermaid コードブロックを出力せず、テキストや表で要点を説明します。複雑な図は `docs/*.md` 内に記述し、ファイルリンクを提示します。
4. **Markdown 強調表示の構文崩れ防止**:
   - 日本語全角文字や鉤括弧（「」）の直前・直後に太字タグ `**` を密着させず、鉤括弧の内側を囲む（`「**重要**」`）か、前後に半角スペースを空けます。

---

## 5. ADR (Architecture Decision Record) 規約

新規 ADR 作成時は [`adr/README.md`](adr/README.md) の標準テンプレートに従い、以下の項目を網羅します。
1. **Title**: 簡潔な決定事項の要約
2. **Status**: `Proposed`, `Accepted`, `Rejected`, `Deprecated`, `Superseded by ADR-XXXX`
3. **Context & Problem Statement**: 発生していた技術的制約・課題（客観的事実ベース）
4. **Decision Drivers**: 判断基準・評価軸
5. **Considered Options**: 検討した各選択肢とそれぞれのトレードオフ（Pros & Cons）
6. **Decision Outcome**: 採択理由
7. **Consequences**: 決定に伴う正の影響（Positive）および負の影響・リスク（Negative & Mitigations）

---

## 6. フロントエンド設計規約 (`apps/web`)

詳細仕様は [`docs/frontend-guidelines.md`](docs/frontend-guidelines.md) を参照してください。

1. **宣言的 UI の徹底**:
   - `document.getElementById` や `innerHTML` による命令型 DOM 操作を禁止します。
   - コンポーネントは Preact による純粋な宣言的 TSX として実装し、状態変更に応じた仮想 DOM の自動差分更新を活用します。
2. **厳格な型安全性**:
   - `any` 型の使用を禁止します。
   - `schema/schedule.schema.json` から導出された `src/types/schedule.ts` を唯一の正本とします。
3. **グローバルスコープ汚染の禁止**:
   - `window` オブジェクトへの関数注入を禁止し、コンポーネントツリー内の props やイベントハンドラで完全に閉じます。
4. **アイコンのツリーシェイキング**:
   - Lucide アイコンの一括インポートを禁止し、使用するシンボルのみを個別インポートしてバンドルサイズを最小化します。

---

## 7. CLI コマンド標準 (`taite`)

- 実行バイナリの手動パス指定（`./bin/taite`）を廃止し、`make install` または `go install ./cmd/taite` によりインストールされた `taite` コマンド、あるいは `make validate` / `go run ./cmd/taite` を標準として使用します。
- スケジュール同期や公演データの更新は単発スクリプトではなく、Go CLI のサブコマンド（`taite sync`, `taite update-session`）として統合管理します。

---

## 8. Swift 版の完全撤去と Web PWA への一本化 (Swift Client Retirement)

1. **資産の完全撤去と一本化**:
   - `apps/ios/`（TaiteBoard / TaiteBoardCore）は、クライアントの二重管理とパイプライン遅延を防ぐため、正式に撤去・削除しました（ADR-0011 参照）。
   - クライアントの正本および今後の機能拡張対象は Preact Web 版（`apps/web/`）に一本化しています。
2. **検証・更新パイプラインからの完全除外**:
   - データ追加・更新時、または Web 機能改修時において、Swift コードの追従更新や `swift test` の実行は行いません。
   - CI およびローカルの機械的検証（`make verify`）のスコープから iOS は完全に除外されています。

---

## 9. データ更新と機械化パイプライン (Mechanical Data & Shipping Pipeline)

1. **データ同期の自動化 (`taite sync` / `make sync`)**:
   - `data/generated/schedule.json` を更新した後は、手動で他のファイルを書き換えるのではなく、`make sync`（内部で `taite sync` を実行）により `apps/web/public/` 配下の正本・モックへ同一データを自動複製します。
2. **撮影可能曲・公式告知URLの決定論的更新 (`taite update-session`)**:
   - 公式 X から撮影可能曲などの告知が公開された際は、単発スクリプトではなく Go CLI の機能で機械的に JSON 更新・公式告知リンク更新・Web 同期を実行します。
   ```bash
   go run ./cmd/taite update-session -session 20261101-1 \
     -rule "5曲目『75秒の沈黙』撮影可能" \
     -tweet-url "https://x.com/Ribbon_Clock/status/2116455139959840824"
   ```
   - `-official`（デフォルト: true）により、公演カードの「公式告知 ↗」リンク（`source_tweet_url`）も撮影可能曲や私服告知を含む最新ポストへ自動更新されます。
3. **AI コマンド停止の排除 (Zero AI Command Latency)**:
   - 作業後の検証とデプロイにおいて、AIが1コマンドずつ確認しながら対話停止することを防ぎます。
   - `make verify` で一括検証し、`./scripts/ship.sh` で PR 作成からマージ・同期までを単一の自律コマンドとして完了させます。

---

## 10. ステージ名と特典会ブースの記載基準 (Stage & Booth Specification Policy)

1. **ライブステージ名 (`live.stage`)**:
   - 通常の対バンライブ・単独公演は1会場1ステージが標準であるため、明示的なステージ分けがない場合は**記載不要（省略または `null`）**とします。
   - 単一会場における「メインステージ」「ホール」「Zirco Stage」「O-nest」等の会場名反復や推測補完、および「タイテ告知待ち」等のプレースホルダー文字列の記入は禁止します。
   - フェスやサーキット等、公式タイムテーブル・告知画像に明示的な複数ステージ名（例: メインステージ / サブステージ、HOT STAGE、ストロベリーステージ 等）が記載されている場合のみ明記します。
2. **特典会ブース (`benefit.booth`)**:
   - 同一会場内で並行物販ブースや指定フロア・チャペル等に分かれて実施されるため、現場動線において重要度が高いことから**引き続き記載を維持・徹底**します（例: `並行B`, `2階チャペルB`, `ブースA` 等）。

---

## 11. タイポグラフィと構造的シンプルさの規約 (Typography & Structural Simplicity)

1. **文字サイズの直接指定禁止とグローバル定義の利用**:
   - 屋外直射日光下での視認性を担保するため、アプリケーション全体で **実測 12px 未満（`0.75rem` 未満）のフォント指定を完全禁止（Floor Standard）** します。
   - コンポーネントやインラインスタイルで `text-[10px]` や `style={{ fontSize: ... }}` といった任意サイズを直接指定することは禁止します。
   - 文字サイズは必ず `apps/web/src/styles/main.css` でグローバル定義されたクラス（`.text-floor`, `.text-meta`, `.text-body`, `.text-subheading`, `.text-heading`）または標準クラス（`text-xs`, `text-sm`, `text-base` 等）を使用してください。
2. **重厚な静的監視コードの抑止と構造的解決**:
   - 制約遵守のために過大な正規表現やパーサー、重厚な静的監視スクリプトを増設する力技は避け、**「単一の情報源によるグローバル定義」** と **「規約による自律的遵守」** というシンプルな構造的解決を最優先します。
3. **無条件な機械検証への傾倒禁止とAI認知能力の活用**:
   - 文字サイズチェックのような課題において、無条件に正規表現やスクリプトによる機械的検証機構の構築へ走ることを禁止します。
   - AIの認知能力とルール遵守で十分に解決・担保できるサイズの課題感である場合は、規約の明文化とグローバル定義を活用したAIベースの解決を最優先し、手動検査コードの肥大化を防ぎます。

---

## 12. 監視・パイプライン可視化における状態循環規約 (Closed-Loop Pipeline State Policy)

1. **外部実行の副作用閉包 (Side-Effect Closure)**:
   - Cloud Run AI パーサー等の外部処理を手動トリガーした際は、結果を単にクライアントへ中継（プロキシ）して終わらせず、必ず `Collector` のインテーク状態やテレメトリ集計へ書き戻し、`intakes.json` / `pipeline_state.json` に永続化します。
2. **クライアント再描画の自動同期 (Auto-Refresh Synchronicity)**:
   - トリガー操作完了後は、手動リロードを要さずに最新の処理結果（バッジ表示・ファネル集計）が即座に反映されるよう、クライアント側で関連メトリクスの再取得（`refreshTelemetry` 等）を自動実行します。
3. **コールドスタート・アイドル耐性 (Zero-State & Persistence Resilience)**:
   - コンテナ起動直後やクロール待機中であっても、画面が 0 件の空表示にならないよう、直近実行スナップショット（LastRun）の常時保持と必要なデータ資産（`data/raw` 等）の同梱を維持します。
4. **設計チェックリストの遵守**:
   - 設計・実装時は `.agents/rules/ui-transparency.md` に定義された「実装・検証チェックリスト (Closed-Loop State Checklist)」をセルフレビューで適用します。

---

## 13. リポジトリ内エージェントスキル (`.agents/skills/`)

本リポジトリ固有の運用手順は `.agents/skills/` 配下で管理します（親ワークスペース `ai-workspace` 側から作業する場合も該当手順を参照して進めます）。

| スキル | 概要 | パス |
|---|---|---|
| `taite-edgecase-triage` | 一次ソース確認、GCS CAS ショット修正、恒久修正、`taite capture-case`＋AI ダブルチェック、`note/18` ログ追記と 5 件エスカレーション判定 | [.agents/skills/taite-edgecase-triage/SKILL.md](.agents/skills/taite-edgecase-triage/SKILL.md) |
| `taite-tenant-scaffold` | 新規アイドルグループ追加（`taite add-group` / `sync-groups`、設定ファイル群、`./scripts/verify.sh`） | [.agents/skills/taite-tenant-scaffold/SKILL.md](.agents/skills/taite-tenant-scaffold/SKILL.md) |
| `taite-timetree-sync` | TimeTree 公開カレンダーの予定を `lumitree` API 経由で確定枠非破壊で同期する規約 | [.agents/skills/taite-timetree-sync/SKILL.md](.agents/skills/taite-timetree-sync/SKILL.md) |
| `taite-board-json-ingest` | X URL やフライヤー画像から証跡付き候補 JSON を生成する手順 | [.agents/skills/taite-board-json-ingest/SKILL.md](.agents/skills/taite-board-json-ingest/SKILL.md) |

---

## 14. パーサー境界・エッジケース検証規約 (Parser Fallback & Exhaustive Edge-Case Testing)

1. **「**無理なものは無理**」のフォールバック原則**:
   - ポストやタイムテーブル告知の形式は無限大であり、非定型・曖昧な自由記述に対して過剰な正規表現や推測ヒューリスティックを無理に適用すると、既存フォーマットの誤爆（例: 入場特典文や挨拶文をタイトル・会場・時刻として誤抽出）を引き起こす。
   - 構造化ルールで安全かつ高い確実性をもって切り分けられない入力は、確定値として通さず `needsAI = true` / Pending 保留 / 手動確認・上書き（Overwrite）へフォールバックさせること。
2. **エッジケース対応時の徹底的なテスト作成**:
   - 新たなエッジケースやバグに対応してパーサー・統合ロジックを修正する場合は、発見した 1 ケースだけの再現テストで完了とせず、**正例（バリエーション複数）・負例・誤爆防止ガード・境界値・ゴールデンフィクスチャ（`internal/resolve/testdata/cases/`）**を網羅的に作り込むこと。

---

## 15. データ正本ガバナンス規約 (Data Source Governance Policy)

1. **本番データの正本管理**:
   - 本番環境のライブ予定データ（`sessions`）の正本は GCS（`gs://taite-board-data`）に存在します。
   - クローラーや現場での更新が直接 GCS を更新するため、Git 管理下の `schedule.json` を `gcloud storage cp` 等で丸ごと GCS へ上書きすることは厳禁とします。
2. **縮小防止ガードの適用**:
   - `taite gcs push` を実行する際、GCS 上の既存 `schedule.json` の `sessions` 件数よりローカルの `sessions` 件数が減少する場合は、デフォルトでエラー終了します。
   - 意図的な削除など、どうしても縮小を許可する場合は `--force` フラグを明示的に指定する必要があります。
3. **広告（promotions）のみの安全な部分更新**:
   - 広告（`promotions`）のみを本番反映する際は、`sessions` を保護するために専用コマンド `taite gcs sync-promotions` を使用します。
   - このコマンドは、GCS 上の最新 `schedule.json` を取得し、ローカルの `schedule.json` から `promotions` 配列のみを抽出して GCS 側へマージ更新します。
   - 更新の前後で `sessions` 件数が不変であることを検証し、CAS（楽観的ロック）を用いて安全に書き戻します。

---

## 16. 実装・運用中に発見した課題の GitHub Issue 自動起票規約 (Proactive Issue Filing for Autonomous Agent Delegation)

本リポジトリには [.github/workflows/agent-dev.yml](.github/workflows/agent-dev.yml) による Issue ラベル起点の自律エージェント（`agent:plan` -> `taite-planner`、`agent:implement` -> `taite-implementer` + Auto Merge）が稼働しています。この仕組みを最大限に活かすため、作業中に発見したスコープ外の課題は以下のルールで適宜 Issue 化します。

1. **発見した課題の積極的な Issue 起票（会話内メモ放置の禁止）**:
   - 実装・調査・ショット修正・デバッグの過程で、現在のタスクの直接スコープ外にあるバグ、エッジケース、設計上の考慮漏れ、技術的負債（例: パーサーの年またぎ誤判定、フィルタ除外漏れ、CI のパス条件漏れ、画像重複など）に気づいた場合は、チャット上の口頭メモだけで終わらせず、適宜 `gh issue create` で GitHub Issue を起票します。
   - 起票前に `gh issue list` で類似・重複する未解決 Issue が存在しないかを確認し、既存 Issue がある場合は新規作成せずコメント追記で情報を補強します。
2. **自律エージェントが独立着工できる自己完結した Issue 記述**:
   - 自律エージェントが過去のチャット文脈を参照せずに調査・設計・実装・テストまで完結できるよう、Issue 本文には以下の項目を必ず記載します。
     - **現象・背景**: 発生した事象、再現手順、一次ソース URL や実データ例
     - **該当箇所**: 原因または変更対象と推定されるファイルパス・関数名
     - **期待される挙動・完了条件 (Acceptance Criteria)**: 修正後に満たすべき仕様と非回帰ガード
     - **検証条件**: 追加すべき回帰テスト・ゴールデンケースおよび `./scripts/verify.sh` 通過条件
3. **エージェント起動ラベルの自動付与（自律委譲の標準化）**:
   - `agent:plan` / `agent:implement` ラベルは `github.actor == github.repository_owner` の条件で Cloud Run Job（Personal Devin Agent）を即時起動します。
   - 起票時に確認待ちで止めず、課題の性質に応じて **起票と同時に適切な起動ラベルを自動付与** して自律エージェントへ委譲します。
     - **原因・スコープ・完了条件が明確なバグ修正、エッジケース対応、小〜中規模の改善**: 起票時に `--label "agent:implement"` を付与し、`taite-implementer` による実装・テスト・PR 作成・Auto Merge まで自律実行させる。
     - **要件が曖昧、複数案のトレードオフ比較や設計判断が必要な中〜大規模課題**: 起票時に `--label "agent:plan"` を付与し、`taite-planner` に設計案を作成させる。
   - 起票およびラベル付与が完了したら、起票した Issue URL・付与したラベル・ワークフロー起動状況をユーザーへ簡潔に報告します。
4. **エージェント生成 PR のトレーサビリティ (`agent:generated` ラベル運用)**:
   - Personal Devin Agent（`agent-dev.yml`）が作成した PR には、自動で **`agent:generated`** ラベルを付与します。
   - 後から `gh pr list --label "agent:generated" --state all` でエージェント生成 PR のみを横断抽出し、CI 失敗・デバッグ出力残存・仕様漏れなどの傾向を分析してエージェントのハーネス・プロンプト改善へ還元します。





