import { Popover, PopoverContent, PopoverTrigger } from '@/components/ui/popover'
import { Ellipsis, KeyRound, LogIn, MessageCircleQuestion, RotateCw, Terminal, TriangleAlert } from '@/components/icons'
import { signedOutTitle } from '@/components/agents/agent-copy'
import { agentLabel } from '@/components/launch/modes'
import { Fragment, useEffect, useRef, useState } from 'react'
import { toast } from 'sonner'
import {
  AlertDialog,
  AlertDialogAction,
  AlertDialogCancel,
  AlertDialogContent,
  AlertDialogDescription,
  AlertDialogFooter,
  AlertDialogHeader,
  AlertDialogTitle,
} from '@/components/ui/alert-dialog'
import { AskAssistantButton } from '@/components/assistant/ask'
import { CloseWarnings, useCloseCheck, warningScroll } from '@/components/close-warnings'
import { Button } from '@/components/ui/button'
import { CalloutRow } from '@/components/ui/callout'
import { Code, CodeBlock } from '@/components/ui/code'
import { CopyButton } from '@/components/ui/copy-button'
import { api, ApiError } from '@/lib/api'
import { closeWarned } from '@/lib/close-check'
import { errorSentence } from '@/lib/format'
import { loginNameProblem } from '@/lib/login-name'
import { runLoginName } from '@/lib/run-account'
import { focusRingShown } from '@/lib/utils'
import type { AuthMethod, SessionItem } from '@/lib/session-types'
import { noSandbox, useMaySteer } from '@/routes/run/agent-callout'
import type { RunNavigation } from '@/routes/run/header'
import type { RunShells } from '@/routes/run/shells'
import { useStore } from '@/store'
import { isTerminal, type RunRecord } from '@/store/runs'
import type { AcpSession } from '@/store/sessions'
import { sessionLease } from '@/store/session-stream'
import { openSignIn, useCanSignIn } from '@/store/sign-in-dialog'

const adapterFailed = ['Enhanced agent failed', 'Enhanced agent exited', 'Agent connection lost', 'Conversation not restored']
const authError = /authentication required|authrequired|not logged in|not signed in/i

type SessionFailure =
  | { kind: 'adapter'; title: string; detail?: string; seq?: number }
  | { kind: 'auth'; detail?: string; seq?: number; stopped: boolean }

