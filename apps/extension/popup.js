'use strict';

const el = {
  authBadge: document.getElementById('auth-badge'),
  loginSection: document.getElementById('login-section'),
  mainSection: document.getElementById('main-section'),
  loginForm: document.getElementById('login-form'),
  userId: document.getElementById('user-id'),
  password: document.getElementById('password'),
  loggedInUser: document.getElementById('logged-in-user'),
  logoutBtn: document.getElementById('logout-btn'),
  autoCollect: document.getElementById('auto-collect'),
  autoUpsert: document.getElementById('auto-upsert'),
  autoScrollBtn: document.getElementById('auto-scroll-btn'),
  scanTabBtn: document.getElementById('scan-tab-btn'),
  openAllBtn: document.getElementById('open-all-btn'),
  queueStatus: document.getElementById('queue-status'),
  statusMsg: document.getElementById('status-msg'),
  historyList: document.getElementById('history-list'),
  extOrigin: document.getElementById('ext-origin'),
};

function showStatus(text, isError) {
  el.statusMsg.textContent = text;
  el.statusMsg.classList.remove('hidden', 'error');
  if (isError) {
    el.statusMsg.classList.add('error');
  }
}

function renderHistory(items) {
  el.historyList.textContent = '';
  if (!items || items.length === 0) {
    const li = document.createElement('li');
    li.textContent = '送信履歴はまだありません';
    el.historyList.appendChild(li);
    return;
  }
  for (const item of items.slice(0, 8)) {
    const li = document.createElement('li');
    const timeLabel = item.at ? new Date(item.at).toLocaleTimeString('ja-JP', { hour: '2-digit', minute: '2-digit' }) : '';
    if (item.ok) {
      if (item.mode === 'queue') {
        const skippedTotal = Number(item.skippedDuplicate || 0) + Number(item.skippedKnown || 0);
        li.textContent = `${timeLabel} [${item.groupId}] 新規受付${item.enqueued} / 既知スキップ${skippedTotal} (待機${item.queueDepth})`;
      } else {
        li.textContent = `${timeLabel} [${item.groupId}] 送信${item.sent} / 反映${item.upserted} / 保留${item.staged} / 除外${item.skipped}`;
      }
    } else {
      li.textContent = `${timeLabel} [${item.groupId}] エラー: ${item.error || 'unknown'}`;
    }
    el.historyList.appendChild(li);
  }
}

let cachedGroups = [];

async function refreshUI() {
  const state = await chrome.runtime.sendMessage({ type: 'GET_POPUP_STATE' });
  if (!state || !state.ok) {
    showStatus(state?.error || '状態の取得に失敗しました', true);
    return;
  }

  cachedGroups = Array.isArray(state.groups) ? state.groups : [];
  el.extOrigin.textContent = state.extensionOrigin || '';
  el.autoCollect.checked = Boolean(state.settings?.autoCollect);
  el.autoUpsert.checked = Boolean(state.settings?.autoUpsert);
  renderHistory(state.history);

  if (state.loggedIn) {
    el.authBadge.textContent = 'ログイン済み';
    el.authBadge.className = 'badge badge-ok';
    el.loggedInUser.textContent = `管理者: ${state.userId}`;
    if (el.queueStatus) {
      if (state.queueStatus && typeof state.queueStatus.queued === 'number') {
        const q = state.queueStatus;
        el.queueStatus.textContent = `サーバキュー: 処理中 ${q.processing || 0} / 待機 ${q.queued || 0} / 完了 ${q.done || 0} / 失敗 ${q.failed || 0}`;
      } else {
        el.queueStatus.textContent = '';
      }
    }
    el.loginSection.classList.add('hidden');
    el.mainSection.classList.remove('hidden');
  } else {
    el.authBadge.textContent = '未ログイン';
    el.authBadge.className = 'badge badge-muted';
    el.loginSection.classList.remove('hidden');
    el.mainSection.classList.add('hidden');
  }
}

