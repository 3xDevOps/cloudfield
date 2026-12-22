import { readFileSync } from 'node:fs'
import path from 'node:path'
import { fileURLToPath } from 'node:url'
import { act, fireEvent, render, screen, waitFor } from '@testing-library/react'
import { modelWindows, UsageSection } from '@/routes/settings/usage'
import { ApiError, type Api } from '@/lib/api'
import type { UsageResult } from '@/lib/types'
import { alice, bob, serverInfo } from '@/test/fixtures'
import { pickOption } from '@/test/select'
import { useStore } from '@/store'
import { closeSignIn, useSignInDialog } from '@/store/sign-in-dialog'

it("matches a model to its window as the server does", () => {
  const file = path.join(path.dirname(fileURLToPath(import.meta.url)), '../../../../internal/quota/testdata/model_windows.json')
  const cases = JSON.parse(readFileSync(file, 'utf8')) as { windows: string[]; model: string; counts: string[] }[]
  for (const { windows, model, counts } of cases) {
    const reported = windows.map((name) => ({ id: 'w', label: name, model: name, used_percent: 1 }))
    expect(modelWindows(reported, model).map((window) => window.model), `${windows.join(', ')} for ${model}`).toEqual(counts)
  }
  expect(modelWindows([{ id: 'w', label: 'Opus', used_percent: 1 }], 'opus')).toEqual([])
})

function seed() {
  useStore.setState({
    info: { ...serverInfo, member: alice },
    connection: 'live',
    hydrated: true,
    capabilities: null,
    unreachable: null,
  })
}

function usage(accountID: string, used = 25, reset = '2099-01-01T00:00:00Z'): UsageResult {
  return {
    account_member_id: accountID,
    providers: [
      {
        provider: 'claude',
        status: 'ok',
        windows: [{ id: 'five-hour', label: 'Five hour', used_percent: used, resets_at: reset }],
        checked_at: '2026-09-18T10:00:00Z',
        updated_at: '2026-09-18T10:00:00Z',
      },
      {
        provider: 'codex',
        status: 'unsupported',
        windows: [],
        checked_at: '2026-09-18T10:00:00Z',
      },
    ],
  }
}

function client(over: Partial<Api> = {}): Api {
  return {
    accountList: vi.fn(async () => ({ accounts: [alice, bob], shared_with: [] })),
    accountUsage: vi.fn(async () => usage(alice.id)),
    ...over,
  } as Api
}

describe('usage section', () => {
  test('discards a response for an account that is no longer selected', async () => {
    seed()
    const aliceDeferred = Promise.withResolvers<UsageResult>()
    const bobDeferred = Promise.withResolvers<UsageResult>()
    let calls = 0
    const accountUsage = vi.fn(
      (params: { account_member_id?: string; refresh?: boolean } = {}) => {
        calls += 1
        return params.account_member_id === bob.id || calls > 1
          ? bobDeferred.promise
          : aliceDeferred.promise
      },
    )
    const api = client({ accountUsage })
    render(<UsageSection client={api} />)

    const accountTrigger = screen.getByLabelText('Account')
    await waitFor(() => expect(accountTrigger.textContent).toContain('Alice (you)'))
    await pickOption(accountTrigger, 'Bob')
    await waitFor(() =>
      expect(accountUsage).toHaveBeenCalledWith(
        expect.objectContaining({ account_member_id: bob.id }),
      ),
    )

    aliceDeferred.resolve(usage(alice.id, 90))
    await new Promise((resolve) => setTimeout(resolve, 0))
    expect(screen.queryByText(/^90% used/)).toBeNull()

    bobDeferred.resolve(usage(bob.id, 40))
    expect(await screen.findByText(/^40% used/)).toBeTruthy()
  })
  test('says an old server reports no usage, and lets Refresh try again', async () => {
    seed()
    const accountUsage = vi.fn(async () => {
      throw new ApiError(404, 'account.usage: method not found', -32601)
    })
    const api = client({ accountUsage })
    render(<UsageSection client={api} />)
    await waitFor(() => expect(accountUsage).toHaveBeenCalledTimes(1))

    expect(
      await screen.findByText('This server does not report account usage. Update the server to see it.'),
    ).toBeTruthy()
    window.dispatchEvent(new Event('focus'))
    expect(accountUsage).toHaveBeenCalledTimes(1)

    fireEvent.click(screen.getByRole('button', { name: 'Refresh usage' }))
    await waitFor(() => expect(accountUsage).toHaveBeenCalledTimes(2))
  })


  test('reads a reset past a day in hours, as before logins', async () => {
    seed()
    const reset = new Date(Date.now() + 76 * 3_600_000).toISOString()
    render(<UsageSection client={client({ accountUsage: vi.fn(async () => usage(alice.id, 25, reset)) })} />)
    expect(await screen.findByText('25% used / resets in 76h')).toBeTruthy()
  })

  test('does not present an expired window as current', async () => {
    seed()
    const api = client({ accountUsage: vi.fn(async () => usage(alice.id, 99, '2020-01-01T00:00:00Z')) })
    render(<UsageSection client={api} />)

    expect(await screen.findByText('No current measured windows.')).toBeTruthy()
    expect(screen.queryByRole('progressbar', { name: /Claude Five hour usage/ })).toBeNull()
  })

  test('keeps the last values but marks them stale after transport failure', async () => {
    seed()
    const accountUsage = vi
      .fn()
      .mockResolvedValueOnce(usage(alice.id, 35))
      .mockRejectedValueOnce(new Error('connection closed'))
    const api = client({ accountUsage })
    render(<UsageSection client={api} />)
    expect(await screen.findByText(/^35% used/)).toBeTruthy()

    fireEvent.click(screen.getByRole('button', { name: 'Refresh usage' }))
    expect(await screen.findByText(/Stale: last values from the last successful check: connection closed/)).toBeTruthy()
    expect(screen.getByText(/^35% used/)).toBeTruthy()
  })

  test('opens the sign-in dialog in place for your own signed-out provider', async () => {
    seed()
    useStore.setState({ capabilities: { gateway: 'local', methods: ['*'], ws: ['terminal'] } })
    useSignInDialog.setState({ target: null })
    const signedOut: UsageResult = { account_member_id: alice.id, providers: [{ provider: 'claude', status: 'unauthenticated', windows: [], checked_at: '2026-09-18T10:00:00Z' }] }
    render(<UsageSection client={client({ accountUsage: vi.fn(async () => signedOut) })} />)
    fireEvent.click(await screen.findByRole('button', { name: 'Sign in again' }))
    expect(useSignInDialog.getState().target).toEqual({ agent: 'claude', mode: 'again' })
  })

  test('reads the usage again once the sign-in dialog closes', async () => {
    seed()
    useStore.setState({ capabilities: { gateway: 'local', methods: ['*'], ws: ['terminal'] } })
    useSignInDialog.setState({ target: null })
    const signedOut: UsageResult = { account_member_id: alice.id, providers: [{ provider: 'claude', status: 'unauthenticated', windows: [], checked_at: '2026-09-18T10:00:00Z' }] }
    const accountUsage = vi.fn(async (_: unknown) => signedOut)
    render(<UsageSection client={client({ accountUsage })} />)
    fireEvent.click(await screen.findByRole('button', { name: 'Sign in again' }))
    accountUsage.mockResolvedValue(usage(alice.id, 35))
    act(() => closeSignIn())
    expect(await screen.findByText(/^35% used/)).toBeTruthy()
    expect(accountUsage).toHaveBeenLastCalledWith({ refresh: true })
    expect(screen.queryByRole('button', { name: 'Sign in again' })).toBeNull()
  })
})
