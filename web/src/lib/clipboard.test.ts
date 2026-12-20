import type * as React from 'react'
import { toast } from 'sonner'
import { noteTextOnlyPaste } from '@/lib/clipboard'

vi.mock('sonner', () => ({ toast: { info: vi.fn() } }))

const paste = (text: string, files: File[]) =>
  ({ clipboardData: { files, items: [], getData: (type: string) => (type === 'text/plain' ? text : '') } }) as unknown as React.ClipboardEvent

const png = new File([new Uint8Array(4)], 'shot.png', { type: 'image/png' })

test('a picture pasted into a text-only field says where it can go', () => {
  noteTextOnlyPaste(paste('', [png]), 'Paste images into the session.')
  expect(toast.info).toHaveBeenCalledExactlyOnceWith('Paste images into the session.')
})

test('text with a picture of itself, as Office copies it, pastes quietly', () => {
  noteTextOnlyPaste(paste('Q3 totals', [png]), 'Paste images into the session.')
  noteTextOnlyPaste(paste('plain', []), 'Paste images into the session.')
  expect(toast.info).not.toHaveBeenCalled()
})
