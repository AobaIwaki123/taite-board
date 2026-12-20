#!/usr/bin/env node
/**
 * PR Auto QA Review Agent (MODE=qa)
 *
 * Reads accumulated operational & QA memory (docs/ops-qa-memory.md, docs/ops-agent-watchlist.md,
 * note/18_edgecase_shot_fix_log.md), runs fast deterministic checks plus a Vertex AI product-specific
 * review against a PR's changed files/patches, and posts or updates a single idempotent PR comment.
 */
import fs from 'node:fs/promises';
import path from 'node:path';
import { pathToFileURL } from 'node:url';

export const REVIEW_MARKER = '<!-- taite-qa-review -->';
const MAX_DIFF_CHARS = 22000;
const MAX_FINDINGS = 5;

const DOCS_ONLY_PATTERNS = [
  /\.md$/i,
  /^todo\//,
  /^\.gitignore$/,
  /^docs\//,
  /^note\//,
  /^adr\//,
];

export function isDocsOnlyFile(filename) {
  const f = String(filename || '');
  return DOCS_ONLY_PATTERNS.some((re) => re.test(f));
}

export function shouldSkipReview(files, labels = []) {
  const labelNames = (labels || []).map((l) => (typeof l === 'string' ? l : l?.name || ''));
  if (labelNames.includes('agent:generated')) {
    return false;
  }
  if (!Array.isArray(files) || files.length === 0) {
    return true;
  }
  return files.every((f) => isDocsOnlyFile(f.filename));
}

