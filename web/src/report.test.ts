import { createHash } from 'node:crypto';
import { readFileSync, readdirSync } from 'node:fs';
import { describe, expect, it } from 'vitest';
import { contradictions } from './analysis';
import { asFile, rawCurrent, rawEarlier, type Loose } from './fixtures';
import { MAX_BYTES, parseReport, readReportFile } from './report';

const example = JSON.parse(readFileSync('../docs/examples/report.json', 'utf8'));

describe('reading a report', () => {
  it('accepts the contract’s example and finds no contradiction in it', () => {
    const r = parseReport(example);
    expect(r.leaks).toHaveLength(example.leaks.length);
    expect(contradictions(r)).toEqual([]);
  });

  it.each<[string, (r: Loose) => void, string]>([
    ['another schema', (r) => (r.schema = 'borderline.report/v2'), 'schema should be one of borderline.report/v1'],
    ['an invented verdict', (r) => (r.verdict = 'safe'), 'verdict should be one of'],
    ['null instead of a list', (r) => (r.leaks = null), 'leaks should be a list'],
    ['an object where text belongs', (r) => (r.leaks[1].field = { toString: 'x' }), 'leaks[1].field should be text'],
    ['an invented grade', (r) => (r.findings[0].destination.location.left_quebec.grade = 'sure'), 'left_quebec.grade'],
    ['a negative count', (r) => (r.leaks[0].count = -1), 'leaks[0].count should be a whole number'],
    ['a bad time', (r) => (r.unreadable[0].seen_at = 'yesterday'), 'unreadable[0].seen_at should be a time'],
    ['a missing section', (r) => delete r.unreadable, 'unreadable should be a list'],
    ['a huge string', (r) => (r.notice = 'x'.repeat(20_000)), 'notice should be at most'],
    ['a huge list', (r) => (r.incomplete_reasons = Array(20_001).fill('x')), 'incomplete_reasons should be a list of at'],
  ])('rejects %s', (_, damage, message) => {
    const r = rawCurrent();
    damage(r);
    expect(() => parseReport(r)).toThrow(message);
  });

  it('does not read inherited keys', () => {
    const r = JSON.parse(JSON.stringify(rawCurrent()).replace('"verdict":"leaks_found"', '"__proto__":{"verdict":"incomplete"}'));
    expect(() => parseReport(r)).toThrow('verdict should be one of');
  });

  it('refuses an oversized file without reading it', async () => {
    const file = asFile(rawCurrent());
    Object.defineProperty(file, 'size', { value: MAX_BYTES + 1 });
    file.arrayBuffer = () => Promise.reject(new Error('was read'));
    await expect(readReportFile(file)).rejects.toThrow('larger than 20 MB');
  });

  it('explains files that are not JSON or not text, without quoting them', async () => {
    await expect(readReportFile(new File(['<b>no</b>'], 'a'))).rejects.toThrow(/^The file is not valid JSON\.$/);
    await expect(readReportFile(new File([new Uint8Array([0xff, 0xfe, 0x00])], 'a'))).rejects.toThrow('UTF-8');
  });
});

describe('demo reports', () => {
  it.each([
    ['current', rawCurrent],
    ['earlier', rawEarlier],
  ])('%s is valid, consistent, labelled and harmless', (_, raw) => {
    const r = parseReport(raw());
    expect(contradictions(r)).toEqual([]);
    expect(r.notice).toContain('SYNTHETIC DEMO REPORT');
    for (const l of r.leaks) {
      const key = ['v1', l.field, l.workload, l.destination.host || l.destination.ip].join('\0');
      expect(l.fingerprint).toBe(createHash('sha256').update(key).digest('hex').slice(0, 16));
      expect(l.destination.host).toMatch(/\.example$/);
    }
    for (const f of r.findings.filter((x) => x.field === 'sin')) expect(luhn(f.marker.value)).toBe(false);
  });
});

function luhn(text: string) {
  const digits = [...text.replace(/\D/g, '')].map(Number);
  const sum = digits.reverse().reduce((s, d, i) => s + (i % 2 ? (d * 2 > 9 ? d * 2 - 9 : d * 2) : d), 0);
  return sum % 10 === 0;
}

it('no source file writes markup or runs text as code', () => {
  const files = readdirSync('src').filter((f) => /\.tsx?$/.test(f) && !f.includes('.test.'));
  expect(files).toContain('ReportView.tsx');
  for (const f of files)
    expect(readFileSync(`src/${f}`, 'utf8'), f).not.toMatch(
      /dangerouslySetInnerHTML|innerHTML|outerHTML|insertAdjacentHTML|document\.write|\beval\(|new Function/,
    );
});
