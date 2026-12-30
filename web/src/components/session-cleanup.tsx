import { useId, useRef, useState } from 'react'
import { Confirm } from '@/components/confirm'
import { Button } from '@/components/ui/button'
import { Callout } from '@/components/ui/callout'
import { Checkbox } from '@/components/ui/checkbox'
import { Input } from '@/components/ui/input'
import { RadioPills, RadioPillsItem } from '@/components/ui/radio-pills'
import { message } from '@/lib/format'
import { runLabel } from '@/lib/status'
import type { RunCleanupEstimate, RunCleanupList, RunCleanupSelection, RunCleanupSession } from '@/lib/types'
import { cn, focusRingInset } from '@/lib/utils'

export type SessionCleanupProps = RunCleanupList & {
  estimate: (request: RunCleanupSelection) => Promise<RunCleanupEstimate>
  onConfirm?: (review: string, ids: string[]) => Promise<void>
  onRefresh: () => void
}

const gb = 1_000_000_000
const amount = new Intl.NumberFormat('en-US', { maximumSignificantDigits: 3 })
const when = new Intl.DateTimeFormat(undefined, { dateStyle: 'medium', timeStyle: 'short' })

export function SessionCleanup({ revision, sessions, ...props }: SessionCleanupProps) {
  const retry = <Button variant="secondary" onClick={props.onRefresh}>Retry</Button>
  if (!revision || !Array.isArray(sessions)) {
    return <Callout role="alert" tone="failed" actions={retry}>Refresh the list.</Callout>
  }
  const ids = new Set(sessions.map((row) => row.id))
  if (ids.size !== sessions.length || sessions.some((row) => !row.id)) {
    return <Callout role="alert" tone="failed" actions={retry}>A session ID is missing or repeated. Refresh the list.</Callout>
  }
  const rows = sessions.map((row) => ({
    ...row,
    title: runLabel({ title: row.title, task: '' }),
    held_reason: row.held_reason || (Number.isFinite(Date.parse(row.last_used)) ? undefined : 'Last use unknown'),
  }))
  return <CleanupForm key={JSON.stringify([revision, rows])} sessions={rows} {...props} />
}

type Selection = { ids: string[]; pending?: boolean; error?: string; estimate?: RunCleanupEstimate }