export function runDeterministicChecks(files) {
  const findings = [];
  for (const f of files || []) {
    const filename = String(f?.filename || '');
    const patch = String(f?.patch || '');
    const changes = (Number(f?.additions) || 0) + (Number(f?.deletions) || 0);

    // 1. Guard against large direct edits to Git-tracked schedule.json (production source of truth is GCS).
    if (
      (filename === 'data/generated/schedule.json' || /^data\/groups\/[^/]+\/schedule\.json$/.test(filename)) &&
      changes >= 50
    ) {
      findings.push({
        severity: 'high',
        file: filename,
        message: `本番データの正本は GCS (gs://taite-board-data) ですが、Git 側の ${filename} が大きく変更されています（+${f.additions || 0}/-${f.deletions || 0}）。本番反映漏れや不要な肥大化でないか確認してください。`,
      });
    }

    if (!patch) continue;
    const addedLines = patch
      .split('\n')
      .filter((line) => line.startsWith('+') && !line.startsWith('+++'))
      .map((line) => line.slice(1));

    // 2. Guard against leftover DEBUG print statements (statement-start match per language to avoid string-literal false positives).
    const isGo = filename.endsWith('.go');
    const isJS = /\.(?:[cm]?js|tsx?)$/.test(filename);
    const hasDebugPrint = addedLines.some(
      (line) =>
        (isGo && /^\s*fmt\.Print(?:f|ln)?\(\s*["'`]DEBUG\b/.test(line)) ||
        (isJS && /^\s*console\.(?:log|debug)\(\s*["'`]DEBUG\b/.test(line))
    );
    if (hasDebugPrint) {
      findings.push({
        severity: 'high',
        file: filename,
        message: '追加行に `DEBUG` 出力（`fmt.Printf("DEBUG...")` / `console.log("DEBUG...")` 等）が残存しています。マージ前に削除してください。',
      });
    }

    // 3. Guard against compiling regexes inside Go functions (indented regexp.MustCompile in non-test Go files).
    if (filename.endsWith('.go') && !filename.endsWith('_test.go')) {
      const hasIndentedMustCompile = addedLines.some((line) => /^[ \t]+.*regexp\.MustCompile\(/.test(line));
      if (hasIndentedMustCompile) {
        findings.push({
          severity: 'medium',
          file: filename,
          message: '関数内で `regexp.MustCompile` が呼び出されている可能性があります。ホットパスでの再コンパイルを避けるためパッケージ変数への巻き上げを検討してください。',
        });
      }
    }
  }
  return findings;
}

export function buildCompactDiff(files, maxChars = MAX_DIFF_CHARS) {
  const sections = [];
  let used = 0;

  for (const f of files || []) {
    const header = `### ${f.filename} (${f.status || 'modified'}, +${f.additions || 0}/-${f.deletions || 0})`;
    const patch = String(f.patch || '(binary or patch omitted)');
    const block = `${header}\n\`\`\`diff\n${patch}\n\`\`\``;

    if (used + block.length > maxChars) {
      const remaining = maxChars - used;
      if (remaining > 300) {
        sections.push(`${block.slice(0, remaining - 40)}\n... (truncated)\n\`\`\``);
      } else {
        sections.push(`${header}\n(diff truncated due to size limit)`);
      }
      used = maxChars;
      continue;
    }
    sections.push(block);
    used += block.length;
  }

  return sections.join('\n\n');
}

export function buildQAReviewPrompt({ pr, files, deterministicFindings, memory, watchlist, shotLog }) {
  const labelNames = (pr?.labels || []).map((l) => (typeof l === 'string' ? l : l?.name || ''));
  const compactDiff = buildCompactDiff(files);

  return [
    'あなたは taite-board の専任 QA レビュアー「taite-qa」です。',
    '一般的なスタイル指摘ではなく、taite-board の長期記憶（過去の地雷・仕様前提・実装エージェントの癖）に照らして、この PR にプロダクト固有の考慮漏れ・回帰リスク・運用前提違反がないか監査してください。',
    '',
    '## 出力 JSON スキーマ（厳守）',
    '{',
    '  "verdict": "ok" または "needs_attention",',
    '  "summary": "1〜2文の簡潔な総評（絵文字禁止）",',
    '  "findings": [',
    '    {',
    '      "severity": "high" | "medium" | "low",',
    '      "file": "該当ファイルパス（全体の場合は空文字）",',
    '      "message": "観測した事実と具体的なリスク・確認提案（1〜2文、絵文字禁止）"',
    '    }',
    '  ]',
    '}',
    '',
    '## 厳守ルール',
    '- 絵文字は一切使わない。',
    '- PR タイトルや差分コメントが英語であっても、`summary` および `findings[].message` は必ず日本語で記述する。',
    '- findings は重要度の高い最大 4 件までに絞る。本当に問題がなければ findings は空配列 []、verdict は "ok" にする。',
    '- 差分に存在しないコードや変更していない箇所への推測指摘はしない。',
    '- 差分内に定義が表示されていない既存関数・ヘルパーのシグネチャや戻り値型を推測してバグと断定しない。',
    '- すでに機械チェック (deterministicFindings) で検知済みの項目は重複して書かず、それ以外の設計・エッジケース・仕様整合の観点に集中する。',
    '',
    '## PR メタデータ',
    `- PR: #${pr?.number || ''} ${pr?.title || ''}`,
    `- Labels: ${labelNames.length > 0 ? labelNames.join(', ') : '(none)'}`,
    `- Body:\n${String(pr?.body || '').slice(0, 1500)}`,
    '',
    '## 機械チェック検知済み項目',
    deterministicFindings.length > 0 ? JSON.stringify(deterministicFindings, null, 2) : '(なし)',
    '',
    '## Ops & QA 長期記憶 (docs/ops-qa-memory.md)',
    memory || '(なし)',
    '',
    '## Watchlist (docs/ops-agent-watchlist.md)',
    watchlist || '(なし)',
    '',
    '## 本番ショット修正ログ抜粋 (note/18_edgecase_shot_fix_log.md)',
    String(shotLog || '').slice(0, 4000) || '(なし)',
    '',
    '## PR 差分',
    compactDiff,
  ].join('\n');
}

export function mergeFindings(deterministicFindings, aiFindings, maxCount = MAX_FINDINGS) {
  const rank = { high: 0, medium: 1, low: 2 };
  const combined = [...(deterministicFindings || []), ...(aiFindings || [])]
    .filter((f) => f && typeof f.message === 'string' && f.message.trim())
    .map((f) => ({
      severity: ['high', 'medium', 'low'].includes(f.severity) ? f.severity : 'medium',
      file: String(f.file || '').trim(),
      message: f.message.trim(),
    }));

  const seen = new Set();
  const deduped = [];
  for (const item of combined) {
    const sig = `${item.file}::${item.message.slice(0, 40)}`;
    if (seen.has(sig)) continue;
    seen.add(sig);
    deduped.push(item);
  }

  deduped.sort((a, b) => (rank[a.severity] ?? 1) - (rank[b.severity] ?? 1));
  return deduped.slice(0, maxCount);
}

export function formatReviewComment({ verdict, summary, findings, source, headSha }) {
  const shortSha = String(headSha || '').slice(0, 7);
  const statusLabel = verdict === 'needs_attention' || findings.length > 0 ? '要確認 (needs_attention)' : '問題なし (ok)';
  const lines = [
    REVIEW_MARKER,
    `### taite-qa 自動 QA レビュー (${statusLabel})`,
    '',
    summary || (findings.length > 0 ? '過去の運用記憶・機械チェックに照らして確認事項が見つかりました。' : 'taite-board 固有の運用前提・既知の地雷に照らして大きな懸念は見当たりませんでした。'),
  ];

  if (findings.length > 0) {
    lines.push('', '#### 確認ポイント');
    for (const f of findings) {
      const sev = f.severity.toUpperCase();
      const loc = f.file ? `\`${f.file}\`: ` : '';
      lines.push(`- **[${sev}]** ${loc}${f.message}`);
    }
  }

  lines.push('', `<sub>Reviewed commit \`${shortSha || 'unknown'}\` via ${source} (context: docs/ops-qa-memory.md, docs/ops-agent-watchlist.md)</sub>`);
  return lines.join('\n');
}

const RETRYABLE_HTTP_STATUSES = new Set([429, 502, 503, 504]);

export async function githubRequest(url, token, options = {}, retryOpts = {}) {
  const maxAttempts = Math.max(1, Number(retryOpts.maxAttempts) || 3);
  const baseDelayMs = retryOpts.baseDelayMs ?? 1000;
  const fetchFn = retryOpts.fetchFn || fetch;
  const sleepFn = retryOpts.sleepFn || ((ms) => new Promise((resolve) => setTimeout(resolve, ms)));

  let lastErr = null;
  for (let attempt = 1; attempt <= maxAttempts; attempt++) {
    try {
      const resp = await fetchFn(url, {
        ...options,
        headers: {
          Accept: 'application/vnd.github+json',
          'User-Agent': 'taite-qa-review-agent',
          ...(token ? { Authorization: `Bearer ${token}` } : {}),
          ...(options.body ? { 'Content-Type': 'application/json' } : {}),
          ...(options.headers || {}),
        },
      });
      if (resp.ok) {
        return resp.json();
      }
      const errText = await resp.text().catch(() => '');
      lastErr = new Error(
        `GitHub API ${options.method || 'GET'} ${url} failed (HTTP ${resp.status}): ${errText.slice(0, 200)}`
      );
      if (!RETRYABLE_HTTP_STATUSES.has(resp.status) || attempt === maxAttempts) {
        throw lastErr;
      }
    } catch (err) {
      if (err === lastErr && err.message && /HTTP (4\d\d)/.test(err.message) && !/HTTP 429/.test(err.message)) {
        throw err;
      }
      lastErr = err;
      if (attempt === maxAttempts) {
        throw lastErr;
      }
    }
    const delayMs = baseDelayMs * Math.pow(2, attempt - 1);
    if (delayMs > 0) {
      await sleepFn(delayMs);
    }
  }
  throw lastErr;
}

async function reviewWithVertexAI(prompt) {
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
        temperature: 0.2,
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
    console.warn(`Vertex AI QA review failed (HTTP ${resp.status}): ${errText.slice(0, 300)}`);
    return null;
  }
  const data = await resp.json();
  const rawText = data?.candidates?.[0]?.content?.parts?.map((p) => p.text || '').join('').trim();
  if (!rawText) return null;

  try {
    const parsed = JSON.parse(rawText);
    return {
      verdict: parsed.verdict === 'needs_attention' ? 'needs_attention' : 'ok',
      summary: typeof parsed.summary === 'string' ? parsed.summary.trim() : '',
      findings: Array.isArray(parsed.findings) ? parsed.findings : [],
    };
  } catch (err) {
    console.warn(`Failed to parse Vertex AI QA JSON response: ${err.message}`);
    return null;
  }
}

async function upsertPRComment(repo, prNumber, token, body) {
  const comments = await githubRequest(
    `https://api.github.com/repos/${repo}/issues/${prNumber}/comments?per_page=100`,
    token
  );
  const existing = Array.isArray(comments)
    ? comments.find((c) => typeof c.body === 'string' && c.body.includes(REVIEW_MARKER))
    : null;

  if (existing) {
    await githubRequest(`https://api.github.com/repos/${repo}/issues/comments/${existing.id}`, token, {
      method: 'PATCH',
      body: JSON.stringify({ body }),
    });
    return { action: 'updated', id: existing.id };
  }

  const created = await githubRequest(`https://api.github.com/repos/${repo}/issues/${prNumber}/comments`, token, {
    method: 'POST',
    body: JSON.stringify({ body }),
  });
  return { action: 'created', id: created.id };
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
  const repo = process.env.GITHUB_REPOSITORY || 'AobaIwaki123/taite-board';
  const prNumber = process.env.PR_NUMBER || '';
  const ghToken = (process.env.GITHUB_TOKEN || '').trim();

  if (!prNumber) {
    throw new Error('PR_NUMBER environment variable is required');
  }

  const [pr, files, memory, watchlist, shotLog] = await Promise.all([
    githubRequest(`https://api.github.com/repos/${repo}/pulls/${prNumber}`, ghToken),
    githubRequest(`https://api.github.com/repos/${repo}/pulls/${prNumber}/files?per_page=100`, ghToken),
    readOptionalFile('docs/ops-qa-memory.md'),
    readOptionalFile('docs/ops-agent-watchlist.md'),
    readOptionalFile('note/18_edgecase_shot_fix_log.md'),
  ]);

  if (shouldSkipReview(files, pr.labels)) {
    console.log(`Skipping QA review for docs-only PR #${prNumber}.`);
    return;
  }

  const deterministicFindings = runDeterministicChecks(files);
  const prompt = buildQAReviewPrompt({
    pr,
    files,
    deterministicFindings,
    memory,
    watchlist,
    shotLog,
  });
  const aiResult = await reviewWithVertexAI(prompt);
  const findings = mergeFindings(deterministicFindings, aiResult?.findings || [], MAX_FINDINGS);
  const verdict =
    deterministicFindings.some((f) => f.severity === 'high') ||
    aiResult?.verdict === 'needs_attention' ||
    findings.length > 0
      ? 'needs_attention'
      : 'ok';

  const commentBody = formatReviewComment({
    verdict,
    summary: aiResult?.summary || '',
    findings,
    source: aiResult ? 'vertex-ai + deterministic' : 'deterministic-only',
    headSha: pr?.head?.sha || '',
  });

  if (dryRun) {
    console.log(commentBody);
    return;
  }

  if (!ghToken) {
    throw new Error('GITHUB_TOKEN is required to post PR review comment');
  }
  const result = await upsertPRComment(repo, prNumber, ghToken, commentBody);
  console.log(`QA review comment ${result.action} on PR #${prNumber} (id=${result.id}, verdict=${verdict}, findings=${findings.length}).`);
}

if (process.argv[1] && import.meta.url === pathToFileURL(process.argv[1]).href) {
  main().catch((err) => {
    console.error(err);
    process.exit(1);
  });
}
