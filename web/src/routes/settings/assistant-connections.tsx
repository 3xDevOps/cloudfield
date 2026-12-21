import { type RefObject, useEffect, useRef, useState } from 'react'
import { Badge } from '@/components/ui/badge'
import { Button } from '@/components/ui/button'
import { ConnectionFailure } from './connection-failure'
import { Callout } from '@/components/ui/callout'
import { well } from '@/components/ui/code'
import type { Api } from '@/lib/api'
import {
  type Catalog, type ConnectionTarget, type Connection, type ConnectionPage, type ConnectionRequest, type Tool,
  ConnectionError, connectionMessage, openConnections,
} from '@/lib/connection'
import { insecurePage, useGatewayBinding } from '@/lib/gateway-binding'
import { cn, field, focusRing } from '@/lib/utils'
import { useStore } from '@/store'
import { ConnectionEditor } from './connection-editor'
import { ConnectionSignIn } from './connection-signin'
import { SettingRow, SettingsSection, TryAgain } from './layout'

type Props = {
  client: Api
  request: ConnectionRequest
  enabled: boolean
  participating: boolean
  removalOnly?: boolean
  onEmpty?: () => void
  entry?: string
}

export function AssistantConnections(props: Props) {
  const viewer = useStore((s) => s.identityKey)
  const gateway = useStore((s) => s.capabilities?.gateway)
  if (!viewer || !gateway || (!props.removalOnly && (!props.enabled || !props.participating))) return null
  if (insecurePage()) return <Callout tone="failed">Open Connections in the app or over HTTPS.</Callout>
  return <BoundConnections key={JSON.stringify([viewer, gateway, props.removalOnly, props.entry])} {...props} viewer={viewer} />
}

function BoundConnections({ viewer, client, request, removalOnly = false, onEmpty, entry }: Props & { viewer: string }) {
  const { ready, error, params: { gateway_link } } = useGatewayBinding(client)
  const [page, setPage] = useState<ConnectionPage>()
  const [retry, setRetry] = useState(0)
  useEffect(() => {
    if (!ready) return
    const opened = openConnections(request, { gateway_link }, () => useStore.getState().identityKey === viewer)
    setPage(opened)
    return opened.close
  }, [ready, request, viewer, gateway_link, retry])
  if (error) return <Callout role="alert" tone="failed">{error}</Callout>
  if (!page) return null
  return <Connections key={retry} page={page} removalOnly={removalOnly} onEmpty={onEmpty} entry={entry} reopen={() => { setPage(undefined); setRetry(retry + 1) }} />
}

