import test from 'node:test';
import assert from 'node:assert/strict';
import {
  shouldSkipReview,
  runDeterministicChecks,
  buildCompactDiff,
  mergeFindings,
  formatReviewComment,
  REVIEW_MARKER,
} from './qa-agent-review.mjs';

test('shouldSkipReview skips docs-only PRs unless agent:generated label is present', () => {
  assert.equal(
    shouldSkipReview([{ filename: 'docs/ops-qa-memory.md' }, { filename: 'note/18_edgecase_shot_fix_log.md' }], []),
    true
  );
  assert.equal(
    shouldSkipReview([{ filename: 'docs/ops-qa-memory.md' }], [{ name: 'agent:generated' }]),
    false
  );
  assert.equal(
    shouldSkipReview([{ filename: 'internal/resolve/date.go' }], []),
    false
  );
});

test('runDeterministicChecks catches schedule.json bloat, DEBUG prints, and in-function regexp.MustCompile', () => {
  const findings = runDeterministicChecks([
    {
      filename: 'data/generated/schedule.json',
      additions: 4000,
      deletions: 500,
      patch: '',
    },
    {
      filename: 'internal/schedule/reconcile.go',
      additions: 10,
      deletions: 2,
      patch: [
        '@@ -10,2 +10,5 @@',
        ' func foo() {',
        '+\tfmt.Printf("DEBUG: x=%v\\n", x)',
        '+\tre := regexp.MustCompile(`[0-9]+`)',
        '+var pkgRe = regexp.MustCompile(`^ok$`)',
        ' }',
      ].join('\n'),
    },
    {
      filename: 'internal/schedule/reconcile_test.go',
      additions: 3,
      deletions: 0,
      patch: '+\tre := regexp.MustCompile(`[0-9]+`)',
    },
  ]);

  assert.equal(findings.length, 3);
  assert.equal(findings[0].severity, 'high');
  assert.match(findings[0].file, /schedule\.json/);
  assert.equal(findings[1].severity, 'high');
  assert.match(findings[1].message, /DEBUG/);
  assert.equal(findings[2].severity, 'medium');
  assert.match(findings[2].message, /regexp\.MustCompile/);

  // String literals mentioning fmt.Printf("DEBUG...") in JS files must not false-positive.
  const noFalsePositive = runDeterministicChecks([
    {
      filename: 'scripts/qa-agent-review.mjs',
      additions: 1,
      deletions: 0,
      patch: '+const msg = \'追加行に `fmt.Printf("DEBUG...")` が残存\';',
    },
  ]);
  assert.equal(noFalsePositive.length, 0);
});

test('buildCompactDiff truncates gracefully when patch exceeds maxChars', () => {
  const bigPatch = '+'.repeat(1000);
  const diff = buildCompactDiff([{ filename: 'a.go', additions: 10, deletions: 0, patch: bigPatch }], 400);
  assert.match(diff, /### a\.go/);
  assert.match(diff, /truncated/);
});

test('mergeFindings prioritizes high severity, deduplicates, and caps length', () => {
  const merged = mergeFindings(
    [{ severity: 'low', file: 'a.go', message: 'minor note' }],
    [
      { severity: 'high', file: 'b.go', message: 'critical bug' },
      { severity: 'low', file: 'a.go', message: 'minor note' },
    ],
    5
  );
  assert.equal(merged.length, 2);
  assert.equal(merged[0].severity, 'high');
  assert.equal(merged[1].severity, 'low');
});

test('formatReviewComment includes idempotent marker and clean markdown', () => {
  const body = formatReviewComment({
    verdict: 'ok',
    summary: '問題ありません。',
    findings: [],
    source: 'vertex-ai + deterministic',
    headSha: 'abcdef1234567890',
  });
  assert.ok(body.startsWith(REVIEW_MARKER));
  assert.match(body, /問題なし \(ok\)/);
  assert.match(body, /`abcdef1`/);
});
