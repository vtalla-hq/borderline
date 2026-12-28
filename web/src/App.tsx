import { useEffect, useRef, useState } from 'react';
import current from './demo/current.json';
import earlier from './demo/earlier.json';
import { Landing } from './Landing';
import { parseReport, readReportFile, ReportError, type Report } from './report';
import { ReportView } from './ReportView';
import { DEMO_RESULTS, type DemoBankResults } from './results';
import { visible } from './text';

type Opened = { report: Report; name: string; demo: boolean };

// Shown on every screen in the viewer's own words, so a file can't remove or replace it.
const NOTICE =
  'This is a technical test, not legal advice. A location is where a network address appears to be, ' +
  'not where a vendor stores data. This test cannot show that an app is safe or complies with a law.';

export function App({ results = DEMO_RESULTS }: { results?: DemoBankResults } = {}) {
  const [main, setMain] = useState<Opened | null>(null);
  const [other, setOther] = useState<Opened | null>(null);
  const [error, setError] = useState<{ name: string; message: string } | null>(null);
  const heading = useRef<HTMLHeadingElement>(null);

  const opened = useRef(false);

  // The screen changes completely, so move focus (and the scroll position) to its heading.
  useEffect(() => {
    if (main) opened.current = true;
    if (!opened.current) return; // the page has only just loaded
    window.scrollTo(0, 0);
    heading.current?.focus({ preventScroll: true });
  }, [main]);

  // The message is at the top, and the file may have been dropped far below it.
  useEffect(() => {
    if (error) window.scrollTo(0, 0);
  }, [error]);

  // On the window, because a file dropped beside a smaller target makes the browser leave the page.
  useEffect(() => {
    const over = (e: DragEvent) => e.preventDefault();
    const drop = (e: DragEvent) => {
      e.preventDefault();
      const file = e.dataTransfer?.files[0];
      if (file) void open(file, show);
    };
    window.addEventListener('dragover', over);
    window.addEventListener('drop', drop);
    return () => {
      window.removeEventListener('dragover', over);
      window.removeEventListener('drop', drop);
    };
  }, []);

  const show = (opened: Opened) => {
    setMain(opened);
    setOther(null);
    setError(null);
  };
  const close = () => {
    setMain(null);
    setOther(null);
    setError(null);
  };
  const open = async (file: File, use: (opened: Opened) => void) => {
    try {
      use({ report: await readReportFile(file), name: file.name, demo: false });
      setError(null);
    } catch (e) {
      const message = e instanceof ReportError ? e.message : 'The file could not be opened.';
      setError({ name: file.name, message });
    }
  };
  const demo = (data: unknown, name: string): Opened => ({ report: parseReport(data), name, demo: true });

  return (
    <div className="sheet">
      <header className="masthead">
        <p className="brand">
          Borderline <span>{main ? 'report viewer' : 'data residency test'}</span>
        </p>
        {main && (
          <div className="actions">
            <button type="button" onClick={close}>
              Overview
            </button>
            <FileButton label="Open another" onFile={(f) => open(f, show)} />
            <FileButton label="Compare with earlier" onFile={(f) => open(f, setOther)} />
            {main.demo && !other && (
              <button type="button" onClick={() => setOther(demo(earlier, 'earlier demo report'))}>
                Compare with earlier demo
              </button>
            )}
            {other && (
              <button type="button" onClick={() => {
                setOther(null);
                heading.current?.focus(); // this button is about to disappear
              }}>
                Stop comparing
              </button>
            )}
          </div>
        )}
      </header>

      <aside className="notice" aria-label="Legal notice">
        {NOTICE}
      </aside>

      <div role="alert">
        {error && (
          <p className="error">
            <strong>Could not open {visible(error.name)}.</strong> {error.message}
          </p>
        )}
      </div>

      {main ? (
        <main>
          {main.demo && (
            <p className="demo">
              <strong>Synthetic demo.</strong> Every person, app, vendor and address in this report is invented.
            </p>
          )}
          <ReportView
            key={`${main.report.run.id} ${main.report.generated_at} ${main.name}`}
            report={main.report}
            name={main.name}
            other={other}
            headingRef={heading}
          />
        </main>
      ) : (
        <Landing
          results={results}
          headingRef={heading}
          fileButton={<FileButton primary label="Open a report" onFile={(f) => open(f, show)} />}
          onOpenDemo={() => show(demo(current, 'demo report'))}
        />
      )}
    </div>
  );
}

function FileButton(props: { label: string; primary?: boolean; onFile: (file: File) => void }) {
  return (
    <label className={props.primary ? 'button primary' : 'button'}>
      {props.label}
      <input
        type="file"
        accept=".json,application/json"
        onChange={(e) => {
          const file = e.target.files?.[0];
          if (file) props.onFile(file);
          e.target.value = ''; // so choosing the same file again still counts as a change
        }}
      />
    </label>
  );
}
