import { ShieldCheck, TriangleAlert, type LucideIcon } from '@/components/icons'
import { LevelTrack, type LevelTone } from '@/components/ui/level-track'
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

const looks: Record<Permission, { icon?: LucideIcon; tone: LevelTone }> = {
  isolated: { icon: ShieldCheck, tone: 'safe' },
  default: { tone: 'plain' },
  root: { icon: TriangleAlert, tone: 'warning' },
}

export const permissionTone = (permission: Permission) => looks[permission].tone

// Rising order; the tooltip keeps the whole detail, consequence included.
const stops = [...permissions].reverse().map(({ value, label, detail }) => ({ value, label, hint: detail, ...looks[value] }))

/** The sandbox tier as a track that fills from Isolated up to the chosen tier. */
export function PermissionTrack({ value, onChange, disabled = false }: { value: Permission; onChange: (permission: Permission) => void; disabled?: boolean }) {
  return <LevelTrack label="Sandbox access" stops={stops} value={value} onValueChange={onChange} disabled={disabled} />
}
