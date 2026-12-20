#!/usr/bin/env node
/**
 * Daily Ops & QA Agent (Phase 1: Discord Webhook + Auto Issue Filing MVP)
 *
 * Collects live endpoint health, public schedule data quality signals, and recent GitHub
 * PR/Issue activity (including agent:generated PRs), combines them with docs/ops-agent-watchlist.md
 * and docs/ops-qa-memory.md, generates a short conversational morning check-in and structured
 * issue proposals via Vertex AI (with deterministic fallback), files up to 2 deduplicated
 * GitHub Issues, and posts to Discord via Webhook.
 */
import fs from 'node:fs/promises';
import path from 'node:path';
import { pathToFileURL } from 'node:url';

const DEFAULT_GROUPS = [
  { id: 'ribonclock', host: 'ribonclock.iorin.net' },
  { id: 'dollykiss', host: 'dollykiss.iorin.net' },
  { id: 'level7', host: 'level7.iorin.net' },
];

const MAX_ISSUES_PER_RUN = 2;

const DAILY_FOCUSES = {
  0: { key: 'weekend_data', label: '週末ライブ前のデータ品質集中チェック', hint: '今週末〜来週の公演の仮時刻・画像重複・特典欠落を重点確認する' },
  1: { key: 'metrics_ux', label: 'メトリクス・利用傾向と UX 改善検討', hint: '更新鮮度や直近公演の導線から、ユーザー体験を上げる改善アイデアを検討する' },
  2: { key: 'code_review', label: '直近実装の考慮漏れ・エッジケース監査', hint: '直近マージされた PR 群からエッジケース・テスト抜け・設計の歪みがないか点検する' },
  3: { key: 'agent_retro', label: '実装エージェント (taite-implementer) の振り返り', hint: 'agent:generated PR の成功率や失敗パターンから、プロンプトやハーネスの改善案を考える' },
  4: { key: 'metrics_ux', label: 'メトリクス・利用傾向と UX 改善検討', hint: '更新鮮度や直近公演の導線から、ユーザー体験を上げる改善アイデアを検討する' },
  5: { key: 'code_review', label: '直近実装の考慮漏れ・エッジケース監査', hint: '直近マージされた PR 群からエッジケース・テスト抜け・設計の歪みがないか点検する' },
  6: { key: 'weekend_data', label: '週末ライブ前のデータ品質集中チェック', hint: '今週末〜来週の公演の仮時刻・画像重複・特典欠落を重点確認する' },
};

export function getJSTParts(now = new Date()) {
  const jstMs = now.getTime() + 9 * 60 * 60 * 1000;
  const d = new Date(jstMs);
  const pad = (n) => String(n).padStart(2, '0');
  return {
    dateStr: `${d.getUTCFullYear()}-${pad(d.getUTCMonth() + 1)}-${pad(d.getUTCDate())}`,
    weekday: d.getUTCDay(),
    year: d.getUTCFullYear(),
    month: d.getUTCMonth() + 1,
    day: d.getUTCDate(),
  };
}

export function getDailyFocus(now = new Date()) {
  const { weekday, dateStr } = getJSTParts(now);
  return { dateStr, ...(DAILY_FOCUSES[weekday] || DAILY_FOCUSES[1]) };
}

export function auditScheduleData(groupId, schedule, now = new Date()) {
  const sessions = Array.isArray(schedule?.sessions) ? schedule.sessions : [];
  const { dateStr: todayStr } = getJSTParts(now);
  const todayMs = Date.parse(`${todayStr}T00:00:00Z`);
  const generatedAt = typeof schedule?.generated_at === 'string' ? schedule.generated_at : '';
  const staleHours = generatedAt ? Math.round((now.getTime() - Date.parse(generatedAt)) / 3600000) : null;

  const upcomingTentative = [];
  const duplicateImageSessions = [];
  const suspiciousPastYear = [];

  for (const s of sessions) {
    if (!s || typeof s.date !== 'string') continue;
    const sMs = Date.parse(`${s.date}T00:00:00Z`);
    if (Number.isNaN(sMs)) continue;
    const diffDays = Math.round((sMs - todayMs) / 86400000);

    const liveStart = s.live?.start_time || '';
    if (diffDays >= 0 && diffDays <= 3 && (!liveStart || liveStart === '--:--')) {
      upcomingTentative.push(`${s.date} ${s.title || s.id}`);
    }

    const imgs = Array.isArray(s.images) ? s.images : [];
    const seenUrls = new Set();
    let hasDup = false;
    for (const img of imgs) {
      const u = img?.url || '';
      if (!u) continue;
      if (seenUrls.has(u)) {
        hasDup = true;
        break;
      }
      seenUrls.add(u);
    }
    if (hasDup) {
      duplicateImageSessions.push(`${s.id} (${s.title || ''})`);
    }

    if (diffDays < -240 && diffDays > -365 && s.date.slice(5, 7) <= '02') {
      suspiciousPastYear.push(`${s.id} (${s.title || ''})`);
    }
  }

  return {
    groupId,
    totalSessions: sessions.length,
    generatedAt,
    staleHours,
    upcomingTentative,
    duplicateImageSessions,
    suspiciousPastYear,
  };
}

