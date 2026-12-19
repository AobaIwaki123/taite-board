#!/usr/bin/env node
/**
 * Daily Ops & QA Agent (Phase 1: Discord Webhook MVP)
 *
 * Collects live endpoint health, public schedule data quality signals, and recent GitHub
 * PR/Issue activity (including agent:generated PRs), combines them with docs/ops-agent-watchlist.md
 * and docs/ops-qa-memory.md, generates a short conversational morning check-in via Vertex AI
 * (with deterministic fallback), and posts to Discord via Webhook.
 */
import fs from 'node:fs/promises';
import path from 'node:path';
import { pathToFileURL } from 'node:url';

const DEFAULT_GROUPS = [
  { id: 'ribonclock', host: 'ribonclock.iorin.net' },
  { id: 'dollykiss', host: 'dollykiss.iorin.net' },
  { id: 'level7', host: 'level7.iorin.net' },
];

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

    // Upcoming within 3 days with tentative live start_time
    const liveStart = s.live?.start_time || '';
    if (diffDays >= 0 && diffDays <= 3 && (!liveStart || liveStart === '--:--')) {
      upcomingTentative.push(`${s.date} ${s.title || s.id}`);
    }

    // Exact duplicate image URLs within a session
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

    // Suspicious past-year session created for Jan/Feb while now is Nov/Dec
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
      lines.push(`未解決 Issue は現在 ${snapshot.github.openIssuesCount} 件です。気になるものがあればいつでも声をかけてください。`);
    }
    return lines.join('\n');
  }

  lines.push('');
  lines.push(`気になった点を ${Math.min(findings.length, 3)} 件共有します。`);
  for (const [idx, item] of findings.slice(0, 3).entries()) {
    lines.push(`${idx + 1}. ${item}`);
  }
  lines.push('');
  lines.push('優先して直したいものがあれば、Issue 化や `agent:implement` 付与で進めます。');
  return lines.join('\n');
}

export function buildLLMUserPrompt(snapshot, focus, watchlist, memory) {
  return [
    'あなたは taite-board の運用・QA 担当のチームメイト「taite-ops」です。',
    'システムアラートのような機械的通知ではなく、開発者に向けて毎朝 Discord で話しかける自然な日本語メッセージを書いてください。',
    '',
    '## 厳守ルール',
    '- 絵文字は使わない。',
    '- 構成は「ひとこと挨拶＋全体の健康状態」→「気になったこと（最大 3 件、観測事実・解釈・次の提案の順）」→「締めの一言」。',
    '- 本当に異常や特筆事項がない日は、無理に改善案をひねり出さず 3〜4 行で簡潔に「平和でした」と報告する。',
    '- 推測で事実を捏造せず、渡された観測データにある数字・PR番号・セッションIDのみを根拠にする。',
    '- Discord の 2000 文字以内に収める（理想は 400〜900 文字）。',
    '- 以下の Watchlist の「無視してよい既知ノイズ」は報告しない。',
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

async function collectSnapshot(now = new Date()) {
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
  const issuesResp = await fetchJSONWithTimeout(`https://api.github.com/repos/${repo}/issues?state=open&per_page=15`, ghHeaders);

  const recentPRs = Array.isArray(prsResp.json)
    ? prsResp.json.map((p) => ({
        number: p.number,
        title: p.title,
        state: p.state,
        merged: Boolean(p.merged_at),
        labels: (p.labels || []).map((l) => l.name),
        updated_at: p.updated_at,
      }))
    : [];

  const openIssues = Array.isArray(issuesResp.json)
    ? issuesResp.json
        .filter((i) => !i.pull_request)
        .map((i) => ({ number: i.number, title: i.title, labels: (i.labels || []).map((l) => l.name) }))
    : [];

  return {
    collectedAt: now.toISOString(),
    health,
    groups,
    github: {
      recentPRs: recentPRs.slice(0, 6),
      recentAgentPRs: recentPRs.filter((p) => p.labels.includes('agent:generated')),
      openIssuesCount: openIssues.length,
      openIssues: openIssues.slice(0, 8),
    },
  };
}

async function generateMessageWithVertexAI(prompt) {
  const token = process.env.GCP_ACCESS_TOKEN || '';
  const project = process.env.GCP_PROJECT_ID || 'aoba-personal-devin-202612';
  const location = process.env.GCP_LOCATION || 'asia-northeast1';
  const model = process.env.GEMINI_MODEL || 'gemini-2.5-flash';
  if (!token) {
    return null;
  }

  const endpoint = `https://${location}-aiplatform.googleapis.com/v1/projects/${project}/locations/${location}/publishers/google/models/${model}:generateContent`;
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
        maxOutputTokens: 1024,
      },
    }),
  });
  if (!resp.ok) {
    const errText = await resp.text().catch(() => '');
    console.warn(`Vertex AI call failed (HTTP ${resp.status}): ${errText.slice(0, 300)}`);
    return null;
  }
  const data = await resp.json();
  const text = data?.candidates?.[0]?.content?.parts?.map((p) => p.text || '').join('').trim();
  return text || null;
}

export async function postToDiscordWebhook(webhookUrl, content) {
  const trimmed = String(content || '').trim();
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
  const [watchlist, memory, snapshot] = await Promise.all([
    readOptionalFile('docs/ops-agent-watchlist.md'),
    readOptionalFile('docs/ops-qa-memory.md'),
    collectSnapshot(now),
  ]);

  const prompt = buildLLMUserPrompt(snapshot, focus, watchlist, memory);
  const aiMessage = await generateMessageWithVertexAI(prompt);
  const finalMessage = aiMessage || buildFallbackConversationalMessage(snapshot, focus);

  if (dryRun) {
    console.log('=== DRY RUN (source=' + (aiMessage ? 'vertex-ai' : 'fallback') + ') ===');
    console.log(finalMessage);
    return;
  }

  const webhookUrl = (process.env.DISCORD_WEBHOOK_URL || '').trim();
  if (!webhookUrl) {
    throw new Error('DISCORD_WEBHOOK_URL is not set (use --dry-run to preview without posting)');
  }
  await postToDiscordWebhook(webhookUrl, finalMessage);
  console.log(`Posted daily ops check-in to Discord (source=${aiMessage ? 'vertex-ai' : 'fallback'}, length=${finalMessage.length}).`);
}

if (process.argv[1] && import.meta.url === pathToFileURL(process.argv[1]).href) {
  main().catch((err) => {
    console.error(err);
    process.exit(1);
  });
}
