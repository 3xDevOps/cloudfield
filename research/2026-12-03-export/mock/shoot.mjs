// Shoots the three screens in dark mode at desktop and phone width.
// Usage: node shoot.mjs <playwright-core directory> <output directory>
import { createRequire } from 'node:module'
import { mkdirSync } from 'node:fs'
import { dirname, join } from 'node:path'
import { fileURLToPath, pathToFileURL } from 'node:url'

const [core, out] = process.argv.slice(2)
if (!core || !out) throw new Error('usage: node shoot.mjs <playwright-core directory> <output directory>')
const { chromium } = createRequire(import.meta.url)(core)
const page = pathToFileURL(join(dirname(fileURLToPath(import.meta.url)), 'index.html')).href
const sizes = {
  desktop: { viewport: { width: 1440, height: 900 } },
  phone: { viewport: { width: 390, height: 844 }, deviceScaleFactor: 2, isMobile: true, hasTouch: true },
}

mkdirSync(out, { recursive: true })
const browser = await chromium.launch()
for (const [size, options] of Object.entries(sizes)) {
  const context = await browser.newContext({ ...options, colorScheme: 'dark' })
  const tab = await context.newPage()
  for (const screen of ['page', 'export', 'import']) {
    await tab.goto(`${page}?screen=${screen}`)
    await tab.evaluate(() => document.fonts.ready)
    const file = join(out, `settings-memory-${screen}-${size}.png`)
    await tab.screenshot({ path: file })
    console.log(file)
    // A dialog body longer than its sheet gets a second picture of its end.
    const overflows = screen !== 'page' && await tab.evaluate((id) => {
      const body = document.querySelector(`#${id} .body`)
      if (body.scrollHeight <= body.clientHeight) return false
      body.scrollTo(0, body.scrollHeight)
      return true
    }, screen)
    if (overflows) {
      const scrolled = join(out, `settings-memory-${screen}-${size}-scrolled.png`)
      await tab.screenshot({ path: scrolled })
      console.log(scrolled)
    }
  }
  await context.close()
}
await browser.close()
