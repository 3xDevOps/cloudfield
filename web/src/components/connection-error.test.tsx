import { fireEvent, render, screen, within } from '@testing-library/react'
import { onTestFinished } from 'vitest'
import { ConnectionError } from '@/components/connection-error'
import { useStore } from '@/store'
import { fakeApi, updateStatus } from '@/test/fixtures'

describe('ConnectionError', () => {
  it('explains that the Aether server is offline and offers retry', () => {
    const retry = vi.fn()

    render(<ConnectionError kind="server" dead={false} error={null} onRetry={retry} />)

    expect(screen.getByRole('heading', { name: 'Cannot reach your Cloudfield server' })).toBeDefined()
    expect(screen.getByText(/server did not answer over SSH/i)).toBeDefined()
    screen.getByRole('button', { name: 'Retry connection' }).click()
    expect(retry).toHaveBeenCalledOnce()
  })

  it('blames the local connection, not the server, when the network is down', () => {
    render(<ConnectionError kind="network" dead={false} error={null} onRetry={vi.fn()} />)

    expect(
      screen.getByRole('heading', { name: 'This computer is offline' }),
    ).toBeDefined()
    // The server is not implicated, so the copy must not send the user to it.
    expect(screen.queryByText(/aether-server/i)).toBeNull()
    expect(screen.queryByText(/server host/i)).toBeNull()
  })

  it('sends a phone to Tailscale and the server host, never to aether gui', () => {
    render(<ConnectionError kind="tailnet" dead={false} error={null} onRetry={vi.fn()} />)

    expect(
      screen.getByRole('heading', { name: 'Cannot reach your server over the tailnet' }),
    ).toBeDefined()
    expect(screen.getByText(/Tailscale is connected here/)).toBeDefined()
    expect(screen.getByText(/server host is running/)).toBeDefined()
    // A phone has neither.
    expect(screen.queryByText(/desktop app/i)).toBeNull()
    expect(screen.queryByText(/cloudfield gui/i)).toBeNull()
  })

  it('sends the desktop user back to the gateway they can restart', () => {
    render(<ConnectionError kind="gateway" dead={false} error={null} onRetry={vi.fn()} />)

    expect(
      screen.getByRole('heading', { name: 'Cannot reach the dashboard gateway' }),
    ).toBeDefined()
    expect(screen.getByText(/Restart the desktop app/)).toBeDefined()
    expect(screen.getByText('cloudfield gui')).toBeDefined()
  })

  it('names the command the gateway proved runs on this machine', () => {
    useStore.setState({ update: updateStatus({ update_command: 'cfd update' }) })
    render(<ConnectionError kind="gateway" dead={false} error={null} onRetry={vi.fn()} />)

    expect(screen.getByText('cfd gui')).toBeDefined()
    useStore.setState({ update: null })
  })

  it('frames a 403 as the gateway refusing this device and keeps the reason', () => {
    render(
      <ConnectionError
        kind="refused"
        dead={false}
        error="tagged tailnet node; the dashboard identifies members by their tailnet login and a tagged node has none"
        onRetry={vi.fn()}
      />,
    )
    expect(screen.getByRole('heading', { name: 'The gateway refused this device' })).toBeDefined()
    expect(screen.getByText(/^tagged tailnet node; the dashboard identifies/)).toBeDefined()
    expect(screen.queryByText(/check your connection/i)).toBeNull()
  })

  it('sends the operator to tailscaled when the server cannot identify the device', () => {
    render(
      <ConnectionError
        kind="identity"
        dead={false}
        error="tailnet identity unavailable: sshd: tailnet whois: dial unix /var/run/tailscale/tailscaled.sock: connect: no such file or directory"
        onRetry={vi.fn()}
      />,
    )
    expect(screen.getByRole('heading', { name: 'The server cannot identify this device' })).toBeDefined()
    expect(screen.getByText(/check that tailscaled is running/)).toBeDefined()
    expect(screen.getByText(/^tailnet identity unavailable: sshd/)).toBeDefined()
    expect(screen.queryByText(/check your connection/i)).toBeNull()
  })

  it('explains that a dashboard link needs to be minted again', () => {
    render(
      <ConnectionError
        kind={null}
        dead
        error="a valid gateway token is required"
        onRetry={vi.fn()}
      />,
    )

    expect(screen.getByRole('heading', { name: 'This dashboard link has expired' })).toBeDefined()
    expect(screen.getByText(/cloudfield gui/i)).toBeDefined()
  })

  describe('on a link through an edge', () => {
    it('names a server with no edge connection and where to see why', () => {
      render(
        <ConnectionError
          kind="edge-server"
          dead={false}
          serverID="abc"
          error="server unreachable: connect to server abc: edge.example.test refused: server is not connected to the edge (HTTP 503)"
          onRetry={vi.fn()}
        />,
      )

      expect(
        screen.getByRole('heading', { name: 'The edge has no live registration for your server' }),
      ).toBeDefined()
      expect(screen.getByText('sudo aether-server edge status')).toBeDefined()
      expect(screen.getByText('abc')).toBeDefined()
      expect(screen.getByText(/refused: server is not connected to the edge/)).toBeDefined()
      expect(screen.queryByText(/Tailscale/)).toBeNull()
    })

    it('shows a pending device the approval command only when the refusal carries a code', () => {
      const { rerender } = render(<ConnectionError kind="device-pending" dead={false} error={null} onRetry={vi.fn()} />)
      expect(screen.getByText(/approves it from the dashboard's Needs you/)).toBeDefined()
      expect(screen.queryByText(/aether-server device approve/)).toBeNull()

      rerender(<ConnectionError kind="device-pending" dead={false} error={null} approvalCode="ABCD-EFGH" onRetry={vi.fn()} />)
      expect(screen.getByText('sudo aether-server device approve ABCD-EFGH')).toBeDefined()
    })

    it('shows no approval command for a code that is not shaped like one', () => {
      render(
        <ConnectionError
          kind="device-pending"
          dead={false}
          error={null}
          approvalCode="ABCD-EFGH; sudo touch /tmp/x;#"
          onRetry={vi.fn()}
        />,
      )
      expect(screen.getByText(/approves it from the dashboard's Needs you/)).toBeDefined()
      expect(screen.queryByText(/aether-server device approve/)).toBeNull()
      expect(screen.queryByText(/touch/)).toBeNull()
    })

    it('does not send an edge outage to the server', () => {
      render(<ConnectionError kind="edge" dead={false} error={null} onRetry={vi.fn()} />)

      expect(screen.getByRole('heading', { name: 'Cannot reach the edge' })).toBeDefined()
      expect(screen.getByText(/nothing was asked of the server/)).toBeDefined()
      expect(screen.getByRole('button', { name: 'Retry connection' })).toBeDefined()
    })

    it('gives a signed-out computer the sign-in command for its own edge', () => {
      render(
        <ConnectionError
          kind="signed-out"
          dead={false}
          error={null}
          edge="https://edge.example.test"
          onRetry={vi.fn()}
        />,
      )

      expect(
        screen.getByRole('heading', { name: 'This computer is signed out of the edge' }),
      ).toBeDefined()
      expect(screen.getByText('cloudfield login --edge https://edge.example.test')).toBeDefined()
    })

    it('names a retired edge address and keeps retry secondary', () => {
      const text = 'edge.example.test refused: https://edge.example.test is retired; this edge is at https://new.example.test (HTTP 410)'
      render(<ConnectionError kind="edge-refused" dead={false} error={text} edge="https://edge.example.test" retired onRetry={vi.fn()} />)

      expect(screen.getByRole('heading', { name: 'edge.example.test says it is retired' })).toBeDefined()
      expect(screen.getByText(/Confirm that address with whoever runs the edge/)).toBeDefined()
      expect(screen.getByText('cloudfield login --edge <new address>')).toBeDefined()
      expect(screen.getByText(text)).toBeDefined()
      expect(screen.getByRole('button', { name: 'Retry connection' }).getAttribute('class')).not.toContain('bg-action ')
    })

    it('offers no retry to a revoked device, which a retry cannot fix', () => {
      render(
        <ConnectionError
          kind="device-revoked"
          dead={false}
          error='device "laptop" was revoked on this server'
          onRetry={vi.fn()}
        />,
      )

      expect(screen.getByRole('heading', { name: 'The server revoked this device' })).toBeDefined()
      expect(screen.getByText('device "laptop" was revoked on this server')).toBeDefined()
      expect(screen.queryByRole('button', { name: 'Retry connection' })).toBeNull()
    })

    it('tells a computer the server failed to admit to retry, not that its key was refused', () => {
      const banner =
        "the server failed while admitting this device. Connect again; if it fails again, an admin finds the reason in the server log: sudo journalctl -u aether-server | grep 'sshd: edge admission failed'"
      render(<ConnectionError kind="admit-failed" dead={false} error={banner} onRetry={vi.fn()} />)

      expect(screen.getByRole('heading', { name: 'Your server failed while admitting this computer' })).toBeDefined()
      expect(screen.queryByText(/refused this computer's device key/)).toBeNull()
      expect(screen.getByText(/ask an admin of the server to run the log command/)).toBeDefined()
      expect(screen.getByText(banner)).toBeDefined()
      expect(screen.getByRole('button', { name: 'Retry connection' })).toBeDefined()
    })

    it('points a pending computer at the approve command the server printed', () => {
      const banner =
        'device "laptop" is waiting for approval. From a device this account already uses, or as an admin, run:\n  aether device approve ABCD-EFGH'
      render(<ConnectionError kind="device-pending" dead={false} error={banner} onRetry={vi.fn()} />)

      expect(
        screen.getByRole('heading', { name: 'This computer is waiting for approval' }),
      ).toBeDefined()
      expect(screen.getByText(/aether device approve ABCD-EFGH/)).toBeDefined()
    })
  })

  describe('with other saved servers', () => {
    const reload = vi.fn()
    const local = (verbs: string[]) => ({ gateway: 'local' as const, methods: ['*'], ws: [], local: verbs })
    beforeEach(() => {
      reload.mockClear()
      vi.stubGlobal('location', { ...window.location, reload })
      useStore.setState({
        capabilities: local(['link.status', 'link.switch', 'edge.link']),
        linkStatus: {
          server_configured: true,
          linked: false,
          addr: 'home:2222',
          user: 'alice',
          repo: '',
          default: { name: '', addr: 'home:2222' },
          links: [{ name: 'lab', addr: 'lab:2222' }],
        },
      })
    })
    afterEach(() => {
      vi.unstubAllGlobals()
      useStore.setState({ capabilities: null, linkStatus: null })
    })

    it('switches to another saved server and reloads onto it', async () => {
      const client = fakeApi({ localLinkSwitch: vi.fn(async () => ({ active: 'lab' })) })
      render(<ConnectionError kind="server" dead={false} error={null} onRetry={vi.fn()} client={client} />)

      expect(screen.getByText('home:2222')).toBeDefined()
      const others = within(screen.getByRole('list', { name: 'Other saved servers' }))
      expect(others.getAllByRole('listitem').map((row) => row.textContent)).toEqual(['lablab:2222Switch'])
      fireEvent.click(others.getByRole('button', { name: 'Switch to lab' }))
      expect(others.getByRole<HTMLButtonElement>('button', { name: 'Switch to lab' }).textContent).toBe('Switching…')
      expect(screen.getByRole<HTMLButtonElement>('button', { name: 'Retry connection' }).disabled).toBe(true)

      await vi.waitFor(() => expect(reload).toHaveBeenCalled())
      expect(client.localLinkSwitch).toHaveBeenCalledWith('lab')
    })

    it('keeps the page and shows the reason when the other server refuses too', async () => {
      const client = fakeApi({
        localLinkSwitch: vi.fn(async () => {
          throw new Error('server unreachable: dial lab:2222: connection refused')
        }),
      })
      render(<ConnectionError kind="server" dead={false} error={null} onRetry={vi.fn()} client={client} />)

      fireEvent.click(screen.getByRole('button', { name: 'Switch to lab' }))

      expect(await screen.findByText('server unreachable: dial lab:2222: connection refused')).toBeDefined()
      expect(reload).not.toHaveBeenCalled()
      expect(screen.getByRole<HTMLButtonElement>('button', { name: 'Switch to lab' }).disabled).toBe(false)
    })

    it('offers Link another server, the only way out when no other server is saved', () => {
      useStore.setState({
        capabilities: local(['link.status', 'link.switch', 'edge.link']),
        linkStatus: { server_configured: true, linked: false, addr: 'home:2222', user: 'alice', repo: '', default: { name: '', addr: 'home:2222' } },
      })
      onTestFinished(() => void useStore.setState({ route: { name: 'board', params: {} } }))
      render(<ConnectionError kind="server" dead={false} error={null} onRetry={vi.fn()} />)

      expect(screen.queryByRole('list', { name: 'Other saved servers' })).toBeNull()
      fireEvent.click(screen.getByRole('button', { name: 'Link another server' }))

      expect(useStore.getState().route).toEqual({ name: 'onboarding', params: { link: 'another' } })
    })

    it('offers neither where the gateway cannot answer: a dead token, a stopped gateway, a server-hosted dashboard', () => {
      const none = () => {
        expect(screen.queryByRole('list', { name: 'Other saved servers' })).toBeNull()
        expect(screen.queryByText('home:2222')).toBeNull()
        expect(screen.queryByRole('button', { name: 'Link another server' })).toBeNull()
      }
      const dead = render(<ConnectionError kind={null} dead error="a valid gateway token is required" onRetry={vi.fn()} />)
      none()
      dead.unmount()
      const gateway = render(<ConnectionError kind="gateway" dead={false} error={null} onRetry={vi.fn()} />)
      none()
      gateway.unmount()
      useStore.setState({ capabilities: { gateway: 'server', methods: ['*'], ws: [] } })
      render(<ConnectionError kind="tailnet" dead={false} error={null} onRetry={vi.fn()} />)
      none()
    })
  })
})
