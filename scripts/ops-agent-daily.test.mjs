import test from 'node:test';
import assert from 'node:assert/strict';
import {
  getDailyFocus,
  auditScheduleData,
  buildFallbackConversationalMessage,
  buildLLMUserPrompt,
  selectNewIssuesToFile,
  resolveIssueLabels,
  summarizePRFiles,
  selectPRsForDiffInspection,
  buildDailyHistoryEntry,
  updateShortTermHistory,
  computeHistoryDeltas,
  appendFiledIssuesToMessage,
  suppressGitHubEmbeds,
} from './ops-agent-daily.mjs';

test('getDailyFocus selects JST weekday focus correctly', () => {
  // 2026-12-16 09:00 JST is Wednesday (agent_retro)
  const wed = new Date('2026-12-16T00:00:00Z');
  const focusWed = getDailyFocus(wed);
  assert.equal(focusWed.dateStr, '2026-12-16');
  assert.equal(focusWed.key, 'agent_retro');

  // 2026-12-19 09:00 JST is Saturday (weekend_data)
  const sat = new Date('2026-12-19T00:00:00Z');
  const focusSat = getDailyFocus(sat);
  assert.equal(focusSat.dateStr, '2026-12-19');
  assert.equal(focusSat.key, 'weekend_data');
});

test('auditScheduleData detects upcoming tentative time, duplicate image URL, and past-year rollover', () => {
  const now = new Date('2026-12-19T00:00:00Z');
  const schedule = {
    generated_at: '2026-12-18T15:00:00Z',
    sessions: [
      {
        id: '20261220-1',
        date: '2026-12-20',
        title: '明日ライブ',
        live: { start_time: '--:--' },
        images: [{ url: 'https://example.com/a.jpg' }, { url: 'https://example.com/a.jpg' }],
      },
      {
        id: '20260116-1',
        date: '2026-01-16',
        title: '年ズレ公演',
        live: { start_time: '13:10' },
        images: [],
      },
    ],
  };

  const res = auditScheduleData('ribonclock', schedule, now);
  assert.equal(res.totalSessions, 2);
  assert.equal(res.upcomingTentative.length, 1);
  assert.equal(res.duplicateImageSessions.length, 1);
  assert.equal(res.suspiciousPastYear.length, 1);
});

test('buildFallbackConversationalMessage stays concise on quiet days and caps findings at 3', () => {
  const focus = getDailyFocus(new Date('2026-12-19T00:00:00Z'));
  const quiet = buildFallbackConversationalMessage(
    {
      health: [{ id: 'ribonclock', host: 'ribonclock.iorin.net', ok: true, status: 200 }],
      groups: [{ groupId: 'ribonclock', upcomingTentative: [], duplicateImageSessions: [], suspiciousPastYear: [] }],
      github: { recentAgentPRs: [], openIssuesCount: 2 },
    },
    focus
  );
  assert.match(quiet, /大きな異常は見当たりませんでした/);

  const noisy = buildFallbackConversationalMessage(
    {
      health: [{ id: 'ribonclock', host: 'ribonclock.iorin.net', ok: false, status: 502 }],
      groups: [
        {
          groupId: 'ribonclock',
          upcomingTentative: ['2026-12-20 公演A'],
          duplicateImageSessions: ['20261220-1 (公演A)'],
          suspiciousPastYear: ['20260116-1 (年ズレ)'],
        },
      ],
      github: { recentAgentPRs: [{ number: 301, state: 'open' }], openIssuesCount: 3 },
    },
    focus
  );
  assert.match(noisy, /気になった点を 3 件共有します/);
  assert.doesNotMatch(noisy, /\n4\./);
});

test('buildLLMUserPrompt embeds watchlist, memory, and focus', () => {
  const focus = getDailyFocus(new Date('2026-12-19T00:00:00Z'));
  const prompt = buildLLMUserPrompt({ health: [] }, focus, 'WATCH_ITEM_X', 'MEMORY_ITEM_Y');
  assert.match(prompt, /WATCH_ITEM_X/);
  assert.match(prompt, /MEMORY_ITEM_Y/);
  assert.match(prompt, /絵文字は一切使わない/);
});

test('selectNewIssuesToFile deduplicates by ops-dedupe marker and title and caps at maxCount', () => {
  const openIssues = [
    {
      number: 316,
      title: 'fix(data): ribonclock の過去年ズレ疑い',
      body: 'details\n<!-- ops-dedupe: past-year-ribonclock-20260103-1 -->',
    },
  ];
  const candidates = [
    { dedupe_key: 'past-year-ribonclock-20260103-1', title: '別タイトルでも重複キー', body: 'body' },
    { dedupe_key: 'new-1', title: 'fix(ops): 新規課題 1', body: 'body 1' },
    { dedupe_key: 'new-2', title: 'fix(ops): 新規課題 2', body: 'body 2' },
    { dedupe_key: 'new-3', title: 'fix(ops): 新規課題 3', body: 'body 3' },
  ];

  const selected = selectNewIssuesToFile(candidates, openIssues, 2);
  assert.equal(selected.length, 2);
  assert.equal(selected[0].dedupe_key, 'new-1');
  assert.match(selected[0].body, /<!-- ops-dedupe: new-1 -->/);
  assert.equal(selected[1].dedupe_key, 'new-2');
});

