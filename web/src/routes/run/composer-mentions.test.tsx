import { act, fireEvent, render, screen, waitFor, within } from '@testing-library/react'
import userEvent from '@testing-library/user-event'
import { createRef, useRef } from 'react'
import { setDictationState } from '@/components/dictation/state'
import { api } from '@/lib/api'
import type * as apiModule from '@/lib/api'
import type { FileTreeEntry, Member, RoomPostResult, Run } from '@/lib/types'
import { RunAgentContext, type RunSessionValue } from '@/routes/run/agent-context'
import { Composer } from '@/routes/run/composer'
import { composerDraft, saveComposerDraft, sentDraft } from '@/routes/run/composer-state'
import { useStore } from '@/store'
import { useKeptAnswers } from '@/store/kept'
import { toRecord } from '@/store/runs'
import { state } from '@/test/acp-stream'
import { agentInfo, alice, bob, roomMessage, run, serverInfo, vera, workspace } from '@/test/fixtures'

vi.mock('@/lib/api', async (importOriginal) => {
  const actual = await importOriginal<typeof apiModule>()
  const { fakeApi } = await import('@/test/fixtures')
  return { ...actual, api: fakeApi() }
})

const person = (id: string, display_name: string): Member => ({ ...vera, id, display_name })
const people = [{ ...bob, display_name: 'Bob Tran' }, person('mem_ann', 'Ann Lee'), person('mem_dan', 'Dan Bo'), vera]
const file = (name: string, kind: FileTreeEntry['kind'] = 'file'): FileTreeEntry => ({ name, kind, size: 1 })
const placeholder = 'Message, / commands, @ people and files'

const box = () => screen.getByRole<HTMLTextAreaElement>('combobox', { name: 'Message the agent' })
/** What a row says, without its icon or avatar and its Enter keycap. */
const words = (row: HTMLElement) => [...row.children].filter((part) => part.getAttribute('aria-hidden') !== 'true').map((part) => part.textContent).join('')
const names = (group: string) => within(screen.getByRole('group', { name: group })).getAllByRole('option').map(words)
const groups = () => screen.queryAllByRole('group').map((group) => [group.getAttribute('aria-label'), names(group.getAttribute('aria-label')!)])
const highlighted = () => screen.getAllByRole('option').filter((row) => row.getAttribute('aria-selected') === 'true').map(words)

function mount(over: Partial<Run> = {}, usage?: { used: number; size: number }) {
  const record = toRecord(run({ mode: 'acp', acp: true, ...over }))
  useStore.setState({ runs: { [record.id]: record } })
  const textarea = createRef<HTMLTextAreaElement>()
  const Box = () => {
    const chat = useRef<HTMLDivElement>(null)
    return (
      <RunAgentContext value={{ agentEntry: agentInfo({ side_questions: true }) } as RunSessionValue}>
        <div ref={chat}><div role="log">Check with @Ann</div></div>
        <Composer run={record} agent={{ localControl: true, steerable: true } as never} room={{} as never} textarea={textarea} chat={chat} onFocusChange={() => {}} onEscape={() => {}} />
      </RunAgentContext>
    )
  }
  render(<Box />)
  act(() => {
    useStore.getState().acpAck('run_1', { ok: true, seq: 0, replay: 0, epoch: 0, live: true, has_control: true, control_generation: 4, state: state({ usage, commands: [{ name: 'compact', description: 'Compact' }] }) })
    useStore.getState().acpStream('run_1', 'live')
    useStore.getState().acpControl('run_1', { has_control: true, control_session_id: 'tab', control_generation: 4 } as never)
  })
  return textarea
}

async function open(over?: Partial<Run>) {
  mount(over)
  await waitFor(() => expect(box().placeholder).toBe(placeholder))
}

beforeEach(() => {
  vi.clearAllMocks()
  useKeptAnswers.setState({}, true)
  saveComposerDraft('run_1', { ...sentDraft, busy: undefined, error: undefined })
  vi.mocked(api.runRoomMentionable).mockResolvedValue({ member_ids: people.map((member) => member.id) })
  vi.mocked(api.filesTree).mockResolvedValue({ entries: [file('docs', 'dir'), file('bobbin.ts'), file('README.md')] })
  useStore.setState({
    workspaces: { [workspace.id]: workspace },
    members: Object.fromEntries([alice, ...people].map((member) => [member.id, member])),
    capabilities: { gateway: 'remote', methods: ['*'], ws: [] },
    info: { ...serverInfo, member: alice },
    trees: {},
    acpSessions: {},
    roomMessages: {},
  })
})

