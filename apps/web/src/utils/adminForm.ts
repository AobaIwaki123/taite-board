import { formatTicketPricesInput } from './ticket.ts';
import type { IntakeTicketPrice } from './ticket.ts';

export interface IntakeCandidate {
  title?: string;
  date?: string;
  venue_raw?: string;
  live_start_raw?: string;
  live_end_raw?: string;
  benefit_start_raw?: string;
  benefit_end_raw?: string;
  benefit_booth_raw?: string;
  admission_bonus?: string;
  ticket_url?: string;
  ticket_prices?: IntakeTicketPrice[];
  photo_song?: string;
  photo_song_number?: number;
  photo_device?: string;
  special_notes?: string;
  event_status?: string;
  is_patch?: boolean;
  image_indices?: number[];
}

export interface IntakeItem {
  source?: string;
  source_id?: string;
  url?: string;
  author?: string;
  text?: string;
  images?: string[];
  needs_ai?: boolean;
  candidate?: IntakeCandidate;
  candidates?: IntakeCandidate[];
}

export interface AdminSessionSummary {
  id: string;
  date: string;
  title: string;
  venue: string;
  live_start?: string;
  live_end?: string;
  benefit_start?: string;
  benefit_end?: string;
  booth?: string;
  ticket_url?: string;
  ticket_prices?: IntakeTicketPrice[];
  admission_bonus?: string;
  photo_rule?: string;
  photo_song?: string;
  photo_song_number?: number;
  photo_device?: string;
  special_notes?: string;
  images?: string[];
}

export interface QueueForm {
  title: string;
  date: string;
  venue: string;
  liveStart: string;
  liveEnd: string;
  benefitStart: string;
  benefitEnd: string;
  booth: string;
  bonus: string;
  ticketUrl: string;
  ticketPrices: string;
  photoSong: string;
  photoSongNumber: string;
  photoDevice: string;
  notes: string;
  targetSessionId: string;
  overwrite: boolean;
  isPatch: boolean;
}

const TICKET_URL_PATTERN =
  /https?:\/\/(?:[\w-]+\.)?(?:livepocket\.jp|tiget\.net|t-dv\.com|ticketdive\.com|eplus\.jp|ticketvillage\.jp|pia\.jp|l-tike\.com|buzz-ticket\.com)\/[^\s)\]>」』"']+/i;

const NON_TITLE_LINE_KEYWORDS = [
  '撮影',
  '撮可',
  '入場特典',
  'お目当て特典',
  '指名入場特典',
  '動員特典',
  '来場特典',
  '新規特典',
  '特典情報',
  'プレゼント',
  '明日のライブ',
  '次回LIVE',
  '次回のライブ',
  '前売りチケット',
  '予定枚数終了',
  '当日券',
  'チケット販売',
  'ご来場',
  'お待ちして',
  'ありがとうございま',
];

export function cleanTitleText(raw: string): string {
  return raw
    .replace(/^[🎀✨🎂🤍🕰️\s]+|[🎀✨🎂🤍🕰️\s]+$/g, '')
    .replace(/[『』｢｣]/g, '')
    .trim();
}

export function isUnsafeFallbackTitleLine(line: string): boolean {
  const t = line.trim();
  if (!t || t.startsWith('/') || t.startsWith('\\') || t.startsWith('#') || t.startsWith('※') || t.startsWith('🎁') || t.startsWith('http')) {
    return true;
  }
  if (NON_TITLE_LINE_KEYWORDS.some((kw) => t.includes(kw))) {
    return true;
  }
  return t.endsWith('、') || t.endsWith('。') || t.endsWith('ください') || t.endsWith('方に');
}

export function emptyQueueForm(): QueueForm {
  return {
    title: '',
    date: '',
    venue: '',
    liveStart: '',
    liveEnd: '',
    benefitStart: '',
    benefitEnd: '',
    booth: '',
    bonus: '',
    ticketUrl: '',
    ticketPrices: '',
    photoSong: '',
    photoSongNumber: '',
    photoDevice: '',
    notes: '',
    targetSessionId: '',
    overwrite: false,
    isPatch: false,
  };
}

export function deriveFormFromItem(item: IntakeItem): QueueForm {
  const c = item.candidate || {};
  const text = item.text || '';
  const lines = text
    .split('\n')
    .map((l) => l.trim())
    .filter(Boolean);

  const isPatch = Boolean(
    c.is_patch ||
      (!c.title &&
        !c.live_start_raw &&
        !c.venue_raw &&
        (c.admission_bonus || c.photo_song || c.special_notes)),
  );

  // Never hallucinate a title out of prose on admission-bonus / ticket / photo patch posts.
  const rawTitle = isPatch
    ? c.title || ''
    : c.title ||
      lines.find(
        (l) =>
          (l.includes('『') || l.includes('｢') || l.includes('Vol') || l.includes('SP')) &&
          !isUnsafeFallbackTitleLine(l),
      ) ||
      lines.find((l) => !isUnsafeFallbackTitleLine(l)) ||
      '';

  const fallbackBonus =
    lines.find(
      (l) =>
        !l.includes('特典会') &&
        !l.includes('撮影') &&
        (l.includes('入場特典') || l.includes('お目当て特典') || l.includes('新規特典')),
    ) || '';

  const ticketMatch = text.match(TICKET_URL_PATTERN);

  return {
    title: cleanTitleText(rawTitle),
    date: c.date || '',
    venue: c.venue_raw || '',
    liveStart: c.live_start_raw || '',
    liveEnd: c.live_end_raw || '',
    benefitStart: c.benefit_start_raw || '',
    benefitEnd: c.benefit_end_raw || '',
    booth: c.benefit_booth_raw || '',
    bonus: c.admission_bonus || fallbackBonus,
    ticketUrl: c.ticket_url || (ticketMatch ? ticketMatch[0] : ''),
    ticketPrices: formatTicketPricesInput(c.ticket_prices),
    photoSong: c.photo_song || '',
    photoSongNumber: c.photo_song_number ? String(c.photo_song_number) : '',
    photoDevice: c.photo_device || '',
    notes: c.special_notes || '',
    targetSessionId: '',
    overwrite: false,
    isPatch,
  };
}

export function shouldUsePatchEndpoint(
  f: QueueForm,
  existingSameDateCount: number,
): boolean {
  if (!f.isPatch || f.overwrite) {
    return false;
  }
  if (f.title.trim() || f.venue.trim() || f.liveStart.trim()) {
    return false;
  }
  return Boolean(f.targetSessionId.trim()) || existingSameDateCount > 0;
}

function cleanTimeValue(v?: string): string {
  const trimmed = (v || '').trim();
  return trimmed === '--:--' ? '' : trimmed;
}

export function formFromExistingSession(s: AdminSessionSummary): QueueForm {
  return {
    title: s.title || '',
    date: s.date || '',
    venue: s.venue || '',
    liveStart: cleanTimeValue(s.live_start),
    liveEnd: cleanTimeValue(s.live_end),
    benefitStart: cleanTimeValue(s.benefit_start),
    benefitEnd: cleanTimeValue(s.benefit_end),
    booth: s.booth || '',
    bonus: s.admission_bonus || '',
    ticketUrl: s.ticket_url || '',
    ticketPrices: formatTicketPricesInput(s.ticket_prices),
    photoSong: s.photo_song || '',
    photoSongNumber: s.photo_song_number ? String(s.photo_song_number) : '',
    photoDevice: s.photo_device || '',
    notes: s.special_notes || '',
    targetSessionId: s.id,
    overwrite: true,
    isPatch: false,
  };
}
