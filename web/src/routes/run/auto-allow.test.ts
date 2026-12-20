import type { SessionRequest } from '@/lib/session-types'
import type { AutoAllow, Run } from '@/lib/types'
import { alwaysOffer, autoAllowSource, followTarget, memberAlwaysNote, sessionAlwaysNote, toolRequest } from '@/routes/run/auto-allow'

const options = [
  { id: 'always', name: 'Always Allow', kind: 'allow_always' },
  { id: 'allow', name: 'Allow', kind: 'allow_once' },
  { id: 'reject', name: 'Reject', kind: 'reject_once' },
]
const request = (over: Partial<SessionRequest> = {}): SessionRequest => ({ id: 'req_1', kind: 'permission', title: 'ls', status: 'pending', tool_kind: 'execute', options, ...over })
const live: Pick<Run, 'acp' | 'mode' | 'status' | 'member_id' | 'launched_by'> = { acp: true, mode: 'acp', status: 'running', member_id: 'alice', launched_by: 'alice' }
const byMember: AutoAllow = { from: 'member', set_by: 'alice', set_at: '', source: 'settings', client: 'dashboard' }

describe('alwaysOffer', () => {
  it('answers with allow_once, and offers all my sessions to the member who launched and owns the session', () => {
    expect(alwaysOffer(request(), live, 'alice', true)).toEqual({ optionID: 'allow', member: true, ownChoice: false })
    // Where someone else's choice decides for the session, or the server ended its own, "all my sessions" gives it its own.
    expect(alwaysOffer(request(), { ...live, auto_allow_lost_by: 'bob' }, 'alice', true)?.ownChoice).toBe(true)
    // A plain off may be one the setting removes from the member's own sessions: nothing certain to say.
    expect(alwaysOffer(request(), { ...live, auto_allow_off: 'session' }, 'alice', true)?.ownChoice).toBe(false)
    expect(alwaysOffer(request(), { ...live, auto_allow_off: 'parent' }, 'alice', true)?.ownChoice).toBe(false)
    expect(alwaysOffer(request(), { ...live, auto_allow: { from: 'parent', set_by: 'bob', set_at: '', source: 'card', client: 'dashboard' } }, 'alice', true)?.ownChoice).toBe(true)
    expect(alwaysOffer(request(), { ...live, auto_allow: { from: 'parent', set_by: 'alice', set_at: '', source: 'card', client: 'dashboard' } }, 'alice', true)?.ownChoice).toBe(false)
    expect(alwaysOffer(request(), { ...live, status: 'needs-attention' }, 'alice', true)?.member).toBe(true)
    expect(alwaysOffer(request(), { ...live, launched_by: '' }, 'alice', true)?.member).toBe(false)
    expect(alwaysOffer(request(), { ...live, launched_by: 'bob' }, 'alice', true)?.member).toBe(false)
    expect(alwaysOffer(request(), { ...live, member_id: 'bob' }, 'alice', true)?.member).toBe(false)
  })

  it('tells a tool request from any other whatever the session', () => {
    expect(toolRequest({ id: 'req_1', kind: 'permission', tool_kind: 'execute', options })).toBe('allow')
    expect(toolRequest({ id: 'req_1', kind: 'permission', tool_kind: 'switch_mode', options })).toBeUndefined()
    expect(toolRequest({ id: 'req_1', kind: 'permission', options })).toBeUndefined()
    expect(toolRequest({ id: 'sudo-1', kind: 'permission', tool_kind: 'execute', options })).toBeUndefined()
  })

  it('takes an attention.list request, which has no status', () => {
    expect(alwaysOffer({ id: 'req_1', kind: 'permission', tool_kind: 'edit', options }, live, 'alice', true)?.optionID).toBe('allow')
  })

  it('offers nothing the server refuses always on', () => {
    expect(alwaysOffer(request(), live, 'alice', false)).toBeUndefined()
    expect(alwaysOffer(request({ id: 'sudo-1' }), live, 'alice', true)).toBeUndefined()
    expect(alwaysOffer(request({ kind: 'question' }), live, 'alice', true)).toBeUndefined()
    expect(alwaysOffer(request({ kind: 'link' }), live, 'alice', true)).toBeUndefined()
    expect(alwaysOffer(request({ tool_kind: 'other', tool_call_id: 'pi-ui-1' }), live, 'alice', true)).toBeUndefined()
    expect(alwaysOffer(request({ tool_kind: 'switch_mode' }), live, 'alice', true)).toBeUndefined()
    expect(alwaysOffer(request({ tool_kind: undefined }), live, 'alice', true)).toBeUndefined()
    expect(alwaysOffer(request({ tool_kind: 'plan' }), live, 'alice', true)).toBeUndefined()
    expect(alwaysOffer(request({ options: options.filter((o) => o.kind !== 'allow_once') }), live, 'alice', true)).toBeUndefined()
    expect(alwaysOffer(request({ options: [...options, { id: 'allow', name: 'Allow too', kind: 'reject_once' }] }), live, 'alice', true)).toBeUndefined()
    expect(alwaysOffer(request({ options: [{ id: ' ', name: 'Allow', kind: 'allow_once' }] }), live, 'alice', true)).toBeUndefined()
    expect(alwaysOffer(request({ options: [...options, { id: 'another', name: 'Allow too', kind: 'allow_once' }] }), live, 'alice', true)).toBeUndefined()
    expect(alwaysOffer(request({ status: 'answered' }), live, 'alice', true)).toBeUndefined()
    expect(alwaysOffer(request(), { ...live, acp: false }, 'alice', true)).toBeUndefined()
    expect(alwaysOffer(request(), { ...live, mode: 'headless' }, 'alice', true)).toBeUndefined()
    expect(alwaysOffer(request(), { ...live, status: 'completed' }, 'alice', true)).toBeUndefined()
  })
})

