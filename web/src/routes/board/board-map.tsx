import { useEffect, useMemo, useState, type ReactNode } from 'react'
import { Button } from '@/components/ui/button'
import { Callout } from '@/components/ui/callout'
import { Label } from '@/components/ui/label'
import { Select, SelectContent, SelectItem, SelectTrigger, SelectValue } from '@/components/ui/select'
import { Switch } from '@/components/ui/switch'
import { useDelayed } from '@/lib/hooks'
import type { MergeProposal } from '@/lib/types'
import { runKey, runParents, unreadUnder } from '@/routes/board/map-layout'
import { OwnerHidden } from '@/routes/board/empty-board'
import { RunMap } from '@/routes/board/run-map'
import { quietToggle } from '@/routes/board/summary'
import { useMapRuns } from '@/routes/board/selectors'
import { useStore } from '@/store'
import { useOwnerFilter, useStateContext } from '@/store/hooks'
import { useOlderRuns, useSubsessions } from '@/store/run-history'
import { hiddenByOwner } from '@/store/selectors'

export function BoardMap({ agentNames, merges, notices }: { agentNames: Record<string, string>; merges: MergeProposal[]; notices: ReactNode }) {
  const workspace = useStore((s) => s.activeWorkspace)
  const workspaceName = useStore((s) => s.workspaces[s.activeWorkspace]?.name ?? s.activeWorkspace)
  const allWorkspaces = useStore((s) => s.boardMapAllWorkspaces)
  const setAllWorkspaces = useStore((s) => s.setBoardMapAllWorkspaces)
  const owner = useOwnerFilter()
  const ctx = useStateContext()
  const hydrated = useStore((s) => s.hydrated)
  const error = useStore((s) => (s.hydrated ? null : s.hydrationError))
  const dead = useStore((s) => s.streamDead)
  const scope = allWorkspaces ? '' : workspace
  const { cards, archivedCards } = useMapRuns(scope)
  const [showArchived, setShowArchived] = useState(false)
  useEffect(() => { setShowArchived(false) }, [scope])
  const olderFinished = useOlderRuns(scope, false)
  const olderArchived = useOlderRuns(scope, true, showArchived)
  const older = showArchived ? olderArchived : olderFinished
  const archivedCount = archivedCards.length + olderArchived.left
  useEffect(() => { if (!archivedCount) setShowArchived(false) }, [archivedCount])
  const total = cards.length + archivedCount
  const loading = useDelayed(!hydrated && error === null && total === 0)
  const visible = useMemo(
    () => (showArchived ? [...cards.filter((card) => card.group !== 'finished'), ...archivedCards] : cards),
    [showArchived, cards, archivedCards],
  )
  // A family shows the subsessions the store holds: the newest page of the rest is read with the map, across the families in view.
  const families = useMemo(() => {
    const parents = runParents(visible)
    return visible.filter((card) => unreadUnder(card) > 0 && !parents.has(runKey(card))).map((card) => card.run.id)
  }, [visible])
  useSubsessions(families, true)
  // In the Filters popover the select has its label above it; inline its name is its own.
  const scopeControl = (popover: boolean) => (
    <Select value={scope ? 'workspace' : 'all'} onValueChange={(value) => setAllWorkspaces(value === 'all')}>
      <SelectTrigger id={popover ? 'map-scope' : undefined} aria-label={popover ? undefined : 'Map workspace scope'} className={popover ? 'w-full' : 'h-7 w-40'}><SelectValue /></SelectTrigger>
      <SelectContent>
        {workspace && <SelectItem value="workspace">{workspaceName}</SelectItem>}
        <SelectItem value="all">All workspaces</SelectItem>
      </SelectContent>
    </Select>
  )

  return (
    <RunMap
      cards={visible}
      failedLeft={older.failed}
      scope={JSON.stringify([scope, owner, showArchived])}
      agentNames={agentNames}
      merges={merges}
      notices={notices}
      empty={error !== null && total === 0 ? (
        <div className="p-4"><Callout role="alert" tone="failed" title="Cannot reach the server">{dead ? error : 'Retrying.'}</Callout></div>
      ) : loading ? <p role="status" className="p-4 text-ui-sm text-muted">Loading sessions…</p> : older.left + archivedCount === 0 && hiddenByOwner({ workspace: scope, owner, ctx }) ? <OwnerHidden /> : undefined}
      options={(
        <>
          {older.left > 0 && (
            <Button variant="ghost" size="sm" className={quietToggle} busy={older.reading} onClick={older.more}>Show older ({older.left})</Button>
          )}
          {(archivedCount > 0 || showArchived) && (
            <Button variant="ghost" size="sm" className={quietToggle} aria-pressed={showArchived} onClick={() => setShowArchived(!showArchived)}>
              {showArchived ? 'Back to Finished' : `Show archived (${archivedCount})`}
            </Button>
          )}
          {scopeControl(false)}
        </>
      )}
      filters={{
        label: 'Map filters',
        on: Number(allWorkspaces) + Number(showArchived),
        onReset: () => {
          setAllWorkspaces(false)
          setShowArchived(false)
        },
        content: (
          <>
            <div className="flex flex-col gap-1">
              <Label htmlFor="map-scope">Workspace</Label>
              {scopeControl(true)}
            </div>
            {(archivedCount > 0 || showArchived) && (
              <div className="flex min-h-11 items-center justify-between gap-3">
                <Label htmlFor="map-archived">Archived ({archivedCount})</Label>
                <Switch id="map-archived" checked={showArchived} onCheckedChange={setShowArchived} />
              </div>
            )}
            {older.left > 0 && (
              <Button variant="secondary" size="sm" className="self-start" busy={older.reading} onClick={older.more}>Show older ({older.left})</Button>
            )}
          </>
        ),
      }}
    />
  )
}
