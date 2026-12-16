import { useState } from 'react'
import { LetMerge } from '@/components/carry/let-merge'
import { registerSlot, type RunSlotProps } from '@/components/slots'
import { Button } from '@/components/ui/button'
import { ApiError, api, codeConflict } from '@/lib/api'
import { useIsMobile } from '@/lib/breakpoints'
import { message } from '@/lib/format'
import type { CarryMark, RunCarryState } from '@/lib/types'
import { cn } from '@/lib/utils'
import { useStore } from '@/store'

/** What the Assistant does on the session, by its tree's mark and mode, and how many subsessions the tree has; null when the strip says nothing. */
export function stripLine(carry: RunCarryState): string | null {
  const line = markLine(carry)
  const n = carry.subsessions ?? 0
  if (!line || n === 0) return line
  return `${line} · with ${n} ${n === 1 ? 'subsession' : 'subsessions'}`
}

function markLine(carry: RunCarryState): string | null {
  if (carry.pre_setup) return 'Not carried: started before you set up your Assistant'
  switch (carry.mark) {
    case 'taken_over':
      return 'You took this over. Your Assistant does nothing here.'
    case 'ask_first':
      return 'Your Assistant asks you first on this one'
    case 'carried':
      if (carry.paused) return 'Carried, but your Assistant is paused'
      if (carry.lifted_at) return 'Carried by your Assistant · may merge'
      if (carry.mode === 'confined') return 'Carried by your Assistant: answers routine questions and one-time permissions · cannot merge'
      if (carry.mode === 'fallback') {
        return `Carried by your Assistant: answers only with this session's own default · cannot merge${carry.reason ? ` · ${carry.reason}` : ''}`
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

  const act = (call: () => Promise<unknown>) => {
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
        setError(message(err))
        // A conflict carries the mark another device set; the strip then offers what applies to it.
        if (err instanceof ApiError && err.code === codeConflict) refresh().catch(() => {})
      },
    )
  }
  const buttons = (
    <div className="flex flex-wrap items-center gap-1.5">
      {carry.pre_setup ? (
        <Button type="button" size="sm" variant="secondary" disabled={busy} onClick={() => act(() => api.carryAdopt([run.id]))}>
          Carry this one
        </Button>
      ) : (
        carry.mark && choices[carry.mark].map(({ label, to }) => (
          <Button key={to} type="button" size="sm" variant="secondary" disabled={busy}
            onClick={() => act(() => api.carrySet(run.id, to, carry.version))}>
            {label}
          </Button>
        ))
      )}
      {carry.liftable && <LetMerge runID={run.id} busy={busy} act={act} />}
    </div>
  )
  return (
    <div data-slot="work-strip" className="border-b border-seam px-4 py-1 text-ui-sm">
      <div className={cn('flex gap-1.5', mobile ? 'flex-col py-1' : 'items-center gap-3')}>
        <p className="min-w-0 flex-1 text-muted">{line}</p>
        {buttons}
      </div>
      {error && <p role="alert" className="break-words text-ui-sm text-state-failed">{error}</p>}
    </div>
  )
}

registerSlot('run:strip', 'work-strip', WorkStrip)
