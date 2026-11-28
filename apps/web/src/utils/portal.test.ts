import test from 'node:test';
import assert from 'node:assert/strict';
import {
  deriveNextEventPreview,
  formatShortPortalDate,
  PENDING_NEXT_EVENT,
} from './portal.ts';

test('formatShortPortalDate formats YYYY-MM-DD with Japanese weekday', () => {
  assert.equal(formatShortPortalDate('2026-11-29'), '11/29 (日)');
  assert.equal(formatShortPortalDate('invalid'), 'invalid');
});

test('deriveNextEventPreview selects nearest upcoming session', () => {
  const now = new Date('2026-11-28T15:00:00+09:00');
  const preview = deriveNextEventPreview(
    {
      sessions: [
        {
          id: '20261120-1',
          date: '2026-11-20',
          title: '過去公演',
          venue: { name: '渋谷RING' },
          live: { start_time: '18:00', end_time: '18:25' },
          benefit: { start_time: '18:45', end_time: '19:45' },
          status: 'scheduled',
        },
        {
          id: '20261129-1',
          date: '2026-11-29',
          title: '次回ライブテスト',
          venue: { name: 'Spotify O-EAST' },
          live: { start_time: '12:00', end_time: '12:25' },
          benefit: { start_time: '12:40', end_time: '13:40' },
          status: 'scheduled',
        },
      ],
    },
    now,
  );
  assert.deepEqual(preview, {
    date: '11/29 (日)',
    title: '次回ライブテスト',
    venue: 'Spotify O-EAST',
  });
});

test('deriveNextEventPreview falls back to PENDING_NEXT_EVENT when all sessions have ended', () => {
  const now = new Date('2026-11-28T23:00:00+09:00');
  const preview = deriveNextEventPreview(
    {
      current_next_id: '20261120-1',
      sessions: [
        {
          id: '20261120-1',
          date: '2026-11-20',
          title: '過去公演',
          venue: { name: '渋谷RING' },
          live: { start_time: '18:00', end_time: '18:25' },
          benefit: { start_time: '18:45', end_time: '19:45' },
          status: 'scheduled',
        },
      ],
    },
    now,
  );
  assert.deepEqual(preview, PENDING_NEXT_EVENT);
});

test('deriveNextEventPreview handles empty or null schedule documents', () => {
  assert.deepEqual(deriveNextEventPreview(null), PENDING_NEXT_EVENT);
  assert.deepEqual(deriveNextEventPreview({ sessions: [] }), PENDING_NEXT_EVENT);
});
