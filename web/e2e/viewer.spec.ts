import AxeBuilder from '@axe-core/playwright';
import { expect, test, type Page } from '@playwright/test';
import { readFileSync } from 'node:fs';

const current = readFileSync('src/demo/current.json', 'utf8');
const json = (name: string, text: string) => ({ name, mimeType: 'application/json', buffer: Buffer.from(text) });

// Every test also fails on a request to another origin or any console error, which includes
// a blocked policy violation.
const trouble = new WeakMap<Page, string[]>();
test.beforeEach(async ({ page }) => {
  const seen: string[] = [];
  trouble.set(page, seen);
  page.on('request', (r) => {
    if (!r.url().startsWith('http://127.0.0.1:4319/')) seen.push(`request to ${r.url()}`);
  });
  page.on('console', (m) => m.type() === 'error' && seen.push(m.text()));
  page.on('pageerror', (e) => seen.push(e.message));
  await page.goto('/');
});
test.afterEach(({ page }) => expect(trouble.get(page)).toEqual([]));

// Checks the page margin too, since a table can poke into it without causing a scrollbar.
const fits = async (page: Page) =>
  expect(
    await page.evaluate(() => {
      const edge = document.querySelector('.masthead')!.getBoundingClientRect().right + 1;
      const over = [...document.querySelectorAll('main *')].filter((n) => n.getBoundingClientRect().right > edge);
      return [document.documentElement.scrollWidth > innerWidth, over.map((n) => n.outerHTML.slice(0, 80))];
    }),
  ).toEqual([false, []]);

test('opens a file without sending anything', async ({ page }) => {
  await page.evaluate(() => document.fonts.ready);
  let requests = 0;
  page.on('request', (r) => {
    if (r.resourceType() !== 'font') requests++;
  });
  await page.getByLabel('Open a report').setInputFiles(json('report.json', current));
  await expect(page.getByRole('heading', { level: 1 })).toHaveText('Leaks found');
  await expect(page.getByRole('complementary', { name: 'Legal notice' })).toBeVisible();
  expect(requests).toBe(0);
});

test('finds new leaks against the earlier demo and jumps to the evidence', async ({ page }) => {
  await page.getByRole('button', { name: 'View the synthetic demo' }).click();
  await expect(page.getByText('Synthetic demo.')).toBeVisible();
  await page.getByRole('button', { name: 'Compare with earlier demo' }).click();
  const box = page.getByRole('region', { name: '5 new leaks since the earlier report' });
  await box.getByRole('link', { name: 'Postal code (1)' }).click();
  await expect(page.getByRole('heading', { name: /^1\. Postal code sent by support-bot/ })).toBeInViewport();
  await fits(page);
});

test('works with the keyboard alone', async ({ page }) => {
  await page.keyboard.press('Tab');
  await expect(page.getByLabel('Open a report')).toBeFocused();
  await page.keyboard.press('Tab');
  await page.keyboard.press('Enter');
  await expect(page.getByRole('heading', { level: 1 })).toBeFocused();
  const canada = page.getByLabel('Left Canada');
  for (let i = 0; i < 40 && !(await canada.evaluate((n) => n === document.activeElement)); i++)
    await page.keyboard.press('Tab');
  await page.keyboard.press('U');
  await expect(page.getByRole('status')).toHaveText('Showing 1 of 9 leaks.');
});

test('a hostile report stays inert and cannot fake a host name', async ({ page }) => {
  const attack = '<img src=https://evil.example/x onerror=alert(1)>';
  const report = JSON.parse(current);
  report.verdict = 'no_leaks_observed';
  report.run.namespace = attack;
  report.leaks[0].destination.host = 'evil\u202Emoc.knab';
  report.leaks[0].destination.vendor = 'javascript:alert(1)';
  report.leaks[0].workload = 'w'.repeat(3000);
  report.findings[0].evidence.excerpt = `${attack}${'Z\u0301\u0302\u0303\u0304\u0305'.repeat(40)}`;
  let dialog = false;
  page.on('dialog', (d) => {
    dialog = true;
    void d.dismiss();
  });
  await page.getByLabel('Open a report').setInputFiles(json(`${attack}.json`, JSON.stringify(report)));
  await expect(page.getByRole('heading', { level: 1 })).toHaveText('Leaks found');
  await expect(page.getByText('This file contradicts itself')).toBeVisible();
  await expect(page.getByText('evil[U+202E]moc.knab').first()).toBeVisible();
  await expect(page.locator('img')).toHaveCount(0);
  expect(dialog).toBe(false);
  await fits(page);
});

