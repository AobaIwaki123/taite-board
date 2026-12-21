(function (root) {
  'use strict';

  const STRICT_STATUS_URL_RE = /^https:\/\/x\.com\/([A-Za-z0-9_]+)\/status\/(\d+)$/;
  const PATH_STATUS_RE = /^\/([A-Za-z0-9_]+)\/status\/(\d+)(?:\/.*)?$/;
  const PROFILE_PATH_RE = /^\/([A-Za-z0-9_]+)(?:\/media)?\/?$/;

  /**
   * Resolves the target group entry if pathname matches a registered group's X profile or /media page.
   * Returns { groupId, xAccount } or null.
   */
  function matchTargetProfilePath(pathname, groups) {
    if (typeof pathname !== 'string' || !Array.isArray(groups)) {
      return null;
    }
    const m = PROFILE_PATH_RE.exec(pathname.trim());
    if (!m) {
      return null;
    }
    const pathAccountLower = m[1].toLowerCase();
    for (const g of groups) {
      if (!g || typeof g.xAccount !== 'string' || typeof g.groupId !== 'string') {
        continue;
      }
      const acct = g.xAccount.replace(/^@/, '').trim();
      if (acct && acct.toLowerCase() === pathAccountLower) {
        return { groupId: g.groupId, xAccount: acct };
      }
    }
    return null;
  }

  /**
   * Normalizes a relative or absolute X status URL for a specific target account.
   * Strips query parameters, hash fragments, and trailing paths (e.g. /photo/1).
   * Returns { url, statusId } if the URL belongs to targetAccount (case-insensitive), else null.
   */
  function normalizeOwnStatusURL(rawHref, targetAccount) {
    if (typeof rawHref !== 'string' || typeof targetAccount !== 'string') {
      return null;
    }
    const cleanTarget = targetAccount.replace(/^@/, '').trim();
    if (!cleanTarget) {
      return null;
    }

    let pathname = '';
    try {
      const parsed = new URL(rawHref, 'https://x.com');
      if (parsed.hostname !== 'x.com' && parsed.hostname !== 'www.x.com' && parsed.hostname !== 'twitter.com') {
        return null;
      }
      pathname = parsed.pathname;
    } catch {
      return null;
    }

    const m = PATH_STATUS_RE.exec(pathname);
    if (!m) {
      return null;
    }
    const urlAccount = m[1];
    const statusId = m[2];
    if (urlAccount.toLowerCase() !== cleanTarget.toLowerCase()) {
      return null;
    }
    return {
      url: `https://x.com/${cleanTarget}/status/${statusId}`,
      statusId,
    };
  }

  /**
   * Strict validator used on the trusted Service Worker boundary.
   */
  function isValidCanonicalStatusURL(rawUrl) {
    return typeof rawUrl === 'string' && STRICT_STATUS_URL_RE.test(rawUrl);
  }

  const IGNORED_STATUS_SUBPATH_RE = /\/status\/\d+\/(?:analytics|quotes|retweets|likes|hidden)(?:\/|$)/i;

  /**
   * Extracts own-post status URLs from an array of anchor-like objects ({ href, hasTimeChild }).
   * Prefers anchors wrapping a <time> element (standard timeline cards) whose account matches targetAccount.
   * When no <time> anchors are present (e.g. X /media grid or changed DOM), falls back to matching
   * own-account status links (excluding analytics/engagement subpaths).
   */
  function extractOwnStatusURLsFromLinks(links, targetAccount) {
    if (!Array.isArray(links)) {
      return [];
    }
    const collect = (requireTime) => {
      const seen = new Set();
      const out = [];
      for (const link of links) {
        if (!link) continue;
        if (requireTime && !link.hasTimeChild) {
          continue;
        }
        if (!requireTime && typeof link.href === 'string' && IGNORED_STATUS_SUBPATH_RE.test(link.href)) {
          continue;
        }
        const norm = normalizeOwnStatusURL(link.href, targetAccount);
        if (!norm || seen.has(norm.statusId)) {
          continue;
        }
        seen.add(norm.statusId);
        out.push(norm);
      }
      return out;
    };

    const strict = collect(true);
    if (strict.length > 0) {
      return strict;
    }
    return collect(false);
  }

  /**
   * Computes unsent status entries against an existing sent-ID list and returns
   * the new entries plus the updated ring buffer capped at maxKeep.
   */
  function filterUnsentStatuses(entries, sentIds, maxKeep) {
    const cap = typeof maxKeep === 'number' && maxKeep > 0 ? maxKeep : 200;
    const existing = Array.isArray(sentIds) ? sentIds : [];
    const sentSet = new Set(existing);
    const unsent = [];
    const nextIds = existing.slice();

    for (const item of entries || []) {
      if (!item || !item.statusId || sentSet.has(item.statusId)) {
        continue;
      }
      sentSet.add(item.statusId);
      unsent.push(item);
      nextIds.push(item.statusId);
    }

    const trimmed = nextIds.length > cap ? nextIds.slice(nextIds.length - cap) : nextIds;
    return { unsent, nextSentIds: trimmed };
  }

  /**
   * Splits an array into fixed-size chunks.
   */
  function chunkArray(items, chunkSize) {
    const size = typeof chunkSize === 'number' && chunkSize > 0 ? Math.floor(chunkSize) : 10;
    if (!Array.isArray(items) || items.length === 0) {
      return [];
    }
    const out = [];
    for (let i = 0; i < items.length; i += size) {
      out.push(items.slice(i, i + size));
    }
    return out;
  }

  const api = {
    matchTargetProfilePath,
    normalizeOwnStatusURL,
    isValidCanonicalStatusURL,
    extractOwnStatusURLsFromLinks,
    filterUnsentStatuses,
    chunkArray,
  };

  if (typeof module !== 'undefined' && module.exports) {
    module.exports = api;
  }
  if (root) {
    root.TaiteExtractor = api;
  }
})(typeof globalThis !== 'undefined' ? globalThis : this);
