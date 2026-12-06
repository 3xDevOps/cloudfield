import type { RootState } from '@/store'

const maxHints = 200
const maxHintBytes = 80

// No space after whitespace or an opening bracket or quote; one before a word or an opening bracket only, so punctuation stays attached.
const opens = /[\s([{"'“‘/-]$/u
const starts = /^[\p{L}\p{N}([{]/u

/** `text` in place of the selection, spaced from the words around it; the caret lands after it. */
export function insertTranscript(body: string, text: string, start: number, end: number): { body: string; caret: number } {
  const before = body.slice(0, Math.min(start, body.length))
  const after = body.slice(Math.min(end, body.length))
  const lead = before && !opens.test(before) ? ' ' : ''
  const trail = after && starts.test(after) ? ' ' : ''
  return { body: before + lead + text + trail + after, caret: before.length + lead.length + text.length }
}

/**
 * The draft and selection under dictated words once something else changed the box from `shown.body`, where the words
 * stood from `shown.start` to `shown.end`, into `now`. That edit is what lies between the head and the tail `now`
 * still shares with `shown.body`. Words it left alone come out, with the spaces insertTranscript put beside them that
 * still stand, and what they replaced goes back. Words it reached into stay as its text, and the selection is the end.
 */
export function withoutTranscript(
  shown: { body: string; start: number; end: number },
  under: { value: string; start: number; end: number },
  now: string,
): { value: string; start: number; end: number } {
  const { body } = shown
  const spanEnd = body.length - (under.value.length - under.end)
  const most = Math.min(body.length, now.length)
  let head = 0
  while (head < most && body[head] === now[head]) head++
  let tail = 0
  while (tail < most && body[body.length - 1 - tail] === now[now.length - 1 - tail]) tail++
  const edited = body.length - tail
  const moved = now.length - body.length
  let from = under.start
  let to = spanEnd <= head ? spanEnd : shown.end
  if (shown.end > head) {
    if (shown.start < edited) return { value: now, start: now.length, end: now.length }
    from = (under.start >= edited ? under.start : shown.start) + moved
    to = spanEnd + moved
  }
  const replaced = under.value.slice(under.start, under.end)
  return { value: now.slice(0, from) + replaced + now.slice(to), start: from, end: from + replaced.length }
}

/** Names the speaker may say that a speech model would not know: workspaces, repos and the open workspace's sessions, newest first. */
export function dictationHints(state: Pick<RootState, 'workspaces' | 'runs' | 'route' | 'activeWorkspace'>): string[] {
  const routed = state.route.params.runId ? state.runs[state.route.params.runId]?.workspace_id : state.route.params.workspaceId
  const workspaceID = routed ?? state.activeWorkspace
  const runs = Object.values(state.runs)
    .filter((run) => run.workspace_id === workspaceID && !run.archived_at)
    .sort((a, b) => b.created_at.localeCompare(a.created_at))
  const origin = state.workspaces[workspaceID]?.origin?.replace(/\.git$/, '').split(/[/:]/).pop()
  const names = [
    ...Object.values(state.workspaces).map((workspace) => workspace.name),
    origin ?? '',
    ...runs.flatMap((run) => (run.repos ?? []).map((repo) => repo.name)),
    ...runs.map((run) => run.child_purpose ?? run.title ?? ''),
  ]
  const encoder = new TextEncoder()
  const fits = (name: string) => name !== '' && encoder.encode(name).length <= maxHintBytes
  return [...new Set(names.map((name) => name.trim()).filter(fits))].slice(0, maxHints)
}
