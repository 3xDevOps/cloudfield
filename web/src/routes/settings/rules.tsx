import { type ReactNode, useEffect, useId, useMemo, useRef, useState } from 'react'
import { toast } from 'sonner'
import { useAssistantAllowed } from '@/components/assistant/button'
import { Shield } from '@/components/icons'
import { Button } from '@/components/ui/button'
import { Callout } from '@/components/ui/callout'
import { Collapsible, CollapsibleContent, CollapsibleTrigger } from '@/components/ui/collapsible'
import { CountBadge } from '@/components/ui/count-badge'
import { EmptyState } from '@/components/ui/empty-state'
import { SectionLabel } from '@/components/ui/section-label'
import { Skeleton } from '@/components/ui/skeleton'
import { Switch } from '@/components/ui/switch'
import type { Api } from '@/lib/api'
import type { AssistantRule } from '@/lib/assistant-types'
import { useIsMobile } from '@/lib/breakpoints'
import { errorSentence } from '@/lib/format'
import { useDelayed } from '@/lib/hooks'
import type { MemberRule, MemberRuleBudget } from '@/lib/member-rule-types'
import { SettingRow, TryAgain } from '@/routes/settings/layout'
import { RuleAdd } from '@/routes/settings/rule-add'
import { RuleDetail } from '@/routes/settings/rule-detail'
import { RuleBudget, RuleMerge } from '@/routes/settings/rule-merge'
import { HoldRow, type RowActions, RuleRow } from '@/routes/settings/rule-row'
import { useStore } from '@/store'
import { useAssistantMemory } from '@/store/hooks'

const box = 'flex min-w-0 flex-col divide-y divide-seam rounded-panel border border-seam'

function RulesGroup({ title, count, lead, children }: { title: string; count?: number; lead?: ReactNode; children: ReactNode }) {
  const id = useId()
  return (
    <section aria-label={count === undefined ? title : `${title}, ${count} rules`} className="flex min-w-0 flex-col gap-2">
      <div className="flex items-center gap-2">
        <SectionLabel as="h3" id={id} tabIndex={-1} className="outline-none">{title}</SectionLabel>
        {count !== undefined && <CountBadge>{count}</CountBadge>}
      </div>
      {lead}
      {children}
    </section>
  )
}

const newest = (a: MemberRule, b: MemberRule) => Date.parse(b.said_at) - Date.parse(a.said_at)

export function groupRules(rules: MemberRule[]) {
  // M saves no widening; a row holding one is never shown.
  const shown = rules.filter((rule) => rule.direction === 'narrow').sort(newest)
  const active = shown.filter((rule) => rule.state === 'active' && !rule.lapsed)
  return {
    enforced: [...active.filter((rule) => rule.enforcement === 'enforced' && !rule.held), ...active.filter((rule) => rule.held)],
    judged: active.filter((rule) => rule.enforcement === 'judged' && !rule.held),
    lapsed: shown.filter((rule) => rule.lapsed && !rule.reviewed_at),
    off: shown.filter((rule) => rule.state === 'off'),
  }
}

/** Settings › Rules: every rule in the member's own words. Keyed by identity, so another member never inherits the list. */
export function RulesSection({ client }: { client: Api }) {
  const identity = useStore((s) => s.identityKey)
  return <RulesBody key={identity} client={client} />
}

type Load = { kind: 'loading' } | { kind: 'ready' } | { kind: 'failed'; error: string }

