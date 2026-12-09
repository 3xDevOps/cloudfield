import { useEffect, useState } from 'react'
import { toast } from 'sonner'
import { Badge } from '@/components/ui/badge'
import { Confirm } from '@/components/confirm'
import { Button } from '@/components/ui/button'
import { Callout } from '@/components/ui/callout'
import { InsetList, InsetListItem } from '@/components/ui/inset-list'
import { RelativeTime } from '@/components/ui/relative-time'
import { SectionLabel } from '@/components/ui/section-label'
import { Skeleton } from '@/components/ui/skeleton'
import type { Tone } from '@/components/ui/status-dot'
import type { Api } from '@/lib/api'
import { useDelayed } from '@/lib/hooks'
import { message, providerName } from '@/lib/format'
import { memberName } from '@/lib/member-name'
import type { Device } from '@/lib/types'
import { useStore } from '@/store'
import { useIsAdmin, useIsSuperAdmin } from '@/store/hooks'

export const deviceStatus: Record<Device['status'], { tone: Tone; label: string }> = {
  registered: { tone: 'done', label: 'Signed in' },
  pending: { tone: 'needs-you', label: 'Waiting' },
  approved: { tone: 'done', label: 'Signed in' },
  revoked: { tone: 'neutral', label: 'Revoked' },
}

const provider = (device: Device) => providerName[device.provider] ?? device.provider

export function DevicesPanel({ client }: { client: Api }) {
  const members = useStore((s) => s.members)
  const mergedInto = useStore((s) => s.mergedInto)
  const isAdmin = useIsAdmin()
  const isSuperAdmin = useIsSuperAdmin()
  const selfID = useStore((s) => s.info?.member.id)
  const [devices, setDevices] = useState<Device[] | null>(null)
  const [error, setError] = useState<string | null>(null)
  const [revoking, setRevoking] = useState<Device | null>(null)
  const loading = useDelayed(devices === null && error === null)

  useEffect(() => {
    let live = true
    client.memberDeviceList().then(
      (list) => live && setDevices(list),
      (err: unknown) => live && setError(message(err)),
    )
    return () => {
      live = false
    }
  }, [client])

  const refetch = () => client.memberDeviceList().then(setDevices, (err: unknown) => setError(message(err)))

  // A device a person approved is the member's own or a super admin's to revoke, as the server rules.
  const mayRevoke = (device: Device) =>
    device.status !== 'revoked' && (isSuperAdmin || device.member_id === selfID || device.status !== 'approved')

  const owner = (device: Device) => memberName({ members, mergedInto }, device.member_id)

  return (
    <div className="flex min-w-0 flex-col gap-6">
      <p className="text-ui text-muted">
        A device is a computer running Cloudfield whose GitHub account signed in through an edge. Revoke one nobody is holding: the server
        refuses its key on every path. The same account can sign in again on another device, so to take a person&apos;s access away, remove
        the member.
      </p>

      {error && <Callout tone="failed" role="alert">{error}</Callout>}

      <section aria-label="Device list" className="flex min-w-0 flex-col gap-2">
        <SectionLabel as="h2">{isAdmin ? "Every member's signed-in devices" : 'Your signed-in devices'}</SectionLabel>
        {loading && (
          <div role="status" aria-label="Loading devices" className="flex flex-col gap-2">
            {[0, 1, 2].map((row) => <Skeleton key={row} className="h-14" />)}
          </div>
        )}
        {devices?.length === 0 && <p className="text-ui text-muted">No devices yet. A device is recorded the first time it signs in through an edge.</p>}
        {devices && devices.length > 0 && (
          <InsetList aria-label="Devices">
            {devices.map((device) => (
              <InsetListItem key={device.id}>
                <span className="flex min-w-0 flex-1 flex-col">
                  <span className="flex min-w-0 items-center gap-2">
                    <span className="truncate text-ui font-medium text-text">{device.label}</span>
                    <Badge tone={deviceStatus[device.status].tone}>{deviceStatus[device.status].label}</Badge>
                  </span>
                  <span className="text-ui-sm text-muted">
                    {isAdmin && <>{owner(device)} · </>}
                    {device.account} on {provider(device)}
                    {' · added '}<RelativeTime at={device.created_at} />
                    {' · '}{device.last_seen_at ? <>last seen <RelativeTime at={device.last_seen_at} /></> : 'never seen'}
                  </span>
                  <span className="truncate font-code text-ui-sm text-muted" title={device.fingerprint}>{device.fingerprint}</span>
                </span>
                {mayRevoke(device) && (
                  <Button size="sm" variant="ghost" aria-label={`Revoke ${device.label}`} onClick={() => setRevoking(device)}>Revoke</Button>
                )}
              </InsetListItem>
            ))}
          </InsetList>
        )}
      </section>

      {revoking && (
        <Confirm
          title={`Revoke ${revoking.label}${isAdmin ? ` of ${owner(revoking)}` : ''}?`}
          description="The server refuses its device key on every path, direct and through the edge, and closes its open connections. Cloudfield on that computer stops reaching this server. This cannot be undone."
          action="Revoke"
          pending="Revoking…"
          onConfirm={() => client.memberDeviceRevoke(revoking.id).then((r) => {
            if (r.slack_message_error) toast.warning(r.slack_message_error)
          })}
          onDone={() => {
            toast.success(`${revoking.label} revoked`)
            void refetch()
          }}
          onClose={() => setRevoking(null)}
        />
      )}
    </div>
  )
}