test('the browser itself refuses uploads and markup', async ({ page }) => {
  const result = await page.evaluate(async () => {
    const sent = await fetch('/upload', { method: 'POST', body: 'x' }).then(
      () => 'sent',
      () => 'blocked',
    );
    let markup = 'written';
    try {
      document.createElement('div').innerHTML = '<b>x</b>';
    } catch {
      markup = 'blocked';
    }
    return { sent, markup, meta: document.querySelector('meta[http-equiv]')?.getAttribute('content') };
  });
  expect(result).toMatchObject({ sent: 'blocked', markup: 'blocked' });
  expect(result.meta).not.toMatch(/unsafe-|\*|https?:|data:/);
  trouble.set(page, []); // the two violations above are the point of this test
});

for (const colorScheme of ['light', 'dark'] as const)
  test(`passes axe and fits the screen in ${colorScheme}`, async ({ page }, info) => {
    await page.emulateMedia({ colorScheme });
    const check = async (name: string) => {
      await page.evaluate(() => document.fonts.ready);
      const { violations } = await new AxeBuilder({ page }).analyze();
      expect(violations.map((v) => `${v.id}: ${v.nodes[0]?.html}`)).toEqual([]);
      await fits(page);
      await page.screenshot({ path: `screenshots/${info.project.name}-${colorScheme}-${name}.png`, fullPage: true });
    };
    await check('start');
    await page.getByRole('button', { name: 'View the synthetic demo' }).click();
    await check('report');
    await page.getByRole('button', { name: 'Compare with earlier demo' }).click();
    await page.getByText('Identifiers').first().click();
    await check('compare');
    await page.setViewportSize({ width: 320, height: 700 });
    await fits(page);
  });

test('landing page fits, passes axe and shows keyboard focus at 360, 390, 768 and 1440 px', async ({ page }, info) => {
  test.skip(info.project.name !== 'desktop', 'covered across all four widths here');
  const widths = [360, 390, 768, 1440];
  for (const colorScheme of ['light', 'dark'] as const) {
    await page.emulateMedia({ colorScheme, reducedMotion: 'no-preference' });
    for (const width of widths) {
      await page.setViewportSize({ width, height: 900 });
      await page.evaluate(() => document.fonts.ready);
      const { violations } = await new AxeBuilder({ page }).analyze();
      expect(violations.map((v) => `${width} ${colorScheme} ${v.id}: ${v.nodes[0]?.html}`)).toEqual([]);
      await fits(page);
    }
  }

  await page.setViewportSize({ width: 1440, height: 900 });
  await page.emulateMedia({ colorScheme: 'light', reducedMotion: 'no-preference' });
  await page.keyboard.press('Tab');
  await expect(page.getByLabel('Open a report')).toBeFocused();
  const focusOutline = await page.evaluate(() => {
    const btn = document.activeElement?.closest('.button') ?? document.activeElement!;
    const s = getComputedStyle(btn);
    return { style: s.outlineStyle, width: s.outlineWidth };
  });
  expect(focusOutline.style).not.toBe('none');
  expect(focusOutline.width).not.toBe('0px');

  await page.getByRole('button', { name: 'Replay trace' }).click();
  const activeAnim = await page.evaluate(() => {
    const line = document.querySelector('.trace-map .stop')!;
    return getComputedStyle(line, '::before').animationName;
  });
  expect(activeAnim).toBe('trace-draw-x');

  await page.emulateMedia({ colorScheme: 'light', reducedMotion: 'reduce' });
  await page.reload();
  const reduced = await page.evaluate(() => {
    const line = document.querySelector('.trace-map .stop')!;
    return getComputedStyle(line, '::before').animationName;
  });
  expect(reduced).toBe('none');
  await fits(page);
});

test('the border lines wait until they are on screen, then draw and settle', async ({ page }, info) => {
  test.skip(info.project.name !== 'desktop', 'the same code runs at every width');
  const line = () =>
    page.evaluate(() => {
      const s = getComputedStyle(document.querySelector('.trace-map .stop')!, '::before');
      return [s.animationName, s.animationPlayState];
    });
  await page.setViewportSize({ width: 1440, height: 700 });
  await page.reload();
  await page.waitForTimeout(1000); // longer than the whole drawing takes
  expect(await line()).toEqual(['trace-draw-x', 'paused']);
  await page.locator('.trace-map').scrollIntoViewIfNeeded();
  await page.evaluate(() => scrollTo(0, 900));
  await expect.poll(line).toEqual(['none', 'running']);
});
