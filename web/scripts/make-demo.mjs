// Writes the two synthetic demo reports in src/demo. Everything here is invented: hosts use
// .example, addresses use the documentation ranges, and insurance numbers fail their checksum.
import { createHash } from 'node:crypto';
import { writeFileSync } from 'node:fs';

const NOTICE =
  'SYNTHETIC DEMO REPORT: no real test produced it. ' +
  'This is a technical test of synthetic data on a test system, not legal advice. ' +
  'A location describes where a network address appears to be, not where a vendor stores data. ' +
  'Hashed, encrypted or paraphrased data can leave without being detected.';

const place = (country, region, q, c, method, detail) => {
  const side = (s) => ({ answer: s[0], grade: s[1] });
  return { country, region, left_quebec: side(q), left_canada: side(c), evidence: [{ method, detail }] };
};
const yes = ['yes', 'confirmed'];
const unknown = ['unknown', 'unknown'];
const dest = (host, ip, vendor, location) => ({ host, ip, port: 443, vendor, location });

const AI = dest('chat.us-east-1.northwind-ai.example', '192.0.2.10', 'Northwind AI',
  place('US', 'us-east-1', yes, yes, 'vendor_hostname', "The vendor's address names region us-east-1."));
const LOGS = dest('intake.maplelogs.example', '198.51.100.20', 'Maple Logs',
  place('CA', 'Ontario', ['yes', 'likely'], ['no', 'likely'], 'ip_database',
    'The location database places 198.51.100.20 in Ontario, Canada.'));
const ERRORS = dest('ingest.faultline.example', '203.0.113.44', 'Faultline',
  place('DE', 'Hesse', ['yes', 'likely'], ['yes', 'likely'], 'ip_database',
    'The location database places 203.0.113.44 in Hesse, Germany.'));
const ERRORS_BEFORE = dest('ingest.faultline.example', '198.51.100.61', 'Faultline',
  place('CA', '', unknown, ['no', 'likely'], 'ip_database',
    'The location database places 198.51.100.61 in Canada, with no province.'));
const STATS = dest('t.pagecount.example', '203.0.113.80', 'Pagecount',
  place('', '', unknown, unknown, 'none', 'The address is shared by servers in many places (anycast).'));
const MAIL = dest('api.ca-central-1.postbox.example', '198.51.100.7', 'Postbox',
  place('CA', 'ca-central-1', ['no', 'confirmed'], ['no', 'confirmed'], 'vendor_hostname',
    "The vendor's address names region ca-central-1, which is in Quebec."));
const NOBODY = dest('', '203.0.113.30', '',
  place('', '', unknown, unknown, 'none', 'The address is not in the location database.'));

const pods = {
  'support-bot': ['support-bot-7d9c5b8f6-x2k4q', '10.0.0.11'],
  'nightly-statements': ['nightly-statements-29384-h7v2m', '10.0.0.12'],
  checkout: ['checkout-5f7b9d4c8-qm6tz', '10.0.0.13'],
};

function build({ slot, day, ebpf, leaks, unreadable, known }) {
  const run_id = slot;
  const at = (s) => new Date(Date.parse(`${day}T14:00:00Z`) + s * 1000).toISOString().replace('.000Z', 'Z');
  const source = (workload) => ({ namespace: 'demo-bank-test', workload, pod: pods[workload][0], ip: pods[workload][1] });
  const id = (kind, n) => `00000000-0000-4000-8000-${kind}${String(n).padStart(11, '0')}`;
  const findings = [];
  let captures = 0;
  const out = leaks.map(([field, workload, destination, hits]) => {
    const fingerprint = createHash('sha256')
      .update(['v1', field, workload, destination.host || destination.ip].join('\0')).digest('hex').slice(0, 16);
    const mine = hits.map(([person_id, value, seconds, where, excerpt, extra = {}]) => {
      const [method, path, part, header = ''] = where.split(' ');
      const finding = {
        id: id('f', findings.length + 1), fingerprint, field, marker: { run_id, person_id, value },
        source: source(workload), destination,
        evidence: { capture_id: id('c', ++captures), method, path, part, header, steps: [], offset: excerpt.indexOf(value),
          excerpt, joined_with: [], ...extra },
        found_at: at(seconds),
      };
      findings.push(finding);
      return finding;
    });
    return { fingerprint, new: !known.includes(field + '@' + workload), field, workload, destination,
      people: [...new Set(hits.map((h) => h[0]))].sort(), count: mine.length, first_seen: mine[0].found_at,
      finding_ids: mine.map((f) => f.id) };
  });
  const gaps = unreadable.map(([workload, destination, reason, detail, seconds, captured], i) => ({
    id: id('a', i + 1), source: source(workload), destination, reason, detail,
    capture_id: captured ? id('c', ++captures) : '', seen_at: at(seconds),
  }));
  const reasons = [];
  if (gaps.length) reasons.push(`${gaps.length} item(s) of outgoing traffic could not be read.`);
  if (!ebpf) reasons.push('No eBPF sensor connected, so traffic that skipped the proxy would not be noticed.');
  const direct = gaps.filter((g) => g.reason === 'bypassed_proxy').length;
  return {
    schema: 'borderline.report/v1', generated_at: at(620), notice: NOTICE,
    run: { id: run_id, namespace: 'demo-bank-test', matcher: 'decoder', status: 'finished', started_at: at(0), finished_at: at(615) },
    verdict: 'leaks_found', incomplete_reasons: reasons,
    coverage: { captures, body_bytes: captures * 1310, connections: ebpf ? captures + direct : 0, direct_connections: direct,
      dropped_events: 0, proxy_sensors: 1, ebpf_sensors: ebpf },
    leaks: out, findings, unreadable: gaps,
  };
}

