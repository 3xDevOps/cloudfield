import { useEffect, useRef, useState } from 'react'
import { Button } from '@/components/ui/button'
import { ConnectionFailure } from './connection-failure'
import { Callout } from '@/components/ui/callout'
import { Input } from '@/components/ui/input'
import { type Catalog, type Connection, type ConnectionPage, type Destination, connectionMessage, ConnectionError } from '@/lib/connection'
import { cn, field, focusRing } from '@/lib/utils'

export function DestinationSummary({ destination: d }: { destination: Destination }) {
  return (
    <dl className="grid min-w-0 gap-x-3 gap-y-1 text-ui-sm [overflow-wrap:anywhere] sm:grid-cols-[auto_minmax(0,1fr)] [&_dt]:text-muted">
      <dt>Server</dt><dd>{d.endpoint}</dd>
      <dt>Issuer</dt><dd>{d.issuer}</dd>
      <dt>Authorization</dt><dd>{d.authorization_endpoint}</dd>
      <dt>Token endpoint</dt><dd>{d.token_endpoint}</dd>
      {d.registration_endpoint && <><dt>Registration</dt><dd>{d.registration_endpoint}</dd></>}
      <dt>Callback</dt><dd>{d.callback}{d.callback?.startsWith('http://127.0.0.1/') && ' (allow any loopback port)'}</dd>
      <dt>Permissions requested</dt><dd>{d.scopes?.join(' ') || 'None'}</dd>
    </dl>
  )
}

