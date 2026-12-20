import type { GroupConfig } from '../config/group';
import type { Promotion } from '../types/schedule';

export function resolvePromotionsUrl(group: Pick<GroupConfig, 'id'>): string {
  return `data/groups/${group.id}/promotions.json`;
}

export function extractPromotionsPayload(raw: unknown): Promotion[] | null {
  if (Array.isArray(raw)) {
    return raw as Promotion[];
  }
  if (raw && typeof raw === 'object' && Array.isArray((raw as { promotions?: unknown }).promotions)) {
    return (raw as { promotions: Promotion[] }).promotions;
  }
  return null;
}
