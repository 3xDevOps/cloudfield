import { useRef, useState } from 'react'
import { Confirm } from '@/components/confirm'
import { Button } from '@/components/ui/button'
import { Callout } from '@/components/ui/callout'
import { Checkbox } from '@/components/ui/checkbox'
import { Dialog, DialogContent, DialogDescription, DialogFooter, DialogHeader, DialogTitle, DialogTrigger, stickyFooterClass } from '@/components/ui/dialog'
import { Input } from '@/components/ui/input'
import { RadioPills, RadioPillsItem } from '@/components/ui/radio-pills'
import { message } from '@/lib/format'
import { cn } from '@/lib/utils'

type Session = { id: string; title: string; lastUsed: string; heldReason?: string }
type Request = { ids: string[] } | { targetBytes: number }
type Estimate = { ids: string[]; reclaimableBytes: number }

export type SessionCleanupProps = {
  enabled?: boolean
  canDelete: boolean
  /** Change when the storage snapshot or permissions change. */
  revision: string
  sessions: Session[]
  /** Return the estimate for these IDs together, or the shortest oldest-first selection that meets the target. */
  estimate: (request: Request) => Promise<Estimate>
  onConfirm: (ids: string[]) => void
}

const gb = 1_000_000_000
const amount = new Intl.NumberFormat('en-US', { maximumSignificantDigits: 3 })
const when = new Intl.DateTimeFormat(undefined, { dateStyle: 'medium', timeStyle: 'short' })

export function SessionCleanup({ enabled, canDelete, revision, sessions, ...props }: SessionCleanupProps) {
  if (!enabled || !canDelete) return null
  const ids = new Set(sessions.map((row) => row.id))
  if (ids.has('') || ids.size !== sessions.length) {
    return <Callout role="alert" tone="failed">A session ID is missing or repeated. Refresh the list.</Callout>
  }
  const rows = sessions.map((row) => {
    const used = Date.parse(row.lastUsed)
    if (!Number.isFinite(used)) return { ...row, used: Infinity, heldReason: row.heldReason || 'Last use unknown' }
    return { ...row, used }
  })
  rows.sort((a, b) => a.used - b.used || (a.id < b.id ? -1 : a.id > b.id ? 1 : 0))
  return <CleanupForm key={JSON.stringify([revision, rows])} sessions={rows} {...props} />
}

type Selection = { ids: string[]; pending?: boolean; error?: string; reclaimableBytes?: number }

