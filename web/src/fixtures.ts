import current from './demo/current.json';
import earlier from './demo/earlier.json';

// Loose on purpose: tests break these copies in ways the types would forbid.
export type Loose = any;
export const rawCurrent = (): Loose => structuredClone(current);
export const rawEarlier = (): Loose => structuredClone(earlier);
export const asFile = (data: unknown, name = 'report.json') => new File([JSON.stringify(data)], name);
