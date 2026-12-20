import { useShallow } from 'zustand/react/shallow'
import { Users } from '@/components/icons'
import { registerSlot, type CardSlotProps } from '@/components/slots'
import { Button } from '@/components/ui/button'
import { Popover, PopoverContent, PopoverTrigger } from '@/components/ui/popover'
import { memberName } from '@/lib/member-name'
import { runLabel } from '@/lib/status'
import { overlapFileCount, workingBranch, type OverlapPeer } from '@/lib/types'
import { useStore } from '@/store'
import { isTerminal } from '@/store/runs'

function SharedFiles({ run, peer }: CardSlotProps & { peer: OverlapPeer }) {
  const other = useStore((s) => s.runs[peer.run_id])
  const who = useStore((s) => memberName(s, other?.member_id ?? peer.member_id))
  const navigate = useStore((s) => s.navigate)
  if (!other) return null
  const count = overlapFileCount(peer)
  const branch = workingBranch(other)
  const base = other.base_branch
  return (
    <li className="grid min-w-0 gap-0.5 py-2 last:pb-0">
      <p className="truncate font-medium">{who} <span className="font-normal text-icon-faint">/</span> {runLabel(other)}</p>
      <p className="break-all text-muted">
        <span className="font-code">{branch === 'HEAD' ? 'Detached HEAD' : branch}</span>
        {base && <>, {base === run.base_branch ? 'same base' : 'base'} <span className="font-code">{base}</span></>}
      </p>
      {peer.files.map((path) => (
        <Button
          key={path}
          variant="ghost"
          size="sm"
          className="h-auto min-h-6 min-w-0 justify-start px-1 text-left font-code break-all whitespace-normal text-accent coarse:h-auto coarse:min-h-11 coarse:px-0"
          aria-label={`Open ${path} in ${who}’s changes`}
          onClick={() => navigate('run', { runId: peer.run_id, view: 'changes', file: path })}
        >
          {path}
        </Button>
      ))}
      {count > peer.files.length && <p className="text-muted">Showing {peer.files.length} of {count} shared files</p>}
    </li>
  )
}

export function ConflictChips({ run, compact, toolbar }: CardSlotProps & { toolbar?: boolean }) {
  // A handoff, loss of access or completion can arrive before the next overlap event.
  const peers = useStore(useShallow((s) => s.overlaps[run.id]?.filter(({ run_id }) => {
    const other = s.runs[run_id]
    return other?.workspace_id === run.workspace_id && !isTerminal(other.status)
  })))
  if (!peers?.length || isTerminal(run.status)) return null
  const label = `Files also changed by ${peers.length} other session${peers.length === 1 ? '' : 's'}`
  return (
    <Popover>
      <PopoverTrigger asChild>
        <Button variant={toolbar ? 'ghost' : 'link'} size={toolbar ? 'header' : 'sm'} className={toolbar ? 'font-normal' : undefined} hint={label}>
          <Users aria-hidden />
          <span>{peers.length} <span className={compact ? 'sr-only' : 'max-md:sr-only'}>{peers.length === 1 ? 'overlap' : 'overlaps'}</span></span>
        </Button>
      </PopoverTrigger>
      <PopoverContent aria-label="Shared files" className="text-ui-sm">
        <p className="font-medium">Shared files</p>
        <p className="text-muted">Edits to the same file can merge cleanly. Open a file to compare the other session’s changes.</p>
        <ul className="divide-y divide-seam">
          {peers.map((peer) => <SharedFiles key={peer.run_id} run={run} peer={peer} />)}
        </ul>
      </PopoverContent>
    </Popover>
  )
}

registerSlot('card:meta', 'conflict', ConflictChips)
