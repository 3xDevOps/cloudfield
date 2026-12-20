import { cleanup, render, screen } from '@testing-library/react'
import userEvent from '@testing-library/user-event'
import { RuleChip } from '@/components/assistant/screens/rule-chip'
import type * as apiModule from '@/lib/api'
import { ApiError, api, codeDenied, codeInvalidState, codeNotFound } from '@/lib/api'
import type { MemberRule, RuleRequest } from '@/lib/member-rule-types'
import type { SessionScreen } from '@/lib/session-types'

vi.mock('@/lib/api', async (importOriginal) => {
  const actual = await importOriginal<typeof apiModule>()
  const { fakeApi } = await import('@/test/fixtures')
  return { ...actual, api: fakeApi() }
})

afterEach(cleanup)

const words = 'ask me about database migrations first, until Friday'
const sentence = 'I ask you first before I act on sessions in shop whose changes touch `**/migrations/**`, until Fri 18 Dec.'

const shown = (over: Partial<SessionScreen> = {}): SessionScreen => ({
  request_id: 'prs-1', kind: 'rule', state: 'shown', workspace_id: 'ws-shop', rule_id: 'rul-1',
  rule: { words, sentence, enforcement: 'enforced' }, ...over,
})

const parked = (request = 'prs-1', level = 'team', parkedBy = 'level'): SessionScreen => ({
  request_id: request, kind: 'rule', state: 'parked', workspace_id: 'ws-shop', rule: { level, parked_by: parkedBy },
})

/** The waiting request as the server reads it to the chip. */
const waiting = (request: string, over: Partial<RuleRequest> = {}): RuleRequest => ({
  request_id: request, state: 'parked', words, reason: 'You asked to be asked first.', sentence, enforcement: 'enforced', payload_hash: 'hash-1', ...over,
})

beforeEach(() => {
  vi.mocked(api.assistantMemoryRuleRequest).mockImplementation(async (id) => waiting(id))
})

const rule = (over: Partial<MemberRule> = {}): MemberRule => ({
  id: 'rul-2', words, held: false, direction: 'narrow', enforcement: 'enforced', sentence, said_at: '2026-12-15T10:00:00Z',
  source: 'message', applied_count: 0, state: 'active', ended_reason: '', lapsed: false, from_preference: false,
  keeps_history: true, versions: 1, created_at: '2026-12-15T10:00:00Z', changed_at: '2026-12-15T10:00:00Z', ...over,
})

