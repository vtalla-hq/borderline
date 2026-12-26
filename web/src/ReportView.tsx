import { useEffect, useMemo, useState, type ReactNode, type Ref } from 'react';
import {
  applyFilters,
  compare,
  contradictions,
  findingsByLeak,
  NO_FILTERS,
  plural,
  routes,
  shownVerdict,
  unreadableGroups,
  type Filters,
  type NumberedLeak,
} from './analysis';
import type { Finding, Leak, Report, Unreadable } from './report';
import { Address, Borders, Route, Routes } from './Route';
import { Code, crossingText, fieldName, methodName, orUnknown, placeName, Raw, reasonName, Time, visible } from './text';

const HEADLINES = {
  leaks_found: 'Leaks found',
  incomplete: 'Incomplete',
  no_leaks_observed: 'No leaks observed',
};

type Other = { report: Report; name: string } | null;

export function ReportView(props: { report: Report; name: string; other: Other; headingRef: Ref<HTMLHeadingElement> }) {
  const { report } = props;
  const [filters, setFilters] = useState(NO_FILTERS);
  // A new object for every click, so choosing the same leak twice still moves there.
  const [target, setTarget] = useState<{ number: number } | null>(null);

  const leaks = useMemo<NumberedLeak[]>(() => report.leaks.map((l, i) => ({ ...l, number: i + 1 })), [report]);
  const { perLeak, unlisted } = useMemo(() => findingsByLeak(report), [report]);
  const problems = useMemo(() => contradictions(report), [report]);
  const shown = useMemo(() => applyFilters(leaks, filters), [leaks, filters]);
  const roads = useMemo(() => routes(shown), [shown]);

  useEffect(() => {
    if (target) document.getElementById(`leak-${target.number}`)?.focus();
  }, [target]);

  const goTo = (number: number) => {
    // The comparison lists every leak, including ones the filters hide.
    if (!shown.some((l) => l.number === number)) setFilters(NO_FILTERS);
    setTarget({ number });
  };

  return (
    <>
      <VerdictBlock report={report} name={props.name} problems={problems} headingRef={props.headingRef} />
      <UnreadableBlock items={report.unreadable} />
      {props.other && <CompareBlock current={report} leaks={leaks} other={props.other} goTo={goTo} />}
      {leaks.length > 0 && (
        <>
          <section aria-labelledby="map-title">
            <h2 id="map-title">Where each field went</h2>
            <p className="lede">
              Each line runs from a field to the place its receiver appears to be. A solid line is confirmed, a dashed
              line is likely, a dotted line is unknown, and a line that stops at a border did not cross it.
            </p>
            <FilterBar leaks={leaks} filters={filters} onChange={setFilters} shown={shown.length} />
            {roads.length > 0 && (
              <Routes>
                <Paged items={roads} step={50}>
                  {(group, i) => <LeakRoute key={i} group={group} findings={perLeak} goTo={goTo} />}
                </Paged>
              </Routes>
            )}
          </section>
          <section aria-labelledby="evidence-title">
            <h2 id="evidence-title">Evidence</h2>
            {shown.length === 0 && <p>No leak matches the filters.</p>}
            <ol className="leaks">
              <Paged items={shown} step={25} atLeast={shown.findIndex((l) => l.number === target?.number) + 1}>
                {(leak) => <LeakEvidence key={leak.number} leak={leak} findings={perLeak[leak.number - 1]!} />}
              </Paged>
            </ol>
          </section>
        </>
      )}
      {unlisted.length > 0 && (
        <section aria-labelledby="unlisted-title">
          <h2 id="unlisted-title">Findings that belong to no leak</h2>
          <ol className="findings">
            <Paged items={unlisted} step={10}>
              {(f, i) => <FindingItem key={i} finding={f} named />}
            </Paged>
          </ol>
        </section>
      )}
      <RunBlock report={report} />
    </>
  );
}

