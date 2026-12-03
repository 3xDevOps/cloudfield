// Writes feature-graphic.png beside this file: web/public/cloudfield-logo-small.svg,
// unmodified, centred on the dashboard's dark --canvas, rendered by the
// Playwright Chromium the dashboard tests use. Run from the repository root
// after `bun install` in web/:
//
//   bun android/listing/make-feature-graphic.ts

import { readFileSync, writeFileSync } from 'node:fs'
import { createRequire } from 'node:module'
import { fileURLToPath } from 'node:url'

const root = fileURLToPath(new URL('../../', import.meta.url))
const { chromium } = createRequire(`${root}web/package.json`)('@playwright/test')

const width = 1024
const height = 500
const logoWidth = 640

const css = readFileSync(`${root}web/src/index.css`, 'utf8')
const canvas = /\n\.dark \{[^}]*?--canvas: (#[0-9a-f]{6});/.exec(css)?.[1]
if (!canvas) throw new Error('web/src/index.css: no --canvas in the .dark block')
const logo = readFileSync(`${root}web/public/cloudfield-logo-small.svg`).toString('base64')

const browser = await chromium.launch()
try {
  const page = await browser.newPage({ viewport: { width, height }, deviceScaleFactor: 1 })
  await page.setContent(
    `<body style="margin:0;height:${height}px;display:grid;place-items:center;background:${canvas}">` +
      `<img src="data:image/svg+xml;base64,${logo}" width="${logoWidth}"></body>`,
  )
  await page.locator('img').evaluate((img: HTMLImageElement) => img.decode())
  const png: Buffer = await page.screenshot({ type: 'png' })
  // Play takes a 24-bit PNG with no alpha: IHDR width, height, bit depth 8, colour type 2.
  if (png.readUInt32BE(16) !== width || png.readUInt32BE(20) !== height || png[24] !== 8 || png[25] !== 2) {
    throw new Error(`screenshot is not a ${width}x${height} 8-bit RGB PNG`)
  }
  writeFileSync(`${root}android/listing/feature-graphic.png`, png)
} finally {
  await browser.close()
}
