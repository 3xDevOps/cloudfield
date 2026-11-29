import { useState } from 'react'
import { Badge } from '@/components/ui/badge'
import { Button } from '@/components/ui/button'
import { Code } from '@/components/ui/code'
import {
  Dialog,
  DialogContent,
  DialogDescription,
  DialogFooter,
  DialogHeader,
  DialogTitle,
} from '@/components/ui/dialog'
import { RadioPills, RadioPillsItem } from '@/components/ui/radio-pills'
import { api, type Api } from '@/lib/api'
import { message } from '@/lib/format'
import type { AutoUpdate, ServerUpdateStatus } from '@/lib/types'
import { SettingRow } from '@/routes/settings/layout'
import { useStore } from '@/store'
import { useCapability, useIsSuperAdmin } from '@/store/hooks'
import { readServerStatus } from '@/store/updates'

const modes: AutoUpdate[] = ['off', 'idle', 'available']

export const autoUpdateLabel: Record<AutoUpdate, string> = {
  off: 'Off',
  idle: 'When idle',
  available: 'As soon as released',
}

const meaning: Record<AutoUpdate, string> = {
  off: 'The server never updates itself. Super admins get a notice when a release is out.',
  idle: 'The server installs a release once no session is working, no terminal is attached and no SSH connection into a session is open.',
  available: 'The server installs a release as soon as it finds one, whatever is running. It waits only for sessions that are still starting.',
}

/** What a person with a running session meets during an update under "available". */
export const duringUpdate = [
  'Each update stops the server and starts the new version. Agents keep working in their sessions.',
  'Attached terminals disconnect; the dashboard reconnects its own. SSH connections into sessions and cloudfield sync are cut.',
  'A session launched in that moment can fail and has to be launched again.',
  'Every app and CLI older than the new server must update before it connects again.',
]

/** Nightly cuts a release at most every 4 hours. */
export const nightlyRate = 'On the nightly channel that can be 6 times a day.'

/** Off, When idle and As soon as released, saved on click; "available" asks first. */
export function AutoUpdateChoice({ status, client = api }: { status: ServerUpdateStatus; client?: Api }) {
  const [asking, setAsking] = useState(false)
  const [busy, setBusy] = useState(false)
  const [error, setError] = useState<string | null>(null)
  const [retired, setRetired] = useState('')
  const current = status.auto_update ?? 'off'

  const save = async (mode: AutoUpdate) => {
    setBusy(true)
    setError(null)
    setRetired('')
    try {
      const saved = await client.serverAutoUpdateSet(mode)
      setRetired(saved.retired ?? '')
      await readServerStatus(useStore, client)
    } catch (err) {
      setError(message(err))
    } finally {
      setBusy(false)
    }
  }

  const choose = (mode: AutoUpdate) => {
    // The upgrade note stays until a super admin chooses, so choosing the
    // current value is still a save.
    if (mode === current && !status.auto_update_note) return
    if (mode === 'available') setAsking(true)
    else void save(mode)
  }

  return (
    <div className="flex min-w-0 flex-col gap-2">
      <RadioPills aria-label="Automatic updates" value={status.auto_update_note ? '' : current} disabled={busy} className="max-w-full flex-wrap" onValueChange={(v) => choose(v as AutoUpdate)}>
        {modes.map((m) => (
          <RadioPillsItem key={m} value={m}>{autoUpdateLabel[m]}</RadioPillsItem>
        ))}
      </RadioPills>
      {retired && <p role="status" className="text-ui-sm text-muted">The update to {retired} the server had scheduled itself was cancelled.</p>}
      {error && <p role="alert" className="max-h-28 min-w-0 overflow-auto whitespace-pre-wrap break-words [overflow-wrap:anywhere] rounded-control border border-state-failed/30 bg-state-failed/5 px-2 py-1.5 font-code text-ui-sm leading-5 text-state-failed select-text">{error}</p>}
      <Dialog open={asking} onOpenChange={setAsking}>
        <DialogContent className="grid-cols-[minmax(0,1fr)]">
          <DialogHeader>
            <DialogTitle>Update as soon as a release is out?</DialogTitle>
            <DialogDescription>The server will restart for an update while people and agents are working.</DialogDescription>
          </DialogHeader>
          <ul className="list-disc space-y-1.5 pl-5 text-ui text-muted">
            {duringUpdate.map((line) => (
              <li key={line}>{line}</li>
            ))}
            <li>{status.channel === 'nightly' ? 'This server follows nightly, which publishes at most every 4 hours: up to 6 restarts a day.' : nightlyRate}</li>
          </ul>
          <DialogFooter>
            <Button variant="secondary" onClick={() => setAsking(false)}>Cancel</Button>
            <Button
              variant="danger"
              onClick={() => {
                setAsking(false)
                void save('available')
              }}
            >
              Update as soon as released
            </Button>
          </DialogFooter>
        </DialogContent>
      </Dialog>
    </div>
  )
}

/** The Automatic updates row of the Release channel section. */
export function AutoUpdateRow({ client = api }: { client?: Api } = {}) {
  const status = useStore((s) => s.serverUpdate)
  const superAdmin = useIsSuperAdmin()
  const offered = useCapability().hasMethod('server.auto_update_set')
  if (!offered || !status?.auto_update) return null
  const current = status.auto_update
  return (
    <SettingRow
      id="auto-update"
      label="Automatic updates"
      stackControl
      help={
        <>
          <p>{meaning[current]}</p>
          {current === 'available' && <p>{duringUpdate.slice(1).join(' ')} {nightlyRate}</p>}
        </>
      }
      control={superAdmin ? <AutoUpdateChoice status={status} client={client} /> : <Badge>{autoUpdateLabel[current]}</Badge>}
    >
      {superAdmin && status.auto_update_note && <AutoUpdateNoteText dropped={status.auto_update_note === 'dropped'} />}
    </SettingRow>
  )
}

/** What changed for a server that updated itself when idle before the setting existed. */
export function AutoUpdateNoteText({ dropped }: { dropped: boolean }) {
  return (
    <p role="status" className="text-ui-sm text-muted">
      Automatic updates are now a choice, and they are off: this server no longer updates itself when idle.
      {dropped && ' The update it had scheduled itself was cancelled.'} Choose one to keep it that way or turn them on. From a
      shell: <Code>cloudfield server update --auto off|idle|available</Code>
    </p>
  )
}
