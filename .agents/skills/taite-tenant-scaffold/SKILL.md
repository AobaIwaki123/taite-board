---
name: taite-tenant-scaffold
description: Scaffolds and registers a new idol group tenant in taite-board with data schema, frontend routing, ingress, and TimeTree/X intake.
---

# taite-tenant-scaffold

X アカウントや TimeTree を持つ任意のアイドルグループを `taite-board` のマルチテナント基盤（`<group_id>.iorin.net`）へ新規追加・構成するための手順と契約情報（`taite-board` リポジトリルートで実行する）。

---

## 0. クイック追加コマンド（推奨・最小 3 入力）

`id`（DNS サブドメイン用英小文字・数字・ハイフン）・`name`・任意 `timetree`（カレンダー ID または URL）だけを指定して 1 コマンドで全対象ファイル（`data/groups.json`、`group.ts`、`docs/architecture.manifest.json`、`k8s/manifests/ingress.yaml`、`deploy/nginx.conf`、初期 `schedule.json`、D2 図）を一括更新できる。

```bash
go run ./cmd/taite add-group \
  --id <group_id> \
  --name "<表示名>" \
  [--timetree "<TimeTree ID または URL>"] \
  [--gcs] [--sync]

./scripts/ship.sh --branch feat/add-group-<group_id> "feat(tenant): add <group_id> group"
```

既存グループの TimeTree ID や表示名だけを GCS 上でオンライン更新する場合:

```bash
go run ./cmd/taite sync-groups --id <group_id> [--name "<表示名>"] [--timetree "<TimeTree ID または URL>"]
```

---

## 1. 構成対象ファイル一覧（変更箇所）

新規テナントの追加には以下のファイルを更新・配置する。

| ファイル | 役割 | 出典 / リファレンス |
|---|---|---|
| [data/groups.json](../../../data/groups.json) | バックエンド、CLI、フィルタ、名寄せ判定の共通グループ定義 | [note/15_dollykiss_multigroup...md](../../../note/15_dollykiss_multigroup_and_e2e_crawler_verification_plan.md) |
| [apps/web/src/config/group.ts](../../../apps/web/src/config/group.ts) | フロントエンドのサブドメイン（`*.iorin.net`）解決・テーマ定義 | [apps/web/src/config/group.ts](../../../apps/web/src/config/group.ts) |
| `data/groups/<group_id>/schedule.json` | テナント固有のスケジュール永続化データ（必須メタデータを含む） | [data/groups/dollykiss/schedule.json](../../../data/groups/dollykiss/schedule.json) |
| [k8s/manifests/ingress.yaml](../../../k8s/manifests/ingress.yaml) | Cloudflare Tunnel Ingress のホスト名ルーティング | [k8s/manifests/ingress.yaml](../../../k8s/manifests/ingress.yaml) |

---

## 2. 契約仕様と追加手順

### Step 1. グループ定義の追加 (`data/groups.json`)

`groups.<group_id>` に以下を定義する。

```json
"<group_id>": {
  "id": "<group_id>",
  "name": "グループ正式名称",
  "short_name": "略称",
  "x_account": "Twitter公式ID (@なし)",
  "aliases": ["公式名", "略称", "ローマ字表記等"],
  "timetree_id": "公開カレンダーのaliasCode (ない場合は空文字)",
  "data_path": "data/groups/<group_id>/schedule.json",
  "theme": {
    "primary": "Tailwindカラー名 (例: rose, pink, sky, emerald)",
    "accent": "Tailwindカラー名 (例: purple, amber, sky)"
  }
}
```

### Step 2. 初期スケジュールの配置 (`data/groups/<group_id>/schedule.json`)

空配列または初期イベントを含む最小構造を配置する。
※ Web 開発・ビルド同期用として `apps/web/public/data/groups/<group_id>/schedule.json` にも同一内容を配置する。

```json
{
  "schema_version": 1,
  "group_id": "<group_id>",
  "generated_at": "YYYY-MM-DDTHH:MM:SS+09:00",
  "timezone": "Asia/Tokyo",
  "sessions": []
}
```

### Step 3. フロントエンドのルーティング登録 (`apps/web/src/config/group.ts`)

`REGISTERED_GROUPS` に追加。サブドメイン `<group_id>.iorin.net` から自動解決される。

```typescript
<group_id>: {
  id: '<group_id>',
  name: 'グループ正式名称',
  shortName: '略称',
  logoText: 'RC',
  dataUrl: 'data/groups/<group_id>/schedule.json',
  fallbackDataUrl: 'data/groups/<group_id>/schedule.json',
  storagePrefix: '<group_id>_',
  theme: {
    primary: '<primary_color>',
    accent: '<accent_color>',
  },
},
```

### Step 4. Cloudflare Tunnel Ingress への追加 (`k8s/manifests/ingress.yaml`)

`spec.rules` にホストを追加する。
`ingressClassName: cloudflare-tunnel` により、Kubernetes 側の変更を Cloudflare Ingress Controller が検知し、Cloudflare DNS（`iorin.net`）へ CNAME を自動プロビジョニングする。個別 DNS 登録の手動作業は不要。

```yaml
- host: <group_id>.iorin.net
  http:
    paths:
      - path: /
        pathType: Prefix
        backend:
          service:
            name: ribonclock
            port:
              name: http
```

### Step 5. 初期データの取得（TimeTree が存在する場合）

TimeTree カレンダーがある場合、`lumitree` API を利用して初回データを同期する。

- API: `https://lumitree.aooba.net/api/v1/calendars/{timetree_id}/events?year={YYYY}&month={MM}`
- 同期・マージ規約: [taite-timetree-sync](../taite-timetree-sync/SKILL.md) を参照。

### Step 6. スキーマ検証

`docs/architecture.manifest.json` の `tenants` にホスト、データパス、フォールバック先、ストレージ接頭辞を追加する。別グループのデータをフォールバック先にせず、ヒーロー画像・テーマを `data/groups.json` と一致させる。既存の共有レイヤーが変わる場合は構成定義と `docs/architecture.md` の分離表も更新する。

```bash
./scripts/verify.sh
go test ./internal/...
```
