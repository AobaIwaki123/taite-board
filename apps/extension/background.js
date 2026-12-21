'use strict';

importScripts('extractor.js');

const API_BASE = 'https://ribonclock.iorin.net';
const GROUPS_CACHE_TTL_MS = 60 * 60 * 1000;
const MAX_SENT_IDS_PER_GROUP = 200;
const MAX_HISTORY_ITEMS = 20;
const SUBMIT_CHUNK_SIZE = 100;

// Serialize concurrent SUBMIT_URLS calls within an active worker lifetime to prevent GCS CAS 422 races.
let submitChain = Promise.resolve();

const STORAGE_KEYS = {
  REFRESH_TOKEN: 'taite_refresh_token',
  USER_ID: 'taite_user_id',
  SETTINGS: 'taite_settings',
  GROUPS_CACHE: 'taite_groups_cache',
  SENT_IDS: 'taite_sent_ids',
  HISTORY: 'taite_history',
};

const SESSION_KEYS = {
  ID_TOKEN: 'taite_id_token',
};

const DEFAULT_SETTINGS = {
  autoCollect: true,
  autoUpsert: true,
};

// Enforce TRUSTED_CONTEXTS-only access to chrome.storage.session
if (chrome.storage.session && typeof chrome.storage.session.setAccessLevel === 'function') {
  chrome.storage.session.setAccessLevel({ accessLevel: 'TRUSTED_CONTEXTS' }).catch(() => {});
}

async function getSettings() {
  const data = await chrome.storage.local.get(STORAGE_KEYS.SETTINGS);
  return { ...DEFAULT_SETTINGS, ...(data[STORAGE_KEYS.SETTINGS] || {}) };
}

async function saveSettings(patch) {
  const current = await getSettings();
  const next = { ...current, ...patch };
  await chrome.storage.local.set({ [STORAGE_KEYS.SETTINGS]: next });
  return next;
}

async function fetchGroupsRegistry(forceRefresh) {
  const cachedData = await chrome.storage.local.get(STORAGE_KEYS.GROUPS_CACHE);
  const cached = cachedData[STORAGE_KEYS.GROUPS_CACHE];
  const now = Date.now();
  if (!forceRefresh && cached && Array.isArray(cached.groups) && now - cached.fetchedAt < GROUPS_CACHE_TTL_MS) {
    return cached.groups;
  }

  const resp = await fetch(`${API_BASE}/data/groups.json`, {
    method: 'GET',
    credentials: 'omit',
    cache: 'no-store',
  });
  if (!resp.ok) {
    if (cached && Array.isArray(cached.groups)) {
      return cached.groups;
    }
    throw new Error(`groups.json fetch failed: HTTP ${resp.status}`);
  }
  const raw = await resp.json();
  const groups = [];
  if (raw && raw.groups && typeof raw.groups === 'object') {
    for (const [id, info] of Object.entries(raw.groups)) {
      if (!info || typeof info.x_account !== 'string') continue;
      const acct = info.x_account.replace(/^@/, '').trim();
      if (!acct) continue;
      groups.push({
        groupId: id,
        name: info.name || id,
        xAccount: acct,
      });
    }
  }
  await chrome.storage.local.set({
    [STORAGE_KEYS.GROUPS_CACHE]: { fetchedAt: now, groups },
  });
  return groups;
}

async function login(userId, password) {
  const resp = await fetch(`${API_BASE}/api/sync/login`, {
    method: 'POST',
    credentials: 'omit',
    headers: { 'Content-Type': 'application/json' },
    body: JSON.stringify({ user_id: userId, password }),
  });
  const body = await resp.json().catch(() => ({}));
  if (!resp.ok) {
    throw new Error(body.error || `Login failed (HTTP ${resp.status})`);
  }
  if (!body.id_token || !body.refresh_token) {
    throw new Error('Server response missing auth tokens');
  }
  if (body.role !== 'admin') {
    throw new Error('管理者権限 (admin ロール) のアカウントでログインしてください');
  }

  await chrome.storage.session.set({ [SESSION_KEYS.ID_TOKEN]: body.id_token });
  await chrome.storage.local.set({
    [STORAGE_KEYS.REFRESH_TOKEN]: body.refresh_token,
    [STORAGE_KEYS.USER_ID]: body.user_id || userId,
  });
  return { userId: body.user_id || userId, role: body.role };
}