test('resolveIssueLabels routes code issues to agent:implement and data/ops issues to ops:auto only', () => {
  assert.deepEqual(
    resolveIssueLabels({ dedupe_key: 'past-year-ribonclock-20260103-1', title: 'fix(data): 年ズレ修正' }),
    ['ops:auto']
  );
  assert.deepEqual(
    resolveIssueLabels({ dedupe_key: 'health-ribonclock', title: 'fix(ops): healthz 異常' }),
    ['ops:auto']
  );
  assert.deepEqual(
    resolveIssueLabels({ dedupe_key: 'ambiguous-1', title: 'chore: 何か確認する' }),
    ['ops:auto']
  );
  assert.deepEqual(
    resolveIssueLabels({ dedupe_key: 'resolve-year-bug', title: 'fix(resolve): 年跨ぎ推論の境界条件を修正' }),
    ['ops:auto', 'agent:implement']
  );
  assert.deepEqual(
    resolveIssueLabels({ dedupe_key: 'ci-cache', title: 'ci: Go テストキャッシュを改善' }),
    ['ops:auto', 'agent:implement']
  );
});

test('appendFiledIssuesToMessage formats clickable markdown links and separates auto-implement vs manual triage', () => {
  const msg = appendFiledIssuesToMessage('おはようございます。', [
    {
      number: 316,
      title: 'fix(data): test',
      html_url: 'https://github.com/AobaIwaki123/taite-board/issues/316',
      labels: ['ops:auto'],
    },
    {
      number: 325,
      title: 'fix(resolve): test',
      html_url: 'https://github.com/AobaIwaki123/taite-board/issues/325',
      labels: ['ops:auto', 'agent:implement'],
    },
  ]);
  assert.match(msg, /`agent:implement` を付与しました/);
  assert.match(msg, /\[#325 fix\(resolve\): test\]\(<https:\/\/github\.com\/AobaIwaki123\/taite-board\/issues\/325>\)/);
  assert.match(msg, /`ops:auto` のみで Issue 化しました/);
  assert.match(msg, /\[#316 fix\(data\): test\]\(<https:\/\/github\.com\/AobaIwaki123\/taite-board\/issues\/316>\)/);
});

test('suppressGitHubEmbeds wraps bare GitHub URLs without double-wrapping', () => {
  const input = '確認: https://github.com/AobaIwaki123/taite-board/pull/316 と [#317](<https://github.com/AobaIwaki123/taite-board/issues/317>)';
  const out = suppressGitHubEmbeds(input);
  assert.equal(
    out,
    '確認: <https://github.com/AobaIwaki123/taite-board/pull/316> と [#317](<https://github.com/AobaIwaki123/taite-board/issues/317>)'
  );
});

test('summarizePRFiles flags large schedule.json edits and large PRs', () => {
  const summary = summarizePRFiles([
    { filename: 'data/generated/schedule.json', status: 'modified', additions: 4000, deletions: 500 },
    { filename: 'internal/resolve/date.go', status: 'modified', additions: 10, deletions: 2 },
  ]);
  assert.equal(summary.fileCount, 2);
  assert.equal(summary.totalAdditions, 4010);
  assert.ok(summary.flags.includes('large_schedule_json_edit:data/generated/schedule.json'));
  assert.ok(summary.flags.includes('large_pr'));
});

test('selectPRsForDiffInspection prioritizes agent:generated PRs on agent_retro days', () => {
  const prs = [
    { number: 325, merged: true, labels: [] },
    { number: 324, merged: true, labels: [] },
    { number: 318, merged: true, labels: ['agent:generated'] },
    { number: 310, merged: false, labels: ['agent:generated'] },
  ];
  const retro = selectPRsForDiffInspection(prs, 'agent_retro', 2);
  assert.deepEqual(retro.map((p) => p.number), [318, 325]);

  const normal = selectPRsForDiffInspection(prs, 'code_review', 2);
  assert.deepEqual(normal.map((p) => p.number), [325, 324]);
});

test('short-term history updates up to 14 days and computes day-over-day / week-over-week deltas', () => {
  const existing = [
    { date: '2026-12-13', totalRequests24h: 100, errors5xx24h: 2, openIssuesCount: 8 },
    { date: '2026-12-19', totalRequests24h: 200, errors5xx24h: 0, openIssuesCount: 6 },
  ];
  const snapshot = {
    groups: [{ groupId: 'ribonclock', totalSessions: 65 }],
    github: { openIssuesCount: 5, recentAgentPRs: [{ state: 'open' }] },
  };
  const metrics = {
    windows: {
      '24h': {
        total_requests: 300,
        peak_rps: 1.5,
        by_domain: { ribonclock: 250, dollykiss: 50 },
        errors: { status_4xx: 3, status_5xx: 1 },
      },
    },
  };

  const today = buildDailyHistoryEntry('2026-12-20', snapshot, metrics);
  assert.equal(today.totalRequests24h, 300);
  assert.equal(today.groupSessions.ribonclock, 65);

  const deltas = computeHistoryDeltas(existing, today);
  assert.equal(deltas.previousDay.requests24hDeltaPct, 50);
  assert.equal(deltas.previousDay.errors5xx24hDiff, 1);
  assert.equal(deltas.previousDay.openIssuesDiff, -1);
  assert.equal(deltas.previousWeek.requests24hDeltaPct, 200);

  const updated = updateShortTermHistory(existing, today, 2);
  assert.deepEqual(updated.map((e) => e.date), ['2026-12-19', '2026-12-20']);
});
