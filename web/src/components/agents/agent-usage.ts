import { useEffect, useRef, useState } from 'react'
import type { Api } from '@/lib/api'
import { message } from '@/lib/format'
import type { AgentLogin, UsageProvider } from '@/lib/types'
import { useStore } from '@/store'

export type Usage = { provider?: UsageProvider; error?: string }

// One default read covers both providers. Moving a login does not change which accounts to read. `onAnswer` hears each login whose usage the server answered.
export function useLoginUsage(client: Pick<Api, 'accountUsage'>, logins?: AgentLogin[], readDefault = false, agent: 'claude' | 'codex' = 'claude', onAnswer?: (login: string) => void) {
  const heard = useRef(onAnswer)
  useEffect(() => { heard.current = onAnswer })
  const identity = useStore((s) => s.identityKey)
  const member = useStore((s) => s.info?.member.id)
  const ids = new Set(logins?.map((login) => login.id))
  if (readDefault) ids.add('default')
  const key = Array.from(ids).sort().join(' ')
  const [read, setRead] = useState<{ identity: string | null; key: string; usage: Record<string, Usage> }>()
  useEffect(() => {
    if (!key) {
      setRead(undefined)
      return
    }
    let live = true
    const save = (entries: Record<string, Usage>) => {
      if (live) setRead((old) => ({
        identity, key,
        usage: { ...(old?.identity === identity && old.key === key ? old.usage : {}), ...entries },
      }))
    }
    for (const id of key.split(' ')) {
      client.accountUsage(id === 'default' ? {} : { login: id }).then(
        ({ providers, login, account_member_id }) => {
          if ((member && account_member_id !== member) || (login ?? 'default') !== id) {
            save({ [id]: { error: 'Usage returned for a different account or login.' } })
            return
          }
          save({
            [id]: { provider: providers.find((p) => p.provider === agent) },
            ...(id === 'default' && { codex: { provider: providers.find((p) => p.provider === 'codex') } }),
          })
          if (live) heard.current?.(id)
        },
        (err: unknown) => save({ [id]: { error: message(err) } }),
      )
    }
    return () => { live = false }
  }, [client, key, identity, agent, member])
  return read?.identity === identity && read.key === key ? read.usage : {}
}
