(function () {
  'use strict';

  const DEBOUNCE_MS = 1500;
  const extractor = globalThis.TaiteExtractor;
  if (!extractor) {
    return;
  }

  let cachedGroups = [];
  let autoCollectEnabled = true;
  let debounceTimer = null;
  let lastPath = location.pathname;

  function collectCandidateLinksFromDOM() {
    const anchors = document.querySelectorAll('article a[href*="/status/"]');
    const links = [];
    for (const a of anchors) {
      const href = a.getAttribute('href') || '';
      const hasTimeChild = a.querySelector('time') !== null;
      links.push({ href, hasTimeChild });
    }
    return links;
  }

  function getCurrentTarget() {
    return extractor.matchTargetProfilePath(location.pathname, cachedGroups);
  }

  function scanAndSend(manual) {
    const target = getCurrentTarget();
    if (!target) {
      return { matched: false, count: 0 };
    }
    const links = collectCandidateLinksFromDOM();
    const entries = extractor.extractOwnStatusURLsFromLinks(links, target.xAccount);
    if (entries.length === 0) {
      return { matched: true, groupId: target.groupId, count: 0 };
    }

    chrome.runtime.sendMessage({
      type: 'SUBMIT_URLS',
      groupId: target.groupId,
      xAccount: target.xAccount,
      urls: entries.map((e) => e.url),
      manual: Boolean(manual),
    }).catch(() => {
      // Extension context may be invalidated during reload
    });

    return { matched: true, groupId: target.groupId, count: entries.length };
  }

  function scheduleAutoScan() {
    if (!autoCollectEnabled) {
      return;
    }
    if (!getCurrentTarget()) {
      return;
    }
    if (debounceTimer !== null) {
      clearTimeout(debounceTimer);
    }
    debounceTimer = setTimeout(() => {
      debounceTimer = null;
      scanAndSend(false);
    }, DEBOUNCE_MS);
  }

  async function refreshConfigFromBackground() {
    try {
      const resp = await chrome.runtime.sendMessage({ type: 'GET_CONTENT_CONFIG' });
      if (resp && resp.ok) {
        cachedGroups = Array.isArray(resp.groups) ? resp.groups : [];
        autoCollectEnabled = resp.autoCollect !== false;
        scheduleAutoScan();
      }
    } catch {
      // Ignore transient startup errors
    }
  }

  // Listen for manual trigger from popup (via Service Worker or direct tab message)
  chrome.runtime.onMessage.addListener((message, _sender, sendResponse) => {
    if (!message || typeof message.type !== 'string') {
      return false;
    }
    if (message.type === 'MANUAL_SCAN') {
      if (Array.isArray(message.groups) && message.groups.length > 0) {
        cachedGroups = message.groups;
      }
      const res = scanAndSend(true);
      sendResponse({ ok: true, ...res });
      return false;
    }
    if (message.type === 'CONFIG_UPDATED') {
      if (Array.isArray(message.groups)) {
        cachedGroups = message.groups;
      }
      if (typeof message.autoCollect === 'boolean') {
        autoCollectEnabled = message.autoCollect;
      }
      scheduleAutoScan();
      sendResponse({ ok: true });
      return false;
    }
    return false;
  });

  // Observe dynamic tweet loading & SPA route changes on x.com
  const observer = new MutationObserver(() => {
    if (location.pathname !== lastPath) {
      lastPath = location.pathname;
    }
    scheduleAutoScan();
  });

  observer.observe(document.body || document.documentElement, {
    childList: true,
    subtree: true,
  });

  refreshConfigFromBackground();
})();
