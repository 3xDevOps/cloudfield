import { useState } from 'react'
import { Button } from '@/components/ui/button'
import { Callout } from '@/components/ui/callout'
import { Textarea } from '@/components/ui/textarea'
import type { Api } from '@/lib/api'
import { errorSentence } from '@/lib/format'
import type { MemberRule, MemberRuleBudget } from '@/lib/member-rule-types'

const kib = (bytes: number) => (bytes / 1024).toFixed(1).replace(/\.0$/, '')

/** Some judged rules did not fit in what the Assistant always reads: say so, and offer to merge them. */
export function RuleBudget({ budget, rules, merging, onMerge }: { budget: MemberRuleBudget; rules: MemberRule[]; merging: boolean; onMerge: () => void }) {
  const over = budget.left_ids.some((id) => rules.some((rule) => rule.id === id && !rule.from_preference))
  if (!over) return null
  return (
    <Callout
      tone="needs-you"
      title="Your rules are longer than your Assistant always reads"
      actions={!merging && <Button size="sm" variant="secondary" onClick={onMerge}>Merge judged rules…</Button>}
    >
      Rules take {kib(budget.bytes)} KiB; your Assistant always reads {kib(budget.limit)} KiB of them. Until you merge some, it holds any step a rule it could not read might cover. Enforced rules are checked in code whether or not it read them.
    </Callout>
  )
}

const encoder = new TextEncoder()

/** The selected judged rules become one judged rule; the server sets them off in the same write. */
export function RuleMerge({ client, selected, onCancel, onMerged }: { client: Api; selected: MemberRule[]; onCancel: () => void; onMerged: (rule: MemberRule, merged: string[]) => void }) {
  const [editing, setEditing] = useState<string | null>(null)
  const [busy, setBusy] = useState(false)
  const [error, setError] = useState<string | null>(null)
  const bytes = selected.reduce((sum, rule) => sum + encoder.encode(rule.words).length, 0)
  const save = async (words: string) => {
    setBusy(true)
    setError(null)
    try {
      const ids = selected.map((rule) => rule.id)
      const result = await client.assistantMemoryRuleAdd({ words: words.trim(), merges: ids })
      onMerged(result.rule, ids)
    } catch (err) {
      setError(errorSentence(err))
    } finally {
      setBusy(false)
    }
  }
  return (
    <div role="region" aria-label="Merge judged rules" className="sticky bottom-0 z-10 flex flex-col gap-2 rounded-panel border border-transparent bg-chrome p-3 shadow-overlay">
      {editing !== null && (
        <Textarea aria-label="Merged rule" rows={Math.min(8, selected.length + 1)} value={editing} disabled={busy} onChange={(event) => setEditing(event.target.value)} />
      )}
      {error && <Callout tone="failed" role="alert">{error}</Callout>}
      <div className="flex flex-wrap items-center gap-2">
        <p className="mr-auto text-ui-sm text-muted">{selected.length} selected · {bytes} bytes</p>
        {editing === null
          ? <Button size="sm" disabled={selected.length < 2} onClick={() => setEditing(selected.map((rule) => rule.words).join('\n'))}>Merge</Button>
          : <Button size="sm" disabled={busy || editing.trim() === ''} onClick={() => void save(editing)}>Save</Button>}
        <Button size="sm" variant="ghost" disabled={busy} onClick={onCancel}>Cancel</Button>
      </div>
    </div>
  )
}
