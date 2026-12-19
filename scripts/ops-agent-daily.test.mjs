import test from 'node:test';
import assert from 'node:assert/strict';
import {
  getDailyFocus,
  auditScheduleData,
  buildFallbackConversationalMessage,
  buildLLMUserPrompt,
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
  assert.match(prompt, /絵文字は使わない/);
});
