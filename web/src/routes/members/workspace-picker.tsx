import { type ReactNode, useId, useState } from 'react'
import { Search } from '@/components/icons'
import { Button } from '@/components/ui/button'
import { Checkbox } from '@/components/ui/checkbox'
import { Input } from '@/components/ui/input'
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

const searchAbove = 6

export function WorkspacePicker({ workspaces, picked, why, locked, tag, onChange }: {
  workspaces: Workspace[]
  picked: string[]
  why?: ReactNode
  locked?: (id: string) => boolean
  tag?: (id: string) => ReactNode
  onChange: (picked: string[]) => void
}) {
  const id = useId()
  const [query, setQuery] = useState('')
  const needle = query.trim().toLowerCase()
  const shown = workspaces.filter((w) => w.name.toLowerCase().includes(needle))
  const all = shown.length > 0 && shown.every((w) => picked.includes(w.id))
  const ids = new Set(shown.map((w) => w.id))
  return (
    <div role="group" aria-labelledby={`${id}-label`} aria-describedby={why ? `${id}-why` : undefined} className="flex min-w-0 flex-col gap-1">
      <div className="flex min-h-5 items-center justify-between gap-2">
        <span id={`${id}-label`} className="text-ui font-medium text-text">Workspaces</span>
        {shown.length > 1 && (
          <Button type="button" variant="link" className="text-ui-sm" onClick={() => onChange(all ? picked.filter((p) => !ids.has(p)) : [...new Set([...picked, ...ids])])}>
            {`${all ? 'Clear all' : 'Select all'}${needle ? ' matching' : ''}`}
          </Button>
        )}
      </div>
      {why && <p id={`${id}-why`} className="text-ui-sm text-muted">{why}</p>}
      {workspaces.length > searchAbove && (
        <div className="relative mt-1 flex items-center">
          <Search aria-hidden className="pointer-events-none absolute left-2 size-3.5 text-muted" />
          <Input type="search" aria-label="Search workspaces" placeholder="Search workspaces" className="pl-7" value={query} onChange={(e) => setQuery(e.target.value)}
            onKeyDown={(e) => e.key === 'Enter' && e.preventDefault()} />
        </div>
      )}
      {workspaces.length > 0 && (
        <div className="mt-1 flex max-h-44 min-w-0 flex-col overflow-y-auto rounded-control border border-seam py-1">
          {shown.length === 0 && <p className="px-2.5 py-1.5 text-ui-sm text-muted">No workspace matches.</p>}
          {shown.map((workspace) => (
            <label
              key={workspace.id}
              htmlFor={`${id}-${workspace.id}`}
              className="flex min-h-8 min-w-0 shrink-0 cursor-pointer items-center gap-2.5 px-2.5 text-ui text-text transition-colors hover:bg-hover motion-reduce:transition-none coarse:min-h-11"
            >
              <Checkbox
                id={`${id}-${workspace.id}`}
                checked={picked.includes(workspace.id)}
                disabled={locked?.(workspace.id)}
                onCheckedChange={(checked) => onChange(checked === true ? [...picked, workspace.id] : picked.filter((p) => p !== workspace.id))}
              />
              <span className="min-w-0 flex-1 truncate">{workspace.name}</span>
              {tag?.(workspace.id)}
            </label>
          ))}
        </div>
      )}
    </div>
  )
}