function RulesBody({ client }: { client: Api }) {
  const phone = useIsMobile()
  const readOnly = !useAssistantMemory()
  const allowed = useAssistantAllowed()
  const status = useStore((s) => s.assistantStatus)
  const cards = useStore((s) => s.assistantStatus?.confirmations.map((card) => card.id).join(' '))
  const entry = useStore((s) => (s.route.name === 'settings' ? s.route.params.entry : undefined))
  const navigate = useStore((s) => s.navigate)
  const activeWorkspace = useStore((s) => s.activeWorkspace)
  const workspaces = useStore((s) => s.workspaces)
  const [rules, setRules] = useState<MemberRule[]>([])
  const [budget, setBudget] = useState<MemberRuleBudget>({ bytes: 0, limit: 6144, left_ids: [] })
  const [load, setLoad] = useState<Load>({ kind: 'loading' })
  const [attempt, setAttempt] = useState(0)
  const [offOpen, setOffOpen] = useState(false)
  const [merging, setMerging] = useState(false)
  const [selected, setSelected] = useState<string[]>([])
  const [history, setHistory] = useState<boolean | null>(null)
  const [historyError, setHistoryError] = useState<string | null>(null)
  const writes = useRef(0)
  const focusSwitch = useRef<string | null>(null)
  const skeleton = useDelayed(load.kind === 'loading')

  useEffect(() => {
    let live = true
    const before = writes.current
    client.assistantMemoryRules({ view: 'all' }).then(
      (result) => {
        if (!live) return
        // The read may predate a write that answered meanwhile.
        if (writes.current !== before) {
          setAttempt((n) => n + 1)
          return
        }
        setRules(result.rules)
        setBudget(result.budget)
        setLoad({ kind: 'ready' })
      },
      (err: unknown) => live && setLoad({ kind: 'failed', error: errorSentence(err) }),
    )
    return () => {
      live = false
    }
  }, [client, attempt, cards])

  const migrated = rules.some((rule) => rule.from_preference)
  useEffect(() => {
    if (!migrated || readOnly) return
    let live = true
    client.assistantSettings({}).then(
      (settings) => live && setHistory(settings.memory_history === true),
      (err: unknown) => live && setHistoryError(errorSentence(err)),
    )
    return () => {
      live = false
    }
  }, [client, migrated, readOnly])

  const overlaps = rules.some((rule) => rule.overrides?.length)
  const [approvalRules, setApprovalRules] = useState<AssistantRule[]>([])
  useEffect(() => {
    if (!overlaps) return
    let live = true
    client.assistantRules().then((list) => live && setApprovalRules(list), () => {})
    return () => {
      live = false
    }
  }, [client, overlaps])

  useEffect(() => {
    const id = focusSwitch.current
    if (!id) return
    focusSwitch.current = null
    document.querySelector<HTMLElement>(`[data-rule-switch="${id}"]`)?.focus()
  })

  const groups = useMemo(() => groupRules(rules), [rules])

  const put = (rule: MemberRule) => {
    writes.current++
    setRules((current) => (current.some((r) => r.id === rule.id) ? current.map((r) => (r.id === rule.id ? rule : r)) : [rule, ...current]))
  }
  const openDetail = (id: string) => navigate('settings', { section: 'rules', entry: id })
  const closeDetail = () => navigate('settings', { section: 'rules' })
  const forgotten = (path: string) => {
    writes.current++
    toast(`Forgot ${path}.`)
    closeDetail()
    setAttempt((n) => n + 1)
  }

  const actions: RowActions = {
    client,
    readOnly,
    phone,
    activeWorkspace,
    activeWorkspaceName: workspaces[activeWorkspace]?.name,
    onChanged: (rule) => {
      if (rule.state === 'off') setOffOpen(true)
      focusSwitch.current = rule.id
      put(rule)
    },
    onReplaced: (gone, rule) => {
      writes.current++
      setRules((current) => [...(rule ? [rule] : []), ...current.filter((r) => r.id !== gone && r.id !== rule?.id)])
      setAttempt((n) => n + 1)
    },
    onOpen: openDetail,
    approvalWording: (id) => approvalRules.find((r) => r.id === id && !r.inactive)?.wording,
    onLeft: (id) => {
      const row = document.getElementById(`rule-${id}`)
      const next = (row?.nextElementSibling ?? row?.previousElementSibling) as HTMLElement | null
      const target = next?.querySelector<HTMLElement>('[role=switch], button') ?? row?.closest('section')?.querySelector<HTMLElement>('h3')
      setTimeout(() => target?.focus(), 0)
    },
  }

  const turnOnHistory = async () => {
    setHistoryError(null)
    try {
      const settings = await client.assistantSettings({ memory_history: true })
      setHistory(settings.memory_history === true)
    } catch (err) {
      setHistoryError(errorSentence(err))
    }
  }

  const detailID = entry?.startsWith('rul-') ? entry.split('@')[0] : undefined
  const missing = detailID !== undefined && load.kind === 'ready' && !rules.some((rule) => rule.id === detailID)
  if (phone && detailID) return <RuleDetail client={client} id={detailID} phone onClose={closeDetail} onForgotten={forgotten} />

  const row = (rule: MemberRule) => (rule.held
    ? <HoldRow key={rule.id} rule={rule} actions={actions} />
    : (
      <RuleRow
        key={rule.id}
        rule={rule}
        actions={actions}
        workspaceName={rule.workspace_id ? workspaces[rule.workspace_id]?.name : undefined}
        selectable={merging && rule.enforcement === 'judged' && rule.state === 'active' && !rule.lapsed}
        selected={selected.includes(rule.id)}
        onSelect={(on) => setSelected((current) => (on ? [...current, rule.id] : current.filter((id) => id !== rule.id)))}
      />
    ))
  const empty = load.kind === 'ready' && groups.enforced.length + groups.judged.length + groups.lapsed.length + groups.off.length === 0

  return (
    <div id="rule-list" className="flex min-h-full min-w-0 flex-col gap-6">
      {!readOnly && <RuleBudget budget={budget} rules={rules} merging={merging} onMerge={() => setMerging(true)} />}
      {missing && <Callout tone="neutral">That rule does not exist. It may have been forgotten.</Callout>}
      {status && status.use_assistant === false && allowed && <Callout tone="neutral">The Assistant is off. Your rules are kept and wait. When you turn it on, it lists what resumes before anything passes.</Callout>}
      {status?.preferences_enabled === false && <Callout tone="neutral">Memory is off, but your rules still apply.</Callout>}
      {status?.temporary && <Callout tone="neutral">Your current conversation is temporary. Your rules still apply in it.</Callout>}
      {!readOnly && !phone && <RuleAdd client={client} phone={false} onAdded={put} />}
      {load.kind === 'failed' && (
        <SettingRow label="Couldn’t read your rules" help={<span role="alert" className="text-state-failed">{load.error}</span>}>
          <TryAgain onClick={() => { setLoad({ kind: 'loading' }); setAttempt((n) => n + 1) }} />
        </SettingRow>
      )}
      {skeleton && load.kind === 'loading' && (
        <div aria-hidden className="flex flex-col gap-1.5">
          {[0, 1, 2, 3].map((i) => <Skeleton key={i} className="h-18" />)}
        </div>
      )}
      {empty && (
        <EmptyState icon={<Shield />} title="No rules yet" className="py-10">
          Say &ldquo;ask me before merging anything&rdquo; to your Assistant, or add one above.
        </EmptyState>
      )}
      {groups.enforced.length > 0 && (
        <RulesGroup title="Enforced" count={groups.enforced.length} lead={<p className="text-ui-sm text-muted">Enforced: the server checks it every time.</p>}>
          <ul className={box}>{groups.enforced.map(row)}</ul>
        </RulesGroup>
      )}
      {groups.judged.length > 0 && (
        <RulesGroup title="Judged" count={groups.judged.length} lead={<p className="text-ui-sm text-muted">A judged rule is applied by your Assistant from your words. It can miss one; when it does, nothing is done that an enforced rule stops.</p>}>
          <ul className={box}>{groups.judged.map(row)}</ul>
        </RulesGroup>
      )}
      {groups.lapsed.length > 0 && (
        <RulesGroup title="Lapsed" count={groups.lapsed.length}>
          <ul className={box}>{groups.lapsed.map(row)}</ul>
        </RulesGroup>
      )}
      {groups.off.length > 0 && (
        <section aria-label={`Off, ${groups.off.length} rules`}>
          <Collapsible open={offOpen} onOpenChange={setOffOpen}>
            <CollapsibleTrigger className="w-auto"><SectionLabel as="h3">Off</SectionLabel><CountBadge>{groups.off.length}</CountBadge></CollapsibleTrigger>
            <CollapsibleContent className="pt-2"><ul className={box}>{groups.off.map(row)}</ul></CollapsibleContent>
          </Collapsible>
        </section>
      )}
      {(load.kind === 'ready' || empty) && (
        <RulesGroup title="Always comes to you">
          <p className="rounded-panel border border-seam px-3 py-3 text-ui-sm text-text">Questions with pictures, anything on a teammate’s session, sign-ins and keys, and anything that changes what your Assistant may do.</p>
        </RulesGroup>
      )}
      <p className="text-ui-sm text-muted">
        Approval rules from Always approve on a card are in Settings&nbsp;→&nbsp;Assistant.{' '}
        <Button variant="link" className="text-ui-sm" onClick={() => navigate('settings', { section: 'approval-rules' })}>Open</Button>
      </p>
      {migrated && !readOnly && (
        <div className={box}>
          <SettingRow
            label="Keep versions of rules from before memory"
            labelFor="rules-keep-versions"
            help="Until you turn this on, editing one of those rules replaces it."
            control={<Switch id="rules-keep-versions" checked={history === true} disabled={history !== false} onCheckedChange={(on) => on && void turnOnHistory()} />}
          >
            {historyError && <Callout tone="failed" role="alert">{historyError}</Callout>}
          </SettingRow>
        </div>
      )}
      {merging && (
        <RuleMerge
          client={client}
          selected={rules.filter((rule) => selected.includes(rule.id))}
          onCancel={() => {
            setMerging(false)
            setSelected([])
          }}
          onMerged={(rule, merged) => {
            writes.current++
            setRules((current) => [rule, ...current.map((r) => (merged.includes(r.id) ? { ...r, state: 'off' as const } : r))])
            setMerging(false)
            setSelected([])
            setAttempt((n) => n + 1)
          }}
        />
      )}
      {!readOnly && phone && !merging && <RuleAdd client={client} phone onAdded={put} />}
      {!phone && detailID && !missing && <RuleDetail client={client} id={detailID} phone={false} onClose={closeDetail} onForgotten={forgotten} />}
    </div>
  )
}
