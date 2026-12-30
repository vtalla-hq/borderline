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
  commit?: string;
  date: string;
};

export type DecoderChecks = {
  commit: string;
  date: string;
  raceTestsPassed: number;
  raceTestsSkipped: number;
  raceDurationSec: number;
  fuzzRuns: number;
  fuzzMinutes: number;
};

export type DemoBankResults = {
  plantedLeaks: number;
  lookalikes: number;
  proxyReadable: number;
  customers: number;
  plaintext: MatcherScore;
  decoder?: MatcherScore;
  /** What went wrong in the decoder's false alarms. */
  falseAlarmNote?: string;
  checks?: DecoderChecks;
};

export const DEMO_RESULTS: DemoBankResults = {
  plantedLeaks: 20,
  lookalikes: 20,
  proxyReadable: 16,
  customers: 5,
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
  decoder: {
    label: 'Decoder',
    found: 15,
    unreadable: 5,
    missed: 0,
    falseAlarms: 10,
    findings: 90,
    captures: 155,
    droppedEvents: 0,
    runId: 'r000-d90c38db',
    commit: 'a189f45',
    date: '2026-12-28',
  },
  falseAlarmNote:
    '10 of 90 findings are false alarms from one split-address join bug (leak L05): the decoder joined halves of two customers’ addresses, naming the right service, vendor and field, and the wrong customer. Left unchanged after scoring.',
  checks: {
    commit: '5d861e3',
    date: '2026-12-28',
    raceTestsPassed: 317,
    raceTestsSkipped: 0,
    raceDurationSec: 123,
    fuzzRuns: 949_180,
    fuzzMinutes: 5,
  },
};
