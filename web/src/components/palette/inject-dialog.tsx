import { useState } from 'react'
import { toast } from 'sonner'
import { errorSentence } from '@/lib/format'
import type { RoomPostResult } from '@/lib/types'
import { Button } from '@/components/ui/button'
import {
  Dialog,
  DialogContent,
  DialogDescription,
  DialogFooter,
  DialogHeader,
  DialogTitle,
} from '@/components/ui/dialog'
import { Label } from '@/components/ui/label'
import { Textarea } from '@/components/ui/textarea'
import { api } from '@/lib/api'
import { noteTextOnlyPaste } from '@/lib/clipboard'
import { agentNotRunning } from '@/lib/needs-you'
import { runLabel } from '@/lib/status'
import { useReturnFocus } from '@/lib/hooks'
import { useStore } from '@/store'

export function deliveryLabel(result: RoomPostResult): string {
  if (result.message.awaits_conversation) return 'held until a conversation opens'
  if (result.message.state === 'sent' && result.message.agent_delivery === 'queued') return 'queued'
  // A message reread after the post can show a failure the receipt did not.
  const failed = result.message.state === 'not_sent' || result.message.state === 'uncertain'
  switch (failed ? result.message.state : (result.receipt ?? result.message.state)) {
    case 'queued':
      return 'queued'
    case 'sent':
      return 'Sent'
    case 'not_sent':
      return 'Not sent'
    case 'uncertain':
      return 'Delivery uncertain'
    default:
      return result.message.state
  }
}

export function InjectDialog() {
  const returnFocus = useReturnFocus()
  const runID = useStore((s) => s.paletteRunID)
  const run = useStore((s) => (s.paletteRunID ? s.runs[s.paletteRunID] : undefined))
  const close = useStore((s) => s.closePaletteDialog)
  const [text, setText] = useState('')
  const [request, setRequest] = useState<{ payload: string; key: string } | null>(null)
  const [sending, setSending] = useState(false)
  const [error, setError] = useState<string | null>(null)

  const send = async () => {
    if (!runID) return
    const payload = text.trim()
    const nextRequest =
      request?.payload === payload ? request : { payload, key: crypto.randomUUID() }
    setRequest(nextRequest)
    setSending(true)
    setError(null)
    try {
      const result = await api.runInject(runID, payload, nextRequest.key)
      setRequest(null)
      const label = deliveryLabel(result)
      const reason = result.message.failure?.message
      // A refused message keeps its draft, so a resend tries again under a fresh key.
      if (result.receipt === 'not_sent' || result.message.state === 'not_sent') {
        setSending(false)
        setError(reason ? `${label}: ${reason}` : label)
        return
      }
      close()
      if (result.receipt === 'uncertain' || result.message.state === 'uncertain') {
        toast.error(label)
      } else {
        toast.success(label === 'queued' && run && agentNotRunning(run) ? 'Queued: the agent is not running' : label)
      }
    } catch (err) {
      setSending(false)
      const detail = `Send failed: ${errorSentence(err)}`
      setError(detail)
      toast.error(detail)
    }
  }

  return (
    <Dialog open onOpenChange={close}>
      <DialogContent {...returnFocus} className="max-h-[calc(100dvh-2rem)] max-w-[min(520px,calc(100%-2rem))] grid-rows-[auto_minmax(0,1fr)_auto] gap-0 overflow-hidden p-0">
        <DialogHeader className="min-w-0 border-b px-3 py-3 pr-10 sm:px-4">
          <DialogTitle>Send a message to the agent</DialogTitle>
          <DialogDescription>
            {run ? runLabel(run) : 'The message lands in the session transcript, attributed to you.'}
          </DialogDescription>
        </DialogHeader>
        <form
          id="inject-message"
          className="min-h-0 min-w-0 space-y-2 overflow-y-auto px-3 py-3 sm:px-4"
          onSubmit={(e) => {
            e.preventDefault()
            void send()
          }}
        >
          <Label htmlFor="inject-text">Message</Label>
          <Textarea
            id="inject-text"
            autoFocus
            rows={5}
            className="max-h-80"
            aria-describedby="inject-help"
            placeholder="Message the agent…"
            value={text}
            onPaste={(event) => noteTextOnlyPaste(event, "This message takes text only. Paste images into the session's message box.")}
            onChange={(e) => {
              const nextText = e.target.value
              setText(nextText)
              setRequest((previous) => (previous && previous.payload !== nextText.trim() ? null : previous))
            }}
          />
          <p id="inject-help" className="text-ui-sm leading-4 text-muted">
            This message is added to the session transcript and delivered to the agent.
          </p>
          {error && (
            <p role="alert" className="break-words text-ui-sm text-state-failed">
              {error}
            </p>
          )}
        </form>
        <DialogFooter className="border-t px-3 py-3 sm:px-4">
          <Button variant="secondary" onClick={close}>
            Cancel
          </Button>
          <Button type="submit" form="inject-message" disabled={sending || !text.trim()}>
            {sending ? 'Sending…' : 'Send'}
          </Button>
        </DialogFooter>
      </DialogContent>
    </Dialog>
  )
}
