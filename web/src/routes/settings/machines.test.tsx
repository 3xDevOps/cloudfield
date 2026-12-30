import { act, cleanup, fireEvent, render, screen, within } from '@testing-library/react'
import { ApiError, type Api } from '@/lib/api'
import type { Host, ServerCapacity } from '@/lib/types'
import { joinCommand } from '@/routes/settings/add-machine'
import { MachinesSection } from '@/routes/settings/machines'
import { useStore } from '@/store'
import { toRecord } from '@/store/runs'
import { alice, bob, otherWorkspace, run, serverInfo, workspace } from '@/test/fixtures'
import { atViewport } from '@/test/viewport'

const gib = 2 ** 30
const refusalText = 'scheduler: insufficient host memory headroom: 1288490188 available bytes; reserve 1717986918 bytes plus 536870912 bytes for this start and 0 bytes for starts in flight'

function full(over: Partial<ServerCapacity> = {}): ServerCapacity {
  return {
    memory_total_bytes: 16 * gib,
    memory_available_bytes: 2 * gib,
    memory_floor_bytes: 1.6 * gib,
    start_memory_bytes: 2 * gib,
    server_stall: 12.5,
    server_stall_limit: 10,
    host_stall: 3,
    host_stall_limit: 20,
    disks: [{ name: 'Cloudfield data filesystem', total_bytes: 500 * gib, free_bytes: 200 * gib, reserve_bytes: 25 * gib, save_band_bytes: 0, booked_bytes: 0 }],
    start_disk_bytes: 4 * gib,
    vms: { awake: 3, frozen: 1, paused: 2, saved: 5, stopped: 1, closed: 2 },
    last_launch_refusal: { at: '2026-11-27T10:00:00Z', op: 'launch', cause: 'memory', text: refusalText, run_id: 'run_1' },
    last_wake_refusal: { at: '2026-11-27T09:00:00Z', op: 'wake-auto', cause: 'stall', text: 'scheduler: the server stalled on memory for 12.5% of the last 60s', run_id: 'run_9' },
    day: [
      { kind: 'refusal', op: 'launch', cause: 'memory', count: 2, used_bytes: 10 * gib, idle_hour_bytes: 5 * gib, last_at: '2026-11-27T10:00:00Z' },
      { kind: 'wait-end', op: 'subsession', cause: 'started', count: 2, waited_seconds: 180, max_waited_seconds: 120, last_at: '2026-11-27T10:05:00Z' },
    ],
    fortnight: [
      { kind: 'refusal', op: 'launch', cause: 'memory', count: 4, used_bytes: 20 * gib, idle_hour_bytes: 5 * gib, last_at: '2026-11-27T10:00:00Z' },
      { kind: 'refusal', op: 'launch-retry', cause: 'memory', count: 1, used_bytes: 10 * gib, idle_hour_bytes: 5 * gib, last_at: '2026-11-26T10:00:00Z' },
      { kind: 'refusal', op: 'wake', cause: 'stall', count: 3, used_bytes: 10 * gib, idle_hour_bytes: 0, last_at: '2026-11-27T09:00:00Z' },
      { kind: 'refusal', op: 'wake-auto', cause: 'memory', count: 1, last_at: '2026-11-27T08:00:00Z' },
      { kind: 'wait', op: 'subsession', count: 6, last_at: '2026-11-27T10:00:00Z' },
      { kind: 'wait-end', op: 'subsession', cause: 'started', count: 4, waited_seconds: 600, max_waited_seconds: 300, last_at: '2026-11-27T10:05:00Z' },
      { kind: 'freeze', count: 1, available_bytes: gib, floor_bytes: 1.6 * gib, last_at: '2026-11-25T10:00:00Z' },
    ],
    ...over,
  }
}

function seed(member = alice) {
  useStore.setState({
    ...useStore.getInitialState(),
    info: { ...serverInfo, member },
    connection: 'live',
    hydrated: true,
    runs: { run_1: toRecord(run({ id: 'run_1', title: 'Fix the login page' })) },
    capabilities: { gateway: 'remote', methods: ['server.capacity'], ws: [] },
  }, true)
}

async function show(result: ServerCapacity | Error, ...who: Parameters<typeof seed>) {
  seed(...who)
  const serverCapacity = vi.fn(async () => {
    if (result instanceof Error) throw result
    return result
  })
  render(<MachinesSection client={{ serverCapacity }} />)
  await act(async () => {})
  return serverCapacity
}

