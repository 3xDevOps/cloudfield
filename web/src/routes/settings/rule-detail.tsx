import { useEffect, useState } from 'react'
import { ChevronLeft, Trash2 } from '@/components/icons'
import { Badge } from '@/components/ui/badge'
import { Button } from '@/components/ui/button'
import { Callout } from '@/components/ui/callout'
import { Dialog, DialogContent, DialogDescription, DialogTitle } from '@/components/ui/dialog'
import { Skeleton } from '@/components/ui/skeleton'
import type { Api } from '@/lib/api'
import { errorSentence } from '@/lib/format'
import type { MemberRule, MemberRuleRead } from '@/lib/member-rule-types'
import type { MemoryEntry } from '@/lib/memory-types'
import { useRunTitle } from '@/routes/settings/memory-caption'
import { ForgetDialog, type ForgetTarget } from '@/routes/settings/memory-forget'
import { day, endDay, ruleCaption, WaitingLine } from '@/routes/settings/rule-row'

const stateWord = { active: 'Active', superseded: 'Superseded', retired: 'Retired', off: 'Off' } as const

/** The rules/ entry that holds a rule's words: the rule names no entry, the entry names its rule. */
async function ruleEntry(client: Api, rule: string): Promise<MemoryEntry> {
  let page: string | undefined
  do {
    const listed = await client.assistantMemoryList({ folder: 'rules', page })
    const found = listed.entries?.find((e) => e.rule_id === rule)
    if (found) return found
    page = listed.next_page
  } while (page)
  throw new Error(`no memory entry holds the words of rule ${rule}`)
}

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
  const [error, setError] = useState<string | null>(null)
  const [forget, setForget] = useState<ForgetTarget | null>(null)
  const [forgetError, setForgetError] = useState<string | null>(null)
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

  const askForget = async () => {
    setForgetError(null)
    try {
      const e = await ruleEntry(client, rule.id)
      setForget({
        path: e.path,
        verb: 'Forget',
        preview: () => client.assistantMemoryForget({ id: e.id, expected_version: e.version, confirm: false }),
        confirm: async () => {
          await client.assistantMemoryForget({ id: e.id, expected_version: e.version, confirm: true })
          onForgotten(e.path)
        },
      })
    } catch (err) {
      setForgetError(errorSentence(err))
    }
  }

  return (
    <div className="flex min-w-0 flex-col gap-4">
      <div className="flex min-w-0 flex-col gap-1.5">
        <p className="text-ui font-medium break-words whitespace-pre-wrap text-text">{rule.held ? 'Restriction kept · Review or lift' : `“${rule.words}”`}</p>
        <span className="flex flex-wrap gap-1.5">
          {rule.lapsed ? <Badge>Ended {rule.until_at ? endDay(rule.until_at) : day(rule.changed_at)}</Badge> : <Badge tone={rule.enforcement === 'enforced' ? 'done' : 'neutral'}>{rule.enforcement === 'enforced' ? 'Enforced' : 'Judged'}</Badge>}
          <Badge>{rule.workspace_id ? rule.workspace_name ?? rule.workspace_id : 'All my workspaces'}</Badge>
          {rule.work_id && <Badge>Only {rule.work_name ?? rule.work_id}</Badge>}
          <Badge>{stateWord[rule.state]}</Badge>
        </span>
        <p className="text-ui-sm text-muted">{ruleCaption(rule, title)}</p>
        {rule.sentence && <p className="text-ui-sm text-text">{rule.held ? rule.sentence : `Enforced as: ${rule.sentence}`}</p>}
        <WaitingLine rule={rule.id} />
      </div>
      {!rule.held && <Versions rule={rule} chain={chain} />}
      {!rule.held && rule.words !== '' && (
        <div className="flex min-w-0 flex-col gap-2">
          {forgetError && <Callout tone="failed" role="alert">{forgetError}</Callout>}
          <Button size="sm" variant="ghost" className="-ml-2 self-start text-state-failed coarse:h-11" onClick={() => void askForget()} data-forget>
            <Trash2 />Forget the words…
          </Button>
        </div>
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
