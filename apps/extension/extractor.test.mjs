import test from 'node:test';
import assert from 'node:assert/strict';
import { createRequire } from 'node:module';

const require = createRequire(import.meta.url);
const {
  matchTargetProfilePath,
  normalizeOwnStatusURL,
  isValidCanonicalStatusURL,
  extractOwnStatusURLsFromLinks,
  filterUnsentStatuses,
  chunkArray,
} = require('./extractor.js');

const GROUPS = [
  { groupId: 'ribonclock', xAccount: 'Ribbon_Clock' },
  { groupId: 'dollykiss', xAccount: 'dollykiss_staff' },
  { groupId: 'level7', xAccount: 'LEVEL7_koshiki' },
];

test('matchTargetProfilePath matches profile and /media case-insensitively', () => {
  assert.deepEqual(matchTargetProfilePath('/Ribbon_Clock', GROUPS), {
    groupId: 'ribonclock',
    xAccount: 'Ribbon_Clock',
  });
  assert.deepEqual(matchTargetProfilePath('/ribbon_clock/media', GROUPS), {
    groupId: 'ribonclock',
    xAccount: 'Ribbon_Clock',
  });
  assert.deepEqual(matchTargetProfilePath('/LEVEL7_koshiki/', GROUPS), {
    groupId: 'level7',
    xAccount: 'LEVEL7_koshiki',
  });
});

test('matchTargetProfilePath rejects home, search, status detail, and unknown accounts', () => {
  assert.equal(matchTargetProfilePath('/home', GROUPS), null);
  assert.equal(matchTargetProfilePath('/search', GROUPS), null);
  assert.equal(matchTargetProfilePath('/Ribbon_Clock/status/2133879965443608727', GROUPS), null);
  assert.equal(matchTargetProfilePath('/Ribbon_Clock/with_replies', GROUPS), null);
  assert.equal(matchTargetProfilePath('/other_account', GROUPS), null);
});

test('normalizeOwnStatusURL strips query params and /photo suffix for target account', () => {
  assert.deepEqual(
    normalizeOwnStatusURL('/ribbon_clock/status/2133879965443608727?a=abc&s=20', 'Ribbon_Clock'),
    {
      url: 'https://x.com/Ribbon_Clock/status/2133879965443608727',
      statusId: '2133879965443608727',
    }
  );
  assert.deepEqual(
    normalizeOwnStatusURL('https://x.com/Ribbon_Clock/status/2133849766031495498/photo/1', 'Ribbon_Clock'),
    {
      url: 'https://x.com/Ribbon_Clock/status/2133849766031495498',
      statusId: '2133849766031495498',
    }
  );
});

test('normalizeOwnStatusURL rejects foreign accounts, non-X hosts, and invalid paths', () => {
  assert.equal(
    normalizeOwnStatusURL('https://x.com/marquee_matsuri/status/2128685976390365267', 'Ribbon_Clock'),
    null
  );
  assert.equal(
    normalizeOwnStatusURL('https://evil.example/Ribbon_Clock/status/2133879965443608727', 'Ribbon_Clock'),
    null
  );
  assert.equal(normalizeOwnStatusURL('/Ribbon_Clock/status/notanumber', 'Ribbon_Clock'), null);
});

test('extractOwnStatusURLsFromLinks keeps only timestamped own posts and excludes reposts/quotes', () => {
  const links = [
    { href: '/Ribbon_Clock/status/2133879965443608727', hasTimeChild: true },
    { href: '/Ribbon_Clock/status/2133879965443608727/photo/1', hasTimeChild: false },
    { href: '/Ribbon_Clock/status/2133879965443608727', hasTimeChild: true }, // duplicate
    { href: '/marquee_matsuri/status/2128685976390365267', hasTimeChild: true }, // reposted foreign tweet
    { href: '/Ribbon_Clock/status/2133849766031495498', hasTimeChild: false }, // inline link without <time>
    { href: '/ribbon_clock/status/2133876216084267125?s=20', hasTimeChild: true },
  ];

  const out = extractOwnStatusURLsFromLinks(links, 'Ribbon_Clock');
  assert.deepEqual(out, [
    {
      url: 'https://x.com/Ribbon_Clock/status/2133879965443608727',
      statusId: '2133879965443608727',
    },
    {
      url: 'https://x.com/Ribbon_Clock/status/2133876216084267125',
      statusId: '2133876216084267125',
    },
  ]);
});

test('extractOwnStatusURLsFromLinks falls back to own status links when <time> anchors are absent (e.g. /media grid)', () => {
  const mediaGridLinks = [
    { href: '/Ribbon_Clock/status/2133879965443608727/photo/1', hasTimeChild: false },
    { href: '/Ribbon_Clock/status/2133879965443608727/analytics', hasTimeChild: false },
    { href: '/marquee_matsuri/status/2128685976390365267/photo/1', hasTimeChild: false },
    { href: '/ribbon_clock/status/2133849766031495498/video/1', hasTimeChild: false },
  ];

  const out = extractOwnStatusURLsFromLinks(mediaGridLinks, 'Ribbon_Clock');
  assert.deepEqual(out, [
    {
      url: 'https://x.com/Ribbon_Clock/status/2133879965443608727',
      statusId: '2133879965443608727',
    },
    {
      url: 'https://x.com/Ribbon_Clock/status/2133849766031495498',
      statusId: '2133849766031495498',
    },
  ]);
});

test('isValidCanonicalStatusURL enforces strict canonical URL shape', () => {
  assert.equal(isValidCanonicalStatusURL('https://x.com/Ribbon_Clock/status/2133879965443608727'), true);
  assert.equal(isValidCanonicalStatusURL('https://x.com/Ribbon_Clock/status/2133879965443608727?s=20'), false);
  assert.equal(isValidCanonicalStatusURL('http://x.com/Ribbon_Clock/status/2133879965443608727'), false);
  assert.equal(isValidCanonicalStatusURL('https://ribonclock.iorin.net/api/admin/stats'), false);
});

test('filterUnsentStatuses skips sent IDs and caps ring buffer', () => {
  const entries = [
    { url: 'https://x.com/Ribbon_Clock/status/1', statusId: '1' },
    { url: 'https://x.com/Ribbon_Clock/status/2', statusId: '2' },
    { url: 'https://x.com/Ribbon_Clock/status/3', statusId: '3' },
  ];
  const res = filterUnsentStatuses(entries, ['1', '0'], 3);
  assert.deepEqual(res.unsent, [
    { url: 'https://x.com/Ribbon_Clock/status/2', statusId: '2' },
    { url: 'https://x.com/Ribbon_Clock/status/3', statusId: '3' },
  ]);
  assert.deepEqual(res.nextSentIds, ['0', '2', '3']);
});

test('chunkArray splits large URL batches into fixed-size chunks', () => {
  assert.deepEqual(chunkArray([], 10), []);
  assert.deepEqual(chunkArray([1, 2, 3, 4, 5], 2), [[1, 2], [3, 4], [5]]);
  assert.deepEqual(chunkArray([1, 2, 3], 10), [[1, 2, 3]]);
});