describe('Machines', () => {
  afterEach(cleanup)

  test('a machine short of memory says a launch is refused, why the last ones were, and what was counted', async () => {
    await show(full())
    expect(screen.getByText("Memory is under the launch line and the server's memory stall is at its limit.")).toBeDefined()
    expect(screen.getByText('2.0 GiB available of 16.0 GiB. Starts still taking their memory raise the line, and waking a VM saved to disk needs the memory it saved.')).toBeDefined()
    expect(screen.getByRole('meter', { name: 'Memory available' }).getAttribute('aria-valuetext')).toBe('2.0\u00a0GiB free of 16.0\u00a0GiB; the launch line is 3.6\u00a0GiB')
    expect(screen.getByText(/12\.5%, at 10%, launches are refused/)).toBeDefined()
    expect(screen.getByText('200.0 GiB free of 500.0 GiB.')).toBeDefined()
    expect(screen.getByText('Frozen').nextElementSibling?.textContent).toBe('1')
    expect(screen.getByText('Asleep on disk').nextElementSibling?.textContent).toBe('5')
    expect(screen.getByText('Nothing kept').nextElementSibling?.textContent).toBe('1')
    expect(screen.getByText('A wake the server tried by itself')).toBeDefined()

    expect(screen.getByText(refusalText)).toBeDefined()
    expect(screen.getByRole('button', { name: 'Copy why the last launch was refused' })).toBeDefined()
    fireEvent.click(screen.getByRole('button', { name: 'Fix the login page' }))
    expect(useStore.getState().route).toEqual({ name: 'run', params: { runId: 'run_1' } })
    // A session this dashboard does not hold has no page to open: its id is text, not a link.
    expect(screen.getByText('run_9')).toBeDefined()
    expect(screen.queryByRole('button', { name: 'run_9' })).toBeNull()

    const summary = screen.getAllByRole('table')[0]
    const cells = (label: string) => within(summary).getByRole('rowheader', { name: new RegExp(label) }).parentElement!.querySelectorAll('td')
    expect([...cells('Launches refused')].map((td) => td.textContent)).toEqual(['2', '5'])
    expect([...cells('Subsessions that waited')].map((td) => td.textContent)).toEqual(['0', '6'])
    expect([...cells('Mean wait')].map((td) => td.textContent)).toEqual(['1m 30s', '2m 30s'])
    expect([...cells('Longest wait')].map((td) => td.textContent)).toEqual(['2m 00s', '5m 00s'])
    expect([...cells('idle over an hour')].map((td) => td.textContent)).toEqual(['50%', '25%'])
    expect([...cells('Wakes refused')].map((td) => td.textContent)).toEqual(['0', '4'])
    expect([...cells('tried by the server itself')].map((td) => td.textContent)).toEqual(['0', '1'])
    expect(screen.getByText('2 VMs of closed sessions still hold memory.')).toBeDefined()
    fireEvent.click(screen.getByRole('button', { name: 'All 7 counters' }))
    expect(screen.getByRole('rowheader', { name: 'refusal launch-retry memory' })).toBeDefined()
  })

  test('a disk says what is kept for memory saves and counts what is booked by writes under way', async () => {
    const disk = { name: 'Cloudfield data filesystem', total_bytes: 586 * gib, free_bytes: 52 * gib, reserve_bytes: 49 * gib, save_band_bytes: 29 * gib, booked_bytes: 3 * gib }
    // The writes are on the data filesystem, so Docker's keeps its own line. An older server sends neither figure.
    const docker = { name: 'Docker data-root', total_bytes: 100 * gib, free_bytes: 7 * gib, reserve_bytes: 5 * gib }
    await show(full({ memory_available_bytes: 12 * gib, server_stall: 0, disks: [disk, docker], start_disk_bytes: gib }))
    expect(screen.getByText('Cloudfield data filesystem is under the launch line only because of what writes under way have booked. Launch again once they end; what they write may still leave too little free, and this page then says how much.')).toBeDefined()
    expect(screen.getByText("52.0 GiB free of 586.0 GiB. 49.0 GiB is kept free: the 20.0 GiB reserve and 29.0 GiB for saving session VM memory to disk. 3.0 GiB is booked by the server's writes under way, such as a session that is starting, which raises the line until they end.")).toBeDefined()
    expect(screen.getByRole('meter', { name: 'Cloudfield data filesystem free' }).getAttribute('aria-valuetext')).toBe('52.0\u00a0GiB free of 586.0\u00a0GiB; the launch line is 53.0\u00a0GiB')
    expect(screen.getByText('Launch line 53.0 GiB: 49.0 GiB kept free, 3.0 GiB booked by writes under way, plus at least 1.0 GiB for the launch')).toBeDefined()
    expect(screen.getByText('Launch line 6.0 GiB: 5.0 GiB kept free plus at least 1.0 GiB for the launch')).toBeDefined()
    expect(screen.getByRole('meter', { name: 'Docker data-root free' }).getAttribute('aria-valuetext')).toBe('7.0\u00a0GiB free of 100.0\u00a0GiB; the launch line is 6.0\u00a0GiB')
    cleanup()
    await show(full({ memory_available_bytes: 12 * gib, server_stall: 0, disks: [{ ...disk, booked_bytes: 2 * gib }, docker], start_disk_bytes: gib }))
    expect(screen.getByText("Memory and every disk are above the launch line, and the server's memory stall is under its limit.")).toBeDefined()
    expect(screen.queryByText('Launch refused')).toBeNull()
  })

  test('a disk short of room says how much to free, and bookings beside it promise nothing', async () => {
    const disk = { name: 'Cloudfield data filesystem', total_bytes: 586 * gib, free_bytes: 40 * gib, reserve_bytes: 49 * gib, save_band_bytes: 29 * gib, booked_bytes: 2 * gib }
    const docker = { name: 'Docker data-root', total_bytes: 100 * gib, free_bytes: 7 * gib, reserve_bytes: 5 * gib, booked_bytes: 2 * gib }
    await show(full({ memory_available_bytes: 12 * gib, server_stall: 0, disks: [disk, docker], start_disk_bytes: gib }))
    expect(screen.getByText('Cloudfield data filesystem is under the launch line and Docker data-root is under the launch line only because of what writes under way have booked.')).toBeDefined()
    expect(screen.queryByText(/Launch again once they end/)).toBeNull()
    expect(screen.getByText("40.0 GiB free of 586.0 GiB. 49.0 GiB is kept free: the 20.0 GiB reserve and 29.0 GiB for saving session VM memory to disk. 2.0 GiB is booked by the server's writes under way, such as a session that is starting, which raises the line until they end. Free at least 10.0 GiB: close or delete sessions you no longer need.")).toBeDefined()
    expect(screen.getAllByText(/Free at least/)).toHaveLength(1)
    cleanup()
    await show(full({ disks: [disk], start_disk_bytes: gib }), bob)
    expect(screen.getByText(/Free at least 10.0 GiB: close or delete sessions you no longer need\.$/)).toBeDefined()
  })

  test('shows each measurement error verbatim', async () => {
    await show(full({
      memory_total_bytes: 0, memory_available_bytes: 0, memory_floor_bytes: 0, memory_error: 'open /proc/meminfo: permission denied',
      server_stall: undefined, host_stall: undefined, stall_error: 'read /sys/fs/cgroup/system.slice/memory.pressure: no such device',
      disks: [], disk_error: 'scheduler: host capacity unavailable: runtime filesystems and host memory: docker: Cannot connect to the Docker daemon',
    }))
    expect(screen.getByText('open /proc/meminfo: permission denied')).toBeDefined()
    expect(screen.getByText('read /sys/fs/cgroup/system.slice/memory.pressure: no such device')).toBeDefined()
    expect(screen.getByText(/Cannot connect to the Docker daemon/)).toBeDefined()
    expect(screen.getAllByText('Not measured: the error is below.')).toHaveLength(2)
    expect(screen.getByText('Memory and disk or the runtime could not be measured.')).toBeDefined()
  })

  test('a stall that could not be read is not known, and one the server does not measure is not claimed as checked', async () => {
    await show(full({ memory_available_bytes: 12 * gib, server_stall: undefined, stall_error: 'read memory.pressure: input/output error' }))
    expect(screen.getByText('Not known')).toBeDefined()
    expect(screen.getByText(/A memory stall could not be read\. If it is the server\u2019s own, every launch is refused/)).toBeDefined()
    expect(screen.queryByText('Fits')).toBeNull()
    cleanup()
    await show(full({ memory_available_bytes: 12 * gib, server_stall: undefined, stall_error: undefined }))
    expect(screen.getByText("Memory and every disk are above the launch line. The server's memory stall is not measured here, so it is not checked.")).toBeDefined()
    expect(screen.getByText('Fits')).toBeDefined()
  })

  test('a healthy machine with nothing counted says a launch fits and nothing happened', async () => {
    await show(full({ memory_available_bytes: 12 * gib, server_stall: 0, host_stall: 0, last_launch_refusal: undefined, last_wake_refusal: undefined, day: [], fortnight: [] }))
    expect(screen.getByText("Memory and every disk are above the launch line, and the server's memory stall is under its limit.")).toBeDefined()
    expect(screen.getAllByText('None in 14 days.')).toHaveLength(2)
    expect(screen.getByText('Nothing counted in 14 days')).toBeDefined()
    expect(screen.queryByRole('table')).toBeNull()
  })

  test('without run ids, as a member who is not a super admin gets it, names no session', async () => {
    const plain = full()
    delete plain.last_launch_refusal!.run_id
    delete plain.last_wake_refusal!.run_id
    await show(plain)
    expect(screen.getByText(refusalText)).toBeDefined()
    expect(screen.queryByRole('button', { name: 'Fix the login page' })).toBeNull()
    expect(screen.queryByText('Session')).toBeNull()
  })

  test('says when the disk check is off instead of listing no disk', async () => {
    await show(full({ memory_available_bytes: 12 * gib, server_stall: 0, disks: [], disk_unchecked: true }))
    expect(screen.getByText(/Not checked: the server was started with/).textContent).toBe('Not checked: the server was started with --min-free-disk negative, so no launch is refused for disk.')
    expect(screen.getByText(/Disk is not checked\./)).toBeDefined()
  })

  test('with the disk check off, still shows that the runtime could not be asked', async () => {
    await show(full({ memory_available_bytes: 12 * gib, server_stall: 0, disks: [], disk_unchecked: true, disk_error: 'runtime: Cannot connect to the Docker daemon' }))
    expect(screen.getByText(/Not checked: the server was started with/)).toBeDefined()
    expect(screen.getByText('runtime: Cannot connect to the Docker daemon')).toBeDefined()
    expect(screen.getByText('The container or VM runtime could not be asked.')).toBeDefined()
  })

  test('a failed read shows the error and reads again on Try again', async () => {
    const serverCapacity = await show(new Error('server.capacity: this server does not measure its machine'))
    expect(within(screen.getByRole('alert')).getByText('server.capacity: this server does not measure its machine')).toBeDefined()
    serverCapacity.mockResolvedValueOnce(full())
    fireEvent.click(screen.getByRole('button', { name: 'Try again' }))
    await act(async () => {})
    expect(screen.queryByRole('alert')).toBeNull()
    expect(screen.getByText(refusalText)).toBeDefined()
  })

  describe('rates per awake VM hour', () => {
    const vmCounters: ServerCapacity['fortnight'] = [
      { kind: 'freeze', op: 'thawed', count: 3, waited_seconds: 90, last_at: '2026-11-27T10:00:00Z' },
      { kind: 'save', op: 'working', count: 4, last_at: '2026-11-27T10:00:00Z' },
      { kind: 'save', op: 'idle', count: 9, last_at: '2026-11-27T10:00:00Z' },
      { kind: 'save', op: 'background', cause: 'idle-sleep', count: 6, last_at: '2026-11-27T10:00:00Z' },
      { kind: 'save', op: 'background', cause: 'memory', count: 2, last_at: '2026-11-27T10:00:00Z' },
    ]
    const row = (label: string) => within(screen.getAllByRole('table')[0]!).queryByRole('rowheader', { name: new RegExp(`^${label}`) })
    const cells = (label: string) => [...row(label)!.parentElement!.querySelectorAll('td')].map((td) => td.textContent)

    test('divides the counters by the awake VM hours, to two significant digits', async () => {
      await show(full({ day: vmCounters.slice(0, 2), fortnight: vmCounters, awake_vm_seconds_day: 7_200, awake_vm_seconds_fortnight: 360_000 }))
      expect(cells('Awake VM hours')).toEqual(['2 h', '100 h'])
      expect(cells('Seconds frozen per awake VM hour')).toEqual(['45', '0.9'])
      expect(cells('Saves of working VMs per awake VM hour')).toEqual(['2', '0.04'])
      expect(cells('Saves with a background shell running, per awake VM hour')).toEqual(['0', '0.08'])
      expect(cells('Of these, by the idle sleep')).toEqual(['0', '0.06'])
      expect(cells('Of these, by the memory guard')).toEqual(['0', '0.02'])
      expect(screen.getByText('By the memory brake, until thawed or saved. 3600 means frozen the whole hour.')).toBeDefined()
    })

    test('shows totals under labels without a rate when the server does not give the awake time', async () => {
      await show(full({ day: vmCounters, fortnight: vmCounters }))
      expect(cells('Awake VM hours')).toEqual(['–', '–'])
      expect(row('Seconds frozen per awake VM hour')).toBeNull()
      expect(cells('Seconds frozen')).toEqual(['90total', '90total'])
      expect(cells('Saves of working VMs')).toEqual(['4total', '4total'])
      expect(cells('Saves with a background shell running')).toEqual(['8total', '8total'])
      expect(screen.getByText('By the memory brake, until thawed or saved.')).toBeDefined()
      expect(screen.queryByText(/3600 means/)).toBeNull()
      expect(screen.getByText('Session VMs awake or frozen, summed. Until it is known, the rows below show totals.')).toBeDefined()
    })

    test('a day without awake time beside a fortnight with it had none: 0 h and zeros, not unknown', async () => {
      await show(full({ day: [], fortnight: vmCounters, awake_vm_seconds_fortnight: 360_000 }))
      expect(cells('Awake VM hours')).toEqual(['0 h', '100 h'])
      expect(cells('Seconds frozen per awake VM hour')).toEqual(['0', '0.9'])
      expect(cells('Saves of working VMs per awake VM hour')).toEqual(['0', '0.04'])
      expect(screen.getByText('Session VMs awake or frozen, summed.')).toBeDefined()
      expect(screen.queryByText(/Until it is known/)).toBeNull()
      expect(document.body.textContent).not.toMatch(/NaN|Infinity/)
    })

    test('says once in a column how many hours its rates are over when under one', async () => {
      await show(full({ day: vmCounters, fortnight: vmCounters, awake_vm_seconds_day: 1_440, awake_vm_seconds_fortnight: 7_200 }))
      expect(cells('Awake VM hours')).toEqual(['0.4 h', '2 h'])
      expect(cells('Seconds frozen per awake VM hour')).toEqual(['230rate from 0.4 h', '45'])
      const hidden = row('Saves of working VMs per awake VM hour')!.parentElement!.querySelector('td .sr-only')
      expect(hidden?.textContent).toBe('rate from 0.4 h')
    })

    test('a time that rounds to one hour is not called under one', async () => {
      await show(full({ day: vmCounters, fortnight: vmCounters, awake_vm_seconds_day: 3_590, awake_vm_seconds_fortnight: 7_200 }))
      expect(cells('Awake VM hours')).toEqual(['1 h', '2 h'])
      expect(cells('Seconds frozen per awake VM hour')).toEqual(['90', '45'])
    })

    test('a server whose sessions are containers gets no VM rows', async () => {
      const refusals = full().fortnight.filter((c) => c.kind !== 'freeze')
      await show(full({ fortnight: refusals }))
      expect(row('Launches refused')).not.toBeNull()
      expect(row('Awake VM hours')).toBeNull()
      expect(row('Seconds frozen')).toBeNull()
    })

    test('an empty fortnight still says nothing was counted', async () => {
      await show(full({ day: [], fortnight: [], awake_vm_seconds_day: 3_600, awake_vm_seconds_fortnight: 36_000 }))
      expect(screen.getByText('Nothing counted in 14 days')).toBeDefined()
      expect(screen.queryByText('Awake VM hours')).toBeNull()
    })
  })
})