/** List items shown in steps, so a huge report can't lock up the page. */
function Paged<T>(props: {
  items: T[];
  step: number;
  atLeast?: number;
  children: (item: T, index: number) => ReactNode;
}) {
  const [asked, setAsked] = useState(props.step);
  const limit = Math.max(asked, props.atLeast ?? 0);
  const left = props.items.length - limit;
  return (
    <>
      {props.items.slice(0, limit).map(props.children)}
      {left > 0 && (
        <li className="more">
          <button type="button" onClick={() => setAsked(limit + props.step)}>
            Show {Math.min(left, props.step)} more ({left} not shown)
          </button>
        </li>
      )}
    </>
  );
}

function VerdictBlock(props: {
  report: Report;
  name: string;
  problems: string[];
  headingRef: Ref<HTMLHeadingElement>;
}) {
  const { report, problems } = props;
  const verdict = shownVerdict(report);
  const reasons = report.incomplete_reasons;
  const receivers = new Set(report.leaks.map((l) => l.destination.host || l.destination.ip)).size;
  return (
    <section className="verdict" data-verdict={verdict}>
      <p className="docket">
        Run <Code>{report.run.id}</Code> in <Code>{report.run.namespace}</Code>, from{' '}
        <Raw>{props.name}</Raw>
      </p>
      <h1 ref={props.headingRef} tabIndex={-1}>
        {HEADLINES[verdict]}
      </h1>
      <p className="lede">
        {verdict === 'leaks_found' &&
          (report.leaks.length > 0
            ? `Planted customer data left the app in ${plural(report.leaks.length, 'way', 'ways')}, reaching ${plural(receivers, 'address', 'addresses')}.`
            : 'The file says planted customer data left the app, but lists no leaks.')}
        {verdict === 'incomplete' &&
          'No leak was seen, but some traffic was missed or could not be read. Data may have left unnoticed.'}
        {verdict === 'no_leaks_observed' &&
          'No planted data was seen leaving during this test. That is not proof that the app is safe.'}
      </p>

      {problems.length > 0 && (
        <div className="flag">
          <h2>This file contradicts itself</h2>
          <ul>
            {problems.map((p) => (
              <li key={p}>{p}</li>
            ))}
          </ul>
        </div>
      )}

      <div className="verdict-columns">
        <div>
          <h2>{reasons.length ? 'Why the picture is incomplete' : 'Coverage'}</h2>
          {reasons.length ? (
            <ul className="reasons">
              <Paged items={reasons} step={20}>
                {(r, i) => (
                  <li key={i}>
                    <Raw>{r}</Raw>
                  </li>
                )}
              </Paged>
            </ul>
          ) : (
            <p>The report lists no gaps in what was watched.</p>
          )}
        </div>
        {report.leaks.length > 0 && <BorderTable leaks={report.leaks} />}
      </div>
    </section>
  );
}

function BorderTable({ leaks }: { leaks: Leak[] }) {
  const row = (name: string, side: 'left_quebec' | 'left_canada') => {
    const n = (text: string) => leaks.filter((l) => crossingText(l.destination.location[side]) === text).length;
    return (
      <tr>
        <th scope="row">{name}</th>
        <td>{n('Yes, confirmed')}</td>
        <td>{n('Yes, likely')}</td>
        <td>{n('Unknown')}</td>
        <td>{n('No, likely')}</td>
        <td>{n('No, confirmed')}</td>
      </tr>
    );
  };
  return (
    <table className="borders">
      <caption>Leaks by border crossed</caption>
      <thead>
        <tr>
          <td />
          <th scope="col">Yes, confirmed</th>
          <th scope="col">Yes, likely</th>
          <th scope="col">Unknown</th>
          <th scope="col">No, likely</th>
          <th scope="col">No, confirmed</th>
        </tr>
      </thead>
      <tbody>
        {row('Left Quebec', 'left_quebec')}
        {row('Left Canada', 'left_canada')}
      </tbody>
    </table>
  );
}

