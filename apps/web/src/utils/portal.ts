import type { ScheduleData, Session } from '../types/schedule.ts';
import { getDayOfWeekStr, isSessionPast, resolveNextSession } from './date.ts';

export interface NextEventPreview {
  date: string;
  title: string;
  venue: string;
}

export const PENDING_NEXT_EVENT: NextEventPreview = {
  date: '予定未定',
  title: '次回予定調整中',
  venue: '',
};

export const LOADING_NEXT_EVENT: NextEventPreview = {
  date: '確認中',
  title: 'スケジュール読み込み中',
  venue: '',
};

/** Formats MM/DD (曜) from a YYYY-MM-DD date string. */
export function formatShortPortalDate(dateStr: string): string {
  const parts = dateStr.split('-');
  if (parts.length !== 3) return dateStr;
  const month = parseInt(parts[1], 10);
  const day = parseInt(parts[2], 10);
  if (isNaN(month) || isNaN(day)) return dateStr;
  const dow = getDayOfWeekStr(dateStr);
  return `${month}/${day} (${dow})`;
}

/** Derives the next upcoming (or active today) live session preview for the group portal. */
export function deriveNextEventPreview(
  doc: Partial<ScheduleData> | null | undefined,
  nowDate = new Date(),
): NextEventPreview {
  const sessions = Array.isArray(doc?.sessions) ? (doc.sessions as Session[]) : [];
  const next = resolveNextSession(sessions, doc?.current_next_id, nowDate);
  if (!next || isSessionPast(next, nowDate)) {
    return PENDING_NEXT_EVENT;
  }
  return {
    date: formatShortPortalDate(next.date),
    title: next.title || 'ライブ予定',
    venue: next.venue?.name || '',
  };
}
