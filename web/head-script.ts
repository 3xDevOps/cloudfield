// Next writes its stylesheet and scripts ahead of anything a layout puts in
// the head, and an inline script waits for that stylesheet. The script that
// reports one of them failing has to stand before them all.

import { readFileSync, writeFileSync } from 'node:fs'
import { scriptLoadScript } from './src/app/script-load-script'

const page = 'dist/index.html'
const html = readFileSync(page, 'utf8')
if (!html.includes('<head>')) throw new Error(`${page} has no <head> to put the script-load script in`)
writeFileSync(page, html.replace('<head>', () => `<head><script>${scriptLoadScript}</script>`))