function CleanupForm({ sessions, estimate, onConfirm }: Pick<SessionCleanupProps, 'sessions' | 'estimate' | 'onConfirm'>) {
  const [mode, setMode] = useState('count')
  const [input, setInput] = useState('1')
  const [selection, setSelection] = useState<Selection>({ ids: [] })
  const [review, setReview] = useState(false)
  const [confirm, setConfirm] = useState(false)
  const latest = useRef(0)
  const eligible = sessions.filter((row) => !row.heldReason).map((row) => row.id)
  const count = mode === 'count'
  const [whole, fraction = ''] = input.split('.')
  const target = count ? Number(input) : Number(whole + fraction.padEnd(9, '0'))
  const valid = Number.isSafeInteger(target) && target > 0 && (count ? target <= eligible.length : /^\d*\.?\d{1,9}$/.test(input))
  const checked = new Set(selection.ids)
  const selected = sessions.filter((row) => checked.has(row.id))
  const total = `${selected.length} session${selected.length === 1 ? '' : 's'}`
  const savings = selection.reclaimableBytes === undefined ? '' : `Estimated to free ${amount.format(selection.reclaimableBytes / gb)} GB`

  async function select(request: Request) {
    const current = ++latest.current
    const ids = 'ids' in request ? [...request.ids] : []
    setReview(false)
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
      if (!expected.length || result.ids.length !== expected.length || result.ids.some((id, i) => id !== expected[i])
        || !Number.isSafeInteger(result.reclaimableBytes) || result.reclaimableBytes < 0) {
        throw new Error('The estimate does not match this selection. Select sessions again.')
      }
      if ('targetBytes' in request && result.reclaimableBytes < request.targetBytes) {
        throw new Error('The eligible sessions cannot free that much space. Try a smaller target.')
      }
      setSelection({ ids: expected, reclaimableBytes: result.reclaimableBytes })
    } catch (error) {
      if (current === latest.current) setSelection({ ids, error: message(error) })
    }
  }

  return (
    <section aria-label="Clean up sessions" className="@container min-w-0 rounded-card bg-canvas text-ui text-text shadow-card">
      <div className="flex flex-col gap-3 p-4">
        <div className="flex flex-wrap items-baseline justify-between gap-x-3 gap-y-1">
          <h2 className="text-title">Clean up sessions</h2>
          <p className="text-ui-sm text-muted tabular-nums">{eligible.length} eligible, {sessions.length - eligible.length} excluded</p>
        </div>
        <form
          className="flex flex-wrap items-center gap-2"
          onSubmit={(event) => {
            event.preventDefault()
            if (valid && eligible.length) void select(count ? { ids: eligible.slice(0, target) } : { targetBytes: target })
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
            className="min-w-20 flex-1 tabular-nums @min-[24rem]:max-w-28"
            value={input}
            onChange={(event) => {
              setInput(event.target.value)
              void select({ ids: [] })
            }}
          />
          <Button type="submit" variant="secondary" disabled={!valid || !eligible.length} className="@max-[24rem]:w-full">Select oldest</Button>
        </form>
        <p className="text-ui-sm text-muted">
          {!eligible.length ? 'No sessions are eligible.' : !valid
            ? count ? `Enter a whole number from 1 to ${eligible.length}.` : 'Enter a positive amount in GB.'
            : count ? 'Select by last use, oldest first, or check individual sessions.' : 'Select oldest first until the estimate reaches your target. 1 GB is 1,000,000,000 bytes.'}
        </p>
      </div>
      <Dialog open={review} onOpenChange={setReview}>
        <div className="flex flex-wrap items-center justify-between gap-2 border-t border-seam px-4 py-3">
          <div role="status" className="min-w-0 tabular-nums">
            <p className="font-medium">{selected.length} selected</p>
            {selection.pending && <p className="text-ui-sm text-muted">Estimating space…</p>}
            {selection.error && <p className="text-ui-sm break-words text-state-failed">{selection.error}</p>}
            {savings && <p className="text-ui-sm text-muted">{savings}</p>}
          </div>
          <div className="flex flex-wrap items-center gap-2">
            {checked.size > 0 && <Button type="button" variant="ghost" onClick={() => void select({ ids: [] })}>Clear</Button>}
            <DialogTrigger asChild>
              <Button type="button" disabled={!savings}>Review selection</Button>
            </DialogTrigger>
          </div>
        </div>
        {savings && (
          <DialogContent>
            <DialogHeader>
              <DialogTitle>Review {total}</DialogTitle>
              <DialogDescription>{savings}. Shared data still in use stays on disk.</DialogDescription>
            </DialogHeader>
            <ul aria-label="Selected sessions" className="divide-y divide-seam text-ui">
              {selected.map((row) => (
                <li key={row.id} className="py-2">
                  <SessionDetails row={row} />
                </li>
              ))}
            </ul>
            <DialogFooter className={stickyFooterClass}>
              <Button variant="secondary" onClick={() => setReview(false)}>Edit selection</Button>
              <Button onClick={() => setConfirm(true)}>Continue</Button>
            </DialogFooter>
            {confirm && (
              <Confirm
                title={`Delete ${total}?`}
                description="This removes the selected sessions and their transcripts. Space is reclaimed after collection. You cannot undo this."
                action={`Delete ${total}`}
                tone="danger"
                onClose={() => setConfirm(false)}
                onConfirm={async () => onConfirm(selection.ids)}
                onDone={() => void select({ ids: [] })}
              />
            )}
          </DialogContent>
        )}
      </Dialog>
      <ul aria-label="Sessions by last use" className="overflow-hidden rounded-b-card">
        {sessions.map((row) => (
          <li key={row.id} className="border-t border-seam">
            <label className={cn('flex min-h-13.5 items-center gap-2.5 px-4 py-2', !row.heldReason && 'cursor-pointer hover:bg-hover', checked.has(row.id) && 'bg-selection font-medium')}>
              <Checkbox
                aria-label={`Select ${row.title}`}
                disabled={!!row.heldReason}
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

function SessionDetails({ row }: { row: Session }) {
  return (
    <span className="flex min-w-0 flex-1 flex-wrap items-center justify-between gap-x-3 gap-y-1">
      <span className="flex min-w-0 flex-col gap-0.5">
        <span className="break-words text-text">{row.title}</span>
        <span className="font-code text-ui-sm font-normal break-all text-muted">{row.id}</span>
      </span>
      <span className="flex min-w-0 flex-col gap-0.5 text-ui-sm font-normal text-muted tabular-nums">
        {row.heldReason && <span className="break-words">Excluded · {row.heldReason}</span>}
        {Number.isFinite(Date.parse(row.lastUsed)) && <span>Last used <time dateTime={row.lastUsed}>{when.format(new Date(row.lastUsed))}</time></span>}
      </span>
    </span>
  )
}
