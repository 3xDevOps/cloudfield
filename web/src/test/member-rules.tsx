import { render } from '@testing-library/react'
import { Toaster } from '@/components/ui/toast'
import type { MemberRule, MemberRuleBudget } from '@/lib/member-rule-types'
import { RulesSection } from '@/routes/settings/rules'
import { useStore } from '@/store'
import { alice, fakeApi, serverInfo, workspace } from '@/test/fixtures'

export function rule(over: Partial<MemberRule> = {}): MemberRule {
  return {
    id: 'rul-1',
    words: 'Never merge into the release branch without me.',
    held: false,
    direction: 'narrow',
    enforcement: 'enforced',
    sentence: "I ask you first before I merge pull requests in shop on branch release/* (the session's branch or the one it merges into), until Mon 21 Dec.",
    workspace_id: workspace.id,
    workspace_name: 'shop',
    until_at: '2026-12-22T00:00:00Z',
    said_at: '2026-12-14T10:00:00Z',
    source: 'message',
    reason: 'CI is flaky on the release branch this week',
    reason_by: 'person',
    applied_count: 12,
    state: 'active',
    ended_reason: '',
    lapsed: false,
    from_preference: false,
    keeps_history: true,
    versions: 2,
    created_at: '2026-12-14T10:00:00Z',
    changed_at: '2026-12-14T10:00:00Z',
    ...over,
  }
}

export const budget: MemberRuleBudget = { bytes: 900, limit: 6144, left_ids: [] }

export function seedRules(features: string[] = ['assistant-memory']) {
  useStore.setState({
    ...useStore.getInitialState(),
    info: { ...serverInfo, features },
    members: { [alice.id]: alice },
    workspaces: { [workspace.id]: { ...workspace, name: 'shop' } },
    activeWorkspace: workspace.id,
    hydrated: true,
    capabilities: { gateway: 'remote', methods: ['*'], ws: [] },
    route: { name: 'settings', params: { section: 'rules' } },
  }, true)
}

export function showRules(rules: MemberRule[], over: Parameters<typeof fakeApi>[0] = {}, b: MemberRuleBudget = budget) {
  const client = fakeApi({ assistantMemoryRules: vi.fn(async () => ({ rules, budget: b })), ...over })
  render(<><RulesSection client={client} /><Toaster /></>)
  return client
}
