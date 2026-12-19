import { useState } from 'react'
import { LogIn, Trash2 } from '@/components/icons'
import { Button } from '@/components/ui/button'
import type { Api } from '@/lib/api'
import { handOverFocus } from '@/lib/hooks'
import type { AgentInfo, AgentLogin } from '@/lib/types'
import { currentWindows, limitWords } from '@/routes/settings/usage'
import { useCapability } from '@/store/hooks'
import { openSignIn } from '@/store/sign-in-dialog'
import { RemoveLogin } from './agent-logins'
import { useLoginUsage } from './agent-usage'
import { codexDevice, codexMethod } from './codex-login'
import { RemainingMeters } from './remaining-meters'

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
      <p className="my-3 text-ui-sm text-muted">Only you can choose these logins. Pick one for a new session. It stays on that login without fallback. A ChatGPT login serves one session at a time.</p>
      <ul aria-label="Private Codex logins" className="flex flex-col divide-y divide-seam border-t border-seam">
        {logins.map((login) => {
          const key = login.kind === 'api_key'
          const canReplace = key ? agent.api_key_login && caps.hasMethod('agent.login.api_key')
            : login.kind === 'subscription' && agent.login_command && codexDevice(caps)
          const row = usage[login.id]
          const windows = currentWindows(row?.provider, now)
          const limit = limitWords(row?.provider, now)
          const error = row?.error || row?.provider?.error
          return (
            <li key={login.id} aria-label={`Login ${login.name}`} className="flex min-w-0 flex-col gap-2 py-3 wrap-anywhere">
              <div className="flex items-start justify-between gap-2">
                <div className="flex min-h-11 min-w-0 flex-wrap items-center gap-x-2 @min-[900px]/agents:pointer-fine:min-h-8.5">
                  <span className="text-(length:--text-title) font-semibold text-text">{login.name}</span>
                  <span className="text-ui-sm text-muted">{codexMethod(login)}</span>
                </div>
                {caps.hasMethod('agent.login.remove') && (
                  <Button variant="ghost" size="icon" className="size-11 @min-[900px]/agents:pointer-fine:size-8.5" label={`Remove ${login.name}`}
                    onClick={(event) => { handOverFocus(event.currentTarget); setRemoving(login) }}>
                    <Trash2 />
                  </Button>
                )}
              </div>
              {login.problem && <span className="font-code text-ui-sm text-state-needs-you">{login.problem}</span>}
              {limit && <span className="text-ui-sm text-state-needs-you">{limit}</span>}
              {error && <span className="text-ui-sm text-muted">{windows.length ? 'Last read, not current' : 'Usage not read'}: <span className="font-code">{error}</span></span>}
              {windows.length > 0 && <RemainingMeters label={`Login ${login.name}`} windows={windows} now={now} compact />}
              {canReplace && (
                <Button variant="link" className="min-h-11 self-start @min-[900px]/agents:pointer-fine:min-h-8.5"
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
