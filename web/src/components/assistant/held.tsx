import { useId, useState } from 'react'
import { toast } from 'sonner'
import { Button } from '@/components/ui/button'
import { Callout } from '@/components/ui/callout'
import { ApiError, type Api } from '@/lib/api'
import { resumePaused, type AssistantResume } from '@/lib/assistant-types'
import { clockTime, message } from '@/lib/format'
import { useStore } from '@/store'
import { refreshAssistant } from '@/store/assistant-stream'

const codeConflict = -32003

const heldLine = 'Held since you turned the Assistant off: your approval rules, grants and auto-approval ask on a card until you resume them.'
const heldRest = ': your approval rules, grants and auto-approval ask on a card until you resume them.'
const resumedLine = 'Resumed: a Pause or a revoked grant still stops what it covers.'
const stillStopped = (reason: string) => `Still stopped: ${reason}`
const ownPause = (text: string) => text.replaceAll(resumePaused, 'paused until you run cloudfield grant resume')

function isResume(data: unknown): data is AssistantResume {
  const list = data as Partial<AssistantResume> | undefined
  return typeof list?.digest === 'string' && Array.isArray(list.items)
}

/**
 * The hold turning the Assistant off wrote, while it stands: what it keeps and **Resume these**. The panel shows one
 * line with the list behind a disclosure; Settings shows the list open, with when the hold began.
 */
export function HeldResume({ client, where }: { client: Api; where: 'panel' | 'settings' }) {
  const resume = useStore((s) => s.assistantStatus?.resume)
  if (!resume) return null
  return <Held key={resume.digest} resume={resume} client={client} where={where} />
}

function Held({ resume, client, where }: { resume: AssistantResume; client: Api; where: 'panel' | 'settings' }) {
  const [changed, setChanged] = useState<AssistantResume | null>(null)
  const [busy, setBusy] = useState(false)
  const [error, setError] = useState<string | null>(null)
  const [open, setOpen] = useState(where === 'settings')
  const listID = useId()
  const list = changed ?? resume

  const resumeThese = () => {
    setBusy(true)
    setError(null)
    client.assistantResume(list.digest).then(async ({ resumed }) => {
      if (resumed) toast.success(resumedLine)
      await refreshAssistant(useStore, client)
    }, (err: unknown) => {
      if (err instanceof ApiError && err.code === codeConflict && isResume(err.data)) setChanged(err.data)
      setError(message(err))
    }).finally(() => setBusy(false))
  }

  const line = where === 'settings'
    ? <>Held since <time dateTime={list.held_since}>{clockTime(list.held_since)}</time>{heldRest}</>
    : heldLine
  const items = (
    <ul id={listID} hidden={!open} className="flex list-disc flex-col gap-1 pl-5 text-ui-sm">
      {list.items.map((item) => (
        <li key={`${item.kind}:${item.id}`} className="break-words">
          {ownPause(item.wording)}
          {item.inactive && <p className="text-muted">{stillStopped(ownPause(item.inactive))}</p>}
        </li>
      ))}
    </ul>
  )
  return (
    <Callout tone="needs-you" role="status" className={where === 'panel' ? 'mx-3 mt-3 shrink-0' : undefined}>
      <p>{line}</p>
      {where === 'settings' && items}
      <div className="mt-1 flex flex-wrap items-center gap-x-3 gap-y-2">
        <Button size="sm" className="max-md:w-full" disabled={busy} onClick={resumeThese}>{busy ? 'Resuming…' : 'Resume these'}</Button>
        {where === 'panel' && (
          <Button variant="link" size="sm" aria-expanded={open} aria-controls={listID} onClick={() => setOpen(!open)}>
            {`What resumes (${list.items.length})`}
          </Button>
        )}
      </div>
      {where === 'panel' && items}
      {error && <p role="alert" className="text-ui-sm text-state-failed">{error}</p>}
    </Callout>
  )
}
