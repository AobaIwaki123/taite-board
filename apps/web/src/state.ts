/**
 * Application Data Fetching and Local Cache Management
 */

import type { ScheduleData } from './types/schedule';
import { resolveCurrentGroup, GroupConfig } from './config/group';
import { extractPromotionsPayload, resolvePromotionsUrl } from './utils/promotions';

export interface LoadScheduleResult {
  data: ScheduleData;
  isFallback: boolean;
  group: GroupConfig;
}

export async function loadScheduleData(customGroup?: GroupConfig): Promise<LoadScheduleResult> {
  const group = customGroup || resolveCurrentGroup();
  const cacheKey = `${group.storagePrefix}cached_schedule`;

  // Purge any residual telemetry keys for privacy governance (Zero Telemetry)
  try {
    localStorage.removeItem('taite_visitor_id');
    localStorage.removeItem('taite_visit_count');
    localStorage.removeItem('taite_telemetry_logs');
    localStorage.removeItem('taite_telemetry_endpoint');
  } catch {
    // ignore
  }

  let data: ScheduleData | null = null;
  let isFallback = false;

  try {
    const ts = Date.now();
    // group.dataUrl と独立 promotions.json を並行取得 (promotions.json 不在時は schedule.json 内に後方互換フォールバック)
    const [scheduleResInitial, promoRes] = await Promise.all([
      fetch(`${group.dataUrl}?t=${ts}`).catch(() => null),
      fetch(`${resolvePromotionsUrl(group)}?t=${ts}`).catch(() => null),
    ]);

    let res = scheduleResInitial;
    if (!res || !res.ok) {
      res = await fetch(`${group.fallbackDataUrl}?t=${ts}`).catch(() => null);
    }
    if (res && res.ok) {
      data = (await res.json()) as ScheduleData;
      if (promoRes && promoRes.ok) {
        try {
          const promoJson = await promoRes.json();
          const independentPromos = extractPromotionsPayload(promoJson);
          if (independentPromos !== null) {
            data.promotions = independentPromos;
          }
        } catch {
          // Keep schedule.json promotions fallback if promotions.json is malformed
        }
      }
      try {
        localStorage.setItem(cacheKey, JSON.stringify(data));
      } catch {
        // ignore
      }
    } else {
      throw new Error('Network response not ok');
    }
  } catch (e) {
    console.warn('Network load failed, falling back to local cache', e);
    isFallback = true;
    try {
      const cached = localStorage.getItem(cacheKey);
      if (cached) {
        data = JSON.parse(cached) as ScheduleData;
      }
    } catch {
      // ignore
    }
  }

  if (!data) {
    throw new Error('Fatal: No schedule data available');
  }

  return { data, isFallback, group };
}