function UnreadableBlock({ items }: { items: Unreadable[] }) {
  const groups = useMemo(() => unreadableGroups(items), [items]);
  return (
    <section aria-labelledby="unreadable-title">
      <h2 id="unreadable-title">Traffic nobody could read</h2>
      {items.length === 0 ? (
        <p>The report lists none.</p>
      ) : (
        <>
          <p className="lede">
            {plural(items.length, 'item', 'items')} left the app unread. Any of them may have carried customer data.
          </p>
          <Routes gap>
            <Paged items={groups} step={50}>
              {(group, i) => <GapRoute key={i} group={group} />}
            </Paged>
          </Routes>
        </>
      )}
    </section>
  );
}

function GapRoute({ group }: { group: Unreadable[] }) {
  const u = group[0]!;
  return (
    <Route
      gap
      workload={u.source.workload}
      to={u.destination}
      what={
        <>
          <strong>{reasonName(u.reason)}</strong>
          <span className="small">
            <Raw>{u.detail}</Raw>
          </span>
        </>
      }
      note={
        <details>
          <summary>{plural(group.length, 'item', 'items')}</summary>
          <p>
            <LocationEvidence of={u} />
          </p>
          <ul>
            <Paged items={group} step={10}>
              {(g, i) => (
                <li key={i}>
                  <Time>{g.seen_at}</Time>, pod <Code>{g.source.pod}</Code>
                  {g.detail !== u.detail && (
                    <>
                      , <Raw>{g.detail}</Raw>
                    </>
                  )}
                  {g.capture_id && (
                    <>
                      , capture <Code>{g.capture_id}</Code>
                    </>
                  )}
                </li>
              )}
            </Paged>
          </ul>
        </details>
      }
    />
  );
}

function LeakRoute(props: { group: NumberedLeak[]; findings: Finding[][]; goTo: (n: number) => void }) {
  const { group } = props;
  const { workload, destination } = group[0]!;
  const addresses = new Set(group.flatMap((l) => props.findings[l.number - 1]!.map((f) => f.destination.ip))).size;
  return (
    <Route
      workload={workload}
      to={destination}
      what={
        <ul className="fields">
          {group.map((l) => (
            <li key={l.number}>
              <LeakLink leak={l} goTo={props.goTo} /> {l.new && <span className="tag">New</span>}
            </li>
          ))}
        </ul>
      }
      note={
        addresses > 1 && <span className="small">Furthest of {addresses} addresses. The evidence lists each one.</span>
      }
    />
  );
}

const LeakLink = ({ leak, goTo }: { leak: NumberedLeak; goTo: (n: number) => void }) => (
  <a
    href={`#leak-${leak.number}`}
    onClick={(e) => {
      e.preventDefault();
      goTo(leak.number);
    }}
  >
    {fieldName(leak.field)} <span className="number">({leak.number})</span>
  </a>
);

