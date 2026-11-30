import os from 'node:os'
import path from 'node:path'
import { defineConfig } from '@playwright/test'

export default defineConfig({
  testDir: '.',
  testMatch: 'iphone-layout.spec.ts',
  outputDir: path.join(os.tmpdir(), 'estudo-e2e-iphone'),
  workers: 1,
  retries: 0,
  timeout: 60_000,
  expect: { timeout: 10_000 },
  reporter: [['list']],
  use: {
    baseURL: process.env.IPHONE_AUDIT_URL ?? 'http://localhost:4179',
    launchOptions: { executablePath: '/usr/bin/chromium' },
    serviceWorkers: 'block',
  },
})