describe('rule chip', () => {
  it('says an enforced rule was saved, with the person\'s words and the server\'s sentence', () => {
    render(<RuleChip screen={shown()} />)
    expect(screen.getByText('Rule saved · Enforced')).toBeTruthy()
    expect(screen.getByText(words)).toBeTruthy()
    expect(screen.getByText('**/migrations/**').tagName).toBe('CODE')
    expect(screen.queryByRole('button', { name: 'Enforce this' })).toBeNull()
  })

  it('says a judged rule is applied by the Assistant and offers its nearest enforced rule', async () => {
    vi.mocked(api.assistantMemoryRule).mockResolvedValueOnce({ rule: rule({ id: 'rul-1', enforcement: 'judged', changed_at: '2026-12-15T10:00:01Z' }), chain: [], events: [] })
    vi.mocked(api.assistantMemoryRuleEdit).mockResolvedValueOnce({ rule: rule() })
    render(<RuleChip screen={shown({ rule: { words, sentence, enforcement: 'judged' } })} />)
    expect(screen.getByText('Rule saved · I apply this myself and can miss it')).toBeTruthy()
    expect(screen.getByText(/^Enforce instead:/)).toBeTruthy()
    await userEvent.click(screen.getByRole('button', { name: 'Enforce this' }))
    expect(api.assistantMemoryRuleEdit).toHaveBeenCalledWith({ id: 'rul-1', expected_changed_at: '2026-12-15T10:00:01Z', nearest_of: 'prs-1' })
    expect(await screen.findByText('Rule saved · Enforced')).toBeTruthy()
    expect(screen.queryByRole('button', { name: 'Enforce this' })).toBeNull()
  })

  it('offers nothing to enforce on a judged rule without a nearest one', () => {
    render(<RuleChip screen={shown({ rule: { words, enforcement: 'judged' } })} />)
    expect(screen.queryByText(/^Enforce instead:/)).toBeNull()
    expect(screen.queryByRole('button', { name: 'Enforce this' })).toBeNull()
  })

  it('Undo removes the rule by its id and says nothing else changed', async () => {
    vi.mocked(api.assistantMemoryRuleUndo).mockResolvedValueOnce({ rule: rule({ id: 'rul-1', state: 'retired', ended_reason: 'undo' }) })
    render(<RuleChip screen={shown()} />)
    await userEvent.click(screen.getByRole('button', { name: 'Undo' }))
    expect(api.assistantMemoryRuleUndo).toHaveBeenCalledWith('rul-1')
    expect(await screen.findByText('Rule removed. Nothing else changed.')).toBeTruthy()
  })

  it('shows the server\'s refusal of Undo as it came', async () => {
    vi.mocked(api.assistantMemoryRuleUndo).mockRejectedValueOnce(new ApiError(-32602, 'assistant.memory.rules.undo: rule rul-1 can no longer be undone'))
    render(<RuleChip screen={shown()} />)
    await userEvent.click(screen.getByRole('button', { name: 'Undo' }))
    expect((await screen.findByRole('alert')).textContent).toBe('assistant.memory.rules.undo: rule rul-1 can no longer be undone')
  })

  it('draws an undone rule from the server\'s replacement item', () => {
    render(<RuleChip screen={{ request_id: 'prs-1', kind: 'rule', state: 'withdrawn', workspace_id: 'ws-shop', rule_id: 'rul-1' }} />)
    expect(screen.getByText('Rule removed. Nothing else changed.')).toBeTruthy()
    expect(screen.queryByRole('button')).toBeNull()
  })

  it.each([
    ['own', 'your sessions'],
    ['team', 'a teammate'],
    ['outside', 'outside your team'],
  ])('a rule parked at level %s says what the conversation read and shows the words Save rule saves', async (level, from) => {
    render(<RuleChip screen={parked('prs-1', level)} />)
    expect(screen.getByText(`Not saved yet: this conversation has read text from ${from}.`)).toBeTruthy()
    expect(await screen.findByText(words)).toBeTruthy()
    expect(api.assistantMemoryRuleRequest).toHaveBeenLastCalledWith('prs-1')
    expect(screen.getByText('**/migrations/**')).toBeTruthy()
  })

  it.each(['server', 'person'])('a rule parked at level %s says only how to save it', async (level) => {
    render(<RuleChip screen={parked('prs-1', level)} />)
    expect(screen.getByText('Not saved yet: tap Save rule to keep it.')).toBeTruthy()
    expect(await screen.findByText(words)).toBeTruthy()
  })

  it.each([
    ['temporary', 'Not saved yet: this is a temporary conversation.'],
    ['memory_off', 'Not saved yet: memory is off.'],
  ])('a rule parked because of %s says so, never what the conversation read', (parkedBy, line) => {
    render(<RuleChip screen={parked('prs-1', 'person', parkedBy)} />)
    expect(screen.getByText(line)).toBeTruthy()
    expect(screen.queryByText(/has read text from/)).toBeNull()
  })

  it('Save rule sends the request id and the payload hash the chip showed', async () => {
    vi.mocked(api.assistantMemoryRuleAdd).mockResolvedValueOnce({ rule: rule() })
    render(<RuleChip screen={parked()} />)
    await screen.findByText(words)
    await userEvent.click(screen.getByRole('button', { name: 'Save rule' }))
    expect(api.assistantMemoryRuleAdd).toHaveBeenCalledWith({ request_id: 'prs-1', payload_hash: 'hash-1' })
    expect(await screen.findByText('Rule saved · Enforced')).toBeTruthy()
    await userEvent.click(screen.getByRole('button', { name: 'Undo' }))
    expect(api.assistantMemoryRuleUndo).toHaveBeenLastCalledWith('rul-2')
  })

  it('shows the server\'s refusal of Save rule as it came and keeps Save rule for another try', async () => {
    vi.mocked(api.assistantMemoryRuleAdd).mockRejectedValueOnce(new ApiError(409, 'assistant.memory.rules.add: you have 200 rules', codeInvalidState))
    render(<RuleChip screen={parked()} />)
    await screen.findByText(words)
    await userEvent.click(screen.getByRole('button', { name: 'Save rule' }))
    expect((await screen.findByRole('alert')).textContent).toBe('assistant.memory.rules.add: you have 200 rules')
    expect((screen.getByRole('button', { name: 'Save rule' }) as HTMLButtonElement).disabled).toBe(false)
  })

  it('after Save rule answers not found, the chip keeps the answer and Dismiss and offers Save rule no more', async () => {
    vi.mocked(api.assistantMemoryRuleAdd).mockRejectedValueOnce(new ApiError(404, 'assistant.memory.rules.add: request prs-1 not found', codeNotFound))
    render(<RuleChip screen={parked()} />)
    await screen.findByText(words)
    await userEvent.click(screen.getByRole('button', { name: 'Save rule' }))
    expect((await screen.findByRole('alert')).textContent).toBe('assistant.memory.rules.add: request prs-1 not found')
    expect((screen.getByRole('button', { name: 'Save rule' }) as HTMLButtonElement).disabled).toBe(true)
    expect((screen.getByRole('button', { name: 'Dismiss' }) as HTMLButtonElement).disabled).toBe(false)
  })

  it.each([
    ['enforced', 'Enforced', true],
    ['judged', 'Judged', false],
  ])('a waiting %s rule shows the %s badge, and the sentence only when enforced', async (enforcement, badge, withSentence) => {
    vi.mocked(api.assistantMemoryRuleRequest).mockResolvedValueOnce(waiting('prs-1', { enforcement }))
    render(<RuleChip screen={parked()} />)
    expect(await screen.findByText(badge)).toBeTruthy()
    expect(screen.queryByText('**/migrations/**') !== null).toBe(withSentence)
  })

  it('a waiting judged rule says beside its badge that the Assistant can miss it', async () => {
    vi.mocked(api.assistantMemoryRuleRequest).mockResolvedValueOnce(waiting('prs-1', { enforcement: 'judged' }))
    render(<RuleChip screen={parked()} />)
    const line = await screen.findByText('I apply this myself and can miss it')
    expect(line.previousElementSibling?.textContent).toBe('Judged')
    expect(line.compareDocumentPosition(screen.getByRole('button', { name: 'Save rule' })) & Node.DOCUMENT_POSITION_FOLLOWING).toBeTruthy()
  })

  it('a waiting enforced rule does not say the Assistant can miss it', async () => {
    render(<RuleChip screen={parked()} />)
    await screen.findByText(words)
    expect(screen.queryByText('I apply this myself and can miss it')).toBeNull()
  })

  it('a waiting rule without an enforcement shows no badge', async () => {
    vi.mocked(api.assistantMemoryRuleRequest).mockResolvedValueOnce(waiting('prs-1', { enforcement: undefined }))
    render(<RuleChip screen={parked('prs-1', 'team', 'temporary')} />)
    await screen.findByText(words)
    expect(screen.queryByText('Enforced')).toBeNull()
    expect(screen.queryByText('Judged')).toBeNull()
  })

  it('Dismiss asks the server to dismiss the request, then hides the chip', async () => {
    vi.mocked(api.assistantMemoryRuleDismiss).mockResolvedValueOnce({ request_id: 'prs-9', state: 'dismissed' })
    render(<RuleChip screen={parked('prs-9')} />)
    await screen.findByText(words)
    await userEvent.click(screen.getByRole('button', { name: 'Dismiss' }))
    expect(api.assistantMemoryRuleDismiss).toHaveBeenCalledWith('prs-9')
    await vi.waitFor(() => expect(screen.queryByText(words)).toBeNull())
    expect(api.assistantMemoryRuleAdd).not.toHaveBeenCalledWith(expect.objectContaining({ request_id: 'prs-9' }))
  })

  it('a Dismiss the server refuses keeps the chip and shows the server\'s answer', async () => {
    vi.mocked(api.assistantMemoryRuleDismiss).mockRejectedValueOnce(
      new ApiError(403, 'assistant.memory.rules.dismiss: rules are changed only by you in the Cloudfield app or CLI on a signed-in device', codeDenied))
    render(<RuleChip screen={parked('prs-8')} />)
    await screen.findByText(words)
    await userEvent.click(screen.getByRole('button', { name: 'Dismiss' }))
    expect((await screen.findByRole('alert')).textContent).toBe('assistant.memory.rules.dismiss: rules are changed only by you in the Cloudfield app or CLI on a signed-in device')
    expect(screen.getByText(words)).toBeTruthy()
  })

  it('Dismiss of a request the server no longer holds hides the chip without a call', async () => {
    vi.mocked(api.assistantMemoryRuleAdd).mockRejectedValueOnce(new ApiError(404, 'assistant.memory.rules.add: request prs-7 not found', codeNotFound))
    render(<RuleChip screen={parked('prs-7')} />)
    await screen.findByText(words)
    await userEvent.click(screen.getByRole('button', { name: 'Save rule' }))
    await screen.findByRole('alert')
    await userEvent.click(screen.getByRole('button', { name: 'Dismiss' }))
    await vi.waitFor(() => expect(screen.queryByText(words)).toBeNull())
    expect(api.assistantMemoryRuleDismiss).not.toHaveBeenCalledWith('prs-7')
  })

  it('while its words load, a waiting chip shows its line without words and cannot be saved yet', () => {
    vi.mocked(api.assistantMemoryRuleRequest).mockReturnValueOnce(new Promise(() => {}))
    const { container } = render(<RuleChip screen={parked('prs-6')} />)
    expect(screen.getByText('Not saved yet: this conversation has read text from a teammate.')).toBeTruthy()
    expect(container.querySelector('[data-slot="skeleton"]')).toBeTruthy()
    expect(screen.queryByText(words)).toBeNull()
    expect((screen.getByRole('button', { name: 'Save rule' }) as HTMLButtonElement).disabled).toBe(true)
  })

  it('a failed read of the words shows the server\'s error and keeps Dismiss', async () => {
    vi.mocked(api.assistantMemoryRuleRequest).mockRejectedValueOnce(new ApiError(404, 'assistant.memory.rules.request: request prs-5 not found', codeNotFound))
    render(<RuleChip screen={parked('prs-5')} />)
    expect((await screen.findByRole('alert')).textContent).toBe('assistant.memory.rules.request: request prs-5 not found')
    expect((screen.getByRole('button', { name: 'Save rule' }) as HTMLButtonElement).disabled).toBe(true)
    expect((screen.getByRole('button', { name: 'Dismiss' }) as HTMLButtonElement).disabled).toBe(false)
  })

  it('draws nothing once the server reads the request as dismissed', async () => {
    vi.mocked(api.assistantMemoryRuleRequest).mockResolvedValueOnce({ request_id: 'prs-4', state: 'dismissed' })
    const { container } = render(<RuleChip screen={parked('prs-4')} />)
    await vi.waitFor(() => expect(container.innerHTML).toBe(''))
  })

  it('draws nothing once the request was dismissed', () => {
    const { container } = render(<RuleChip screen={{ request_id: 'prs-1', kind: 'rule', state: 'dismissed', workspace_id: 'ws-shop' }} />)
    expect(container.innerHTML).toBe('')
  })

  it('shows the server\'s refusal in the conversation', () => {
    const refusal = 'I can\'t stop asking about this yet. For now, rules can only make me ask more. Nothing changed.'
    render(<RuleChip screen={{ request_id: 'prs-1', kind: 'rule', state: 'refused', workspace_id: 'ws-shop', refusal }} />)
    expect(screen.getByText(refusal)).toBeTruthy()
    expect(screen.queryByRole('button')).toBeNull()
  })

  it('draws nothing once the rule was forgotten', () => {
    const { container } = render(<RuleChip screen={{ request_id: 'prs-1', kind: 'rule', state: 'closed', workspace_id: 'ws-shop' }} />)
    expect(container.innerHTML).toBe('')
  })
})