function FilterBar(props: { leaks: Leak[]; filters: Filters; onChange: (f: Filters) => void; shown: number }) {
  const { leaks, filters, onChange } = props;
  const values = (pick: (l: Leak) => string) => [...new Set(leaks.map(pick))].sort();
  const answers = [
    ['yes', 'Yes'],
    ['no', 'No'],
    ['unknown', 'Unknown'],
  ] as const;
  // Values carry a prefix so that an empty vendor, or one named "*", is still its own choice.
  const select = (label: string, key: Exclude<keyof Filters, 'newOnly'>, options: (readonly [string, string])[]) => (
    <label>
      {label}
      <select value={filters[key]} onChange={(e) => onChange({ ...filters, [key]: e.target.value })}>
        <option value="*">Any</option>
        {options.map(([value, text]) => (
          <option key={value} value={`=${value}`}>
            {text}
          </option>
        ))}
      </select>
    </label>
  );
  return (
    <form className="filters" aria-label="Filter leaks" onSubmit={(e) => e.preventDefault()}>
      <div className="filter-row">
        {select('Field', 'field', values((l) => l.field).map((v) => [v, fieldName(v)]))}
        {select('Service', 'workload', values((l) => l.workload).map((v) => [v, orUnknown(v, 'Service')]))}
        {select('Vendor', 'vendor', values((l) => l.destination.vendor).map((v) => [v, orUnknown(v, 'Vendor')]))}
        {select('Left Quebec', 'quebec', [...answers])}
        {select('Left Canada', 'canada', [...answers])}
        {select('Certainty of either', 'grade', [
          ['confirmed', 'Confirmed'],
          ['likely', 'Likely'],
          ['unknown', 'Unknown'],
        ])}
        <label className="check">
          <input
            type="checkbox"
            checked={filters.newOnly}
            onChange={(e) => onChange({ ...filters, newOnly: e.target.checked })}
          />
          New only (not in the accepted list)
        </label>
      </div>
      <p className="filter-status">
        <span role="status">
          Showing {props.shown} of {plural(leaks.length, 'leak', 'leaks')}.
        </span>{' '}
        Filters change the map and the evidence, not the verdict or the unread traffic.{' '}
        {props.shown < leaks.length && (
          <button type="button" className="link" onClick={() => onChange(NO_FILTERS)}>
            Clear filters
          </button>
        )}
      </p>
    </form>
  );
}

function LeakEvidence({ leak, findings }: { leak: NumberedLeak; findings: Finding[] }) {
  const to = leak.destination;
  return (
    <li className="leak">
      <div className="leak-head">
        <h3 id={`leak-${leak.number}`} tabIndex={-1}>
          <span className="number">{leak.number}.</span> {fieldName(leak.field)} sent by{' '}
          {orUnknown(leak.workload, 'service')} to {orUnknown(to.vendor || to.host || to.ip, 'vendor')}
        </h3>
        <p>
          <Borders at={to.location} />
        </p>
        <p className="small">
          {placeName(to.location)}. Seen {plural(leak.count, 'time', 'times')}, starting <Time>{leak.first_seen}</Time>.{' '}
          {leak.new ? 'New: not in the accepted list.' : 'Already in the accepted list.'} Fingerprint{' '}
          <Code>{leak.fingerprint}</Code>
        </p>
      </div>
      {findings.length === 0 && <p>The file contains no evidence for this leak.</p>}
      <ol className="findings">
        <Paged items={findings} step={10}>
          {(f, i) => <FindingItem key={i} finding={f} />}
        </Paged>
      </ol>
    </li>
  );
}

