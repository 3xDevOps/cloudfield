import { useState } from 'react'
import { toast } from 'sonner'
import { Badge } from '@/components/ui/badge'
import { Button } from '@/components/ui/button'
import { RelativeTime } from '@/components/ui/relative-time'
import { RequestAction } from '@/components/ui/request-choice'
import { api, type Always } from '@/lib/api'
import { message } from '@/lib/format'
import { memberName } from '@/lib/member-name'
import { allowed } from '@/lib/permissions'
import type { Run } from '@/lib/types'
import { cn } from '@/lib/utils'
import { type AlwaysOffer, autoAllowFeature, autoAllowLive, autoAllowSource, followTarget, implicitAllow, memberAlwaysNote, ownChoice, permissionPromptDefaultsFeature, sessionAlwaysNote, stillAsked } from '@/routes/run/auto-allow'
import { sameIdentity, useStore } from '@/store'
import { useSelf } from '@/store/hooks'
import { refreshLaunchDefaults, useLaunchDefaults, useLaunchDefaultsRead } from '@/store/launch-defaults'

export function useAutoAllowSupported(): boolean {
  return useStore((s) => !!s.info?.features?.includes(autoAllowFeature))
}

/** The line under "Always allow in this session". */
function SessionAlwaysNote() {
  return <p className="text-ui-xs text-muted">{sessionAlwaysNote}</p>
}

/** The line under "Always allow in all my sessions", with the real count of running sessions it covers. */
function MemberAlwaysNote({ ownChoice }: { ownChoice: boolean }) {
  useLaunchDefaultsRead()
  const sessions = useLaunchDefaults((s) => s.result?.permission_prompts?.sessions)
  const defaults = useStore((s) => s.info?.features?.includes(permissionPromptDefaultsFeature))
  return (
    <p className="text-ui-xs text-muted">
      {memberAlwaysNote(sessions, ownChoice)}
      {defaults && ' New sessions also bypass agent prompts where possible in every mode, including on shared accounts.'}
    </p>
  )
}

/** What a read after an always answer verified: whether the session's record landed, and the member setting (undefined when unread or implicit). */
export interface AlwaysRead {
  run: boolean
  setting?: 'ask' | 'allow'
}

/**
 * After an answer with `always`, read what the server holds: the session's record carries `auto_allow`, and "all my
 * sessions" changes the launch defaults. A failed answer may have reached the agent, and taken its card away, before the
 * choice failed, and a lost reply does not say whether it was saved: say so.
 */
export async function readAfterAlways(runID: string, always: Always, err?: unknown): Promise<AlwaysRead> {
  if (err !== undefined) toast.error(`Always allow may not be on, check the session's Details: ${message(err)}`)
  const same = sameIdentity()
  const run = await api.runGet(runID).then((fresh) => {
    if (!same()) return false
    useStore.getState().upsertRun(fresh)
    return true
  }, () => false)
  if (always !== 'member') return { run }
  // Only the read this call started counts: one superseded by a newer read says nothing about this answer.
  const read = await refreshLaunchDefaults()
  const prompts = read?.permission_prompts
  if (implicitAllow(prompts, useStore.getState().info?.features?.includes(permissionPromptDefaultsFeature))) return { run }
  return { run, setting: prompts?.state }
}

/**
 * Cloudfield's two Always allow answers to one request, each with its scope in words, as the session's card and
 * the Needs you page's card show them. `label` gives a button's text, which reads "Sending…" while that answer is sent.
 */
