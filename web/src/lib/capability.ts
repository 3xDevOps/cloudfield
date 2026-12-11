import type { GatewayCapabilities } from '@/lib/types'

export interface Capability {
  hasMethod: (method: string) => boolean
  hasLocal: (verb: string) => boolean
  hasWS: (name: string) => boolean
  /** The caller saved a Linear key; only `useCapability` knows. */
  linearConnected?: boolean
  /** A workspace the caller reaches has the knowledge switch on; only `useCapability` knows. */
  knowledgeOn?: boolean
}

/** For a gateway whose /capabilities did not answer: the read-and-steer set
 * every gateway serves, so an unknown gateway degrades to monitoring. */
const LEGACY_REMOTE_METHODS: Record<string, true> = {
  'server.info': true,
  'workspace.list': true,
  'workspace.get': true,
  'member.list': true,
  'run.launch': true,
  'run.list': true,
  'run.get': true,
  'run.kill': true,
  'run.pause': true,
  'run.resume': true,
  'run.inject': true,
  'run.close': true,
  'run.handoff': true,
  'presence.roster': true,
  'presence.heartbeat': true,
  'presence.typing': true,
  'workspace.timeline': true,
  'cost.report': true,
  'budget.get': true,
  'run.overlaps': true,
  'template.list': true,
  'template.launch': true,
}

/** The Android app's gateway: it links a server but has no filesystem to link a clone from. */
export function androidGateway(caps: Pick<Capability, 'hasLocal'>): boolean {
  return caps.hasLocal('link.status') && !caps.hasLocal('link.repo')
}

/** Null means a legacy remote monitor that predates /capabilities: the
 * fallback allowlist, both sockets, no local verbs. "*" means every method. */
export function capability(caps: GatewayCapabilities | null): Capability {
  if (caps === null) {
    return {
      hasMethod: (method) => LEGACY_REMOTE_METHODS[method] === true,
      hasLocal: () => false,
      hasWS: (name) => name === 'events' || name === 'attach',
    }
  }
  const every = caps.methods.includes('*')
  return {
    hasMethod: (method) => every || caps.methods.includes(method),
    hasLocal: (verb) => (caps.local ?? []).includes(verb),
    hasWS: (name) => caps.ws.includes(name),
  }
}
