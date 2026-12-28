import { useState } from 'react'
import { Undo2 } from '@/components/icons'
import { Button } from '@/components/ui/button'
import { api } from '@/lib/api'
import { errorSentence } from '@/lib/format'
import { useStore } from '@/store'

/** One memory write or retire by the Assistant, as the server's `screen` item of kind `memory` carries it. */
export interface MemoryChipFacts {
  entry_id: string
  path: string
  version: number
  state: 'active' | 'retired' | 'quarantined'
}

const undoneKept = 200

/** Kept per member, so a shared browser holds no other member's entry ids. */
const undoneKey = (member: string | undefined) => `cloudfield.memory.undone.${member ?? ''}`

function undoneIDs(member: string | undefined): string[] {
  try {
    const stored: unknown = JSON.parse(localStorage.getItem(undoneKey(member)) ?? '[]')
    return Array.isArray(stored) ? stored.filter((id): id is string => typeof id === 'string') : []
  } catch {
    return []
  }
}

function markUndone(member: string | undefined, id: string) {
  try {
    localStorage.setItem(undoneKey(member), JSON.stringify([...undoneIDs(member).filter((kept) => kept !== id), id].slice(-undoneKept)))
  } catch {
    // Without storage the chip still says Undone until it remounts.
  }
}

function sentence({ path, version, state }: MemoryChipFacts) {
  const name = <span className="font-mono">{path}</span>
  if (state === 'quarantined')
    return <>Kept apart for your review: {name}. It was written after reading text from teammates or from outside your team, so it is not used until you keep it.</>
  if (state === 'retired') return <>Retired from memory: {name}</>
  if (version > 1) return <>Updated in memory: {name}, version {version}</>
  return <>Saved to memory: {name}</>
}

/** The chip under a memory write: what was saved, with Undo, and Review for an entry kept apart. A rule's words change only on Rules, so they get no Undo. */
export function MemoryChip({ memory }: { memory: MemoryChipFacts }) {
  const member = useStore((s) => s.info?.member?.id)
  const navigate = useStore((s) => s.navigate)
  const undoneID = `${memory.entry_id}@${memory.version}`
  const [state, setState] = useState<{ kind: 'idle' } | { kind: 'busy' } | { kind: 'undone' } | { kind: 'failed'; error: string }>(() =>
    undoneIDs(member).includes(undoneID) ? { kind: 'undone' } : { kind: 'idle' },
  )
  return (
    <div className="flex min-w-0 flex-col gap-1">
      <p className="min-w-0 text-ui-sm break-words">{sentence(memory)}</p>
      <div className="flex min-w-0 flex-wrap items-center gap-2">
        {memory.state === 'quarantined' && (
          <Button variant="secondary" size="sm" onClick={() => navigate('settings', { section: 'memory', entry: ':quarantined' })}>
            Review
          </Button>
        )}
        {memory.path.startsWith('rules/') ? null : state.kind === 'undone' ? (
          <span role="status" className="text-ui-sm text-muted">
            Undone
          </span>
        ) : (
          <Button
            variant="secondary"
            size="sm"
            disabled={state.kind === 'busy'}
            onClick={() => {
              setState({ kind: 'busy' })
              api.assistantMemoryUndo({ id: memory.entry_id, version: memory.version }).then(
                () => {
                  markUndone(member, undoneID)
                  setState({ kind: 'undone' })
                },
                (err: unknown) => setState({ kind: 'failed', error: errorSentence(err) }),
              )
            }}
          >
            <Undo2 aria-hidden />
            Undo
          </Button>
        )}
        {state.kind === 'failed' && (
          <span role="alert" className="min-w-0 text-ui-sm break-words text-state-failed">
            {state.error}
          </span>
        )}
      </div>
    </div>
  )
}
