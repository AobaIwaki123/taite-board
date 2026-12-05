# TODO-25: Web バンドル削減（AdminView 遅延読込・ArchView 分割）と UI/UX 改善バックログ

- **ステータス**: 未着手（2026-12-05 セルフレビューで検知）
- **優先度**: 中（初期ロード性能と管理画面・カレンダー UX 向上）
- **発見事実（2026-12-05 実環境・ビルド検査）**:
  1. **一般閲覧者向けメインバンドルへの `AdminView` 同梱**:
     - [apps/web/src/App.tsx](../apps/web/src/App.tsx) で `DevGraphView` / `ArchView` は動的 `import()`（`LazyGraphView` 等）で分離されている一方、`AdminView`（1,650 行 / 約 68 KB ソース）と `AdminAuthGate` は静的 `import` されており、全訪問者の初期 `index.js`（現在 `164.57 kB`）に管理者画面一式が含まれている。
  2. **`ArchView` チャンクの 500KB 超過警告**:
     - `vite build` 実行ごとに `dist/assets/ArchView-*.js 599.63 kB` のサイズ警告が発生している。
  3. **管理画面（`/admin`）での既存予定メンテナンス導線不足**:
     - 今回「上書き登録機能（PR #257）」は追加されたが、既に登録済みの `sessions` 一覧から「対象公演をフォームへ読み込んでテキスト修正・特定画像 1 枚だけ削除・誤登録セッション削除」を行う専用 UI がまだ不足している（都度 X/TimeTree URL を再投入する必要がある）。
  4. **既知 UI/UX TODO の棚卸し**:
     - [todo/01-calendar-view-selection-and-today.md](01-calendar-view-selection-and-today.md)（カレンダー選択枠の整理と「今日」の日付表示）が未着手のまま残っている。

## 対応方針

1. **コード分割とバンドル最適化**:
   - [apps/web/src/App.tsx](../apps/web/src/App.tsx) で `AdminView` / `AdminAuthGate` を `isAdminMode()` 時のみ動的 `import()` するよう変更し、一般ユーザーの初期バンドルサイズを削減する。
   - `ArchView` の図表描画ライブラリ（D2/Mermaid 等）依存またはデータ同梱を見直し、チャンク分割を行う。
2. **管理画面（`/admin`）の既存セッション保守 UI**:
   - セッション一覧から「フォームへ読込（編集・上書き保存）」「添付画像の個別削除」「誤登録セッション削除」を安全（確認ダイアログ＋CAS ロック）に行える軽量導線を追加する。
3. **カレンダー UI（TODO-01）の消化判定**:
   - 現在の [apps/web/src/components/CalendarView.tsx](../apps/web/src/components/CalendarView.tsx) 実画面と照合し、[todo/01](01-calendar-view-selection-and-today.md) の要件を実装または最新化する。

## 検証条件

- [ ] `npm --prefix apps/web run build` でメイン `index.js` から `AdminView` が分離され、通常画面・`/admin`・`/arch`・`/graph` の各ルートで正常描画されること。
- [ ] `./scripts/verify.sh` 全 7 ステップが通過すること。
