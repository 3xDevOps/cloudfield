import { type ReactNode, useRef, useState } from 'react'
import { useShallow } from 'zustand/react/shallow'
import { type Candidate, findExecutable, type Lookup } from '@/components/agents/find-executable'
import { SetupTerminal, type StopTerminal } from '@/components/agents/setup-terminal'
import { Button } from '@/components/ui/button'
import { Callout } from '@/components/ui/callout'
import { Code, well } from '@/components/ui/code'
import { FormField } from '@/components/ui/form-field'
import { Spinner } from '@/components/ui/spinner'
import { Textarea } from '@/components/ui/textarea'
import type { Api } from '@/lib/api'
import { message } from '@/lib/format'
import { shellQuote } from '@/lib/shell'
import type { AgentInfo } from '@/lib/types'
import { cn } from '@/lib/utils'
import { useStore } from '@/store'

/**
 * The person's command as it is typed: only a success closes the shell, so a failure stays on screen where it can be fixed. One that
 * keys at a prompt would change is quoted on one line.
 */
function installLine(command: string): string {
  if (!/[\n\t#!]/.test(command)) return `(${command}) && exit`
  // Typed as it is, a tab would complete a word and a ! recall a command.
  const quoted = command.replaceAll('\r', '').replaceAll('\\', '\\\\').replaceAll("'", '\\x27').replaceAll('!', '\\x21').replaceAll('\n', '\\n').replaceAll('\t', '\\t')
  return `(eval $'${quoted}') && exit`
}

/** One executable the search found, with the command that puts it in place. */
function Found({ candidate, label, primary = false, busy, disabled, onUse, children }: { candidate: Candidate; label: string; primary?: boolean; busy: boolean; disabled: boolean; onUse: () => void; children: ReactNode }) {
  return (
    <div className={cn(well, 'flex flex-wrap items-center gap-x-3 gap-y-2 px-3 py-2')}>
      <div className="flex min-w-0 flex-1 basis-64 flex-col gap-1">
        <p className="text-ui break-words text-text">{children}</p>
        <code className="font-code text-ui-sm break-words text-muted">{candidate.command}</code>
        {candidate.outsideHome && <p className="text-ui-sm text-muted">It is outside your home, so this also saves your Environment: new sessions start from the saved one.</p>}
      </div>
      <Button size="sm" variant={primary ? 'primary' : 'secondary'} busy={busy} disabled={disabled} onClick={onUse}>{label}</Button>
    </div>
  )
}

/**
 * Installs an agent with a command the person gives or confirms, run in a terminal under the step, then looks for its executable and
 * offers to put one that landed elsewhere in ~/.local/bin.
 */
export function CommandInstall({ agent, name, suggested = '', client, read, needs, canSearch, onInstalled }: {
  agent: AgentInfo
  name: string
  /** The vendor's own install command. */
  suggested?: string
  client: Api
  /** Reads the agent again. */
  read: () => Promise<AgentInfo>
  /** Whether the step still needs something of the agent, such as its Enhanced command. */
  needs: (agent: AgentInfo) => boolean
  canSearch: boolean
  onInstalled: () => void
}) {
  const executable = agent.executable ?? agent.name
  const [command, setCommand] = useState(suggested)
  /** When the install began. */
  const [running, setRunning] = useState<number | null>(null)
  const [ended, setEnded] = useState(false)
  const [searching, setSearching] = useState(false)
  const [lookup, setLookup] = useState<(Lookup & { enhancedMissing?: boolean }) | null>(null)
  const [using, setUsing] = useState<string | null>(null)
  const [error, setError] = useState<string | null>(null)
  const others = useStore(useShallow((s) => s.agentList?.agents.flatMap((other) => other.name === agent.name || !other.executable ? [] : [other.executable]) ?? []))
  const stop = useRef<StopTerminal | null>(null)
  const [stopping, setStopping] = useState(false)

  const look = async () => {
    setSearching(true)
    setError(null)
    setLookup(null)
    try {
      const next = await read()
      if (!needs(next)) {
        // A shell left at its prompt by a failed install would hold one of the Environment's few tabs.
        if (running === null || !stop.current) onInstalled()
        else {
          setStopping(true)
          stop.current(onInstalled, true)
        }
        return
      }
      if (next.installed === true) {
        setLookup({ enhancedMissing: true, added: [] })
        return
      }
      // After an install here, only what it added; else what the last hour did, without the other agents.
      const minutes = running === null ? 60 : Math.ceil((Date.now() - running) / 60_000) + 1
      setLookup(canSearch ? await findExecutable(client, executable, minutes, others) : { added: [] })
    } catch (err) {
      setError(message(err))
    } finally {
      setSearching(false)
    }
  }
  const put = async (line: string, save = false) => {
    setUsing(line)
    setError(null)
    try {
      const { exit_code, stderr } = await client.terminalExec(line)
      if (exit_code !== 0) throw new Error(stderr.trim() || `${line} exited ${exit_code}`)
      if (save) await client.envSave()
      await look()
    } catch (err) {
      setError(message(err))
    } finally {
      setUsing(null)
    }
  }
  const run = () => {
    setStopping(false)
    setEnded(false)
    setLookup(null)
    setError(null)
    setRunning(Date.now())
  }

  const target = `~/.local/bin/${executable}`
  const makeExecutable = `chmod +x ~/.local/bin/${shellQuote(executable)}`
  const report = (
    <>
      {searching && <p role="status" className="flex items-center gap-2 text-ui-sm text-muted"><Spinner />Looking for <Code>{executable}</Code> in your Environment…</p>}
      {error && <Callout tone="failed" role="alert"><span className="break-words">{error}</span></Callout>}
      {lookup && (
        <div className="flex min-w-0 flex-col gap-2">
          {lookup.enhancedMissing ? (
            <Callout tone="warning" role="status" title={`${name} is installed, but its Enhanced command is not in ~/.local/bin.`}>
              Install that too, or choose Standard above.
            </Callout>
          ) : lookup.found ? null : <Callout tone="warning" role="status" title={`${executable} is not installed yet.`}>
            {lookup.broken
              ? lookup.broken.link ? `${target} is a link to ${lookup.broken.link}, which does not exist.` : `${target} exists, but is not executable.`
              : `Sessions start it as ${target}, and there is no such file.`}
            {!lookup.found && canSearch && ` No command named ${executable} is on your Environment's PATH either.`}
            {!lookup.found && running !== null && ' If the install failed, its error is in the terminal.'}
            {!lookup.found && !lookup.added.length && ' If it installs a command with another name, add the agent again with that name.'}
          </Callout>}
          {lookup.broken && !lookup.broken.link && !lookup.broken.outside && (
            <Button size="sm" className="self-start" busy={using === makeExecutable} disabled={!!using} onClick={() => void put(makeExecutable)}>Make it executable</Button>
          )}
          {lookup.found && (
            <Found primary candidate={lookup.found} label={lookup.found.outsideHome ? 'Add it and save' : 'Link it'} busy={using === lookup.found.command} disabled={!!using} onUse={() => void put(lookup.found!.command, lookup.found!.outsideHome)}>
              <span className="font-medium">{name} is installed, but sessions cannot find it yet.</span> They look in ~/.local/bin; <Code>{executable}</Code> is at <Code>{lookup.found.path}</Code>.
            </Found>
          )}
          {!lookup.found && lookup.added.map((added) => (
            <Found key={added.path} candidate={added} label="Use this one" busy={using === added.command} disabled={!!using} onUse={() => void put(added.command)}>
              <Code>{added.path}</Code> was just added. Is it {name}?
            </Found>
          ))}
        </div>
      )}
    </>
  )

  if (running === null) {
    return (
      <form className="flex min-w-0 flex-col gap-3" onSubmit={(event) => {
        event.preventDefault()
        run()
      }}>
        <FormField
          label="Install command"
          help={suggested ? 'The maker’s own command. It runs in a terminal that opens here, in your Environment.' : `From ${name}’s own instructions. It runs in a terminal that opens here, in your Environment. npm and cargo already install into ~/.local there.`}
        >
          <Textarea required rows={1} spellCheck={false} autoComplete="off" placeholder="npm install -g mycli" className="font-code text-ui-sm" value={command} onChange={(event) => setCommand(event.target.value)} />
        </FormField>
        <div className="flex flex-wrap gap-2">
          <Button type="submit" variant={lookup?.found || lookup?.added.length ? 'secondary' : 'primary'} disabled={!command.trim()}>Run install</Button>
          <Button type="button" variant="secondary" busy={searching} onClick={() => void look()}>Find installed command</Button>
        </div>
        {report}
      </form>
    )
  }
  return (
    <SetupTerminal
      key={running}
      agent={agent.name}
      name={name}
      kind="install"
      line={installLine(command.trim())}
      client={client}
      stop={stop}
      onExit={() => {
        setEnded(true)
        void look()
      }}
      actions={(
        <>
          {!ended && <Button size="sm" variant="secondary" busy={searching} onClick={() => void look()}>Check now</Button>}
          <Button size="sm" variant="secondary" busy={stopping} onClick={() => {
            if (ended) return setRunning(null)
            setStopping(true)
            stop.current?.(() => setRunning(null))
          }}>{ended ? 'Change the command' : 'Stop and change the command'}</Button>
        </>
      )}
    >
      {!ended && !lookup && !searching && (
        <p role="status" className="text-ui-sm text-muted">
          Your command runs here, which can take a few minutes. Sign-in opens by itself once it succeeds. If it fails, fix it in the terminal, then choose Check now.
        </p>
      )}
      {report}
    </SetupTerminal>
  )
}
