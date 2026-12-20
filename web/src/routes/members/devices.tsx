import { useState } from 'react'
import { toast } from 'sonner'
import { Confirm } from '@/components/confirm'
import { Laptop } from '@/components/icons'
import { Button } from '@/components/ui/button'
import { IconTile } from '@/components/ui/icon-tile'
import { InsetList, InsetListItem } from '@/components/ui/inset-list'
import { RelativeTime } from '@/components/ui/relative-time'
import type { Api } from '@/lib/api'
import type { Device } from '@/lib/types'
import { useStore } from '@/store'
import { useIsSuperAdmin } from '@/store/hooks'

/** Devices that reach the server now: a revoked one does not, and a pending one comes only from a server that still approves each device. */
export const signedIn = <D extends Pick<Device, 'status'>>(devices: D[]) => devices.filter((d) => d.status === 'registered' || d.status === 'approved')

export function SignedInDevices({ client, devices, owner, onRevoked, focusAfter }: {
  client: Api
  devices: Device[]
  /** The member's name, when the viewer is not that member. */
  owner?: string
  onRevoked: () => void
  focusAfter?: () => void
}) {
  const superAdmin = useIsSuperAdmin()
  const selfID = useStore((s) => s.info?.member.id)
  const [revoking, setRevoking] = useState<Device | null>(null)
  // A device a person approved is the member's own or a super admin's to revoke, as the server rules.
  const mayRevoke = (device: Device) => superAdmin || device.member_id === selfID || device.status !== 'approved'
  const shown = signedIn(devices)
  const accounts = new Set(shown.map((d) => d.account)).size

  if (shown.length === 0) return <p className="text-ui-sm text-muted">No signed-in devices.</p>
  return (
    <>
      <InsetList aria-label={owner ? `Signed-in devices of ${owner}` : 'Your signed-in devices'}>
        {shown.map((device) => (
          <InsetListItem key={device.id} className="py-1.5">
            <IconTile className="size-6 rounded-control-sm"><Laptop className="size-3.5" /></IconTile>
            <span className="flex min-w-0 flex-1 flex-col">
              <span className="truncate text-ui text-text">{device.label}</span>
              <span className="truncate text-ui-sm text-muted">
                {accounts > 1 && `@${device.account} / `}
                {device.last_seen_at ? <>seen <RelativeTime at={device.last_seen_at} /></> : <>signed in <RelativeTime at={device.created_at} /></>}
              </span>
            </span>
            {mayRevoke(device) && (
              <Button size="sm" variant="ghost" aria-label={`Sign out ${device.label}`} onClick={() => setRevoking(device)}>Sign out</Button>
            )}
          </InsetListItem>
        ))}
      </InsetList>
      {revoking && (
        <Confirm
          title={`Sign out ${revoking.label}${owner ? ` of ${owner}` : ''}?`}
          description="Cloudfield on that computer stops reaching this server, and its open connections close. The same GitHub account can still sign in on another device; to end someone's access, remove the member."
          action="Sign out"
          pending="Signing out…"
          onConfirm={() => client.memberDeviceRevoke(revoking.id).then((r) => {
            if (r.slack_message_error) toast.warning(r.slack_message_error)
          })}
          onDone={() => {
            toast.success(`${revoking.label} signed out`)
            onRevoked()
          }}
          focusAfter={focusAfter}
          onClose={() => setRevoking(null)}
        />
      )}
    </>
  )
}
