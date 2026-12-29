import { defineConfig, devices } from '@playwright/test'

// The end-to-end suite drives the built dashboard in a browser against a
// real `cloudfield gui` gateway and a real `cloudfield-server`. Each test starts its
// own server, so there is no shared base URL and no `webServer` here: the
// `cloudfield` fixture in e2e/fixtures.ts owns every process.
//
// One worker locally, so a failure reproduces in the order it was written.
// CI runs three on its 4-core runners and hands them single tests rather
// than whole files: no test depends on another, and a file's tests would
// otherwise queue behind each other in one worker. A fourth worker made the
// shard with the most tests no faster on four cores and one of its tests
// flaky in each of three runs.

// Where this run's workers take their loopback ports from
// (e2e/harness/process.ts): a random block below the kernel's own range, so
// a second run on the same host starts somewhere else. Workers inherit it.
process.env.CLOUDFIELD_E2E_PORT_BASE ??= String(10000 + Math.floor(Math.random() * 30) * 500)

/** The specs the mobile project owns, and the desktop project skips. */
const mobileSpecs = '**/*.mobile.spec.ts'

export default defineConfig({
  testDir: './e2e',
  fullyParallel: true,
  workers: process.env.CI ? 3 : 1,
  forbidOnly: !!process.env.CI,
  // One retry in CI only, so one unlucky test does not fail a merge queue
  // run. A test that passed on its retry is reported as flaky, not passed.
  retries: process.env.CI ? 1 : 0,
  // A scenario that starts a container and waits for a run to finish is
  // minutes of real work, not milliseconds of rendering.
  timeout: 5 * 60 * 1000,
  expect: { timeout: 30 * 1000 },
  globalTimeout: 30 * 60 * 1000,
  reporter: process.env.CI
    ? [['github'], ['list'], ['html', { open: 'never' }]]
    : [['list']],
  use: {
    // Bounded so a locator that matches nothing fails in seconds rather than
    // burning the whole test timeout, which the run wait needs.
    actionTimeout: 30 * 1000,
    navigationTimeout: 30 * 1000,
    // Recording a trace of every test took almost half the CPU time of a
    // run. CI records one on the retry instead, so a test that fails twice
    // has a trace and one that passes its retry has only what the first
    // attempt attached.
    trace: process.env.CI ? 'on-first-retry' : 'retain-on-failure',
    screenshot: 'only-on-failure',
  },
  projects: [
    {
      name: 'chromium',
      use: { ...devices['Desktop Chrome'] },
      testIgnore: mobileSpecs,
    },
    // A phone, on the same Chromium the desktop project uses: CI installs no
    // other engine, and Pixel 7 is the descriptor that carries isMobile,
    // hasTouch, a 412px viewport, a 2.625 device scale and a mobile user
    // agent. Only the mobile specs run here, so nothing is tested twice.
    {
      name: 'mobile',
      use: { ...devices['Pixel 7'] },
      testMatch: mobileSpecs,
    },
  ],
})
