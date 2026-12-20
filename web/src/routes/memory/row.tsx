import { memo, useState } from 'react'
import { BookMarked, ClipboardCheck, Pin, ScrollText, SlidersHorizontal, TriangleAlert } from '@/components/icons'
import { AgentGlyph } from '@/components/ui/agent-glyph'
import { Avatar } from '@/components/ui/avatar'
import { Badge } from '@/components/ui/badge'
import { Button } from '@/components/ui/button'
import { CardControls, CardTitle } from '@/components/ui/card'
import { RelativeTime } from '@/components/ui/relative-time'
import type { MemoryItem, MemoryKind } from '@/lib/types'
import { cn } from '@/lib/utils'
import { mayChange, mayPinForSelf, sourceWords, superseded } from '@/routes/memory/model'
import { useStore } from '@/store'
import { useSelf } from '@/store/hooks'

export const kindIcons: Record<MemoryKind, typeof BookMarked> = {
  convention: BookMarked,
  decision: ClipboardCheck,
  gotcha: TriangleAlert,
  preference: SlidersHorizontal,
  outcome: ScrollText,
}

/** "you" for the signed-in member, else the name the note carries. */
export function useName(id: string | undefined, name: string | undefined, fallback: string): string {
  const self = useStore((s) => s.info?.member.id)
  return id && id === self ? 'you' : name || fallback
}

/** The pull request a note cites, as a tag: "PR #208 open". */
export function PRTag({ item }: { item: MemoryItem }) {
  if (!item.pr_url) return null
  return <Badge className="max-w-40">{item.pr_number ? `PR #${item.pr_number}` : 'Pull request'}{item.pr_state && ` ${item.pr_state}`}</Badge>
}

export const pinLabel = (item: MemoryItem) => (item.pinned_at ? 'Unpin' : item.scope === 'member' ? 'Pin for your new sessions' : 'Pin for every new session')

/**
 * One note on one line: its kind (left out inside a kind's fold), title, PR
 * and Superseded tags, where it came from, its author and age, and a visible
 * pin. The whole row opens the note.
 */
export const NoteRow = memo(function NoteRow({
  item,
  agents,
  canWrite,
  selected,
  showKind,
  onOpen,
  onPin,
}: {
  item: MemoryItem
  agents: Record<string, string>
  canWrite: boolean
  selected: boolean
  showKind: boolean
  onOpen: (item: MemoryItem) => void
  onPin: (item: MemoryItem) => Promise<void>
}) {
  const [pinning, setPinning] = useState(false)
  const self = useSelf(item.workspace_id)
  const mergedInto = useStore((s) => s.mergedInto)
  const color = useStore((s) => (item.author_id ? s.members[mergedInto[item.author_id] ?? item.author_id]?.color : undefined))
  const who = useName(item.author_id, item.author_name, 'an unknown member')
  const selfName = useStore((s) => s.info?.member.display_name)
  const replaced = superseded(item)
  const pinned = Boolean(item.pinned_at)
  const KindIcon = kindIcons[item.kind]
  const pinnable = canWrite && mayChange(item, self, mergedInto) && !replaced && (pinned || item.scope !== 'member' || mayPinForSelf(item, self, mergedInto))

  const togglePin = async () => {
    setPinning(true)
    try {
      await onPin(item)
    } finally {
      setPinning(false)
    }
  }

  return (
    <article
      data-selected={selected || undefined}
      className={cn(
        'group/row relative flex h-(--row-height) min-w-0 items-center gap-2 rounded-control pr-0.5 pl-2.5 coarse:h-11',
        'transition-colors duration-hover motion-reduce:transition-none',
        selected ? 'bg-selection' : 'hover:bg-hover',
      )}
    >
      {showKind && <KindIcon aria-hidden className="size-3.5 shrink-0 text-icon-faint" />}
      <span className="flex min-w-0 flex-1 items-center gap-2">
        <CardTitle
          onOpen={() => onOpen(item)}
          className={cn(
            'line-clamp-1 font-normal break-all after:rounded-control',
            replaced ? 'text-muted' : 'text-text',
            selected && 'font-medium',
          )}
        >
          {item.title}
        </CardTitle>
        <PRTag item={item} />
        {replaced && <Badge>Superseded</Badge>}
      </span>
      <span className="flex w-40 shrink-0 items-center gap-1.5 text-ui-sm text-muted @max-2xl/notes:hidden">
        {item.source === 'agent' && item.harness && <AgentGlyph agent={item.harness} className="size-3.25 shrink-0 text-muted" />}
        <span className="truncate">{sourceWords(item, who, agents)}</span>
      </span>
      <Avatar name={who === 'you' ? selfName ?? 'You' : who} color={color} className="@max-md/notes:hidden" />
      <RelativeTime at={item.created_at} compact className="w-8 shrink-0 text-right text-ui-sm text-icon-faint tabular-nums group-hover/row:text-muted group-data-selected/row:text-muted" />
      <CardControls className="size-6 shrink-0 justify-center coarse:size-11">
        {pinnable ? (
          <Button variant="ghost" size="icon-sm" label={pinLabel(item)} disabled={pinning} onClick={() => void togglePin()}
            className={cn(pinned ? 'text-text' : 'text-icon-faint group-hover/row:text-muted group-data-selected/row:text-muted')}>
            <Pin className={cn('transition-[fill] duration-hover motion-reduce:transition-none', pinned && 'fill-current')} />
          </Button>
        ) : pinned && <Pin role="img" aria-label="Pinned" className="size-3.5 fill-current text-muted" />}
      </CardControls>
    </article>
  )
})
