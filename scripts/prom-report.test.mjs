import test from 'node:test';
import assert from 'node:assert/strict';
import {
  buildReportQueries,
  collectPrometheusReport,
  formatMarkdownReport,
  parsePromVector,
} from './prom-report.mjs';

test('parsePromVector aggregates labeled vectors and scalars', () => {
  const scalar = parsePromVector({ status: 'success', data: { result: [{ metric: {}, value: [1, '1.25'] }] } });
  assert.equal(scalar, 1.25);

  const byDomain = parsePromVector(
    {
      status: 'success',
      data: {
        result: [
          { metric: { domain: 'ribonclock' }, value: [1, '42'] },
          { metric: { domain: 'dollykiss' }, value: [1, '8'] },
          { metric: {}, value: [1, '5'] },
        ],
      },
    },
    'domain',
  );
  assert.deepEqual(byDomain, { ribonclock: 42, dollykiss: 8, unknown: 5 });
});

test('collectPrometheusReport and formatMarkdownReport summarize traffic and container load', async () => {
  const queries = buildReportQueries(['1h'], 'ribonclock');
  const stubResponses = new Map([
    [queries.windows['1h'].byDomain, { status: 'success', data: { result: [{ metric: { domain: 'ribonclock' }, value: [1, '120'] }] } }],
    [queries.windows['1h'].byRoute, { status: 'success', data: { result: [{ metric: { route: 'document' }, value: [1, '120'] }] } }],
    [queries.windows['1h'].byStatusClass, { status: 'success', data: { result: [{ metric: { status: '200' }, value: [1, '118'] }, { metric: { status: '404' }, value: [1, '2'] }] } }],
    [queries.windows['1h'].peakRps, { status: 'success', data: { result: [{ metric: {}, value: [1, '0.45'] }] } }],
    [queries.currentRps, { status: 'success', data: { result: [{ metric: {}, value: [1, '0.05'] }] } }],
    [queries.podCpuCores, { status: 'success', data: { result: [{ metric: { container: 'monitor' }, value: [1, '0.002'] }] } }],
    [queries.podMemoryBytes, { status: 'success', data: { result: [{ metric: { container: 'monitor' }, value: [1, String(16 * 1024 * 1024)] }] } }],
    [queries.podMemoryLimits, { status: 'success', data: { result: [{ metric: { container: 'monitor' }, value: [1, String(64 * 1024 * 1024)] }] } }],
    [queries.podNetworkTxBytesPerSec, { status: 'success', data: { result: [{ metric: {}, value: [1, '2048'] }] } }],
  ]);

  const report = await collectPrometheusReport({
    windows: ['1h'],
    namespace: 'ribonclock',
    queryFn: async (q) => stubResponses.get(q) || { status: 'success', data: { result: [] } },
  });

  assert.equal(report.windows['1h'].total_requests, 120);
  assert.equal(report.windows['1h'].errors.status_4xx, 2);
  assert.equal(report.containers.monitor.memory_pct_of_limit, 25);

  const md = formatMarkdownReport(report);
  assert.match(md, /ribonclock=120/);
  assert.match(md, /monitor \| 2 \| 16 \| 64 \| 25%/);
});