describe('Machines with hosts', () => {
  afterEach(cleanup)

  const fingerprint = 'SHA256:qcY8vT1cWm2kL0bQ9xYfZp3RjN7uDsE4aHgK6tVwX5o'
  function host(over: Partial<Host> = {}): Host {
    return {
      id: 'host-0123456789',
      name: 'build-box',
      fingerprint,
      mode: 'joined',
      session_cap: 0,
      release: 'v0.11.0',
      protocol: 1,
      link: 'connected',
      round_trip_ms: 2.4,
      report: {
        mem_total_bytes: 64 * gib, mem_available_bytes: 48 * gib, mem_floor_bytes: 4 * gib, stall_avg60: 0, stall_measured: true,
        disk_total_bytes: 1000 * gib, disk_free_bytes: 800 * gib, disk_floor_bytes: 50 * gib,
        cpu_count: 16, load1: 0.5, vms_awake: 0, vms_paused: 0, vms_frozen: 0, vms_saved: 0, kvm: true,
      },
      report_at: '2026-11-27T10:00:00Z',
      joined_at: '2026-11-27T09:00:00Z',
      home_allowed: true,
      workspaces: [workspace.id, otherWorkspace.id],
      ...over,
    }
  }

  /** A server that keeps what it was told, so the read after a change returns it. */
  function hostsClient(start: Host[]) {
    let hosts = start
    const change = (id: string, over: Partial<Host>) => {
      hosts = hosts.map((h) => (h.id === id ? { ...h, ...over } : h))
      return hosts.find((h) => h.id === id)!
    }
    return {
      serverCapacity: vi.fn(async () => full()),
      hostList: vi.fn<Api['hostList']>(async () => ({ hosts, server_name: 'Main machine' })),
      hostJoinCode: vi.fn<Api['hostJoinCode']>(async (address) => ({ code: 'srv-secret', address: address ?? 'main:2222', expires_at: '2026-11-27T10:30:00Z' })),
      hostSet: vi.fn<Api['hostSet']>(async (id, over) => change(id, over)),
      hostRemove: vi.fn<Api['hostRemove']>(async (id) => {
        hosts = hosts.filter((h) => h.id !== id)
        return {}
      }),
      hostWorkspaceSet: vi.fn<Api['hostWorkspaceSet']>(async (id, ws, allowed) => {
        const now = hosts.find((h) => h.id === id)!.workspaces ?? []
        return change(id, { workspaces: allowed ? [...now, ws] : now.filter((w) => w !== ws) })
      }),
      hostMemberSet: vi.fn<Api['hostMemberSet']>(async (id, allowed) => change(id, { home_allowed: allowed })),
    }
  }

  /** The page without what differs between two renders of it: generated ids and the time of the read. */
  const page = () => document.body.innerHTML.replace(/_r_\w+_/g, 'id').replace(/(datetime|title)="[^"]*"/g, '$1=""')

  const features = ['machines', 'machine-management']
  async function showHosts(client: ReturnType<typeof hostsClient>, member = alice, methods = ['server.capacity', 'host.list'], offered = features) {
    seed()
    useStore.setState({
      identityKey: member.id,
      info: { ...serverInfo, member, features: offered },
      capabilities: { gateway: 'remote', methods, ws: [] },
      workspaces: { [workspace.id]: workspace, [otherWorkspace.id]: otherWorkspace },
    })
    render(<MachinesSection client={client} />)
    await act(async () => {})
  }

  const unfold = (name: string) => fireEvent.click(within(screen.getByRole('region', { name })).getByRole('button', { name: new RegExp(`^${name}`) }))

  test('with no host the page is exactly today’s', async () => {
    await show(full())
    const today = page()
    cleanup()
    const client = hostsClient([])
    await showHosts(client)
    expect(client.hostList).toHaveBeenCalled()
    expect(page()).toBe(today)
    expect(screen.getByRole('heading', { name: "The server's machine" })).toBeDefined()
    expect(screen.getByText("Memory is under the launch line and the server's memory stall is at its limit.")).toBeDefined()
    expect(screen.getByRole('meter', { name: 'Memory available' }).getAttribute('aria-valuetext')).toBe('2.0\u00a0GiB free of 16.0\u00a0GiB; the launch line is 3.6\u00a0GiB')
  })

  test('a server without hosts, behind a gateway that lists every method, shows today\u2019s page', async () => {
    await show(full())
    const today = page()
    cleanup()
    const client = hostsClient([])
    client.hostList.mockRejectedValue(new Error('host.list: method not found: host.list'))
    await showHosts(client)
    useStore.setState({ capabilities: { gateway: 'remote', methods: ['*'], ws: [] } })
    await act(async () => {})
    expect(client.hostList).toHaveBeenCalled()
    expect(page()).toBe(today)
  })

  test('a wildcard gateway can list machines without offering the super admin unsupported changes', async () => {
    await showHosts(hostsClient([host()]), alice, ['*'], ['machines'])
    expect(screen.getByRole('region', { name: 'build-box' })).toBeDefined()
    expect(screen.queryByText(/If the main machine goes down/)).toBeNull()
    expect(screen.queryByRole('button', { name: 'Add machine…' })).toBeNull()
    expect(screen.queryByRole('button', { name: 'Rename' })).toBeNull()
    expect(screen.queryByRole('button', { name: 'Remove…' })).toBeNull()
  })

  test('the main machine and the effect of losing it appear before joined machines', async () => {
    await showHosts(hostsClient([host()]), bob)
    const warning = screen.getByText('If the main machine goes down, the dashboard stops working. Joined machines pause their sessions until they reconnect.')
    expect(warning.compareDocumentPosition(screen.getByRole('region', { name: 'build-box' })) & Node.DOCUMENT_POSITION_FOLLOWING).toBeTruthy()
    expect(screen.getByText('This server is the main machine.')).toBeDefined()
    await act(async () => useStore.setState({ linkStatus: {
      server_configured: true, linked: true, addr: 'lab:2222', user: 'bob', repo: '', active: 'lab',
      links: [{ name: 'other', addr: 'other:2222' }, { name: 'lab', addr: 'lab:2222' }],
    } }))
    expect(screen.getByText('Main machine · lab')).toBeDefined()
  })

  test('a super admin compares the fingerprint, turns a joined host on, sets its cap and workspaces, and removes it', async () => {
    const client = hostsClient([host()])
    await showHosts(client)
    expect(screen.getByRole('heading', { name: 'Main machine' })).toBeDefined()
    const card = within(screen.getByRole('region', { name: 'build-box' }))
    expect(card.getByText('Compare it with the one the join command printed, then turn the machine on.')).toBeDefined()
    expect(card.getByText(fingerprint)).toBeDefined()
    // Nothing but the mode and Remove acts on a host whose fingerprint nobody compared.
    expect(card.getByRole('switch', { name: 'Run my sessions on this machine' }).hasAttribute('disabled')).toBe(true)
    expect((card.getByLabelText('Session limit') as HTMLInputElement).disabled).toBe(true)
    expect(card.getByRole('checkbox', { name: 'main-repo' }).hasAttribute('disabled')).toBe(true)

    fireEvent.click(card.getByRole('radio', { name: 'Only when picked' }))
    const dialog = within(screen.getByRole('dialog', { name: 'Is this build-box?' }))
    expect(dialog.getByText(fingerprint)).toBeDefined()
    expect(client.hostSet).not.toHaveBeenCalled()
    expect(dialog.getByText('The administrator of that machine can read the logins of the sessions it runs.')).toBeDefined()
    fireEvent.click(dialog.getByRole('button', { name: 'They match: turn on' }))
    await act(async () => {})
    expect(client.hostSet).toHaveBeenCalledWith('host-0123456789', { mode: 'named' })
    expect(card.getByRole('radio', { name: 'Only when picked' }).getAttribute('aria-checked')).toBe('true')

    // Later changes of mode save at once.
    fireEvent.click(card.getByRole('radio', { name: 'Off' }))
    await act(async () => {})
    expect(client.hostSet).toHaveBeenLastCalledWith('host-0123456789', { mode: 'off' })
    expect(screen.queryByRole('dialog')).toBeNull()

    fireEvent.change(card.getByLabelText('Session limit'), { target: { value: '3' } })
    fireEvent.click(card.getByRole('button', { name: 'Save' }))
    await act(async () => {})
    expect(client.hostSet).toHaveBeenLastCalledWith('host-0123456789', { session_cap: 3 })

    fireEvent.click(card.getByRole('checkbox', { name: 'main-repo' }))
    await act(async () => {})
    expect(client.hostWorkspaceSet).toHaveBeenCalledWith('host-0123456789', workspace.id, false)
    expect(card.getByRole('checkbox', { name: 'main-repo' }).getAttribute('aria-checked')).toBe('false')

    fireEvent.click(card.getByRole('switch', { name: 'Run my sessions on this machine' }))
    await act(async () => {})
    expect(client.hostMemberSet).toHaveBeenCalledWith('host-0123456789', false)

    fireEvent.click(card.getByRole('button', { name: 'Remove…' }))
    const remove = within(screen.getByRole('dialog', { name: 'Remove build-box?' }))
    expect(remove.getByText(/Nothing on that machine is erased/)).toBeDefined()
    fireEvent.click(remove.getByRole('button', { name: 'Remove machine' }))
    await act(async () => {})
    expect(client.hostRemove).toHaveBeenCalledWith('host-0123456789', false)
    expect(screen.queryByRole('region', { name: 'build-box' })).toBeNull()
  })

  test('a member who is not a super admin sees the host and their own switch, no admin control', async () => {
    const client = hostsClient([host({ mode: 'named', session_cap: 2, workspaces: undefined })])
    await showHosts(client, bob)
    // A machine that is well starts closed.
    expect(screen.queryByRole('switch', { name: 'Run my sessions on this machine' })).toBeNull()
    unfold('build-box')
    const card = within(screen.getByRole('region', { name: 'build-box' }))
    expect(card.queryByRole('radiogroup')).toBeNull()
    expect(card.queryByRole('button', { name: 'Remove…' })).toBeNull()
    expect(card.queryByText('Workspaces')).toBeNull()
    expect(card.queryByRole('spinbutton')).toBeNull()
    expect(card.getAllByText('Only when picked')[0]).toBeDefined()
    fireEvent.click(card.getByRole('switch', { name: 'Run my sessions on this machine' }))
    await act(async () => {})
    expect(client.hostMemberSet).toHaveBeenCalledWith('host-0123456789', false)

    cleanup()
    await showHosts(hostsClient([host()]), bob)
    const joined = within(screen.getByRole('region', { name: 'build-box' }))
    expect(joined.getByText('A super admin compares it with the one the join command printed, then turns the machine on.')).toBeDefined()
    expect(joined.getAllByText('Not checked yet')).toHaveLength(1)
  })

  test('shows link trouble, a missing report, an old release and why VMs cannot run, as they are', async () => {
    const client = hostsClient([
      host({ name: 'gone-box', mode: 'on', link: 'unreachable', link_since: '2026-11-27T09:30:00Z', round_trip_ms: undefined, report: undefined, needs_update: true, refusal: 'host protocol 0 is below this server\'s minimum 1', refusal_at: '2026-11-27T09:31:00Z' }),
      host({ id: 'host-abcdefghij', name: 'twin-box', mode: 'off', second_connection_at: '2026-11-27T09:59:00Z', report: { ...host().report!, kvm: false, vm_host_error: 'open /dev/kvm: no such file or directory' } }),
    ])
    await showHosts(client)
    const gone = within(screen.getByRole('region', { name: 'gone-box' }))
    expect(gone.getByText(/Unreachable since/)).toBeDefined()
    expect(gone.getByText('No report')).toBeDefined()
    expect(gone.getByText(/Not current: the last report arrived/)).toBeDefined()
    expect(gone.queryByRole('meter')).toBeNull()
    expect(gone.getByText('Needs update')).toBeDefined()
    expect(gone.getByRole('alert').textContent).toBe('host protocol 0 is below this server\'s minimum 1')
    // Both have a problem to read, or are folded: the one that is well is.
    unfold('twin-box')
    const twin = within(screen.getByRole('region', { name: 'twin-box' }))
    expect(twin.getByRole('alert').textContent).toMatch(/^Another machine connected with this machine's key .*; the main machine closed it\.$/)
    expect(twin.getByText('open /dev/kvm: no such file or directory')).toBeDefined()
    expect(twin.getByText('Round trip 2.4 ms.')).toBeDefined()
    expect(twin.getByRole('meter', { name: 'Memory available on twin-box' }).getAttribute('aria-valuetext')).toBe('48.0\u00a0GiB free of 64.0\u00a0GiB; kept free 4.0\u00a0GiB')
  })

  test('reading the machine after the hosts keeps an open fingerprint check', async () => {
    const client = hostsClient([host()])
    let answer: (r: ServerCapacity) => void = () => {}
    client.serverCapacity.mockImplementation(() => new Promise<ServerCapacity>((resolve) => { answer = resolve }))
    await showHosts(client)
    fireEvent.click(screen.getByRole('radio', { name: 'On' }))
    expect(screen.getByRole('dialog', { name: 'Is this build-box?' })).toBeDefined()
    await act(async () => answer(full()))
    expect(screen.getByText("Memory is under the launch line and the server's memory stall is at its limit.")).toBeDefined()
    expect(screen.getByRole('dialog', { name: 'Is this build-box?' })).toBeDefined()
  })

  test('a failed read of an empty host list leaves the page as it was', async () => {
    const client = hostsClient([])
    await showHosts(client)
    client.hostList.mockRejectedValue(new Error('host.list: connection reset'))
    // A reconnect reads again at once.
    await act(async () => useStore.setState({ connection: 'offline' }))
    await act(async () => useStore.setState({ connection: 'live' }))
    expect(client.hostList).toHaveBeenCalledTimes(2)
    expect(screen.getByRole('heading', { name: "The server's machine" })).toBeDefined()
  })

  test('says the hosts are as last read when the server is not connected', async () => {
    await showHosts(hostsClient([host({ mode: 'on' })]))
    await act(async () => useStore.setState({ connection: 'offline' }))
    expect(screen.getByRole('status').textContent).toMatch(/^Not connected to the main machine, so the machines below are as read /)
    expect(screen.getByRole('region', { name: 'build-box' })).toBeDefined()
  })

  test('a refused change shows the server’s error', async () => {
    const client = hostsClient([host({ mode: 'on' })])
    client.hostWorkspaceSet.mockRejectedValueOnce(new Error('host.workspace.set: permission denied: super admin only'))
    await showHosts(client)
    unfold('build-box')
    fireEvent.click(screen.getByRole('checkbox', { name: 'docs-site' }))
    await act(async () => {})
    expect(screen.getByRole('alert').textContent).toBe('host.workspace.set: permission denied: super admin only')
    expect(screen.getByRole('checkbox', { name: 'docs-site' }).getAttribute('aria-checked')).toBe('true')
  })

  test('a machine with sessions names them, and gives up unsaved work only after a second answer', async () => {
    const client = hostsClient([host({ mode: 'off', sessions: 3, takes_none: 'Takes no new session: it has no free disk.', link: 'unreachable', link_since: '2026-11-27T09:30:00Z' })])
    client.hostRemove.mockRejectedValueOnce(new ApiError(409, '3 sessions could not be saved', -32002, { reason: 'unsaved_sessions' }))
    await showHosts(client)
    const machine = { id: 'host-0123456789', name: 'build-box', state: 'unreachable' } as const
    act(() => useStore.setState({ runs: {
      run_1: toRecord(run({ id: 'run_1', title: 'Fix the login page', machine, sandbox: { state: 'awake' } })),
      run_2: toRecord(run({ id: 'run_2', title: 'Released session', machine, sandbox: { state: 'none' } })),
      run_3: toRecord(run({ id: 'run_3', title: 'Ended session', machine, status: 'completed', sandbox: { state: 'none' } })),
    } }))
    const card = within(screen.getByRole('region', { name: 'build-box' }))
    expect(card.getByText('Fix the login page')).toBeDefined()
    expect(card.queryByText('Released session')).toBeNull()
    expect(card.queryByText('Ended session')).toBeNull()
    expect(card.getByText('Off, 3 sessions left')).toBeDefined()
    expect(card.getByText('Takes no new session: it has no free disk.')).toBeDefined()
    expect(card.getByText('And 2 in workspaces you do not reach.')).toBeDefined()
    fireEvent.click(card.getByRole('button', { name: 'Remove…' }))
    const dialog = within(screen.getByRole('dialog', { name: 'Remove build-box?' }))
    expect(dialog.queryByRole('button', { name: 'Remove anyway' })).toBeNull()
    fireEvent.click(dialog.getByRole('button', { name: 'Remove machine' }))
    await act(async () => {})
    expect(dialog.getByRole('alert').textContent).toBe('3 sessions could not be saved')
    fireEvent.click(dialog.getByRole('button', { name: 'Remove anyway' }))
    await act(async () => {})
    expect(client.hostRemove).toHaveBeenLastCalledWith('host-0123456789', true)
  })

  test.each(['unsaved_sessions', 'machine_running'])('polling while removal turns off new sessions keeps the %s refusal', async (reason) => {
    const machine = host({ mode: 'on', sessions: 1 })
    const client = hostsClient([machine])
    const pending = Promise.withResolvers<Awaited<ReturnType<Api['hostRemove']>>>()
    client.hostRemove.mockReturnValueOnce(pending.promise)
    await showHosts(client)
    unfold(machine.name)
    fireEvent.click(screen.getByRole('button', { name: 'Remove…' }))
    fireEvent.click(screen.getByRole('button', { name: 'Remove machine' }))

    const poll = async (mode: Host['mode']) => {
      client.hostList.mockResolvedValueOnce({ hosts: [{ ...machine, mode }] })
      await act(async () => useStore.setState({ connection: 'offline' }))
      await act(async () => useStore.setState({ connection: 'live' }))
    }
    await poll('off')
    expect(screen.getByRole('button', { name: 'Remove machine' }).getAttribute('aria-busy')).toBe('true')
    await act(async () => pending.reject(new ApiError(409, 'Removal refused', -32002, { reason })))
    await poll('on')
    expect(screen.getByRole('alert').textContent).toBe('Removal refused')
    expect(screen.getByRole('button', { name: 'Remove anyway' }).hasAttribute('disabled')).toBe(reason === 'machine_running')
    if (reason === 'machine_running') expect(screen.getByRole('checkbox', { name: /powered off/, checked: false })).toBeDefined()
  })

  test.each(['Cancel', 'Escape', 'another session arrives'])('a refusal no longer authorizes discarding work after %s', async (exit) => {
    const machine = host({ mode: 'off', link: 'unreachable', sessions: 1 })
    const client = hostsClient([machine])
    client.hostRemove.mockRejectedValueOnce(new ApiError(409, 'Could not save the session', -32002, { reason: 'unsaved_sessions' }))
    await showHosts(client)
    const click = (name: string) => fireEvent.click(screen.getByRole('button', { name }))
    click('Remove…')
    await act(async () => click('Remove machine'))
    expect(screen.getByRole('button', { name: 'Remove anyway' })).toBeDefined()
    if (exit === 'another session arrives') {
      client.hostList.mockResolvedValueOnce({ hosts: [{ ...machine, sessions: 2 }] })
      await act(async () => useStore.setState({ connection: 'offline' }))
      await act(async () => useStore.setState({ connection: 'live' }))
    } else {
      if (exit === 'Escape') fireEvent.keyDown(document, { key: 'Escape' })
      else click('Cancel')
      expect(screen.queryByRole('dialog')).toBeNull()
    }
    if (!screen.queryByRole('dialog')) click('Remove…')
    expect(screen.queryByRole('button', { name: 'Remove anyway' })).toBeNull()
    await act(async () => click('Remove machine'))
    expect(client.hostRemove).toHaveBeenLastCalledWith(machine.id, false)
  })

  test('giving up unsaved work and confirming the machine is powered off need separate answers each time', async () => {
    const machine = host({ mode: 'off', link: 'unreachable', sessions: 1 })
    const client = hostsClient([machine])
    await showHosts(client)
    const click = (name: string) => fireEvent.click(screen.getByRole('button', { name }))
    const name = 'I’ve powered off this machine and won’t resume its old VMs.'
    for (const cancel of [true, false]) {
      client.hostRemove
        .mockRejectedValueOnce(new ApiError(409, 'Could not save the session', -32002, { reason: 'unsaved_sessions' }))
        .mockRejectedValueOnce(new ApiError(409, 'The machine may still be running', -32002, { reason: 'machine_running' }))
      click('Remove…')
      expect(screen.queryByRole('checkbox', { name })).toBeNull()
      await act(async () => click('Remove machine'))
      expect(client.hostRemove).toHaveBeenLastCalledWith(machine.id, false)
      await act(async () => click('Remove anyway'))
      expect(client.hostRemove).toHaveBeenLastCalledWith(machine.id, true)
      expect(screen.getByRole('alert').textContent).toBe('The machine may still be running')
      const check = screen.getByRole('checkbox', { name, checked: false })
      expect(screen.getByRole('button', { name: 'Remove anyway' }).hasAttribute('disabled')).toBe(true)
      fireEvent.click(check)
      await act(async () => click(cancel ? 'Cancel' : 'Remove anyway'))
    }
    expect(client.hostRemove).toHaveBeenCalledTimes(5)
    expect(client.hostRemove).toHaveBeenLastCalledWith(machine.id, true, true)
  })

  test.each(['visible', 'pending'])('a new super admin cannot see the previous admin’s %s join code', async (state) => {
    const client = hostsClient([])
    const pending = Promise.withResolvers<Awaited<ReturnType<Api['hostJoinCode']>>>()
    if (state === 'pending') client.hostJoinCode.mockReturnValueOnce(pending.promise)
    await showHosts(client, alice, ['server.capacity', 'host.list', 'host.join_code'])
    fireEvent.click(screen.getByRole('button', { name: 'Add machine…' }))
    await act(async () => fireEvent.click(screen.getByRole('button', { name: 'Make a join code' })))
    expect(client.hostJoinCode).toHaveBeenCalledOnce()
    if (state === 'visible') expect(screen.getByText('srv-secret')).toBeDefined()
    await act(async () => useStore.setState({ identityKey: bob.id, info: { ...serverInfo, features, member: { ...bob, role: 'super_admin' } } }))
    await act(async () => pending.resolve({ code: 'srv-secret', address: 'main:2222', expires_at: '2026-11-27T10:30:00Z' }))
    expect(screen.queryByText('srv-secret')).toBeNull()
    expect(screen.queryByRole('dialog')).toBeNull()
    expect(screen.getByRole('button', { name: 'Add machine…' })).toBeDefined()
  })

  test('the default dialog offers the address form and the original three join steps', async () => {
    vi.stubEnv('NEXT_PUBLIC_CLOUDFIELD_AGENT_GUIDES', undefined)
    onTestFinished(() => { vi.unstubAllEnvs() })
    const client = hostsClient([])
    await showHosts(client, alice, ['server.capacity', 'host.list', 'host.join_code'])
    fireEvent.click(screen.getByRole('button', { name: 'Add machine…' }))
    const dialog = within(screen.getByRole('dialog'))
    expect(dialog.queryByLabelText('Prompt')).toBeNull()
    expect(dialog.queryByRole('link')).toBeNull()
    expect(dialog.getByLabelText('Address of the main machine')).toBeDefined()
    expect(client.hostJoinCode).not.toHaveBeenCalled()
    await act(async () => fireEvent.click(dialog.getByRole('button', { name: 'Make a join code' })))
    expect(client.hostJoinCode).toHaveBeenCalledExactlyOnceWith(undefined)
    expect(dialog.getAllByRole('listitem')).toHaveLength(3)
    expect(dialog.getByText('Paste this code when it asks:')).toBeDefined()
  })

  test('the join code dialog opens on a phone without focusing the address field', async () => {
    vi.stubEnv('NEXT_PUBLIC_CLOUDFIELD_AGENT_GUIDES', '1')
    onTestFinished(() => { vi.unstubAllEnvs() })
    atViewport(390, { pointer: 'coarse' })
    await showHosts(hostsClient([]), alice, ['server.capacity', 'host.list', 'host.join_code'])
    fireEvent.click(screen.getByRole('button', { name: 'Add machine…' }))
    expect(document.activeElement).not.toBe(screen.getByLabelText('Address of the main machine'))
  })

  test('the machine steps show the active server ID with Edge off', async () => {
    vi.stubEnv('NEXT_PUBLIC_CLOUDFIELD_AGENT_GUIDES', '1')
    onTestFinished(() => { vi.unstubAllEnvs() })
    const client = hostsClient([])
    await showHosts(client, alice, ['server.capacity', 'host.list', 'host.join_code', 'server.edge'])
    const edge = { server_id: 'sample-server', edge_url: '', owner: null, connected: false, claimed: false }
    act(() => useStore.getState().setEdge(edge, alice.id))
    fireEvent.click(screen.getByRole('button', { name: 'Add machine…' }))
    const dialog = within(screen.getByRole('dialog'))
    expect(dialog.getByText(edge.server_id)).toBeDefined()
    expect(dialog.getByLabelText('Prompt').textContent).not.toContain(edge.server_id)
    expect(dialog.queryByText(/Settings → Remote access/)).toBeNull()
    await act(async () => fireEvent.click(dialog.getByRole('button', { name: 'Make a join code' })))
    expect(dialog.getByText(edge.server_id)).toBeDefined()
    act(() => useStore.getState().setEdgeError('offline'))
    expect(dialog.queryByText(edge.server_id)).toBeNull()
    act(() => useStore.getState().setEdge(edge, bob.id))
    expect(dialog.queryByText(edge.server_id)).toBeNull()
  })

  test('a super admin adds a machine on a server with none, and a member cannot', async () => {
    vi.stubEnv('NEXT_PUBLIC_CLOUDFIELD_AGENT_GUIDES', '1')
    onTestFinished(() => { vi.unstubAllEnvs() })
    const methods = ['server.capacity', 'host.list', 'host.join_code']
    const client = hostsClient([])
    client.hostJoinCode.mockResolvedValueOnce({ code: 'srv-secret', address: 'server.example:2222', expires_at: '2026-11-27T10:30:00Z', machines_off: 'Turn on two settings, then restart it. Run `sudo cfd-server config set a true`, `sudo cfd-server config set b true` there.' })
    await showHosts(client, bob, methods)
    expect(screen.queryByRole('button', { name: 'Add machine…' })).toBeNull()
    cleanup()
    await showHosts(client, alice, methods)
    fireEvent.click(screen.getByRole('button', { name: 'Add machine…' }))
    const dialog = within(screen.getByRole('dialog', { name: 'Add a machine' }))
    const warning = dialog.getByText(/Add only machines you control/)
    const agent = dialog.getByRole('region', { name: 'Ask your coding agent' })
    const manual = dialog.getByRole('heading', { name: 'Set up the machine yourself' })
    expect(warning.compareDocumentPosition(agent)).toBe(Node.DOCUMENT_POSITION_FOLLOWING)
    expect(agent.compareDocumentPosition(manual)).toBe(Node.DOCUMENT_POSITION_FOLLOWING)
    expect(within(agent).getByText(/Paste this into your coding agent/)).toBeDefined()
    const docs = 'https://github.com/cloudfield-ai/cloudfield/blob/main/docs'
    expect(dialog.getByRole('link', { name: /Open the full guide/ }).getAttribute('href')).toBe(`${docs}/add-machine.md`)
    const steps = dialog.getAllByRole('listitem')
    expect(steps).toHaveLength(5)
    expect(manual.compareDocumentPosition(steps[0])).toBe(Node.DOCUMENT_POSITION_FOLLOWING)
    expect(within(steps[0]).getByRole('link', { name: 'back up Cloudfield' }).getAttribute('href')).toBe(`${docs}/server-recovery.md#back-up-a-stopped-server`)
    expect(within(steps[0]).getByRole('link', { name: 'check the server settings' }).getAttribute('href')).toBe(`${docs}/machines.md#before-you-start`)
    expect(dialog.getByText(/server ID in Settings → Remote access/)).toBeDefined()
    expect(within(steps[2]).getByText(/Make a join code/)).toBeDefined()
    expect(dialog.getByText(/only if the fingerprints match exactly/)).toBeDefined()
    const address = within(steps[2]).getByLabelText('Address of the main machine')
    expect(document.activeElement).toBe(address)
    fireEvent.change(address, { target: { value: 'server.example:2222' } })
    const prompt = 'Follow https://cloudfield.ai/add-machine.md to add a machine with me.\nStop and tell me if you can’t read it all. I’ll enter the code and check the fingerprint.'
    expect(dialog.getByLabelText('Prompt').textContent).toBe(prompt)
    const writeText = vi.fn(async () => {})
    vi.stubGlobal('navigator', { ...navigator, clipboard: { writeText } })
    onTestFinished(() => { vi.unstubAllGlobals() })
    await act(async () => fireEvent.click(dialog.getByRole('button', { name: 'Copy machine prompt' })))
    expect(writeText).toHaveBeenCalledExactlyOnceWith(prompt)
    expect(within(agent).getByRole('button', { name: 'Copied' })).toBeDefined()
    expect(client.hostJoinCode).not.toHaveBeenCalled()
    expect(client.hostSet).not.toHaveBeenCalled()
    fireEvent.click(screen.getByRole('button', { name: 'Make a join code' }))
    await act(async () => {})
    expect(client.hostJoinCode).toHaveBeenCalledExactlyOnceWith('server.example:2222')
    expect(dialog.queryByLabelText('Prompt')).toBeNull()
    expect(dialog.queryByRole('button', { name: 'Copied' })).toBeNull()
    expect(writeText).toHaveBeenCalledOnce()
    const remaining = dialog.getAllByRole('listitem')
    expect(remaining).toHaveLength(2)
    expect(within(remaining[0]).getByText('4')).toBeDefined()
    expect(within(remaining[0]).getByText(/server ID.*no if it differs/)).toBeDefined()
    expect(within(remaining[0]).getByText(/sudo cloudfield-server host join server\.example:2222$/)).toBeDefined()
    expect(within(remaining[0]).getByText('srv-secret')).toBeDefined()
    expect(within(remaining[1]).getByText('5')).toBeDefined()
    expect(within(remaining[1]).getByText(/compare the fingerprint.*only if they match exactly/)).toBeDefined()
    expect(screen.getByText('Turn on two settings, then restart it.')).toBeDefined()
    expect(screen.getByText(/^sudo cfd-server config set a true\s+sudo cfd-server config set b true\s+sudo systemctl restart cloudfield-server$/)).toBeDefined()
    fireEvent.click(screen.getByRole('button', { name: 'Done' }))
    expect(screen.queryByText('srv-secret')).toBeNull()
  })

  test('the join command pins a release and nothing else', () => {
    expect(joinCommand('[2001:db8::1]:2222', 'dev')).toContain("host join '[2001:db8::1]:2222'")
    expect(joinCommand('a:2222', 'v0.11.0-nightly.233 (60eac5d)')).toContain('--role none --version v0.11.0-nightly.233 && sudo')
    expect(joinCommand('a:2222', 'dev')).toContain('--role none && sudo')
  })

  test('machines with a problem come first and open, above the main machine', async () => {
    const client = hostsClient([
      host({ id: 'h1', name: 'fine-box', mode: 'on', sessions: 2 }),
      host({ id: 'h2', name: 'full-box', mode: 'on', takes_none: 'Takes no new session: its disk is full.' }),
    ])
    await showHosts(client)
    const names = screen.getAllByRole('heading', { level: 3 }).map((heading) => heading.textContent)
    expect(names.slice(0, 2)).toEqual(['full-boxOn, disk fullNo new sessions', 'fine-boxOn / 2 sessionsConnected'])
    expect(names.indexOf('Main machine')).toBeGreaterThan(1)
    expect(screen.getByText('Takes no new session: its disk is full.')).toBeDefined()
    expect(screen.queryByText('2 sessions on this machine.')).toBeNull()
  })

  test('a fingerprint that differs leads from the check to the removal', async () => {
    await showHosts(hostsClient([host()]))
    fireEvent.click(screen.getByRole('radio', { name: 'On' }))
    fireEvent.click(within(screen.getByRole('dialog', { name: 'Is this build-box?' })).getByRole('button', { name: 'Remove machine…' }))
    expect(screen.getByRole('dialog', { name: 'Remove build-box?' })).toBeDefined()
  })
})
