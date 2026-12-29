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
      <DictationOptions local={local} hosted saved={saved} starting={starting}
        onClose={onClose} onConfirm={onConfirm} restore={vi.fn()}
        onReset={() => { onReset(); setSaved(null) }} />
    )
  }
  render(<Settings />)
  return { onConfirm, onClose, onReset }
}

it('shows only Close after resetting hosted settings', () => {
  const { onConfirm, onClose, onReset } = openOptions(false, hosted)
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
  expect(screen.getByRole('radio', { name: /Local server/ }).getAttribute('aria-checked')).toBe('true')
  expect(button('Save choice').hasAttribute('disabled')).toBe(false)
  fireEvent.click(screen.getByRole('radio', { name: /Hosted, Deepgram/ }))
  expect(onConfirm).not.toHaveBeenCalled()
  fireEvent.click(button('Use hosted'))
  expect(onConfirm).toHaveBeenCalledWith('deepgram')
})

it('waits for selection when hosted details change', () => {
  const { onConfirm } = openOptions(true, { ...hosted, terms: hostedTerms - 1 })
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
