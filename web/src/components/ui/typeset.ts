import { render } from 'katex'
import 'katex/dist/katex.min.css'

export function typeset(tex: string, displayMode: boolean, target: HTMLElement) {
  try {
    render(tex, target, { displayMode, trust: false, maxSize: 20, maxExpand: 200, strict: 'ignore' })
    return true
  } catch {
    // KaTeX rejects incomplete expressions and over-budget macro expansions.
    return false
  }
}
