import type { SessionRequest } from '@/lib/session-types'
import type { AutoAllow, Run } from '@/lib/types'
import { alwaysOffer, autoAllowSource, memberAlwaysNote, offersFollow } from '@/routes/run/auto-allow'

const options = [
  { id: 'always', name: 'Always Allow', kind: 'allow_always' },
  { id: 'allow', name: 'Allow', kind: 'allow_once' },
  { id: 'reject', name: 'Reject', kind: 'reject_once' },
]
const request = (over: Partial<SessionRequest> = {}): SessionRequest => ({ id: 'req_1', kind: 'permission', title: 'ls', status: 'pending', options, ...over })
const live: Pick<Run, 'acp' | 'status' | 'member_id' | 'launched_by'> = { acp: true, status: 'running', member_id: 'alice', launched_by: 'alice' }

describe('alwaysOffer', () => {
  it('answers with allow_once, and offers all my sessions to the member who launched and owns the session', () => {
    expect(alwaysOffer(request(), 'execute', live, 'alice', true)).toEqual({ option: options[1], member: true })
    expect(alwaysOffer(request(), 'execute', { ...live, status: 'needs-attention' }, 'alice', true)?.member).toBe(true)
    expect(alwaysOffer(request(), 'execute', { ...live, launched_by: '' }, 'alice', true)?.member).toBe(false)
    expect(alwaysOffer(request(), 'execute', { ...live, launched_by: 'bob' }, 'alice', true)?.member).toBe(false)
    expect(alwaysOffer(request(), 'execute', { ...live, member_id: 'bob' }, 'alice', true)?.member).toBe(false)
  })

  it('offers nothing the server refuses always on', () => {
    expect(alwaysOffer(request(), 'execute', live, 'alice', false)).toBeUndefined()
    expect(alwaysOffer(request({ id: 'sudo-1' }), 'execute', live, 'alice', true)).toBeUndefined()
    expect(alwaysOffer(request({ kind: 'question' }), undefined, live, 'alice', true)).toBeUndefined()
    expect(alwaysOffer(request({ kind: 'link' }), undefined, live, 'alice', true)).toBeUndefined()
    expect(alwaysOffer(request(), 'switch_mode', live, 'alice', true)).toBeUndefined()
    expect(alwaysOffer(request({ tool_kind: 'switch_mode' }), undefined, live, 'alice', true)).toBeUndefined()
    expect(alwaysOffer(request({ options: options.filter((o) => o.kind !== 'allow_once') }), 'execute', live, 'alice', true)).toBeUndefined()
    expect(alwaysOffer(request({ status: 'answered' }), 'execute', live, 'alice', true)).toBeUndefined()
    expect(alwaysOffer(request(), 'execute', { ...live, acp: false }, 'alice', true)).toBeUndefined()
    expect(alwaysOffer(request(), 'execute', { ...live, status: 'completed' }, 'alice', true)).toBeUndefined()
  })
})

describe('Always allow wording', () => {
  it('counts the running sessions all my sessions covers', () => {
    expect(memberAlwaysNote(4)).toBe('Answers this and every later tool request in your 4 running sessions, and in sessions you launch from now on. Sudo requests, plan approvals, questions and link requests still ask. Turn it off in Settings.')
    expect(memberAlwaysNote(1)).toContain('your 1 running session,')
    expect(memberAlwaysNote(undefined)).toContain('in all your running sessions,')
  })

  it('names where the choice comes from', () => {
    const auto = (from: AutoAllow['from'], setBy = 'alice'): AutoAllow => ({ from, set_by: setBy, set_at: '2026-11-29T10:00:00Z', source: 'card', client: 'dashboard' })
    const name = (id: string) => (id === 'bob' ? 'Bob' : id)
    expect(autoAllowSource(auto('session'), 'alice', name)).toBe('this session')
    expect(autoAllowSource(auto('parent'), 'alice', name)).toBe('its parent session')
    expect(autoAllowSource(auto('member'), 'alice', name)).toBe('your setting')
    expect(autoAllowSource(auto('member', 'bob'), 'alice', name)).toBe("Bob's setting")
  })

  it('offers Follow my setting only to the owner who launched a session that asks while their setting is on', () => {
    expect(offersFollow(live, 'alice', 'allow')).toBe(true)
    expect(offersFollow(live, 'alice', 'ask')).toBe(false)
    expect(offersFollow({ ...live, launched_by: '' }, 'alice', 'allow')).toBe(false)
    expect(offersFollow({ ...live, member_id: 'bob' }, 'alice', 'allow')).toBe(false)
    expect(offersFollow({ ...live, auto_allow: { from: 'member', set_by: 'alice', set_at: '', source: 'settings', client: 'dashboard' } }, 'alice', 'allow')).toBe(false)
  })
})
