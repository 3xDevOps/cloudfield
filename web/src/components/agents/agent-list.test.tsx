import { render, screen, within } from '@testing-library/react'
import { AgentList } from '@/components/agents/agent-list'
import { agentInfo } from '@/test/fixtures'

const problem = '~/.claude/.credentials.json: Claude OAuth access token is missing or invalid'

describe('AgentList', () => {
  it('says a signed-out login is signed out, with the problem, and offers Log in instead of Run', () => {
    const onSetUp = vi.fn()
    const { container } = render(
      <AgentList agents={[agentInfo({ display_name: 'Claude Code', login_found: true, login_problem: problem, login_blocks_launch: true })]} onRun={vi.fn()} onSetUp={onSetUp} />,
    )
    const row = screen.getByRole('listitem')
    expect(row.textContent).toContain('Signed out')
    expect(row.textContent).not.toContain('Login found')
    expect(row.textContent).toContain(problem)
    expect(screen.queryByRole('button', { name: 'Run Claude Code' })).toBeNull()
    screen.getByRole('button', { name: 'Log in Claude Code' }).click()
    expect(onSetUp).toHaveBeenCalled()
    expect(container.querySelector('[data-tone="needs-you"]')).toBeNull()
    expect(container.querySelector('svg.text-state-warning')).not.toBeNull()
  })

  it("names an agent's refusal as a refused sign-in, not a signed-out login", () => {
    render(<AgentList agents={[agentInfo({ display_name: 'Claude Code', login_found: true, login_problem: 'the agent refused: Authentication required' })]} onRun={vi.fn()} onSetUp={vi.fn()} />)
    const row = screen.getByRole('listitem')
    expect(row.textContent).toContain('Sign-in refused')
    expect(row.textContent).toContain('the agent refused: Authentication required')
    expect(screen.getByRole('button', { name: 'Log in Claude Code' })).toBeDefined()
  })

  it("shows a signed-out login's whole error under the row on Agents", () => {
    render(<AgentList agents={[agentInfo({ display_name: 'Claude Code', login_found: true, login_problem: problem, login_blocks_launch: true })]} settings={() => null} onRun={vi.fn()} />)
    expect(screen.getByText(problem).className).not.toContain('line-clamp')
  })

  it('offers Run on a working login', () => {
    render(<AgentList agents={[agentInfo({ display_name: 'Claude Code', login_found: true })]} onRun={vi.fn()} onSetUp={vi.fn()} />)
    expect(screen.getByRole('listitem').textContent).toContain('Installed / Login found')
    expect(screen.getByRole('button', { name: 'Run Claude Code' })).toBeDefined()
  })

  it('distinguishes a found login, no login and an agent with no login check on Agents', () => {
    render(
      <AgentList
        agents={[
          agentInfo({ display_name: 'Claude Code', login_found: true }),
          agentInfo({ name: 'codex', display_name: 'Codex', login_found: false, login_command: 'fixture' }),
          agentInfo({ name: 'mock', source: 'member' }),
        ]}
        settings={() => null}
        onSignIn={vi.fn()}
        onRun={vi.fn()}
      />,
    )
    const [claude, codex, mock] = screen.getAllByRole('listitem').map((row) => within(row))
    expect(claude.getByText('Ready')).toBeDefined()
    expect(claude.getByRole('button', { name: 'Run Claude Code' })).toBeDefined()
    expect(codex.getByText('No login found')).toBeDefined()
    expect(codex.getByRole('button', { name: 'Sign in to Codex' })).toBeDefined()
    expect(mock.getByText('Installed')).toBeDefined()
    expect(mock.getByRole('button', { name: 'Run mock' })).toBeDefined()
  })

  it('requires a known kind and no problem before an added login makes Run available', () => {
    const agent = agentInfo({ display_name: 'Claude Code', login_found: false, login_command: 'fixture' })
    const login = { id: 'work', name: 'work', automatic: true, shared: true, position: 1 }
    const props = { agents: [agent], onSignIn: vi.fn(), onRun: vi.fn(), settings: () => null }
    const { rerender } = render(
      <AgentList {...props} logins={() => [login, { ...login, id: 'other', kind: 'subscription', problem }]} />,
    )
    expect(screen.getByText('No login found')).toBeDefined()
    expect(screen.queryByRole('button', { name: 'Run Claude Code' })).toBeNull()
    rerender(<AgentList {...props} logins={() => [{ ...login, kind: 'subscription' }]} />)
    expect(screen.getByText('Ready')).toBeDefined()
    screen.getByRole('button', { name: 'Run Claude Code' }).click()
    expect(props.onRun).toHaveBeenCalledWith(agent)
  })
})