const chat = 'POST /v1/chat/completions body';
const current = build({
  slot: 'r042-9f3ac1d2', day: '2026-01-16', ebpf: 1, known: ['email@nightly-statements', 'phone@nightly-statements'],
  leaks: [
    ['postal_code', 'support-bot', AI, [
      ['p01', 'H3H 1H6', 61, chat, 'e branch near H3H 1H6 is closed'],
      ['p02', 'G3Y 7N6', 74, chat, 'live close to G3Y 7N6 and need a']]],
    ['given_name', 'support-bot', AI, [
      ['p01', 'Testbakola', 61, chat, 'customer is Testbakola Fauxmirenata, w']]],
    ['date_of_birth', 'support-bot', AI, [
      ['p01', '1961-04-17', 88, chat, 'verified, born 1961-04-17, asks ab',
        { steps: ['json'], joined_with: ['00000000-0000-4000-8000-c00000000003'] }]]],
    ['email', 'nightly-statements', LOGS, [
      ['p01', 'fake.jjjg25@example.org', 310, 'POST /ingest body', '{"user":"fake.jjjg25@example.org"}', { steps: ['json', 'base64', 'gzip'] }],
      ['p03', 'fake.qm4tw8@example.net', 312, 'POST /ingest body', '{"user":"fake.qm4tw8@example.net"}', { steps: ['json', 'base64', 'gzip'] }]]],
    ['phone', 'nightly-statements', LOGS, [
      ['p02', '+1-873-555-0149', 311, 'GET /ping header X-Caller', '+1-873-555-0149']]],
    ['account_number', 'checkout', ERRORS, [
      ['p02', '999000417283', 142, 'POST /api/7/store body', 'CardError: account 999000417283 declined at pay.go:88', { steps: ['gzip', 'json'] }]]],
    ['sin', 'checkout', ERRORS, [
      ['p03', '123 456 789', 143, 'POST /api/7/store body', 'locals: {"sin":"123456789","step":2}', { steps: ['gzip', 'json'], offset: 188 }]]],
    ['email', 'checkout', STATS, [
      ['p01', 'fake.jjjg25@example.org', 97, 'GET /collect url', 'uid=fake.jjjg25%40example.org&ev=pay', { steps: ['percent'], offset: 4 }]]],
    ['email', 'checkout', MAIL, [
      ['p01', 'fake.jjjg25@example.org', 120, 'POST /v2/send body', '"to":"fake.jjjg25@example.org","subj', { steps: ['json'] }]]],
  ],
  unreadable: [
    ['nightly-statements', NOBODY, 'bypassed_proxy', 'tcp connection left the cluster without the proxy', 315, false],
    ['nightly-statements', NOBODY, 'bypassed_proxy', 'tcp connection left the cluster without the proxy', 402, false],
    ['support-bot', AI, 'truncated', 'sensor buffer full', 93, true],
    ['checkout', STATS, 'tls_not_intercepted', 'the client refused the proxy certificate', 99, false],
  ],
});
const earlier = build({
  slot: 'r031-77b0e4aa', day: '2026-01-09', ebpf: 0, known: ['email@nightly-statements', 'phone@nightly-statements'],
  leaks: [
    ['email', 'nightly-statements', LOGS, [
      ['p01', 'fake.t7h2ke@example.com', 309, 'POST /ingest body', '{"user":"fake.t7h2ke@example.com"}', { steps: ['json', 'base64', 'gzip'] }]]],
    ['phone', 'nightly-statements', LOGS, [
      ['p02', '+1-418-555-0126', 310, 'GET /ping header X-Caller', '+1-418-555-0126']]],
    ['street_address', 'nightly-statements', LOGS, [
      ['p02', '4127 rue Imaginaire-Tobalu', 312, 'POST /ingest body', '"addr":"4127 rue Imaginaire-Tobalu"', { steps: ['json'] }]]],
    ['account_number', 'checkout', ERRORS_BEFORE, [
      ['p01', '999000389120', 141, 'POST /api/7/store body', 'CardError: account 999000389120 declined at pay.go:88', { steps: ['gzip', 'json'] }]]],
    ['email', 'checkout', MAIL, [
      ['p01', 'fake.t7h2ke@example.com', 118, 'POST /v2/send body', '"to":"fake.t7h2ke@example.com","subj', { steps: ['json'] }]]],
  ],
  unreadable: [['support-bot', AI, 'truncated', 'sensor buffer full', 90, true]],
});

for (const [name, report] of Object.entries({ current, earlier }))
  writeFileSync(new URL(`../src/demo/${name}.json`, import.meta.url), JSON.stringify(report, null, 2) + '\n');
