import { useShallow } from 'zustand/react/shallow'
import { Layers2 } from '@/components/icons'
import { registerSlot, type CardSlotProps } from '@/components/slots'
import { Button } from '@/components/ui/button'
import { Popover, PopoverContent, PopoverTrigger } from '@/components/ui/popover'
import { memberName } from '@/lib/member-name'
import { runLabel } from '@/lib/status'
import { overlapFileCount, workingBranch, type OverlapPeer } from '@/lib/types'
import { OverlapTable } from '@/routes/board/overlaps/overlap-table'
import { useOverlaps } from '@/routes/board/overlaps/use-overlaps'
import { useStore } from '@/store'
import { isTerminal, type RunRecord } from '@/store/runs'

function Peer({ run, peer, shown }: CardSlotProps & { peer: OverlapPeer; shown: number }) {
  const other = useStore((s) => s.runs[peer.run_id])
  const who = useStore((s) => memberName(s, other?.member_id ?? peer.member_id))
  if (!other) return null
  const count = overlapFileCount(peer)
  const branch = workingBranch(other)
  const base = other.base_branch
  return (
    <li className="grid min-w-0 gap-0.5 py-2 last:pb-0">
      <p className="truncate font-medium">{who} <span className="font-normal text-icon-faint">/</span> {runLabel(other)}</p>
      <p className="break-all text-muted">
        <span className="font-code">{branch === 'HEAD' ? 'Detached HEAD' : branch}</span>
        {base && <> from <span className="font-code">{base}</span>{base !== run.base_branch && ', a different base'}</>}
      </p>
      {count > shown && <p className="text-muted">Showing {shown} of {count} shared files</p>}
    </li>
  )
}

function SharedFiles({ run, peers }: CardSlotProps & { peers: OverlapPeer[] }) {
  const { grid } = useOverlaps(run.workspace_id, '', run.id)
  const names = useStore(useShallow((s) => Object.fromEntries(grid.sessions.map((other) => [other.id, memberName(s, other.member_id)]))))
  const navigate = useStore((s) => s.navigate)
  const openOverlaps = useStore((s) => s.openOverlaps)
  const shared = (peer: string) => grid.files.filter((file) => run.id in file.edits && peer in file.edits).length
  const open = (path: string, other: RunRecord) => navigate('run', { runId: other.id, view: 'changes', file: path })
  return (
    <>
      <p className="font-medium">Shared files</p>
      <p className="text-muted">Pick a mark to open the file in that session’s Changes.</p>
      <div className="overflow-clip rounded-panel ring-1 ring-seam ring-inset">
        <OverlapTable
          label="Shared files by session"
          files={grid.files}
          columns={grid.sessions.map((other) => ({ key: other.id, runs: [other] }))}
          head={(other) => (other.id === run.id ? 'This session' : undefined)}
          onEdit={open}
          editLabel={(path, other) => `Open ${path} in ${other.id === run.id ? 'this session' : names[other.id] ?? other.member_id}’s changes`}
        />
      </div>
      <ul className="divide-y divide-seam">
        {peers.map((peer) => <Peer key={peer.run_id} run={run} peer={peer} shown={shared(peer.run_id)} />)}
      </ul>
      <Button variant="link" size="sm" className="self-start" onClick={() => openOverlaps(run.workspace_id, grid.files[0]?.path)}>
        Open in Overlaps
      </Button>
    </>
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
          <Layers2 aria-hidden />
          <span>{peers.length} <span className={compact ? 'sr-only' : '@max-[24rem]:sr-only'}>{peers.length === 1 ? 'overlap' : 'overlaps'}</span></span>
        </Button>
      </PopoverTrigger>
      <PopoverContent aria-label="Shared files" className="flex w-max max-w-[min(640px,calc(100vw-16px))] min-w-90 flex-col gap-2 text-ui-sm">
        <SharedFiles run={run} peers={peers} />
      </PopoverContent>
    </Popover>
  )
}

registerSlot('card:meta', 'conflict', ConflictChips)
