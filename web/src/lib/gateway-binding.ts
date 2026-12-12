import { useEffect, useState } from 'react'
import type { Api } from '@/lib/api'
import { errorSentence } from '@/lib/format'
import { useStore } from '@/store'

export function insecurePage(): boolean {
  return window.isSecureContext === false
}

export type GatewayBinding = { ready: boolean; error?: string; params: { gateway_link?: string } }

/** Pin the local link when the dialog opens so a relink cannot send a secret to another server. */
export function useGatewayBinding(client: Api, secret: 'passphrase' | 'API key' | false = 'passphrase'): GatewayBinding {
  const local = useStore((s) => s.capabilities?.gateway === 'local')
  const [read, setRead] = useState<{ link?: string; error?: string } | null>(null)
  useEffect(() => {
    if (!local || !secret) return
    let live = true
    client.localLinkStatus().then(
      (status) => live && setRead(status.link_key
        ? { link: status.link_key }
        : { error: `this cloudfield gui does not report which server it reaches (link.status has no link_key), so the dashboard sends no ${secret} through it; update cloudfield, then open this dialog again` }),
      (err: unknown) => live && setRead({ error: `${errorSentence(err)}; without the server cloudfield gui reaches, the dashboard sends no ${secret}` }),
    )
    return () => {
      live = false
    }
  }, [client, local, secret])
  if (!local) return { ready: true, params: {} }
  return { ready: read?.link !== undefined, ...(read?.error && { error: read.error }), params: read?.link ? { gateway_link: read.link } : {} }
}
