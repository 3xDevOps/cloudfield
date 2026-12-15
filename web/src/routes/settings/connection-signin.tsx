import { useEffect, useRef, useState } from 'react'
import { Button, buttonVariants } from '@/components/ui/button'
import { ConnectionFailure } from './connection-failure'
import { Callout } from '@/components/ui/callout'
import { Input } from '@/components/ui/input'
import { type Connection, type ConnectionPage, ConnectionError, connectionMessage, personal } from '@/lib/connection'
import { DestinationSummary } from './connection-editor'

type Attempt = { handle: string; state: string; authorization_url: string; expires_at: string }
type Callback = { pending?: boolean; state?: string; code?: string; iss?: string; error?: string }

export function ConnectionSignIn({ page, row, done, removalOnly, pending }: {
  page: ConnectionPage; row: Connection; done: (notice?: ConnectionError) => void; removalOnly: boolean; pending: boolean
}) {
  const [open, setOpen] = useState<'in' | 'out'>()
  const [busy, setBusy] = useState(false)
  const [error, setError] = useState<ConnectionError>()
  const [url, setURL] = useState('')
  const [expired, setExpired] = useState(false)
  const field = useRef<HTMLInputElement>(null)
  const submitted = useRef(false)
  const stop = useRef<(() => void) | undefined>(undefined)
  useEffect(() => {
    const leave = () => {
      if (field.current) field.current.value = ''
      if (submitted.current) return
      stop.current?.()
      setURL('')
      setOpen(undefined)
      setBusy(false)
    }
    window.addEventListener('pagehide', leave)
    return () => {
      window.removeEventListener('pagehide', leave)
      stop.current?.()
    }
  }, [])

  const out = row.signed_in || removalOnly || open === 'out'
  const action = out ? 'Sign out' : row.epoch || expired ? 'Sign in again' : row.auth_kind === 'none' ? 'Connect' : 'Sign in'
  const params = personal(row)
  const immediate = out || row.auth_kind !== 'oauth'

  async function submit() {
    let listener = ''
    let handle = ''
    let stopped = false
    let polling = false
    let timer: ReturnType<typeof setTimeout>
    let expiry: ReturnType<typeof setTimeout>
    let callback: Callback | undefined

    const dispose = (cancel = true) => {
      stopped = true
      if (stop.current === dispose) stop.current = undefined
      clearTimeout(timer)
      clearTimeout(expiry)
      window.removeEventListener('focus', poll)
      document.removeEventListener('visibilitychange', poll)
      if (listener) {
        void page.call('signin.collect', { handle: listener, cancel: true }, { local: true, keepalive: true }).catch(() => {})
        listener = ''
      }
      if (cancel && handle) void page.call('signin.cancel', { ...params, handle }, { keepalive: true }).catch(() => {})
    }
    const finish = (error?: unknown) => {
      if (stopped) return
      submitted.current = false
      dispose(Boolean(error))
      setBusy(false)
      setURL('')
      if (error) {
        const action = error instanceof ConnectionError ? error.action : undefined
        const again = action === 'sign_in' || action === 'Sign in again'
        if (handle || again || action === 'View details' || action === 'review_changes') {
          setExpired(again || Boolean(handle))
          setOpen(undefined)
          done(connectionMessage(error))
        } else {
          setError(connectionMessage(error))
        }
      } else {
        setOpen(undefined)
        done()
      }
    }
    async function poll() {
      if (stopped || polling) return
      polling = true
      clearTimeout(timer)
      try {
        if (listener && !callback) {
          const value = await page.call<Callback>('signin.collect', { handle: listener }, { local: true })
          if (!value.pending) callback = { state: value.state, code: value.code, iss: value.iss, error: value.error }
        }
        if (!stopped && (!listener || callback)) {
          const result = await page.call<{ pending?: boolean }>('signin.finish', { ...params, ...callback, handle })
          if (!result.pending) finish()
        }
      } catch (err) {
        finish(err)
      } finally {
        polling = false
        if (!stopped) timer = setTimeout(poll, 1500)
      }
    }

    setBusy(true)
    setError(undefined)
    if (immediate) submitted.current = true
    else stop.current = dispose
    try {
      if (out) {
        await page.call('signout', params)
      } else if (row.auth_kind === 'bearer') {
        const token = field.current!.value.trim()
        if (!token) throw new ConnectionError('Enter a bearer token.')
        field.current!.value = ''
        await page.call('signin.token', { ...params, token })
      } else if (row.auth_kind === 'none') {
        await page.call('signin.start', params)
      } else {
        let port: number | undefined
        if (page.local) {
          const bound = await page.call<{ port: number; handle: string }>('signin.listen', {}, { local: true })
          listener = bound.handle
          port = bound.port
          if (stopped) return dispose()
        }
        const attempt = await page.call<Attempt>('signin.start', { ...params, port })
        handle = attempt.handle
        if (stopped) return dispose()
        const until = Date.parse(attempt.expires_at) - Date.now()
        if (!(until > 0)) throw new ConnectionError('Sign-in expired.')
        expiry = setTimeout(() => finish(new ConnectionError('Sign-in expired.')), until)
        if (listener) await page.call('signin.collect', { handle: listener, state: attempt.state }, { local: true })
        if (stopped) return
        const url = new URL(attempt.authorization_url)
        if (url.protocol !== 'https:' || url.username || url.password) throw new ConnectionError('Check the authorization URL.')
        setURL(url.href)
        window.addEventListener('focus', poll)
        document.addEventListener('visibilitychange', poll)
        timer = setTimeout(poll, 1500)
        window.open(url.href, '_blank', 'noopener,noreferrer')
        return
      }
      finish()
    } catch (err) {
      finish(err)
    }
  }

  if (!open) return <>
    <Button size="sm" variant={out ? 'ghost' : 'secondary'} disabled={pending} onClick={() => { setError(undefined); setOpen('in') }}>{action}</Button>
    {!out && row.epoch && <Button variant="ghost" size="sm" disabled={pending} onClick={() => { setError(undefined); setOpen('out') }}>Sign out</Button>}
    {error && <Callout role="alert" tone="failed"><ConnectionFailure error={error} /></Callout>}
  </>
  return (
    <div className="flex min-w-0 basis-full flex-col gap-2 text-ui">
      {out ? <p>Sign out of {row.label}? This removes your saved sign-in from Cloudfield.</p> : <>
        {row.destination && <DestinationSummary destination={row.destination} />}
        <p>Your Assistant uses your sign-in to send requests to this server.</p>
        {row.auth_kind === 'bearer' && <label>Bearer token<Input ref={field} disabled={busy} type="password" autoComplete="off" /></label>}
      </>}
      <div className="flex flex-wrap gap-2">
        {url ? <a href={url} target="_blank" rel="noreferrer" className={buttonVariants({ size: 'sm' })}>Continue in browser</a> :
          <Button size="sm" disabled={busy} onClick={submit}>{out ? 'Sign out' : row.auth_kind === 'oauth' ? 'Continue in browser' : 'Connect'}</Button>}
        {busy && immediate ? <span role="status">{out ? 'Signing out…' : 'Connecting…'}</span> : <Button size="sm" variant="ghost" onClick={() => {
          stop.current?.()
          setBusy(false)
          setOpen(undefined)
          setURL('')
          setError(undefined)
          if (busy) done()
        }}>Cancel</Button>}
      </div>
      {error && <Callout role="alert" tone="failed"><ConnectionFailure error={error} /></Callout>}
    </div>
  )
}
