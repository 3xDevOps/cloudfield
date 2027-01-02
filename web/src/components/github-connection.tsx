import { isAdminRole } from '@/lib/permissions'
import { useLayoutEffect, useRef, useState } from 'react'
import { CircleCheck, GitHub } from '@/components/icons'
import { Badge } from '@/components/ui/badge'
import { Button } from '@/components/ui/button'
import { Spinner } from '@/components/ui/spinner'
import { api, type Api } from '@/lib/api'
import { message } from '@/lib/format'
import type { GitHubOAuthResult, ServerInfo } from '@/lib/types'
import { useStore, type RootState } from '@/store'
import type { Capability } from '@/lib/capability'
import { useIsAdmin } from '@/store/hooks'

export function canConnectGitHub(info: ServerInfo | null) {
  return isAdminRole(info?.member.role) || (info?.member.role === 'collaborator' && info.features?.includes('github-personal-oauth') === true)
}

export function supportsGitHubOAuth(caps: Capability) {
  return caps.hasMethod('github.oauth.start') && caps.hasMethod('github.oauth.status') && caps.hasMethod('github.oauth.cancel')
}

export function linkedGitHubSetup({ githubSetup: setup, info, connectionEpoch, linkStatus }: RootState) {
  return setup && setup.epoch === connectionEpoch && setup.member === info?.member.id && !info.member.pending &&
    setup.server === linkStatus?.server_id && setup.edge === linkStatus.edge_url && info.features?.includes('github-personal-oauth') &&
    canConnectGitHub(info) ? setup : null
}

const verificationURL = 'https://github.com/login/device'
const pending = (state?: GitHubOAuthResult['state']) => state === 'starting' || state === 'pending' || state === 'finishing'

