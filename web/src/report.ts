// Reads a borderline.report/v1 file (docs/CONTRACT.md, section 8). The file is untrusted: only
// known keys are copied into new objects, and every value is type-checked and bounded.

export const SCHEMA = 'borderline.report/v1';
export const MAX_BYTES = 20 * 1024 * 1024;
const MAX_ITEMS = 20_000;
const MAX_STRING = 16_384;

export const VERDICTS = ['no_leaks_observed', 'incomplete', 'leaks_found'] as const; // mild to severe
const ANSWERS = ['yes', 'no', 'unknown'] as const;
const GRADES = ['confirmed', 'likely', 'unknown'] as const;

export type Verdict = (typeof VERDICTS)[number];
export type Answer = (typeof ANSWERS)[number];
export type Grade = (typeof GRADES)[number];
export type Crossing = { answer: Answer; grade: Grade };

export class ReportError extends Error {}

/** One value in the file, with the path to it for error messages. */
class Value {
  constructor(
    private readonly raw: unknown,
    private readonly path: string,
  ) {}

  private fail(expected: string): never {
    throw new ReportError(`${this.path || 'The file'} should be ${expected}.`);
  }
  get(key: string): Value {
    const { raw } = this;
    if (typeof raw !== 'object' || raw === null || Array.isArray(raw)) this.fail('an object');
    return new Value(
      Object.hasOwn(raw, key) ? (raw as Record<string, unknown>)[key] : undefined,
      this.path ? `${this.path}.${key}` : key,
    );
  }
  isNull() {
    return this.raw === null;
  }
  text(): string {
    if (typeof this.raw !== 'string') this.fail('text');
    if (this.raw.length > MAX_STRING) this.fail(`at most ${MAX_STRING} characters long`);
    return this.raw;
  }
  count(): number {
    if (!Number.isSafeInteger(this.raw) || (this.raw as number) < 0) this.fail('a whole number, 0 or more');
    return this.raw as number;
  }
  flag(): boolean {
    if (typeof this.raw !== 'boolean') this.fail('true or false');
    return this.raw;
  }
  time(): string {
    const text = this.text();
    if (!/^\d{4}-\d\d-\d\dT\d\d:\d\d:\d\d(\.\d+)?(Z|[+-]\d\d:\d\d)$/.test(text) || Number.isNaN(Date.parse(text)))
      this.fail('a time such as 2026-01-02T15:04:05Z');
    return text;
  }
  oneOf<T extends string>(allowed: readonly T[]): T {
    if (!allowed.includes(this.raw as T)) this.fail(`one of ${allowed.join(', ')}`);
    return this.raw as T;
  }
  list<T>(read: (item: Value) => T): T[] {
    if (!Array.isArray(this.raw)) this.fail('a list');
    if (this.raw.length > MAX_ITEMS) this.fail(`a list of at most ${MAX_ITEMS} entries`);
    return this.raw.map((item, i) => read(new Value(item, `${this.path}[${i}]`)));
  }
}

const crossing = (v: Value): Crossing => ({
  answer: v.get('answer').oneOf(ANSWERS),
  grade: v.get('grade').oneOf(GRADES),
});

const location = (v: Value) => ({
  country: v.get('country').text(),
  region: v.get('region').text(),
  left_quebec: crossing(v.get('left_quebec')),
  left_canada: crossing(v.get('left_canada')),
  evidence: v.get('evidence').list((e) => ({ method: e.get('method').text(), detail: e.get('detail').text() })),
});

const destination = (v: Value) => ({
  host: v.get('host').text(),
  ip: v.get('ip').text(),
  port: v.get('port').count(),
  vendor: v.get('vendor').text(),
  location: location(v.get('location')),
});

const source = (v: Value) => ({
  namespace: v.get('namespace').text(),
  workload: v.get('workload').text(),
  pod: v.get('pod').text(),
  ip: v.get('ip').text(),
});

