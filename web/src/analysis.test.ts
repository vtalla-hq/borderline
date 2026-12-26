import { describe, expect, it } from 'vitest';
import { applyFilters, compare, contradictions, NO_FILTERS, routes, shownVerdict, unreadableGroups } from './analysis';
import { rawCurrent, rawEarlier, type Loose } from './fixtures';
import { parseReport } from './report';
import { crossingText, placeName, visible } from './text';

const load = (change: (r: Loose) => void = () => {}) => {
  const raw = rawCurrent();
  change(raw);
  const report = parseReport(raw);
  return { report, leaks: report.leaks.map((l, i) => ({ ...l, number: i + 1 })) };
};
const clean = (r: Loose) => {
  r.leaks = [];
  r.findings = [];
  r.unreadable = [];
  r.incomplete_reasons = [];
  r.verdict = 'no_leaks_observed';
};

describe('verdict', () => {
  it('never shows less than the contents support', () => {
    expect(shownVerdict(load((r) => (r.verdict = 'no_leaks_observed')).report)).toBe('leaks_found');
    expect(shownVerdict(load(clean).report)).toBe('no_leaks_observed');
    for (const gap of [
      (r: Loose) => (r.coverage.ebpf_sensors = 0),
      (r: Loose) => (r.coverage.dropped_events = 1),
      (r: Loose) => (r.coverage.captures = 0),
      (r: Loose) => (r.run.status = 'failed'),
      (r: Loose) => (r.unreadable = rawCurrent().unreadable),
    ])
      expect(
        shownVerdict(
          load((r) => {
            clean(r);
            gap(r);
          }).report,
        ),
      ).toBe('incomplete');
  });

  it('keeps a file’s verdict when it is the more serious one', () => {
    const { report } = load((r) => {
      clean(r);
      r.verdict = 'incomplete';
    });
    expect(shownVerdict(report)).toBe('incomplete');
    expect(contradictions(report)).toHaveLength(1);
  });
});

it('reports evidence that is missing, swapped, orphaned or impossible', () => {
  const said = (change: (r: Loose) => void) => contradictions(load(change).report).join(' ');
  expect(said((r) => r.findings.shift())).toContain('1 leak does not match');
  expect(said((r) => (r.findings[0].source.workload = 'elsewhere'))).toContain('1 leak does not match');
  expect(said((r) => r.leaks.shift())).toContain('2 findings belong to no leak');
  expect(said((r) => (r.leaks[0].destination.location.left_quebec = { answer: 'no', grade: 'likely' }))).toContain(
    '1 entry has border answers',
  );
});

it('puts leaks on the same road together, with those that left Canada at the top', () => {
  const roads = routes(load().leaks);
  expect(roads.map((g) => [g[0]!.destination.vendor, g.length])).toEqual([
    ['Northwind AI', 3],
    ['Faultline', 2],
    ['Pagecount', 1],
    ['Maple Logs', 2],
    ['Postbox', 1],
  ]);
});

it('groups repeats of the same unread traffic', () => {
  expect(unreadableGroups(load().report.unreadable).map((g) => g.length)).toEqual([2, 1, 1]);
});

it('filters Quebec and Canada separately, and can select an unnamed vendor', () => {
  const { leaks } = load((r) => (r.leaks[0].destination.vendor = ''));
  const count = (f: object) => applyFilters(leaks, { ...NO_FILTERS, ...f }).length;
  expect(count({})).toBe(9);
  expect(count({ quebec: '=yes' })).toBe(7);
  expect(count({ canada: '=yes' })).toBe(5);
  expect(count({ quebec: '=yes', canada: '=no' })).toBe(2);
  expect(count({ grade: '=unknown' })).toBe(1);
  expect(count({ vendor: '=' })).toBe(1);
  expect(count({ newOnly: true })).toBe(7);
});

describe('comparison', () => {
  const run = (change?: (r: Loose) => void, changeOld: (r: Loose) => void = () => {}) => {
    const { report, leaks } = load(change);
    const old = rawEarlier();
    changeOld(old);
    return compare(parseReport(old), leaks, report);
  };

  it('separates new, moved, repeated and missing leaks', () => {
    const d = run();
    expect(d.added.map((l) => `${l.field} ${l.workload}`)).toEqual([
      'postal_code support-bot',
      'given_name support-bot',
      'date_of_birth support-bot',
      'sin checkout',
      'email checkout',
    ]);
    expect(d.moved.map((m) => [m.leak.field, m.was.left_canada.answer])).toEqual([['account_number', 'no']]);
    expect(d.repeated).toBe(4);
    expect(d.missing.map((l) => l.field)).toEqual(['street_address']);
    expect(d.newGaps).toHaveLength(2);
    expect(d.warnings).toEqual([]);
  });

  it('does not let a forged fingerprint hide a new leak', () => {
    const forged = rawEarlier().leaks[0].fingerprint;
    expect(run((r) => (r.leaks[0].fingerprint = forged)).added).toHaveLength(5);
  });

  it('warns when the two reports are not a fair comparison', () => {
    const d = run(undefined, (r) => {
      r.run.started_at = '2027-01-01T00:00:00Z';
      r.run.namespace = 'other';
      r.run.matcher = 'plaintext';
    });
    expect(d.warnings).toHaveLength(3);
  });
});

describe('text from the report', () => {
  it('shows invisible and direction-changing characters', () => {
    expect(visible('evil\u202Emoc.elpmaxe')).toBe('evil[U+202E]moc.elpmaxe');
    expect(visible('a\u200Bb\u0000c\u{E0041}')).toBe('a[U+200B]b[U+0000]c[U+E0041]');
    expect(visible('Québec 東京')).toBe('Québec 東京');
  });
  it('limits accents and length, and says so', () => {
    expect(visible('a' + '\u0301'.repeat(50))).toBe('a[50 accents]');
    expect(visible('x'.repeat(1600))).toMatch(/x \[100 more characters not shown\]$/);
  });
  it('names places and grades in words', () => {
    const { location } = load().report.leaks[0]!.destination;
    expect(placeName(location)).toBe('us-east-1, United States');
    expect(placeName({ ...location, country: '<b>', region: '' })).toBe('<b>');
    expect(placeName({ ...location, country: '', region: '' })).toBe('Place unknown');
    expect(crossingText({ answer: 'no', grade: 'likely' })).toBe('No, likely');
    expect(crossingText({ answer: 'unknown', grade: 'unknown' })).toBe('Unknown');
  });
});