export function normalizeDedupeKey(raw) {
  return String(raw || '')
    .toLowerCase()
    .replace(/[^a-z0-9_-]+/g, '-')
    .replace(/^-+|-+$/g, '')
    .slice(0, 80);
}

export function resolveIssueLabels(issue) {
  const title = String(issue?.title || '').trim();
  const key = normalizeDedupeKey(issue?.dedupe_key || '');

  // Never auto-trigger taite-implementer for live GCS data fixes, infra/k8s ops, or health alerts.
  if (
    /^(past-year|dup-img|health|data|ops|infra)-/.test(key) ||
    /^(fix|chore|docs)\((data|ops|infra|gcs|k8s)\):/i.test(title)
  ) {
    return ['ops:auto'];
  }

  // Only attach agent:implement when the issue clearly scopes to repository code or CI.
  if (
    /^(fix|feat|refactor|test|perf)\((resolve|filter|schedule|syncapi|web|extension|monitor|scrape|parser|api|ui|cli|ci|ops-agent|qa)\):/i.test(title) ||
    /^ci(\([^)]+\))?:/i.test(title)
  ) {
    return ['ops:auto', 'agent:implement'];
  }

  // Default to ops:auto only so ambiguous or unscoped issues await human triage.
  return ['ops:auto'];
}

export function selectNewIssuesToFile(candidates, openIssues, maxCount = MAX_ISSUES_PER_RUN) {
  const existingKeys = new Set();
  const existingTitles = [];
  for (const issue of openIssues || []) {
    const title = String(issue?.title || '').trim().toLowerCase();
    if (title) existingTitles.push(title);
    const body = String(issue?.body || '');
    const m = /<!--\s*ops-dedupe:\s*([a-z0-9_-]+)\s*-->/i.exec(body);
    if (m) existingKeys.add(m[1].toLowerCase());
  }

  const out = [];
  const batchKeys = new Set();
  for (const cand of candidates || []) {
    if (out.length >= maxCount) break;
    const title = String(cand?.title || '').trim();
    const body = String(cand?.body || '').trim();
    if (!title || !body) continue;

    const key = normalizeDedupeKey(cand?.dedupe_key || title);
    if (!key || existingKeys.has(key) || batchKeys.has(key)) continue;

    const titleLower = title.toLowerCase();
    if (existingTitles.some((t) => t === titleLower || t.includes(titleLower) || titleLower.includes(t))) {
      continue;
    }

    batchKeys.add(key);
    out.push({
      title,
      dedupe_key: key,
      body: `${body}\n\n<!-- ops-dedupe: ${key} -->`,
    });
  }
  return out;
}

