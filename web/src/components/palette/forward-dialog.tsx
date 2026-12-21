import { useState } from 'react'
import { ForwardLink } from '@/components/forward-link'
import { Cable } from '@/components/icons'
import { Button } from '@/components/ui/button'
import { Callout } from '@/components/ui/callout'
import {
  Dialog,
  DialogContent,
  DialogDescription,
  DialogFooter,
  DialogHeader,
  DialogTitle,
  stickyFooterClass,
} from '@/components/ui/dialog'
import { FormField } from '@/components/ui/form-field'
import { InsetList, InsetListItem } from '@/components/ui/inset-list'
import { Input } from '@/components/ui/input'
import { api } from '@/lib/api'
import { errorSentence } from '@/lib/format'
import { useReturnFocus } from '@/lib/hooks'
import { refreshForwards, runOnly, runOnlyReason, useForwards } from '@/lib/ports'
import { useStore } from '@/store'
import { useCapability } from '@/store/hooks'

export function ForwardDialog() {
  const returnFocus = useReturnFocus()
  const target = useStore((s) => s.paletteForwardTarget)
  const close = useStore((s) => s.closePaletteDialog)
  const cap = useCapability()
  const [port, setPort] = useState('')
  const status = useForwards(target)
  const forwards = status?.forwards
  const [starting, setStarting] = useState(false)
  const [stopping, setStopping] = useState<number | null>(null)
  const [error, setError] = useState<string | null>(null)
  const [silent, setSilent] = useState<number | null>(null)

  const runID = target?.startsWith('run:') ? target.slice('run:'.length) : null
  const place = runID ? 'the session' : 'your environment'

  const loopback = runID && cap.hasLocal('forward.site')

  const start = async () => {
    if (!target || starting) return
    const value = Number(port)
    if (!Number.isInteger(value) || value < 1 || value > 65535) {
      setError('Port must be between 1 and 65535')
      return
    }
    setStarting(true)
    setError(null)
    setSilent(null)
    try {
      if (runID && cap.hasMethod('dev.port.list')) {
        const { ports } = await api.devPortList({ run_id: runID })
        const listening = ports.find((item) => item.port === value)
        if (!loopback && listening && runOnly(listening)) throw new Error(runOnlyReason(listening))
        if (!listening) setSilent(value)
      }
      await api.localForwardStart(target, value)
      refreshForwards()
    } catch (err) {
      setSilent(null)
      setError(`Forward failed: ${errorSentence(err)}`)
    } finally {
      setStarting(false)
    }
  }

  const stop = async (forwardPort: number) => {
    if (!target || stopping !== null) return
    setStopping(forwardPort)
    setError(null)
    try {
      await api.localForwardStop(target, forwardPort)
      refreshForwards()
    } catch (err) {
      setError(`Stop failed: ${errorSentence(err)}`)
    } finally {
      setStopping(null)
    }
  }

  return (
    <Dialog open onOpenChange={close}>
      <DialogContent {...returnFocus}>
        <DialogHeader icon={<Cable />}>
          <DialogTitle>
            {runID ? 'Forward a port from this session' : 'Forward a port from your environment'}
          </DialogTitle>
          <DialogDescription>
            Opens a port on this computer and carries its connections to {place}, until you stop it or quit Cloudfield.
          </DialogDescription>
        </DialogHeader>
        <form
          id="forward-port"
          className="flex min-w-0 flex-col gap-3.5"
          onSubmit={(event) => {
            event.preventDefault()
            void start()
          }}
        >
          <FormField
            label="Port"
            help={loopback ? 'Forward any TCP service to the same port on this computer. For websites, Browser > Ports picks a free port automatically.' : 'A forward reaches a server listening on 0.0.0.0, not one bound to 127.0.0.1.'}
          >
            <Input
              autoFocus
              type="number"
              min={1}
              max={65535}
              step={1}
              inputMode="numeric"
              value={port}
              onChange={(event) => setPort(event.target.value)}
            />
          </FormField>
          {(error || status?.error) && <Callout role="alert" tone="failed">{error || status?.error}</Callout>}
          {silent !== null && (
            <p role="status" className="text-ui-sm text-muted">
              Nothing in the session is listening on port {silent} yet. Its link works once something does.
            </p>
          )}
          <section className="flex min-w-0 flex-col gap-1.5" aria-label="Forwarded ports">
            <h3 className="text-ui font-medium text-text">Forwarded ports</h3>
            {status?.error ? null : !forwards ? (
              <p className="text-ui-sm text-muted">Loading forwards…</p>
            ) : forwards.length === 0 ? (
              <p className="text-ui-sm text-muted">None yet</p>
            ) : (
              <InsetList>
                {forwards.map((forward) => (
                  <InsetListItem key={`${forward.target}:${forward.port}`} className="flex-wrap justify-between gap-2">
                    <span className="flex min-w-0 flex-1 flex-wrap items-center gap-x-2 text-ui-sm">
                      <span className="font-code text-text">{forward.port} →</span>
                      <ForwardLink forward={forward} />
                      <span className="text-muted">
                        {forward.conns === 1 ? '1 connection' : `${forward.conns} connections`}
                      </span>
                    </span>
                    <Button
                      type="button"
                      variant="secondary"
                      size="sm"
                      busy={stopping === forward.port}
                      disabled={stopping !== null && stopping !== forward.port}
                      onClick={() => void stop(forward.port)}
                    >
                      Stop
                    </Button>
                  </InsetListItem>
                ))}
              </InsetList>
            )}
          </section>
        </form>
        <DialogFooter className={stickyFooterClass}>
          <Button variant="secondary" onClick={close}>
            Close
          </Button>
          <Button type="submit" form="forward-port" busy={starting} disabled={!target}>
            Forward
          </Button>
        </DialogFooter>
      </DialogContent>
    </Dialog>
  )
}
