import { useId } from 'react'
import { Button } from '@/components/ui/button'
import { Checkbox } from '@/components/ui/checkbox'
import { isAdminRole } from '@/lib/permissions'
import type { Member, Workspace } from '@/lib/types'

/** Workspaces the caller administers. A server that reports no role leaves the server role to decide. */
export function administered(workspaces: Record<string, Workspace>, selfRole: Member['role'] | null): Workspace[] {
  return Object.values(workspaces).filter((w) => isAdminRole(w.role ?? selfRole))
}

/**
 * Roles the caller may hand to an invitee: only a super admin invites an
 * admin. A server without workspace access keeps its admin's old choices.
 */
export function invitableRoles(selfRole: Member['role'] | null, scoped = true): Member['role'][] {
  if (!scoped) return ['viewer', 'collaborator', 'admin']
  return selfRole === 'super_admin' ? ['viewer', 'collaborator', 'admin', 'super_admin'] : ['viewer', 'collaborator']
}

/** Whether an invitation may be sent: anyone but a super admin names at least one workspace, on a server that scopes access. */
export function workspacesValid(selfRole: Member['role'] | null, picked: string[], scoped = true): boolean {
  return !scoped || selfRole === 'super_admin' || picked.length > 0
}

export function WorkspacePicker({ workspaces, picked, required, onChange }: {
  workspaces: Workspace[]
  picked: string[]
  required: boolean
  onChange: (picked: string[]) => void
}) {
  const id = useId()
  const all = workspaces.length > 0 && workspaces.every((w) => picked.includes(w.id))
  return (
    <div role="group" aria-labelledby={`${id}-label`} aria-describedby={`${id}-why`} className="flex min-w-0 flex-col gap-1">
      <div className="flex min-h-5 items-center justify-between gap-2">
        <span id={`${id}-label`} className="text-ui font-medium text-text">Workspaces</span>
        {workspaces.length > 1 && (
          <Button type="button" variant="link" className="text-ui-sm" onClick={() => onChange(all ? [] : workspaces.map((w) => w.id))}>
            {all ? 'Clear all' : 'Select all'}
          </Button>
        )}
      </div>
      <p id={`${id}-why`} className="text-ui-sm text-muted">
        {workspaces.length === 0
          ? 'You can invite once you own a workspace. Ask a super admin.'
          : required
            ? 'Pick at least one: you invite people into workspaces you own.'
            : 'They reach only the workspaces you pick. Leave all unchecked to grant some later.'}
      </p>
      {workspaces.length > 0 && (
        <div className="mt-1 flex max-h-44 min-w-0 flex-col overflow-y-auto rounded-control border border-seam py-1">
          {workspaces.map((workspace) => (
            <label
              key={workspace.id}
              htmlFor={`${id}-${workspace.id}`}
              className="flex min-h-8 min-w-0 cursor-pointer items-center gap-2.5 px-2.5 text-ui text-text transition-colors hover:bg-hover motion-reduce:transition-none coarse:min-h-11"
            >
              <Checkbox
                id={`${id}-${workspace.id}`}
                checked={picked.includes(workspace.id)}
                onCheckedChange={(checked) => onChange(checked === true ? [...picked, workspace.id] : picked.filter((p) => p !== workspace.id))}
              />
              <span className="min-w-0 truncate">{workspace.name}</span>
            </label>
          ))}
        </div>
      )}
    </div>
  )
}
