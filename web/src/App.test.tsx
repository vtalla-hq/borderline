import { fireEvent, render, screen, within } from '@testing-library/react';
import userEvent from '@testing-library/user-event';
import { beforeEach, expect, it, vi } from 'vitest';
import { App } from './App';
import { asFile, rawCurrent, rawEarlier, type Loose } from './fixtures';
import { DEMO_RESULTS, type DemoBankResults } from './results';

beforeEach(() => {
  window.scrollTo = vi.fn();
});

const notice = () => screen.getByRole('complementary', { name: 'Legal notice' });

async function openReport(data: unknown, name?: string) {
  const user = userEvent.setup();
  render(<App />);
  await user.upload(screen.getByLabelText('Open a report'), asFile(data, name));
  return user;
}

it('shows the notice before, during and after opening a file, whatever the file says', async () => {
  const report = rawCurrent();
  report.notice = '';
  const user = userEvent.setup();
  render(<App />);
  expect(notice()).toHaveTextContent('not legal advice');
  await user.upload(screen.getByLabelText('Open a report'), new File(['nope'], 'bad.json'));
  expect(await screen.findByRole('alert')).toHaveTextContent('Could not open bad.json. The file is not valid JSON.');
  expect(notice()).toHaveTextContent('not legal advice');
  await user.upload(screen.getByLabelText('Open a report'), asFile(report));
  expect(await screen.findByRole('heading', { level: 1 })).toHaveTextContent('Leaks found');
  expect(notice()).toHaveTextContent('not legal advice');
  expect(screen.getByRole('alert')).toBeEmptyDOMElement();
});

it('puts the verdict, the reasons and the unread traffic ahead of the map', async () => {
  await openReport(rawCurrent());
  const headings = (await screen.findAllByRole('heading')).map((h) => h.textContent);
  expect(headings.slice(0, 5)).toEqual([
    'Leaks found',
    'Why the picture is incomplete',
    'Traffic nobody could read',
    'Where each field went',
    'Evidence',
  ]);
  expect(screen.getByRole('heading', { level: 1 })).toHaveFocus();
  expect(screen.queryByText('Synthetic demo.')).not.toBeInTheDocument();
});

it('never calls a clean run safe', async () => {
  await openReport({
    ...rawCurrent(),
    verdict: 'no_leaks_observed',
    leaks: [],
    findings: [],
    unreadable: [],
    incomplete_reasons: [],
  });
  expect(await screen.findByRole('heading', { level: 1 })).toHaveTextContent('No leaks observed');
  expect(screen.getByText(/That is not proof that the app is safe/)).toBeVisible();
});

it('says each border and its grade in words on every road', async () => {
  await openReport(rawCurrent());
  const map = within(await screen.findByRole('region', { name: 'Where each field went' }));
  const roads = map.getAllByText('Left Quebec', { selector: '.border-name' }).map((n) => n.closest('.route')!.textContent);
  expect(roads).toHaveLength(5);
  expect(roads.find((r) => r!.includes('Maple Logs'))).toMatch(/Left Quebec Yes, likely.*Left Canada No, likely/);
  expect(roads.find((r) => r!.includes('Northwind'))).toMatch(/Left Quebec Yes, confirmed.*Left Canada Yes, confirmed/);
  expect(roads.find((r) => r!.includes('Pagecount'))).toMatch(/Left Quebec Unknown.*Left Canada Unknown/);
});

it('filters the map and evidence but not the unread traffic, and moves to evidence from the map', async () => {
  const user = await openReport(rawCurrent());
  await user.selectOptions(await screen.findByLabelText('Left Canada'), 'No');
  expect(screen.getByRole('status')).toHaveTextContent('Showing 3 of 9 leaks');
  expect(within(screen.getByRole('region', { name: 'Traffic nobody could read' })).getAllByText('Contents')).toHaveLength(4);
  await user.click(screen.getByRole('link', { name: 'Phone (5)' }));
  expect(screen.getByRole('heading', { name: /5\. Phone sent by nightly-statements/ })).toHaveFocus();
  expect(screen.queryByRole('heading', { name: /Social insurance number/ })).not.toBeInTheDocument();
});

