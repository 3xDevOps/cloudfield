import { memo, useState } from 'react'
import { BookMarked, ClipboardCheck, Pencil, Pin, PinOff, ScrollText, SlidersHorizontal, Trash2, TriangleAlert } from '@/components/icons'
import { Badge } from '@/components/ui/badge'
import { Button } from '@/components/ui/button'
import { CardControls, CardTitle } from '@/components/ui/card'
import { RelativeTime } from '@/components/ui/relative-time'
import { IconSwap } from '@/components/ui/text-swap'
import type { MemoryItem } from '@/lib/types'
import { cn } from '@/lib/utils'
import { kindLabel, mayChange, mayPinForSelf, sourceLabel, superseded } from '@/routes/memory/model'
import { Byline, PinBadge, PRLink, RunLink } from '@/routes/memory/note'
import { useStore } from '@/store'
import { useSelf } from '@/store/hooks'

const kindIcons = {
  convention: BookMarked,
  decision: ClipboardCheck,
  gotcha: TriangleAlert,
  preference: SlidersHorizontal,
  outcome: ScrollText,
}

export const NoteRow = memo(function NoteRow({
  item,
  agents,
  canWrite,
  onOpen,
  onLook,
  onPin,
  onReplace,
  onRemove,
}: {
  item: MemoryItem
  agents: Record<string, string>
  canWrite: boolean
  onOpen: (item: MemoryItem) => void
  onLook: (item: MemoryItem | null) => void
  onPin: (item: MemoryItem) => Promise<void>
  onReplace: (item: MemoryItem) => void
  onRemove: (item: MemoryItem) => void
}) {
  const [pinning, setPinning] = useState(false)
  const self = useSelf(item.workspace_id)
  const mergedInto = useStore((s) => s.mergedInto)
  const writable = canWrite && mayChange(item, self, mergedInto)
  const replaced = superseded(item)
  const pinned = Boolean(item.pinned_at)
  const KindIcon = kindIcons[item.kind]
  const newline = item.body.indexOf('\n')
  const preview = newline < 0 ? '' : item.body.slice(newline + 1).trim()
  const pinLabel = pinned ? 'Unpin' : item.scope === 'member' ? 'Pin for your new sessions' : 'Pin for every new session'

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
      onPointerEnter={(e) => e.pointerType !== 'touch' && onLook(item)}
      onPointerLeave={() => onLook(null)}
      onFocus={() => onLook(item)}
      onBlur={(e) => !e.currentTarget.contains(e.relatedTarget as Node | null) && onLook(null)}
      className={cn(
        'group/row relative flex min-w-0 items-start gap-2.5 rounded-control px-2.5 py-3',
        'transition-colors duration-hover motion-reduce:transition-none hover:bg-hover focus-within:bg-hover',
      )}
    >
      <KindIcon aria-hidden className="mt-0.5 size-4 shrink-0 text-muted max-sm:hidden" />
      <div className="flex min-w-0 flex-1 flex-col gap-1">
        <CardTitle onOpen={() => onOpen(item)} className={cn('text-prose after:rounded-control', replaced && 'text-muted')}>
          {item.title}
        </CardTitle>
        {preview && <p className="truncate text-ui text-muted">{preview}</p>}
        <div className="flex min-w-0 flex-wrap items-center gap-x-1.5 gap-y-1 text-ui-sm text-muted">
          <span className="min-w-0 truncate">
            {kindLabel[item.kind]} · {sourceLabel[item.source]} · <Byline item={item} agents={agents} />
          </span>
          {item.pr_url ? (
            <CardControls className="max-sm:hidden"><PRLink item={item} className="truncate" /></CardControls>
          ) : item.run_id && (
            <CardControls className="max-w-60 max-sm:hidden"><RunLink id={item.run_id} className="block min-w-0 shrink truncate" /></CardControls>
          )}
          <span className="inline-flex shrink-0 items-center gap-1.5 tabular-nums">
            <span aria-hidden>·</span>
            <RelativeTime at={item.created_at} compact />
          </span>
          {pinned && <PinBadge item={item} />}
          {replaced && <Badge tone="closed">Superseded</Badge>}
        </div>
      </div>
      {writable && (
        <CardControls className="shrink-0 gap-1">
          {!replaced && (pinned || item.scope !== 'member' || mayPinForSelf(item, self, mergedInto)) && (
            <Button variant="ghost" size="icon" label={pinLabel} disabled={pinning} onClick={() => void togglePin()}>
              <IconSwap swapped={pinned} from={<Pin />} to={<PinOff />} />
            </Button>
          )}
          <span className="flex gap-1 opacity-0 transition-opacity duration-100 motion-reduce:transition-none group-hover/row:opacity-100 group-focus-within/row:opacity-100 coarse:hidden">
            {!replaced && (
              <Button variant="ghost" size="icon" label="Replace" onClick={() => onReplace(item)}>
                <Pencil />
              </Button>
            )}
            <Button variant="ghost" size="icon" label="Remove" className="hover:not-aria-disabled:text-state-failed" onClick={() => onRemove(item)}>
              <Trash2 />
            </Button>
          </span>
        </CardControls>
      )}
    </article>
  )
})
