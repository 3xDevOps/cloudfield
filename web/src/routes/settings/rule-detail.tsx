import { useEffect, useState } from 'react'
import { ChevronLeft } from '@/components/icons'
import { Badge } from '@/components/ui/badge'
import { Button } from '@/components/ui/button'
import { Callout } from '@/components/ui/callout'
import { Dialog, DialogContent, DialogDescription, DialogTitle } from '@/components/ui/dialog'
import { Skeleton } from '@/components/ui/skeleton'
import type { Api } from '@/lib/api'
import { errorSentence } from '@/lib/format'
import type { MemberRuleRead } from '@/lib/member-rule-types'
import { day, ruleCaption, WaitingLine } from '@/routes/settings/rule-row'
import { useStore } from '@/store'
import { runLabel } from '@/lib/status'

const stateWord = { active: 'Active', superseded: 'Superseded', retired: 'Retired', off: 'Off' } as const

function DetailBody({ client, id }: { client: Api; id: string }) {
  const runs = useStore((s) => s.runs)
  const [read, setRead] = useState<MemberRuleRead | null>(null)
  const [error, setError] = useState<string | null>(null)
  useEffect(() => {
    let live = true
    setRead(null)
    setError(null)
    client.assistantMemoryRule({ id }).then(
      (result) => live && setRead(result),
      (err: unknown) => live && setError(errorSentence(err)),
    )
    return () => {
      live = false
    }
  }, [client, id])
  if (error) return <Callout tone="neutral">That rule does not exist. It may have been forgotten.</Callout>
  if (!read) return <Skeleton className="h-24" />
  const { rule, chain } = read
  const title = (run: string) => (runs[run] ? runLabel(runs[run]) : run)
  const versions = [...chain].reverse()
  return (
    <div className="flex min-w-0 flex-col gap-4">
      <div className="flex min-w-0 flex-col gap-1.5">
        <p className="text-ui font-medium break-words whitespace-pre-wrap text-text">{rule.held ? 'Restriction kept · Review or lift' : `“${rule.words}”`}</p>
        <span className="flex flex-wrap gap-1.5">
          {rule.lapsed ? <Badge>Ended {day(rule.until_at ?? rule.changed_at)}</Badge> : <Badge tone={rule.enforcement === 'enforced' ? 'done' : 'neutral'}>{rule.enforcement === 'enforced' ? 'Enforced' : 'Judged'}</Badge>}
          <Badge>{rule.workspace_id ? rule.workspace_name ?? rule.workspace_id : 'All my workspaces'}</Badge>
          {rule.work_id && <Badge>Only {rule.work_name ?? rule.work_id}</Badge>}
          <Badge>{stateWord[rule.state]}</Badge>
        </span>
        <p className="text-ui-sm text-muted">{ruleCaption(rule, title)}</p>
        {rule.sentence && <p className="text-ui-sm text-text">{rule.held ? rule.sentence : `Enforced as: ${rule.sentence}`}</p>}
        <WaitingLine waiting={rule.waiting} />
      </div>
      {!rule.held && (
        <section aria-label={`History, ${versions.length} versions`} className="flex min-w-0 flex-col gap-2">
          {rule.from_preference && !rule.keeps_history && versions.length <= 1 && (
            <p className="text-ui-sm text-muted">Earlier changes to this rule replaced it in place. Turn on Keep versions below to keep them from now on.</p>
          )}
          <ol className="flex min-w-0 flex-col divide-y divide-seam rounded-panel border border-seam">
            {versions.map((version, index) => (
              <li key={version.id} className="flex min-w-0 flex-col gap-0.5 px-3 py-2">
                <p className="text-ui-sm text-muted">Version {versions.length - index} · {day(version.created_at)} · {stateWord[version.state]}</p>
                <p className="text-ui break-words whitespace-pre-wrap text-text">{version.words}</p>
              </li>
            ))}
          </ol>
        </section>
      )}
    </div>
  )
}

/** A rule's detail and History: a side sheet on a desktop, a pushed screen on a phone. */
export function RuleDetail({ client, id, phone, onClose }: { client: Api; id: string; phone: boolean; onClose: () => void }) {
  if (phone) {
    return (
      <div className="flex min-w-0 flex-col gap-3">
        <Button variant="ghost" size="sm" className="-ml-2 self-start" onClick={onClose}><ChevronLeft />Rules</Button>
        <DetailBody client={client} id={id} />
      </div>
    )
  }
  return (
    <Dialog open onOpenChange={(open) => !open && onClose()}>
      <DialogContent variant="side" className="w-[480px] gap-3 overflow-y-auto p-4">
        <DialogTitle>History</DialogTitle>
        <DialogDescription className="sr-only">Rules</DialogDescription>
        <DetailBody client={client} id={id} />
      </DialogContent>
    </Dialog>
  )
}

