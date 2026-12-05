import test from 'node:test';
import assert from 'node:assert/strict';
import {
  deriveFormFromItem,
  isUnsafeFallbackTitleLine,
  shouldUsePatchEndpoint,
} from './adminForm.ts';

test('deriveFormFromItem does not turn bonus item quotes or greetings into title on patch posts', () => {
  const form = deriveFormFromItem({
    text: `🎁 12/13の入場特典が決定！

当日、リボンクロックお目当てでご入場いただいた方に、
『ソロワイドチェキ（推しメンからのサイン入り）』をプレゼント！🎀

前売りチケットは予定枚数終了となっておりますので、ぜひ当日券にてリボンクロックをお目当てにご入場ください🫶🏻✨

皆さまのご来場をお待ちしております♡`,
    candidate: {
      date: '2026-12-13',
      admission_bonus: 'ソロワイドチェキ（推しメンからのサイン入り）',
      special_notes: '前売りチケットは予定枚数終了となっておりますので、ぜひ当日券にてリボンクロックをお目当てにご入場ください',
      is_patch: true,
    },
  });

  assert.equal(form.isPatch, true);
  assert.equal(form.title, '');
  assert.equal(form.date, '2026-12-13');
  assert.equal(form.bonus, 'ソロワイドチェキ（推しメンからのサイン入り）');
  assert.equal(shouldUsePatchEndpoint(form, 1), true);
  assert.equal(shouldUsePatchEndpoint(form, 0), false);
});

test('deriveFormFromItem suppresses fallback title when candidate omits title and is_patch is unset', () => {
  const form = deriveFormFromItem({
    text: `🎁 12/13の入場特典が決定！
『ソロワイドチェキ』をプレゼント！
皆さまのご来場をお待ちしております♡`,
    candidate: {
      date: '2026-12-13',
      admission_bonus: 'ソロワイドチェキ',
    },
  });

  assert.equal(form.isPatch, true);
  assert.equal(form.title, '');
});

test('deriveFormFromItem keeps real event title when full event details exist', () => {
  const form = deriveFormFromItem({
    text: `🎀『MARQUEE祭 mini Vol.362』🎀
12/13(日) Spotify O-nest
出演 12:05-12:25`,
    candidate: {
      date: '2026-12-13',
      venue_raw: 'Spotify O-nest',
      live_start_raw: '12:05',
      live_end_raw: '12:25',
    },
  });

  assert.equal(form.isPatch, false);
  assert.equal(form.title, 'MARQUEE祭 mini Vol.362');
  assert.equal(shouldUsePatchEndpoint(form, 1), false);
});

test('shouldUsePatchEndpoint respects overwrite and manual title overrides', () => {
  const base = deriveFormFromItem({
    text: '12/13 特典情報',
    candidate: { date: '2026-12-13', admission_bonus: '写メ券', is_patch: true },
  });
  assert.equal(shouldUsePatchEndpoint(base, 1), true);
  assert.equal(shouldUsePatchEndpoint({ ...base, overwrite: true, targetSessionId: '20261213-1' }, 1), false);
  assert.equal(shouldUsePatchEndpoint({ ...base, title: '明示タイトル' }, 1), false);
  assert.equal(shouldUsePatchEndpoint({ ...base, targetSessionId: '20261213-1' }, 0), true);
});

test('isUnsafeFallbackTitleLine rejects prose, hashtags, gifts, and URLs', () => {
  for (const bad of [
    '『ソロワイドチェキ』をプレゼント！',
    '🎁 12/13の入場特典が決定！',
    '皆さまのご来場をお待ちしております♡',
    'https://ticketdive.com/event/abc',
    '#リボクロ',
    '※ドリンク代別途',
  ]) {
    assert.equal(isUnsafeFallbackTitleLine(bad), true, `expected unsafe for ${bad}`);
  }
  assert.equal(isUnsafeFallbackTitleLine('『はなまるっ Vol.162』'), false);
});