it('compares with an earlier report, and reaches a new leak that a filter hides', async () => {
  const user = await openReport(rawCurrent());
  await user.selectOptions(await screen.findByLabelText('Left Canada'), 'No');
  await user.upload(screen.getByLabelText('Compare with earlier'), asFile(rawEarlier(), 'old.json'));
  const box = await screen.findByRole('region', { name: '5 new leaks since the earlier report' });
  expect(within(box).getByRole('heading', { level: 2 })).toHaveFocus();
  expect(box).toHaveTextContent('The earlier test was itself incomplete');
  expect(box).toHaveTextContent('This does not show that they were fixed');
  await user.click(within(box).getByRole('link', { name: 'Social insurance number (7)' }));
  expect(screen.getByRole('heading', { name: /7\. Social insurance number/ })).toHaveFocus();
  await user.click(screen.getByRole('button', { name: 'Stop comparing' }));
  expect(screen.getByRole('heading', { level: 1 })).toHaveFocus();
});

it('shows hostile text as text', async () => {
  const attack = '<img src=x onerror="window.hacked=1"><script>window.hacked=1</script>';
  const poison = (v: Loose, key = ''): Loose => {
    if (Array.isArray(v)) return key === 'finding_ids' ? v : v.map((x) => poison(x, key));
    if (v && typeof v === 'object') return Object.fromEntries(Object.entries(v).map(([k, x]) => [k, poison(x, k)]));
    // Everything the reader accepts as free text, so a new unescaped spot is caught too.
    const fixed = /^(schema|verdict|answer|grade|id|.*_at|first_seen)$/;
    return typeof v === 'string' && !fixed.test(key) ? attack : v;
  };
  await openReport(poison(rawCurrent()), `${attack}.json`);
  await screen.findByRole('heading', { level: 1 });
  expect(screen.getAllByText(attack, { exact: false }).length).toBeGreaterThan(50);
  expect(document.querySelectorAll('img, script, iframe, [onerror]')).toHaveLength(0);
  expect([...document.querySelectorAll('a')].every((a) => /^#leak-\d+$/.test(a.getAttribute('href')!))).toBe(true);
  expect(window).not.toHaveProperty('hacked');
});

it('shows a long report in steps and still jumps to an entry further down', async () => {
  const report = rawCurrent();
  report.leaks = Array.from({ length: 300 }, (_, i) => ({ ...report.leaks[0], field: `field${i}` }));
  const user = await openReport(report);
  await screen.findByRole('heading', { level: 1 });
  expect(document.querySelectorAll('.leak')).toHaveLength(25);
  await user.click(screen.getByRole('link', { name: 'field199 (200)' }));
  expect(screen.getByRole('heading', { name: /^200\. field199/ })).toHaveFocus();
});

it('leads with the plain-text score, fake-data notice, trace routes and check links when decoder is absent', async () => {
  const user = userEvent.setup();
  render(<App results={{ ...DEMO_RESULTS, decoder: undefined }} />);
  expect(screen.getByRole('heading', { level: 1 })).toHaveTextContent(
    '8 of 20 planted leaks found. 5 left unread. 7 missed.',
  );
  const table = screen.getByRole('table');
  expect(within(table).getAllByRole('columnheader')).toHaveLength(1);
  expect(within(table).getByText('Plain-text search')).toBeInTheDocument();
  expect(screen.getByText(/Fake bank, 5 fake customers, fake vendors/)).toBeInTheDocument();
  expect(screen.getByText(/nested decoder is being built now/i)).toBeInTheDocument();
  expect(screen.getByRole('link', { name: /Source code on GitHub/ })).toHaveAttribute(
    'href',
    'https://github.com/vtalla-hq/borderline',
  );
  expect(screen.getByRole('link', { name: /Full benchmark results/ })).toHaveAttribute(
    'href',
    'https://github.com/vtalla-hq/borderline/blob/main/docs/RESULTS.md',
  );
  expect(screen.getByText('make demo')).toBeInTheDocument();
  expect(screen.getAllByRole('img', { name: /Plain-text search: 8 of 20 found/ })).toHaveLength(1);

  const trace = within(screen.getByRole('region', { name: 'How Borderline maps traffic across borders' }));
  expect(trace.getByText('Northwind AI')).toBeInTheDocument();
  expect(trace.getByText('Maple Logs')).toBeInTheDocument();
  expect(trace.getByText('Pagecount')).toBeInTheDocument();
  expect(trace.getByText('Skipped the proxy')).toBeInTheDocument();

  await user.click(screen.getByRole('button', { name: 'View the synthetic demo' }));
  expect(await screen.findByRole('heading', { level: 1 })).toHaveTextContent('Leaks found');
  await user.click(screen.getByRole('button', { name: 'Overview' }));
  expect(screen.getByRole('heading', { level: 1 })).toHaveTextContent('8 of 20 planted leaks found');
  expect(screen.getByRole('heading', { level: 1 })).toHaveFocus();
});

it('counts every planted leak once in each shipped score', () => {
  for (const s of [DEMO_RESULTS.plaintext, DEMO_RESULTS.decoder])
    if (s) expect(s.found + s.unreadable + s.missed).toBe(DEMO_RESULTS.plantedLeaks);
});

it('opens a file dropped outside the main text, and shows a problem with it at the top', async () => {
  render(<App />);
  const drop = (file: File) => fireEvent.drop(screen.getByText(/^Borderline/, { selector: '.brand' }), { dataTransfer: { files: [file] } });
  expect(drop(new File(['nope'], 'bad.json'))).toBe(false); // the browser must not open the file itself
  expect(await screen.findByText(/Could not open bad.json/)).toBeInTheDocument();
  expect(window.scrollTo).toHaveBeenCalledWith(0, 0);
  drop(asFile(rawCurrent()));
  expect(await screen.findByRole('heading', { level: 1, name: 'Leaks found' })).toHaveFocus();
});

it('shows a side-by-side score comparison once a decoder score is provided', () => {
  const withDecoder: DemoBankResults = {
    ...DEMO_RESULTS,
    decoder: {
      label: 'Nested decoder',
      found: 14,
      unreadable: 4,
      missed: 2,
      falseAlarms: 0,
      findings: 62,
      captures: 160,
      droppedEvents: 0,
      runId: 'r001-deadbeef',
      date: '2026-12-28',
    },
  };
  render(<App results={withDecoder} />);
  expect(screen.getByRole('heading', { level: 1 })).toHaveTextContent(
    '14 of 20 planted leaks found. 4 left unread. 2 missed. Plain text found 8.',
  );
  const table = screen.getByRole('table');
  expect(within(table).getAllByRole('columnheader').map((c) => c.textContent)).toEqual([
    'Plain text',
    'Nested decoder',
  ]);
  expect(screen.getByRole('img', { name: /Nested decoder: 14 of 20 found/ })).toBeInTheDocument();
  expect(screen.getByText(/r001-deadbeef/)).toBeInTheDocument();
  expect(screen.queryByText(/being built now/i)).not.toBeInTheDocument();
});

it('renders unwrap pipeline stages and verified engine benchmarks on a report', async () => {
  await openReport(rawCurrent());
  const pipelines = await screen.findAllByRole('list', { name: 'Decoder unwrap pipeline' });
  expect(pipelines.length).toBeGreaterThan(0);
  const texts = pipelines.map((p) => p.textContent);
  expect(texts.some((t) => t?.includes('HTTP body') && t?.includes('plain sight'))).toBe(true);
  expect(texts.some((t) => t?.includes('json') && t?.includes('base64') && t?.includes('gzip'))).toBe(true);
  expect(texts.some((t) => t?.includes('split-chunk join (2'))).toBe(true);

  const runSection = screen.getByRole('region', { name: 'About this run' });
  expect(runSection).toHaveTextContent('15/20');
  expect(runSection).toHaveTextContent('949,180');
  expect(runSection).toHaveTextContent('10 of 90 findings');
});