function FindingItem({ finding: f, named }: { finding: Finding; named?: boolean }) {
  const e = f.evidence;
  return (
    <li>
      <p className="finding-head">
        {named && <strong>{fieldName(f.field)}, </strong>}
        <strong>
          Person <Raw>{f.marker.person_id}</Raw>
        </strong>
        , <Time>{f.found_at}</Time>
      </p>
      <Excerpt text={e.excerpt} value={f.marker.value} />
      <dl>
        <dt>Found in</dt>
        <dd>
          {partName(e.part)}
          {e.header && (
            <>
              {' '}
              <Code>{e.header}</Code>
            </>
          )}{' '}
          of{' '}
          <code>
            <Raw>{e.method}</Raw> <Raw>{e.path}</Raw>
          </code>
          , at byte {e.offset}
          {e.steps.length > 0 && ' of the decoded text'}
        </dd>
        <dt>Unwrapped</dt>
        <dd>
          {e.steps.length === 0 ? 'Nothing, it was in plain sight' : <Raw>{e.steps.join(', then ')}</Raw>}
          {e.joined_with.length > 0 && `. Split across ${e.joined_with.length + 1} requests`}
        </dd>
        <dt>Sent to</dt>
        <dd>
          <Address to={f.destination} />
          {f.destination.host && (
            <>
              {' '}
              at <Code>{f.destination.ip}</Code>
            </>
          )}
        </dd>
        <dt>Borders</dt>
        <dd>
          <Borders at={f.destination.location} />
        </dd>
        <dt>Why there</dt>
        <dd>
          <LocationEvidence of={f} />
        </dd>
      </dl>
      <details>
        <summary>Identifiers</summary>
        <dl>
          <dt>Planted value</dt>
          <dd>
            <Code>{f.marker.value}</Code>
          </dd>
          <dt>Planted in run</dt>
          <dd>
            <Code>{f.marker.run_id}</Code>
          </dd>
          <dt>Pod</dt>
          <dd>
            <Code>{f.source.pod}</Code> at <Code>{f.source.ip}</Code> in <Code>{f.source.namespace}</Code>
          </dd>
          <dt>Finding</dt>
          <dd>
            <Code>{f.id}</Code>
          </dd>
          <dt>Capture</dt>
          <dd>
            <Code>{e.capture_id}</Code>
          </dd>
          {e.joined_with.length > 0 && (
            <>
              <dt>Joined with</dt>
              <dd>
                <Code>{e.joined_with.join(', ')}</Code>
              </dd>
            </>
          )}
        </dl>
      </details>
    </li>
  );
}

const partName = (part: string) =>
  part === 'url' ? 'The URL' : part === 'header' ? 'Header' : part === 'body' ? 'The body' : visible(part);

function Excerpt({ text, value }: { text: string; value: string }) {
  const at = value ? text.indexOf(value) : -1;
  return (
    <blockquote>
      <code>
        {at < 0 ? (
          <Raw>{text}</Raw>
        ) : (
          <>
            <Raw>{text.slice(0, at)}</Raw>
            <mark>
              <Raw>{value}</Raw>
            </mark>
            <Raw>{text.slice(at + value.length)}</Raw>
          </>
        )}
      </code>
      {at < 0 && (
        <p className="small">
          Written differently from the planted value, <Code>{value}</Code>
        </p>
      )}
    </blockquote>
  );
}

function LocationEvidence({ of }: { of: Pick<Finding, 'destination'> }) {
  const { evidence } = of.destination.location;
  if (evidence.length === 0) return 'The file gives no reason.';
  return evidence.slice(0, 10).map((e, i) => (
    <span className="reason" key={i}>
      {methodName(e.method)}: <Raw>{e.detail}</Raw>
    </span>
  ));
}

