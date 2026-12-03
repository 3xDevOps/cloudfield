// Prints one line per reload from a repro report: frames sent and row changes.
import { readFileSync } from 'node:fs'

for (const file of process.argv.slice(2)) {
  const report = JSON.parse(readFileSync(file, 'utf8'))
  console.log(`== ${file} ${JSON.stringify(report.viewport)}`)
  const line = (name, part) => {
    const frames = part.frames.map((f) => `${f.kind}@${f.t}:${f.cols}x${f.rows}`).join(' ')
    const steps = part.samples
      .filter((s) => s.rows > 0 || s.banner > 0)
      .map((s) => `${s.t}ms banner=${s.banner} rows=${s.rows} top=${s.hostTop} h=${s.hostHeight}`)
      .join(' | ')
    console.log(`${name}: sent [${frames}]\n   ${steps}`)
  }
  line('first', report.first)
  ;(report.reloads ?? []).forEach((part, index) => line(`reload ${index + 1}`, part))
  line('slow', report.slow)
}
