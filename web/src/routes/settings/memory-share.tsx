import { useId, useState } from 'react'
import { Badge } from '@/components/ui/badge'
import { Button } from '@/components/ui/button'
import { Callout } from '@/components/ui/callout'
import { Radio, RadioGroup } from '@/components/ui/radio'
import { errorSentence } from '@/lib/format'
import type { MemoryEntry, MemoryShare } from '@/lib/memory-types'
import { cn } from '@/lib/utils'
import { PeerPreview } from '@/routes/settings/peer-preview'
import { useStore } from '@/store'
import { useCapability } from '@/store/hooks'

const names: Record<MemoryShare, string> = { private: 'Private', mine: 'Mine', shareable: 'Shareable' }

/** Why an option cannot be chosen for this entry, or undefined. The folder decides Private. */
export function unavailable(e: MemoryEntry, option: MemoryShare): string | undefined {
  const inPrivate = e.kind === 'private'
  if (option === 'private') return inPrivate ? undefined : 'only notes in Private are private. Write a new entry there.'
  if (inPrivate) return 'notes in Private stay private. Write it as a new entry to share it.'
  if (option === 'mine') return undefined
  if (e.state === 'quarantined') return 'quarantined entries cannot be shared.'
  if (e.touched_private) return 'written after reading a private note, so it cannot be shared.'
  if (e.person_only) return 'comes from a question only you may answer, so it cannot be shared.'
  if (!e.workspace_id) return 'applies to all your workspaces, so it cannot be shared.'
  return undefined
}

function who(option: MemoryShare, workspace: string, lookups: boolean): string {
  if (option === 'private') return 'Only you, and your Assistant in your own conversation. Never in a wake, a lookup or an export unless you tick it.'
  if (option === 'mine') return 'You and your Assistant.'
  return `Also a teammate's Assistant, when it asks about your work in ${workspace}.${lookups ? '' : " No teammate's Assistant asks yet."}`
}

/** Who can read the entry: each option says who before anything is chosen; one that cannot be chosen says why. A choice saves at once. */
export function ShareControl({ entry, workspace, lookups, preview, readOnly, onShare }: {
  entry: MemoryEntry
  workspace: string
  /** A teammate's Assistant can ask (release T's lookups are served). */
  lookups: boolean
  preview?: boolean
  readOnly: boolean
  onShare: (share: Exclude<MemoryShare, 'private'>) => Promise<void>
}) {
  const id = useId()
  const cap = useCapability()
  const team = useStore((s) => s.info?.features?.includes('assistant-team'))
  const [shown, setShown] = useState<MemoryShare | null>(null)
  const [saving, setSaving] = useState(false)
  const [error, setError] = useState<string | null>(null)
  const value = shown ?? entry.share
  const previewWorkspace = preview && !unavailable(entry, 'shareable') && entry.workspace_id
  const peerPreview = previewWorkspace && !saving && (
    <PeerPreview key={previewWorkspace} workspaceID={previewWorkspace} workspace={workspace} id={entry.id} version={entry.version} />
  )
  const choose = async (next: string) => {
    if (next === value || next === 'private') return
    setShown(next as MemoryShare)
    setError(null)
    setSaving(true)
    try {
      await onShare(next as Exclude<MemoryShare, 'private'>)
    } catch (err) {
      setError(errorSentence(err))
    } finally {
      setShown(null)
      setSaving(false)
    }
  }
  if (readOnly) {
    const sharedDecision = entry.kind === 'decision' && entry.state === 'active' && entry.share === 'shareable'
    return (
      <>
        <p className="flex items-center gap-2 text-ui text-text">
          Who can read it<Badge>{names[entry.share]}</Badge>
          {sharedDecision && team && cap.hasMethod('assistant.memory.share') && (
            <Button size="sm" variant="secondary" hint={who('mine', workspace, lookups)} disabled={saving} onClick={() => void choose('mine')}>{names.mine}</Button>
          )}
        </p>
        {sharedDecision && peerPreview}
        {error && <Callout tone="failed" role="alert">{error}</Callout>}
      </>
    )
  }
  return (
    <div className="flex flex-col gap-1">
      <p id={id} className="pb-1 text-ui font-medium text-text">Who can read it</p>
      <RadioGroup aria-labelledby={id} value={value} onValueChange={(next) => void choose(next)} disabled={saving} className="gap-0">
        {(['private', 'mine', 'shareable'] as const).map((option) => {
          const reason = unavailable(entry, option)
          const line = `${id}-${option}`
          return (
            <label key={option} className={cn('flex min-h-11 items-start gap-2.5 rounded-control px-2 py-1.5', reason ? 'cursor-not-allowed' : 'cursor-pointer hover:bg-hover')}>
              <Radio value={option} disabled={reason !== undefined} aria-labelledby={`${line}-name`} aria-describedby={line} className="mt-0.5" />
              <span className="flex min-w-0 flex-col">
                <span id={`${line}-name`} className={cn('text-ui', reason ? 'text-muted' : 'text-text')}>{names[option]}</span>
                <span id={line} className="text-ui-sm text-muted">{reason ? `Unavailable: ${reason}` : who(option, workspace, lookups)}</span>
              </span>
            </label>
          )
        })}
      </RadioGroup>
      {peerPreview}
      {error && <Callout tone="failed" role="alert">{error}</Callout>}
    </div>
  )
}