function Connections({ page, removalOnly, onEmpty, entry, reopen }: {
  page: ConnectionPage; removalOnly: boolean; onEmpty?: () => void; entry?: string; reopen: () => void
}) {
  const [catalog, setCatalog] = useState<Catalog>()
  const [saved, setSaved] = useState<{ target: ConnectionTarget; generation: number }>()
  const [error, setError] = useState<ConnectionError>()
  const [adding, setAdding] = useState(false)
  const [pending, setPending] = useState<Set<string> | null>(() => new Set())
  const [notice, setNotice] = useState<{ id: string; message: ConnectionError }>()
  const localReads = useRef(Promise.resolve())
  const [alternatives, setAlternatives] = useState<string>()
  const list = useRef<HTMLDivElement>(null)
  useEffect(() => {
    if (!pending) return
    let live = true
    async function read() {
      let cursor: string | undefined
      const rows: Connection[] = []
      do {
        const result = await page.catalog({ cursor, removal_only: removalOnly, entry })
        if (!live) return
        rows.push(...(result.connections ?? []))
        cursor = result.next_cursor
        if (!cursor) {
          setCatalog({ ...result, connections: rows })
          setPending(null)
          if (removalOnly && !rows.some((row) => row.epoch)) onEmpty?.()
        }
      } while (cursor)
    }
    void read().catch((err) => { if (live) setError(connectionMessage(err)) })
    return () => { live = false }
  }, [page, pending, removalOnly, onEmpty, entry])
  const refresh = (id = '', message?: ConnectionError) => {
    setAdding(false)
    setNotice(message ? { id, message } : undefined)
    setPending((ids) => new Set(ids).add(id))
  }
  const stillCurrent = saved && catalog?.admin && catalog.connections.some((row) =>
    row.id === saved.target.connection_id && row.generation === saved.generation && !row.disabled)
  const target = catalog?.target ?? (stillCurrent ? saved.target : undefined)
  const rows = catalog?.connections.filter((row) => !removalOnly || row.epoch)
  if (removalOnly && !error && !rows?.length) return null
  return (
    <SettingsSection id={removalOnly ? 'saved-connection-signins' : 'assistant-connections'} title={removalOnly ? 'Saved sign-ins' : 'Tools for your Assistant'}>
      {error ? <Callout role="alert" tone="failed" actions={<TryAgain onClick={reopen} />}><ConnectionFailure error={error} /></Callout> :
        !catalog ? <SettingRow label="Loading…" /> : <>
          {!removalOnly && <SettingRow
            label="Your connections"
            help="Each server receives requests under your own sign-in."
            control={catalog.admin && !adding && <Button variant="secondary" size="sm" onClick={() => setAdding(true)}>Add connection</Button>}
          >
            {adding && catalog.admin && <ConnectionEditor page={page} images={catalog.images ?? []} imageError={catalog.image_error} done={() => refresh()} cancel={() => setAdding(false)} />}
            {!rows?.length && <p className="text-ui-sm text-muted">A super admin can add a connection for this server.</p>}
            {entry && catalog && !rows?.some((row) => row.id === target?.connection_id) && <Callout tone="neutral">This connection is unavailable.</Callout>}
            {alternatives && <div ref={list} className="flex flex-wrap gap-2">
              {!rows?.some((row) => !row.disabled && !row.configuration_required && row.id !== alternatives) && <p>No other connection is enabled.</p>}
              {rows?.filter((row) => !row.disabled && !row.configuration_required && row.id !== alternatives).map((row) =>
                <Button key={row.id} size="sm" variant="secondary" onClick={() => document.getElementById('connection-' + row.id)?.scrollIntoView({ block: 'start' })}>Open {row.label}</Button>)}
            </div>}
          </SettingRow>}
          {rows?.map((row) => <ConnectionRow key={JSON.stringify([row.id, row.generation, row.epoch, catalog.admin])} page={page}
            row={row} admin={!removalOnly && catalog.admin} images={catalog.images ?? []} imageError={catalog.image_error} removalOnly={removalOnly}
            target={!removalOnly && target?.connection_id === row.id ? target : undefined}
            reviewed={() => { if (target) setSaved({ target: { ...target, settled: true }, generation: row.generation }) }}
            refresh={(message) => refresh(row.id, message)} pending={pending?.has(row.id) ?? false} notice={notice?.id === row.id ? notice.message : undefined}
            localReads={row.transport === 'stdio' ? localReads : undefined} choose={() => {
              setAlternatives(row.id)
              requestAnimationFrame(() => list.current?.scrollIntoView?.({ block: 'center' }))
            }} />)}
        </>}
    </SettingsSection>
  )
}

