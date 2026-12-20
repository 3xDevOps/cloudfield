import type { KnowledgeItem } from '@/lib/knowledge-types'
import { mayDecide, mayRetract } from '@/routes/knowledge/model'

const rule = (over: Partial<KnowledgeItem> = {}): KnowledgeItem => ({
  id: 'kn-rule000001', type: 'rule', workspace_id: 'wsp_1', scope: 'workspace', state: 'active', version: 1,
  title: '', body: 'Keep pull requests under 400 lines.', source: 'member', created_at: '', updated_at: '', ...over,
})
const owners: Record<string, string> = { run_bob: 'mem_bob' }
const runOwner = (id: string) => owners[id]
const admin = { id: 'mem_alice', role: 'admin' as const }
const bob = { id: 'mem_bob', role: 'collaborator' as const }
const vera = { id: 'mem_vera', role: 'viewer' as const }

describe('knowledge role checks', () => {
  it('lets a workspace admin decide on any scope, as mayActivate does', () => {
    for (const scope of ['workspace', 'repository', 'path', 'member', 'run'] as const) {
      expect(mayDecide(rule({ scope, scope_ref: 'x' }), admin, runOwner)).toBe(true)
    }
    expect(mayDecide(rule(), { id: 'mem_root', role: 'super_admin' }, runOwner)).toBe(true)
  })

  it('lets a collaborator decide only on their own member rule and their own session rule', () => {
    expect(mayDecide(rule(), bob, runOwner)).toBe(false)
    expect(mayDecide(rule({ scope: 'repository', scope_ref: 'api' }), bob, runOwner)).toBe(false)
    expect(mayDecide(rule({ scope: 'path', scope_ref: 'internal/**' }), bob, runOwner)).toBe(false)
    expect(mayDecide(rule({ scope: 'member', scope_ref: 'mem_bob' }), bob, runOwner)).toBe(true)
    expect(mayDecide(rule({ scope: 'member', scope_ref: 'mem_alice' }), bob, runOwner)).toBe(false)
    expect(mayDecide(rule({ scope: 'run', scope_ref: 'run_bob' }), bob, runOwner)).toBe(true)
    expect(mayDecide(rule({ scope: 'run', scope_ref: 'run_unknown' }), bob, runOwner)).toBe(false)
  })

  it('lets a proposal be edited or rejected by its author too, never by a viewer', () => {
    const proposal = rule({ state: 'proposed', owner_id: 'mem_bob' })
    expect(mayDecide(proposal, bob, runOwner)).toBe(false)
    expect(mayRetract(proposal, bob, runOwner)).toBe(true)
    expect(mayRetract(rule({ state: 'proposed', owner_id: 'mem_alice' }), bob, runOwner)).toBe(false)
    expect(mayRetract(rule({ state: 'proposed', owner_id: 'mem_vera' }), vera, runOwner)).toBe(false)
    expect(mayDecide(rule({ scope: 'member', scope_ref: 'mem_vera' }), vera, runOwner)).toBe(false)
  })
})
