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
  configuration_required?: boolean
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
  input_schema_text: string
  output_schema_text?: string
  annotations_text?: string
  pin: string
  class: 'read' | 'write'
  tool_revision: number
  review_revision: number
  reviewed: boolean
  request_id?: string
  shared?: boolean
  expires_at?: string
}

export interface ConnectionTarget {
  connection_id: string
  request_id?: string
  tool?: string
  pin?: string
  action: 'sign_in' | 'review' | 'open' | 'alternative'
  settled: boolean
}

export interface Catalog {
  target?: ConnectionTarget
  connections: Connection[]
  admin: boolean
  tab?: string
  next_cursor?: string
  images?: string[]
  image_error?: { message: string; code: number }
}

export class ConnectionError extends Error {
  constructor(message: string, readonly code?: number, readonly action?: string, readonly diagnostic?: string) {
    super(message)
  }
}

export function connectionMessage(error: unknown) {
  return error instanceof ConnectionError ? error : new ConnectionError('Request failed. Check the connection before trying again.')
}

export type ConnectionOptions = { local?: boolean; signal?: AbortSignal; keepalive?: boolean }
export type ConnectionRequest = <T>(method: string, params: object, options: ConnectionOptions) => Promise<T>

export type ConnectionPage = ReturnType<typeof openConnections>

export function openConnections(request: ConnectionRequest, binding: { gateway_link?: string }, current: () => boolean) {
  const controller = new AbortController()
  const local = Boolean(binding.gateway_link)
  let tab: string | undefined
  function check() {
    if (controller.signal.aborted || !current()) throw new ConnectionError('Open Connections again.')
  }
  async function call<T>(verb: string, params: object, options: ConnectionOptions = {}) {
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
