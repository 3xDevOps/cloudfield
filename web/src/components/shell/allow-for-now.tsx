import { useEffect, useId, useRef, useState } from 'react'
import { Confirm } from '@/components/confirm'
import { Badge } from '@/components/ui/badge'
import { Button } from '@/components/ui/button'
import { Callout } from '@/components/ui/callout'
import { Collapsible, CollapsibleContent, CollapsibleTrigger } from '@/components/ui/collapsible'
import { RadioPills, RadioPillsItem } from '@/components/ui/radio-pills'
import { ServerText } from '@/components/ui/server-text'
import { Switch } from '@/components/ui/switch'
import { api } from '@/lib/api'
import { useClockText } from '@/lib/clock'
import { clockTime, message } from '@/lib/format'
import { allowed } from '@/lib/permissions'
import { useAttentionSupported } from '@/routes/needs-you/attention'
import { useStore } from '@/store'
import { changeAllowForNow, refreshAllowForNow, turnOffAllowForNow, useAllowForNow, useAllowForNowSupported } from '@/store/allow-for-now'
import { useSelf, useStale } from '@/store/hooks'

function Pending({ count }: { count: number }) {
  const navigate = useStore((s) => s.navigate)
  const attention = useAttentionSupported()
  if (!count) return null
  return (
    <div className="flex flex-wrap items-center gap-x-2 text-ui-sm text-muted">
      <span>{count} pending {count === 1 ? 'request still needs' : 'requests still need'} a person.</span>
      {attention && <Button variant="link" size="sm" onClick={() => navigate('needs-you')}>Review in Needs you</Button>}
    </div>
  )
}

function TurnOn({ was, onClose, focusAfter }: { was: string; onClose: () => void; focusAfter: () => void }) {
  const { result, busy, skew } = useAllowForNow()
  const [hours, setHours] = useState<1 | 8 | 24>(8)
  const until = useClockText((now) => clockTime(new Date(now + skew + hours * 3_600_000).toISOString(), now + skew))
  const stale = useStale()
  const canLaunch = allowed('launch', useSelf())
  const changed = stale || !canLaunch || result?.revision !== was || result?.denied
  return (
    <Confirm
      title="Turn on Always allow for now?"
      description="Cloudfield will approve eligible tool requests in open and new sessions you launched and own, even where you chose Ask me."
      action={changed ? undefined : `Turn on for ${hours} ${hours === 1 ? 'hour' : 'hours'}`}
      onConfirm={() => changeAllowForNow(api, () => api.allowForNow({ state: 'on', was, hours }))}
      onClose={onClose}
      focusAfter={focusAfter}
    >
      <Callout tone="warning">Agents can run commands and change files before you review them.</Callout>
      <div className="flex flex-col gap-2">
        <RadioPills aria-label="Duration" value={String(hours)} disabled={busy || changed} onValueChange={(next) => setHours(Number(next) as 1 | 8 | 24)}>
          <RadioPillsItem value="1">1 hour</RadioPillsItem>
          <RadioPillsItem value="8">8 hours</RadioPillsItem>
          <RadioPillsItem value="24">24 hours</RadioPillsItem>
        </RadioPills>
        <p className="text-ui">Until <strong className="font-medium tabular-nums">{until}</strong>, even if you stay active. Turn off early in Status to restore each session’s setting.</p>
      </div>
      {result && <Pending count={result.pending} />}
      <Collapsible>
        <CollapsibleTrigger className="-ml-1 w-auto text-ui-sm text-muted hover:text-text">Some requests still ask you</CollapsibleTrigger>
        <CollapsibleContent className="overflow-hidden">
          <p className="pt-1.5 text-ui-sm text-muted">Sudo, plans, mode changes, questions, links, forms and ambiguous requests still need a person. Requests wait while another member controls a session.</p>
        </CollapsibleContent>
      </Collapsible>
      {changed && !busy && <Callout tone="warning" role="alert">Check the current setting in Status before trying again.</Callout>}
    </Confirm>
  )
}

export function AllowForNowRow() {
  const id = useId()
  const turnOff = useRef<HTMLButtonElement>(null)
  const { result, error, busy } = useAllowForNow()
  const supported = useAllowForNowSupported()
  const stale = useStale()
  const canLaunch = allowed('launch', useSelf())
  const [confirm, setConfirm] = useState<string>()
  const [failure, setFailure] = useState<string>()
  useEffect(() => {
    if (supported && !stale) void refreshAllowForNow()
  }, [supported, stale])
  if (!supported || (!canLaunch && !result?.active)) return null
  const count = result && `${result.sessions} open session${result.sessions === 1 ? '' : 's'}`
  const off = (was: string) => {
    setFailure(undefined)
    void turnOffAllowForNow(was).catch((err) => setFailure(message(err)))
  }
  return (
    <div className="flex min-w-0 flex-col gap-2 border-b border-seam px-1 pb-3">
      {result?.active ? (
        <>
          <div className="flex flex-wrap items-center justify-between gap-2">
            <Badge tone="warning">Always allow until {clockTime(result.expires_at)}</Badge>
            <Button ref={turnOff} size="sm" variant="secondary" busy={busy} disabled={stale} onClick={() => off(result.revision)}>Turn off now</Button>
          </div>
          <p className="text-ui-sm text-muted">You turned this on at {clockTime(result.set_at)} for {count} and new sessions you launch and own.</p>
          <Pending count={result.pending} />
        </>
      ) : (
        <div className="flex items-center justify-between gap-3">
          <div className="flex flex-col gap-0.5">
            <label htmlFor={id} className="text-ui font-medium">Always allow for now</label>
            <p id={`${id}-help`} className="text-ui-sm text-muted">
              {result?.denied ? 'A super admin disabled this on the server.' : result ? `Approve eligible tool requests in ${count} and new sessions you launch and own.` : !error && 'Checking your setting…'}
            </p>
          </div>
          <Switch id={id} aria-describedby={`${id}-help`} checked={false} disabled={busy || stale || !result || result.denied} onCheckedChange={() => setConfirm(result?.revision)} />
        </div>
      )}
      {(failure || error) && (
        <Callout tone="failed" role="alert" actions={<Button size="sm" variant="secondary" onClick={() => { setFailure(undefined); void refreshAllowForNow() }}>Retry</Button>}>
          <ServerText text={failure ?? error!} />
        </Callout>
      )}
      {confirm !== undefined && <TurnOn was={confirm} onClose={() => setConfirm(undefined)} focusAfter={() => turnOff.current?.focus()} />}
    </div>
  )
}
