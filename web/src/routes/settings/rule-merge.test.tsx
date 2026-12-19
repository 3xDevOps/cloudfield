import { screen, within } from '@testing-library/react'
import userEvent from '@testing-library/user-event'
import { rule, seedRules, showRules } from '@/test/member-rules'

// Rows with selects and dialogs render slowly in jsdom on a loaded machine.
vi.setConfig({ testTimeout: 20_000 })

describe('Rules over the always-loaded budget', () => {
  beforeEach(() => {
    vi.clearAllMocks()
    seedRules()
  })

  it('the banner appears over the budget and only judged rules can be selected', async () => {
    const judgedA = rule({ id: 'rul-a', words: 'ask me about billing', enforcement: 'judged', sentence: undefined })
    const judgedB = rule({ id: 'rul-b', words: 'ask me about pricing', enforcement: 'judged', sentence: undefined })
    const merged = rule({ id: 'rul-m', words: 'ask me about billing\nask me about pricing', enforcement: 'judged', sentence: undefined })
    const add = vi.fn(async () => ({ rule: merged }))
    showRules([rule(), judgedA, judgedB], { assistantMemoryRuleAdd: add }, { bytes: 6963, limit: 6144, left_ids: ['rul-b'] })
    expect(await screen.findByText('Your rules are longer than your Assistant always reads')).toBeDefined()
    expect(screen.getByText(/^Rules take 6\.8 KiB; your Assistant always reads 6 KiB of them\./)).toBeDefined()
    await userEvent.click(screen.getByRole('button', { name: 'Merge judged rules…' }))
    const enforcedRow = screen.getByText('“Never merge into the release branch without me.”').closest('li')!
    expect(within(enforcedRow).queryByRole('checkbox')).toBeNull()
    await userEvent.click(screen.getByRole('checkbox', { name: '“ask me about billing”' }))
    await userEvent.click(screen.getByRole('checkbox', { name: '“ask me about pricing”' }))
    const bar = screen.getByRole('region', { name: 'Merge judged rules' })
    expect(within(bar).getByText('2 selected / 40 bytes')).toBeDefined()
    await userEvent.click(within(bar).getByRole('button', { name: 'Merge' }))
    expect((within(bar).getByRole('textbox', { name: 'Merged rule' }) as HTMLTextAreaElement).value).toBe('ask me about billing\nask me about pricing')
    await userEvent.click(within(bar).getByRole('button', { name: 'Save' }))
    expect(add).toHaveBeenCalledWith({ words: 'ask me about billing\nask me about pricing', merges: ['rul-a', 'rul-b'] })
  })

  it('no banner when only rules from preferences are left out', async () => {
    showRules([rule({ id: 'rul-p', enforcement: 'judged', sentence: undefined, from_preference: true })], {}, { bytes: 7000, limit: 6144, left_ids: ['rul-p'] })
    await screen.findByText('“Never merge into the release branch without me.”')
    expect(screen.queryByText('Your rules are longer than your Assistant always reads')).toBeNull()
  })
})
