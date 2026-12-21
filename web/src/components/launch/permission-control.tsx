import { TriangleAlert } from '@/components/icons'
import { LevelTrack } from '@/components/ui/level-track'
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

// Rising order; each stop's tooltip is the first sentence of its detail.
const stops = [...permissions].reverse().map(({ value, label, detail }) => ({
  value,
  label,
  hint: detail.slice(0, detail.indexOf('. ') + 1),
  ...(value === 'root' && { icon: TriangleAlert, tone: 'warning' as const }),
}))

/** The sandbox tier as a track that fills from Isolated up to the chosen tier. */
export function PermissionTrack({ value, onChange, disabled = false }: { value: Permission; onChange: (permission: Permission) => void; disabled?: boolean }) {
  return <LevelTrack label="Sandbox access" stops={stops} value={value} onValueChange={onChange} disabled={disabled} />
}