async function logout() {
  await chrome.storage.session.remove(SESSION_KEYS.ID_TOKEN);
  await chrome.storage.local.remove([STORAGE_KEYS.REFRESH_TOKEN, STORAGE_KEYS.USER_ID]);
  await chrome.action.setBadgeText({ text: '' });
}

async function refreshIdToken() {
  const localData = await chrome.storage.local.get(STORAGE_KEYS.REFRESH_TOKEN);
  const refreshToken = localData[STORAGE_KEYS.REFRESH_TOKEN];
  if (!refreshToken) {
    throw new Error('ログインが必要です');
  }

  const resp = await fetch(`${API_BASE}/api/sync/refresh`, {
    method: 'POST',
    credentials: 'omit',
    headers: { 'Content-Type': 'application/json' },
    body: JSON.stringify({ refresh_token: refreshToken }),
  });
  const body = await resp.json().catch(() => ({}));
  if (!resp.ok || !body.id_token) {
    await logout();
    throw new Error(body.error || 'セッション期限切れのため再ログインが必要です');
  }

  await chrome.storage.session.set({ [SESSION_KEYS.ID_TOKEN]: body.id_token });
  if (body.refresh_token) {
    await chrome.storage.local.set({ [STORAGE_KEYS.REFRESH_TOKEN]: body.refresh_token });
  }
  return body.id_token;
}

async function getValidIdToken() {
  const sess = await chrome.storage.session.get(SESSION_KEYS.ID_TOKEN);
  if (sess[SESSION_KEYS.ID_TOKEN]) {
    return sess[SESSION_KEYS.ID_TOKEN];
  }
  return refreshIdToken();
}

async function authenticatedPost(path, payload) {
  let token = await getValidIdToken();
  const doPost = (bearer) =>
    fetch(`${API_BASE}${path}`, {
      method: 'POST',
      credentials: 'omit',
      headers: {
        'Content-Type': 'application/json',
        Authorization: `Bearer ${bearer}`,
      },
      body: JSON.stringify(payload),
    });

  let resp = await doPost(token);
  if (resp.status === 401) {
    token = await refreshIdToken();
    resp = await doPost(token);
  }
  const body = await resp.json().catch(() => ({}));
  if (!resp.ok) {
    throw new Error(body.error || `API error (HTTP ${resp.status})`);
  }
  return body;
}

async function authenticatedGet(path) {
  let token = await getValidIdToken();
  const doGet = (bearer) =>
    fetch(`${API_BASE}${path}`, {
      method: 'GET',
      credentials: 'omit',
      cache: 'no-store',
      headers: {
        Authorization: `Bearer ${bearer}`,
      },
    });

  let resp = await doGet(token);
  if (resp.status === 401) {
    token = await refreshIdToken();
    resp = await doGet(token);
  }
  const body = await resp.json().catch(() => ({}));
  if (!resp.ok) {
    throw new Error(body.error || `API error (HTTP ${resp.status})`);
  }
  return body;
}

async function appendHistory(entry) {
  const data = await chrome.storage.local.get(STORAGE_KEYS.HISTORY);
  const list = Array.isArray(data[STORAGE_KEYS.HISTORY]) ? data[STORAGE_KEYS.HISTORY] : [];
  list.unshift(entry);
  const trimmed = list.slice(0, MAX_HISTORY_ITEMS);
  await chrome.storage.local.set({ [STORAGE_KEYS.HISTORY]: trimmed });
  return trimmed;
}

