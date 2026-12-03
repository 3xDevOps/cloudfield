import { useMemo } from 'react'
import type { AssistantConfirmation } from '@/lib/assistant-types'
import { modeLabel } from '@/routes/run/agent-name'
import { useStore, type RootState } from '@/store'

/** The methods whose card says what a launch starts and where. */
const launchMethods = new Set(['run.launch'])

/** Whether `method` starts work, which another member's account may pay for. */
export function isLaunch(method: string): boolean {
  return launchMethods.has(method) || method === 'template.launch'
}

export const hearBack = {
  run: 'Cloudfield notifies you here, on the desktop app and on your phone when it finishes or needs you.',
}

type Params = Record<string, unknown>

function str(value: unknown): string | undefined {
  return typeof value === 'string' && value !== '' ? value : undefined
}

/** The account's owner, or undefined for the member's own: an empty id launches on their own. */
function sharer(s: RootState, id: string | undefined): string | undefined {
  return !id || id === s.info?.member.id ? undefined : s.members[id]?.display_name || id
}

function agentLine(s: RootState, choice: Params): string {
  const harness = str(choice.harness) ?? ''
  const name = s.agentList?.agents.find((agent) => agent.name === harness)?.display_name ?? harness
  const mode = str(choice.mode)
  return [name, str(choice.model), mode && modeLabel[mode] ? `(${modeLabel[mode]})` : undefined].filter(Boolean).join(' ')
}

function fallbackLine(s: RootState, params: Params): string {
  if (params.no_fallback === true) return 'Off: stays on this account'
  const order = Array.isArray(params.fallback_account_member_ids) ? params.fallback_account_member_ids.filter((id): id is string => typeof id === 'string') : []
  if (!order.length) return 'Any account you may launch on, most usage left first'
  // The member's own account alone, as the launch dialog saves it, is that account's own logins only.
  if (order.length === 1 && order[0] === (str(params.account_member_id) ?? s.info?.member.id) && order[0] === s.info?.member.id) return 'Your logins only'
  return `Then ${order.map((id) => s.members[id]?.display_name || id).join(', ')}`
}

const savedFields: Record<string, string> = {
  harness: 'agent',
  mode: 'mode',
  model: 'model',
  account_member_id: 'account',
  fallback: 'fallback',
  fallback_account_member_ids: 'fallback account',
}

/** The rows a launch card shows, or undefined when `method` launches nothing. */
function launchRows(s: RootState, method: string, params: unknown, defaults?: AssistantConfirmation['defaults']): [string, string][] | undefined {
  if (!launchMethods.has(method) || params === null || typeof params !== 'object') return undefined
  const p = params as Params
  const workspace = str(p.workspace_id)
  const owner = sharer(s, str(p.account_member_id))
  const extras = Array.isArray(p.extra_workspace_ids) ? p.extra_workspace_ids.filter((id): id is string => typeof id === 'string') : []
  const rows: [string, string][] = [
    ['Kind', 'Session: one agent on one task'],
    ['Workspace', [workspace, ...extras].filter(Boolean).map((id) => s.workspaces[id!]?.name ?? id).join(', ')],
    ['Agent', agentLine(s, p)],
    ['Effort', str(p.effort) ?? ''],
    ['Permission', str(p.permission) ?? 'default'],
    ['Account', owner ? `${owner}'s account, shared with you` : 'Yours'],
    ['Fallback', fallbackLine(s, p)],
  ]
  if (defaults?.applied?.length) rows.push(['From your saved defaults', defaults.applied.map((field) => savedFields[field] ?? field).join(', ')])
  // Several notes on one field, such as two fallback members that stopped
  // sharing, share a label, so they are one row.
  const noted = (notes: { field: string; reason: string }[] | undefined, verb: string) => {
    const byLabel = new Map<string, string[]>()
    for (const n of notes ?? []) {
      const label = `Saved ${savedFields[n.field] ?? n.field} ${verb}`
      byLabel.set(label, [...(byLabel.get(label) ?? []), n.reason])
    }
    for (const [label, reasons] of byLabel) rows.push([label, reasons.join('; ')])
  }
  noted(defaults?.skipped, 'not used')
  noted(defaults?.unchecked, 'not checked')
  const brief = str(p.task)
  if (brief) rows.push(['Task', brief])
  rows.push(['You hear back', hearBack.run])
  return rows.filter(([, value]) => value !== '')
}

export function useLaunchRows(method: string, params: unknown, defaults?: AssistantConfirmation['defaults']): [string, string][] | undefined {
  const key = useStore((s) => JSON.stringify(launchRows(s, method, params, defaults) ?? null))
  return useMemo(() => (JSON.parse(key) as [string, string][] | null) ?? undefined, [key])
}

/** Go's `strings.TrimSpace`: unlike `String.trim`, it keeps U+FEFF and trims U+0085. */
const goTrim = (text: string) => {
  const space = (ch: string) => ch === '\u0085' || (ch !== '\uFEFF' && /\s/.test(ch))
  let start = 0
  let end = text.length
  while (start < end && space(text[start])) start++
  while (end > start && space(text[end - 1])) end--
  return text.slice(start, end)
}

/** The task's first line as the server quotes it in a summary (`firstLine`, internal/assistant/tools/tools.go). */
function quotedLine(task: string): string {
  const [first, ...rest] = goTrim(task).split('\n')
  const line = goTrim(first)
  const runes = Array.from(line)
  if (runes.length > 120) return runes.slice(0, 120).join('') + '…'
  return rest.length ? `${line}…` : line
}

/** What the server appends after the quoted task for saved defaults (`defaultsNote`, internal/assistant/tools/tools.go). */
function defaultsNote(d: AssistantConfirmation['defaults']): string {
  const parts = [
    ...(d?.applied?.length ? [`From your saved defaults: ${d.applied.join(', ')}`] : []),
    ...(d?.skipped ?? []).map((n) => `Saved ${n.field} not used: ${n.reason}`),
    ...(d?.unchecked ?? []).map((n) => `Saved ${n.field} not checked: ${n.reason}`),
  ]
  return parts.length ? `. ${parts.join('. ')}` : ''
}

/**
 * A launch card's title. The summary quotes the task, then any saved-defaults
 * note and the assistant's reason, all of which the rows show, so the title
 * stops before the task and leaves the rows room on a phone. The cut is found
 * from the card's own task, defaults and reason, since a workspace name or a
 * task may hold `: "` too.
 */
export function launchTitle(c: Pick<AssistantConfirmation, 'summary' | 'task' | 'params' | 'defaults' | 'reason'>): string {
  const task = c.task ?? (c.params !== null && typeof c.params === 'object' ? str((c.params as Params).task) : undefined) ?? ''
  const quoted = `: "${quotedLine(task)}"${defaultsNote(c.defaults)}`
  // The reason is Go-quoted, so its text holds no bare `"` and cannot hold this marker.
  const tail = c.reason ? `${quoted}. The assistant's reason: "` : quoted
  const at = c.summary.lastIndexOf(tail)
  return at > 0 && (c.reason || at + tail.length === c.summary.length) ? c.summary.slice(0, at) : c.summary
}
