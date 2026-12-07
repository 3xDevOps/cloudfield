import { useEffect, useRef, useState } from 'react'
import { Badge } from '@/components/ui/badge'
import { Button } from '@/components/ui/button'
import { Code } from '@/components/ui/code'
import { Collapsible, CollapsibleContent, CollapsibleTrigger } from '@/components/ui/collapsible'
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
import type { AutoUpdate, ServerAutoUpdateSet, ServerUpdateStatus } from '@/lib/types'
import { SettingRow } from '@/routes/settings/layout'
import { useStore } from '@/store'
import { useCapability, useCommandName, useIsSuperAdmin } from '@/store/hooks'
import { readServerStatus } from '@/store/updates'

const modes: AutoUpdate[] = ['off', 'idle', 'available']

const failure = 'max-h-28 min-w-0 overflow-auto whitespace-pre-wrap break-words [overflow-wrap:anywhere] rounded-control border border-state-failed/30 bg-state-failed/5 px-2 py-1.5 font-code text-ui-sm leading-5 text-state-failed select-text'

export const autoUpdateLabel: Record<AutoUpdate, string> = {
  off: 'Off',
  idle: 'When idle',
  available: 'As soon as released',
}

export const autoUpdateMeaning: Record<AutoUpdate, string> = {
  off: 'The server never updates itself. It looks for a release every 6 hours, and super admins get a notice when it finds one it would have installed.',
  idle: 'The server looks for a release every 5 minutes and installs it once no session is working, no terminal is attached and no SSH connection into a session is open.',
  available: 'The server looks for a release every 5 minutes and installs it as soon as it finds one, whatever is running. It waits only for sessions that are still starting.',
}

/** What a person with a running session meets during an update under "available". */
export const duringUpdate = [
  'Agents keep working in their sessions. One the server cannot reattach to is interrupted: an Enhanced turn stops, and a Background task can be sent again to a new session.',
  'A message sent in the instant of the stop can end Turn interrupted: send it again.',
  'The server waits for sessions that are starting, waking or reopening, and looks again once the release has downloaded. If one is starting then, it puts the update back and tries again later.',
  'Attached terminals disconnect; the dashboard reconnects its own. SSH connections into sessions are cut, and what ran in them is gone; cloudfield sync stops.',
  'From the server\'s last check after the download until it is back, a launch, wake or reopen that arrives is refused. A launch that may wait for room is kept once its base is captured and starts on the updated server; a caller whose connection the restart closes first sends it again. A session that reaches its usage limit in that window is not moved to another account: it stops at the limit, and nothing moves it afterwards by itself.',
  'Every app and CLI older than the new server must update before it connects again.',
  'If a release fails to start it is rolled back. When it changed the database, the rollback restores the copy taken as the update began: everything stored since, including what sessions reported, is lost, and the rollback\'s error says how long that was.',
]

/** What a save is known to change before the status is read again. */
function applySaved(saved: ServerAutoUpdateSet) {
  useStore.setState((s) => {
    const status = s.serverUpdate
    if (!status) return {}
    // Only Off prompts; turning it off retires the update the server had scheduled itself.
    const prompt = saved.auto_update === 'off' ? status.prompt : undefined
    const pending = saved.retired && status.pending?.version === saved.retired ? undefined : status.pending
    return { serverUpdate: { ...status, auto_update: saved.auto_update, auto_update_note: undefined, prompt, pending } }
  })
}

export const nightlyRate = 'The nightly channel publishes at most about once an hour, and a server on nightly restarts about that often: within 5 minutes of each nightly, and more when a nightly is built by hand or a release is rolled back.'

