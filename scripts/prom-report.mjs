#!/usr/bin/env node
/**
 * Queries kube-prometheus-stack Prometheus via kubectl API proxy (or --prom-url)
 * and outputs domain-grouped access counts, peak RPS, error counts, and pod load
 * for quick AI inspection.
 */
import { execFileSync } from 'node:child_process';
import { pathToFileURL } from 'node:url';

const DEFAULT_PROXY_PATH =
  '/api/v1/namespaces/observability/services/kube-prometheus-stack-prometheus:9090/proxy/api/v1/query';

export function buildReportQueries(windows = ['1h', '24h', '7d'], namespace = 'ribonclock') {
  const winQueries = {};
  for (const w of windows) {
    winQueries[w] = {
      byDomain: `sum by (domain) (round(increase(ribonclock_http_requests_total[${w}])))`,
      byRoute: `sum by (route) (round(increase(ribonclock_http_requests_total[${w}])))`,
      byStatusClass: `sum by (status) (round(increase(ribonclock_http_requests_total[${w}])))`,
      peakRps: `max_over_time((sum(rate(ribonclock_http_requests_total[1m])))[${w}:1m])`,
    };
  }
  return {
    windows: winQueries,
    currentRps: 'sum(rate(ribonclock_http_requests_total[5m]))',
    podCpuCores: `sum by (container) (rate(container_cpu_usage_seconds_total{namespace="${namespace}",container!=""}[5m]))`,
    podMemoryBytes: `sum by (container) (container_memory_working_set_bytes{namespace="${namespace}",container!=""})`,
    podMemoryLimits: `sum by (container) (kube_pod_container_resource_limits{namespace="${namespace}",resource="memory"})`,
    podNetworkTxBytesPerSec: `sum(rate(container_network_transmit_bytes_total{namespace="${namespace}"}[5m]))`,
  };
}

export function parsePromVector(payload, labelKey = null) {
  if (!payload || payload.status !== 'success') {
    return labelKey ? {} : 0;
  }
  const results = Array.isArray(payload.data?.result) ? payload.data.result : [];
  if (!labelKey) {
    if (results.length === 0) return 0;
    const n = Number(results[0]?.value?.[1] ?? 0);
    return Number.isFinite(n) ? n : 0;
  }
  const out = {};
  for (const item of results) {
    const k = String(item?.metric?.[labelKey] || 'unknown');
    const n = Number(item?.value?.[1] ?? 0);
    out[k] = Number.isFinite(n) ? (out[k] || 0) + n : out[k] || 0;
  }
  return out;
}

export function queryPrometheusViaKubectl(promql) {
  const rawPath = `${DEFAULT_PROXY_PATH}?query=${encodeURIComponent(promql)}`;
  const stdout = execFileSync('kubectl', ['get', '--raw', rawPath], {
    encoding: 'utf8',
    stdio: ['ignore', 'pipe', 'pipe'],
  });
  return JSON.parse(stdout);
}

export async function queryPrometheusViaHttp(promUrl, promql) {
  const base = promUrl.replace(/\/$/, '');
  const res = await fetch(`${base}/api/v1/query?query=${encodeURIComponent(promql)}`);
  if (!res.ok) {
    throw new Error(`Prometheus HTTP ${res.status} for query: ${promql}`);
  }
  return await res.json();
}

