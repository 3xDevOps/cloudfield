import { useState } from 'react'
import { LogIn, Trash2, TriangleAlert } from '@/components/icons'
import { PerUseBadge } from '@/components/per-use-badge'
import { Button } from '@/components/ui/button'
import type { Api } from '@/lib/api'
import { handOverFocus } from '@/lib/hooks'
import type { AgentInfo, AgentLogin } from '@/lib/types'
import { currentWindows, loginLimit } from '@/routes/settings/usage'
import { useCapability } from '@/store/hooks'
import { openSignIn } from '@/store/sign-in-dialog'
import { RemoveLogin } from './agent-logins'
import { useLoginUsage } from './agent-usage'
import { codexDevice, codexMethod } from './codex-login'
import { LoginMeters } from './login-meters'

export function CodexLogins({ agent, logins, client, onChanged, refusedBy, signingIn }: {
  agent: AgentInfo
  logins: AgentLogin[]
  client: Api
  onChanged: () => Promise<boolean>
  refusedBy?: string
  signingIn: boolean
}) {
  const caps = useCapability()
  const [removing, setRemoving] = useState<AgentLogin>()
  const read = caps.hasMethod('account.usage') && !signingIn
  const usage = useLoginUsage(client, read ? logins.filter((item) => item.kind === 'subscription') : undefined, false, 'codex')
  const now = Date.now()
  return (
    <>
      <p className="my-3 text-ui-sm text-muted">Only you can choose these logins, in New session. A session stays on its login without fallback; a ChatGPT login serves one session at a time.</p>
      <ul aria-label="Private Codex logins" className="flex flex-col divide-y divide-seam border-t border-seam">
        {logins.map((login) => {
          const key = login.kind === 'api_key'
          const canReplace = key ? agent.api_key_login && caps.hasMethod('agent.login.api_key')
            : login.kind === 'subscription' && agent.login_command && codexDevice(caps)
          const row = usage[login.id]
          const windows = currentWindows(row?.provider, now)
          const limit = loginLimit(row?.provider, now)?.words
          const error = row?.error || row?.provider?.error
          return (
            <li key={login.id} aria-label={`Login ${login.name}`} className="flex min-w-0 flex-col gap-1.5 py-3 wrap-anywhere">
              <div className="flex items-center justify-between gap-2">
                <div className="flex min-h-7 min-w-0 flex-wrap items-center gap-x-2">
                  <span className="text-ui font-medium text-text">{login.name}</span>
                  {key ? <><span className="text-ui-sm text-muted">API key</span><PerUseBadge /></> : <span className="text-ui-sm text-muted">{codexMethod(login)}</span>}
                </div>
                {caps.hasMethod('agent.login.remove') && (
                  <Button variant="ghost" size="icon" label={`Remove ${login.name}`}
                    onClick={(event) => { handOverFocus(event.currentTarget); setRemoving(login) }}>
                    <Trash2 />
                  </Button>
                )}
              </div>
              {login.problem && <span className="font-code text-ui-sm text-state-warning">{login.problem}</span>}
              {limit && <span className="inline-flex items-center gap-1.5 text-ui-sm text-text"><TriangleAlert aria-hidden className="size-3.5 shrink-0 text-state-warning" />{limit}</span>}
              {error && <span className="text-ui-sm text-muted">{windows.length ? 'Last read, not current' : 'Usage not read'}: <span className="font-code">{error}</span></span>}
              {windows.length > 0 && <LoginMeters label={`Login ${login.name}`} windows={windows} now={now} compact />}
              {canReplace && (
                <Button variant="quiet" size="sm" className="self-start"
                  disabled={!!refusedBy} aria-describedby={refusedBy}
                  aria-label={key ? `Replace API key for ${login.name}` : `Sign in again to ${login.name}`}
                  onClick={() => openSignIn({ agent: 'codex', mode: 'again', login: login.id, name: login.name })}>
                  <LogIn />{key ? 'Replace API key' : 'Sign in again'}
                </Button>
              )}
            </li>
          )
        })}
      </ul>
      {removing && <RemoveLogin agent="codex" login={removing} client={client} onChanged={() => void onChanged()} onClose={() => setRemoving(undefined)} />}
    </>
  )
}
