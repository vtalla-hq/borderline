import { useEffect, useRef, useState, type ReactNode, type Ref } from 'react';
import current from './demo/current.json';
import { MAX_BYTES, parseReport } from './report';
import { Route, Routes } from './Route';
import type { DemoBankResults, MatcherScore } from './results';
import { fieldName, reasonName } from './text';

const REPO_URL = 'https://github.com/vtalla-hq/borderline';
const RESULTS_URL = `${REPO_URL}/blob/main/docs/RESULTS.md`;

// Four invented routes from the synthetic demo report, showing every line style once.
const demoReport = parseReport(current);
const SAMPLE_LEAKS = [
  demoReport.leaks.find((l) => l.destination.vendor === 'Northwind AI' && l.field === 'postal_code')!,
  demoReport.leaks.find((l) => l.destination.vendor === 'Maple Logs' && l.field === 'email')!,
  demoReport.leaks.find((l) => l.destination.vendor === 'Pagecount' && l.field === 'email')!,
];
const SAMPLE_GAP = demoReport.unreadable.find((u) => u.reason === 'bypassed_proxy')!;

export function Landing(props: {
  results: DemoBankResults;
  headingRef: Ref<HTMLHeadingElement>;
  fileButton: ReactNode;
  onOpenDemo: () => void;
}) {
  const { results } = props;
  const { plaintext: p, decoder: d, plantedLeaks: total } = results;
  const [traceRun, setTraceRun] = useState(0);
  const map = useRef<HTMLDivElement>(null);

  // Each row waits until it can be seen, because most of the map starts below the fold.
  // Finished rows are marked, or a resize would draw them again.
  useEffect(() => {
    const rows = map.current!.querySelectorAll<HTMLElement>('.route');
    if (!('IntersectionObserver' in window)) return rows.forEach((row) => (row.dataset.trace = 'done'));
    const timers: number[] = [];
    const watch = new IntersectionObserver(
      (entries) => {
        for (const { isIntersecting, target } of entries) {
          if (!isIntersecting) continue;
          watch.unobserve(target);
          (target as HTMLElement).dataset.trace = 'drawing';
          timers.push(window.setTimeout(() => ((target as HTMLElement).dataset.trace = 'done'), 750));
        }
      },
      { threshold: 0.6 },
    );
    rows.forEach((row) => watch.observe(row));
    return () => {
      watch.disconnect();
      timers.forEach((t) => window.clearTimeout(t));
    };
  }, [traceRun]);

  return (
    <main className="landing">
      <section className="hero" aria-labelledby="landing-title">
        <div className="hero-copy">
          <h1 id="landing-title" ref={props.headingRef} tabIndex={-1}>
            {d
              ? `${d.found} of ${total} planted leaks found. ${d.unreadable} left unread. ${d.missed} missed. Plain text found ${p.found}.`
              : `${p.found} of ${total} planted leaks found. ${p.unreadable} left unread. ${p.missed} missed.`}
          </h1>
          <p className="lede">
            Borderline tests the claim “your data stays in Canada”. It plants fake customers in a Kubernetes app,
            watches egress with a proxy and an eBPF socket sensor, and reports which field went to which vendor, and
            probably where. Quebec and Canada are graded separately, and traffic it cannot read is reported as
            unreadable, never passed as clear.
          </p>
          <div className="actions">
            {props.fileButton}
            <button type="button" onClick={props.onOpenDemo}>
              View the synthetic demo
            </button>
          </div>
          <p className="fine">
            Drop a <code>report.json</code> anywhere on this page (up to {MAX_BYTES / 1024 / 1024}&nbsp;MB). Files are
            read in your browser and sent nowhere.
          </p>
        </div>

        <ScoreLedger results={results} />
      </section>

      <section className="trace-section" aria-labelledby="trace-title">
        <div className="section-bar">
          <h2 id="trace-title">How Borderline maps traffic across borders</h2>
          <button type="button" className="replay" onClick={() => setTraceRun((n) => n + 1)}>
            Replay trace
          </button>
        </div>
        <p className="lede">
          Four invented routes, not from the scored run. Coral and amber lines carry a planted field across a border,
          teal stays domestic, and indigo marks traffic Borderline could not read. Solid is confirmed, dashed is likely,
          dotted is unknown, and a line that stops at a border probably did not cross it.
        </p>
        <ul className="map-legend" aria-hidden="true">
          <li>
            <span className="legend-line confirmed" /> Confirmed crossing
          </li>
          <li>
            <span className="legend-line likely" /> Likely crossing
          </li>
          <li>
            <span className="legend-line domestic" /> Stayed domestic
          </li>
          <li>
            <span className="legend-line gap" /> Unreadable / eBPF bypass
          </li>
        </ul>
        <div ref={map}>
          <div className="trace-map" key={traceRun}>
            <Routes firstLabel="Field or traffic">
              {SAMPLE_LEAKS.map((leak) => (
                <Route
                  key={leak.fingerprint}
                  workload={leak.workload}
                  to={leak.destination}
                  what={<strong>{fieldName(leak.field)}</strong>}
                />
              ))}
              <Route
                gap
                workload={SAMPLE_GAP.source.workload}
                to={SAMPLE_GAP.destination}
                what={
                  <>
                    <strong>{reasonName(SAMPLE_GAP.reason)}</strong>
                    <span className="small">{SAMPLE_GAP.detail}</span>
                  </>
                }
              />
            </Routes>
          </div>
        </div>
      </section>

      <section className="verify" aria-labelledby="check-title">
        <h2 id="check-title">Check it yourself</h2>
        <div className="verify-grid">
          <div>
            <h3>Run the fake bank locally</h3>
            <pre className="command">
              <code translate="no">make demo</code>
            </pre>
            <p className="lede">
              Creates a throwaway kind cluster, starts a fake bank that leaks on purpose, and prints what left. Needs
              Linux or WSL with Docker, kind, kubectl, helm, jq and openssl, and no accounts. It took 2 minutes 39
              seconds on the owner’s computer once the images were built. The results page shows how to score the
              report.
            </p>
          </div>
          <div>
            <h3>Read the code and run log</h3>
            <ul className="verify-links">
              <li>
                <a href={REPO_URL} rel="noreferrer">
                  Source code on GitHub
                </a>
                <span className="small">
                  Safety guard, egress proxy, eBPF sensor, report generator and Kubernetes operator.
                </span>
              </li>
              <li>
                <a href={RESULTS_URL} rel="noreferrer">
                  Full benchmark results (docs/RESULTS.md)
                </a>
                <span className="small">
                  Exact commands, machine details, run ID and the earlier run that was discarded.
                </span>
              </li>
            </ul>
          </div>
        </div>
      </section>
    </main>
  );
}

