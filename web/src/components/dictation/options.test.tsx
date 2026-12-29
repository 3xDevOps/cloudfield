import { fireEvent, render, screen } from '@testing-library/react'
import { useState } from 'react'
import { hostedTerms, type Choice } from './choice'
import { DictationOptions } from './options'

const hosted = { provider: 'deepgram', terms: hostedTerms } as const
const button = (name: string) => screen.getByRole('button', { name })

function openOptions(local: boolean, initial: Choice | null, starting = false) {
  const onConfirm = vi.fn()
  const onClose = vi.fn()
  const onReset = vi.fn()
  function Settings() {
    const [saved, setSaved] = useState(initial)
    return (
      <DictationOptions local={local} hosted saved={saved} unsaved={null} starting={starting}
        onClose={onClose} onConfirm={onConfirm} restore={vi.fn()}
        onReset={() => {
          onReset()
          setSaved(null)
          return 'saved'
        }} />
    )
  }
  render(<Settings />)
  return { onConfirm, onClose, onReset }
}

it('shows only Close after resetting hosted settings', () => {
  const { onConfirm, onClose, onReset } = openOptions(false, hosted)
  expect(screen.getByRole('dialog', { name: 'Dictation options' })).toBeTruthy()
  const reset = button('Reset now')
  expect(screen.getByText(/^Reset takes effect/).compareDocumentPosition(reset) & Node.DOCUMENT_POSITION_FOLLOWING).toBeTruthy()
  fireEvent.click(reset)
  expect(onReset).toHaveBeenCalledOnce()
  expect(document.activeElement).toBe(screen.getByText('No saved choice'))
  expect(screen.getAllByRole('button')).toEqual([button('Close')])
  fireEvent.click(button('Close'))
  expect(onClose).toHaveBeenCalledOnce()
  expect(onConfirm).not.toHaveBeenCalled()
})

it('keeps local available after reset and allows an explicit hosted choice', () => {
  const { onConfirm } = openOptions(true, hosted)
  fireEvent.click(button('Reset now'))
  expect(screen.getByRole('status').textContent).toContain('The microphone will use local dictation.')
  expect(screen.getByRole('radio', { name: /Local server/ }).getAttribute('aria-checked')).toBe('true')
  expect(button('Save choice').hasAttribute('disabled')).toBe(false)
  fireEvent.click(screen.getByRole('radio', { name: /Hosted, Deepgram/ }))
  expect(onConfirm).not.toHaveBeenCalled()
  fireEvent.click(button('Use hosted'))
  expect(onConfirm).toHaveBeenCalledWith('deepgram')
})

it('waits for selection when hosted details change', () => {
  const { onConfirm } = openOptions(true, { ...hosted, terms: hostedTerms - 1 })
  expect(screen.getByText('No longer active: Hosted, Deepgram (US)')).toBeTruthy()
  expect(button('Choose an option').hasAttribute('disabled')).toBe(true)
  fireEvent.click(screen.getByRole('radio', { name: /Local server/ }))
  fireEvent.click(button('Save choice'))
  expect(onConfirm).toHaveBeenCalledWith('local')
})

it.each([[false, 'Use hosted'], [true, 'Use hosted and start']] as const)(
  'offers the hosted action for starting=%s', (starting, label) => {
    const { onConfirm } = openOptions(false, null, starting)
    expect(onConfirm).not.toHaveBeenCalled()
    fireEvent.click(button(label))
    expect(onConfirm).toHaveBeenCalledWith('deepgram')
  },
)

it('keeps narrow-screen actions inline after the disclosure and choices', () => {
  const { onClose, onConfirm } = openOptions(true, { ...hosted, terms: null }, true)
  const guide = screen.getByRole('link', { name: 'Dictation retention and deletion' })
  expect(guide.getAttribute('href')).toMatch(/privacy\.md#dictation-retention-and-deletion$/)
  const group = screen.getByRole('radiogroup')
  const cancel = button('Cancel')
  const action = button('Choose an option')
  const order = [screen.getByText(/^Before recording/), guide, group, cancel, action]
  for (const [index, element] of order.slice(1).entries()) {
    expect(order[index]!.compareDocumentPosition(element) & Node.DOCUMENT_POSITION_FOLLOWING).toBeTruthy()
  }
  expect(action.closest('.sticky')).toBeNull()
  expect(action.parentElement?.classList.contains('flex-col')).toBe(true)
  fireEvent.click(cancel)
  expect(onClose).toHaveBeenCalledOnce()
  expect(onConfirm).not.toHaveBeenCalled()
})

it('returns to the options title after resetting from start', () => {
  openOptions(false, hosted, true)
  expect(screen.getByRole('dialog', { name: 'Use hosted dictation?' })).toBeTruthy()
  fireEvent.click(button('Reset now'))
  expect(screen.getByRole('dialog', { name: 'Dictation options' })).toBeTruthy()
  expect(screen.getAllByRole('button')).toEqual([button('Close')])
})

it('closes without announcing a reset when the destination changed', () => {
  const onClose = vi.fn()
  render(<DictationOptions local hosted saved={hosted} unsaved={null} starting={false}
    onClose={onClose} onConfirm={vi.fn()} restore={vi.fn()} onReset={() => 'not-applied'} />)
  fireEvent.click(button('Reset now'))
  expect(onClose).toHaveBeenCalledOnce()
  expect(screen.getByRole('status').textContent).toBe('')
})