export function buildDeterministicIssueCandidates(snapshot) {
  const candidates = [];
  for (const h of snapshot.health || []) {
    if (!h.ok) {
      candidates.push({
        dedupe_key: `health-${h.id}`,
        title: `fix(ops): ${h.host}/healthz 応答異常 (${h.status || h.error})`,
        body: `## 検知内容\n日次運用エージェントが \`https://${h.host}/healthz\` の応答異常（\`${h.status || h.error}\`）を検知しました。\n\n## 確認観点\n- Kubernetes Pod の稼働状況とイベントログ確認\n- Cloudflare Tunnel / Ingress の疎通確認`,
      });
    }
  }
  for (const g of snapshot.groups || []) {
    if (g.suspiciousPastYear?.length > 0) {
      const sample = g.suspiciousPastYear.slice(0, 3).join(', ');
      candidates.push({
        dedupe_key: `past-year-${g.groupId}-${g.suspiciousPastYear[0].split(' ')[0]}`,
        title: `fix(data): ${g.groupId} の過去年ズレ疑いセッションを確認・修正 (${g.suspiciousPastYear[0].split(' ')[0]})`,
        body: `## 検知内容\n日次運用エージェントが \`${g.groupId}\` の公開 \`schedule.json\` 内に過去年ズレ疑いのセッションを検知しました。\n\n- 対象: ${sample}\n\n## 確認観点\n- 一次ソース（X / TimeTree）で正しい開催年（翌年 1〜2 月）を確認\n- 本番 GCS の誤日付セッションを補正・重複削除`,
      });
    }
    if (g.duplicateImageSessions?.length > 0) {
      const sample = g.duplicateImageSessions.slice(0, 3).join(', ');
      candidates.push({
        dedupe_key: `dup-img-${g.groupId}-${g.duplicateImageSessions[0].split(' ')[0]}`,
        title: `fix(data): ${g.groupId} の同一 URL 画像重複を解消 (${g.duplicateImageSessions[0].split(' ')[0]})`,
        body: `## 検知内容\n日次運用エージェントが \`${g.groupId}\` の公開 \`schedule.json\` 内に同一 URL の画像重複を検知しました。\n\n- 対象: ${sample}`,
      });
    }
  }
  return candidates;
}

