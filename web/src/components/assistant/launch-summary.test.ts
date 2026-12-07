import { launchTitle } from '@/components/assistant/launch-summary'

const launch = (summary: string, task?: string, extra = {}) => ({ summary, params: { workspace_id: 'ws_1', harness: 'claude', ...(task !== undefined && { task }) }, ...extra })

describe('launchTitle', () => {
  it('keeps a workspace name that holds `: "` whole', () => {
    expect(launchTitle(launch('Launch claude (acp) in Payments: "Phase 2", permission root: "fix it"', 'fix it'))).toBe('Launch claude (acp) in Payments: "Phase 2", permission root')
  })

  it('stops before a task that holds `: "`', () => {
    expect(launchTitle(launch('Launch claude (acp) in api: "fix: "it" now"', 'fix: "it" now'))).toBe('Launch claude (acp) in api')
    expect(launchTitle(launch('Launch claude (acp) in Payments: "Phase 2": "fix: "it" now"', 'fix: "it" now'))).toBe('Launch claude (acp) in Payments: "Phase 2"')
  })

  it('stops before a task the summary cut short', () => {
    const long = `${'a'.repeat(119)}é and more`
    expect(launchTitle(launch(`Launch claude (acp) in api: "${'a'.repeat(119)}é…"`, long))).toBe('Launch claude (acp) in api')
    expect(launchTitle(launch('Launch claude (acp) in api: "Fix the login: "x"…"', '  Fix the login: "x"\nthen open a PR'))).toBe('Launch claude (acp) in api')
  })

  it('stops before an empty task, and keeps a summary that quotes no task whole', () => {
    expect(launchTitle(launch('Launch claude (acp) in api: ""'))).toBe('Launch claude (acp) in api')
    expect(launchTitle(launch('Launch claude (acp) in api'))).toBe('Launch claude (acp) in api')
    expect(launchTitle(launch('Launch claude (acp) in Payments: "Phase 2": "other"', 'fix it'))).toBe('Launch claude (acp) in Payments: "Phase 2": "other"')
  })

  it("stops before the saved-defaults note and the assistant's reason that follow the task", () => {
    const defaults = { applied: ['agent', 'mode'], skipped: [{ field: 'model', reason: 'not offered: "x"' }] }
    expect(launchTitle(launch('Launch claude (acp) in api: "Fix it". Matches your saved defaults: agent, mode. Saved model not used: not offered: "x"', 'Fix it', { defaults }))).toBe('Launch claude (acp) in api')
    expect(launchTitle(launch('Launch claude (acp) in api: "Fix it". The assistant\'s reason: "Fix it"', 'Fix it', { reason: 'Fix it' }))).toBe('Launch claude (acp) in api')
    expect(launchTitle(launch('Launch claude (acp) in api: "Fix it". The assistant\'s reason: "say \\": \\"Fix it\\""', 'Fix it', { reason: 'say ": "Fix it"' }))).toBe('Launch claude (acp) in api')
  })

  it("stops a template launch before its rendered task", () => {
    expect(launchTitle({ summary: 'Launch template "triage" in Payments: "Phase 2": claude (acp) on your account: "triage issue 42…"', task: 'triage issue 42\nthen label it', params: { workspace_id: 'ws_1', name: 'triage' } }))
      .toBe('Launch template "triage" in Payments: "Phase 2": claude (acp) on your account')
  })

  it("trims the same characters as the server's strings.TrimSpace", () => {
    expect(launchTitle(launch('Launch claude (acp) in api: "\uFEFFFix it"', '\uFEFFFix it'))).toBe('Launch claude (acp) in api')
    expect(launchTitle(launch('Launch claude (acp) in api: "Fix it…"', '\u0085Fix it\u0085\nthen open a PR'))).toBe('Launch claude (acp) in api')
  })

  it('trims a task with a long run of whitespace inside it without backtracking', () => {
    const task = `Fix${' '.repeat(100_000)}it`
    const start = performance.now()
    expect(launchTitle(launch(`Launch claude (acp) in api: "Fix${' '.repeat(117)}…"`, task))).toBe('Launch claude (acp) in api')
    expect(performance.now() - start).toBeLessThan(200)
  })
})
