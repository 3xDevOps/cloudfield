import { render, screen, within } from '@testing-library/react'
import { AgentPicker } from '@/components/launch/agent-picker'
import { agentInfo } from '@/test/fixtures'
import { openSelect, pickOption } from '@/test/select'

const agents = [
  agentInfo({ name: 'claude', display_name: 'Claude Code', login_found: true }),
  agentInfo({ name: 'codex', display_name: 'Codex', login_found: true }),
]

it('opens setup from Install more agents… without picking it', async () => {
  const onChange = vi.fn()
  const onSetUp = vi.fn()
  render(<AgentPicker label="Agent" agents={agents} value="claude" onChange={onChange} onSetUp={onSetUp} />)
  const agent = screen.getByRole('combobox', { name: 'Agent' })

  await pickOption(agent, 'Install more agents…')

  expect(onSetUp).toHaveBeenCalledOnce()
  expect(onChange).not.toHaveBeenCalled()
  expect(agent.textContent).toBe('Claude CodeReady')
})

it('leaves Install more agents… out without a setup action', async () => {
  render(<AgentPicker label="Agent" agents={agents} value="claude" onChange={vi.fn()} />)

  const list = await openSelect(screen.getByRole('combobox', { name: 'Agent' }))

  expect(within(list).getAllByRole('option').map((option) => option.textContent)).toEqual(['Claude CodeReady', 'CodexReady', 'customServer-defined'])
})