export async function collectPrometheusReport({
  windows = ['1h', '24h', '7d'],
  namespace = 'ribonclock',
  queryFn = null,
  promUrl = '',
} = {}) {
  const execQuery =
    queryFn ||
    (promUrl ? (q) => queryPrometheusViaHttp(promUrl, q) : (q) => Promise.resolve(queryPrometheusViaKubectl(q)));

  const spec = buildReportQueries(windows, namespace);
  const windowStats = {};

  for (const w of windows) {
    const q = spec.windows[w];
    const [domainRes, routeRes, statusRes, peakRes] = await Promise.all([
      execQuery(q.byDomain),
      execQuery(q.byRoute),
      execQuery(q.byStatusClass),
      execQuery(q.peakRps),
    ]);
    const byDomain = parsePromVector(domainRes, 'domain');
    const byRoute = parsePromVector(routeRes, 'route');
    const byStatus = parsePromVector(statusRes, 'status');
    const total = Object.values(byDomain).reduce((acc, v) => acc + v, 0);
    let errors4xx = 0;
    let errors5xx = 0;
    for (const [code, count] of Object.entries(byStatus)) {
      if (code.startsWith('4')) errors4xx += count;
      if (code.startsWith('5')) errors5xx += count;
    }
    windowStats[w] = {
      total_requests: Math.round(total),
      peak_rps: Number(parsePromVector(peakRes).toFixed(4)),
      by_domain: Object.fromEntries(Object.entries(byDomain).map(([k, v]) => [k, Math.round(v)])),
      by_route: Object.fromEntries(Object.entries(byRoute).map(([k, v]) => [k, Math.round(v)])),
      errors: {
        status_4xx: Math.round(errors4xx),
        status_5xx: Math.round(errors5xx),
      },
    };
  }

  const [rpsRes, cpuRes, memRes, limitRes, txRes] = await Promise.all([
    execQuery(spec.currentRps),
    execQuery(spec.podCpuCores),
    execQuery(spec.podMemoryBytes),
    execQuery(spec.podMemoryLimits),
    execQuery(spec.podNetworkTxBytesPerSec),
  ]);

  const memBytes = parsePromVector(memRes, 'container');
  const memLimits = parsePromVector(limitRes, 'container');
  const cpuCores = parsePromVector(cpuRes, 'container');

  const containers = {};
  for (const name of new Set([...Object.keys(memBytes), ...Object.keys(cpuCores)])) {
    const usedMb = Number(((memBytes[name] || 0) / (1024 * 1024)).toFixed(2));
    const limitMb = Number(((memLimits[name] || 0) / (1024 * 1024)).toFixed(2));
    containers[name] = {
      cpu_millicores: Number(((cpuCores[name] || 0) * 1000).toFixed(2)),
      memory_mib: usedMb,
      memory_limit_mib: limitMb,
      memory_pct_of_limit: limitMb > 0 ? Number(((usedMb / limitMb) * 100).toFixed(1)) : null,
    };
  }

  return {
    generated_at: new Date().toISOString(),
    namespace,
    current_rps_5m: Number(parsePromVector(rpsRes).toFixed(4)),
    network_tx_kbps_5m: Number((parsePromVector(txRes) / 1024).toFixed(2)),
    windows: windowStats,
    containers,
  };
}

export function formatMarkdownReport(report) {
  const lines = [
    `# Prometheus Domain Traffic & Pod Load (${report.namespace})`,
    `Generated: ${report.generated_at}`,
    `Current RPS (5m): ${report.current_rps_5m} req/s | Network TX (5m): ${report.network_tx_kbps_5m} KiB/s`,
    '',
    '## Traffic by Window',
    '| Window | Total Requests | Peak RPS | 4xx | 5xx | Domains |',
    '| --- | ---: | ---: | ---: | ---: | --- |',
  ];
  for (const [w, stats] of Object.entries(report.windows)) {
    const domains = Object.entries(stats.by_domain)
      .sort((a, b) => b[1] - a[1])
      .map(([d, n]) => `${d}=${n}`)
      .join(', ');
    lines.push(
      `| ${w} | ${stats.total_requests} | ${stats.peak_rps} | ${stats.errors.status_4xx} | ${stats.errors.status_5xx} | ${domains || '-'} |`,
    );
  }
  lines.push('', '## Pod Container Load', '| Container | CPU (mCores) | Memory (MiB) | Limit (MiB) | Limit Usage |', '| --- | ---: | ---: | ---: | ---: |');
  for (const [name, c] of Object.entries(report.containers)) {
    const pct = c.memory_pct_of_limit != null ? `${c.memory_pct_of_limit}%` : '-';
    lines.push(`| ${name} | ${c.cpu_millicores} | ${c.memory_mib} | ${c.memory_limit_mib || '-'} | ${pct} |`);
  }
  return lines.join('\n');
}

function parseCliArgs(argv) {
  const opts = { json: false, windows: ['1h', '24h', '7d'], promUrl: '', namespace: 'ribonclock' };
  for (let i = 0; i < argv.length; i++) {
    const arg = argv[i];
    if (arg === '--json') opts.json = true;
    else if (arg === '--windows' && argv[i + 1]) opts.windows = argv[++i].split(',').map((s) => s.trim()).filter(Boolean);
    else if (arg === '--prom-url' && argv[i + 1]) opts.promUrl = argv[++i];
    else if (arg === '--namespace' && argv[i + 1]) opts.namespace = argv[++i];
  }
  return opts;
}

if (process.argv[1] && import.meta.url === pathToFileURL(process.argv[1]).href) {
  const opts = parseCliArgs(process.argv.slice(2));
  const report = await collectPrometheusReport(opts);
  if (opts.json) {
    console.log(JSON.stringify(report, null, 2));
  } else {
    console.log(formatMarkdownReport(report));
  }
}
