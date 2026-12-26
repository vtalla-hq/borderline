import {
  VERDICTS,
  type Destination,
  type Finding,
  type Leak,
  type Location,
  type Report,
  type Unreadable,
  type Verdict,
} from './report';

/** A leak with its position in the file, which numbers it everywhere on the page. */
export type NumberedLeak = Leak & { number: number };

export const hostOf = (d: Destination) => d.host || d.ip;

/** The same parts as the contract's fingerprint, worked out here so a wrong hash can't hide a leak. */
export const leakKey = (l: Leak) => JSON.stringify([l.field, l.workload, hostOf(l.destination)]);

function verdictFromContents(r: Report): Verdict {
  if (r.leaks.length > 0 || r.findings.length > 0) return 'leaks_found';
  const c = r.coverage;
  const gap =
    r.incomplete_reasons.length > 0 ||
    r.unreadable.length > 0 ||
    r.run.status !== 'finished' ||
    c.dropped_events > 0 ||
    c.proxy_sensors === 0 ||
    c.ebpf_sensors === 0 ||
    c.captures === 0;
  return gap ? 'incomplete' : 'no_leaks_observed';
}

/** The more serious of what the file claims and what it contains. */
export function shownVerdict(r: Report): Verdict {
  const contents = verdictFromContents(r);
  return VERDICTS.indexOf(contents) > VERDICTS.indexOf(r.verdict) ? contents : r.verdict;
}

function validLocation({ left_quebec: q, left_canada: c }: Location): boolean {
  return (
    (q.answer === 'unknown') === (q.grade === 'unknown') &&
    (c.answer === 'unknown') === (c.grade === 'unknown') &&
    !(c.answer === 'yes' && q.answer !== 'yes') &&
    !(q.answer === 'no' && c.answer !== 'no')
  );
}

const byId = (r: Report) => new Map(r.findings.map((f) => [f.id, f]));

export function findingsByLeak(r: Report): { perLeak: Finding[][]; unlisted: Finding[] } {
  const index = byId(r);
  const listed = new Set<string>();
  const perLeak = r.leaks.map((l) =>
    l.finding_ids.flatMap((id) => {
      listed.add(id);
      return index.get(id) ?? [];
    }),
  );
  return { perLeak, unlisted: r.findings.filter((f) => !listed.has(f.id)) };
}

/** Ways the file disagrees with itself. A report made by Borderline has none. */
export function contradictions(r: Report): string[] {
  const out: string[] = [];
  if (r.verdict !== verdictFromContents(r))
    out.push('The verdict written in the file does not match its contents. The more serious of the two is shown.');

  const { perLeak, unlisted } = findingsByLeak(r);
  const mismatched = r.leaks.filter((l, i) => {
    const found = perLeak[i]!;
    return (
      found.length !== l.finding_ids.length ||
      found.length !== l.count ||
      found.some(
        (f) => f.field !== l.field || f.source.workload !== l.workload || hostOf(f.destination) !== hostOf(l.destination),
      )
    );
  }).length;
  if (mismatched) out.push(`${plural(mismatched, 'leak does', 'leaks do')} not match the evidence listed for it.`);
  if (unlisted.length)
    out.push(`${plural(unlisted.length, 'finding belongs', 'findings belong')} to no leak. See the end of the evidence.`);
  if (new Set(r.findings.map((f) => f.id)).size !== r.findings.length) out.push('Some findings share an ID.');

  const wrong = [...r.leaks, ...r.findings, ...r.unreadable].filter((x) => !validLocation(x.destination.location)).length;
  if (wrong) out.push(`${plural(wrong, 'entry has', 'entries have')} border answers that cannot all be true.`);
  return out;
}

export const plural = (n: number, one: string, many: string) => `${n} ${n === 1 ? one : many}`;

function groupBy<T>(items: T[], key: (item: T) => unknown[]): T[][] {
  const groups = new Map<string, T[]>();
  for (const item of items) {
    const k = JSON.stringify(key(item));
    const group = groups.get(k);
    if (group) group.push(item);
    else groups.set(k, [item]);
  }
  return [...groups.values()];
}

/** Leaks that travel the same road, furthest from home at the top. */
export function routes(leaks: NumberedLeak[]): NumberedLeak[][] {
  const rank = { yes: 0, unknown: 1, no: 2 };
  const distance = ({ destination: { location: l } }: Leak) =>
    rank[l.left_canada.answer] * 3 + rank[l.left_quebec.answer];
  return groupBy(leaks, (l) => [l.workload, l.destination]).sort((a, b) => distance(a[0]!) - distance(b[0]!));
}

/** Repeats of the same gap, so a chatty connection doesn't bury the others. */
export const unreadableGroups = (items: Unreadable[]) =>
  groupBy(items, (u) => [u.source.workload, u.destination, u.reason]);

export type Filters = {
  field: string;
  workload: string;
  vendor: string;
  quebec: string;
  canada: string;
  grade: string;
  newOnly: boolean;
};
export const NO_FILTERS: Filters = {
  field: '*',
  workload: '*',
  vendor: '*',
  quebec: '*',
  canada: '*',
  grade: '*',
  newOnly: false,
};

export function applyFilters(leaks: NumberedLeak[], f: Filters): NumberedLeak[] {
  const ok = (want: string, ...have: string[]) => want === '*' || have.includes(want.slice(1));
  return leaks.filter(({ destination: { vendor, location }, ...l }) => {
    const { left_quebec: q, left_canada: c } = location;
    return (
      ok(f.field, l.field) &&
      ok(f.workload, l.workload) &&
      ok(f.vendor, vendor) &&
      ok(f.quebec, q.answer) &&
      ok(f.canada, c.answer) &&
      ok(f.grade, q.grade, c.grade) &&
      (!f.newOnly || l.new)
    );
  });
}

const sameBorders = (a: Location, b: Location) =>
  JSON.stringify([a.left_quebec, a.left_canada]) === JSON.stringify([b.left_quebec, b.left_canada]);

export function compare(earlier: Report, current: NumberedLeak[], currentReport: Report) {
  const before = new Map(earlier.leaks.map((l) => [leakKey(l), l]));
  const now = new Set(current.map(leakKey));
  const gap = (u: Unreadable) => JSON.stringify([u.source.workload, hostOf(u.destination), u.reason]);
  const oldGaps = new Set(earlier.unreadable.map(gap));
  const repeated = current.filter((l) => before.has(leakKey(l)));

  const warnings: string[] = [];
  if (Date.parse(earlier.run.started_at) > Date.parse(currentReport.run.started_at))
    warnings.push('The report you are comparing with is the newer one, so “new” and “not seen” are the wrong way round.');
  if (earlier.run.id === currentReport.run.id) warnings.push('Both files describe the same test run.');
  if (earlier.run.namespace !== currentReport.run.namespace)
    warnings.push('The two runs tested different namespaces, so they may not be the same app.');
  if (earlier.run.matcher !== currentReport.run.matcher)
    warnings.push('The two runs used different search methods. A difference may come from the search, not from the app.');

  return {
    warnings,
    added: current.filter((l) => !before.has(leakKey(l))),
    moved: repeated.flatMap((leak) => {
      const was = before.get(leakKey(leak))!.destination.location;
      return sameBorders(was, leak.destination.location) ? [] : [{ leak, was }];
    }),
    repeated: repeated.length,
    missing: earlier.leaks.filter((l) => !now.has(leakKey(l))),
    newGaps: unreadableGroups(currentReport.unreadable.filter((u) => !oldGaps.has(gap(u)))),
  };
}