el.loginForm.addEventListener('submit', async (e) => {
  e.preventDefault();
  showStatus('ログイン中...', false);
  const res = await chrome.runtime.sendMessage({
    type: 'LOGIN',
    userId: el.userId.value.trim(),
    password: el.password.value,
  });
  if (!res || !res.ok) {
    showStatus(res?.error || 'ログインに失敗しました', true);
    return;
  }
  el.password.value = '';
  showStatus('ログインしました', false);
  await refreshUI();
});

el.logoutBtn.addEventListener('click', async () => {
  await chrome.runtime.sendMessage({ type: 'LOGOUT' });
  showStatus('ログアウトしました', false);
  await refreshUI();
});

async function onToggleChanged() {
  const res = await chrome.runtime.sendMessage({
    type: 'UPDATE_SETTINGS',
    autoCollect: el.autoCollect.checked,
    autoUpsert: el.autoUpsert.checked,
  });
  if (!res || !res.ok) {
    showStatus(res?.error || '設定保存に失敗しました', true);
    return;
  }
  showStatus('設定を保存しました', false);
}

el.autoCollect.addEventListener('change', onToggleChanged);
el.autoUpsert.addEventListener('change', onToggleChanged);

function runAutoScrollInPage(targetGroupId, targetAccount, totalSteps) {
  if (globalThis.__taiteAutoScrolling) {
    return { started: false, busy: true };
  }
  globalThis.__taiteAutoScrolling = true;

  const cleanTarget = String(targetAccount || '').replace(/^@/, '').trim();
  const targetLower = cleanTarget.toLowerCase();
  const statusRe = /^\/([A-Za-z0-9_]+)\/status\/(\d+)(?:\/.*)?$/;
  const ignoredSubpathRe = /\/status\/\d+\/(?:analytics|quotes|retweets|likes|hidden)(?:\/|$)/i;
  const sleep = (ms) => new Promise((r) => setTimeout(r, ms));
  const collected = new Map();

  const harvest = () => {
    const scope =
      document.querySelector('[data-testid="primaryColumn"]') ||
      document.querySelector('main') ||
      document;
    const anchors = Array.from(scope.querySelectorAll('a[href*="/status/"]'));
    const addFromAnchors = (requireTime) => {
      let added = 0;
      for (const a of anchors) {
        if (requireTime && !a.querySelector('time')) continue;
        const href = a.getAttribute('href') || '';
        if (!requireTime && ignoredSubpathRe.test(href)) continue;
        let pathname = '';
        try {
          const u = new URL(href, 'https://x.com');
          if (u.hostname !== 'x.com' && u.hostname !== 'www.x.com' && u.hostname !== 'twitter.com') continue;
          pathname = u.pathname;
        } catch {
          continue;
        }
        const m = statusRe.exec(pathname);
        if (!m || m[1].toLowerCase() !== targetLower) continue;
        const statusId = m[2];
        if (!collected.has(statusId)) {
          collected.set(statusId, `https://x.com/${cleanTarget}/status/${statusId}`);
          added++;
        }
      }
      return added;
    };
    const hasAnyTimeAnchor = anchors.some((a) => a.querySelector('time') !== null);
    if (hasAnyTimeAnchor) {
      const strictAdded = addFromAnchors(true);
      if (strictAdded === 0 && collected.size === 0) {
        addFromAnchors(false);
      }
    } else {
      addFromAnchors(false);
    }
  };

  (async () => {
    let stagnant = 0;
    let urls = [];
    try {
      harvest();
      for (let i = 0; i < totalSteps; i++) {
        const beforeCount = collected.size;
        const beforeY = window.scrollY;
        window.scrollBy({ top: 1500, behavior: 'smooth' });
        await sleep(1200);
        harvest();
        const moved = Math.abs(window.scrollY - beforeY) > 20;
        const grew = collected.size > beforeCount;
        if (!moved && !grew) {
          stagnant++;
          if (stagnant >= 2) break;
        } else {
          stagnant = 0;
        }
      }
      urls = Array.from(collected.values());
    } finally {
      // Release scroll lock as soon as scrolling finishes; background.js serializes SUBMIT_URLS.
      globalThis.__taiteAutoScrolling = false;
    }

    if (urls.length > 0) {
      chrome.runtime.sendMessage({
        type: 'SUBMIT_URLS',
        groupId: targetGroupId,
        xAccount: cleanTarget,
        urls,
        manual: true,
      }).catch(() => {});
    }
  })();

  return { started: true, busy: false };
}

