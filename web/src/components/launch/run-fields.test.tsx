import { render, screen } from '@testing-library/react'
import { TaskField } from '@/components/launch/run-fields'

vi.mock('@/components/dictation/dictation-notice', () => ({ DictationNotice: () => <p>No speech was recognized.</p> }))
vi.mock('@/components/dictation/dictation-button', () => ({ DictationButton: () => <button type="button">Dictate</button> }))

const follows = (first: Node, second: Node) => (first.compareDocumentPosition(second) & Node.DOCUMENT_POSITION_FOLLOWING) !== 0

it('says Background needs a task beside the label, above the box', () => {
  render(<TaskField mode="headless" task="" onTask={vi.fn()} />)
  const box = screen.getByRole('textbox', { name: 'Task' })
  const line = screen.getByText('Required in Background mode.')
  expect(box.getAttribute('aria-describedby')).toBe(line.id)
  expect(follows(line, box)).toBe(true)
})

it('puts a dictation notice under the tools row, so neither the text nor the tools move', () => {
  render(<TaskField mode="acp" task="" onTask={vi.fn()} />)
  expect(follows(screen.getByRole('button', { name: 'Dictate' }), screen.getByText('No speech was recognized.'))).toBe(true)
})
