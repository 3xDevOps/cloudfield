import { useState } from 'react'
import { Button } from '@/components/ui/button'
import { Callout } from '@/components/ui/callout'
import { Dialog, DialogContent, DialogDescription, DialogFooter, DialogHeader, DialogTitle } from '@/components/ui/dialog'
import type { Api } from '@/lib/api'
import { message } from '@/lib/format'
import { useReturnFocus } from '@/lib/hooks'
import type { Member, WorkspaceAccess } from '@/lib/types'
import { administered, WorkspacePicker } from '@/routes/members/workspace-picker'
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
  const owns = (workspaceID: string) => access[workspaceID]?.owner_member_id === member.id
  const granted = workspaces
    .filter((w) => owns(w.id) || access[w.id]?.grants.some((g) => g.member_id === member.id))
    .map((w) => w.id)
  const locked = (workspaceID: string) => !access[workspaceID] || owns(workspaceID) || busy.has(workspaceID)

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

  const change = (picked: string[]) => {
    for (const w of workspaces) {
      const on = picked.includes(w.id)
      if (!locked(w.id) && on !== granted.includes(w.id)) void turn(w.id, on)
    }
  }

  return (
    <Dialog open onOpenChange={(open) => !open && onClose()}>
      <DialogContent className="sm:max-w-md" {...returnFocus}>
        <DialogHeader>
          <DialogTitle>{member.display_name}&apos;s workspaces</DialogTitle>
          <DialogDescription>Check each workspace {member.display_name} can use. Each change is saved at once.</DialogDescription>
        </DialogHeader>
        {error && <Callout tone="failed" role="alert">{error}</Callout>}
        <WorkspacePicker
          workspaces={workspaces}
          picked={granted}
          locked={locked}
          tag={(id) => owns(id) && <span className="text-ui-sm text-muted">Owner</span>}
          onChange={change}
        />
        <DialogFooter>
          <Button variant="secondary" onClick={onClose}>Done</Button>
        </DialogFooter>
      </DialogContent>
    </Dialog>
  )
}
