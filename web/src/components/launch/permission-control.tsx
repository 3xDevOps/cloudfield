import { useId } from 'react'
import { Label } from '@/components/ui/label'
import { RadioPills, RadioPillsItem } from '@/components/ui/radio-pills'
import type { Permission } from '@/lib/types'
import { cn } from '@/lib/utils'

export const permissionFeature = 'permission'

export const permissions: { value: Permission; label: string; detail: string }[] = [
  {
    value: 'root',
    label: 'Root access',
    detail: 'sudo runs without asking. The agent can change anything in its sandbox and your home.',
  },
  {
    value: 'default',
    label: 'Default',
    detail: 'Each sudo waits for you. The agent can still change your home.',
  },
  {
    value: 'isolated',
    label: 'Isolated',
    detail: 'No sudo or Docker, on a throwaway copy of your home. Only the checkout outlives the session.',
  },
]

export function permissionLabel(permission: Permission): string {
  return permissions.find((p) => p.value === permission)?.label ?? permission
}

export function PermissionControl({ value, onChange, disabled = false }: { value: Permission; onChange: (permission: Permission) => void; disabled?: boolean }) {
  const id = useId()
  const detail = permissions.find((p) => p.value === value)?.detail
  return (
    <div className="flex flex-col gap-1">
      <Label asChild>
        <p id={`${id}-label`}>Permission</p>
      </Label>
      <RadioPills
        aria-labelledby={`${id}-label`}
        aria-describedby={`${id}-detail`}
        value={value}
        onValueChange={(next) => onChange(next as Permission)}
        disabled={disabled}
        className="w-full flex-wrap"
      >
        {permissions.map((permission) => (
          <RadioPillsItem
            key={permission.value}
            value={permission.value}
            className={cn('disabled:cursor-not-allowed disabled:opacity-50', permission.value === 'root' && 'data-[state=checked]:border-state-needs-you')}
          >
            {permission.label}
          </RadioPillsItem>
        ))}
      </RadioPills>
      <p id={`${id}-detail`} className="text-ui-sm text-muted">
        {detail}
      </p>
    </div>
  )
}
