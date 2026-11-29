import type { SessionRequest } from '@/lib/session-types'
import type { AutoAllow, Run } from '@/lib/types'
import { alwaysOffer, autoAllowSource, followOffer, memberAlwaysNote } from '@/routes/run/auto-allow'

const options = [
  { id: 'always', name: 'Always Allow', kind: 'allow_always' },
  { id: 'allow', name: 'Allow', kind: 'allow_once' },
  { id: 'reject', name: 'Reject', kind: 'reject_once' },
]
const request = (over: Partial<SessionRequest> = {}): SessionRequest => ({ id: 'req_1', kind: 'permission', title: 'ls', status: 'pending', tool_kind: 'execute', options, ...over })
const live: Pick<Run, 'acp' | 'mode' | 'status' | 'member_id' | 'launched_by'> = { acp: true, mode: 'acp', status: 'running', member_id: 'alice', launched_by: 'alice' }

describe('alwaysOffer', () => {
  it('answers with allow_once, and offers all my sessions to the member who launched and owns the session', () => {
    expect(alwaysOffer(request(), live, 'alice', true)).toEqual({ optionID: 'allow', member: true })
    expect(alwaysOffer(request(), { ...live, status: 'needs-attention' }, 'alice', true)?.member).toBe(true)
    expect(alwaysOffer(request(), { ...live, launched_by: '' }, 'alice', true)?.member).toBe(false)
    expect(alwaysOffer(request(), { ...live, launched_by: 'bob' }, 'alice', true)?.member).toBe(false)
    expect(alwaysOffer(request(), { ...live, member_id: 'bob' }, 'alice', true)?.member).toBe(false)
  })

  it('takes an attention.list request, which has no status', () => {
    expect(alwaysOffer({ id: 'req_1', kind: 'permission', tool_kind: 'edit', options }, live, 'alice', true)?.optionID).toBe('allow')
  })

  it('offers nothing the server refuses always on', () => {
    expect(alwaysOffer(request(), live, 'alice', false)).toBeUndefined()
    expect(alwaysOffer(request({ id: 'sudo-1' }), live, 'alice', true)).toBeUndefined()
    expect(alwaysOffer(request({ kind: 'question' }), live, 'alice', true)).toBeUndefined()
    expect(alwaysOffer(request({ kind: 'link' }), live, 'alice', true)).toBeUndefined()
    expect(alwaysOffer(request({ tool_kind: 'switch_mode' }), live, 'alice', true)).toBeUndefined()
    expect(alwaysOffer(request({ tool_kind: undefined }), live, 'alice', true)).toBeUndefined()
    expect(alwaysOffer(request({ tool_kind: 'plan' }), live, 'alice', true)).toBeUndefined()
    expect(alwaysOffer(request({ options: options.filter((o) => o.kind !== 'allow_once') }), live, 'alice', true)).toBeUndefined()
    expect(alwaysOffer(request({ options: [...options, { id: 'allow', name: 'Allow too', kind: 'reject_once' }] }), live, 'alice', true)).toBeUndefined()
    expect(alwaysOffer(request({ status: 'answered' }), live, 'alice', true)).toBeUndefined()
    expect(alwaysOffer(request(), { ...live, acp: false }, 'alice', true)).toBeUndefined()
    expect(alwaysOffer(request(), { ...live, mode: 'headless' }, 'alice', true)).toBeUndefined()
    expect(alwaysOffer(request(), { ...live, status: 'completed' }, 'alice', true)).toBeUndefined()
  })
})

describe('Always allow wording', () => {
  it('counts the running sessions all my sessions covers', () => {
    expect(memberAlwaysNote(4)).toBe('Allows this and every later tool request in your 4 running Enhanced sessions, and in Enhanced sessions you launch from now on. Turn it off in Settings > Launch.')
    expect(memberAlwaysNote(1)).toContain('your 1 running Enhanced session,')
    expect(memberAlwaysNote(undefined)).toContain('in all your running Enhanced sessions,')
  })

  it('names where the choice comes from', () => {
    const auto = (from: AutoAllow['from'], setBy = 'alice'): AutoAllow => ({ from, set_by: setBy, set_at: '2026-11-29T10:00:00Z', source: 'card', client: 'dashboard' })
    const name = (id: string) => (id === 'bob' ? 'Bob' : id)
    expect(autoAllowSource(auto('session'), 'alice', name)).toBe('set on this session')
    expect(autoAllowSource(auto('parent'), 'alice', name)).toBe('inherited from its parent session')
    expect(autoAllowSource(auto('member'), 'alice', name)).toBe('from your setting')
    expect(autoAllowSource(auto('member', 'bob'), 'alice', name)).toBe("from Bob's setting")
  })

  it("names what a session that asks would follow: its parent's own choice before the owner's setting", () => {
    const asks = { ...live, auto_allow_off: 'session' as const }
    const on = { auto_allow: { from: 'session' as const, set_by: 'alice', set_at: '', source: 'card' as const, client: 'dashboard' as const } }
    expect(followOffer(asks, undefined, 'alice', 'allow')).toBe('Follow my setting')
    expect(followOffer(asks, on, 'alice', 'ask')).toBe('Follow its parent session, which has Always allow on')
    expect(followOffer(asks, { auto_allow_off: 'session' }, 'alice', 'allow')).toBeUndefined()
    expect(followOffer(asks, {}, 'alice', 'allow')).toBe('Follow my setting')
    expect(followOffer(live, undefined, 'alice', 'allow')).toBeUndefined()
    expect(followOffer({ ...live, auto_allow_off: 'parent' }, undefined, 'alice', 'allow')).toBeUndefined()
    expect(followOffer(asks, undefined, 'alice', 'ask')).toBeUndefined()
    expect(followOffer({ ...asks, launched_by: '' }, undefined, 'alice', 'allow')).toBeUndefined()
    expect(followOffer({ ...asks, member_id: 'bob' }, undefined, 'alice', 'allow')).toBeUndefined()
  })
})