async function handleSubmitURLs(message) {
  const run = async () => handleSubmitURLsSerialized(message);
  const next = submitChain.then(run, run);
  submitChain = next.catch(() => {});
  return next;
}

async function handleSubmitURLsSerialized(message) {
  const extractor = globalThis.TaiteExtractor;
  const groups = await fetchGroupsRegistry(false);
  const targetGroup = groups.find((g) => g.groupId === message.groupId);
  if (!targetGroup) {
    return { ok: false, error: 'Unknown group' };
  }

  const rawUrls = Array.isArray(message.urls) ? message.urls : [];
  const validatedEntries = [];
  const seen = new Set();
  for (const rawUrl of rawUrls) {
    if (!extractor.isValidCanonicalStatusURL(rawUrl)) {
      continue;
    }
    const norm = extractor.normalizeOwnStatusURL(rawUrl, targetGroup.xAccount);
    if (!norm || seen.has(norm.statusId)) {
      continue;
    }
    seen.add(norm.statusId);
    validatedEntries.push(norm);
  }

  if (validatedEntries.length === 0) {
    return { ok: true, submitted: 0, reason: 'no_valid_urls' };
  }

  const sentData = await chrome.storage.local.get(STORAGE_KEYS.SENT_IDS);
  const sentMap = sentData[STORAGE_KEYS.SENT_IDS] || {};
  const existingSent = Array.isArray(sentMap[targetGroup.groupId]) ? sentMap[targetGroup.groupId] : [];

  const { unsent, nextSentIds } = extractor.filterUnsentStatuses(
    validatedEntries,
    existingSent,
    MAX_SENT_IDS_PER_GROUP
  );

  if (unsent.length === 0 && !message.manual) {
    return { ok: true, submitted: 0, reason: 'all_already_sent' };
  }

  const toSend = unsent.length > 0 ? unsent : validatedEntries;
  const settings = await getSettings();

  // Check authentication before posting
  const localAuth = await chrome.storage.local.get(STORAGE_KEYS.REFRESH_TOKEN);
  if (!localAuth[STORAGE_KEYS.REFRESH_TOKEN]) {
    await chrome.action.setBadgeText({ text: '!' });
    await chrome.action.setBadgeBackgroundColor({ color: '#d97706' });
    await appendHistory({
      at: new Date().toISOString(),
      groupId: targetGroup.groupId,
      sent: 0,
      error: '未ログインのため送信できませんでした',
      ok: false,
    });
    return { ok: false, error: 'Not logged in' };
  }

  const chunks = extractor.chunkArray(toSend, SUBMIT_CHUNK_SIZE);
  let totalEnqueued = 0;
  let totalSkippedDuplicate = 0;
  let totalSkippedKnown = 0;
  let lastQueueDepth = 0;
  let sentCount = 0;

  try {
    for (const chunk of chunks) {
      const report = await authenticatedPost('/api/admin/scrape/enqueue', {
        group: targetGroup.groupId,
        urls: chunk.map((e) => e.url),
        auto_upsert: Boolean(settings.autoUpsert),
      });
      sentCount += chunk.length;
      totalEnqueued += Number(report.enqueued_count || 0);
      totalSkippedDuplicate += Number(report.skipped_duplicate_count || 0);
      totalSkippedKnown += Number(report.skipped_known_count || 0);
      lastQueueDepth = Number(report.queue_depth || 0);
    }

    sentMap[targetGroup.groupId] = nextSentIds;
    await chrome.storage.local.set({ [STORAGE_KEYS.SENT_IDS]: sentMap });

    if (totalEnqueued > 0) {
      await chrome.action.setBadgeText({ text: `+${totalEnqueued}` });
      await chrome.action.setBadgeBackgroundColor({ color: '#059669' });
    } else {
      await chrome.action.setBadgeText({ text: '' });
    }

    await appendHistory({
      at: new Date().toISOString(),
      mode: 'queue',
      groupId: targetGroup.groupId,
      sent: sentCount,
      enqueued: totalEnqueued,
      skippedDuplicate: totalSkippedDuplicate,
      skippedKnown: totalSkippedKnown,
      queueDepth: lastQueueDepth,
      ok: true,
    });

    return {
      ok: true,
      mode: 'queue',
      submitted: sentCount,
      enqueued: totalEnqueued,
      skippedDuplicate: totalSkippedDuplicate,
      skippedKnown: totalSkippedKnown,
      queueDepth: lastQueueDepth,
    };
  } catch (err) {
    await chrome.action.setBadgeText({ text: 'ERR' });
    await chrome.action.setBadgeBackgroundColor({ color: '#dc2626' });
    await appendHistory({
      at: new Date().toISOString(),
      groupId: targetGroup.groupId,
      sent: sentCount || toSend.length,
      error: err.message,
      ok: false,
    });
    return { ok: false, error: err.message };
  }
}

