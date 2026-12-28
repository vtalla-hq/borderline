/**
 * Demo bank benchmark scores from docs/RESULTS.md.
 * The bank, its customers and its vendors are fake.
 * When the nested decoder is scored, add the optional `decoder` object below.
 */
export type MatcherScore = {
  label: string;
  found: number;
  unreadable: number;
  missed: number;
  falseAlarms: number;
  findings: number;
  captures: number;
  droppedEvents: number;
  runId: string;
  commit: string;
  date: string;
};

export type DemoBankResults = {
  plantedLeaks: number;
  lookalikes: number;
  proxyReadable: number;
  customers: number;
  durationSeconds: number;
  plaintext: MatcherScore;
  /** Fill in once `borderline run --matcher decoder` is scored on the fake demo bank. */
  decoder?: MatcherScore;
};

export const DEMO_RESULTS: DemoBankResults = {
  plantedLeaks: 20,
  lookalikes: 20,
  proxyReadable: 16,
  customers: 5,
  durationSeconds: 45,
  plaintext: {
    label: 'Plain-text search',
    found: 8,
    unreadable: 5,
    missed: 7,
    falseAlarms: 0,
    findings: 45,
    captures: 155,
    droppedEvents: 0,
    runId: 'r000-bf569421',
    commit: '874749e',
    date: '2026-12-27',
  },
};
