import { defineConfig } from '@playwright/test'

// electron.launch passes this process's environment on, so every e2e app sees it: its core gets --parent-pid and
// exits with that Electron, and a killed or failed test leaves no core running.
process.env.OPENVATRA_E2E = '1'

// End-to-end tests launch the built Electron app (out/), so run `electron-vite build` first
// (`npm run test:e2e` does both).
export default defineConfig({
  testDir: 'tests/e2e',
  timeout: 30_000,
  // Each spec file launches its own app with its own temporary profile and core, and the windows show without taking
  // focus, so files run side by side (the tests within a file share one app and run in order). CI runners have 4
  // cores; an app plus its core needs about two.
  workers: process.env.CI ? 2 : 3,
  fullyParallel: false,
  // On CI, retry a failed test once and keep a trace of the retry to see what happened.
  retries: process.env.CI ? 1 : 0,
  forbidOnly: !!process.env.CI,
  reporter: process.env.CI ? [['github'], ['list']] : 'list',
  use: {
    trace: 'on-first-retry'
  }
})