export function AlwaysAllowChoices({ offer, label, disabled, onAnswer, stacked = false, className }: {
  offer: AlwaysOffer
  /** Each choice on its own line at every width, as on a list of cards; else two columns on a wide card. */
  stacked?: boolean
  label: (scope: Always, text: string) => string
  disabled: boolean
  onAnswer: (scope: Always) => void
  className?: string
}) {
  const choice = (scope: Always, text: string) => (
    <RequestAction label={label(scope, text)} disabled={disabled} onClick={() => { if (!disabled) onAnswer(scope) }} />
  )
  return (
    <div className={cn('flex min-w-0 flex-col gap-3', className)}>
      <div role="group" aria-label="Always allow" className={cn('grid min-w-0 gap-3', !stacked && '@min-[36rem]:grid-cols-2')}>
        <div className="flex min-w-0 flex-col items-stretch gap-1.5 @min-[36rem]:items-start">
          {choice('session', 'Always allow in this session')}
          <SessionAlwaysNote />
        </div>
        {offer.member && (
          <div className="flex min-w-0 flex-col items-stretch gap-1.5 @min-[36rem]:items-start">
            {choice('member', 'Always allow in all my sessions')}
            <MemberAlwaysNote ownChoice={offer.ownChoice} />
          </div>
        )}
      </div>
      <p className="text-ui-xs text-muted">{stillAsked}</p>
    </div>
  )
}

/** Whether the session's details show its permission prompts: while Always allow covers it, or while it is a running Enhanced session that may ask. */
export function autoAllowShown(run: Run, supported: boolean): boolean {
  return supported && (!!run.auto_allow || autoAllowLive(run))
}

function useSetBy(run: Run): string {
  return useStore((s) => (run.auto_allow && run.auto_allow.source !== 'default' ? memberName(s, run.auto_allow.set_by) : ''))
}

