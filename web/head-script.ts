// Next writes its stylesheet and scripts ahead of anything a layout puts in
// the head, and an inline script waits for that stylesheet. The script that
// reports one of them failing has to stand before them all.

import { readdirSync, readFileSync, writeFileSync } from 'node:fs'
import { scriptLoadScript } from './src/app/script-load-script'

for (const name of readdirSync('dist').filter((entry) => entry.endsWith('.html'))) {
  const html = readFileSync(`dist/${name}`, 'utf8')
  if (!html.includes('<head>')) throw new Error(`dist/${name} has no <head> to put the script-load script in`)
  writeFileSync(`dist/${name}`, html.replace('<head>', () => `<head><script>${scriptLoadScript}</script>`))
}
