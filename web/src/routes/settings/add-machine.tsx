import { useRef, useState, type ReactNode } from 'react'
import { AgentPrompt } from '@/components/agent-prompt'
import { CopyableCommand } from '@/components/copyable-command'
import { Plus } from '@/components/icons'
import { Button } from '@/components/ui/button'
import { Callout } from '@/components/ui/callout'
import { Code } from '@/components/ui/code'
import { Dialog, DialogContent, DialogDescription, DialogFooter, DialogHeader, DialogTitle, stickyFooterClass } from '@/components/ui/dialog'
import { FormField } from '@/components/ui/form-field'
import { Input } from '@/components/ui/input'
import { verbatim } from '@/components/update-banner-shared'
import { agentGuidesEnabled } from '@/lib/agent-guides'
import type { Api } from '@/lib/api'
import { bareVersion, clockTime, message } from '@/lib/format'
import { phoneScreen } from '@/lib/hooks'
import { shellQuote } from '@/lib/shell'
import type { HostJoinCode } from '@/lib/types'
import { SettingRow, SettingsSection } from '@/routes/settings/layout'
import { useStore } from '@/store'

const installer = 'https://raw.githubusercontent.com/cloudfield-ai/cloudfield/main/scripts/install.sh'
const machinePrompt = `Follow https://cloudfield.ai/add-machine.md to add a machine with me.
Stop and tell me if you can’t read it all. I’ll enter the code and check the fingerprint.`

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

function GuideLink({ page, children }: { page: string; children: ReactNode }) {
  return <a className="text-accent underline-offset-2 hover:underline" href={`https://github.com/cloudfield-ai/cloudfield/blob/main/docs/${page}`} target="_blank" rel="noreferrer">{children}</a>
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
  const guided = agentGuidesEnabled()
  const [open, setOpen] = useState(false)
  const addressInput = useRef<HTMLInputElement>(null)
  const [address, setAddress] = useState('')
  const [code, setCode] = useState<HostJoinCode | null>(null)
  const [busy, setBusy] = useState(false)
  const [error, setError] = useState('')
  const version = useStore((s) => s.info?.server_version ?? '')
  const serverID = useStore((s) =>
    guided && s.connection === 'live' && s.identityKey && s.edgeFor === s.identityKey && !s.edgeError ? s.edge?.server_id : undefined,
  )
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
  const addressForm = (
    <form id="join-code" className="flex flex-col gap-3" onSubmit={(event) => { event.preventDefault(); void make() }}>
      <FormField label="Address of the main machine" optional help="The SSH address and port the new machine can reach. Empty uses the main machine's own name.">
        <Input ref={addressInput} className="font-code" placeholder="server.example:2222" autoComplete="off" autoCapitalize="off" spellCheck={false} value={address} disabled={busy} onChange={(event) => setAddress(event.target.value)} />
      </FormField>
    </form>
  )
  return (
    <SettingsSection id="add-machine" title="More machines" scope="Super admins only">
      <SettingRow
        label="Add a machine"
        help="Runs sessions on another Linux machine with KVM. It connects to the main machine, so it needs no open port."
        control={<Button size="sm" variant="secondary" onClick={() => change(true)}><Plus />Add machine…</Button>}
      />
      <Dialog open={open} onOpenChange={change}>
        <DialogContent
          size={guided ? "lg" : "md"}
          onOpenAutoFocus={(event) => {
            if (!guided || window.matchMedia(phoneScreen).matches) return
            event.preventDefault()
            addressInput.current?.focus({ preventScroll: true })
          }}
        >
          <DialogHeader>
            <DialogTitle>Add a machine</DialogTitle>
            <DialogDescription>Add only machines you control: the administrator of a machine can read the logins of the sessions it runs.</DialogDescription>
          </DialogHeader>
          {guided && (serverID ? (
            <p className="text-ui-sm text-muted">Check that the new machine shows this server ID before you join. <Code className="break-all select-text">{serverID}</Code></p>
          ) : (
            <p className="text-ui-sm text-muted">Before joining, note the server ID in Settings → Remote access. Stop if you can’t verify it.</p>
          ))}
          {code?.machines_off && <MachinesOff title="No session runs on it yet" text={code.machines_off} />}
          {code && !guided && (
            <ol className="flex min-w-0 flex-col gap-4">
              <Step n={1} title="On the new machine, run:"><CopyableCommand command={joinCommand(code.address, version)} wrap /></Step>
              <Step n={2} title="Paste this code when it asks:">
                <CopyableCommand command={code.code} wrap />
                <p className="text-ui-sm text-muted">Works once, until {clockTime(code.expires_at)}. A new code replaces it.</p>
              </Step>
              <Step n={3} title="The machine then shows up on this page. Compare its fingerprint and turn it on." />
            </ol>
          )}
          {!code && !guided && addressForm}
          {guided && (code ? (
            <ol start={4} className="flex min-w-0 flex-col gap-4">
              <Step n={4} title="On the new machine, run this command in a private terminal.">
                <CopyableCommand command={joinCommand(code.address, version)} wrap />
                <p className="text-ui text-text">Enter this code when asked. Compare the server ID in the terminal with the dashboard. Answer no if it differs.</p>
                <CopyableCommand command={code.code} wrap />
                <p className="text-ui-sm text-muted">Works once, until {clockTime(code.expires_at)}. A new code replaces it.</p>
              </Step>
              <Step n={5} title="Select Done. In Machines, compare the fingerprint with the one the command printed. Turn the machine on only if they match exactly." />
            </ol>
          ) : (
            <>
              <AgentPrompt
                title="Ask your coding agent"
                description="Paste this into your coding agent. Enter the code and compare the fingerprint yourself."
                prompt={machinePrompt}
                copyLabel="Copy machine prompt"
              />
              <div className="flex min-w-0 flex-col gap-2">
                <div className="flex flex-wrap items-center justify-between gap-x-2 gap-y-1">
                  <h3 className="text-ui font-medium">Set up the machine yourself</h3>
                  <GuideLink page="add-machine.md">Open the full guide<span className="sr-only"> in a new tab</span></GuideLink>
                </div>
                <ol className="flex min-w-0 flex-col gap-1.5">
                  <Step n={1} title={<>On the main machine, <GuideLink page="server-recovery.md#back-up-a-stopped-server">back up Cloudfield</GuideLink> and <GuideLink page="machines.md#before-you-start">check the server settings</GuideLink>.</>} />
                  <Step n={2} title={<>On the new machine, check the <GuideLink page="machines.md#before-you-start">Linux, KVM and storage requirements</GuideLink>.</>} />
                  <Step n={3} title="Make a join code for this server.">
                    {addressForm}
                  </Step>
                  <Step n={4} title="On the new machine, run the command and enter the code yourself." />
                  <Step n={5} title="In Machines, turn it on only if the fingerprints match exactly." />
                </ol>
              </div>
            </>
          ))}
          {error && <p role="alert" className={verbatim}>{error}</p>}
          <DialogFooter className={guided ? stickyFooterClass : undefined}>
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