/** "Always allow on" with who chose it, when and where it comes from, and the control that turns it off. */
export function AutoAllowStatus({ run }: { run: Run }) {
  useLaunchDefaultsRead()
  const viewer = useStore((s) => s.info?.member.id)
  const upsertRun = useStore((s) => s.upsertRun)
  const defaults = useStore((s) => s.info?.features?.includes(permissionPromptDefaultsFeature))
  const prompts = useLaunchDefaults((s) => s.result?.permission_prompts)
  // Only the server knows whether the implicit default would cover this session.
  const setting = implicitAllow(prompts, defaults) ? undefined : prompts?.state
  const setBy = useSetBy(run)
  const source = useStore((s) => (run.auto_allow ? autoAllowSource(run.auto_allow, viewer, (id) => memberName(s, id)) : ''))
  const [busy, setBusy] = useState(false)
  const [error, setError] = useState<string>()
  // A painted snapshot is not what the server holds now: its controls wait for the live read.
  const stale = useStore((s) => s.staleSince !== null)
  const auto = run.auto_allow
  const set = async (state: 'on' | 'off' | 'inherit') => {
    setBusy(true)
    setError(undefined)
    try {
      upsertRun(await api.runAutoAllowSet(run.id, state, ownChoice(run)))
    } catch (err) {
      setError(message(err))
      // A refusal can mean this page is behind: read the session and the setting again, so the next try replaces what is there.
      await api.runGet(run.id).then(upsertRun, () => {})
      await refreshLaunchDefaults()
    } finally {
      setBusy(false)
    }
  }
  const self = useSelf(run.workspace_id)
  const steerOthers = useStore((s) => s.workspaces[run.workspace_id]?.steer_others)
  const steers = allowed('steer', self, { owner: run.member_id, protected: run.protected, steerOthers })
  const parent = useStore((s) => (run.parent_run_id ? s.runs[run.parent_run_id] : undefined))
  const follow = steers ? followTarget(run, parent, viewer, setting) : undefined
  const who = auto?.set_by === viewer ? 'you' : setBy
  const parentSetBy = useStore((s) => (follow?.to === 'parent' ? memberName(s, follow.auto.set_by) : ''))
  // The server ended a choice whose member could no longer steer the session; only a fresh turn-on brings it back.
  const lostBy = useStore((s) => (run.auto_allow_lost_by && !auto ? (run.auto_allow_lost_by === viewer ? 'you' : memberName(s, run.auto_allow_lost_by)) : undefined))
  const turnOn = !auto && autoAllowLive(run) && steers && (lostBy !== undefined || !!defaults)
  // The server refuses turning it on or following while another member holds the session's control.
  const holder = useStore((s) => (run.controller_member_id && run.controller_member_id !== viewer ? memberName(s, run.controller_member_id) : undefined))
  const offers = (turnOn || !!follow) && holder === undefined
  const followText = follow?.to === 'setting'
    ? 'this session does not follow your Always allow setting'
    : follow?.to === 'parent' && (
      <>its parent session has Always allow on, turned on by {follow.auto.set_by === viewer ? 'you' : parentSetBy} <RelativeTime at={follow.auto.set_at} />; this session does not follow it</>
    )
  return (
    <div className="flex min-w-0 flex-col gap-1.5">
      {auto ? (
        <p>
          <span className="font-medium">Always allow on</span>
          <span className="text-muted"> · {source}{auto.source !== 'default' && <> · turned on by {who} <RelativeTime at={auto.set_at} /></>}</span>
        </p>
      ) : lostBy !== undefined ? (
        <p>Always allow was turned off: {lostBy} could no longer steer this session.</p>
      ) : (
        <p>Asks you{follow && <span className="text-muted"> · {followText}</span>}</p>
      )}
      {(auto || offers) && (
        <div className="flex flex-wrap gap-2">
          {auto && <Button size="sm" variant="secondary" disabled={busy || stale} onClick={() => void set('off')}>{busy ? 'Turning off…' : 'Turn off in this session'}</Button>}
          {offers && turnOn && <Button size="sm" variant="secondary" aria-label="Turn Always allow on in this session" title="Turn Always allow on in this session" disabled={busy || stale} onClick={() => void set('on')}>{busy ? 'Turning on…' : 'Turn on'}</Button>}
          {offers && follow && (
            <Button size="sm" variant="secondary" disabled={busy || stale} onClick={() => void set('inherit')}>
              {busy ? 'Sending…' : follow.to === 'parent' ? 'Follow its parent session' : 'Follow my setting'}
            </Button>
          )}
        </div>
      )}
      {(turnOn || follow) && holder !== undefined && <p className="text-ui-sm text-muted">{holder} controls this session, so Always allow can be turned on only once they release it.</p>}
      {defaults && <p className="text-ui-xs text-muted">Changes affect only future Enhanced tool requests. Pending requests and launch options stay unchanged.</p>}
      {offers && (!defaults || follow) && (
        <p className="text-ui-xs text-muted">
          {!follow
            ? 'Turning it on stops this session asking you for tool requests.'
            : follow.to === 'parent'
              ? "Following it, this session takes its parent session's choice instead of its own."
              : 'Following it, this session stops asking you for tool requests.'}
        </p>
      )}
      {auto?.from === 'member' && auto.source !== 'default' && auto.set_by === viewer && <p className="text-ui-xs text-muted">Your setting stays on for your other sessions; turn it off for all of them in Settings &gt; Launch.</p>}
      {auto?.from === 'parent' && <p className="text-ui-xs text-muted">Its parent session stays on; turn it off there to stop it for every session under it.</p>}
      {error && <p role="alert" className="text-ui-sm break-words text-state-failed">{error}</p>}
    </div>
  )
}

/** Beside the permission tier in the session header. */
export function AutoAllowBadge({ run }: { run: Run }) {
  const supported = useAutoAllowSupported()
  const viewer = useStore((s) => s.info?.member.id)
  const setBy = useSetBy(run)
  const auto = run.auto_allow
  if (!supported || !auto) return null
  const who = auto.set_by === viewer ? 'you' : setBy
  const source = auto.source === 'default' ? 'On by default' : `Turned on by ${who} on ${new Date(auto.set_at).toLocaleString()}`
  return (
    <Badge tone="needs-you" className="shrink-0" title={`Cloudfield allows eligible tool requests. ${source}. Turn it off in Details.`}>
      Always allow on
    </Badge>
  )
}