export function ConnectionEditor({ page, row, images, imageError, done, cancel, enable }: {
  page: ConnectionPage; row?: Connection; images: string[]; imageError?: Catalog['image_error']; enable?: boolean; done: () => void; cancel: () => void
}) {
  const [label, setLabel] = useState(row?.label ?? '')
  const [endpoint, setEndpoint] = useState(row?.endpoint ?? '')
  const [image, setImage] = useState(row?.image_id ?? '')
  const [method, setMethod] = useState(row?.transport === 'stdio' ? 'stdio' : row?.auth_kind === 'oauth' ? row.oauth_mode || 'dynamic' : row?.auth_kind || 'dynamic')
  const [preview, setPreview] = useState<Destination>()
  const [clientID, setClientID] = useState(row?.client_id ?? '')
  const [authMethod, setAuthMethod] = useState(row?.auth_method || (row?.has_client_secret ? 'client_secret_basic' : 'none'))
  const [scopeText, setScopeText] = useState(row?.destination?.scopes?.join(' ') ?? '')
  const [hasSecret, setHasSecret] = useState(false)
  const [confirm, setConfirm] = useState(false)
  const [busy, setBusy] = useState(false)
  const [error, setError] = useState<ConnectionError>()
  const [changed, setChanged] = useState(false)
  const secret = useRef<HTMLInputElement>(null)
  const oauth = method === 'dynamic' || method === 'registered'
  const stdio = method === 'stdio'
  const review = oauth && !preview
  const registered = method === 'registered'
  const confidential = registered && authMethod !== 'none'
  const oauthParams = {
    endpoint, oauth_mode: method, scopes: scopeText.trim() ? scopeText.trim().split(/\s+/) : [],
    ...(registered && { client_id: clientID.trim(), auth_method: authMethod }),
  }
  const invalidate = () => {
    setPreview(undefined)
    setConfirm(false)
    setHasSecret(false)
    if (secret.current) secret.current.value = ''
  }
  useEffect(() => {
    window.addEventListener('pagehide', invalidate)
    return () => window.removeEventListener('pagehide', invalidate)
  }, [])

  async function save() {
    setBusy(true)
    setError(undefined)
    try {
      if (review) {
        setPreview(await page.call<Destination>('preview', oauthParams))
        return
      }
      if (row && !confirm) {
        setConfirm(true)
        return
      }
      const value = secret.current?.value
      if (secret.current) secret.current.value = ''
      await page.call(row ? 'update' : 'add', {
        id: row?.id, generation: row?.generation, label: label.trim(), transport: stdio ? 'stdio' : 'http',
        ...(enable && { disabled: false }),
        ...(stdio ? { image_id: image, auth_kind: 'none' } : { endpoint, auth_kind: oauth ? 'oauth' : method }),
        ...(oauth && { ...oauthParams, digest: preview?.digest }),
        ...(confidential && { client_secret: value }),
      })
      done()
    } catch (err) {
      invalidate()
      setChanged(err instanceof ConnectionError && err.action === 'review_changes')
      setError(connectionMessage(err))
    } finally {
      setBusy(false)
    }
  }
  return (
    <div className="flex min-w-0 flex-col gap-3 rounded-control bg-raised p-3 text-ui">
      <fieldset disabled={busy || changed} onChangeCapture={invalidate} className="grid min-w-0 gap-4 [&_label]:grid [&_label]:min-w-0 [&_label]:gap-1.5">
        <label>Name<Input value={label} onChange={(e) => setLabel(e.target.value)} /></label>
        <label>Sign-in method
          <select className={cn(field, focusRing)} value={method} onChange={(e) => setMethod(e.target.value)}>
            <option value="dynamic">OAuth</option>
            <option value="registered">Registered client</option>
            <option value="bearer">Bearer token</option>
            <option value="none">No sign-in</option>
            <option value="stdio">Local image</option>
          </select>
        </label>
        {stdio ? <>
          {imageError && <Callout role="alert" tone="failed"><ConnectionFailure error={new ConnectionError(`Request failed. ${imageError.message}`, imageError.code)} /></Callout>}
          <label>Image ID
            <select className={cn(field, focusRing)} value={image} onChange={(e) => setImage(e.target.value)}>
              <option value="">Choose an approved image</option>
              {images.map((id) => <option key={id}>{id}</option>)}
            </select>
          </label>
          {image && <code className="break-all">{image}</code>}
          <p className="text-ui-sm text-muted">Each operation starts a fresh container with a read-only filesystem, no network and no saved sign-ins.</p>
        </> : <label>Server URL<Input value={endpoint} type="url" onChange={(e) => setEndpoint(e.target.value)} /></label>}
        {registered && <>
          <label>Client ID<Input value={clientID} onChange={(e) => setClientID(e.target.value)} /></label>
          <label>Send client secret
            <select className={cn(field, focusRing)} value={authMethod} onChange={(e) => setAuthMethod(e.target.value)}>
              <option value="none">No client secret</option>
              <option value="client_secret_basic">HTTP Basic</option>
              <option value="client_secret_post">Request body</option>
            </select>
          </label>
        </>}
        {oauth && <>
          <label>Scopes<Input value={scopeText} onChange={(e) => setScopeText(e.target.value)} /></label>
          <p className="text-ui-sm text-muted">Separate scopes with spaces.</p>
        </>}
      </fieldset>
      {preview && <DestinationSummary destination={preview} />}
      {confidential && preview && <>
        <label>Client secret<Input disabled={busy || confirm} ref={secret} type="password" autoComplete="off" onChange={(e) => setHasSecret(!!e.target.value)} /></label>
        {row?.has_client_secret && <p>Enter the client secret again to save this configuration.</p>}
      </>}
      {confirm && <Callout tone="neutral">Saving this configuration clears members’ sign-ins and tool reviews.</Callout>}
      {error && <Callout role="alert" tone="failed"><ConnectionFailure error={error} /></Callout>}
      <div className="flex flex-wrap gap-2">
        {changed ? <Button size="sm" onClick={done}>Review changes</Button> :
          <Button size="sm" disabled={busy || !label.trim() || (stdio ? !images.includes(image) : !endpoint.trim()) || (registered && !clientID.trim()) || (confidential && !review && !hasSecret)} onClick={save}>
            {review ? 'Review destination' : row && !confirm ? 'Review changes' : enable ? 'Save and enable' : 'Save'}
          </Button>}
        <Button size="sm" variant="ghost" disabled={busy} onClick={cancel}>Cancel</Button>
      </div>
    </div>
  )
}