/** Off, When idle and As soon as released, saved on click; "available" asks first. */
export function AutoUpdateChoice({ status, client = api }: { status: ServerUpdateStatus; client?: Api }) {
  const [asking, setAsking] = useState(false)
  const [busy, setBusy] = useState(false)
  const [error, setError] = useState<string | null>(null)
  const [retired, setRetired] = useState('')
  const [unread, setUnread] = useState<string | null>(null)
  const pills = useRef<HTMLDivElement>(null)
  const arrowing = useRef(false)
  useEffect(() => {
    // On the document: a key released after focus left the pills still ends
    // the move, and a window switch loses the key release.
    const up = () => {
      arrowing.current = false
    }
    document.addEventListener('keyup', up)
    window.addEventListener('blur', up)
    return () => {
      document.removeEventListener('keyup', up)
      window.removeEventListener('blur', up)
    }
  }, [])
  const current = status.auto_update ?? 'off'

  const save = async (mode: AutoUpdate) => {
    setBusy(true)
    setError(null)
    setUnread(null)
    setRetired('')
    try {
      const saved = await client.serverAutoUpdateSet(mode)
      setRetired(saved.retired ?? '')
      applySaved(saved)
    } catch (err) {
      setError(message(err))
      setBusy(false)
      return
    }
    setUnread(await readServerStatus(useStore, client))
    setBusy(false)
  }

  const choose = (mode: AutoUpdate) => {
    // Arrows, Home and End only move focus here: Space chooses, so passing a choice saves nothing.
    if (busy || arrowing.current) return
    // The upgrade note stays until a super admin chooses, so choosing the
    // current value is still a save.
    if (mode === current && !status.auto_update_note) return
    if (mode === 'available') setAsking(true)
    else void save(mode)
  }

  return (
    <div className="flex min-w-0 flex-col gap-2">
      <RadioPills
        ref={pills}
        aria-label="Automatic updates"
        value={status.auto_update_note ? '' : current}
        aria-busy={busy}
        className="max-w-full flex-wrap"
        onKeyDownCapture={(e) => {
          if (e.key.startsWith('Arrow') || e.key === 'Home' || e.key === 'End') arrowing.current = true
        }}
        onValueChange={(v) => choose(v as AutoUpdate)}
      >
        {modes.map((m) => (
          // aria-disabled rather than disabled, so a save keeps focus on the pill it came from.
          <RadioPillsItem key={m} value={m} aria-disabled={busy} className="aria-disabled:cursor-not-allowed aria-disabled:opacity-50">
            {autoUpdateLabel[m]}
          </RadioPillsItem>
        ))}
      </RadioPills>
      {retired && <p role="status" className="text-ui-sm text-muted">The update to {retired} the server had scheduled itself was cancelled.</p>}
      {error && <p role="alert" className={failure}>{error}</p>}
      {unread && (
        <>
          <p className="text-ui-sm text-muted">Saved. Reading the server&apos;s update status again failed:</p>
          <p role="alert" className={failure}>{unread}</p>
        </>
      )}
      <Dialog open={asking} onOpenChange={setAsking}>
        <DialogContent
          className="grid-cols-[minmax(0,1fr)] grid-rows-[auto_minmax(0,1fr)_auto] overflow-hidden"
          onCloseAutoFocus={(e) => {
            // The dialog has no trigger to return to: the choice that opened it is.
            e.preventDefault()
            pills.current?.querySelector<HTMLElement>('[data-indicator-key="available"]')?.focus()
          }}
        >
          <DialogHeader>
            <DialogTitle>Update as soon as a release is out?</DialogTitle>
            <DialogDescription>
              Each update stops the server and starts the new version while people and agents work.
              {status.channel === 'nightly' && ' This server follows nightly, so it restarts up to about once an hour.'}
            </DialogDescription>
          </DialogHeader>
          <ul className="min-h-0 list-disc space-y-1.5 overflow-y-auto pl-5 text-ui text-muted">
            {duringUpdate.map((line) => (
              <li key={line}>{line}</li>
            ))}
            <li>{status.channel === 'nightly' ? 'This server follows nightly, which publishes at most about once an hour, so it restarts about that often: within 5 minutes of each nightly, and more when a nightly is built by hand or a release is rolled back. Each restart cuts attached terminals and refuses launches for a moment.' : nightlyRate}</li>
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
      help={status.auto_update_note && superAdmin ? undefined : autoUpdateMeaning[current]}
      control={superAdmin ? <AutoUpdateChoice status={status} client={client} /> : <Badge>{autoUpdateLabel[current]}</Badge>}
    >
      {superAdmin && status.auto_update_note && <AutoUpdateNoteText dropped={status.auto_update_note === 'dropped'} />}
      {current === 'available' && (
        <Collapsible className="text-ui-sm text-muted">
          <CollapsibleTrigger className="font-medium hover:text-text">What an update interrupts</CollapsibleTrigger>
          <CollapsibleContent>
            <ul className="mt-1.5 list-disc space-y-1 pl-5 leading-5">
              {duringUpdate.map((line) => (
                <li key={line}>{line}</li>
              ))}
              <li>{nightlyRate}</li>
            </ul>
          </CollapsibleContent>
        </Collapsible>
      )}
    </SettingRow>
  )
}

/** What changed for a server that updated itself when idle before the setting existed. */
export function AutoUpdateNoteText({ dropped }: { dropped: boolean }) {
  const cli = useCommandName()
  return (
    <p role="status" className="border-l-2 border-action pl-3 text-ui-sm text-muted">
      Automatic updates are now off: this server no longer updates itself when idle.
      {dropped && ' The update this server had scheduled was cancelled.'} Pick one to dismiss this note. From a shell:{' '}
      <Code className="whitespace-nowrap">{cli} server update --auto idle</Code>, or <Code>off</Code>, or{' '}
      <Code>available</Code> for As soon as released.
    </p>
  )
}
