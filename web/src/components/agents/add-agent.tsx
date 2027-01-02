import { useState } from 'react'
import { Button } from '@/components/ui/button'
import { Callout } from '@/components/ui/callout'
import { Code } from '@/components/ui/code'
import { Collapsible, CollapsibleContent, CollapsibleTrigger } from '@/components/ui/collapsible'
import { FormField } from '@/components/ui/form-field'
import { Input } from '@/components/ui/input'
import type { Api } from '@/lib/api'
import { message } from '@/lib/format'
import type { AgentInfo } from '@/lib/types'

/** Deliberately naive - no quoting or escapes: these are argv templates like `claude {task}`, not shell commands. */
export function splitArgv(template: string): string[] {
  return template.split(' ').filter((w) => w !== '')
}

const code = 'font-code text-ui-sm'

export function AddAgent({
  client,
  onAdded,
  onCancel,
}: {
  client: Api
  onAdded: (agent: AgentInfo) => void
  onCancel: () => void
}) {
  const [name, setName] = useState('')
  const [standard, setStandard] = useState<string | null>(null)
  const [background, setBackground] = useState<string | null>(null)
  const [enhanced, setEnhanced] = useState('')
  const [mode, setMode] = useState('')
  const [login, setLogin] = useState('')
  const [busy, setBusy] = useState(false)
  const [error, setError] = useState<string | null>(null)
  const trimmed = name.trim()
  const base = trimmed || 'myagent'
  const standardValue = standard ?? `${base} {task}`
  const tui = splitArgv(standardValue)
  const defaultBackground = `${tui[0] ?? base} -p {task}`
  const backgroundValue = background ?? defaultBackground

  const submit = async () => {
    setBusy(true)
    setError(null)
    try {
      const acp = splitArgv(enhanced)
      const credentials = login.trim() ? [login.trim()] : []
      await client.agentRegister({
        name: trimmed,
        executable: tui[0] ?? '',
        tui_args: tui,
        headless_args: splitArgv(backgroundValue.trim() || defaultBackground),
        ...(acp.length ? { acp_args: acp } : {}),
        ...(acp.length && mode.trim() ? { acp_mode: mode.trim() } : {}),
        ...(credentials.length ? { credential_paths: credentials } : {}),
      })
      const listed = (await client.agentList()).find((agent) => agent.name === trimmed)
      if (!listed) throw new Error(`agent.list does not list ${trimmed} after agent.register`)
      onAdded(listed)
    } catch (err) {
      setError(message(err))
    } finally {
      setBusy(false)
    }
  }

  return (
    <form
      aria-label="Add agent"
      className="flex max-w-xl min-w-0 flex-col gap-4"
      onSubmit={(event) => {
        event.preventDefault()
        void submit()
      }}
    >
      <h2 className="text-title text-text">Add agent</h2>
      <p className="text-ui text-text">Any coding CLI can run as an agent. Next, you install it and sign in.</p>
      <FormField label="Name" help="Shown in New session. No spaces.">
        <Input autoFocus required placeholder="mycli" autoComplete="off" spellCheck={false} value={name} onChange={(event) => setName(event.target.value)} />
      </FormField>
      <FormField label="Command that starts it" help={<>Its first word is the command, not a path. Cloudfield puts your task where <Code>{'{task}'}</Code> is. Leave it out if the CLI takes no task when it starts.</>}>
        <Input required className={code} autoComplete="off" spellCheck={false} value={standardValue} onChange={(event) => setStandard(event.target.value)} />
      </FormField>
      <Collapsible>
        <CollapsibleTrigger>Optional settings</CollapsibleTrigger>
        <CollapsibleContent className="flex flex-col gap-4 pt-3">
          <p className="text-ui-sm text-muted">{trimmed || 'The agent'} works in Standard without these. To change them later, choose Add agent and give the same name: it replaces this one.</p>
          <FormField label="Login file" optional help="A file that exists only once you are signed in, such as ~/.mycli/auth.json. With it, Cloudfield can tell when you are signed in.">
            <Input className={code} autoComplete="off" spellCheck={false} placeholder="~/.mycli/auth.json" value={login} onChange={(event) => setLogin(event.target.value)} />
          </FormField>
          <FormField label="Background command" optional help="Does the task once with no terminal, then exits. Used only for Background sessions.">
            <Input className={code} autoComplete="off" spellCheck={false} value={backgroundValue} onChange={(event) => setBackground(event.target.value)} />
          </FormField>
          <FormField label="Enhanced command" optional help="For a CLI that speaks the Agent Client Protocol (ACP). Its messages and tool calls then show in Chat.">
            <Input className={code} autoComplete="off" spellCheck={false} placeholder="mycli acp" value={enhanced} onChange={(event) => setEnhanced(event.target.value)} />
          </FormField>
          <FormField label="Enhanced start mode" optional help="The ACP session mode to start in. Pick one that does not ask before each tool, or the agent waits for you.">
            <Input className={code} autoComplete="off" spellCheck={false} disabled={!enhanced.trim()} value={mode} onChange={(event) => setMode(event.target.value)} />
          </FormField>
        </CollapsibleContent>
      </Collapsible>
      {error && <Callout tone="failed" role="alert" title="Agent not added">{error}</Callout>}
      <div className="flex flex-wrap gap-2">
        <Button type="submit" busy={busy} disabled={!trimmed || tui.length === 0}>
          Add agent
        </Button>
        <Button type="button" variant="secondary" onClick={onCancel}>
          Cancel
        </Button>
      </div>
    </form>
  )
}
