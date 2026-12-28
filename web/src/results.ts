/**
 * Demo bank benchmark scores from docs/RESULTS.md.
 * The bank, its customers and its vendors are fake.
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
  date: string;
};

export type DemoBankResults = {
  plantedLeaks: number;
  lookalikes: number;
  proxyReadable: number;
  customers: number;
  durationSeconds: number;
  plaintext: MatcherScore;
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
    date: '2026-12-27',
  },
  decoder: {
    label: 'Decoder',
    found: 15,
    unreadable: 5,
    missed: 0,
    falseAlarms: 0,
    findings: 90,
    captures: 155,
    droppedEvents: 0,
    runId: 'r000-d90c38db',
    date: '2026-12-28',
  },
};