function matchGroupFromTabURL(rawUrl, groups) {
  try {
    const u = new URL(rawUrl || '');
    if (u.hostname !== 'x.com' && u.hostname !== 'www.x.com') return null;
    const m = /^\/([A-Za-z0-9_]+)(?:\/media)?\/?$/.exec(u.pathname);
    if (!m) return null;
    const lower = m[1].toLowerCase();
    for (const g of groups || []) {
      if (g && g.xAccount && g.xAccount.replace(/^@/, '').trim().toLowerCase() === lower) {
        return g;
      }
    }
  } catch {
    return null;
  }
  return null;
}

el.autoScrollBtn.addEventListener('click', async () => {
  el.autoScrollBtn.disabled = true;
  showStatus('自動スクロールを開始中...', false);
  try {
    const tabs = await chrome.tabs.query({ active: true, currentWindow: true });
    const activeTab = tabs[0];
    if (!activeTab || typeof activeTab.id !== 'number') {
      showStatus('アクティブなタブが見つかりません', true);
      return;
    }
    const target = matchGroupFromTabURL(activeTab.url, cachedGroups);
    if (!target) {
      showStatus(`登録済みグループの X プロフィールページではありません (${activeTab.url || 'unknown'})`, true);
      return;
    }

    const results = await chrome.scripting.executeScript({
      target: { tabId: activeTab.id },
      func: runAutoScrollInPage,
      args: [target.groupId, target.xAccount, 6],
    });
    const outcome = results && results[0] ? results[0].result : null;
    if (outcome && outcome.busy) {
      showStatus('すでに自動スクロールを実行中です', false);
      return;
    }
    showStatus(`${target.groupId}: 自動スクロールを開始しました（約 8 秒かけて収集・送信します。さらに下を取る場合は完了後に再度クリック）`, false);
    setTimeout(refreshUI, 9500);
  } catch (err) {
    showStatus(`実行エラー: ${err?.message || String(err)}`, true);
  } finally {
    el.autoScrollBtn.disabled = false;
  }
});

el.scanTabBtn.addEventListener('click', async () => {
  showStatus('現在のタブから抽出・送信中...', false);
  const res = await chrome.runtime.sendMessage({ type: 'TRIGGER_ACTIVE_TAB_SCAN' });
  if (!res || !res.ok) {
    showStatus(res?.error || '抽出に失敗しました（対象グループの X ページで実行してください）', true);
    return;
  }
  if (!res.matched) {
    showStatus('登録済みグループの X プロフィールページではありません', true);
    return;
  }
  if (res.count === 0) {
    showStatus(`${res.groupId}: 0 件を検出（DOM 内リンク: ${res.domAnchors ?? 0} 件。X ページを読み込み後・スクロール後に再試行してください）`, true);
  } else {
    showStatus(`${res.groupId}: ${res.count} 件を検出・送信しました`, false);
  }
  setTimeout(refreshUI, 1200);
});

el.openAllBtn.addEventListener('click', async () => {
  const res = await chrome.runtime.sendMessage({ type: 'OPEN_ALL_GROUPS' });
  if (!res || !res.ok) {
    showStatus(res?.error || 'タブの起動に失敗しました', true);
    return;
  }
  showStatus(`${res.opened} グループの X ページをバックグラウンドタブで開きました`, false);
});

refreshUI();