it.each(['@bo', '/co'])('pauses suggestions for %s during hosted dictation', async (value) => {
  const textarea = mount()
  await waitFor(() => expect(box().placeholder).toBe(placeholder))
  await userEvent.type(box(), value)
  await waitFor(() => expect(screen.queryAllByRole('option').length).toBeGreaterThan(0))
  act(() => setDictationState(textarea, { active: true, hostedActive: true }))
  expect(screen.queryAllByRole('option')).toHaveLength(0)
  expect(box().value).toBe(value)
  act(() => setDictationState(textarea, { active: false }))
  await waitFor(() => expect(screen.queryAllByRole('option').length).toBeGreaterThan(0))
})

it('removes Compact from an open context panel until hosted dictation ends', async () => {
  const textarea = mount({}, { used: 86_000, size: 200_000 })
  await userEvent.click(await screen.findByRole('button', { name: /^Context window/ }))
  expect(await screen.findByRole('button', { name: 'Compact' })).toBeTruthy()
  act(() => setDictationState(textarea, { active: true, hostedActive: true }))
  expect(screen.queryByRole('button', { name: 'Compact' })).toBeNull()
  expect(box().value).toBe('')
  act(() => setDictationState(textarea, { active: false }))
  await userEvent.click(await screen.findByRole('button', { name: 'Compact' }))
  await waitFor(() => expect(box().value).toBe('/compact '))
})

