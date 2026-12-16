import { useState } from 'react'
import { registerSlot, type RunSlotProps } from '@/components/slots'
import { Sparkles } from '@/components/icons'
import { Button } from '@/components/ui/button'
import { Code } from '@/components/ui/code'
import { ApiError, api, codeConflict } from '@/lib/api'
import { useIsMobile } from '@/lib/breakpoints'
import { message } from '@/lib/format'
import type { CarryMark, RunCarryState } from '@/lib/types'
import { cn } from '@/lib/utils'
import { useStore } from '@/store'

/** The strip's line: its leading state words, the rest, and whether the tree may merge, which is shown apart. */
interface StripLine {
  state: string
  rest: string
  mayMerge?: boolean
  /** The Assistant is paused: the line says how to resume it. */
  paused?: boolean
}

/** What the Assistant does on the session, by its tree's mark and mode; null when the strip says nothing. */
function stripLine(carry: RunCarryState): StripLine | null {
  if (carry.pre_setup) return { state: 'Not carried', rest: ': started before you set up your Assistant' }
  switch (carry.mark) {
    case 'taken_over':
      return { state: 'You took this over.', rest: ' Your Assistant does nothing here.' }
    case 'ask_first':
      return { state: 'Your Assistant asks you first on this one', rest: '', mayMerge: Boolean(carry.lifted_at) || undefined }
    case 'carried':
      if (carry.paused) return { state: 'Carried, but your Assistant is paused', rest: carry.lifted_at ? '' : ' · cannot merge', mayMerge: Boolean(carry.lifted_at) || undefined, paused: true }
      if (carry.lifted_at) return { state: 'Carried by your Assistant', rest: '', mayMerge: true }
      if (carry.mode === 'confined') return { state: 'Carried by your Assistant', rest: ': answers routine questions and one-time permissions · cannot merge' }
      if (carry.mode === 'fallback') {
        return { state: 'Carried by your Assistant', rest: `: answers only with this session's own default · cannot merge${carry.reason ? ` · ${carry.reason}` : ''}` }
      }
  }
  return null
}

const choices: Record<CarryMark, { label: string; to: CarryMark }[]> = {
  carried: [
    { label: 'Ask me first on this one', to: 'ask_first' },
    { label: 'Take over', to: 'taken_over' },
  ],
  ask_first: [
    { label: 'Let it answer', to: 'carried' },
    { label: 'Take over', to: 'taken_over' },
  ],
  taken_over: [{ label: 'Carry it again', to: 'carried' }],
}

const resume = 'cloudfield grant resume'

interface Action {
  label: string
  call: () => Promise<unknown>
  caution?: boolean
}

/**
 * The work strip below a session's header: what the owner's Assistant does on the session's tree and the buttons that
 * change it. Only the owner sees it, and only while the server sends the session's carried state.
 */
export function WorkStrip({ run }: RunSlotProps) {
  const selfID = useStore((s) => s.info?.member.id)
  const mobile = useIsMobile()
  const [busy, setBusy] = useState(false)
  const [error, setError] = useState<string>()
  const carry = run.carry
  if (!carry || run.member_id !== selfID) return null
  const line = stripLine(carry)
  if (!line) return null
  const subsessions = carry.subsessions ?? 0

  const act = ({ label, call }: Action) => {
    const identity = useStore.getState().identityKey
    const refresh = () =>
      api.runGet(run.id).then((next) => {
        const s = useStore.getState()
        if (s.identityKey === identity) s.upsertRun(next)
      })
    setBusy(true)
    setError(undefined)
    call().then(refresh).then(
      () => setBusy(false),
      (err: unknown) => {
        setBusy(false)
        setError(`Could not ${label.charAt(0).toLowerCase()}${label.slice(1)}: ${message(err)}`)
        // A conflict carries the mark another device set; the strip then offers what applies to it.
        if (err instanceof ApiError && err.code === codeConflict) refresh().catch(() => {})
      },
    )
  }
  const marks: Action[] = carry.pre_setup
    ? [{ label: 'Carry this one', call: () => api.carryAdopt([run.id]) }]
    : (carry.mark ? choices[carry.mark] : []).map(({ label, to }) => ({ label, call: () => api.carrySet(run.id, to, carry.version) }))
  const merge: Action | undefined = carry.liftable
    ? { label: 'Let this one merge', call: () => api.carryLift(run.id), caution: true }
    : carry.lifted_at && carry.mark !== 'taken_over' ? { label: 'Stop merging', call: () => api.carryLiftUndo(run.id) } : undefined
  // Let this one merge is never the last button, so a press meant for the row's end does not let a tree merge.
  const actions = merge ? [...marks.slice(0, 1), merge, ...marks.slice(1)] : marks
  return (
    <div data-slot="work-strip" className="border-b border-seam px-4 py-1 text-ui-sm">
      <div className={cn('flex gap-1.5', mobile ? 'flex-col py-1' : 'items-center gap-3')}>
        <p className="flex min-w-0 flex-1 items-start gap-1.5 text-muted">
          <Sparkles aria-hidden className="mt-0.5 size-3.5 shrink-0 text-text" />
          <span className="min-w-0">
            <span className="text-text">{line.state}</span>
            {line.rest}
            {line.mayMerge && <> · <span className="text-state-needs-you">may merge</span></>}
            {line.paused && !mobile && <> · resume it with <Code className="select-all">{resume}</Code></>}
            {subsessions > 0 && ` · with ${subsessions}\u00a0${subsessions === 1 ? 'subsession' : 'subsessions'}`}
            {line.paused && mobile && <span className="block">Resume it with <Code className="select-all">{resume}</Code></span>}
          </span>
        </p>
        <div className={cn('flex items-center gap-1.5', mobile ? 'flex-col items-stretch' : 'flex-wrap')}>
          {actions.map((a) => (
            <Button key={a.label} type="button" size="sm" variant="secondary" disabled={busy} onClick={() => act(a)}
              className={cn(a.caution && 'text-state-needs-you')}>
              {a.label}
            </Button>
          ))}
        </div>
      </div>
      {error && <p role="alert" className="break-words text-ui-sm text-state-failed">{error}</p>}
    </div>
  )
}

registerSlot('run:strip', 'work-strip', WorkStrip)
