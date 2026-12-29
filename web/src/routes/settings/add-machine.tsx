import { useState, type ReactNode } from 'react'
import { CopyableCommand } from '@/components/copyable-command'
import { Plus } from '@/components/icons'
import { Button } from '@/components/ui/button'
import { Callout } from '@/components/ui/callout'
import { Dialog, DialogContent, DialogDescription, DialogFooter, DialogHeader, DialogTitle } from '@/components/ui/dialog'
import { FormField } from '@/components/ui/form-field'
import { Input } from '@/components/ui/input'
import { verbatim } from '@/components/update-banner-shared'
import type { Api } from '@/lib/api'
import { bareVersion, clockTime, message } from '@/lib/format'
import { shellQuote } from '@/lib/shell'
import type { HostJoinCode } from '@/lib/types'
import { SettingRow, SettingsSection } from '@/routes/settings/layout'
import { useStore } from '@/store'

const installer = 'https://raw.githubusercontent.com/cloudfield-ai/cloudfield/main/scripts/install.sh'

/** What the new machine runs: the installer, pinned to the server's release where it runs one, then the join. */
export function joinCommand(address: string, serverVersion: string): string {
  const release = /^\d+\.\d+\.\d+(?:-(?:beta|nightly)\.\d+)?(?= |$)/.exec(bareVersion(serverVersion))?.[0]
  return `curl -fsSL ${installer} | sh -s -- --server --role none${release ? ` --version v${release}` : ''} && sudo cloudfield-server host join ${shellQuote(address)}`
}

/** The server's sentence on why no session runs on a joined machine, and every command it names as one to copy, the restart last. */
export function MachinesOff({ title, text }: { title: string; text: string }) {
  const commands = [...text.matchAll(/`([^`]+)`/g)].map((match) => match[1])
  return (
    <Callout tone="warning" title={title}>
      <p className="[overflow-wrap:anywhere]">{commands.length ? text.slice(0, text.indexOf(' Run `')) : text}</p>
      {commands.length > 0 && <div className="mt-1.5"><CopyableCommand command={[...commands, 'sudo systemctl restart cloudfield-server'].join('\n')} wrap /></div>}
    </Callout>
  )
}

function Step({ n, title, children }: { n: number; title: ReactNode; children?: ReactNode }) {
  return (
    <li className="flex min-w-0 gap-2.5">
      <span aria-hidden className="w-3.5 shrink-0 text-center text-ui-xs leading-5 text-icon-faint tabular-nums">{n}</span>
      <div className="flex min-w-0 flex-1 flex-col gap-1.5">
        <p className="text-ui text-text">{title}</p>
        {children}
      </div>
    </li>
  )
}

export function AddMachine({ client }: { client: Pick<Api, 'hostJoinCode'> }) {
  const [open, setOpen] = useState(false)
  const [address, setAddress] = useState('')
  const [code, setCode] = useState<HostJoinCode | null>(null)
  const [busy, setBusy] = useState(false)
  const [error, setError] = useState('')
  const version = useStore((s) => s.info?.server_version ?? '')
  const make = async () => {
    setBusy(true)
    setError('')
    try {
      setCode(await client.hostJoinCode(address.trim() || undefined))
    } catch (err) {
      setError(message(err))
    } finally {
      setBusy(false)
    }
  }
  const change = (next: boolean) => {
    if (busy) return
    setOpen(next)
    // A closed dialog keeps no code on the page.
    setCode(null)
    setError('')
  }
  return (
    <SettingsSection id="add-machine" title="More machines" scope="Super admins only">
      <SettingRow
        label="Add a machine"
        help="Runs sessions on another Linux machine with KVM. It connects to the main machine, so it needs no open port."
        control={<Button size="sm" variant="secondary" onClick={() => change(true)}><Plus />Add machine…</Button>}
      />
      <Dialog open={open} onOpenChange={change}>
        <DialogContent>
          <DialogHeader>
            <DialogTitle>Add a machine</DialogTitle>
            <DialogDescription>Add only machines you control: the administrator of a machine can read the logins of the sessions it runs.</DialogDescription>
          </DialogHeader>
          {code?.machines_off && <MachinesOff title="No session runs on it yet" text={code.machines_off} />}
          {code ? (
            <ol className="flex min-w-0 flex-col gap-4">
              <Step n={1} title="On the new machine, run:"><CopyableCommand command={joinCommand(code.address, version)} wrap /></Step>
              <Step n={2} title="Paste this code when it asks:">
                <CopyableCommand command={code.code} wrap />
                <p className="text-ui-sm text-muted">Works once, until {clockTime(code.expires_at)}. A new code replaces it.</p>
              </Step>
              <Step n={3} title="The machine then shows up on this page. Compare its fingerprint and turn it on." />
            </ol>
          ) : (
            <form id="join-code" className="flex flex-col gap-3" onSubmit={(event) => { event.preventDefault(); void make() }}>
              <FormField label="Address of the main machine" optional help="The SSH address and port the new machine can reach. Empty uses the main machine's own name.">
                <Input className="font-code" placeholder="server.example:2222" autoComplete="off" autoCapitalize="off" spellCheck={false} value={address} disabled={busy} onChange={(event) => setAddress(event.target.value)} />
              </FormField>
            </form>
          )}
          {error && <p role="alert" className={verbatim}>{error}</p>}
          <DialogFooter>
            {code ? (
              <>
                <Button variant="secondary" busy={busy} onClick={() => void make()}>Make a new code</Button>
                <Button onClick={() => change(false)}>Done</Button>
              </>
            ) : (
              <>
                <Button variant="secondary" disabled={busy} onClick={() => change(false)}>Cancel</Button>
                <Button type="submit" form="join-code" busy={busy}>Make a join code</Button>
              </>
            )}
          </DialogFooter>
        </DialogContent>
      </Dialog>
    </SettingsSection>
  )
}
