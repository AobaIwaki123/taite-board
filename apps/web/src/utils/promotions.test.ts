import test from 'node:test';
import assert from 'node:assert/strict';
import { extractPromotionsPayload, resolvePromotionsUrl } from './promotions.ts';

test('resolvePromotionsUrl derives standalone group promotions.json path', () => {
  assert.equal(resolvePromotionsUrl({ id: 'ribonclock' }), 'data/groups/ribonclock/promotions.json');
  assert.equal(resolvePromotionsUrl({ id: 'dollykiss' }), 'data/groups/dollykiss/promotions.json');
});

test('extractPromotionsPayload supports wrapped document, bare array, and rejects invalid shapes', () => {
  const wrapped = extractPromotionsPayload({
    schema_version: 1,
    group_id: 'ribonclock',
    promotions: [{ id: 'p1', title: '告知', cta_url: 'https://example.com' }],
  });
  assert.equal(wrapped?.length, 1);
  assert.equal(wrapped?.[0].id, 'p1');

  const empty = extractPromotionsPayload({ promotions: [] });
  assert.deepEqual(empty, []);

  const bare = extractPromotionsPayload([{ id: 'p2', title: '告知2', cta_url: 'https://example.com/2' }]);
  assert.equal(bare?.length, 1);

  assert.equal(extractPromotionsPayload(null), null);
  assert.equal(extractPromotionsPayload({ other: true }), null);
});