async function getPopupState() {
  const [localData, settings, groups] = await Promise.all([
    chrome.storage.local.get([STORAGE_KEYS.USER_ID, STORAGE_KEYS.REFRESH_TOKEN, STORAGE_KEYS.HISTORY]),
    getSettings(),
    fetchGroupsRegistry(false).catch(() => []),
  ]);
  const loggedIn = Boolean(localData[STORAGE_KEYS.REFRESH_TOKEN]);
  let queueStatus = null;
  if (loggedIn) {
    queueStatus = await authenticatedGet('/api/admin/scrape/queue?limit=5').catch(() => null);
  }
  return {
    ok: true,
    extensionOrigin: `chrome-extension://${chrome.runtime.id}`,
    loggedIn,
    userId: localData[STORAGE_KEYS.USER_ID] || '',
    settings,
    groups,
    queueStatus,
    history: Array.isArray(localData[STORAGE_KEYS.HISTORY]) ? localData[STORAGE_KEYS.HISTORY] : [],
  };
}

async function notifyXTabsConfigChanged() {
  const [groups, settings, tabs] = await Promise.all([
    fetchGroupsRegistry(false).catch(() => []),
    getSettings(),
    chrome.tabs.query({ url: 'https://x.com/*' }),
  ]);
  for (const tab of tabs) {
    if (typeof tab.id === 'number') {
      chrome.tabs.sendMessage(tab.id, {
        type: 'CONFIG_UPDATED',
        groups,
        autoCollect: settings.autoCollect,
      }).catch(() => {});
    }
  }
}

async function sendMessageWithAutoReinject(tabId, payload) {
  try {
    const res = await chrome.tabs.sendMessage(tabId, payload);
    if (res && typeof res.ok === 'boolean') {
      return res;
    }
  } catch {
    // Content script missing or invalidated after extension reload; fall through to re-inject.
  }

  await chrome.scripting.executeScript({
    target: { tabId },
    files: ['extractor.js', 'content.js'],
  });
  return chrome.tabs.sendMessage(tabId, payload);
}

// Top-level synchronous listener registration (MV3 requirement)
chrome.runtime.onInstalled.addListener(() => {
  fetchGroupsRegistry(true).catch(() => {});
});

