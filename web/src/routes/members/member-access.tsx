import { useId, useState } from 'react'
import { Checkbox } from '@/components/ui/checkbox'
import { Button } from '@/components/ui/button'
import { Callout } from '@/components/ui/callout'
import { Dialog, DialogContent, DialogDescription, DialogFooter, DialogHeader, DialogTitle } from '@/components/ui/dialog'
import type { Api } from '@/lib/api'
import { message } from '@/lib/format'
import { useReturnFocus } from '@/lib/hooks'
import type { Member, WorkspaceAccess } from '@/lib/types'
import { administered } from '@/routes/members/workspace-picker'
import { useStore } from '@/store'
import { useSelfRole } from '@/store/hooks'

/** Which of the viewer's workspaces one member may use, each change saved at once. */
export function MemberAccessDialog({ client, member, access, onChanged, onClose }: {
  client: Api
  member: Member
  access: Record<string, WorkspaceAccess>
  onChanged: (workspaceID: string) => Promise<void>
  onClose: () => void
}) {
  const workspaces = administered(useStore((s) => s.workspaces), useSelfRole())
  const [busy, setBusy] = useState<ReadonlySet<string>>(new Set())
  const [error, setError] = useState<string | null>(null)
  const returnFocus = useReturnFocus()
  const id = useId()

  const turn = async (workspaceID: string, on: boolean) => {
    setBusy((ids) => new Set(ids).add(workspaceID))
    setError(null)
    try {
      await (on ? client.workspaceAccessGrant(workspaceID, [member.id]) : client.workspaceAccessRevoke(workspaceID, member.id))
      await onChanged(workspaceID)
    } catch (err) {
      setError(message(err))
    } finally {
      setBusy((ids) => new Set([...ids].filter((w) => w !== workspaceID)))
    }
  }

  return (
    <Dialog open onOpenChange={(open) => !open && onClose()}>
      <DialogContent className="sm:max-w-md" {...returnFocus}>
        <DialogHeader>
          <DialogTitle>Access of {member.display_name}</DialogTitle>
          <DialogDescription>Tick each workspace {member.display_name} may use. Each change is saved at once.</DialogDescription>
        </DialogHeader>
        {error && <Callout tone="failed" role="alert">{error}</Callout>}
        <ul aria-label="Workspaces" className="flex max-h-80 min-w-0 flex-col overflow-y-auto rounded-control border border-seam py-1">
          {workspaces.map((workspace) => {
            const list = access[workspace.id]
            const owner = list?.owner_member_id === member.id
            const granted = owner || !!list?.grants.some((g) => g.member_id === member.id)
            return (
              <li key={workspace.id}>
                <label htmlFor={`${id}-${workspace.id}`} className="flex min-h-8 min-w-0 cursor-pointer items-center gap-2.5 px-2.5 text-ui text-text transition-colors hover:bg-hover motion-reduce:transition-none coarse:min-h-11">
                  <Checkbox
                    id={`${id}-${workspace.id}`}
                    checked={granted}
                    disabled={!list || owner || busy.has(workspace.id)}
                    onCheckedChange={(checked) => void turn(workspace.id, checked === true)}
                  />
                  <span className="min-w-0 flex-1 truncate">{workspace.name}</span>
                  {owner && <span className="text-ui-sm text-muted">Owner</span>}
                </label>
              </li>
            )
          })}
        </ul>
        <DialogFooter>
          <Button variant="secondary" onClick={onClose}>Done</Button>
        </DialogFooter>
      </DialogContent>
    </Dialog>
  )
}