/** `quiet` draws Connect GitHub as a secondary button, where connecting is not the page's main action. */
export function GitHubConnection({ client = api, onConnected, onDisconnected, quiet, afterSignIn = false }: {
  afterSignIn?: boolean
  client?: Api
  onConnected?: (login: string) => void
  onDisconnected?: () => void
  quiet?: boolean
}) {
  const admin = useIsAdmin()
  const onboarding = useStore((s) => s.route.name === 'onboarding')
  const allowed = useStore((s) => canConnectGitHub(s.info))
  const gatewayLink = useStore((s) => s.capabilities?.gateway === 'local' ? s.linkStatus?.link_key : undefined)
  const setup = useStore((s) => afterSignIn ? s.githubSetup : null)
  const [result, setResult] = useState<GitHubOAuthResult | null>(null)
  const [busy, setBusy] = useState(false)
  const [error, setError] = useState<string | null>(null)
  const [copied, setCopied] = useState(false)
  const callbacks = useRef({ onConnected, onDisconnected })
  const command = useRef<(action: 'start' | 'cancel' | 'status') => void>(() => {})
  const copyGeneration = useRef(0)
  useLayoutEffect(() => { callbacks.current = { onConnected, onDisconnected } })

  useLayoutEffect(() => {
    let version = 0
    let timer: ReturnType<typeof setTimeout> | undefined
    let current: GitHubOAuthResult | null = null
    let active: 'action' | 'poll' | null = null
    let announced: string | null | undefined
    const stop = () => { version += 1; copyGeneration.current += 1; clearTimeout(timer); active = null }
    const request = async (action: 'start' | 'cancel' | 'status' | 'initial', polling = false): Promise<void> => {
      // An action takes over from a poll in flight, whose answer is then dropped.
      if (active === 'action' || (active && polling)) return
      clearTimeout(timer)
      const attempt = ++version
      active = polling ? 'poll' : 'action'
      // A poll disables nothing: the buttons would blink with every one.
      if (!polling) { setBusy(true); setError(null) }
      try {
        const skipping = afterSignIn && action === 'cancel' ? linkedGitHubSetup(useStore.getState()) : null
        const next = action === 'start' ? await client.githubOAuthStart(gatewayLink)
          : action === 'cancel' && current?.session_id ? await client.githubOAuthCancel(current.session_id, gatewayLink)
            : await client.githubOAuthStatus(pending(current?.state) ? current?.session_id : undefined, gatewayLink)
        // Opening the picker unmounts this card, but does not revoke a skip
        // for the same link. Never dismiss a replacement member's setup.
        if (skipping && next.state === 'cancelled' && linkedGitHubSetup(useStore.getState()) === skipping) {
          useStore.setState({ githubSetup: null })
          return
        }
        if (attempt !== version) return
        if (afterSignIn && action === 'initial') {
          const githubSetup = linkedGitHubSetup(useStore.getState())
          if (githubSetup && !githubSetup.checked) {
            useStore.setState({ githubSetup: { ...githubSetup, checked: true } })
            if (next.state === 'disconnected' && !next.error) {
              active = null
              return request('start')
            }
          }
        }
        if (current?.user_code !== next.user_code || !pending(next.state)) {
          copyGeneration.current += 1
          setCopied(false)
        }
        current = next
        setResult(next)
        setError(next.error ?? null)
        const login = next.state === 'connected' ? next.login ?? next.connection?.login ?? '' : null
        if (announced !== login) {
          announced = login
          if (login !== null) callbacks.current.onConnected?.(login)
          else callbacks.current.onDisconnected?.()
        }
        if (attempt !== version) return
        if (pending(next.state)) timer = setTimeout(() => { void request('status', true) }, 2000)
      } catch (cause) {
        if (attempt !== version) return
        if (afterSignIn && action === 'initial') {
          const githubSetup = linkedGitHubSetup(useStore.getState())
          if (githubSetup && !githubSetup.checked) useStore.setState({ githubSetup: { ...githubSetup, checked: true } })
        }
        setError(message(cause))
      } finally {
        if (attempt === version) { active = null; setBusy(false) }
      }
    }
    const reset = () => {
      stop()
      current = null
      announced = undefined
      setResult(null)
      setError(null)
      setCopied(false)
      setBusy(false)
      if (canConnectGitHub(useStore.getState().info)) void request('initial')
    }
    command.current = (action) => { if (canConnectGitHub(useStore.getState().info)) void request(action) }
    const unsubscribe = useStore.subscribe((state, previous) => {
      if (state.identityKey !== previous.identityKey || state.connectionEpoch !== previous.connectionEpoch || state.info?.member.id !== previous.info?.member.id || state.info?.member.role !== previous.info?.member.role) reset()
    })
    reset()
    return () => { stop(); unsubscribe(); command.current = () => {} }
  }, [client, allowed, afterSignIn, gatewayLink])

  if (!allowed) return null
  const waiting = pending(result?.state)
  const actions = (
    <div className="flex flex-wrap gap-2">
      {waiting ? result?.state !== 'finishing' && <Button type="button" size="sm" className="max-sm:min-h-11" variant="secondary" disabled={busy || !result?.session_id} onClick={() => command.current('cancel')}>{setup ? 'Continue without GitHub' : 'Cancel connection'}</Button>
        : result?.state !== 'connected' && <Button type="button" size="sm" variant={quiet ? 'secondary' : 'primary'} disabled={busy} onClick={() => command.current('start')}><GitHub aria-hidden />Connect GitHub</Button>}
      {(error || result?.state === 'connected') && <Button type="button" size="sm" variant={onboarding ? 'secondary' : 'ghost'} disabled={busy} onClick={() => command.current('status')}>Check connection</Button>}
    </div>
  )
  return <section aria-label="GitHub connection" className="flex flex-col gap-2 text-ui">
    {setup && result?.state !== 'connected' && <h3 className="flex items-center gap-2 text-title text-text">GitHub access <Badge>Optional</Badge></h3>}
    {setup && result?.state !== 'connected' ? <p className="text-ui-sm text-muted">
      You signed in to Cloudfield{setup.login ? ` as @${setup.login}` : ''}. Approve GitHub CLI to let {admin ? 'Cloudfield list private repositories and ' : ''}your sessions push branches, open pull requests and register signing keys.
    </p> : result?.state !== 'connected' && !waiting && <p className="text-ui-sm text-muted">Connect GitHub to {admin && 'choose repositories and '}let your sessions publish changes.</p>}
    <div className={setup && waiting && result?.user_code ? 'sr-only' : 'flex min-w-0 flex-wrap items-center justify-between gap-2'}>
      <p role="status" className="flex min-w-0 items-center gap-1.5 wrap-anywhere">{result?.state === 'connected' && <CircleCheck aria-hidden className="size-4 shrink-0 text-state-done" />}{result?.state === 'starting' && <Spinner />}{result?.state === 'connected' ? `Connected as ${result.login ?? result.connection?.login ?? 'GitHub member'}`
      : result?.state === 'finishing' ? 'Finishing GitHub setup…'
        : result?.state === 'starting' ? 'Preparing your Environment…'
        : waiting ? 'Waiting for GitHub authorization…'
          : result?.state === 'cancelled' ? 'GitHub connection cancelled.'
            : result?.state === 'expired' ? 'GitHub authorization expired. Connect again to get a new code.'
              : result?.state === 'failed' ? 'GitHub connection failed.'
                : busy ? 'Checking GitHub connection…' : 'GitHub is not connected.'}</p>
      {!waiting && actions}
    </div>
    {result?.state === 'starting' && <p className="text-ui-sm text-muted">Your Environment is your own sandbox on the server. The first start can take several minutes. Then a one-time GitHub code appears here.</p>}
    {waiting && result?.user_code && <div className="space-y-2">
      {!setup && <p className="text-ui-sm text-muted">Authorize GitHub CLI on GitHub; Cloudfield uses it to connect this server.</p>}
      <div className="flex flex-wrap items-center gap-2">
        <span><span className="sr-only">One-time code: </span><strong className="select-all font-code text-title tracking-wider">{result.user_code}</strong></span>
        <Button type="button" size="sm" className="max-sm:min-h-11" onClick={() => {
          const version = copyGeneration.current
          window.open(verificationURL, '_blank', 'noopener,noreferrer')
          void navigator.clipboard?.writeText(result.user_code!).then(() => {
            if (version === copyGeneration.current) setCopied(true)
          }).catch((cause: unknown) => {
            if (version === copyGeneration.current) setError(`${message(cause)}. Select and copy the code above, then use Open GitHub.`)
          })
          if (!navigator.clipboard) setError('Clipboard unavailable. Select and copy the code above, then use Open GitHub.')
        }}>{copied ? 'Code copied, open GitHub' : 'Copy code and open GitHub'}</Button>
        {setup && actions}
      </div>
      <p className="text-ui-sm text-muted">Enter the code on GitHub. Setup finishes automatically. If no tab opened, <a href={verificationURL} target="_blank" rel="noopener noreferrer" className="inline-flex min-h-6 items-center text-accent underline max-sm:min-h-11 coarse:min-h-11">Open GitHub</a>.</p>
    </div>}
    {waiting && setup && result?.state !== 'finishing' && <p className="text-ui-sm text-muted">Skipping won’t revoke access you already approved on GitHub.</p>}
    {error && <p role="alert" className="whitespace-pre-wrap break-words text-ui-sm text-state-failed">{error}</p>}
    {waiting && !(setup && result?.user_code) && actions}
  </section>
}