function CleanupForm({ sessions, estimate, onConfirm, onRefresh }: Omit<SessionCleanupProps, 'revision'>) {
  const [mode, setMode] = useState('count')
  const [input, setInput] = useState('1')
  const [selection, setSelection] = useState<Selection>({ ids: [] })
  const [confirm, setConfirm] = useState(false)
  const [submitting, setSubmitting] = useState(false)
  const latest = useRef(0)
  const hint = useId()
  const eligible = sessions.filter((row) => !row.held_reason).map((row) => row.id)
  const count = mode === 'count'
  const [whole, fraction = ''] = input.split('.')
  const target = count ? Number(input) : Number(whole + fraction.padEnd(9, '0'))
  const valid = Number.isSafeInteger(target) && target > 0 && (count ? target <= eligible.length : /^\d*\.?\d{1,9}$/.test(input))
  const invalid = eligible.length > 0 && !valid
  const checked = new Set(selection.ids)
  const selected = sessions.filter((row) => checked.has(row.id))
  const total = `${selected.length} session${selected.length === 1 ? '' : 's'}`
  const { estimate: result } = selection
  const savings = result ? `Estimated to free ${amount.format(result.reclaimable_bytes / gb)} GB` : ''

  async function select(request: RunCleanupSelection) {
    const current = ++latest.current
    const ids = 'ids' in request ? [...request.ids] : []
    setConfirm(false)
    if ('ids' in request && !ids.length) {
      setSelection({ ids })
      return
    }
    setSelection({ ids, pending: true })
    try {
      const result = await estimate(request)
      if (current !== latest.current) return
      const expected = 'ids' in request ? ids : eligible.slice(0, result.ids.length)
      if ((onConfirm && !result.review) || !expected.length || result.ids.length !== expected.length || result.ids.some((id, i) => id !== expected[i])
        || !Number.isSafeInteger(result.reclaimable_bytes) || result.reclaimable_bytes < 0) {
        throw new Error('The estimate does not match. Select sessions again.')
      }
      if ('target_bytes' in request && result.reclaimable_bytes < request.target_bytes) {
        throw new Error('These sessions cannot free that much space. Try a smaller target.')
      }
      setSelection({ ids: expected, estimate: result })
    } catch (error) {
      if (current === latest.current) setSelection({ ids, error: message(error) })
    }
  }

  return (
    <section aria-label="Clean up sessions" inert={submitting && !confirm} className="@container min-w-0 rounded-card bg-canvas text-ui text-text shadow-card">
      <div className="flex flex-col gap-1.5 p-4">
        <div className="flex flex-wrap items-baseline justify-between gap-x-3 gap-y-1">
          <h2 className="text-title">Clean up sessions</h2>
          <p className="text-ui-sm text-muted tabular-nums">{eligible.length} eligible, {sessions.length - eligible.length} excluded</p>
        </div>
        <form
          className="mt-1.5 flex flex-wrap items-center gap-2"
          onSubmit={(event) => {
            event.preventDefault()
            if (valid && eligible.length) void select(count ? { ids: eligible.slice(0, target) } : { target_bytes: target })
          }}
        >
          <RadioPills
            aria-label="Select by"
            value={mode}
            onValueChange={(value) => {
              setMode(value)
              setInput('1')
              void select({ ids: [] })
            }}
          >
            <RadioPillsItem value="count">Count</RadioPillsItem>
            <RadioPillsItem value="gb">GB</RadioPillsItem>
          </RadioPills>
          <Input
            type="number"
            inputMode={count ? 'numeric' : 'decimal'}
            min={count ? 1 : 0}
            max={count ? eligible.length : undefined}
            step={count ? 1 : 'any'}
            aria-label={count ? 'Session count' : 'Target GB'}
            aria-invalid={invalid || undefined}
            aria-describedby={hint}
            className="min-w-20 flex-1 tabular-nums @min-[24rem]:max-w-28"
            value={input}
            onChange={(event) => {
              setInput(event.target.value)
              void select({ ids: [] })
            }}
          />
          <Button type="submit" variant="secondary" disabled={!valid || !eligible.length} className="@max-[24rem]:w-full">Select oldest</Button>
        </form>
        <p id={hint} className={cn('text-ui-sm @max-[20rem]:min-h-[2lh]', invalid ? 'text-state-failed' : 'text-muted')}>
          {!eligible.length ? 'No sessions are eligible.' : invalid
            ? count ? `Enter a whole number from 1 to ${eligible.length}.` : 'Enter a positive amount in GB.'
            : count ? 'Oldest by last use.' : '1 GB is 1,000,000,000 bytes.'}
        </p>
      </div>
      <div className="grid grid-cols-1 items-center gap-2 border-t border-seam px-4 py-3 @min-[32rem]:grid-cols-[minmax(0,1fr)_auto]">
        <div role="status" className={cn('h-[2lh] overflow-y-auto overscroll-contain tabular-nums', focusRingInset)}>
          <span className={cn('font-medium', selection.error ? 'mr-2' : 'block')}>{selected.length} selected</span>
          {selection.error
            ? <span className="text-ui-sm break-words text-state-failed">{selection.error}</span>
            : <p className="text-ui-sm text-muted">{selection.pending ? 'Estimating space…' : savings}</p>}
        </div>
        <div className="flex flex-wrap items-center justify-end gap-2">
          {selection.error && <Button type="button" variant="ghost" onClick={onRefresh}>Retry</Button>}
          {checked.size > 0 && <Button type="button" variant="ghost" onClick={() => void select({ ids: [] })}>Clear</Button>}
          <Button type="button" disabled={!result || submitting} onClick={() => setConfirm(true)}>Review selection</Button>
        </div>
      </div>
      {confirm && result && (
        <Confirm
          title={onConfirm ? `Delete ${total}?` : 'Review selection'}
          description={onConfirm ? 'This removes the selected sessions and their transcripts.' : total}
          action={onConfirm ? `Delete ${total}` : undefined}
          tone={onConfirm ? 'danger' : undefined}
          onClose={() => setConfirm(false)}
          onConfirm={async () => {
            if (!onConfirm || !result.review) return
            setSubmitting(true)
            try {
              await onConfirm(result.review, result.ids)
            } finally {
              setSubmitting(false)
            }
          }}
          onDone={() => void select({ ids: [] })}
        >
          <ul aria-label="Selected sessions" className={cn('max-h-[min(32dvh,18rem)] divide-y divide-seam overflow-y-auto overscroll-contain rounded-control bg-canvas text-ui shadow-card', focusRingInset)}>
            {selected.map((row) => (
              <li key={row.id} className="px-3 py-2">
                <SessionDetails row={row} />
              </li>
            ))}
          </ul>
          {onConfirm ? (
            <div className="space-y-1 text-ui text-muted">
              <p>Published branches remain. Shared data stays while in use.</p>
              <p>{savings}. Space is freed later.</p>
              <p className="font-medium text-text">You cannot undo this.</p>
            </div>
          ) : <p className="text-ui text-muted">{savings}</p>}
        </Confirm>
      )}
      <ul aria-label="Sessions by last use" className="overflow-hidden rounded-b-card">
        {sessions.map((row) => (
          <li key={row.id} className="border-t border-seam">
            <label className={cn('flex min-h-13.5 items-center gap-2.5 px-4 py-2', !row.held_reason && 'cursor-pointer hover:bg-hover', checked.has(row.id) && 'bg-selection')}>
              <Checkbox
                aria-label={`Select ${row.title}`}
                disabled={!!row.held_reason}
                checked={checked.has(row.id)}
                onCheckedChange={(next) => void select({ ids: eligible.filter((id) => id === row.id ? next : checked.has(id)) })}
              />
              <SessionDetails row={row} />
            </label>
          </li>
        ))}
      </ul>
    </section>
  )
}

function SessionDetails({ row }: { row: RunCleanupSession }) {
  return (
    <span className="flex min-w-0 flex-1 flex-wrap items-center justify-between gap-x-3 gap-y-1">
      <span className="flex min-w-0 flex-col gap-0.5">
        <span className={cn('break-words', row.held_reason ? 'text-muted' : 'font-medium text-text')}>{row.title}</span>
        <span className="font-code text-ui-sm font-normal break-all text-muted">{row.id}</span>
      </span>
      <span className="flex min-w-0 flex-col gap-0.5 text-ui-sm font-normal text-muted tabular-nums">
        {row.held_reason && <span className="break-words">Excluded / {row.held_reason}</span>}
        {Number.isFinite(Date.parse(row.last_used)) && <span>Last used <time dateTime={row.last_used}>{when.format(new Date(row.last_used))}</time></span>}
      </span>
    </span>
  )
}