chrome.runtime.onMessage.addListener((message, sender, sendResponse) => {
  if (!sender || sender.id !== chrome.runtime.id || !message || typeof message.type !== 'string') {
    return false;
  }

  const isFromContentScript = Boolean(sender.tab);

  if (message.type === 'GET_CONTENT_CONFIG') {
    Promise.all([fetchGroupsRegistry(false), getSettings()])
      .then(([groups, settings]) =>
        sendResponse({ ok: true, groups, autoCollect: settings.autoCollect })
      )
      .catch((err) => sendResponse({ ok: false, error: err.message }));
    return true;
  }

  if (message.type === 'SUBMIT_URLS') {
    handleSubmitURLs(message)
      .then((res) => sendResponse(res))
      .catch((err) => sendResponse({ ok: false, error: err.message }));
    return true;
  }

  // Reject privileged UI-only actions if sent from an untrusted content script
  if (isFromContentScript) {
    sendResponse({ ok: false, error: 'Forbidden from content script' });
    return false;
  }

  if (message.type === 'GET_POPUP_STATE') {
    getPopupState()
      .then((state) => sendResponse(state))
      .catch((err) => sendResponse({ ok: false, error: err.message }));
    return true;
  }

  if (message.type === 'LOGIN') {
    login(String(message.userId || '').trim(), String(message.password || ''))
      .then(async (res) => {
        await chrome.action.setBadgeText({ text: '' });
        sendResponse({ ok: true, ...res });
      })
      .catch((err) => sendResponse({ ok: false, error: err.message }));
    return true;
  }

  if (message.type === 'LOGOUT') {
    logout()
      .then(() => sendResponse({ ok: true }))
      .catch((err) => sendResponse({ ok: false, error: err.message }));
    return true;
  }

  if (message.type === 'UPDATE_SETTINGS') {
    saveSettings({
      autoCollect: Boolean(message.autoCollect),
      autoUpsert: Boolean(message.autoUpsert),
    })
      .then(async (next) => {
        await notifyXTabsConfigChanged();
        sendResponse({ ok: true, settings: next });
      })
      .catch((err) => sendResponse({ ok: false, error: err.message }));
    return true;
  }

  if (message.type === 'OPEN_ALL_GROUPS') {
    fetchGroupsRegistry(true)
      .then(async (groups) => {
        for (const g of groups) {
          await chrome.tabs.create({ url: `https://x.com/${g.xAccount}`, active: false });
        }
        sendResponse({ ok: true, opened: groups.length });
      })
      .catch((err) => sendResponse({ ok: false, error: err.message }));
    return true;
  }

  if (message.type === 'TRIGGER_AUTO_SCROLL_COLLECT') {
    Promise.all([
      fetchGroupsRegistry(false),
      chrome.tabs.query({ active: true, currentWindow: true }),
    ])
      .then(async ([groups, tabs]) => {
        const activeTab = tabs[0];
        if (!activeTab || typeof activeTab.id !== 'number') {
          sendResponse({ ok: false, error: 'アクティブなタブが見つかりません' });
          return;
        }
        const res = await sendMessageWithAutoReinject(activeTab.id, {
          type: 'AUTO_SCROLL_COLLECT',
          groups,
          steps: Number(message.steps || 6),
        });
        sendResponse(res || { ok: false, error: '対象ページではありません（X タブをリロードして再試行してください）' });
      })
      .catch((err) => sendResponse({ ok: false, error: err.message }));
    return true;
  }

  if (message.type === 'CLEAR_SENT_IDS') {
    chrome.storage.local.remove(STORAGE_KEYS.SENT_IDS)
      .then(() => sendResponse({ ok: true }))
      .catch((err) => sendResponse({ ok: false, error: err.message }));
    return true;
  }

  if (message.type === 'TRIGGER_ACTIVE_TAB_SCAN') {
    Promise.all([
      fetchGroupsRegistry(false),
      chrome.tabs.query({ active: true, currentWindow: true }),
    ])
      .then(async ([groups, tabs]) => {
        const activeTab = tabs[0];
        if (!activeTab || typeof activeTab.id !== 'number') {
          sendResponse({ ok: false, error: 'アクティブなタブが見つかりません' });
          return;
        }
        const res = await sendMessageWithAutoReinject(activeTab.id, {
          type: 'MANUAL_SCAN',
          groups,
        });
        sendResponse(res || { ok: false, error: '対象ページではありません' });
      })
      .catch((err) => sendResponse({ ok: false, error: err.message }));
    return true;
  }

  return false;
});
