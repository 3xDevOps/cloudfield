import { fireEvent, render, screen } from '@testing-library/react'
import { AgentExtras } from '@/components/agents/agent-extras'
import { capability } from '@/lib/capability'
import { useStore } from '@/store'
import { fakeApi, serverInfo } from '@/test/fixtures'

it("draws no ink button in Agent settings, as neither is the page's main action", async () => {
  useStore.setState({ info: serverInfo })
  render(<AgentExtras client={fakeApi()} caps={capability({ gateway: 'local', methods: ['*'], ws: [] })} github={null} onConnectGitHub={vi.fn()} />)
  fireEvent.click(screen.getByRole('button', { name: /^Agent config files/ }))
  expect(await screen.findByRole('button', { name: 'Connect GitHub' })).toBeDefined()
  expect(screen.getByRole('button', { name: 'Copy prompt' })).toBeDefined()
  expect(screen.getAllByRole('button').filter((button) => button.className.includes('bg-action'))).toEqual([])
})
