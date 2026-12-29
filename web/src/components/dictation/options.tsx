import { useRef, useState } from 'react'
import { ArrowUpRight, Mic } from '@/components/icons'
import { Button } from '@/components/ui/button'
import { Dialog, DialogContent, DialogDescription, DialogFooter, DialogHeader, DialogTitle } from '@/components/ui/dialog'
import { ChoiceCard, RadioGroup } from '@/components/ui/radio'
import { cn, focusRing } from '@/lib/utils'
import type { DictationProvider } from '@/store/ui'
import { disclosure, guides, hostedTerms, type Choice } from './choice'

export function DictationOptions({ local, hosted, saved, starting, onClose, onConfirm, onReset, restore }: {
  local: boolean
  hosted: boolean
  saved: Choice | null
  starting: boolean
  onClose: () => void
  onConfirm: (provider: DictationProvider) => void
  onReset: () => void
  restore: (started: boolean) => void
}) {
  const changed = saved?.provider === 'deepgram' && saved.terms !== hostedTerms
  const [choice, select] = useState<DictationProvider | ''>(
    !local ? 'deepgram' : !hosted ? 'local' : changed ? '' : saved?.provider ?? 'local',
  )
  const line = useRef<HTMLParagraphElement>(null)
  const started = useRef(false)
  const [reset, setReset] = useState(false)
  const closeOnly = reset && !local
  const action = !choice ? 'Choose an option'
    : starting ? (choice === 'local' ? 'Use local and start' : 'Use hosted and start')
    : choice === 'deepgram' ? 'Use hosted' : 'Save choice'
  return (
    <Dialog open onOpenChange={onClose}>
      <DialogContent size="md" showCloseButton={!closeOnly}
        onOpenAutoFocus={(event) => {
          event.preventDefault()
          if (event.target instanceof HTMLElement) event.target.focus()
        }}
        onCloseAutoFocus={(event) => {
          event.preventDefault()
          restore(started.current)
        }}>
        <DialogHeader icon={<Mic />}>
          <DialogTitle>{local || reset || !starting ? 'Dictation options' : 'Use hosted dictation?'}</DialogTitle>
        </DialogHeader>
        <DialogDescription asChild>
          <div className="grid min-w-0 gap-2 wrap-anywhere">
            {hosted ? (
              <>
                {changed && <p>The hosted dictation details have changed. Review them to continue.</p>}
                <p>{disclosure[0]}</p>
                <ul className="grid list-disc gap-1 pl-4">
                  {disclosure.slice(1).map((text) => <li key={text}>{text}</li>)}
                </ul>
                <div className="flex flex-wrap gap-x-4 gap-y-1">
                  {guides.map(([label, anchor]) => (
                    <a key={anchor} href={`https://github.com/cloudfield-ai/cloudfield/blob/main/docs/privacy.md#${anchor}`}
                      target="_blank" rel="noreferrer" className={cn(focusRing, 'inline-flex items-center gap-1 rounded-chip text-accent underline-offset-3 hover:underline')}>
                      {label} <ArrowUpRight aria-hidden className="size-3.25" />
                    </a>
                  ))}
                </div>
              </>
            ) : (
              <>
                {saved && <p>Hosted dictation isn’t available now. Your saved choice hasn’t changed.</p>}
                <p>Your Cloudfield server transcribes the audio.</p>
              </>
            )}
          </div>
        </DialogDescription>
        {local && hosted && (
          <RadioGroup aria-label="Transcribe with" value={choice} onValueChange={(value) => select(value as DictationProvider)}>
            <ChoiceCard value="local" label="Local server" description="Your Cloudfield server transcribes the audio." />
            <ChoiceCard value="deepgram" label="Hosted, Deepgram (US)" description="Audio leaves your server, as described above." />
          </RadioGroup>
        )}
        <div className="grid min-w-0 gap-2 wrap-anywhere text-ui-sm text-muted">
          <p>This browser remembers your choice for this member and server.</p>
          <p tabIndex={-1} ref={line}>{saved ? `${changed ? 'No longer active' : 'Saved choice'}: ${saved.provider === 'local' ? 'Local server' : 'Hosted, Deepgram (US)'}` : 'No saved choice'}</p>
          {saved && (
            <>
              <p>Reset takes effect immediately in this browser. Cancel won’t undo it. Resetting doesn’t delete existing records.</p>
              <Button type="button" variant="secondary" size="sm" className="justify-self-start" onClick={() => {
                onReset()
                select(local ? 'local' : '')
                setReset(true)
                line.current?.focus()
              }}>Reset now</Button>
            </>
          )}
          <p role="status">{reset && (local
            ? 'Choice reset. The microphone will use local dictation.'
            : 'Choice reset. Hosted dictation will ask before using the microphone.')}</p>
        </div>
        <DialogFooter className="flex-col">
          {closeOnly ? (
            <Button type="button" onClick={onClose}>Close</Button>
          ) : (
            <>
              <Button type="button" variant="secondary" onClick={onClose}>Cancel</Button>
              <Button type="button" disabled={!choice} onClick={() => {
                if (!choice) return
                started.current = starting
                onConfirm(choice)
              }}>{action}</Button>
            </>
          )}
        </DialogFooter>
      </DialogContent>
    </Dialog>
  )
}
