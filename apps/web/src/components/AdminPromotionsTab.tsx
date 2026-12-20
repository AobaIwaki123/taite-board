import { useEffect, useState } from 'preact/hooks';
import type { Promotion } from '../types/schedule';
import { authorizedAdminFetch } from '../utils/sync';
import { Icon } from './Icon';
import {
  Check,
  ChevronDown,
  ChevronUp,
  ExternalLink,
  Gift,
  Plus,
  RefreshCw,
  Trash2,
} from '../utils/icons';

interface AdminPromotionsTabProps {
  groupId: string;
}

interface PromotionsApiResponse {
  group?: string;
  storage?: string;
  source?: string;
  updated_at?: string;
  promotions?: Promotion[];
  error?: string;
}

function createDraftPromotion(existingCount: number): Promotion {
  const slug = `promo-${Date.now().toString(36)}`;
  return {
    id: slug,
    type: 'crowdfunding',
    badge: 'お知らせ',
    title: '',
    subtitle: '',
    cta_label: '詳細を見る',
    cta_url: 'https://',
    image_url: '',
    priority: (existingCount + 1) * 10,
    active: true,
    deadline: '',
  };
}

export function AdminPromotionsTab({ groupId }: AdminPromotionsTabProps) {
  const [items, setItems] = useState<Promotion[]>([]);
  const [loading, setLoading] = useState(false);
  const [saving, setSaving] = useState(false);
  const [storage, setStorage] = useState<string>('');
  const [source, setSource] = useState<string>('');
  const [updatedAt, setUpdatedAt] = useState<string>('');
  const [expandedId, setExpandedId] = useState<string | null>(null);
  const [dirty, setDirty] = useState(false);
  const [statusMsg, setStatusMsg] = useState<string | null>(null);
  const [errorMsg, setErrorMsg] = useState<string | null>(null);

  async function loadPromotions(targetGroup: string) {
    setLoading(true);
    setErrorMsg(null);
    try {
      const res = await authorizedAdminFetch(
        `/api/admin/promotions?group=${encodeURIComponent(targetGroup)}`
      );
      const data = (await res.json().catch(() => null)) as PromotionsApiResponse | null;
      if (!res.ok) {
        throw new Error(data?.error || `HTTP ${res.status}`);
      }
      setItems(Array.isArray(data?.promotions) ? data!.promotions! : []);
      setStorage(data?.storage || '');
      setSource(data?.source || '');
      setUpdatedAt(data?.updated_at || '');
      setDirty(false);
    } catch (err) {
      setErrorMsg(`広告データの読み込みに失敗しました: ${(err as Error).message}`);
    } finally {
      setLoading(false);
    }
  }

  useEffect(() => {
    setStatusMsg(null);
    setExpandedId(null);
    void loadPromotions(groupId);
  }, [groupId]);

  function updateItem(idx: number, patch: Partial<Promotion>) {
    setItems((prev) => prev.map((it, i) => (i === idx ? { ...it, ...patch } : it)));
    setDirty(true);
    setStatusMsg(null);
  }

  function handleAdd() {
    const draft = createDraftPromotion(items.length);
    setItems((prev) => [draft, ...prev]);
    setExpandedId(draft.id);
    setDirty(true);
    setStatusMsg(null);
  }

  function handleDelete(idx: number) {
    const target = items[idx];
    if (!target) return;
    if (typeof window !== 'undefined' && !window.confirm(`「${target.title || target.id}」を削除しますか？`)) {
      return;
    }
    setItems((prev) => prev.filter((_, i) => i !== idx));
    setDirty(true);
    setStatusMsg(null);
  }

  async function handleSave(nextItems: Promotion[] = items) {
    setSaving(true);
    setErrorMsg(null);
    setStatusMsg(null);
    try {
      const res = await authorizedAdminFetch('/api/admin/promotions', {
        method: 'PUT',
        headers: { 'Content-Type': 'application/json' },
        body: JSON.stringify({
          group: groupId,
          promotions: nextItems,
        }),
      });
      const data = (await res.json().catch(() => null)) as PromotionsApiResponse | null;
      if (!res.ok) {
        throw new Error(data?.error || `HTTP ${res.status}`);
      }
      setStatusMsg(`保存しました（${nextItems.length} 件 / ${data?.storage || 'gcs'}）`);
      await loadPromotions(groupId);
    } catch (err) {
      setErrorMsg(`保存に失敗しました: ${(err as Error).message}`);
    } finally {
      setSaving(false);
    }
  }

  return (
    <div class="space-y-3">
      {/* ヘッダー・メタ情報カード */}
      <div class="soft-card rounded-2xl p-3.5 space-y-2.5 border border-white/10">
        <div class="flex items-center justify-between gap-2">
          <div class="flex items-center gap-1.5 text-xs font-bold text-rose-400">
            <Icon icon={Gift} class="w-3.5 h-3.5" />
            <span>広告・バナー管理 ({groupId})</span>
          </div>
          <div class="flex items-center gap-1.5">
            <button
              type="button"
              onClick={() => void loadPromotions(groupId)}
              disabled={loading || saving}
              class="flex items-center gap-1 px-2.5 py-1.5 rounded-xl bg-white/5 hover:bg-white/10 border border-white/10 text-xs font-bold text-stone-300 disabled:opacity-50"
            >
              <Icon icon={RefreshCw} class={`w-3 h-3 ${loading ? 'animate-spin' : ''}`} />
              <span>再読込</span>
            </button>
            <button
              type="button"
              onClick={handleAdd}
              disabled={saving}
              class="flex items-center gap-1 px-2.5 py-1.5 rounded-xl bg-white/10 hover:bg-white/15 border border-white/10 text-xs font-bold text-white disabled:opacity-50"
            >
              <Icon icon={Plus} class="w-3 h-3" />
              <span>追加</span>
            </button>
          </div>
        </div>

        <div class="flex flex-wrap items-center gap-x-3 gap-y-1 text-[11px] text-stone-400">
          <span>保存先: <strong class="text-stone-200">{storage || '-'}</strong></span>
          <span>読込元: <strong class="text-stone-200">{source || '-'}</strong></span>
          {updatedAt && <span>更新: {updatedAt}</span>}
        </div>

        {source === 'schedule_fallback' && (
          <p class="text-[11px] text-amber-300/90 leading-relaxed">
            現在は旧 schedule.json 内の広告を表示しています。「保存」を実行すると独立した promotions.json（GCS 正本）へ切り離されます。
          </p>
        )}

        {errorMsg && <p class="text-xs text-rose-300 leading-relaxed">{errorMsg}</p>}
        {statusMsg && <p class="text-xs text-emerald-300 leading-relaxed">{statusMsg}</p>}

        <button
          type="button"
          onClick={() => void handleSave()}
          disabled={saving || (!dirty && source === 'promotions_json')}
          class="w-full py-2.5 px-4 rounded-xl bg-gradient-to-r from-rose-500 to-rose-400 text-stone-950 font-bold text-sm shadow-md shadow-rose-500/20 disabled:opacity-40 transition-opacity"
        >
          {saving ? '保存中...' : dirty || source !== 'promotions_json' ? 'promotions.json へ保存' : '保存済み'}
        </button>
      </div>

      {/* 広告一覧 */}
      {loading && items.length === 0 ? (
        <div class="soft-card rounded-2xl p-6 text-center text-xs text-stone-400">
          読み込み中...
        </div>
      ) : items.length === 0 ? (
        <div class="soft-card rounded-2xl p-6 text-center text-xs text-stone-400">
          登録されている広告はありません。「追加」から作成できます。
        </div>
      ) : (
        <div class="space-y-2.5">
          {items.map((promo, idx) => {
            const isOpen = expandedId === promo.id;
            const isActive = promo.active !== false;
            return (
              <div
                key={`${promo.id}-${idx}`}
                class="soft-card rounded-2xl p-3.5 border border-white/10 space-y-2.5"
              >
                <div class="flex items-start justify-between gap-2">
                  <button
                    type="button"
                    onClick={() => setExpandedId(isOpen ? null : promo.id)}
                    class="flex-1 min-w-0 text-left space-y-0.5"
                  >
                    <div class="flex items-center gap-1.5 flex-wrap">
                      <span
                        class={`px-2 py-0.5 rounded-full text-[10px] font-bold ${
                          isActive
                            ? 'bg-emerald-500/20 text-emerald-300 border border-emerald-500/30'
                            : 'bg-stone-800 text-stone-400 border border-white/10'
                        }`}
                      >
                        {isActive ? '公開中' : '非公開'}
                      </span>
                      {promo.badge && (
                        <span class="px-2 py-0.5 rounded-full text-[10px] font-bold bg-rose-500/15 text-rose-300">
                          {promo.badge}
                        </span>
                      )}
                      <span class="text-[10px] text-stone-500">優先度: {promo.priority ?? 0}</span>
                    </div>
                    <p class="text-sm font-bold text-white truncate">
                      {promo.title || '(タイトル未入力)'}
                    </p>
                    <p class="text-[11px] text-stone-400 truncate">
                      ID: {promo.id} {promo.deadline ? ` / 締切: ${promo.deadline}` : ''}
                    </p>
                  </button>

                  <div class="flex items-center gap-1 shrink-0">
                    <button
                      type="button"
                      onClick={() => updateItem(idx, { active: !isActive })}
                      class={`px-2.5 py-1.5 rounded-xl text-[11px] font-bold border transition-colors ${
                        isActive
                          ? 'bg-emerald-500/15 text-emerald-200 border-emerald-500/30'
                          : 'bg-white/5 text-stone-400 border-white/10'
                      }`}
                    >
                      {isActive ? 'ON' : 'OFF'}
                    </button>
                    <button
                      type="button"
                      onClick={() => setExpandedId(isOpen ? null : promo.id)}
                      class="p-1.5 rounded-xl bg-white/5 hover:bg-white/10 text-stone-300"
                      aria-label="編集フォームを開閉"
                    >
                      <Icon icon={isOpen ? ChevronUp : ChevronDown} class="w-4 h-4" />
                    </button>
                  </div>
                </div>

                {isOpen && (
                  <div class="pt-2 border-t border-white/10 space-y-2.5">
                    <div class="grid grid-cols-2 gap-2">
                      <label class="block space-y-1">
                        <span class="text-[11px] font-bold text-stone-400">ID (必須・一意)</span>
                        <input
                          type="text"
                          value={promo.id}
                          onInput={(e) => updateItem(idx, { id: (e.target as HTMLInputElement).value })}
                          class="w-full px-3 py-2 rounded-xl bg-stone-950/75 border border-white/10 text-xs text-white"
                        />
                      </label>
                      <label class="block space-y-1">
                        <span class="text-[11px] font-bold text-stone-400">優先度 (大きいほど上)</span>
                        <input
                          type="number"
                          value={promo.priority ?? 0}
                          onInput={(e) =>
                            updateItem(idx, {
                              priority: Number((e.target as HTMLInputElement).value) || 0,
                            })
                          }
                          class="w-full px-3 py-2 rounded-xl bg-stone-950/75 border border-white/10 text-xs text-white"
                        />
                      </label>
                    </div>

                    <div class="grid grid-cols-2 gap-2">
                      <label class="block space-y-1">
                        <span class="text-[11px] font-bold text-stone-400">バッジ</span>
                        <input
                          type="text"
                          value={promo.badge || ''}
                          onInput={(e) => updateItem(idx, { badge: (e.target as HTMLInputElement).value })}
                          placeholder="生誕祭 / チケット等"
                          class="w-full px-3 py-2 rounded-xl bg-stone-950/75 border border-white/10 text-xs text-white"
                        />
                      </label>
                      <label class="block space-y-1">
                        <span class="text-[11px] font-bold text-stone-400">締切日 (YYYY-MM-DD)</span>
                        <input
                          type="text"
                          value={promo.deadline || ''}
                          onInput={(e) => updateItem(idx, { deadline: (e.target as HTMLInputElement).value })}
                          placeholder="2027-01-31"
                          class="w-full px-3 py-2 rounded-xl bg-stone-950/75 border border-white/10 text-xs text-white"
                        />
                      </label>
                    </div>

                    <label class="block space-y-1">
                      <span class="text-[11px] font-bold text-stone-400">タイトル (必須)</span>
                      <input
                        type="text"
                        value={promo.title}
                        onInput={(e) => updateItem(idx, { title: (e.target as HTMLInputElement).value })}
                        class="w-full px-3 py-2 rounded-xl bg-stone-950/75 border border-white/10 text-xs text-white"
                      />
                    </label>

                    <label class="block space-y-1">
                      <span class="text-[11px] font-bold text-stone-400">サブタイトル</span>
                      <input
                        type="text"
                        value={promo.subtitle || ''}
                        onInput={(e) => updateItem(idx, { subtitle: (e.target as HTMLInputElement).value })}
                        class="w-full px-3 py-2 rounded-xl bg-stone-950/75 border border-white/10 text-xs text-white"
                      />
                    </label>

                    <div class="grid grid-cols-2 gap-2">
                      <label class="block space-y-1">
                        <span class="text-[11px] font-bold text-stone-400">ボタン文言</span>
                        <input
                          type="text"
                          value={promo.cta_label || ''}
                          onInput={(e) => updateItem(idx, { cta_label: (e.target as HTMLInputElement).value })}
                          placeholder="詳細を見る"
                          class="w-full px-3 py-2 rounded-xl bg-stone-950/75 border border-white/10 text-xs text-white"
                        />
                      </label>
                      <label class="block space-y-1">
                        <span class="text-[11px] font-bold text-stone-400">種別 (type)</span>
                        <input
                          type="text"
                          value={promo.type || ''}
                          onInput={(e) => updateItem(idx, { type: (e.target as HTMLInputElement).value })}
                          placeholder="crowdfunding / announcement"
                          class="w-full px-3 py-2 rounded-xl bg-stone-950/75 border border-white/10 text-xs text-white"
                        />
                      </label>
                    </div>

                    <label class="block space-y-1">
                      <span class="text-[11px] font-bold text-stone-400">遷移先 URL (必須・https://)</span>
                      <input
                        type="url"
                        value={promo.cta_url}
                        onInput={(e) => updateItem(idx, { cta_url: (e.target as HTMLInputElement).value })}
                        class="w-full px-3 py-2 rounded-xl bg-stone-950/75 border border-white/10 text-xs text-white"
                      />
                    </label>

                    <label class="block space-y-1">
                      <span class="text-[11px] font-bold text-stone-400">バナー画像 URL</span>
                      <input
                        type="url"
                        value={promo.image_url || ''}
                        onInput={(e) => updateItem(idx, { image_url: (e.target as HTMLInputElement).value })}
                        class="w-full px-3 py-2 rounded-xl bg-stone-950/75 border border-white/10 text-xs text-white"
                      />
                    </label>

                    <div class="flex items-center justify-between pt-1">
                      {promo.cta_url && promo.cta_url.startsWith('http') ? (
                        <a
                          href={promo.cta_url}
                          target="_blank"
                          rel="noopener noreferrer"
                          class="inline-flex items-center gap-1 text-xs text-sky-400 hover:underline"
                        >
                          <span>リンク確認</span>
                          <Icon icon={ExternalLink} class="w-3 h-3" />
                        </a>
                      ) : (
                        <span />
                      )}

                      <div class="flex items-center gap-2">
                        <button
                          type="button"
                          onClick={() => handleDelete(idx)}
                          class="flex items-center gap-1 px-2.5 py-1.5 rounded-xl bg-rose-500/15 hover:bg-rose-500/25 border border-rose-500/30 text-xs font-bold text-rose-300"
                        >
                          <Icon icon={Trash2} class="w-3.5 h-3.5" />
                          <span>削除</span>
                        </button>
                        <button
                          type="button"
                          onClick={() => setExpandedId(null)}
                          class="flex items-center gap-1 px-2.5 py-1.5 rounded-xl bg-white/5 hover:bg-white/10 border border-white/10 text-xs font-bold text-stone-200"
                        >
                          <Icon icon={Check} class="w-3.5 h-3.5" />
                          <span>閉じる</span>
                        </button>
                      </div>
                    </div>
                  </div>
                )}
              </div>
            );
          })}
        </div>
      )}
    </div>
  );
}