function ConnectionRow({ page, row, admin, images, imageError, removalOnly, target, reviewed, refresh, pending, notice, localReads, choose }: {
  page: ConnectionPage; row: Connection; admin: boolean; images: string[]; imageError?: Catalog['image_error']; removalOnly: boolean; target?: ConnectionTarget
  reviewed: () => void; refresh: (message?: ConnectionError) => void; pending: boolean; notice?: ConnectionError; localReads?: RefObject<Promise<void>>; choose: () => void
}) {
  const [expanded, setExpanded] = useState(target?.action === 'review')
  const [tools, setTools] = useState<Tool[]>()
  const [edit, setEdit] = useState<'edit' | 'enable'>()
  const [disable, setDisable] = useState(false)
  const [error, setError] = useState<ConnectionError>()
  const [busy, setBusy] = useState(false)
  const [resolved, setResolved] = useState(target?.settled)
  const id = 'connection-' + row.id
  const available = !removalOnly && !row.disabled && !row.configuration_required
  const detail = available && (row.signed_in || (admin && row.requests > 0))
  useEffect(() => {
    if (target) document.getElementById(id)?.scrollIntoView?.({ block: 'start' })
  }, [id, target, resolved])
  useEffect(() => {
    if (!expanded || !detail || pending || busy || error) return
    let live = true
    setTools(undefined)
    async function read() {
      let cursor: string | undefined
      const all: Tool[] = []
      do {
        const result = await page.call<{ tools?: Tool[]; next_cursor?: string }>('catalog', { id: row.id, cursor })
        if (!live) return
        all.push(...(result.tools ?? []))
        cursor = result.next_cursor
      } while (cursor)
      setTools(all)
    }
    // A member can run one local container at a time. Skip queued reads on collapse or navigation.
    const result = localReads ? localReads.current.then(() => live ? read() : undefined) : read()
    const settled = result.catch((err) => {
      if (!live) return
      setError(connectionMessage(err))
      if (err instanceof ConnectionError && err.action === 'sign_in') {
        setExpanded(false)
        refresh()
      }
    })
    if (localReads) localReads.current = settled
    return () => { live = false }
  }, [expanded, detail, page, row.id, row.list_revision, pending, localReads, busy, error])

  async function change(verb: 'refresh' | 'update') {
    setError(undefined)
    setBusy(true)
    try {
      const send = () => page.call(verb, { id: row.id, generation: row.generation, ...(verb === 'update' ? { disabled: !row.disabled } : { epoch: row.epoch }) })
      if (verb === 'refresh' && localReads) {
        const work = localReads.current.then(send)
        localReads.current = work.then(() => {}, () => {})
        await work
      } else {
        await send()
      }
      setDisable(false)
      setExpanded(verb === 'refresh')
      refresh()
    } catch (err) {
      setError(connectionMessage(err))
      setDisable(false)
      refresh()
    } finally {
      setBusy(false)
    }
  }

  const signIn = (row.epoch || available) && <ConnectionSignIn page={page} row={row} removalOnly={!available} pending={pending} done={refresh} />
  const canSignIn = available && !row.signed_in
  return (
    <SettingRow id={id} label={<span className="flex min-w-0 flex-wrap items-center gap-2">
      <span className="[overflow-wrap:anywhere]">{row.label}</span>
      {!removalOnly && <Badge tone={row.signed_in && !row.disabled ? 'done' : 'neutral'}>
        {row.disabled ? 'Disabled' : row.signed_in ? 'Signed in' : 'Signed out'}
      </Badge>}
    </span>}
      help={!removalOnly && <span className="[overflow-wrap:anywhere]">{row.endpoint ?? row.image_id}</span>}>
      <div className="flex min-w-0 flex-wrap items-center gap-2 [overflow-wrap:anywhere]">
        {canSignIn && signIn}
        {detail && <div className="flex min-w-0 flex-wrap items-center gap-2">
          <Button variant="secondary" size="sm" disabled={busy || pending} aria-expanded={expanded} onClick={() => setExpanded(!expanded)}>
            {admin ? 'Review tools' : 'Tools'}</Button>
          {row.signed_in && <Button variant="secondary" size="sm" disabled={busy || pending || (expanded && !tools && !error)} onClick={() => change('refresh')}>Refresh tools</Button>}
        </div>}
        <div className="flex min-w-0 flex-wrap items-center gap-1 empty:hidden">
          {admin && <Button variant="ghost" size="sm" disabled={busy || !!edit || disable} onClick={() => setEdit('edit')}>Edit</Button>}
          {!canSignIn && signIn}
          {admin && <Button variant="ghost" size="sm" disabled={busy || !!edit} onClick={() => row.disabled ? row.has_client_secret || row.configuration_required ? setEdit('enable') : change('update') : setDisable(true)}>{row.disabled ? 'Enable' : 'Disable'}</Button>}
        </div>
        {target && (resolved || (target.action === 'sign_in' && available && row.signed_in)) &&
          <Button size="sm" onClick={() => useStore.getState().setAssistantOpen(true)}>Try again</Button>}
        {target?.action === 'alternative' && <p className="text-ui-sm">No super admin is available to review this tool.</p>}
        {target && (target.action === 'alternative' || !available) && <Button variant="secondary" size="sm" onClick={choose}>Choose another connection</Button>}
      </div>
      {notice && <Callout role="alert" tone="failed"><ConnectionFailure error={notice} /></Callout>}
      {!removalOnly && row.configuration_required && <Callout tone="neutral">{admin ? 'Choose Edit to set up OAuth again.' : 'Ask a super admin to set up OAuth again.'}</Callout>}
      {disable && <Callout tone="neutral" actions={<>
        <Button size="sm" variant="danger" disabled={busy} onClick={() => change('update')}>Disable connection</Button>
        <Button size="sm" variant="ghost" disabled={busy} onClick={() => setDisable(false)}>Cancel</Button>
      </>}>Disable {row.label} for everyone? Members will need to sign in again and tools will need review.</Callout>}
      {edit && <ConnectionEditor page={page} row={row} images={images} imageError={imageError} enable={edit === 'enable'} cancel={() => setEdit(undefined)} done={() => { setEdit(undefined); refresh() }} />}
      {detail && <p className="text-ui-sm text-muted">{row.reviewed} reviewed / {row.awaiting_review} awaiting review{admin && row.requests > 0 && ` / ${row.requests} shared`}</p>}
      {error && <Callout role="alert" tone="failed" actions={<Button variant="secondary" size="sm" onClick={() => { setError(undefined); refresh() }}>Review changes</Button>}><ConnectionFailure error={error} /></Callout>}
      {expanded && detail && !error && (pending || tools === undefined ? <p>Loading…</p> : tools.length === 0 ? <p>Refresh tools to check this connection.</p> :
        tools.map((tool) => <ToolDecision key={JSON.stringify([tool.pin, tool.tool_revision, tool.review_revision, tool.request_id])} tool={tool} admin={admin}
          focused={Boolean(target && (target.request_id ? target.request_id === tool.request_id : target.tool === tool.name && (!target.pin || target.pin === tool.pin)))}
          page={page} row={row} choose={choose} refresh={refresh} conflict={setError} resolved={() => { setResolved(true); reviewed() }} />))}
    </SettingRow>
  )
}