export function buildFallbackConversationalMessage(snapshot, focus) {
  const lines = [];
  lines.push(`おはようございます。${focus.dateStr} の taite-board 朝会メモです（今日のテーマ: ${focus.label}）。`);

  const findings = [];
  for (const h of snapshot.health || []) {
    if (!h.ok) {
      findings.push(`**外形監視**: \`${h.host}/healthz\` が応答異常（${h.status || h.error}）でした。本番 Pod の状態を確認した方がよさそうです。`);
    }
  }
  for (const g of snapshot.groups || []) {
    if (g.upcomingTentative.length > 0) {
      findings.push(`**直近の仮時刻 (${g.groupId})**: 3 日以内の公演で時刻未確定が残っています（${g.upcomingTentative.slice(0, 2).join(', ')}）。公式 X の最新タイテを確認したいところです。`);
    }
    if (g.duplicateImageSessions.length > 0) {
      findings.push(`**画像重複 (${g.groupId})**: ${g.duplicateImageSessions.slice(0, 2).join(', ')} に同一 URL の画像重複が見つかりました。`);
    }
    if (g.suspiciousPastYear.length > 0) {
      findings.push(`**年ズレ疑い (${g.groupId})**: ${g.suspiciousPastYear.slice(0, 2).join(', ')} が過去年日付になっている可能性があります。`);
    }
  }

  const openAgentPRs = (snapshot.github?.recentAgentPRs || []).filter((p) => p.state === 'open');
  if (openAgentPRs.length > 0) {
    findings.push(`**滞留中のエージェント PR**: ${openAgentPRs.map((p) => `#${p.number}`).join(', ')} が OPEN のまま残っています。CI 失敗や手戻りがないか見ておくと安心です。`);
  }

  if (findings.length === 0) {
    lines.push('');
    lines.push('大きな異常は見当たりませんでした。公開エンドポイント・各グループのデータ鮮度ともに落ち着いています。');
    if (snapshot.github?.openIssuesCount > 0) {
      lines.push(`未解決 Issue は現在 ${snapshot.github.openIssuesCount} 件です。`);
    }
    return lines.join('\n');
  }

  lines.push('');
  lines.push(`気になった点を ${Math.min(findings.length, 3)} 件共有します。`);
  for (const [idx, item] of findings.slice(0, 3).entries()) {
    lines.push(`${idx + 1}. ${item}`);
  }
  return lines.join('\n');
}

export function buildLLMUserPrompt(snapshot, focus, watchlist, memory) {
  return [
    'あなたは taite-board の運用・QA 担当のチームメイト「taite-ops」です。',
    'システムアラートのような機械的通知ではなく、開発者に向けて毎朝 Discord で話しかける自然な日本語メッセージと、自動起票すべき GitHub Issue 候補（最大 2 件）を JSON で返してください。',
    '',
    '## 出力 JSON スキーマ（厳守）',
    '{',
    '  "message": "Discord へ投稿する自然な会話調の朝会本文（400〜900文字、絵文字禁止）",',
    '  "issues": [',
    '    {',
    '      "dedupe_key": "英小文字とハイフンの一意キー（例: past-year-ribonclock-20260103-1）",',
    '      "title": "Conventional Commits 風の簡潔な Issue タイトル",',
    '      "body": "現象・根拠データ・該当箇所・確認/完了条件を含む自己完結した Markdown 本文"',
    '    }',
    '  ]',
    '}',
    '',
    '## 厳守ルール',
    '- 絵文字は一切使わない。',
    '- message は「ひとこと挨拶＋全体の健康状態」→「気になったこと（最大 3 件、観測事実・解釈・次の提案の順）」→「締めの一言」で構成する。',
    '- 本当に異常や特筆事項がない日は無理に改善案をひねり出さず、message を 3〜4 行で簡潔に終え、issues は空配列 [] にする。',
    '- すでに openIssues に類似の未解決 Issue がある事項は issues に入れない。',
    '- Issue タイトルのスコープは厳密に使い分ける: 本番 GCS データ補正は `fix(data):`、インフラ/k8s/外形監視は `fix(ops):`、リポジトリのコード修正は `fix(resolve|filter|schedule|syncapi|web|extension|monitor|scrape|ci):` または `feat(...):` を使う（コード修正のみ自動で `agent:implement` が付与される）。',
    '- 推測で事実を捏造せず、渡された観測データにある数字・PR番号・セッションIDのみを根拠にする。',
    '- Watchlist の「無視してよい既知ノイズ」は報告も起票もしない。',
    '',
    `## 今日のフォーカス (${focus.dateStr})`,
    `- テーマ: ${focus.label}`,
    `- 観点: ${focus.hint}`,
    '',
    '## Watchlist (人間からの観察指示)',
    watchlist || '(なし)',
    '',
    '## Ops & QA 長期記憶',
    memory || '(なし)',
    '',
    '## 今日の観測データ (JSON)',
    JSON.stringify(snapshot, null, 2),
  ].join('\n');
}

export function suppressGitHubEmbeds(text) {
  // Wrap bare GitHub URLs in <...> so Discord suppresses bulky OGP preview cards while keeping links clickable.
  return String(text || '').replace(/(?<![<(\[])(https:\/\/github\.com\/[^\s>)\]]+)/g, '<$1>');
}

export function appendFiledIssuesToMessage(message, filedIssues) {
  if (!Array.isArray(filedIssues) || filedIssues.length === 0) {
    return message;
  }
  const autoImpl = filedIssues.filter((iss) => Array.isArray(iss.labels) && iss.labels.includes('agent:implement'));
  const manualTriage = filedIssues.filter((iss) => !Array.isArray(iss.labels) || !iss.labels.includes('agent:implement'));
  const lines = [message.trim()];
  if (autoImpl.length > 0) {
    lines.push('', 'コード修正対象は Issue 化して `agent:implement` を付与しました:');
    for (const iss of autoImpl) {
      lines.push(`- [#${iss.number} ${iss.title}](<${iss.html_url}>)`);
    }
  }
  if (manualTriage.length > 0) {
    lines.push('', 'データ・運用系（または要判断）の課題は `ops:auto` のみで Issue 化しました（自動実装は起動していません）:');
    for (const iss of manualTriage) {
      lines.push(`- [#${iss.number} ${iss.title}](<${iss.html_url}>)`);
    }
  }
  return lines.join('\n');
}

async function fetchJSONWithTimeout(url, headers = {}, timeoutMs = 10000) {
  const ctrl = new AbortController();
  const timer = setTimeout(() => ctrl.abort(), timeoutMs);
  try {
    const resp = await fetch(url, { headers, signal: ctrl.signal });
    const text = await resp.text();
    let json = null;
    try {
      json = JSON.parse(text);
    } catch {
      json = null;
    }
    return { ok: resp.ok, status: resp.status, json, text };
  } catch (err) {
    return { ok: false, status: 0, error: err.message };
  } finally {
    clearTimeout(timer);
  }
}

export function summarizePRFiles(files) {
  const list = Array.isArray(files) ? files : [];
  let totalAdditions = 0;
  let totalDeletions = 0;
  const flags = [];

  const compactFiles = list.slice(0, 8).map((f) => {
    const additions = Number(f?.additions) || 0;
    const deletions = Number(f?.deletions) || 0;
    return {
      filename: String(f?.filename || ''),
      status: String(f?.status || 'modified'),
      additions,
      deletions,
    };
  });

  for (const f of list) {
    const additions = Number(f?.additions) || 0;
    const deletions = Number(f?.deletions) || 0;
    totalAdditions += additions;
    totalDeletions += deletions;
    const name = String(f?.filename || '');
    if (
      (name === 'data/generated/schedule.json' || /^data\/groups\/[^/]+\/schedule\.json$/.test(name)) &&
      additions + deletions >= 50
    ) {
      flags.push(`large_schedule_json_edit:${name}`);
    }
  }

  if (totalAdditions + totalDeletions >= 500) {
    flags.push('large_pr');
  }

  return {
    fileCount: list.length,
    totalAdditions,
    totalDeletions,
    files: compactFiles,
    flags: [...new Set(flags)],
  };
}

export function selectPRsForDiffInspection(recentPRs, focusKey, maxCount = 3) {
  const merged = (recentPRs || []).filter((p) => p && p.merged);
  if (focusKey === 'agent_retro') {
    const agentFirst = [
      ...merged.filter((p) => Array.isArray(p.labels) && p.labels.includes('agent:generated')),
      ...merged.filter((p) => !Array.isArray(p.labels) || !p.labels.includes('agent:generated')),
    ];
    return agentFirst.slice(0, maxCount);
  }
  return merged.slice(0, maxCount);
}

async function collectSnapshot(now = new Date(), focusKey = '') {
  const health = [];
  const groups = [];

  for (const g of DEFAULT_GROUPS) {
    const h = await fetchJSONWithTimeout(`https://${g.host}/healthz`);
    health.push({ id: g.id, host: g.host, ok: h.ok, status: h.status, error: h.error });

    const s = await fetchJSONWithTimeout(`https://${g.host}/data/groups/${g.id}/schedule.json?t=${Date.now()}`);
    if (s.ok && s.json) {
      groups.push(auditScheduleData(g.id, s.json, now));
    } else {
      groups.push({ groupId: g.id, error: s.error || `HTTP ${s.status}`, upcomingTentative: [], duplicateImageSessions: [], suspiciousPastYear: [] });
    }
  }

  const repo = process.env.GITHUB_REPOSITORY || 'AobaIwaki123/taite-board';
  const ghToken = process.env.GITHUB_TOKEN || '';
  const ghHeaders = {
    Accept: 'application/vnd.github+json',
    'User-Agent': 'taite-ops-agent',
    ...(ghToken ? { Authorization: `Bearer ${ghToken}` } : {}),
  };

  const prsResp = await fetchJSONWithTimeout(`https://api.github.com/repos/${repo}/pulls?state=all&sort=updated&direction=desc&per_page=10`, ghHeaders);
  const issuesResp = await fetchJSONWithTimeout(`https://api.github.com/repos/${repo}/issues?state=open&per_page=30`, ghHeaders);

  const recentPRs = Array.isArray(prsResp.json)
    ? prsResp.json.map((p) => ({
        number: p.number,
        title: p.title,
        state: p.state,
        merged: Boolean(p.merged_at),
        merged_at: p.merged_at || null,
        labels: (p.labels || []).map((l) => l.name),
        updated_at: p.updated_at,
      }))
    : [];

  const targetPRs = selectPRsForDiffInspection(recentPRs, focusKey, 3);
  const recentMergedPRDiffs = [];
  for (const pr of targetPRs) {
    const filesResp = await fetchJSONWithTimeout(
      `https://api.github.com/repos/${repo}/pulls/${pr.number}/files?per_page=30`,
      ghHeaders
    );
    if (filesResp.ok && Array.isArray(filesResp.json)) {
      recentMergedPRDiffs.push({
        number: pr.number,
        title: pr.title,
        labels: pr.labels,
        merged_at: pr.merged_at,
        ...summarizePRFiles(filesResp.json),
      });
    }
  }

  const openIssues = Array.isArray(issuesResp.json)
    ? issuesResp.json
        .filter((i) => !i.pull_request)
        .map((i) => ({
          number: i.number,
          title: i.title,
          body: String(i.body || '').slice(0, 500),
          labels: (i.labels || []).map((l) => l.name),
        }))
    : [];

  return {
    collectedAt: now.toISOString(),
    health,
    groups,
    github: {
      recentPRs: recentPRs.slice(0, 6),
      recentAgentPRs: recentPRs.filter((p) => p.labels.includes('agent:generated')),
      recentMergedPRDiffs,
      openIssuesCount: openIssues.length,
      openIssues,
    },
  };
}

async function generatePlanWithVertexAI(prompt) {
  const token = process.env.GCP_ACCESS_TOKEN || '';
  const project = process.env.GCP_PROJECT_ID || 'aoba-personal-devin-202612';
  const location = process.env.GCP_LOCATION || 'global';
  const model = process.env.GEMINI_MODEL || 'gemini-3.5-flash';
  if (!token) {
    return null;
  }

  const host = location === 'global' ? 'aiplatform.googleapis.com' : `${location}-aiplatform.googleapis.com`;
  const endpoint = `https://${host}/v1/projects/${project}/locations/${location}/publishers/google/models/${model}:generateContent`;
  const resp = await fetch(endpoint, {
    method: 'POST',
    headers: {
      Authorization: `Bearer ${token}`,
      'Content-Type': 'application/json',
    },
    body: JSON.stringify({
      contents: [{ role: 'user', parts: [{ text: prompt }] }],
      generationConfig: {
        temperature: 0.3,
        maxOutputTokens: 4096,
        thinkingConfig: {
          thinkingBudget: 512,
        },
        responseMimeType: 'application/json',
      },
    }),
  });
  if (!resp.ok) {
    const errText = await resp.text().catch(() => '');
    console.warn(`Vertex AI call failed (HTTP ${resp.status}): ${errText.slice(0, 300)}`);
    return null;
  }
  const data = await resp.json();
  const rawText = data?.candidates?.[0]?.content?.parts?.map((p) => p.text || '').join('').trim();
  if (!rawText) return null;

  try {
    const parsed = JSON.parse(rawText);
    if (typeof parsed.message === 'string' && parsed.message.trim()) {
      return {
        message: parsed.message.trim(),
        issues: Array.isArray(parsed.issues) ? parsed.issues : [],
      };
    }
  } catch (err) {
    console.warn(`Failed to parse Vertex AI JSON response: ${err.message}`);
  }
  return null;
}

async function createGitHubIssue(repo, ghToken, issue) {
  const labels = resolveIssueLabels(issue);
  const resp = await fetch(`https://api.github.com/repos/${repo}/issues`, {
    method: 'POST',
    headers: {
      Accept: 'application/vnd.github+json',
      'User-Agent': 'taite-ops-agent',
      Authorization: `Bearer ${ghToken}`,
      'Content-Type': 'application/json',
    },
    body: JSON.stringify({
      title: issue.title,
      body: issue.body,
      labels,
    }),
  });
  if (!resp.ok) {
    const errText = await resp.text().catch(() => '');
    throw new Error(`GitHub issue create failed (HTTP ${resp.status}): ${errText.slice(0, 200)}`);
  }
  const created = await resp.json();
  return { ...created, appliedLabels: labels };
}

export async function postToDiscordWebhook(webhookUrl, content) {
  const trimmed = suppressGitHubEmbeds(String(content || '').trim());
  if (!trimmed) {
    throw new Error('Discord message content is empty');
  }
  const safeContent = trimmed.length > 1950 ? `${trimmed.slice(0, 1940)}\n...(省略)` : trimmed;
  const resp = await fetch(webhookUrl, {
    method: 'POST',
    headers: { 'Content-Type': 'application/json' },
    body: JSON.stringify({
      username: 'taite-ops',
      content: safeContent,
    }),
  });
  if (!resp.ok) {
    const body = await resp.text().catch(() => '');
    throw new Error(`Discord webhook failed (HTTP ${resp.status}): ${body.slice(0, 200)}`);
  }
}

export function buildDailyHistoryEntry(dateStr, snapshot, metricsReport = null) {
  const w24 = metricsReport?.windows?.['24h'] || null;
  const groupSessions = {};
  for (const g of snapshot?.groups || []) {
    if (g?.groupId && typeof g.totalSessions === 'number') {
      groupSessions[g.groupId] = g.totalSessions;
    }
  }
  const openAgentPRCount = (snapshot?.github?.recentAgentPRs || []).filter((p) => p.state === 'open').length;

  return {
    date: dateStr,
    totalRequests24h: typeof w24?.total_requests === 'number' ? w24.total_requests : null,
    peakRps24h: typeof w24?.peak_rps === 'number' ? w24.peak_rps : null,
    errors4xx24h: typeof w24?.errors?.status_4xx === 'number' ? w24.errors.status_4xx : null,
    errors5xx24h: typeof w24?.errors?.status_5xx === 'number' ? w24.errors.status_5xx : null,
    byDomain24h: w24?.by_domain || null,
    groupSessions,
    openIssuesCount: snapshot?.github?.openIssuesCount ?? 0,
    openAgentPRCount,
  };
}

export function updateShortTermHistory(existingEntries, newEntry, maxDays = 14) {
  const byDate = new Map();
  for (const item of Array.isArray(existingEntries) ? existingEntries : []) {
    if (item && typeof item.date === 'string') {
      byDate.set(item.date, item);
    }
  }
  if (newEntry && typeof newEntry.date === 'string') {
    byDate.set(newEntry.date, newEntry);
  }
  return Array.from(byDate.values())
    .sort((a, b) => a.date.localeCompare(b.date))
    .slice(-maxDays);
}

function pctChange(current, previous) {
  if (typeof current !== 'number' || typeof previous !== 'number' || previous <= 0) {
    return null;
  }
  return Number((((current - previous) / previous) * 100).toFixed(1));
}

export function computeHistoryDeltas(historyEntries, currentEntry) {
  const list = Array.isArray(historyEntries) ? historyEntries : [];
  if (!currentEntry?.date) {
    return { historyDays: list.length, previousDay: null, previousWeek: null };
  }
  const curMs = Date.parse(`${currentEntry.date}T00:00:00Z`);
  let prevDay = null;
  let prevWeek = null;

  for (const item of list) {
    if (!item?.date || item.date >= currentEntry.date) continue;
    const diffDays = Math.round((curMs - Date.parse(`${item.date}T00:00:00Z`)) / 86400000);
    if (diffDays === 1) {
      prevDay = item;
    } else if (diffDays >= 6 && diffDays <= 8 && !prevWeek) {
      prevWeek = item;
    }
  }

  const compare = (base) => {
    if (!base) return null;
    return {
      date: base.date,
      requests24hDeltaPct: pctChange(currentEntry.totalRequests24h, base.totalRequests24h),
      requests24hDiff:
        typeof currentEntry.totalRequests24h === 'number' && typeof base.totalRequests24h === 'number'
          ? currentEntry.totalRequests24h - base.totalRequests24h
          : null,
      errors5xx24hDiff:
        typeof currentEntry.errors5xx24h === 'number' && typeof base.errors5xx24h === 'number'
          ? currentEntry.errors5xx24h - base.errors5xx24h
          : null,
      openIssuesDiff: currentEntry.openIssuesCount - (base.openIssuesCount ?? 0),
    };
  };

  return {
    historyDays: list.length,
    previousDay: compare(prevDay),
    previousWeek: compare(prevWeek),
  };
}

async function fetchGCSObjectJSON(bucket, objectName, accessToken) {
  if (!bucket || !objectName || !accessToken) return null;
  const encoded = encodeURIComponent(objectName);
  const url = `https://storage.googleapis.com/storage/v1/b/${encodeURIComponent(bucket)}/o/${encoded}?alt=media`;
  const resp = await fetchJSONWithTimeout(url, { Authorization: `Bearer ${accessToken}` });
  if (!resp.ok) {
    return null;
  }
  return resp.json;
}

async function uploadGCSObjectJSON(bucket, objectName, data, accessToken) {
  if (!bucket || !objectName || !accessToken) return false;
  const url = `https://storage.googleapis.com/upload/storage/v1/b/${encodeURIComponent(bucket)}/o?uploadType=media&name=${encodeURIComponent(objectName)}`;
  const resp = await fetch(url, {
    method: 'POST',
    headers: {
      Authorization: `Bearer ${accessToken}`,
      'Content-Type': 'application/json; charset=utf-8',
      'Cache-Control': 'no-cache, max-age=0',
    },
    body: `${JSON.stringify(data, null, 2)}\n`,
  });
  if (!resp.ok) {
    const errText = await resp.text().catch(() => '');
    console.warn(`GCS upload gs://${bucket}/${objectName} failed (HTTP ${resp.status}): ${errText.slice(0, 200)}`);
    return false;
  }
  return true;
}

async function readOptionalFile(relPath) {
  try {
    return await fs.readFile(path.resolve(process.cwd(), relPath), 'utf8');
  } catch {
    return '';
  }
}

async function main() {
  const dryRun = process.argv.includes('--dry-run');
  const now = new Date();
  const focus = getDailyFocus(now);
  const stateBucket = (process.env.GCS_STATE_BUCKET || 'taite-board-state').trim();
  const gcpToken = (process.env.GCP_ACCESS_TOKEN || '').trim();

  const [watchlist, memory, snapshot, metricsReport, rawHistory] = await Promise.all([
    readOptionalFile('docs/ops-agent-watchlist.md'),
    readOptionalFile('docs/ops-qa-memory.md'),
    collectSnapshot(now, focus.key),
    fetchGCSObjectJSON(stateBucket, 'ops/metrics/latest.json', gcpToken),
    fetchGCSObjectJSON(stateBucket, 'ops/history.json', gcpToken),
  ]);

  const existingHistory = Array.isArray(rawHistory?.entries)
    ? rawHistory.entries
    : Array.isArray(rawHistory)
      ? rawHistory
      : [];
  const todayEntry = buildDailyHistoryEntry(focus.dateStr, snapshot, metricsReport);
  const trends = computeHistoryDeltas(existingHistory, todayEntry);
  const nextHistory = updateShortTermHistory(existingHistory, todayEntry, 14);

  snapshot.metrics = metricsReport || null;
  snapshot.trends = trends;

  const prompt = buildLLMUserPrompt(snapshot, focus, watchlist, memory);
  const aiPlan = await generatePlanWithVertexAI(prompt);
  const baseMessage = aiPlan?.message || buildFallbackConversationalMessage(snapshot, focus);

  const rawIssueCandidates = aiPlan
    ? aiPlan.issues
    : buildDeterministicIssueCandidates(snapshot);
  const issuesToFile = selectNewIssuesToFile(
    rawIssueCandidates,
    snapshot.github.openIssues,
    MAX_ISSUES_PER_RUN
  );

  if (dryRun) {
    console.log(`=== DRY RUN (source=${aiPlan ? 'vertex-ai' : 'fallback'}, metrics=${Boolean(metricsReport)}, historyDays=${existingHistory.length}) ===`);
    console.log(baseMessage);
    console.log(`\n--- Proposed Issues (${issuesToFile.length}) ---`);
    for (const iss of issuesToFile) {
      console.log(`- [${iss.dedupe_key}] (${resolveIssueLabels(iss).join(', ')}) ${iss.title}`);
    }
    return;
  }

  if (gcpToken && stateBucket) {
    await uploadGCSObjectJSON(
      stateBucket,
      'ops/history.json',
      {
        schema_version: 1,
        updated_at: now.toISOString(),
        entries: nextHistory,
      },
      gcpToken
    );
  }

  const repo = process.env.GITHUB_REPOSITORY || 'AobaIwaki123/taite-board';
  const ghToken = (process.env.GITHUB_TOKEN || '').trim();
  const filedIssues = [];
  if (ghToken && issuesToFile.length > 0) {
    for (const iss of issuesToFile) {
      try {
        const created = await createGitHubIssue(repo, ghToken, iss);
        filedIssues.push({
          number: created.number,
          title: created.title,
          html_url: created.html_url,
          labels: created.appliedLabels,
        });
        console.log(`Filed issue #${created.number} [${created.appliedLabels.join(', ')}]: ${created.title}`);
      } catch (err) {
        console.warn(`Failed to file issue (${iss.title}): ${err.message}`);
      }
    }
  }

  const finalMessage = appendFiledIssuesToMessage(baseMessage, filedIssues);
  const webhookUrl = (process.env.DISCORD_WEBHOOK_URL || '').trim();
  if (!webhookUrl) {
    throw new Error('DISCORD_WEBHOOK_URL is not set (use --dry-run to preview without posting)');
  }
  await postToDiscordWebhook(webhookUrl, finalMessage);
  console.log(
    `Posted daily ops check-in to Discord (source=${aiPlan ? 'vertex-ai' : 'fallback'}, filed=${filedIssues.length}, length=${finalMessage.length}).`
  );
}

if (process.argv[1] && import.meta.url === pathToFileURL(process.argv[1]).href) {
  main().catch((err) => {
    console.error(err);
    process.exit(1);
  });
}
