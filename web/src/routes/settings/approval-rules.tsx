import { useEffect, useState } from 'react'
import { Button } from '@/components/ui/button'
import { Badge } from '@/components/ui/badge'
import { RelativeTime } from '@/components/ui/relative-time'
import type { Api } from '@/lib/api'
import type { AssistantRule } from '@/lib/assistant-types'
import { errorSentence } from '@/lib/format'
import { SettingRow, SettingsSection, TryAgain } from '@/routes/settings/layout'
import { useStore } from '@/store'
import { refreshAssistant } from '@/store/assistant-stream'
import { useAssistantMemory } from '@/store/hooks'
import { useKept } from '@/store/kept'

/** The member's approval rules, each revoked with one click; the server reads them on every card. */
export function ApprovalRulesSection({ client }: { client: Api }) {
  const [rules, setRules] = useKept<AssistantRule[] | null>('assistant:rules', null)
  const [error, setError] = useState<string | null>(null)
  const [revoking, setRevoking] = useState('')
  const [attempt, setAttempt] = useState(0)

  const identity = useStore((s) => s.identityKey)
  const saves = useStore((s) => s.ruleSaves)
  const memory = useAssistantMemory()

  useEffect(() => {
    let live = true
    setError(null)
    client.assistantRules().then(
      (r) => live && setRules(r),
      (err: unknown) => live && setError(errorSentence(err)),
    )
    return () => {
      live = false
    }
  }, [client, attempt, identity, saves, setRules])

  const revoke = (id: string) => {
    setRevoking(id)
    setError(null)
    client.assistantRuleRevoke(id).then(
      () => {
        if (useStore.getState().identityKey !== identity) return
        setRules((held) => held?.filter((r) => r.id !== id) ?? null)
        // A read started before the revoke may still list the rule.
        setAttempt((n) => n + 1)
        void refreshAssistant(useStore, client)
      },
      (err: unknown) => useStore.getState().identityKey === identity && setError(errorSentence(err)),
    ).finally(() => setRevoking(''))
  }

  return (
    <SettingsSection
      title="Approval rules"
      id="approval-rules"
      description={(
        <>
          Actions that skip their card while Let the assistant act without asking is off. Add one with Always approve on a card.
          {memory && (
            <>
              {' '}Rules in your own words are in Rules.{' '}
              <Button variant="link" onClick={() => useStore.getState().navigate('settings', { section: 'rules' })}>Open</Button>
            </>
          )}
        </>
      )}
    >
      {rules === null && !error && <SettingRow label="Reading your rules…" />}
      {rules?.length === 0 && (
        <SettingRow label="No rules yet" help="Choose Always approve on a card to add one." />
      )}
      {rules?.map((rule) => (
        <SettingRow
          key={rule.id}
          label={rule.inactive ? <span className="text-muted">{rule.wording} <Badge>Inactive</Badge></span> : rule.wording}
          help={(
            <>
              {rule.inactive && <p>Inactive: {rule.inactive}</p>}
              <p className="break-words">From: {rule.summary}</p>
              <p>
                Created <RelativeTime at={rule.created_at} />
                <span className="text-icon-faint"> / </span>
                {rule.last_used_at ? <>last used <RelativeTime at={rule.last_used_at} />, {rule.uses === 1 ? 'once' : `${rule.uses} times`}</> : 'never used'}
              </p>
            </>
          )}
          control={(
            <Button size="sm" variant="secondary" aria-label={`Revoke ${rule.wording}`} disabled={revoking !== ''} onClick={() => revoke(rule.id)}>
              {revoking === rule.id ? 'Revoking…' : 'Revoke'}
            </Button>
          )}
        />
      ))}
      {error && (
        <SettingRow label="Couldn’t read your rules" help={<span role="alert" className="text-state-failed">{error}</span>}>
          {rules === null && <TryAgain onClick={() => { setError(null); setAttempt((n) => n + 1) }} />}
        </SettingRow>
      )}
    </SettingsSection>
  )
}
