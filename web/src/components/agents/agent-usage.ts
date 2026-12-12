import { useEffect, useState } from 'react'
import type { Api } from '@/lib/api'
import { message } from '@/lib/format'
import type { AgentLogin, UsageProvider } from '@/lib/types'
import { useStore } from '@/store'

export type Usage = { provider?: UsageProvider; error?: string }

// One default read covers both providers. Moving a login does not change which accounts to read.
export function useLoginUsage(client: Pick<Api, 'accountUsage'>, logins?: AgentLogin[], readDefault = false) {
  const identity = useStore((s) => s.identityKey)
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
        ({ providers }) => save({
          [id]: { provider: providers.find((p) => p.provider === 'claude') },
          ...(id === 'default' && { codex: { provider: providers.find((p) => p.provider === 'codex') } }),
        }),
        (err: unknown) => save({ [id]: { error: message(err) } }),
      )
    }
    return () => { live = false }
  }, [client, key, identity])
  return read?.identity === identity && read.key === key ? read.usage : {}
}
