import { check, fail, sleep } from 'k6';
import exec from 'k6/execution';
import http from 'k6/http';
import { Counter, Trend } from 'k6/metrics';

const baseURL = 'http://app:8080';
const mode = __ENV.MODE || 'smoke';
const dataset = __ENV.DATASET || 'local';
if (!['smoke', 'baseline', 'load', 'profile'].includes(mode)) throw new Error('MODE: use smoke, baseline, load or profile');
if (!['local', 'small', 'work'].includes(dataset)) throw new Error('DATASET: use small or work for a baseline');
const profiling = mode === 'profile';
const baseline = mode === 'baseline' || profiling;
if (baseline && dataset === 'local') throw new Error('Set DATASET=small or DATASET=work');
const profileRun = __ENV.PROFILE_RUN_ID || '';
const profileOperation = __ENV.PROFILE_OPERATION || 'all';
if (profiling && !/^[a-zA-Z0-9_-]{1,70}$/.test(profileRun)) throw new Error('Set PROFILE_RUN_ID for a profile run');

function integer(name, fallback, min) {
  const value = Number(__ENV[name] || fallback);
  if (!Number.isSafeInteger(value) || value < min) throw new Error(name + ' must be an integer >= ' + min);
  return value;
}

const repeats = baseline ? integer('REPEATS', 30, 20) : 1;
const warmup = baseline ? integer('WARMUP', 5, 1) : 0;
const vus = mode === 'load' ? integer('VUS', 10, 1) : 1;
const duration = __ENV.DURATION || '1m';
const categoryID = integer('CATEGORY_ID', 1, 1);
const readTicketID = integer('READ_TICKET_ID', 0, 0);

const includeSummary = mode === 'smoke' || baseline;
const timings = {
  list_tickets: new Trend('api_list_tickets', true),
  read_ticket: new Trend('api_read_ticket', true),
  create_ticket: new Trend('api_create_ticket', true),
  add_comment: new Trend('api_add_comment', true),
  take_ticket: new Trend('api_take_ticket', true),
  close_ticket: new Trend('api_close_ticket', true),
};
if (includeSummary) timings.read_summary = new Trend('api_read_summary', true);
if (profiling && profileOperation !== 'all' && !Object.hasOwn(timings, profileOperation)) {
  throw new Error('Unknown PROFILE_OPERATION: ' + profileOperation);
}
const profileHTTP = profiling ? new Trend('profile_http_ms', true) : null;
const completed = new Counter('measured_workflows');

export const options = {
  summaryTrendStats: ['med', 'p(95)', 'max', 'count'],
  scenarios: {
    tickets: mode === 'load'
      ? { executor: 'constant-vus', vus, duration, gracefulStop: '30s' }
      : { executor: 'shared-iterations', vus: 1, iterations: repeats + warmup, maxDuration: '10m' },
  },
  thresholds: {
    checks: ['rate==1'],
    measured_workflows: [mode === 'load' ? 'count>0' : 'count==' + repeats],
  },
};

export function setup() {
  let ready = false;
  for (let attempt = 0; attempt < 20; attempt++) {
    if (http.get(baseURL + '/healthz', { redirects: 0, timeout: '2s' }).status === 200) {
      ready = true;
      break;
    }
    sleep(0.5);
  }
  if (!ready) fail('Application is not ready. Start the stack and check docker compose logs app.');

  const response = http.post(baseURL + '/login', {
    login: __ENV.PERF_LOGIN || 'demo',
    password: __ENV.PERF_PASSWORD || 'demo',
  }, { redirects: 0 });
  const session = (response.cookies.support_desk_session || [])[0];
  if (!check(response, { 'login returns 303 and a session cookie': r => r.status === 303 && !!session })) {
    fail('Login failed. Check PERF_LOGIN and PERF_PASSWORD.');
  }
  return { session: session.value };
}

