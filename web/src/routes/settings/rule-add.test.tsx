import { fireEvent, render, screen } from '@testing-library/react'
import userEvent from '@testing-library/user-event'
import { RuleAdd } from '@/routes/settings/rule-add'
import { useStore } from '@/store'
import { fakeApi } from '@/test/fixtures'
import { rule, seedRules } from '@/test/member-rules'

const assistantOn = { state: 'idle', agents: [], confirmations: [], auto_approve: false, suggest_auto_approve: false, share_view: true, use_assistant: true }

// Rows with selects and dialogs render slowly in jsdom on a loaded machine.
vi.setConfig({ testTimeout: 20_000 })

describe('Add a rule', () => {
  beforeEach(() => {
    vi.clearAllMocks()
    seedRules()
  })

  it('Add shows the enforced and judged lines and opens the Assistant with the words', async () => {
    useStore.setState({ assistantStatus: assistantOn as never, info: { ...useStore.getState().info!, member: useStore.getState().info?.member, role: 'owner' } as never })
    render(<RuleAdd client={fakeApi()} phone={false} onAdded={() => {}} />)
    expect(screen.getByText('Enforced: the server checks it every time.')).toBeDefined()
    expect(screen.getByText('Judged: your Assistant applies it and can miss one. Typed here, it is judged.')).toBeDefined()
    expect(screen.getByText('A rule here can only make your Assistant ask you more.')).toBeDefined()
    fireEvent.change(screen.getByRole('textbox', { name: 'Add a rule' }), { target: { value: 'ask me before merging to main' } })
    await userEvent.click(screen.getByRole('button', { name: 'Ask for an enforced rule' }))
    expect(useStore.getState().assistantOpen).toBe(true)
    expect(useStore.getState().assistantDraft).toBe('Make this an enforced rule: ask me before merging to main')
  })

  it('pairs Add with the judged line and Ask for an enforced rule with the enforced line', async () => {
    useStore.setState({ assistantStatus: assistantOn as never })
    render(<RuleAdd client={fakeApi()} phone={false} onAdded={() => {}} />)
    const judged = screen.getByText('Judged: your Assistant applies it and can miss one. Typed here, it is judged.')
    const enforced = screen.getByText('Enforced: the server checks it every time.')
    expect(screen.getByRole('button', { name: 'Add' }).nextElementSibling).toBe(judged)
    expect(screen.getByRole('button', { name: 'Ask for an enforced rule' }).nextElementSibling).toBe(enforced)
  })

  it('on a phone puts the judged line over Add and the enforced line over Ask for an enforced rule', async () => {
    useStore.setState({ assistantStatus: assistantOn as never })
    render(<RuleAdd client={fakeApi()} phone onAdded={() => {}} />)
    await userEvent.click(screen.getByRole('button', { name: 'Add a rule…' }))
    await screen.findByRole('dialog', { name: 'Add a rule' })
    expect(screen.getByText('Judged: your Assistant applies it and can miss one. Typed here, it is judged.').nextElementSibling).toBe(screen.getByRole('button', { name: 'Add' }))
    expect(screen.getByText('Enforced: the server checks it every time.').nextElementSibling).toBe(screen.getByRole('button', { name: 'Ask for an enforced rule' }))
  })

  it('hides Ask for an enforced rule with the Assistant off, and still adds', async () => {
    useStore.setState({ assistantStatus: { ...assistantOn, use_assistant: false } as never })
    const add = vi.fn(async () => ({ rule: rule({ enforcement: 'judged', source: 'settings' }) }))
    const added = vi.fn()
    render(<RuleAdd client={fakeApi({ assistantMemoryRuleAdd: add })} phone={false} onAdded={added} />)
    expect(screen.queryByRole('button', { name: 'Ask for an enforced rule' })).toBeNull()
    fireEvent.change(screen.getByRole('textbox', { name: 'Add a rule' }), { target: { value: 'ask me before merging to main' } })
    await userEvent.click(screen.getByRole('radio', { name: 'shop' }))
    fireEvent.change(screen.getByRole('textbox', { name: 'Why (optional)' }), { target: { value: 'freeze week' } })
    await userEvent.click(screen.getByRole('button', { name: 'Add' }))
    expect(add).toHaveBeenCalledWith({ words: 'ask me before merging to main', reason: 'freeze week', scope: { workspace: useStore.getState().activeWorkspace } })
    expect(added).toHaveBeenCalled()
    expect((screen.getByRole('textbox', { name: 'Add a rule' }) as HTMLTextAreaElement).value).toBe('')
  })

  it('shows the server refusal as it is', async () => {
    const add = vi.fn().mockRejectedValue(new Error('You keep 200 rules; turn some off or remove them first.'))
    render(<RuleAdd client={fakeApi({ assistantMemoryRuleAdd: add })} phone={false} onAdded={() => {}} />)
    fireEvent.change(screen.getByRole('textbox', { name: 'Add a rule' }), { target: { value: 'ask me first' } })
    await userEvent.click(screen.getByRole('button', { name: 'Add' }))
    expect((await screen.findByRole('alert')).textContent).toContain('You keep 200 rules; turn some off or remove them first.')
  })

  it('on a phone the docked bar takes up the page body\'s bottom padding, so it rests on the bottom edge', () => {
    render(<RuleAdd client={fakeApi()} phone onAdded={() => {}} />)
    const dock = document.getElementById('rule-add')!
    expect(dock.className.split(' ')).toEqual(expect.arrayContaining(['sticky', 'bottom-0', '-mb-16']))
  })

  it('on a phone Add a rule… opens the add sheet', async () => {
    render(<RuleAdd client={fakeApi()} phone onAdded={() => {}} />)
    expect(screen.queryByRole('textbox', { name: 'Add a rule' })).toBeNull()
    await userEvent.click(screen.getByRole('button', { name: 'Add a rule…' }))
    expect(await screen.findByRole('dialog', { name: 'Add a rule' })).toBeDefined()
    expect(screen.getByRole('textbox', { name: 'Add a rule' })).toBeDefined()
    expect(screen.getByText('Enforced: the server checks it every time.')).toBeDefined()
  })
})