describe('the @ list in Chat', () => {
  it('shows three people before the files, all who match once letters narrow them, and files alone for a path or a name nobody has', async () => {
    await open()
    await userEvent.type(box(), 'ask @')
    await waitFor(() => expect(groups()).toEqual([['People', ['Ann Lee', 'Bob Tran', 'Dan Bo']], ['Files', ['docs/', 'bobbin.ts', 'README.md']]]))
    await userEvent.type(box(), 'bo')
    expect(groups()).toEqual([['People', ['Bob Tran', 'Dan Bo']], ['Files', ['bobbin.ts']]])
    await userEvent.type(box(), 'bb')
    expect(groups()).toEqual([['Files', ['bobbin.ts']]])
    await userEvent.clear(box())
    await userEvent.type(box(), '@docs/')
    await waitFor(() => expect(groups()).toEqual([['Files', ['docs/', 'bobbin.ts', 'README.md']]]))
    await userEvent.clear(box())
    await userEvent.type(box(), '@v.')
    expect(groups()).toEqual([])
  })

  it('keeps the highlight on its row when files, then people, arrive late', async () => {
    const files = Promise.withResolvers<{ entries: FileTreeEntry[] }>()
    const mentionable = Promise.withResolvers<{ member_ids: string[] }>()
    vi.mocked(api.filesTree).mockReturnValue(files.promise)
    vi.mocked(api.runRoomMentionable).mockReturnValue(mentionable.promise)
    mount()
    await userEvent.type(box(), '@')
    await act(async () => files.resolve({ entries: [file('docs', 'dir'), file('bobbin.ts')] }))
    expect(highlighted()).toEqual(['docs/'])
    await act(async () => mentionable.resolve({ member_ids: [bob.id] }))
    expect(groups()[0]).toEqual(['People', ['Bob Tran']])
    expect(highlighted()).toEqual(['docs/'])
  })

  it('moves through both groups with the arrows and brings each row into view', async () => {
    const into = vi.spyOn(Element.prototype, 'scrollIntoView')
    await open()
    await userEvent.type(box(), '@bo')
    await waitFor(() => expect(groups()).toHaveLength(2))
    expect(highlighted()).toEqual(['Bob Tran'])
    await userEvent.keyboard('{ArrowUp}')
    expect(highlighted()).toEqual(['bobbin.ts'])
    expect(into.mock.contexts.at(-1)).toBe(screen.getByRole('option', { name: /bobbin/ }))
    expect(box().getAttribute('aria-activedescendant')).toBe(screen.getByRole('option', { name: /bobbin/ }).id)
    await userEvent.keyboard('{ArrowDown}{ArrowDown}{Enter}')
    expect(box().value).toBe('@Dan Bo ')
    expect(composerDraft('run_1').mentions).toEqual([{ member_id: 'mem_dan', start: 0, length: 7 }])
    await userEvent.type(box(), '@bob{ArrowDown}{Tab}')
    expect(box().value).toBe('@Dan Bo @bobbin.ts ')
    expect(composerDraft('run_1').mentions).toHaveLength(1)
  })

  it('opens nothing on the name of a person already picked', async () => {
    await open()
    await userEvent.type(box(), '@bob{Enter}')
    act(() => box().setSelectionRange(4, 4))
    fireEvent.select(box())
    expect(groups()).toEqual([])
  })

  it.each([['@bob ', '@bob '], ['@bob can', '@Bob Tran can'], ['@Bob Tran, look', '@Bob Tran, look'], ['@bob.', '@Bob Tran.'], ['@docs now', '@docs now'], ['@read.', '@read.']])('reads "%s" as "%s": a typed out name, unless a file or folder has it', async (text, shown) => {
    vi.mocked(api.filesTree).mockResolvedValue({ entries: [file('docs', 'dir'), file('read.me')] })
    vi.mocked(api.runRoomMentionable).mockResolvedValue({ member_ids: [bob.id, 'mem_docs', 'mem_read'] })
    useStore.setState((s) => ({ members: { ...s.members, mem_docs: person('mem_docs', 'Docs'), mem_read: person('mem_read', 'Read') } }))
    await open()
    await userEvent.type(box(), '@')
    await waitFor(() => expect(groups()).toHaveLength(2))
    await userEvent.type(box(), text.slice(1))
    expect(box().value).toBe(shown)
    expect(composerDraft('run_1').mentions.map((mention) => mention.member_id)).toEqual(shown.startsWith('@Bob') ? [bob.id] : [])
    expect(box().selectionStart).toBe(shown.length)
  })

  it('offers and completes nobody at an @ whose list Escape closed, and lists its files again', async () => {
    await open()
    await userEvent.type(box(), '@b')
    await waitFor(() => expect(groups()).toHaveLength(2))
    await userEvent.keyboard('{Escape}')
    expect(groups()).toEqual([])
    await userEvent.keyboard('ob')
    expect(groups()).toEqual([['Files', ['bobbin.ts']]])
    await userEvent.keyboard(' can ask @')
    expect(box().value).toBe('@bob can ask @')
    expect(groups().map(([label]) => label)).toEqual(['People', 'Files'])
  })

  it('completes a typed name when a composition ends, not while it runs', async () => {
    await open()
    await userEvent.type(box(), '@bob ')
    fireEvent.compositionStart(box())
    fireEvent.input(box(), { target: { value: '@bob c' }, isComposing: true })
    fireEvent.input(box(), { target: { value: '@bob can' }, isComposing: true })
    expect(box().value).toBe('@bob can')
    fireEvent.compositionEnd(box())
    expect(box().value).toBe('@Bob Tran can')
    expect(composerDraft('run_1').mentions).toHaveLength(1)
  })

  it('offers nobody in a side question, and asks it without a mention', async () => {
    await open()
    await userEvent.type(box(), '/btw is @b')
    await waitFor(() => expect(groups()).toEqual([['Files', ['bobbin.ts']]]))
    await userEvent.type(box(), 'ob right?{Enter}')
    await waitFor(() => expect(api.runSideAsk).toHaveBeenCalledWith('run_1', 'is @bob right?', expect.any(String)))
    expect(api.runInject).not.toHaveBeenCalled()
  })

  it('says and lists files alone where nobody can be mentioned', async () => {
    vi.mocked(api.runRoomMentionable).mockResolvedValue({ member_ids: [] })
    mount()
    await userEvent.type(box(), '@')
    await waitFor(() => expect(groups()).toHaveLength(1))
    expect(box().placeholder).toBe('Message the agent, / for commands, @ for files')
  })

  it('leaves the message box of a Standard session without people', async () => {
    mount({ mode: 'tui', acp: false })
    await userEvent.type(screen.getByRole('textbox', { name: 'Message the agent' }), '@bob ')
    expect(composerDraft('run_1')).toMatchObject({ body: '@bob ', mentions: [] })
    expect(api.runRoomMentionable).not.toHaveBeenCalled()
  })
})

