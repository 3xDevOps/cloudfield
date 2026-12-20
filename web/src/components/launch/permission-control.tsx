import { useId } from 'react'
import { TriangleAlert } from '@/components/icons'
import { Label } from '@/components/ui/label'
import { ChoiceCard, RadioGroup } from '@/components/ui/radio'
import type { Permission } from '@/lib/types'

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
  return (
    <div className="flex flex-col gap-1.5">
      <Label asChild>
        <p id={`${id}-label`}>Permission</p>
      </Label>
      <RadioGroup aria-labelledby={`${id}-label`} value={value} onValueChange={(next) => onChange(next as Permission)} disabled={disabled}>
        {permissions.map((permission) => (
          <ChoiceCard
            key={permission.value}
            value={permission.value}
            label={permission.value === 'root'
              ? <span className="inline-flex items-center gap-1.5">{permission.label}<TriangleAlert aria-hidden className="size-3.5 text-state-warning" /></span>
              : permission.label}
            description={permission.detail}
          />
        ))}
      </RadioGroup>
    </div>
  )
}
