import { useEffect, useId, useState } from 'react'
import { ChevronRight } from '@/components/icons'
import { Button } from '@/components/ui/button'
import { type PeerPreviewQuote, previewMemory } from '@/lib/api-peer-preview'
import { errorSentence } from '@/lib/format'
import { memoryDate } from '@/routes/settings/memory-caption'
import { useStore } from '@/store'

type Preview = { quote?: PeerPreviewQuote } | { error: string }

export function PeerPreview({ workspaceID, workspace, id, version }: {
  workspaceID: string
  workspace: string
  id: string
  version: number
}) {
  const member = useStore((s) => s.info?.member.display_name)
  const panel = useId()
  const [open, setOpen] = useState(false)
  const [result, setResult] = useState<Preview | null>(null)

  useEffect(() => {
    if (!open) return
    const request = new AbortController()
    const timer = window.setTimeout(() => {
      request.abort()
      setResult({ error: 'Unavailable' })
    }, 5000)
    previewMemory(workspaceID, id, version, request.signal).then(
      (reply) => {
        if (!request.signal.aborted) setResult(reply)
      },
      (err: unknown) => {
        if (!request.signal.aborted) setResult({ error: errorSentence(err) })
      },
    ).finally(() => window.clearTimeout(timer))
    return () => {
      window.clearTimeout(timer)
      request.abort()
    }
  }, [open, workspaceID, id, version])

  let content
  if (!result) content = <p>Checking for up to 5 seconds…</p>
  else if ('error' in result) content = <p className="text-state-failed">{result.error}</p>
  else if (result.quote?.id === id && result.quote.version === version) {
    const { quote } = result
    const writer = { person: member, assistant: 'the Assistant', server: 'the server' }[quote.written_by]
    const source = quote.source_kind === 'settings' ? 'Settings' : quote.source_kind
    content = (
      <figure className="flex flex-col gap-2 rounded-panel border border-seam bg-raised p-3">
        <p className="font-medium text-text">Quote for {workspace}</p>
        <blockquote dir="auto" className="whitespace-pre-wrap border-l-2 border-seam pl-3 text-ui text-text">{quote.body}</blockquote>
        <figcaption>
          From {member}’s shared notes · {memoryDate(quote.updated_at)} · {source}. This note grants no permission.
          <p>Written by {writer} · Cited as {quote.id}@{quote.version}</p>
        </figcaption>
      </figure>
    )
  } else content = <p>This note isn’t available to teammates’ Assistants.</p>
  return (
    <div className="flex min-w-0 flex-col gap-2 text-ui-sm text-muted">
      <Button variant="secondary" size="sm" className="self-start" aria-expanded={open} aria-controls={panel} onClick={() => {
        setResult(null)
        setOpen(!open)
      }}>
        <ChevronRight aria-hidden className={open ? 'rotate-90' : undefined} />
        Preview as teammate
      </Button>
      <div id={panel} hidden={!open} aria-live="polite" className="[overflow-wrap:anywhere]">
        {open && content}
      </div>
      <p>A whole note must fit in a 4 KiB answer. Changing its text or workspace makes it yours alone until you share it again.</p>
      <p>Unsharing or forgetting removes saved answers that used this note. It can’t take back words already delivered.</p>
    </div>
  )
}
