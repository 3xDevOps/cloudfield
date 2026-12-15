import { useId, useState } from 'react'
import { useAssistantAvailable } from '@/components/assistant/button'
import { MessageSquare, Plus } from '@/components/icons'
import { Button } from '@/components/ui/button'
import { Callout } from '@/components/ui/callout'
import { Dialog, DialogContent, DialogTitle } from '@/components/ui/dialog'
import { Input } from '@/components/ui/input'
import { SectionLabel } from '@/components/ui/section-label'
import { Textarea } from '@/components/ui/textarea'
import type { Api } from '@/lib/api'
import { errorSentence } from '@/lib/format'
import type { MemberRule } from '@/lib/member-rule-types'
import { cn } from '@/lib/utils'
import { type Scope, ScopePills } from '@/routes/settings/memory-row'
import { type UntilChoice, UntilField, untilFor } from '@/routes/settings/rule-row'
import { useStore } from '@/store'

/** Add sits beside the judged line it saves under; Ask for an enforced rule sits beside the enforced line. */
function Guarantees({ words, phone, adding }: { words: string; phone: boolean; adding: boolean }) {
  const assistant = useAssistantAvailable()
  const add = <Button type="submit" size={phone ? 'md' : 'sm'} className={phone ? undefined : 'justify-self-start'} disabled={adding || words.trim() === ''}>{adding ? 'Adding…' : 'Add'}</Button>
  const ask = assistant && (
    <Button
      type="button"
      variant="link"
      className={cn(phone ? 'self-start' : 'justify-self-start', 'text-ui-sm coarse:min-h-11')}
      onClick={() => useStore.getState().askAssistant({ draft: `Make this an enforced rule: ${words.trim()}` })}
    >
      <MessageSquare />Ask for an enforced rule
    </Button>
  )
  const judged = <p>Judged: your Assistant applies it and can miss one. Typed here, it is judged.</p>
  const enforced = <p>Enforced: the server checks it every time.</p>
  if (phone) {
    return (
      <>
        <div className="flex flex-col gap-1.5 text-ui-sm text-muted">{judged}{add}</div>
        <div className="flex flex-col gap-0.5 text-ui-sm text-muted">{enforced}{ask}</div>
      </>
    )
  }
  return (
    <div className="grid grid-cols-[auto_minmax(0,1fr)] items-center gap-x-3 gap-y-1 text-ui-sm text-muted">
      {add}{judged}
      {ask || <span />}{enforced}
    </div>
  )
}

/** Add a rule: always saved as a judged narrowing, with the Assistant on or off. */
export function RuleAdd({ client, phone, onAdded }: { client: Api; phone: boolean; onAdded: (rule: MemberRule) => void }) {
  const activeWorkspace = useStore((s) => s.activeWorkspace)
  const workspaceName = useStore((s) => s.workspaces[s.activeWorkspace]?.name)
  const [words, setWords] = useState('')
  const [reason, setReason] = useState('')
  const [scope, setScope] = useState<Scope>('all')
  const [choice, setChoice] = useState<UntilChoice>('none')
  const [picked, setPicked] = useState('')
  const [adding, setAdding] = useState(false)
  const [error, setError] = useState<string | null>(null)
  const [open, setOpen] = useState(false)
  const wordsID = useId()

  const add = async () => {
    setAdding(true)
    setError(null)
    const sent = words.trim()
    const until = untilFor(choice, picked)
    try {
      const result = await client.assistantMemoryRuleAdd({
        words: sent,
        ...(reason.trim() ? { reason: reason.trim() } : {}),
        ...(scope === 'workspace' && activeWorkspace ? { scope: { workspace: activeWorkspace } } : {}),
        ...(until ? { until } : {}),
      })
      onAdded(result.rule)
      setWords((current) => (current.trim() === sent ? '' : current))
      setReason('')
      setChoice('none')
      setOpen(false)
    } catch (err) {
      setError(errorSentence(err))
    } finally {
      setAdding(false)
    }
  }

  const fields = (
    <form
      className="flex min-w-0 flex-col gap-3"
      onSubmit={(event) => {
        event.preventDefault()
        if (words.trim() && !adding) void add()
      }}
    >
      <div className="flex flex-col gap-1">
        <Textarea id={wordsID} aria-label="Add a rule" placeholder="Ask me before … in your words" rows={phone ? 3 : 2} value={words} onChange={(event) => setWords(event.target.value)} />
        <p className="text-ui-sm text-muted">A rule here can only make your Assistant ask you more.</p>
      </div>
      <div className={cn('flex flex-wrap items-center gap-x-4 gap-y-2 text-ui-sm text-muted', phone && 'flex-col items-stretch gap-3')}>
        <span className="flex items-center gap-2">Applies to<ScopePills label="Applies to" value={scope === 'workspace' && !activeWorkspace ? 'all' : scope} onChange={setScope} workspace={workspaceName} /></span>
        <span className="flex items-center gap-2">Until<UntilField choice={choice} picked={picked} onChoice={setChoice} onPicked={setPicked} /></span>
        <Input aria-label="Why (optional)" placeholder="Why (optional)" value={reason} className={cn('min-w-40', !phone && 'flex-1')} onChange={(event) => setReason(event.target.value)} />
      </div>
      {error && <Callout tone="failed" role="alert">{error}</Callout>}
      <Guarantees words={words} phone={phone} adding={adding} />
      {phone && <Button type="button" variant="secondary" onClick={() => setOpen(false)}>Cancel</Button>}
    </form>
  )

  if (!phone) {
    return (
      <section id="rule-add" aria-label="Add a rule" className="flex scroll-mt-4 flex-col gap-3 rounded-panel border border-seam p-3">
        <SectionLabel as="h3">Add a rule</SectionLabel>
        {fields}
      </section>
    )
  }
  return (
    <>
      <div id="rule-add" className="sticky bottom-0 z-10 -mx-4 mt-auto -mb-6 border-t border-seam bg-chrome px-4 pt-2 pb-[calc(0.5rem+env(safe-area-inset-bottom))]">
        <Button variant="secondary" className="h-11 w-full justify-start" onClick={() => setOpen(true)}><Plus />Add a rule…</Button>
      </div>
      <Dialog open={open} onOpenChange={setOpen}>
        <DialogContent variant="bottom" showCloseButton={false} aria-describedby={undefined}>
          <DialogTitle>Add a rule</DialogTitle>
          {fields}
        </DialogContent>
      </Dialog>
    </>
  )
}