describe('Always allow wording', () => {
  it('says a subsession whose choice was ended is not turned on by this session', () => {
    expect(sessionAlwaysNote).toBe("Allows this and every later tool request in this session and its subsessions, except any whose Always allow was ended, until you turn it off in the session's Details.")
  })

  it('counts the running sessions all my sessions covers', () => {
    expect(memberAlwaysNote(4)).toBe('Allows this and every later tool request in your 4 running Enhanced sessions, and in Enhanced sessions you launch from now on. Turn it off in Settings > Launch.')
    expect(memberAlwaysNote(1)).toContain('your 1 running Enhanced session,')
    expect(memberAlwaysNote(undefined)).toContain('in all your running Enhanced sessions,')
    // A session whose own choice ended gets one of its own, which Settings does not turn off.
    expect(memberAlwaysNote(4, true)).toBe('Allows this and every later tool request in your 4 running Enhanced sessions, and in Enhanced sessions you launch from now on. Turn it off in Settings > Launch. This session gets its own, which you turn off in its Details.')
    expect(memberAlwaysNote(4)).not.toContain('its Details')
  })

  it('names where the choice comes from', () => {
    const auto = (from: AutoAllow['from'], setBy = 'alice'): AutoAllow => ({ from, set_by: setBy, set_at: '2026-11-29T10:00:00Z', source: 'card', client: 'dashboard' })
    const name = (id: string) => (id === 'bob' ? 'Bob' : id)
    expect(autoAllowSource(auto('session'), 'alice', name)).toBe('set on this session')
    expect(autoAllowSource(auto('parent'), 'alice', name)).toBe('inherited from its parent session')
    expect(autoAllowSource(auto('member'), 'alice', name)).toBe('from your setting')
    expect(autoAllowSource(auto('member', 'bob'), 'alice', name)).toBe("from Bob's setting")
  })

  it('offers Follow my setting only to the owner who launched a session that asks while their setting is on', () => {
    const asks = { ...live, auto_allow_off: 'session' as const }
    expect(followTarget(asks, undefined, 'alice', 'allow')).toEqual({ to: 'setting' })
    // A choice the server ended comes back only by a fresh turn-on: it refuses inherit there.
    expect(followTarget({ ...asks, auto_allow_lost_by: 'bob' }, undefined, 'alice', 'allow')).toBeUndefined()
    expect(followTarget(live, undefined, 'alice', 'allow')).toBeUndefined()
    expect(followTarget({ ...live, auto_allow_off: 'parent' }, undefined, 'alice', 'allow')).toBeUndefined()
    expect(followTarget(asks, undefined, 'alice', 'ask')).toBeUndefined()
    expect(followTarget({ ...asks, launched_by: '' }, undefined, 'alice', 'allow')).toBeUndefined()
    expect(followTarget({ ...asks, member_id: 'bob' }, undefined, 'alice', 'allow')).toBeUndefined()
    expect(followTarget({ ...live, auto_allow: byMember }, undefined, 'alice', 'allow')).toBeUndefined()
  })

  it("follows a subsession's parent when the parent has its own or an inherited choice", () => {
    const child = { ...live, auto_allow_off: 'session' as const, parent_run_id: 'run_parent' }
    const bobs: AutoAllow = { from: 'session', set_by: 'bob', set_at: '2026-11-29T10:00:00Z', source: 'card', client: 'dashboard' }
    // Whatever the owner's setting: the parent's choice comes first.
    expect(followTarget(child, { ...live, auto_allow: bobs }, 'alice', 'ask')).toEqual({ to: 'parent', auto: bobs })
    expect(followTarget(child, { ...live, auto_allow: { ...bobs, from: 'parent' } }, 'alice', 'allow')).toEqual({ to: 'parent', auto: { ...bobs, from: 'parent' } })
    // A detached subsession follows no parent.
    expect(followTarget({ ...child, detached: true }, { ...live, auto_allow: bobs }, 'alice', 'allow')).toEqual({ to: 'setting' })
  })

  it('offers nothing when what the subsession would follow also asks, or is unknown', () => {
    const child = { ...live, auto_allow_off: 'session' as const, parent_run_id: 'run_parent' }
    expect(followTarget(child, { ...live, auto_allow_off: 'session' }, 'alice', 'allow')).toBeUndefined()
    expect(followTarget(child, { ...live, auto_allow_off: 'parent' }, 'alice', 'allow')).toBeUndefined()
    // Nothing above it chose and the owner's setting does not cover the parent: it would still ask.
    expect(followTarget(child, live, 'alice', 'allow')).toBeUndefined()
    // A parent this page has not loaded, or one whose record carries no state.
    expect(followTarget(child, undefined, 'alice', 'allow')).toBeUndefined()
    expect(followTarget(child, { ...live, status: 'completed' }, 'alice', 'allow')).toBeUndefined()
    // The parent is covered by its owner's setting: the subsession follows that setting only when the same owner launched it.
    expect(followTarget(child, { ...live, auto_allow: byMember }, 'alice', 'allow')).toEqual({ to: 'setting' })
    expect(followTarget(child, { ...live, member_id: 'bob', auto_allow: { ...byMember, set_by: 'bob' } }, 'alice', 'allow')).toBeUndefined()
  })
})