function CompareBlock(props: { current: Report; leaks: NumberedLeak[]; other: NonNullable<Other>; goTo: (n: number) => void }) {
  const { current, leaks, other, goTo } = props;
  const diff = useMemo(() => compare(other.report, leaks, current), [other, leaks, current]);
  const line = (l: Leak, what: ReactNode) => (
    <>
      {what} from <strong>{orUnknown(l.workload, 'service')}</strong> to{' '}
      <strong>{orUnknown(l.destination.vendor || l.destination.host || l.destination.ip, 'vendor')}</strong>
    </>
  );
  return (
    <section aria-labelledby="compare-title" className="compare">
      <h2 id="compare-title">
        {diff.added.length === 0 ? 'No new leaks' : plural(diff.added.length, 'new leak', 'new leaks')} since the earlier
        report
      </h2>
      <p className="lede">
        Compared with run <Code>{other.report.run.id}</Code> of <Time>{other.report.run.started_at}</Time>, from{' '}
        <Raw>{other.name}</Raw>. Its verdict was “{HEADLINES[shownVerdict(other.report)]}”.{' '}
        {plural(diff.repeated, 'leak appears', 'leaks appear')} in both.
      </p>
      {(diff.warnings.length > 0 || other.report.incomplete_reasons.length > 0) && (
        <ul className="reasons">
          {diff.warnings.map((w) => (
            <li key={w}>{w}</li>
          ))}
          {other.report.incomplete_reasons.length > 0 && (
            <li>The earlier test was itself incomplete, so a leak that looks new may have been missed back then.</li>
          )}
        </ul>
      )}
      {diff.added.length > 0 && (
        <>
          <h3>New leaks</h3>
          <ul className="ledger">
            <Paged items={diff.added} step={25}>
              {(l) => (
                <li key={l.number}>
                  <p>{line(l, <LeakLink leak={l} goTo={goTo} />)}</p>
                  <p>
                    <Borders at={l.destination.location} />
                  </p>
                </li>
              )}
            </Paged>
          </ul>
        </>
      )}
      {diff.moved.length > 0 && (
        <>
          <h3>Same leak, different border result</h3>
          <ul className="ledger">
            <Paged items={diff.moved} step={25}>
              {({ leak, was }) => (
                <li key={leak.number}>
                  <p>{line(leak, <LeakLink leak={leak} goTo={goTo} />)}</p>
                  <p>
                    Before: {placeName(was)}. <Borders at={was} />
                    <br />
                    Now: {placeName(leak.destination.location)}. <Borders at={leak.destination.location} />
                  </p>
                </li>
              )}
            </Paged>
          </ul>
        </>
      )}
      {diff.newGaps.length > 0 && (
        <>
          <h3>New unread traffic</h3>
          <ul className="ledger">
            <Paged items={diff.newGaps} step={25}>
              {(group, i) => {
                const u = group[0]!;
                return (
                  <li key={i}>
                    <p>
                      {reasonName(u.reason)}, from <strong>{orUnknown(u.source.workload, 'service')}</strong> to{' '}
                      <Address to={u.destination} />
                    </p>
                    <p>
                      <Borders at={u.destination.location} />
                    </p>
                  </li>
                );
              }}
            </Paged>
          </ul>
        </>
      )}
      {diff.missing.length > 0 && (
        <>
          <h3>Not seen this time</h3>
          <p>This does not show that they were fixed. The app may not have been used the same way.</p>
          <ul className="ledger">
            <Paged items={diff.missing} step={25}>
              {(l, i) => (
                <li key={i}>
                  <p>{line(l, fieldName(l.field))}</p>
                  <p>
                    <Borders at={l.destination.location} />
                  </p>
                </li>
              )}
            </Paged>
          </ul>
        </>
      )}
    </section>
  );
}

function RunBlock({ report }: { report: Report }) {
  const { run, coverage: c } = report;
  const n = (value: number) => value.toLocaleString('en-CA');
  const facts: [string, ReactNode][] = [
    ['Started', <Time>{run.started_at}</Time>],
    ['Finished', run.finished_at ? <Time>{run.finished_at}</Time> : 'Not finished'],
    ['Status', <Raw>{run.status}</Raw>],
    ['Search method', <Raw>{run.matcher}</Raw>],
    ['Report written', <Time>{report.generated_at}</Time>],
    ['Requests read', n(c.captures)],
    ['Body bytes read', n(c.body_bytes)],
    ['Connections seen', n(c.connections)],
    ['Connections that skipped the proxy', n(c.direct_connections)],
    ['Events lost', n(c.dropped_events)],
    ['Proxy sensors', n(c.proxy_sensors)],
    ['eBPF sensors', n(c.ebpf_sensors)],
  ];
  return (
    <section aria-labelledby="run-title">
      <h2 id="run-title">About this run</h2>
      <dl className="run">
        {facts.map(([name, value]) => (
          <div key={name}>
            <dt>{name}</dt>
            <dd>{value}</dd>
          </div>
        ))}
      </dl>
      <p className="lede">
        <strong>Notice in the file:</strong> {report.notice ? <Raw>{report.notice}</Raw> : 'none.'}
      </p>
    </section>
  );
}
