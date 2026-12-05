import { useState } from 'preact/hooks';
import { Icon } from './Icon';
import { RefreshCw, Sparkles } from '../utils/icons';
import type { AdminSessionSummary } from '../utils/adminForm';

interface AdminSessionsTabProps {
  sessions: AdminSessionSummary[];
  sessionsLoading: boolean;
  reconciling: boolean;
  reconcileMsg: string | null;
  onRunReconcile: (dryRun: boolean) => void;
  onReload: () => void;
  onEditSession: (session: AdminSessionSummary) => void;
  onDeleteSession: (session: AdminSessionSummary) => Promise<void>;
  onRemoveImage: (sessionId: string, imageUrl: string) => Promise<void>;
}

function formatTimeRange(start?: string, end?: string): string {
  const s = (start || '').trim();
  const e = (end || '').trim();
  if (!s || s === '--:--') return '--:--';
  if (!e || e === '--:--') return s;
  return `${s}-${e}`;
}

export function AdminSessionsTab({
  sessions,
  sessionsLoading,
  reconciling,
  reconcileMsg,
  onRunReconcile,
  onReload,
  onEditSession,
  onDeleteSession,
  onRemoveImage,
}: AdminSessionsTabProps) {
  const [busyKey, setBusyKey] = useState<string | null>(null);
  const [expandedImagesId, setExpandedImagesId] = useState<string | null>(null);

  return (
    <div class="space-y-2.5">
      <div class="flex items-center justify-between gap-2">
        <span class="text-xs font-bold text-stone-400">公開中 {sessions.length}件</span>
        <div class="flex items-center gap-2">
          <button
            type="button"
            disabled={reconciling}
            onClick={() => onRunReconcile(true)}
            class="px-2.5 py-1.5 rounded-xl bg-white/5 hover:bg-white/10 border border-white/10 text-xs font-bold text-stone-200 disabled:opacity-50"
          >
            重複試算
          </button>
          <button
            type="button"
            disabled={reconciling}
            onClick={() => onRunReconcile(false)}
            class="inline-flex items-center gap-1 px-2.5 py-1.5 rounded-xl bg-sky-500/20 hover:bg-sky-500/30 border border-sky-500/40 text-xs font-bold text-sky-300 disabled:opacity-50"
          >
            <Icon icon={Sparkles} class="w-3.5 h-3.5" />
            名寄せ実行
          </button>
          <button
            type="button"
            onClick={onReload}
            class="p-1.5 rounded-xl bg-white/5 border border-white/10 text-stone-300"
            aria-label="再読み込み"
          >
            <Icon
              icon={RefreshCw}
              class={`w-3.5 h-3.5 ${sessionsLoading ? 'animate-spin' : ''}`}
            />
          </button>
        </div>
      </div>

      {reconcileMsg && (
        <p class="text-xs text-stone-200 bg-stone-900 border border-white/10 rounded-xl p-2.5">
          {reconcileMsg}
        </p>
      )}

      {sessions
        .slice()
        .reverse()
        .map((s) => {
          const images = s.images || [];
          const imagesOpen = expandedImagesId === s.id;
          return (
            <div key={s.id} class="soft-card rounded-2xl p-3 space-y-2">
              <div class="flex items-center justify-between gap-2 text-xs text-sky-400 font-bold">
                <span>
                  {s.date} <span class="text-stone-500 font-normal">({s.id})</span>
                </span>
                <span>{formatTimeRange(s.live_start, s.live_end)}</span>
              </div>
              <p class="text-sm font-bold text-white leading-snug">{s.title}</p>
              <p class="text-xs text-stone-400">{s.venue}</p>
              {(s.admission_bonus || s.photo_rule) && (
                <p class="text-xs text-stone-300">
                  {[s.admission_bonus, s.photo_rule].filter(Boolean).join(' / ')}
                </p>
              )}

              <div class="flex flex-wrap items-center gap-2 pt-1">
                <button
                  type="button"
                  onClick={() => onEditSession(s)}
                  class="px-2.5 py-1 rounded-lg bg-amber-500/15 hover:bg-amber-500/25 border border-amber-500/35 text-xs font-bold text-amber-200"
                >
                  編集（読込）
                </button>
                {images.length > 0 && (
                  <button
                    type="button"
                    onClick={() => setExpandedImagesId(imagesOpen ? null : s.id)}
                    class="px-2.5 py-1 rounded-lg bg-white/5 hover:bg-white/10 border border-white/10 text-xs font-bold text-stone-300"
                  >
                    画像管理 ({images.length})
                  </button>
                )}
                <button
                  type="button"
                  disabled={busyKey === `del:${s.id}`}
                  onClick={async () => {
                    if (
                      typeof window !== 'undefined' &&
                      !window.confirm(`「${s.title}」(${s.date}) を公開スケジュールから削除しますか？`)
                    ) {
                      return;
                    }
                    setBusyKey(`del:${s.id}`);
                    try {
                      await onDeleteSession(s);
                    } finally {
                      setBusyKey(null);
                    }
                  }}
                  class="ml-auto px-2.5 py-1 rounded-lg bg-rose-500/15 hover:bg-rose-500/25 border border-rose-500/35 text-xs font-bold text-rose-300 disabled:opacity-50"
                >
                  {busyKey === `del:${s.id}` ? '削除中...' : '削除'}
                </button>
              </div>

              {imagesOpen && images.length > 0 && (
                <div class="grid grid-cols-3 gap-2 pt-2 border-t border-white/5">
                  {images.map((imgUrl, idx) => {
                    const key = `img:${s.id}:${idx}`;
                    return (
                      <div key={imgUrl} class="space-y-1">
                        <img
                          src={imgUrl}
                          alt={`添付画像 ${idx + 1}`}
                          class="w-full h-20 object-cover rounded-lg border border-white/10 bg-stone-900"
                        />
                        <button
                          type="button"
                          disabled={busyKey === key}
                          onClick={async () => {
                            if (
                              typeof window !== 'undefined' &&
                              !window.confirm(`添付画像 ${idx + 1} をこの公演から削除しますか？`)
                            ) {
                              return;
                            }
                            setBusyKey(key);
                            try {
                              await onRemoveImage(s.id, imgUrl);
                            } finally {
                              setBusyKey(null);
                            }
                          }}
                          class="w-full py-1 rounded-md bg-rose-500/15 hover:bg-rose-500/25 border border-rose-500/35 text-xs font-bold text-rose-300 disabled:opacity-50"
                        >
                          {busyKey === key ? '...' : '画像削除'}
                        </button>
                      </div>
                    );
                  })}
                </div>
              )}
            </div>
          );
        })}
    </div>
  );
}
