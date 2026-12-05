/**
 * Group & Multi-Tenant App Configuration
 * Enables Ribbon Clock to scale across multiple idol groups and subdomains (*.iorin.net)
 * with isolated data endpoints, themes, and storage partitions.
 */

export interface GroupTheme {
  primary: string; // Tailwind color token or CSS color
  accent: string;
}

export interface GroupConfig {
  id: string;
  name: string;
  shortName: string;
  logoText?: string;
  heroImage?: string;
  dataUrl: string;
  fallbackDataUrl: string;
  storagePrefix: string;
  theme: GroupTheme;
}

export const DEFAULT_GROUP_ID = 'ribonclock';

// 後方互換エイリアスマップ (旧識別子 rincent などを ribonclock にマッピング)
export const GROUP_ALIASES: Record<string, string> = {
  rincent: 'ribonclock',
};

export const REGISTERED_GROUPS: Record<string, GroupConfig> = {
  ribonclock: {
    id: 'ribonclock',
    name: 'リボンクロック',
    shortName: 'リボクロ',
    logoText: '🎀',
    heroImage: 'https://pbs.twimg.com/media/HVi3dC9bsAAinY6?format=jpg&name=large',
    dataUrl: 'data/groups/ribonclock/schedule.json',
    fallbackDataUrl: 'data/groups/ribonclock/schedule.json',
    storagePrefix: 'ribonclock_',
    theme: {
      primary: 'rose',
      accent: 'sky',
    },
  },
  dollykiss: {
    id: 'dollykiss',
    name: 'Dolly Kiss',
    shortName: 'ドリキス',
    logoText: '🎀',
    heroImage: 'https://pbs.twimg.com/media/HVumF5haAAAHcXU.jpg?name=large',
    dataUrl: 'data/groups/dollykiss/schedule.json',
    fallbackDataUrl: 'data/groups/dollykiss/schedule.json',
    storagePrefix: 'dollykiss_',
    theme: {
      primary: 'pink',
      accent: 'purple',
    },
  },
  level7: {
    id: 'level7',
    name: 'LEVEL7',
    shortName: 'LEVEL7',
    logoText: 'L7',
    heroImage: 'https://attachments.timetreeapp.com/public_calendar/6e78/2026-04-30/0-1777544341474.jpg',
    dataUrl: 'data/groups/level7/schedule.json',
    fallbackDataUrl: 'data/groups/level7/schedule.json',
    storagePrefix: 'level7_',
    theme: {
      primary: 'cyan',
      accent: 'violet',
    },
  },
};

/**
 * Resolves a group identifier, taking backward compatibility aliases into account.
 */
export function resolveGroupId(rawId?: string | null): string | undefined {
  if (!rawId) return undefined;
  const normalized = rawId.toLowerCase();
  const aliased = GROUP_ALIASES[normalized] || normalized;
  return REGISTERED_GROUPS[aliased] ? aliased : undefined;
}

/**
 * Resolves a registered group ID from a request hostname, stripping an optional
 * "stg-" prefix used by UI-only staging hosts (e.g. stg-ribonclock.iorin.net).
 */
export function resolveSubdomainGroupId(hostname: string): string | undefined {
  const parts = hostname.trim().split('.');
  if (parts.length < 3) return undefined;
  const sub = parts[0].toLowerCase().replace(/^stg-/, '');
  return resolveGroupId(sub);
}

/**
 * Resolves active group configuration dynamically:
 * 1. Checks URL search query (?group=xxx)
 * 2. Checks subdomain (e.g. ribonclock.iorin.net or stg-ribonclock.iorin.net -> ribonclock)
 * 3. Falls back to DEFAULT_GROUP_ID ('ribonclock')
 */
export function resolveCurrentGroup(urlLocation?: { hostname: string; search: string }): GroupConfig {
  const loc = urlLocation || (typeof window !== 'undefined' && window.location ? window.location : null);
  if (loc) {
    try {
      // 1. Query parameter
      const params = new URLSearchParams(loc.search || '');
      const groupParam = params.get('group');
      const resolvedFromParam = resolveGroupId(groupParam);
      if (resolvedFromParam && REGISTERED_GROUPS[resolvedFromParam]) {
        return REGISTERED_GROUPS[resolvedFromParam];
      }

      // 2. Subdomain check (e.g. <subdomain>.iorin.net or stg-<subdomain>.iorin.net)
      const resolvedFromSub = resolveSubdomainGroupId(loc.hostname || '');
      if (resolvedFromSub && REGISTERED_GROUPS[resolvedFromSub]) {
        return REGISTERED_GROUPS[resolvedFromSub];
      }
    } catch {
      // Fallback on any parser error
    }
  }

  return REGISTERED_GROUPS[DEFAULT_GROUP_ID];
}

/**
 * Determines whether the app should render the multi-tenant portal view:
 * 1. Hostname is taite.iorin.net
 * 2. Query param ?view=portal is present
 * 3. Hostname has no group subdomain (e.g. localhost) and ?group= is not provided
 */
export function isPortalMode(urlLocation?: { hostname: string; search: string }): boolean {
  const loc = urlLocation || (typeof window !== 'undefined' ? window.location : null);
  if (!loc) return false;

  const hostname = (loc.hostname || '').toLowerCase();
  if (hostname === 'taite.iorin.net') {
    return true;
  }

  const searchParams = new URLSearchParams(loc.search || '');
  if (searchParams.get('view') === 'portal') {
    return true;
  }

  const hasGroupParam = Boolean(searchParams.get('group'));
  if (!hasGroupParam) {
    const hasRegisteredSubdomain = Boolean(resolveSubdomainGroupId(hostname));
    if (!hasRegisteredSubdomain) {
      return true;
    }
  }

  return false;
}
