(function () {
  'use strict';

  const CONTENT_VERSION = 4;
  if (globalThis.__taiteContentVersion === CONTENT_VERSION) {
    return;
  }
  globalThis.__taiteContentVersion = CONTENT_VERSION;

  const DEBOUNCE_MS = 1500;
  const DEFAULT_SCROLL_STEPS = 6;
  const SCROLL_STEP_PX = 1500;
  const SCROLL_WAIT_MS = 1200;

  const extractor = globalThis.TaiteExtractor;
  if (!extractor) {
    return;
  }

  let cachedGroups = [];
  let autoCollectEnabled = true;
  let debounceTimer = null;
  let isAutoScrolling = false;
  let lastPath = location.pathname;

  function sleep(ms) {
    return new Promise((resolve) => setTimeout(resolve, ms));
  }

  function collectCandidateLinksFromDOM() {
    const scope =
      document.querySelector('[data-testid="primaryColumn"]') ||
      document.querySelector('main') ||
      document;
    const anchors = scope.querySelectorAll('a[href*="/status/"]');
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
      return { matched: true, groupId: target.groupId, count: 0, domAnchors: links.length };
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

  async function autoScrollAndCollect(steps) {
    const target = getCurrentTarget();
    if (!target) {
      return { matched: false, count: 0, stepsDone: 0 };
    }
    if (isAutoScrolling) {
      return { matched: true, groupId: target.groupId, busy: true, count: 0, stepsDone: 0 };
    }

    const totalSteps = typeof steps === 'number' && steps > 0 ? Math.min(steps, 15) : DEFAULT_SCROLL_STEPS;
    isAutoScrolling = true;
    if (debounceTimer !== null) {
      clearTimeout(debounceTimer);
      debounceTimer = null;
    }

    const collectedById = new Map();
    const harvest = () => {
      const links = collectCandidateLinksFromDOM();
      const entries = extractor.extractOwnStatusURLsFromLinks(links, target.xAccount);
      for (const e of entries) {
        if (!collectedById.has(e.statusId)) {
          collectedById.set(e.statusId, e.url);
        }
      }
    };

    let stepsDone = 0;
    let stagnantRounds = 0;
    try {
      harvest();
      for (let i = 0; i < totalSteps; i++) {
        const beforeCount = collectedById.size;
        const beforeY = window.scrollY;
        window.scrollBy({ top: SCROLL_STEP_PX, behavior: 'smooth' });
        await sleep(SCROLL_WAIT_MS);
        stepsDone++;
        harvest();

        const moved = Math.abs(window.scrollY - beforeY) > 20;
        const grew = collectedById.size > beforeCount;
        if (!moved && !grew) {
          stagnantRounds++;
          if (stagnantRounds >= 2) {
            break;
          }
        } else {
          stagnantRounds = 0;
        }
      }
    } finally {
      isAutoScrolling = false;
    }

    const urls = Array.from(collectedById.values());
    if (urls.length > 0) {
      chrome.runtime.sendMessage({
        type: 'SUBMIT_URLS',
        groupId: target.groupId,
        xAccount: target.xAccount,
        urls,
        manual: true,
      }).catch(() => {});
    }

    return {
      matched: true,
      groupId: target.groupId,
      count: urls.length,
      stepsDone,
    };
  }

  function scheduleAutoScan() {
    if (!autoCollectEnabled || isAutoScrolling) {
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
      if (!isAutoScrolling) {
        scanAndSend(false);
      }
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
    if (message.type === 'AUTO_SCROLL_COLLECT') {
      if (Array.isArray(message.groups) && message.groups.length > 0) {
        cachedGroups = message.groups;
      }
      const target = getCurrentTarget();
      if (!target) {
        sendResponse({ ok: true, matched: false, started: false });
        return false;
      }
      if (isAutoScrolling) {
        sendResponse({ ok: true, matched: true, busy: true, groupId: target.groupId });
        return false;
      }
      // Respond immediately so the MV3 message port never times out during multi-second scrolling.
      sendResponse({ ok: true, matched: true, started: true, groupId: target.groupId });
      autoScrollAndCollect(message.steps).catch(() => {});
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