const leak = (v: Value) => ({
  fingerprint: v.get('fingerprint').text(),
  new: v.get('new').flag(),
  field: v.get('field').text(),
  workload: v.get('workload').text(),
  destination: destination(v.get('destination')),
  people: v.get('people').list((p) => p.text()),
  count: v.get('count').count(),
  first_seen: v.get('first_seen').time(),
  finding_ids: v.get('finding_ids').list((id) => id.text()),
});

const finding = (v: Value) => {
  const marker = v.get('marker');
  const evidence = v.get('evidence');
  return {
    id: v.get('id').text(),
    fingerprint: v.get('fingerprint').text(),
    field: v.get('field').text(),
    marker: {
      run_id: marker.get('run_id').text(),
      person_id: marker.get('person_id').text(),
      value: marker.get('value').text(),
    },
    source: source(v.get('source')),
    destination: destination(v.get('destination')),
    evidence: {
      capture_id: evidence.get('capture_id').text(),
      method: evidence.get('method').text(),
      path: evidence.get('path').text(),
      part: evidence.get('part').text(),
      header: evidence.get('header').text(),
      steps: evidence.get('steps').list((s) => s.text()),
      offset: evidence.get('offset').count(),
      excerpt: evidence.get('excerpt').text(),
      joined_with: evidence.get('joined_with').list((id) => id.text()),
    },
    found_at: v.get('found_at').time(),
  };
};

const unreadable = (v: Value) => ({
  id: v.get('id').text(),
  source: source(v.get('source')),
  destination: destination(v.get('destination')),
  reason: v.get('reason').text(),
  detail: v.get('detail').text(),
  capture_id: v.get('capture_id').text(),
  seen_at: v.get('seen_at').time(),
});

const report = (v: Value) => {
  v.get('schema').oneOf([SCHEMA]);
  const run = v.get('run');
  const coverage = v.get('coverage');
  const finished = run.get('finished_at');
  return {
    generated_at: v.get('generated_at').time(),
    notice: v.get('notice').text(),
    run: {
      id: run.get('id').text(),
      namespace: run.get('namespace').text(),
      matcher: run.get('matcher').text(),
      status: run.get('status').text(),
      started_at: run.get('started_at').time(),
      finished_at: finished.isNull() ? null : finished.time(),
    },
    verdict: v.get('verdict').oneOf(VERDICTS),
    incomplete_reasons: v.get('incomplete_reasons').list((r) => r.text()),
    coverage: {
      captures: coverage.get('captures').count(),
      body_bytes: coverage.get('body_bytes').count(),
      connections: coverage.get('connections').count(),
      direct_connections: coverage.get('direct_connections').count(),
      dropped_events: coverage.get('dropped_events').count(),
      proxy_sensors: coverage.get('proxy_sensors').count(),
      ebpf_sensors: coverage.get('ebpf_sensors').count(),
    },
    leaks: v.get('leaks').list(leak),
    findings: v.get('findings').list(finding),
    unreadable: v.get('unreadable').list(unreadable),
  };
};

export type Report = ReturnType<typeof report>;
export type Location = ReturnType<typeof location>;
export type Destination = ReturnType<typeof destination>;
export type Leak = ReturnType<typeof leak>;
export type Finding = ReturnType<typeof finding>;
export type Unreadable = ReturnType<typeof unreadable>;

export const parseReport = (data: unknown): Report => report(new Value(data, ''));

export async function readReportFile(file: File): Promise<Report> {
  // Checked before reading, so an oversized file never reaches memory.
  if (file.size > MAX_BYTES)
    throw new ReportError(`The file is larger than ${MAX_BYTES / 1024 / 1024} MB, the most this viewer opens.`);
  let text: string;
  try {
    text = new TextDecoder('utf-8', { fatal: true }).decode(await file.arrayBuffer());
  } catch {
    throw new ReportError('The file could not be read as UTF-8 text.');
  }
  let data: unknown;
  try {
    data = JSON.parse(text);
  } catch {
    // The parser's own message quotes the file, so it is left out.
    throw new ReportError('The file is not valid JSON.');
  }
  return parseReport(data);
}
