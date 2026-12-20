import { fileURLToPath } from 'node:url'
import react from '@vitejs/plugin-react'
import { configDefaults, defineConfig } from 'vitest/config'
import type { Reporter } from 'vitest/node'

// In the merge queue a failed test runs once more, and each test that passed
// only then is printed as a GitHub Actions warning. Other runs fail at once.
const mergeQueue = process.env.GITHUB_EVENT_NAME === 'merge_group'

const rerunWarnings: Reporter = {
  onTestCaseResult(test) {
    if (test.diagnostic()?.flaky) {
      console.log(`::warning::passed only on a rerun: ${test.module.relativeModuleId} > ${test.fullName}`)
    }
  },
}

export default defineConfig({
  plugins: [react()],
  resolve: {
    alias: { '@': fileURLToPath(new URL('./src', import.meta.url)) },
  },
  test: {
    environment: 'jsdom',
    globals: true,
    setupFiles: ['src/test/setup.ts'],
    include: ['src/**/*.test.{ts,tsx}'],
    maxWorkers: process.env.CI ? 4 : 2,
    retry: mergeQueue ? 1 : 0,
    ...(mergeQueue && { reporters: [...configDefaults.reporters, rerunWarnings] }),
    // Stack runs afterEach in reverse registration order: a file restores
    // timers, testing-library unmounts, then setup drains the focus timer.
    // The default parallel order lets that timer outlive the document.
    sequence: { hooks: 'stack' },
  },
})
