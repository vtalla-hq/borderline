import { defineConfig } from '@playwright/test';

export default defineConfig({
  testDir: 'e2e',
  workers: 2,
  forbidOnly: !!process.env.CI,
  use: { baseURL: 'http://127.0.0.1:4319' },
  projects: [
    { name: 'desktop', use: { viewport: { width: 1280, height: 900 } } },
    { name: 'phone', use: { viewport: { width: 375, height: 812 }, hasTouch: true } },
  ],
  webServer: {
    // The built files, because only they carry the content security policy.
    command: 'npm run build && npm run preview',
    url: 'http://127.0.0.1:4319',
    reuseExistingServer: false,
    timeout: 120_000,
  },
});
