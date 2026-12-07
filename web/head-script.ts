// Next writes its stylesheet and scripts ahead of anything a layout puts in
// the head, and an inline script waits for that stylesheet. The script that
// reports one of them failing has to stand before them all. It is moved, not
// copied, so that React finds the layout's scripts in the layout's order.

import { readFileSync, writeFileSync } from 'node:fs'
import { scriptLoadScript } from './src/app/script-load-script'

const page = 'dist/index.html'
const tag = `<script>${scriptLoadScript}</script>`
const html = readFileSync(page, 'utf8')
if (!html.includes('<head>') || !html.includes(tag)) throw new Error(`${page} has no <head> with the script-load script in it`)
writeFileSync(page, html.replace(tag, () => '').replace('<head>', () => `<head>${tag}`))