// internal/acphost/conn.go prefixes an agent's refusal of an ACP call with this, then its JSON.
const refusedCall = /acphost: session\/[\w/]+: (?=\{)/g

/**
 * The text with each refusal the agent gave an ACP call read as its message:
 * `open the agent conversation: acphost: session/new: {"code":-32000,"message":"Authentication required"}; <advice>`
 * reads `open the agent conversation: Authentication required; <advice>`. Everything else, and all from
 * `; stderr:` on, stays as the server wrote it.
 */
function agentWords(detail: string): string {
  const stderr = detail.indexOf('; stderr:')
  const head = stderr < 0 ? detail : detail.slice(0, stderr)
  let words = ''
  let from = 0
  for (const marker of head.matchAll(refusedCall)) {
    if (marker.index < from) continue
    const start = marker.index + marker[0].length
    for (let end = head.indexOf('}', start); end >= 0; end = head.indexOf('}', end + 1)) {
      let message: unknown
      try {
        message = (JSON.parse(head.slice(start, end + 1)) as { message?: unknown }).message
      } catch {
        continue
      }
      if (typeof message === 'string' && message) {
        words += head.slice(from, marker.index) + message
        from = end + 1
      }
      break
    }
  }
  return words + detail.slice(from)
}

function sessionFailure(session: AcpSession | undefined): SessionFailure | null {
  if (!session) return null
  let notice: SessionItem | undefined
  scan: for (let t = session.turns.length - 1; t >= 0; t--) {
    const items = session.turns[t]!.items
    for (let i = items.length - 1; i >= 0; i--) {
      const item = items[i]!
      if (item.kind === 'turn_start') break scan
      if (item.kind === 'notice' && item.notice && (adapterFailed.includes(item.notice.title) || item.notice.title === 'Prompt failed')) {
        notice = item
        break scan
      }
    }
  }
  const authNone = session.state?.auth?.authStatus?.kind === 'none'
  const detail = notice?.notice?.description
  const stopped = !!notice && !session.live && adapterFailed.includes(notice.notice!.title)
  if ((detail && authError.test(detail)) || authNone) return { kind: 'auth', detail: detail && agentWords(detail), seq: notice?.seq, stopped }
  if (stopped) return { kind: 'adapter', title: notice!.notice!.title, detail, seq: notice!.seq }
  return null
}

function RecoveryCommand({ command, standard = false }: { command: string; standard?: boolean }) {
  const source = useRef<HTMLPreElement>(null)
  return (
    <div className="my-1 flex min-w-0 items-center gap-1">
      <CodeBlock ref={source} aria-label={standard ? 'Standard command' : 'Sign-in command'} className="min-w-0 flex-1 p-2 whitespace-pre-wrap select-all">
        {command.split(' ').map((arg, i) => <Fragment key={i}>{i > 0 && ' '}<span className="whitespace-nowrap">{arg}</span></Fragment>)}
      </CodeBlock>
      <CopyButton text={command} label={standard ? 'Copy Standard command' : 'Copy sign-in command'} source={source} />
    </div>
  )
}

function OpenInStandard({ run, switchable, nav, codexLogin }: { run: RunRecord; switchable: boolean; nav: RunNavigation; codexLogin?: string }) {
  const [confirm, setConfirm] = useState(false)
  const [busy, setBusy] = useState(false)
  const singleSession = !!codexLogin && !run.account_login_per_use
  // A switch needs a conversation the agent reported, which one that never started has not.
  const [fresh, setFresh] = useState(!switchable && !singleSession)
  const check = useCloseCheck(confirm && !singleSession ? run.id : null, 'abandoned')
  if (singleSession && (!switchable || fresh)) {
    const name = run.account_login_name
    const valid = name && !loginNameProblem(name, [])
    return (
      <div role="status" className="order-last min-w-0 basis-full">
        <p>This ChatGPT login can run only one session at a time.</p>
        {!valid && <p>Find the login name with <Code>cloudfield agent logins codex --json</Code> on your computer.</p>}
        <p>End this session and free its sandbox. Then start a new Standard session{valid ? ' on your computer. Replace the example task with yours.' : ' with the verified login name.'}</p>
        {valid && <RecoveryCommand standard command={`cloudfield session "review the tests" --agent codex --mode standard --login ${name} --no-fallback`} />}
      </div>
    )
  }
  const act = async () => {
    setBusy(true)
    try {
      if (!fresh) {
        useStore.getState().upsertRun(await api.runModeSwitch(run.id, 'tui', sessionLease(useStore, run.id)))
        nav.go('terminal')
        return
      }
      const task = run.task_bytes === undefined ? run.task : (await api.runGet(run.id)).task
      const own = run.member_id === useStore.getState().info?.member.id
      if (codexLogin && !own) return
      const account = run.requested_account_member_id ?? run.account_member_id
      const extras = run.repos?.filter((repo) => !repo.primary).map((repo) => repo.workspace_id) ?? []
      const fallback = run.no_fallback ? { no_fallback: true } : run.fallback_account_member_ids?.length ? { fallback_account_member_ids: run.fallback_account_member_ids } : {}
      const next = await api.runLaunch({
        workspace_id: run.workspace_id,
        task,
        harness: run.harness,
        mode: 'tui',
        ...(run.model ? { model: run.model } : {}),
        ...(run.effort ? { effort: run.effort } : {}),
        ...(codexLogin ? { login: codexLogin, no_fallback: true } : own ? {
          ...(account && account !== run.member_id ? { account_member_id: account } : {}),
          ...fallback,
        } : {}),
        ...(own && run.children ? { children: run.children } : {}),
        ...(extras.length ? { extra_workspace_ids: extras } : {}),
      })
      useStore.getState().upsertRun(next)
      useStore.getState().upsertRun(await api.runClose(run.id, 'abandoned'))
      useStore.getState().navigate('run', { runId: next.id })
    } catch (err) {
      if (!fresh && err instanceof ApiError && err.data?.reason === 'session_not_reported') {
        setFresh(true)
        if (!singleSession) setConfirm(true)
      } else toast.error(`Open in Standard failed: ${errorSentence(err)}`)
    } finally {
      setBusy(false)
    }
  }
  return (
    <>
      <Button
        size="sm"
        variant="secondary"
        disabled={busy}
        hint={fresh ? 'Starts a new Standard session with the same task and closes this one' : 'Resumes this conversation in the agent’s own terminal'}
        onClick={() => (fresh ? setConfirm(true) : void act())}
      >
        Open in Standard
      </Button>
      <AlertDialog open={confirm} onOpenChange={setConfirm}>
        <AlertDialogContent size="md">
          <AlertDialogHeader>
            <AlertDialogTitle>Start a Standard session instead?</AlertDialogTitle>
            <AlertDialogDescription>
              {codexLogin ? (
                <>
                  Standard uses your private Codex <span className="inline-block max-w-full">login <Code className="wrap-anywhere">{runLoginName(run)}</Code></span> (billed per use) with no fallback. If the launch is refused, this session stays open.
                  <span className="mt-2 block">The new session starts the same task. This one closes without merging and keeps the conversation in its history.</span>
                </>
              ) : 'Cloudfield cannot move this conversation to Standard. It starts a new Standard session with the same task and closes this one without merging. The conversation so far stays in this session’s history.'}
            </AlertDialogDescription>
          </AlertDialogHeader>
          {check ? <CloseWarnings check={check} run={run} onLeave={() => setConfirm(false)} className={warningScroll} /> : <p className="text-ui-sm text-muted">Checking what closing affects…</p>}
          <AlertDialogFooter>
            <AlertDialogCancel className={focusRingShown}>Keep this session</AlertDialogCancel>
            <AlertDialogAction disabled={!check} onClick={() => void act()}>
              {closeWarned(check, 'abandoned') ? 'Close anyway and start Standard' : 'Start a Standard session'}
            </AlertDialogAction>
          </AlertDialogFooter>
        </AlertDialogContent>
      </AlertDialog>
    </>
  )
}

function LoginActions({ run, command, methods, shells, nav, secondary }: { run: RunRecord; command: string | undefined; methods: AuthMethod[]; shells: RunShells; nav: RunNavigation; secondary: boolean }) {
  const terminal = methods.filter((method) => method.type === 'terminal')
  const openShell = async (typed?: string) => {
    nav.go('terminal', { remember: false })
    const tab = await shells.open()
    const lease = sessionLease(useStore, run.id)
    if (!tab || !typed || !lease) return
    await api.devTerminalInput({ run_id: run.id, terminal_id: tab.terminal_id, incarnation: tab.incarnation, kind: 'text', text: typed, ...lease })
      .catch((err: unknown) => toast.error(`Could not type the login command: ${errorSentence(err)}`))
  }
  return (
    <>
      {terminal.map((method) => (
        <Button fold="@max-[38rem]/notice:sr-only" key={method.id} size="sm" variant={secondary ? 'secondary' : 'primary'} onClick={() => void openShell(command && [command, ...(method.args ?? [])].join(' '))}>
          <LogIn aria-hidden />{method.name}
        </Button>
      ))}
      <Button fold="@max-[38rem]/notice:sr-only" size="sm" variant={secondary || terminal.length ? 'secondary' : 'primary'} disabled={!shells.canAdd} onClick={() => void openShell()}>
        <Terminal aria-hidden />Open a terminal
      </Button>
    </>
  )
}

/** agent.login.list's added_refused for agent, read once while `enabled`; null until read. A failed read leaves Sign in offered: the sign-in dialog reads the list itself and shows the refusal. */
function useAddedRefused(agent: string, enabled: boolean): string | null {
  const [refused, setRefused] = useState<string | null>(null)
  useEffect(() => {
    if (!enabled) return
    let live = true
    api.agentLoginState(agent).then((state) => live && setRefused(state.added_refused || null), () => {})
    return () => { live = false }
  }, [agent, enabled])
  return enabled ? refused : null
}

export function SessionFailureCallout({ run, session, switchable, shells, nav }: {
  run: RunRecord
  session: AcpSession | undefined
  switchable: boolean
  shells: RunShells
  nav: RunNavigation
}) {
  const [retrying, setRetrying] = useState(false)
  const maySteer = useMaySteer(run)
  const viewer = useStore((s) => s.info?.member.id)
  const own = (run.account_member_id || run.member_id) === viewer
  const agent = useStore((s) => (s.agentList?.identity === s.identityKey ? s.agentList.agents.find((item) => item.name === run.harness) : undefined))
  const canSignIn = useCanSignIn()
  // The added login the session runs on; the default login otherwise.
  const added = run.account_login && run.account_login !== 'default' ? run.account_login : undefined
  const addedName = added && (run.account_login_name || added)
  const codexLogin = run.harness === 'codex' ? added : undefined
  const codexOwner = own && run.member_id === viewer
  const failure = sessionFailure(session)
  const addedRefused = useAddedRefused(run.harness, failure?.kind === 'auth' && !isTerminal(run.status) && own && !!added && !codexLogin && canSignIn)
  const signIn = own && canSignIn && !(added && addedRefused)
  // agent.list diagnoses only the default login.
  const signedOut = own && !added && agent?.login_problem ? agent : undefined
  // The conversation form under the sleep callout shows a restore's error with its own Retry; a sign-in can still be its cause.
  const conversationWaits = Boolean(run.conversation_error)
  // With no sandbox the agent's last failure is history: the sandbox line under it says why none runs and how to start one.
  if (!failure || isTerminal(run.status) || noSandbox(run) || conversationWaits && failure.kind === 'adapter') return null
  const target = { kind: 'failure' as const, workspace_id: run.workspace_id, run_id: run.id, failure: failure.kind, seq: failure.seq, label: failure.kind === 'auth' ? 'Agent not signed in' : failure.title }
  const retry = async () => {
    setRetrying(true)
    try {
      // A sleeping session cannot be paused, and its wake starts the agent.
      if (!run.asleep_since) await api.runPause(run.id)
      await api.runResume(run.id)
    } catch (err) {
      toast.error(`Retry Enhanced failed: ${errorSentence(err)}`)
    } finally {
      setRetrying(false)
    }
  }
  const retryButton = (variant?: 'secondary') => (
    <Button fold="@max-[34rem]/notice:sr-only" size="sm" variant={variant} disabled={retrying} hint={run.asleep_since ? undefined : 'Pauses and resumes the session, which starts the agent again'} onClick={() => void retry()}>
      <RotateCw aria-hidden />{retrying ? 'Retrying…' : 'Retry Enhanced'}
    </Button>
  )
  // Shown, not a hint, so that it reads on a touch screen. The sleep line under this one offers Resume to a member who may steer.
  const wakes = !run.asleep_since ? undefined
    : maySteer
      ? 'Retry Enhanced and Resume both wake the session and start the agent again.'
      : 'Retry Enhanced wakes the session and starts the agent again.'
  if (failure.kind === 'auth') {
    if (codexLogin) {
      const name = run.account_login_name
      const command = codexOwner && name && !loginNameProblem(name, [])
        ? `cloudfield agent login codex --as ${name} --replace${run.account_login_per_use ? ' --with-api-key' : ''}`
        : undefined
      const detail = failure.detail || session?.state?.auth?.authStatus?.label
      return (
        <CalloutRow
          key={codexLogin}
          mark={<KeyRound />} tone="warning"
          title={command ? <>Codex sign-in failed for login <Code>{name}</Code></> : 'Private Codex sign-in failed'}
          inline={detail}
          defaultOpen
          opensUp={false}
          actions={null}
        >
          {codexOwner ? (
            <>
              <p>Cloudfield can’t replace a login while a session or sandbox uses it.</p>
              <ol className="mt-1 list-decimal space-y-1">
                {!command && <li>On your computer, run <Code className="select-all">cloudfield agent logins codex --json</Code> to find this session’s login name and sign-in method.</li>}
                <li>End sessions on this login and free their sandboxes.</li>
                <li>
                  {command ? (
                    <>
                      Run this command on your computer.
                      <RecoveryCommand command={command} />
                      {run.account_login_per_use ? 'Enter the key at the hidden prompt.' : 'Use the device code with the same ChatGPT account.'}
                    </>
                  ) : <>Repeat the original sign-in command with <Code>--replace</Code>, keeping the same name and method.</>}
                </li>
                <li>Start a new session{command ? <> with <Code>--login {name}</Code></> : ' on that login'}.</li>
              </ol>
            </>
          ) : <p>Ask the owner of this private Codex login to sign in again and start a new session.</p>}
          {detail && <pre className="mt-1 max-h-40 overflow-y-auto font-code text-ui-sm break-words whitespace-pre-wrap text-muted">{detail}</pre>}
        </CalloutRow>
      )
    }
    // Signing in restarts no agent that failed to start.
    const { stopped } = failure
    const retryLabel = conversationWaits ? 'Retry' : 'Retry Enhanced'
    const then = stopped ? `then choose ${retryLabel}` : 'then send your message again'
    const label = session?.state?.auth?.authStatus?.label
    const methods = session?.state?.auth_methods ?? []
    const alternatives = (
      <>
        <LoginActions run={run} command={session?.state?.agent_command} methods={methods} shells={shells} nav={nav} secondary={signIn} />
        {stopped && !conversationWaits && retryButton('secondary')}
        <AskAssistantButton fold="@max-[38rem]/notice:sr-only" size="sm" variant="secondary" ask={{ draft: 'Help me sign the agent in', attachments: [target] }}><MessageCircleQuestion aria-hidden />Ask the assistant</AskAssistantButton>
      </>
    )
    return (
      <CalloutRow
        mark={<KeyRound />} tone="warning"
        title={signedOut ? signedOutTitle(signedOut) : addedName ? `${agentLabel(agent, run.harness)}'s sign-in to ${addedName} was refused` : 'The agent is not signed in'}
        inline={failure.detail || (signedOut?.login_blocks_launch && signedOut.login_problem) || addedRefused || label}
        note={stopped && !conversationWaits && wakes}
        // Signing in again does not fix a session on an added login; only its steps say so.
        defaultOpen={!!added && signIn}
        actions={
          <>
            {signIn && <Button size="sm" hint={addedName ? undefined : `Opens the sign-in dialog; ${then}`} onClick={() => openSignIn({ agent: run.harness, mode: 'again', login: added, name: added && run.account_login_name })}>{addedName ? `Sign in to ${addedName} again` : 'Sign in again'}</Button>}
            <div className="flex items-center gap-1 @max-[27rem]/notice:hidden">{alternatives}</div>
            <Popover>
              <PopoverTrigger asChild>
                <Button size="icon-sm" variant="ghost" label="More sign-in actions" className="@min-[27rem]/notice:hidden"><Ellipsis /></Button>
              </PopoverTrigger>
              <PopoverContent side="top" align="end" className="flex w-fit flex-col gap-1 p-1">{alternatives}</PopoverContent>
            </Popover>
          </>
        }
      >
        {signedOut ? (
          <>
            <p>Sign in again, or log in from a terminal in this session, {then}.</p>
            {signedOut.login_blocks_launch && <p className="mt-1 font-code text-ui-sm break-words">{signedOut.login_problem}</p>}
          </>
        ) : own && added && signIn ? (
          <p>{label ? `${label}. ` : ''}This session keeps its old sign-in until it ends. Sign in to {addedName} again, then start a new session on {addedName}, or log in from a terminal in this session and {stopped ? `choose ${retryLabel}` : 'send your message again'}.</p>
        ) : own ? (
          <>
            <p>{label ? `${label}. ` : ''}Log the agent in from a terminal in this session, {then}.</p>
            {added && addedRefused && <p className="mt-1 font-code text-ui-sm break-words">{addedRefused}</p>}
          </>
        ) : addedName ? (
          <p>{label ? `${label}. ` : ''}This session signs in with another member's login {addedName}. Its owner signs it in again with Sign in again on its row on their Agents page; this session keeps its old sign-in until it ends, so start a new session after that.</p>
        ) : (
          <p>{label ? `${label}. ` : ''}This session signs in with another member's account. They sign in again on their Agents page or with <code className="font-code">cloudfield agent login {run.harness}</code>; {then}.</p>
        )}
        {methods.length > 0 && (
          <ul className="mt-1 list-disc pl-5 text-ui-sm">
            {methods.map((method) => <li key={method.id}>{method.name}{method.description ? `: ${method.description}` : ''}</li>)}
          </ul>
        )}
        {failure.detail && <pre className="mt-1 max-h-40 overflow-y-auto font-code text-ui-sm break-words whitespace-pre-wrap text-muted">{failure.detail}</pre>}
      </CalloutRow>
    )
  }
  return (
    <CalloutRow
      mark={<TriangleAlert />} tone="failed"
      title={failure.title}
      inline={failure.detail?.match(/^\w*Error: .*/m)?.[0] ?? failure.detail}
      note={wakes}
      actions={
        <>
          {retryButton()}
          {codexLogin && !codexOwner
            ? <span>Only the owner of this private Codex login can open it in Standard.</span>
            : <OpenInStandard run={run} switchable={switchable} nav={nav} codexLogin={codexLogin} />}
          <AskAssistantButton fold="@max-[38rem]/notice:sr-only" size="sm" variant="secondary" ask={{ draft: 'Fix this', attachments: [target] }}><MessageCircleQuestion aria-hidden />Fix this</AskAssistantButton>
        </>
      }
    >
      {failure.detail && <pre className="max-h-40 overflow-y-auto font-code text-ui-sm break-words whitespace-pre-wrap">{failure.detail}</pre>}
    </CalloutRow>
  )
}