function ToolDecision({ tool, admin, page, row, focused, choose, refresh, conflict, resolved }: {
  tool: Tool; admin: boolean; page: ConnectionPage; row: Connection; focused: boolean
  choose: () => void; refresh: () => void; conflict: (message: ConnectionError) => void; resolved: () => void
}) {
  const [classification, setClassification] = useState<string>(tool.class)
  const [consent, setConsent] = useState(false)
  const [error, setError] = useState<ConnectionError>()
  const [alternative, setAlternative] = useState(false)
  const [busy, setBusy] = useState(false)
  const decision = useRef<HTMLDivElement>(null)
  useEffect(() => {
    if (focused) decision.current?.scrollIntoView?.({ block: 'center' })
  }, [focused])

  async function save(verb: 'review' | 'review.request' | 'review.withdraw') {
    setBusy(true)
    setError(undefined)
    try {
      await page.call(verb, {
        id: row.id, generation: row.generation, name: tool.name, pin: tool.pin,
        tool_revision: tool.tool_revision, review_revision: tool.review_revision,
        request_id: tool.request_id, ...(!tool.shared && { epoch: row.epoch }),
        ...(verb === 'review' && { class: classification }), ...(verb === 'review.request' && { consent: true }),
      })
      if (verb === 'review' && focused) resolved()
      refresh()
    } catch (err) {
      setConsent(false)
      if (err instanceof ConnectionError && (err.action === 'review_changes' || err.action === 'sign_in')) {
        conflict(err)
        refresh()
        return
      }
      setAlternative(err instanceof ConnectionError && err.action === 'alternative')
      setError(connectionMessage(err))
    } finally {
      setBusy(false)
    }
  }

  return (
    <article className={cn(well, 'flex min-w-0 flex-col gap-2 px-3 py-2.5 text-ui-sm [overflow-wrap:anywhere]')}>
      <h4 className="flex min-w-0 flex-wrap items-center gap-2 font-medium text-text">{tool.name}{' '}<Badge>{tool.reviewed ? tool.class === 'read' ? 'Read' : 'Write' : 'Awaiting review'}</Badge></h4>
      {tool.title && <p>{tool.title}</p>}
      {tool.description && <p className="whitespace-pre-wrap">{tool.description}</p>}
      <pre className="max-h-64 min-w-0 overflow-y-auto whitespace-pre-wrap rounded-control bg-raised p-2 select-text">{[
        'input_schema: ' + tool.input_schema_text,
        tool.output_schema_text && 'output_schema: ' + tool.output_schema_text,
        tool.annotations_text && 'annotations: ' + tool.annotations_text,
      ].filter(Boolean).join('\n')}</pre>
      <p className="text-muted"><span>Definition fingerprint</span> <code className="select-text">{tool.pin}</code></p>
      {!tool.reviewed && <p>The Assistant can use this tool only after a super admin reviews it.</p>}
      {tool.expires_at && <p>Shared until {new Date(tool.expires_at).toLocaleString()}.</p>}
      <div ref={decision} className="flex flex-wrap items-end gap-2">
        {admin ? <>
          <label>Classification<select className={cn(field, focusRing)} value={classification} onChange={(e) => setClassification(e.target.value)}>
            <option value="write">Write</option><option value="read">Read</option>
          </select></label>
          <Button size="sm" variant="secondary" disabled={busy || (tool.reviewed && !tool.request_id && classification === tool.class)} onClick={() => save('review')}>Save review</Button>
        </> : tool.request_id ?
          <Button size="sm" variant="secondary" disabled={busy} onClick={() => save('review.withdraw')}>Withdraw request</Button> :
          !tool.reviewed && (consent ? <>
            <p>Share this tool definition with your server’s super admins for review? Sharing ends within 24 hours.</p>
            <Button size="sm" disabled={busy} onClick={() => save('review.request')}>Share definition</Button>
            <Button size="sm" variant="ghost" onClick={() => setConsent(false)}>Cancel</Button>
          </> : <Button size="sm" variant="secondary" onClick={() => setConsent(true)}>Request review</Button>)}
      </div>
      {error && <Callout role="alert" tone="failed" actions={alternative && <Button variant="secondary" size="sm" onClick={choose}>Choose another connection</Button>}><ConnectionFailure error={error} /></Callout>}
    </article>
  )
}
