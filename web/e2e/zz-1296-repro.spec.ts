// Throwaway for issue #1296, never committed: reloads the dashboard with the
// environment terminal on screen and records what the terminal's size does
// while the saved-state banner is up and after it leaves.

import { mkdirSync, writeFileSync } from 'node:fs'
import type { Page } from '@playwright/test'
import { devices } from '@playwright/test'
import { expect, test } from './fixtures'
import { seedWorkspace } from './harness/setup'

const out = process.env.REPRO_OUT ?? '/tmp/work/repro'
const label = process.env.REPRO_LABEL ?? 'main'
const pixel = devices['Pixel 7']

const shapes = [
  { name: 'desktop', use: { viewport: { width: 1600, height: 1000 }, hasTouch: false } },
  { name: 'desktop-1280', use: { viewport: { width: 1280, height: 720 }, hasTouch: false } },
  {
    name: 'phone',
    use: {
      viewport: pixel.viewport,
      userAgent: pixel.userAgent,
      deviceScaleFactor: pixel.deviceScaleFactor,
      isMobile: true,
      hasTouch: true,
    },
  },
]

interface Frame { t: number; kind: string; cols: number; rows: number }

/** Samples the banner and the terminal on every animation frame, keeping changes. */
function sampler() {
  const samples: unknown[] = []
  ;(window as unknown as { __samples: unknown[] }).__samples = samples
  let last = ''
  const tick = () => {
    const saved = [...document.querySelectorAll('p')].find((p) => p.textContent?.startsWith('Saved state from'))
    const banner = saved?.parentElement?.parentElement ?? null
    const rows = document.querySelector('.xterm-rows')
    const host = document.querySelector('.xterm')?.parentElement ?? null
    const main = document.querySelector('main')
    const state = {
      banner: banner ? Math.round(banner.getBoundingClientRect().height) : 0,
      mainTop: main ? Math.round(main.getBoundingClientRect().top) : -1,
      rows: rows ? rows.childElementCount : 0,
      hostTop: host ? Math.round(host.getBoundingClientRect().top) : -1,
      hostHeight: host ? Math.round(host.getBoundingClientRect().height) : -1,
    }
    const key = JSON.stringify(state)
    if (key !== last) {
      last = key
      samples.push({ t: Math.round(performance.now()), ...state })
    }
    requestAnimationFrame(tick)
  }
  requestAnimationFrame(tick)
}

async function openEnvironment(page: Page) {
  const nav = page.getByRole('navigation', { name: 'Main navigation' })
  const direct = nav.getByRole('button', { name: 'Environment', exact: true })
  const more = nav.getByRole('button', { name: 'More pages', exact: true })
  await expect(direct.or(more).first()).toBeVisible()
  if (await direct.isVisible()) {
    await direct.click()
    return
  }
  await more.click()
  await page.getByRole('button', { name: 'Environment', exact: true }).click()
}

for (const shape of shapes) {
  test.describe(shape.name, () => {
    test.use({ ...shape.use, colorScheme: 'dark', reducedMotion: 'reduce' })

    test(`reload with a terminal on screen (${shape.name})`, async ({ page, aether }) => {
      mkdirSync(out, { recursive: true })
      const alice = await aether.member('alice')
      const repo = await aether.seedRepo('project')
      await seedWorkspace(alice, aether.server.addr, repo)

      let since = Date.now()
      let frames: Frame[] = []
      page.on('websocket', (ws) => {
        if (!/\/ws\//.test(ws.url()) || /\/ws\/events/.test(ws.url())) return
        ws.on('framesent', (frame) => {
          if (typeof frame.payload !== 'string') return
          try {
            const message = JSON.parse(frame.payload) as { type?: string; cols?: number; rows?: number }
            if (typeof message.cols !== 'number' || typeof message.rows !== 'number') return
            frames.push({ t: Date.now() - since, kind: message.type ?? 'attach', cols: message.cols, rows: message.rows })
          } catch {
            // Not a control frame.
          }
        })
      })
      await page.addInitScript(sampler)
      await page.addInitScript((variant) => localStorage.setItem('mock1296', variant), label)

      await page.goto(alice.url)
      await openEnvironment(page)
      const dock = page.getByRole('region', { name: 'Environment terminal' })
      await dock.getByRole('button', { name: 'Open', exact: true }).click()
      await expect(dock.locator('.xterm-rows')).toBeVisible({ timeout: 120_000 })
      await expect(dock.locator('.xterm-rows')).toContainText(/[$#]/, { timeout: 60_000 })
      await expect.poll(() => page.evaluate(() => Object.keys(localStorage).some((k) => k.startsWith('aether.snapshot.v1:')))).toBe(true)
      await page.waitForTimeout(1500)
      const first = { frames, samples: await page.evaluate(() => (window as unknown as { __samples: unknown[] }).__samples) }

      const report: Record<string, unknown> = { shape: shape.name, viewport: page.viewportSize(), first }

      // Plain reloads, as fast as this machine answers.
      const reloads: unknown[] = []
      for (let round = 0; round < 6; round++) {
        frames = []
        since = Date.now()
        await page.reload()
        await expect(dock.locator('.xterm-rows')).toBeVisible({ timeout: 120_000 })
        await expect(page.getByText(/^Saved state from /)).toHaveCount(0)
        await page.waitForTimeout(4000)
        reloads.push({ frames, samples: await page.evaluate(() => (window as unknown as { __samples: unknown[] }).__samples) })
        if (round === 0) await page.screenshot({ path: `${out}/${label}-${shape.name}-fast-settled.png` })
      }
      report.reloads = reloads

      // A slow link: the fresh state takes four seconds, so the banner stays.
      await page.route(/\/api\/v1\/server\.info/, async (route) => {
        await new Promise((resolve) => setTimeout(resolve, 4000))
        await route.continue()
      })
      frames = []
      since = Date.now()
      await page.reload()
      await expect(page.getByText(/^Saved state from /)).toBeVisible()
      await page.waitForTimeout(2200)
      const up = await page.getByText(/^Saved state from /).count()
      await page.screenshot({ path: `${out}/${label}-${shape.name}-banner.png` })
      await expect(page.getByText(/^Saved state from /)).toHaveCount(0)
      await page.waitForTimeout(2500)
      await page.screenshot({ path: `${out}/${label}-${shape.name}-after.png` })
      report.slow = { bannerUpAtShot: up, frames, samples: await page.evaluate(() => (window as unknown as { __samples: unknown[] }).__samples) }

      writeFileSync(`${out}/${label}-${shape.name}.json`, JSON.stringify(report, null, 1))
    })
  })
}
