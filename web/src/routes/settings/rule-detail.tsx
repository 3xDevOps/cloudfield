import { useEffect, useState } from 'react'
import { RuleSentence } from '@/components/assistant/screens/rule-chip'
import { ChevronLeft, Trash2 } from '@/components/icons'
import { Badge } from '@/components/ui/badge'
import { Button } from '@/components/ui/button'
import { Callout } from '@/components/ui/callout'
import { Dialog, DialogContent, DialogDescription, DialogTitle } from '@/components/ui/dialog'
import { Skeleton } from '@/components/ui/skeleton'
import { type Api, ApiError } from '@/lib/api'
import { errorSentence } from '@/lib/format'
import type { MemberRule, MemberRuleRead } from '@/lib/member-rule-types'
import { useRunTitle } from '@/routes/settings/memory-caption'
import { ForgetDialog, type ForgetTarget } from '@/routes/settings/memory-forget'
import { day, endDay, ruleCaption, WaitingLine } from '@/routes/settings/rule-row'

const stateWord = { active: 'Active', superseded: 'Superseded', retired: 'Retired', off: 'Off' } as const

/** Each wording of the rule, newest first. */
function Versions({ rule, chain }: { rule: MemberRule; chain: MemberRule[] }) {
  return (
    <section aria-label={`History, ${chain.length} versions`} className="flex min-w-0 flex-col gap-2">
      {rule.from_preference && !rule.keeps_history && chain.length <= 1 && (
        <p className="text-ui-sm text-muted">Earlier changes to this rule replaced it in place. Turn on Keep versions below to keep them from now on.</p>
      )}
      <ol className="flex min-w-0 flex-col divide-y divide-seam rounded-panel border border-seam">
        {chain.map((version, index) => ({ version, index })).reverse().map(({ version, index }) => (
          <li key={version.id} className="flex min-w-0 flex-col gap-0.5 px-3 py-2">
            <p className="text-ui-sm text-muted">{`Version ${index + 1} · ${day(version.created_at)} · ${stateWord[version.state]}`}</p>
            <p className="text-ui break-words whitespace-pre-wrap text-text">{version.words}</p>
          </li>
        ))}
      </ol>
    </section>
  )
}

function DetailBody({ client, id, onForgotten }: { client: Api; id: string; onForgotten: (path: string) => void }) {
  const title = useRunTitle()
  const [read, setRead] = useState<MemberRuleRead | null>(null)
  const [error, setError] = useState<{ text: string; missing: boolean } | null>(null)
  const [forget, setForget] = useState<ForgetTarget | null>(null)
  useEffect(() => {
    let live = true
    setRead(null)
    setError(null)
    client.assistantMemoryRule({ id }).then(
      (result) => live && setRead(result),
      (err: unknown) => live && setError({ text: errorSentence(err), missing: err instanceof ApiError && err.status === 404 }),
    )
    return () => {
      live = false
    }
  }, [client, id])
  if (error) return error.missing ? <Callout tone="neutral">That rule does not exist. It may have been forgotten.</Callout> : <Callout tone="failed" role="alert">{error.text}</Callout>
  if (!read) return <Skeleton className="h-24" />
  const { rule, chain } = read

  const entry = rule.entry_id && rule.entry_version ? { id: rule.entry_id, expected_version: rule.entry_version } : undefined
  const name = rule.entry_path
  const askForget = () => {
    if (!entry || !name) return
    setForget({
      path: name,
      verb: 'Forget',
      preview: () => client.assistantMemoryForget({ ...entry, confirm: false }),
      confirm: async () => {
        await client.assistantMemoryForget({ ...entry, confirm: true })
        onForgotten(name)
      },
    })
  }

  return (
    <div className="flex min-w-0 flex-col gap-4">
      <div className="flex min-w-0 flex-col gap-1.5">
        <p className="text-ui font-medium break-words whitespace-pre-wrap text-text">{rule.held ? 'Restriction kept · Review or lift' : `“${rule.words}”`}</p>
        <span className="flex flex-wrap gap-1.5">
          {rule.lapsed ? <Badge>Ended {rule.until_at ? endDay(rule.until_at) : day(rule.changed_at)}</Badge> : <Badge tone={rule.enforcement === 'enforced' ? 'done' : 'neutral'}>{rule.enforcement === 'enforced' ? 'Enforced' : 'Judged'}</Badge>}
          <Badge>{rule.workspace_id ? rule.workspace_name ?? rule.workspace_id : 'All my workspaces'}</Badge>
          {rule.work_id && <Badge>Only {rule.work_name ?? rule.work_id}</Badge>}
          {rule.state !== 'active' && <Badge>{stateWord[rule.state]}</Badge>}
        </span>
        <p className="text-ui-sm text-muted">{ruleCaption(rule, title)}</p>
        {rule.sentence && <p className="text-ui-sm text-text">{!rule.held && 'Enforced as: '}<RuleSentence text={rule.sentence} /></p>}
        <WaitingLine rule={rule.id} />
      </div>
      {!rule.held && <Versions rule={rule} chain={chain} />}
      {!rule.held && rule.words !== '' && entry && name && (
        <Button size="sm" variant="ghost" className="-ml-2 self-start text-state-failed coarse:h-11" onClick={askForget} data-forget>
          <Trash2 />Forget the words…
        </Button>
      )}
      <ForgetDialog target={forget} onClose={() => setForget(null)} onCancel={() => {
        setForget(null)
        setTimeout(() => document.querySelector<HTMLElement>('[data-forget]')?.focus(), 0)
      }} />
    </div>
  )
}

/** A rule's detail and History: a side sheet on a desktop, a pushed screen on a phone. */
export function RuleDetail({ client, id, phone, onClose, onForgotten }: { client: Api; id: string; phone: boolean; onClose: () => void; onForgotten: (path: string) => void }) {
  if (phone) {
    return (
      <div className="flex min-w-0 flex-col gap-3">
        <Button variant="ghost" size="sm" className="-ml-2 self-start" onClick={onClose}><ChevronLeft />Rules</Button>
        <h2 className="text-title text-text">History</h2>
        <DetailBody client={client} id={id} onForgotten={onForgotten} />
      </div>
    )
  }
  return (
    <Dialog open onOpenChange={(open) => !open && onClose()}>
      <DialogContent variant="side" className="w-[480px] gap-3 overflow-y-auto p-4">
        <DialogTitle>History</DialogTitle>
        <DialogDescription className="sr-only">Rules</DialogDescription>
        <DetailBody client={client} id={id} onForgotten={onForgotten} />
      </DialogContent>
    </Dialog>
  )
}