function request(session, measure, operation, method, path, input, status, validate) {
  const headers = input ? { 'Content-Type': 'application/json' } : {};
  const requestID = profiling ? 'k6p-' + profileRun + '-' + exec.scenario.iterationInTest + '-' + operation : '';
  if (requestID) headers['X-Request-ID'] = requestID;
  const response = http.request(method, baseURL + path, input ? JSON.stringify(input) : null, {
    cookies: { support_desk_session: { value: session, replace: true } },
    headers,
    redirects: 0,
    tags: { name: operation },
  });
  let body;
  try {
    body = response.json();
  } catch (_) {
    body = null;
  }
  const ok = check(response, {
    [operation + ': status ' + status]: r => r.status === status,
    [operation + ': valid JSON response']: () => body && validate(body),
  });
  if (!ok) {
    fail(operation + ' returned HTTP ' + response.status +
      ' (check category and use an agent account for status changes)');
  }
  if (measure && (!profiling || profileOperation === 'all' || profileOperation === operation)) {
    timings[operation].add(response.timings.duration);
    if (profiling) profileHTTP.add(response.timings.duration, { request_id: requestID, operation });
  }
  return body;
}

export default function ({ session }) {
  const measure = exec.scenario.iterationInTest >= warmup;

  request(session, measure, 'list_tickets', 'GET', '/api/tickets?status=new&page=1', null, 200,
    b => Array.isArray(b.items) && b.items.length <= 20 && Number.isInteger(b.total) && b.page_size === 20);

  if (includeSummary) {
    request(session, measure, 'read_summary', 'GET', '/api/summary', null, 200,
      b => Array.isArray(b.categories) && b.categories.every(validSummaryCategory));
  }

  const ticket = request(session, measure, 'create_ticket', 'POST', '/api/tickets',
    { title: 'k6 ' + mode + ' ' + exec.scenario.iterationInTest, body: 'Учебная заявка k6', category_id: categoryID },
    201, b => Number.isSafeInteger(b.id) && b.id > 0 && b.status === 'new');
  const path = '/api/tickets/' + ticket.id;

  request(session, measure, 'add_comment', 'POST', path + '/comments', { body: 'Комментарий k6' },
    201, b => Number.isSafeInteger(b.id) && b.id > 0 && b.body === 'Комментарий k6');

  const detailID = readTicketID || ticket.id;
  request(session, measure, 'read_ticket', 'GET', '/api/tickets/' + detailID, null, 200,
    b => b.id === detailID && Array.isArray(b.comments) && typeof b.reaction?.state === 'string');

  request(session, measure, 'take_ticket', 'PATCH', path + '/status', { status: 'in_progress' },
    200, b => b.id === ticket.id && b.status === 'in_progress');
  request(session, measure, 'close_ticket', 'PATCH', path + '/status', { status: 'closed' },
    200, b => b.id === ticket.id && b.status === 'closed');

  if (measure) completed.add(1);
  if (mode === 'load') sleep(1);
}

function validSummaryCategory(row) {
  return row && typeof row.category === 'string'
    && Number.isInteger(row.category_id)
    && Number.isInteger(row.open_count) && row.open_count >= 0
    && Number.isInteger(row.overdue_count) && row.overdue_count >= 0
    && row.overdue_count <= row.open_count
    && (row.open_count === 0
      ? row.overdue_share === null
      : row.overdue_share === row.overdue_count / row.open_count);
}

export function handleSummary(data) {
  const operations = {};
  const lines = ['k6 ' + mode + ' / ' + dataset + ' (ms)', 'operation\tp50\tp95\tmax\tcount'];
  for (const name of Object.keys(timings)) {
    if (profiling && profileOperation !== 'all' && profileOperation !== name) continue;
    const values = data.metrics['api_' + name]?.values || {};
    const stats = { p50: values.med ?? null, p95: values['p(95)'] ?? null, max: values.max ?? null, count: values.count ?? 0 };
    operations[name] = stats;
    const time = value => value == null ? '-' : value.toFixed(2);
    lines.push([name, time(stats.p50), time(stats.p95), time(stats.max), stats.count].join('\t'));
  }
  const workflows = data.metrics.measured_workflows?.values?.count ?? 0;
  const checkRate = data.metrics.checks?.values?.rate ?? 0;
  lines.push('Completed measured workflows: ' + workflows + '; check rate: ' + checkRate);
  const report = {
    mode, dataset, vus, warmup, category_id: categoryID, read_ticket_id: readTicketID || null, workflows, check_rate: checkRate,
    samples_requested: mode === 'load' ? null : repeats, duration: mode === 'load' ? duration : null, operations,
  };
  const stdout = lines.join('\n') + '\n';
  if (profiling) return { stdout };
  return {
    stdout,
    ['/reports/' + mode + '-' + dataset + '.json']: JSON.stringify(report, null, 2) + '\n',
  };
}
