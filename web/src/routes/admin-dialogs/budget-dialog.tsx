// The server owns the arithmetic and the refusal; this form only carries the numbers.

import { useState } from 'react'
import { toast } from 'sonner'
import { message } from '@/lib/format'
import { Coins } from '@/components/icons'
import { Button } from '@/components/ui/button'
import { Callout } from '@/components/ui/callout'
import {
  Dialog,
  DialogContent,
  DialogDescription,
  DialogFooter,
  DialogHeader,
  DialogTitle,
} from '@/components/ui/dialog'
import { FormField } from '@/components/ui/form-field'
import { Input } from '@/components/ui/input'
import { api, type Api } from '@/lib/api'
import { useReturnFocus } from '@/lib/hooks'
import { useStore } from '@/store'
import { stillWaiting, usePastDeadline } from '@/store/optimistic'

export function BudgetDialog({
  workspaceID,
  client = api,
  onClose,
}: {
  workspaceID: string
  client?: Api
  onClose: () => void
}) {
  const [limit, setLimit] = useState(() => String(useStore.getState().budgets[workspaceID]?.budget?.limit_usd ?? ''))
  const [warn, setWarn] = useState(() => String(useStore.getState().budgets[workspaceID]?.budget?.warn_usd ?? ''))
  const [busy, setBusy] = useState<'set' | 'clear' | null>(null)
  const late = usePastDeadline(busy !== null)
  const [error, setError] = useState<string | null>(null)
  const returnFocus = useReturnFocus()

  const save = async (clear: boolean) => {
    setBusy(clear ? 'clear' : 'set')
    setError(null)
    try {
      if (clear) {
        await client.budgetSet({ workspace_id: workspaceID, clear: true })
      } else {
        await client.budgetSet({
          workspace_id: workspaceID,
          limit_usd: Number(limit),
          warn_usd: warn.trim() ? Number(warn) : undefined,
        })
      }
      onClose()
      toast.success(clear ? 'Budget cleared' : 'Budget set')
    } catch (err) {
      setBusy(null)
      setError(message(err))
    }
  }

  const limitValid = limit.trim() !== '' && Number.isFinite(Number(limit))

  return (
    <Dialog open onOpenChange={onClose}>
      <DialogContent className="grid-rows-[auto_minmax(0,1fr)_auto] overflow-hidden" {...returnFocus}>
        <DialogHeader icon={<Coins />}>
          <DialogTitle>Workspace budget</DialogTitle>
          <DialogDescription>
            A budget warns and reports; it never stops a session.
          </DialogDescription>
        </DialogHeader>
        <form
          id="budget-set"
          className="-mx-1 flex min-h-0 flex-col gap-4 overflow-y-auto px-1"
          onSubmit={(e) => {
            e.preventDefault()
            void save(false)
          }}
        >
          <FormField label="Limit (USD)" help="Maximum spend reported for this workspace.">
            <Input autoFocus type="number" min="0" step="any" className="tabular-nums" value={limit} onChange={(e) => setLimit(e.target.value)} />
          </FormField>
          <FormField label="Warn at (USD)" optional help="A threshold for an early warning.">
            <Input type="number" min="0" step="any" className="tabular-nums" value={warn} onChange={(e) => setWarn(e.target.value)} />
          </FormField>
          {error && <Callout tone="failed" role="alert">{error}</Callout>}
        </form>
        <DialogFooter>
          <Button variant="ghost" className="md:mr-auto" disabled={busy !== null} onClick={() => void save(true)}>
            {busy === 'clear' ? (late ? stillWaiting : 'Clearing…') : 'Clear budget'}
          </Button>
          <Button variant="secondary" onClick={onClose}>
            Cancel
          </Button>
          <Button type="submit" form="budget-set" disabled={busy !== null || !limitValid}>
            {busy === 'set' ? (late ? stillWaiting : 'Saving…') : 'Set budget'}
          </Button>
        </DialogFooter>
      </DialogContent>
    </Dialog>
  )
}
