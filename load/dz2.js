import { fail } from 'k6';
import exec from 'k6/execution';
import http from 'k6/http';
import { Counter, Rate } from 'k6/metrics';

const mode = __ENV.LOAD_MODE || 'mixed';
const rate = Number(__ENV.LOAD_RATE || 2);
const seconds = Number(__ENV.LOAD_SECONDS || 30);
const app = 'http://app:8080';
if (!['mixed', 'heavy'].includes(mode) || !Number.isInteger(rate) || rate < 1 ||
    !Number.isInteger(seconds) || seconds < 1 || rate * seconds > 30000) {
  throw Error('Invalid LOAD_MODE, LOAD_RATE or LOAD_SECONDS');
}

const weights = [
  ['list', 30], ['card', 38], ['create', 9], ['comment', 14],
  ['take', 5], ['close', 3], ['summary', 1],
];
const plan = weights.flatMap(([op, weight]) => Array(weight).fill(op));
// A step relatively prime to 100 mixes the operations without changing the exact cycle weights.
const planIndex = i => (i * 37 + 13) % plan.length;
const limits = { list: 200, card: 200, create: 201, comment: 201, take: 200, close: 200, summary: 200 };
const errors = new Rate('dz2_errors');
const bad = new Counter('dz2_bad_requests');
const sent = new Counter('dz2_sent_requests');
const conflicts = new Counter('dz2_business_conflicts');
const expectedOK = http.expectedStatuses(200);
const expectedCreated = http.expectedStatuses(201);
const expectedTransition = http.expectedStatuses(200, 409);

export const options = {
  discardResponseBodies: true,
  summaryTrendStats: ['med', 'p(95)', 'max', 'count'],
  scenarios: {
    [mode]: {
      executor: 'constant-arrival-rate', rate, timeUnit: '1s', duration: seconds + 's',
      preAllocatedVUs: Math.max(12, Math.ceil(rate * 0.6) + 10),
      maxVUs: Math.max(24, Math.ceil(rate * 0.8) + 20), gracefulStop: '12s',
    },
  },
  thresholds: { 'http_req_duration{phase:load}': ['p(95)<500'], dz2_errors: ['rate<0.01'] },
};

export function setup() {
  const r = http.post(app + '/login', {
    login: __ENV.PERF_LOGIN || 'bench_agent', password: __ENV.PERF_PASSWORD || 'demo',
  }, { redirects: 0, tags: { phase: 'setup' } });
  const cookie = (r.cookies.support_desk_session || [])[0];
  if (r.status !== 303 || !cookie) fail('Load account did not receive a session');

  // Use two disjoint pools from the reproducible work dataset. No fixture HTTP request
  // is needed per iteration and concurrent writes never target the same status transition.
  const fresh = [], active = [];
  for (let i = 0; i < 50000; i++) {
    const status = (Math.floor(i / 10) + 2 * (i % 10)) % 3;
    if (status === 0) fresh.push(i + 1);
    if (status === 1) active.push(i + 1);
  }
  console.log('DZ2_ACTIVE ' + mode + ' ' + rate + ' rps');
  return { cookie: cookie.value, fresh, active };
}

function ticketID(i) { return 1 + ((i * 9973 + 17) % 50000); }

export default function (data) {
  const i = exec.scenario.iterationInTest;
  const slot = planIndex(i);
  const op = mode === 'heavy' ? 'summary' : plan[slot];
  const id = ticketID(i);
  let method = 'GET', path, body;
  switch (op) {
    case 'list': path = '/api/tickets?status=new&page=1'; break;
    case 'card': path = '/api/tickets/' + id; break;
    case 'summary': path = '/api/summary'; break;
    case 'create':
      method = 'POST'; path = '/api/tickets';
      body = { title: 'ДЗ 2, операция ' + i, body: 'Синтетическая заявка k6', category_id: i % 10 + 1 }; break;
    case 'comment':
      method = 'POST'; path = '/api/tickets/' + id + '/comments';
      body = { body: 'Синтетический комментарий k6' }; break;
    case 'take': case 'close': {
      const pool = op === 'take' ? data.fresh : data.active;
      const perCycle = op === 'take' ? 5 : 3;
      const index = Math.floor(i / 100) * perCycle + slot - plan.indexOf(op);
      const target = pool[index];
      if (!target) fail('No eligible ticket left');
      method = 'PATCH'; path = '/api/tickets/' + target + '/status';
      body = { status: op === 'take' ? 'in_progress' : 'closed' }; break;
    }
  }
  const transition = op === 'take' || op === 'close';
  const r = http.request(method, app + path, body ? JSON.stringify(body) : null, {
    cookies: { support_desk_session: { value: data.cookie, replace: true } },
    headers: body ? { 'Content-Type': 'application/json' } : {},
    redirects: 0, timeout: '10s', tags: { phase: 'load', operation: op, name: op },
    responseCallback: transition ? expectedTransition : (method === 'POST' ? expectedCreated : expectedOK),
  });
  const conflict = transition && r.status === 409;
  const error = r.status !== limits[op] && !conflict;
  const tags = { operation: op, status: String(r.status) };
  sent.add(1, tags);
  errors.add(error);
  if (conflict) conflicts.add(1, tags);
  if (error) {
    bad.add(1, tags);
    if (i < 50 || i % 25 === 0) console.warn('DZ2_ERROR op=' + op + ' status=' + r.status + ' reason=' + (r.error || 'HTTP'));
  }
}

export function handleSummary(data) {
  const m = data.metrics;
  const sentCount = m.dz2_sent_requests?.values?.count ?? 0;
  const duration = m['http_req_duration{phase:load}']?.values || {};
  const out = {
    mode, rate, seconds,
    p50: duration.med ?? null, p95: duration['p(95)'] ?? null, max: duration.max ?? null,
    error_rate: m.dz2_errors?.values?.rate ?? null, errors: m.dz2_bad_requests?.values?.count ?? 0,
    dropped: m.dropped_iterations?.values?.count ?? 0, conflicts: m.dz2_business_conflicts?.values?.count ?? 0,
    sent: sentCount, actual_rps: sentCount / seconds,
  };
  return {
    stdout: 'DZ2 ' + mode + ' ' + rate + ' RPS | p50=' + (out.p50?.toFixed(2) ?? '-') +
      ' p95=' + (out.p95?.toFixed(2) ?? '-') + ' max=' + (out.max?.toFixed(2) ?? '-') +
      ' ms | error=' + ((out.error_rate ?? 0)*100).toFixed(2) + '% | dropped=' +
      out.dropped + ' | actual=' + out.actual_rps.toFixed(2) + ' RPS\n',
    ['/results/' + (__ENV.LOAD_RUN || mode + '-' + rate) + '.json']: JSON.stringify(out, null, 2) + '\n',
  };
}