function ScoreLedger({ results }: { results: DemoBankResults }) {
  const { plaintext: p, decoder: d, plantedLeaks: total, checks } = results;
  const unreadableByProxy = total - results.proxyReadable;

  return (
    <div className="score-panel">
      <div className="panel-head">
        <h2>Fake demo bank score</h2>
        <span className="telemetry-tag" translate="no">
          {d ? (d.commit ?? d.date) : (p.commit ?? p.date)}
        </span>
      </div>
      <p className="small">
        Fake bank, {results.customers} fake customers, fake vendors. {total} planted leaks and {results.lookalikes}{' '}
        harmless lookalikes.
      </p>

      <div className="tallies">
        <TallyStrip score={p} total={total} />
        {d && <TallyStrip score={d} total={total} />}
        <ul className="tally-legend" aria-hidden="true">
          <li>
            <span className="swatch found" /> Found
          </li>
          <li>
            <span className="swatch unread" /> Unreadable
          </li>
          <li>
            <span className="swatch missed" /> Missed
          </li>
        </ul>
      </div>

      <table className="borders score-table">
        <caption className="sr-only">
          {d
            ? 'Comparison of plain-text search and nested decoder on the fake demo bank'
            : 'Plain-text search score on the fake demo bank'}
        </caption>
        <thead>
          <tr>
            <td />
            <th scope="col">{d ? 'Plain text' : p.label}</th>
            {d && <th scope="col">{d.label}</th>}
          </tr>
        </thead>
        <tbody>
          <tr>
            <th scope="row">Found (of {total})</th>
            <td className="num-red">{p.found}</td>
            {d && <td className="num-red">{d.found}</td>}
          </tr>
          <tr>
            <th scope="row">Unreadable traffic</th>
            <td className="num-indigo">{p.unreadable}</td>
            {d && <td className="num-indigo">{d.unreadable}</td>}
          </tr>
          <tr>
            <th scope="row">Missed</th>
            <td className={p.missed === 0 ? 'num-teal' : undefined}>{p.missed}</td>
            {d && <td className={d.missed === 0 ? 'num-teal' : undefined}>{d.missed}</td>}
          </tr>
          <tr>
            <th scope="row">False alarms</th>
            <td>
              {p.falseAlarms} <span className="small">in {p.findings}</span>
            </td>
            {d && (
              <td className={d.falseAlarms > 0 ? 'num-amber' : undefined}>
                {d.falseAlarms} <span className="small">in {d.findings}</span>
              </td>
            )}
          </tr>
        </tbody>
      </table>

      {d && results.falseAlarmNote && (
        <p className="known-bug">
          <strong>Known attribution bug:</strong> {results.falseAlarmNote}
        </p>
      )}

      {d && checks && (
        <dl className="engine-checks">
          <div>
            <dt>Race detector ({checks.commit})</dt>
            <dd>
              <code>{checks.raceTestsPassed}</code> passed, {checks.raceTestsSkipped} skipped ({checks.raceDurationSec}
              &nbsp;s)
            </dd>
          </div>
          <div>
            <dt>FuzzDecoder ({checks.fuzzMinutes}&nbsp;min)</dt>
            <dd>
              <code>{checks.fuzzRuns.toLocaleString('en-CA')}</code> runs, 0 failures (gzip-bomb &amp; depth guards)
            </dd>
          </div>
        </dl>
      )}

      <p className="fine score-note">
        A proxy can read {results.proxyReadable} of the {total} leaks; the other {unreadableByProxy} skip or refuse it
        and appear among the unreadable traffic (plus 1 zip file flagged as not decoded). Each score is one run of under
        a minute and says nothing about real applications.{' '}
        {d ? (
          <>
            Plain-text run <code translate="no">{p.runId}</code> ({p.captures} captures, {p.droppedEvents} dropped,{' '}
            {p.date}); decoder run <code translate="no">{d.runId}</code> ({d.captures} captures, {d.droppedEvents}{' '}
            dropped, {d.date}).
          </>
        ) : (
          <>
            Run <code translate="no">{p.runId}</code> ({p.captures} captures, {p.droppedEvents} dropped, {p.date}). A
            nested decoder is being built now; its score will appear beside this column once measured.
          </>
        )}
      </p>
    </div>
  );
}

function TallyStrip({ score, total }: { score: MatcherScore; total: number }) {
  const cells = [
    ...Array.from({ length: score.found }, () => 'found' as const),
    ...Array.from({ length: score.unreadable }, () => 'unread' as const),
    ...Array.from({ length: score.missed }, () => 'missed' as const),
  ];
  const summary = `${score.label}: ${score.found} of ${total} found, ${score.unreadable} unreadable, ${score.missed} missed, ${score.falseAlarms} false alarms.`;

  return (
    <div className="tally-group">
      <p className="tally-title">
        <span>{score.label}</span>
        <strong>
          {score.found}/{total}
        </strong>
      </p>
      <div className="tally-strip" role="img" aria-label={summary}>
        {cells.map((kind, i) => (
          <span key={i} className={`tally-cell ${kind}`} />
        ))}
      </div>
    </div>
  );
}
