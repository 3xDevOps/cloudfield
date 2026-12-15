export interface Destination {
  endpoint: string
  issuer: string
  authorization_endpoint: string
  token_endpoint: string
  registration_endpoint?: string
  scopes: string[]
  callback: string
  digest: string
}

export interface Connection {
  id: string
  generation: number
  label: string
  transport: 'http' | 'stdio'
  endpoint?: string
  image_id?: string
  auth_kind: 'oauth' | 'bearer' | 'none'
  oauth_mode?: 'dynamic' | 'registered'
  client_id?: string
  auth_method?: string
  has_client_secret?: boolean
  destination?: Destination
  disabled: boolean
  signed_in: boolean
  epoch?: string
  list_revision: number
  reviewed: number
  awaiting_review: number
  requests: number
}

export interface Tool {
  name: string
  title?: string
  description?: string
  input_schema: unknown
  output_schema?: unknown
  annotations?: unknown
  pin: string
  class: 'read' | 'write'
  tool_revision: number
  review_revision: number
  reviewed: boolean
  request_id?: string
  shared?: boolean
  expires_at?: string
}

export interface Catalog {
  connections: Connection[]
  admin: boolean
  tab?: string
  next_cursor?: string
  images?: string[]
  image_error?: string
}

export class ConnectionError extends Error {
  constructor(message: string, readonly code?: number, readonly action?: string) {
    super(message)
  }
}

export function connectionMessage(error: unknown) {
  return error instanceof ConnectionError ? error.message : 'Request failed. Check the connection before trying again.'
}

type Options = { local?: boolean; signal?: AbortSignal; keepalive?: boolean }
export type ConnectionRequest = <T>(method: string, params: object, options: Options) => Promise<T>

// Credential responses stay in the initiating page, including upgrade refusals.
export function connectionRequest(bearer: () => string | null): ConnectionRequest {
  return async (method, params, { local, signal, keepalive }) => {
    try {
      const token = bearer()
      const response = await fetch(`/${local ? 'local' : 'api'}/v1/${method}`, {
        method: 'POST', signal, keepalive, redirect: 'error', cache: 'no-store',
        headers: { 'content-type': 'application/json', ...(token && { authorization: `Bearer ${token}` }) },
        body: JSON.stringify(params),
      })
      const body = await response.json()
      if (response.ok) return body
      const { code, data } = body.error ?? {}
      const number = typeof code === 'number' ? code : response.status
      const detail = typeof data?.detail === 'string' ? data.detail : 'Request refused.'
      throw new ConnectionError(`${number} ${detail}`, number, data?.action)
    } catch (error) {
      if (error instanceof ConnectionError) throw error
      throw new ConnectionError(connectionMessage(error))
    }
  }
}

export type ConnectionPage = ReturnType<typeof openConnections>

export function openConnections(request: ConnectionRequest, binding: { gateway_link?: string }, current: () => boolean) {
  const controller = new AbortController()
  const local = Boolean(binding.gateway_link)
  let tab: string | undefined
  function check() {
    if (controller.signal.aborted || !current()) throw new ConnectionError('Open Connections again.')
  }
  async function call<T>(verb: string, params: object, options: Options = {}) {
    if (!options.keepalive) check()
    if (!local && !tab && verb !== 'catalog') throw new ConnectionError('Open Connections again.')
    const result = await request<T>(`connection.${verb}`, { ...params, ...binding, tab }, {
      signal: options.keepalive ? undefined : controller.signal, ...options,
    })
    if (!options.keepalive) check()
    return result
  }
  async function catalog(params: object = {}) {
    const result = await call<Catalog>('catalog', params)
    if (!local) {
      if (!result.tab || (tab && tab !== result.tab)) throw new ConnectionError('Open Connections again.')
      tab = result.tab
    }
    return result
  }
  return { call, catalog, local, close: () => controller.abort() }
}

export function personal(row: Connection) {
  return { connection_id: row.id, generation: row.generation, epoch: row.epoch }
}
