import { render, screen } from '@testing-library/react'
import { useEffect, useRef } from 'react'
import { DictationNotice } from '@/components/dictation/dictation-notice'
import { setDictationState } from '@/components/dictation/state'

function Notice({ text }: { text: string }) {
  const ref = useRef<HTMLTextAreaElement>(null)
  useEffect(() => setDictationState(ref, { notice: { text, error: true } }), [text])
  return (
    <>
      <textarea ref={ref} />
      <DictationNotice textarea={ref} />
    </>
  )
}

test.each(['sudo cloudfield-server dictation install', 'sudo cloudfield-server dictation install', 'sudo cfd-server dictation install'])(
  'shows %s as a command',
  (command) => {
    render(<Notice text={`dictation is not installed; run ${command}`} />)
    expect(screen.getByText(command).tagName).toBe('CODE')
  },
)