describe('sending a message with a mention', () => {
  const message = roomMessage({ id: 'msg_1', kind: 'steer_request', body: 'ask Bob Tran about it', mentions: [{ member_id: bob.id, start: 4, length: 8 }] })
  const answer = (over: Partial<RoomPostResult> = {}): RoomPostResult => ({ message, receipt: 'sent', ...over })
  const key = (call: number) => vi.mocked(api.runInject).mock.calls[call]![2]

  it('sends the name without its @, with who it names, and empties the box', async () => {
    vi.mocked(api.runInject).mockResolvedValue(answer())
    await open()
    await userEvent.type(box(), 'ask @bob about it')
    expect(document.querySelector('[data-slot=mention-range]')?.textContent).toBe('@Bob Tran')
    await userEvent.keyboard('{Enter}')
    await waitFor(() => expect(box().value).toBe(''))
    expect(api.runInject).toHaveBeenCalledExactlyOnceWith('run_1', 'ask Bob Tran about it', expect.any(String), expect.objectContaining({ mentions: [{ member_id: bob.id, start: 4, length: 8 }] }))
    expect(composerDraft('run_1').mentions).toEqual([])
  })

  it.each([
    ['ends a name typed at its end', '', 'ask Bob Tran', true],
    ['leaves one whose list Escape closed', '{Escape}', 'ask @bob', false],
  ])('%s', async (_, keys, body, mentioned) => {
    vi.mocked(api.runInject).mockResolvedValue(answer())
    await open()
    await userEvent.type(box(), `ask @bob${keys}`)
    await userEvent.click(screen.getByRole('button', { name: 'Send' }))
    await waitFor(() => expect(api.runInject).toHaveBeenCalledExactlyOnceWith('run_1', body, expect.any(String), expect.objectContaining({
      mentions: mentioned ? [{ member_id: bob.id, start: 4, length: 8 }] : [],
    })))
  })

  it('completes a name before an appended quote but not a name in the quote', async () => {
    vi.mocked(api.runInject).mockResolvedValue(answer())
    await open()
    await userEvent.type(box(), 'ask @bob')
    const log = screen.getByRole('log')
    await userEvent.click(log)
    const selection = window.getSelection()!
    selection.selectAllChildren(log)
    const range = selection.getRangeAt(0)
    // jsdom has no range geometry for the popover.
    range.getBoundingClientRect = () => new DOMRect(100, 100, 100, 20)
    vi.spyOn(range, 'cloneRange').mockReturnValue(range)
    fireEvent(document, new Event('selectionchange'))
    fireEvent.click(await screen.findByRole('button', { name: 'Quote' }))
    await userEvent.click(screen.getByRole('button', { name: 'Send' }))
    await waitFor(() => expect(api.runInject).toHaveBeenCalledExactlyOnceWith('run_1', 'ask Bob Tran\n“Check with @Ann”', expect.any(String), expect.objectContaining({
      mentions: [{ member_id: bob.id, start: 4, length: 8 }],
    })))
  })

  it('leaves a typed name that a member who cannot open the session shares', async () => {
    vi.mocked(api.runInject).mockResolvedValue(answer())
    useStore.setState((s) => ({ members: { ...s.members, mem_ray: person('mem_ray', 'Bob Ray') } }))
    await open()
    await userEvent.type(box(), 'ask @bob')
    await userEvent.click(screen.getByRole('button', { name: 'Send' }))
    await waitFor(() => expect(api.runInject).toHaveBeenCalledExactlyOnceWith('run_1', 'ask @bob', expect.any(String), expect.objectContaining({ mentions: [] })))
  })

  it('keeps the draft of a message whose session did not wake, and sends it again as a new one', async () => {
    vi.mocked(api.runInject).mockResolvedValue(answer({ receipt: 'not_sent', message: { ...message, state: 'not_sent', failure: { code: 'inject', message: 'wake the session: no room' } } as never }))
    await open()
    await userEvent.type(box(), 'ask @bob about it{Enter}')
    expect((await screen.findByRole('alert')).textContent).toContain('wake the session: no room')
    expect(composerDraft('run_1')).toMatchObject({ body: 'ask @Bob Tran about it', mentions: [{ member_id: bob.id }] })
    await userEvent.type(box(), '{Enter}')
    await waitFor(() => expect(api.runInject).toHaveBeenCalledTimes(2))
    expect(key(1)).not.toBe(key(0))
  })

  it('shows why a mention was refused, and keeps the draft to pick again', async () => {
    vi.mocked(api.runInject).mockRejectedValue(new Error('invalid mentions: one of the people mentioned was renamed; pick them again'))
    await open()
    await userEvent.type(box(), '@bob look{Enter}')
    expect((await screen.findByRole('alert')).textContent).toContain('one of the people mentioned was renamed; pick them again')
    expect(composerDraft('run_1')).toMatchObject({ body: '@Bob Tran look', mentions: [{ member_id: bob.id }] })
  })

  it('repeats an unanswered send under its key while the people in it are the same', async () => {
    vi.mocked(api.runInject).mockRejectedValue(new Error('no answer'))
    await open()
    await userEvent.type(box(), '@bob look{Enter}')
    await screen.findByRole('alert')
    await userEvent.type(box(), '{Enter}')
    await waitFor(() => expect(api.runInject).toHaveBeenCalledTimes(2))
    expect(key(1)).toBe(key(0))
    await act(async () => {})
    act(() => saveComposerDraft('run_1', { mentions: [] }))
    await userEvent.type(box(), '{Enter}')
    await waitFor(() => expect(api.runInject).toHaveBeenCalledTimes(3))
    expect(key(2)).not.toBe(key(0))
  })
})
