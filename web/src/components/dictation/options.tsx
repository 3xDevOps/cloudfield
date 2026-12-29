import { useLayoutEffect, useRef, useState } from 'react'
import { ArrowUpRight, Mic } from '@/components/icons'
import { Button } from '@/components/ui/button'
import { Dialog, DialogContent, DialogDescription, DialogFooter, DialogHeader, DialogTitle } from '@/components/ui/dialog'
import { ChoiceCard, RadioGroup } from '@/components/ui/radio'
import { cn, focusRing } from '@/lib/utils'
import type { DictationProvider } from '@/store/ui'
import { disclosure, guides, hostedTerms, storageWarning, type Choice, type UnsavedChoice } from './choice'

export function DictationOptions({ local, hosted, saved, unsaved, starting, onClose, onConfirm, onReset, restore }: {
  local: boolean
  hosted: boolean
  saved: Choice | null
  unsaved: UnsavedChoice
  starting: boolean
  onClose: () => void
  onConfirm: (provider: DictationProvider) => boolean
  onReset: () => 'saved' | 'unsaved' | 'not-applied'
  restore: (started: boolean) => void
}) {
  const changed = saved?.provider === 'deepgram' && saved.terms !== hostedTerms
  const unknown = saved?.provider === 'deepgram' && saved.terms === null
  const [choice, select] = useState<DictationProvider | ''>(
    !local ? 'deepgram' : !hosted ? 'local' : changed ? '' : saved?.provider ?? 'local',
  )
  const line = useRef<HTMLParagraphElement>(null)
  const started = useRef(false)
  const [attempt, setAttempt] = useState<{ saved: boolean } | null>(null)
  const reset = attempt?.saved && !unsaved
  useLayoutEffect(() => {
    if (!attempt) return
    line.current?.focus()
    if (!attempt.saved) line.current?.scrollIntoView?.({ block: 'center' })
  }, [attempt])
  const closeOnly = attempt !== null && !local
  const retryReset = unsaved === 'reset'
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
          <DialogTitle>{local || attempt || !starting ? 'Dictation options' : 'Use hosted dictation?'}</DialogTitle>
        </DialogHeader>
        <DialogDescription asChild>
          <div className="grid min-w-0 gap-2 wrap-anywhere">
            {hosted ? (
              <>
                {changed && <p>{unknown ? 'Review the hosted dictation details to continue.' : 'The hosted dictation details have changed. Review them to continue.'}</p>}
                <p>{disclosure[0]}</p>
                <ul className="grid list-disc gap-1 pl-4">
                  {disclosure.slice(1).map((text) => <li key={text}>{text}</li>)}
                </ul>
                <div className="flex flex-wrap gap-x-4 gap-y-1">
                  {guides.map(([label, anchor]) => (
                    <a key={anchor} href={`https://github.com/cloudfield-ai/cloudfield/blob/main/docs/privacy.md#${anchor}`}
                      target="_blank" rel="noreferrer" className={cn(focusRing, 'inline-flex min-h-11 items-center gap-1 rounded-chip text-accent underline-offset-3 hover:underline sm:min-h-0')}>
                      {label} <ArrowUpRight aria-hidden className="size-3.25" />
                    </a>
                  ))}
                </div>
              </>
            ) : (
              <>
                {saved && !unsaved && <p>Hosted dictation isn’t available now. Your saved choice hasn’t changed.</p>}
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
          {!unsaved && <p>This browser remembers your choice for this member and server.</p>}
          <p tabIndex={-1} ref={line} className={unsaved ? 'font-medium text-text' : undefined}>
            {retryReset ? 'Reset in this tab only. Save unconfirmed.'
              : unsaved === 'local' ? 'Local in this tab only. Save unconfirmed.'
              : unsaved === 'unidentified' ? 'Server not identified'
              : unknown ? "Saved choice: couldn't be confirmed"
              : saved ? `${changed ? 'No longer active' : 'Saved choice'}: ${saved.provider === 'local' ? 'Local server' : 'Hosted, Deepgram (US)'}` : 'No saved choice'}
          </p>
          {unsaved === 'local' && (
            <p className="text-text">
              {!local ? 'Local dictation is unavailable. Use Reset now to clear the choice.'
                : starting ? 'To save without recording, reopen Dictation options.'
                : choice === 'local' ? 'Press Save choice to retry.' : 'To retry, select Local server and press Save choice.'}
            </p>
          )}
          {(saved || unsaved) && (
            <>
              {!unsaved && <p>Reset takes effect immediately in this browser. Cancel won’t undo it. Resetting doesn’t delete existing records.</p>}
              <Button type="button" variant={retryReset ? 'primary' : 'secondary'} size="sm" className="justify-self-start" onClick={() => {
                const result = onReset()
                if (result === 'not-applied') return onClose()
                select(local ? 'local' : '')
                setAttempt({ saved: result === 'saved' })
              }}>Reset now</Button>
            </>
          )}
          <p role="status" className={unsaved ? 'text-text' : undefined}>
            {unsaved === 'unidentified' && 'A choice for a server at this address couldn’t be saved. An earlier choice may return after reload. Check Dictation options when the server reconnects.'}
            {unsaved === 'local' && storageWarning}
            {(reset || retryReset) && (
              <>
                {reset ? 'Choice reset.' : 'Press Reset now to retry. ' + storageWarning}
                {local ? ' The microphone will use local dictation. Cancel won’t undo the reset.' : ' Hosted dictation will ask before using the microphone.'}
              </>
            )}
          </p>
        </div>
        <DialogFooter className="flex-col">
          {closeOnly ? (
            <Button type="button" variant={retryReset ? 'secondary' : 'primary'} onClick={onClose}>Close</Button>
          ) : (
            <>
              <Button type="button" variant="secondary" onClick={onClose}>Cancel</Button>
              <Button type="button" variant={retryReset ? 'secondary' : 'primary'} disabled={!choice} onClick={() => {
                if (!choice) return
                started.current = onConfirm(choice) && starting
              }}>{action}</Button>
            </>
          )}
        </DialogFooter>
      </DialogContent>
    </Dialog>
  )
}
