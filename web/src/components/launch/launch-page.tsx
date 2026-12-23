import { memo, useCallback, useEffect, useId, useLayoutEffect, useMemo, useRef, useState } from 'react'
import { toast } from 'sonner'
import { useDictating } from '@/components/dictation/state'
import { launchDraftGatewayPending, type BranchStart, type LaunchDraft } from '@/components/launch/draft'
import { BranchPicker, useBranchNote } from '@/components/launch/branch-picker'
import { refusalNotes, signedOutNote } from '@/components/launch/agent-picker'
import { AccountPicker, readiness, useAccountStatus } from '@/components/launch/account-picker'
import { agentLabel, refusals } from '@/components/launch/modes'
import { loginAgent } from '@/components/agents/agent-logins'
import { useCodexPicker } from '@/components/launch/codex-login-picker'
import { LoginPicker, loginNotes, modelLimited, MoveChoice, useOwnLogins, usePayer } from '@/components/launch/login-picker'
import { automaticFallback, BranchField, ChildRunsOption, type ChildRunsChoice, fallbackParams, FallbackOptions, ownLoginsOnly, RunLimitsOption, WorkspacePicker } from '@/components/launch/launch-options'
import { launchMachines, MachinePicker } from '@/components/launch/machine-picker'
import { useModelSelection } from '@/components/launch/model-picker'
import { note, NotesDrawer, quickAction, type Note } from '@/components/launch/launch-note'
import { PermissionTrack, permissionFeature, permissionLabel, permissionTone } from '@/components/launch/permission-control'
import { PermissionPromptsControl, permissionPromptSelection, promptTone } from '@/components/launch/permission-prompts-control'
import { conversationBegun } from '@/components/launch/conversation-begun'
import { ExtraRepos } from '@/components/launch/extra-repos'
import { handLaunchImages, hasLaunchImages, useLaunchImages } from '@/components/launch/launch-images'
import { ClosedDrafts, LinkedIssue, OfferedFollowUp, OfferedIssue } from '@/components/launch/linked-issue'
import { LaunchBox } from '@/components/launch/launch-box'
import { beginLeave, endLeave, fieldLeave, useLaunchHeld, useLaunchLeave } from '@/components/launch/launch-leave'
import { needsTask, useAgentChoice } from '@/components/launch/run-fields'
import { LaunchStations } from '@/components/launch/launch-stations'
import { PageTrack, type Press } from '@/components/launch/launch-track'
import { emptyLimits, loweredText, parseLimits, useServerRunLimits } from '@/components/launch/run-limits'
import { useWarmBase } from '@/components/launch/warm-base'
import { fallbackFromSaved, fallbackToSaved, SaveAccountDefault, SavedIssues, savedOwnLogins } from '@/components/launch/saved-defaults'
import { HoldingSandboxes, holdingSandboxes, useReleases } from '@/components/launch/holding-sandboxes'
import { AdoptCommand, adoptCommand, SetupOutput, setupOutput } from '@/components/launch/setup-output'
import { X } from '@/components/icons'
import { StreamField } from '@/components/stream-field'
import { Button } from '@/components/ui/button'
import { Callout } from '@/components/ui/callout'
import { offersAgents, SubsessionAgents } from '@/components/launch/subsession-agents'
import { Kbd } from '@/components/ui/kbd'
import { ViewHeader } from '@/components/view-header'
import { api, ApiError, codeUnavailable, type RunLaunchParams } from '@/lib/api'
import { launchWaitFeature, machinesFeature, type PermissionPrompts } from '@/lib/types'
import { sendLaunchImages } from '@/routes/run/launch-images'
import { autoAllowFeature, permissionPromptDefaultsFeature } from '@/routes/run/auto-allow'
import { useClock } from '@/lib/clock'
import { mobileScreen, useIsMobile } from '@/lib/breakpoints'
import { message } from '@/lib/format'
import { multiRepoFeature, multiRepoMethod } from '@/lib/repos'
import type { AgentLogin, Member, Permission, Run } from '@/lib/types'
import { isPress, shortcutLabel, useKeybindings } from '@/lib/keybindings'
import { historyDepth, hrefFor } from '@/lib/url-state'
import { randomID } from '@/lib/utils'
import { Tip } from '@/routes/run/composer-box'

import { type RootState, sameIdentity, useStore } from '@/store'
import { useChildSettings, useChildSettingsRead } from '@/store/children'
import { rememberChoice, saveLaunchDefaults, useLaunchDefaultsRead } from '@/store/launch-defaults'
import { useLoginUsage } from '@/components/agents/agent-usage'
import { useCapability, useCommandName, useIsWorkspaceAdmin, useLoginsServer, useSelf } from '@/store/hooks'
import { openSignIn, useCanSignIn, useSignInDialog } from '@/store/sign-in-dialog'

// A launch refused because an added login is signed out names it (internal/scheduler/agent_logins_launch.go).
const signedOutLogin = /\blogin is signed out: login ([^:\s]+): /

/** The New session page. Left with its draft kept, the form stays mounted and shut, so its state is there when it opens again.
 * Esc, Cancel, Delete draft and Close call `onLeave` as they leave. After a launch it stays on screen while it hands over to the session. */
export function LaunchPage({ open = true, onLeave }: { open?: boolean; onLeave?: () => void }) {
  const page = useRef<HTMLElement>(null)
  const phone = useIsMobile()
  const [identityKey] = useState(() => useStore.getState().identityKey)
  const [restored] = useState(() => useStore.getState().launchDraft)
  const [draftID] = useState(() => restored?.id ?? randomID('launch-draft'))
  const ended = useRef(false)
  // Set by what leaves the page keeping the form as it is; a page left any other way drops a form with nothing in it.
  const kept = useRef(false)
  const [reopened, setReopened] = useState(restored?.reopened ?? false)
  const storageFailed = useRef(false)
  const choiceEdited = useRef(false)
  const [pickedWorkspace, setPickedWorkspace] = useState<string | null>(() => (restored ? restored.workspace ?? null : useStore.getState().paletteLaunchFollowUp?.workspace ?? null))
  const [last] = useState(() => (window.matchMedia(mobileScreen).matches ? lastSession(useStore.getState()) : undefined))
  const activeWorkspace = useStore((s) => s.activeWorkspace)
  const workspaces = useStore((s) => s.workspaces)
  const suggestedWorkspace = last?.workspace_id && workspaces[last.workspace_id] ? last.workspace_id : activeWorkspace
  const workspaceID = pickedWorkspace
    ? workspaces[pickedWorkspace] ? pickedWorkspace : activeWorkspace
    : suggestedWorkspace
  const workspace = useStore((s) => s.workspaces[workspaceID])
  const navigate = useStore((s) => s.navigate)
  const upsertRun = useStore((s) => s.upsertRun)
  const self = useStore((s) => s.info?.member)
  const features = useStore((s) => s.info?.features)
  const cap = useCapability()
  const allWorkspaces = useMemo(() => Object.values(workspaces).sort((a, b) => a.name.localeCompare(b.name)), [workspaces])
  const extraOptions = useMemo(() => allWorkspaces.filter((item) => item.id !== workspaceID), [allWorkspaces, workspaceID])
  const [extras, setExtras] = useState<string[]>(restored?.extras ?? [])
  const identity = useSelf()
  const ownAccountID = identity?.id ?? self?.id ?? ''
  const reposOffered = extraOptions.length > 0 && cap.hasMethod(multiRepoMethod) &&
    (features?.includes(multiRepoFeature) ?? false)
  // The page stays open while the sidebar switches workspace, so the new primary may be among the picked extras.
  const pickedExtras = extras.filter((id) => extraOptions.some((item) => item.id === id))
  const extraRepos = reposOffered && pickedExtras.length ? { extra_workspace_ids: pickedExtras } : {}
  const [accounts, setAccounts] = useState<Member[]>(self ? [self] : [])
  const [accountsRead, setAccountsRead] = useState(false)
  const [accountsReadError, setAccountsReadError] = useState<string | null>(null)
  const [accountAttempt, setAccountAttempt] = useState(0)
  const [account, setAccount] = useState(restored?.account ?? self?.id ?? '')
  const accountPicked = useRef(false)
  const fallbackPicked = useRef(false)
  const [fallback, setFallback] = useState(restored?.fallback ?? automaticFallback)
  const [signInsClosed, setSignInsClosed] = useState(0)
  const accountStatus = useAccountStatus(accounts, ownAccountID, api, signInsClosed)
  const [savedAttempt, setSavedAttempt] = useState(0)
  const savedRead = useLaunchDefaultsRead(api, savedAttempt)
  const saved = savedRead.result
  const savesDefaults = cap.hasMethod('launch.defaults.set')
  // local: preset while the saved choices could not be read, so a later
  // successful read presets again.
  const [preset, setPreset] = useState<'pending' | 'local' | 'done'>(restored ? 'done' : 'pending')
  const [pick, setPick] = useState(0)
  const childRunsOffered = cap.hasMethod('run.children.allow')
  const [childAttempt, setChildAttempt] = useState(0)
  const childSettings = useChildSettingsRead(api, childAttempt)
  const childReadError = useChildSettings((s) => s.error)
  const launchDraftError = useStore((s) => s.launchDraftError)
  const clearLaunchDraftError = useStore((s) => s.clearLaunchDraftError)
  const [childRuns, setChildRuns] = useState<ChildRunsChoice>(restored?.childRuns ?? '')
  const limitsOffered = cap.hasMethod('server.run_limits')
  const serverLimits = useServerRunLimits(api, limitsOffered)
  const [limits, setLimits] = useState(restored?.limits ?? emptyLimits)
  const joined = useStore((s) => s.machines)
  const mainName = useStore((s) => s.mainServerName)
  const [machine, setMachine] = useState(restored?.machine ?? '')
  const machinesOff = useStore((s) => s.machinesOff)
  const pickable = machinesOff ? [] : launchMachines(joined)
  const machineOffered = (features?.includes(machinesFeature) ?? false) && (pickable.length > 0 || machine !== '')
  const permissionOffered = features?.includes(permissionFeature) ?? false
  const launchWaits = features?.includes(launchWaitFeature) ?? false
  const [permission, setPermission] = useState<Permission>(restored?.permission ?? 'default')
  // A saved choice read after the member picked a tier must not replace it.
  const permissionPicked = useRef(false)
  const [prompts, setPrompts] = useState<PermissionPrompts['state'] | null>(null)
  const choice = useAgentChoice({ account, ownAccountID, saved: savedRead, hold: preset === 'pending', pick, fallback: last?.harness, initial: restored ?? undefined, open })
  const { agents, agentError, harness, mode, model, effort, noAgents } = choice
  const [prefill] = useState(() => useStore.getState().paletteLaunchTask)
  const offeredTask = useStore((s) => s.paletteLaunchTask)
  const offered = useStore((s) => s.paletteLaunchLinear)
  // The offer the form took, by identity: the same issue offered again after Unlink is a new offer. A draft already linked to it has taken it.
  const [taken, setTaken] = useState(() => (restored && restored.linear?.url !== offered?.url ? null : offered))
  const [link, setLink] = useState(restored ? restored.linear ?? null : offered)
  const pending = offered && offered !== taken && offered.url !== link?.url ? offered : null
  const [task, setTask] = useState(restored?.task ?? prefill)
  const [branch, setBranch] = useState(restored?.branch ?? '')
  const [startWorkspace, setStartWorkspace] = useState(restored?.workspace ?? workspaceID)
  const [selectedStart, setSelectedStart] = useState<BranchStart | undefined>(restored?.start)
  if (startWorkspace !== workspaceID) {
    setStartWorkspace(workspaceID)
    setSelectedStart(undefined)
  }
  const startOffered = features?.includes('branch-start')
  const [resolvedBase, setResolvedBase] = useState<{ workspaceID: string; branch?: string }>()
  useEffect(() => {
    if (!open || !startOffered || !workspaceID) return
    let stale = false
    // Mirror status is local. Don't enumerate remote branches just to show the default.
    void api.workspaceMirrorStatus(workspaceID).then((mirror) => {
      if (!stale) setResolvedBase({ workspaceID, branch: mirror.enabled ? mirror.branch : workspace?.base_branch })
    }, () => {
      // A launch can still use the server default or an explicitly chosen branch.
      if (!stale) setResolvedBase(undefined)
    })
    return () => { stale = true }
  }, [open, startOffered, workspaceID, workspace?.base_branch])
  const defaultBranch = !startOffered ? workspace?.base_branch : resolvedBase?.workspaceID === workspaceID ? resolvedBase.branch : undefined
  const start = startOffered ? selectedStart : undefined
  const continuing = start && ('number' in start || start.continue)
  const pictures = useLaunchImages()
  const imagesOffered = cap.hasMethod('terminal.image') && cap.hasMethod('run.inject')
  const offeredFollowUp = useStore((s) => s.paletteLaunchFollowUp)
  // The follow-up whose question a successful launch settles, and the last follow-up offer the person used or kept the draft over.
  const [followUp, setFollowUp] = useState(() => (restored ? restored.followUp ?? null : offeredFollowUp))
  const [answeredOffer, setAnsweredOffer] = useState(() => (restored ? null : offeredFollowUp))
  const closedDrafts = useStore((s) => s.closedLaunchDrafts)
  const pendingFollowUp = offeredFollowUp && offeredFollowUp !== answeredOffer && (offeredFollowUp.question !== followUp?.question || offeredTask !== task) ? offeredFollowUp : null
  // Text from the Linear page is the member's own pick, not text shared from another app.
  const [handed, setHanded] = useState(() => (offered || !prefill ? null : { text: prefill, title: offeredFollowUp ? followUpNotice : sharedNotice }))
  const shared = handed && task === handed.text ? handed.title : undefined
  const offers = (
    <>
      {closedDrafts.length > 0 && <ClosedDrafts drafts={closedDrafts} onRestore={(id) => restoreClosed(id)} onDiscard={(id) => discardClosed(id)} />}
      {pending && <OfferedIssue draft={link} offered={pending} onUse={() => { setTask(offeredTask); setLink(pending); setTaken(pending); setFollowUp(null) }} />}
      {pendingFollowUp && (
        <OfferedFollowUp
          onUse={() => {
            setTask(offeredTask)
            setHanded({ text: offeredTask, title: followUpNotice })
            setPickedWorkspace(pendingFollowUp.workspace)
            setLink(null)
            setFollowUp(pendingFollowUp)
            setAnsweredOffer(pendingFollowUp)
          }}
          onKeep={() => setAnsweredOffer(pendingFollowUp)}
        />
      )}
    </>
  )
  const [error, setError] = useState<string | null>(null)
  const [setup, setSetup] = useState<string | null>(null)
  const [branchRefused, setBranchRefused] = useState(false)
  // A draft that starts from a branch or pull request opens with its starting point and its warnings in view.
  const [holding, setHolding] = useState<ReturnType<typeof holdingSandboxes>>(null)
  const release = useReleases(holding)
  const [unadopted, setUnadopted] = useState<{ workspace: string; command: string } | null>(null)
  const isAdmin = useIsWorkspaceAdmin(unadopted?.workspace)
  const cli = useCommandName()
  const [launching, setLaunching] = useState(false)
  const [press, setPress] = useState<Press | null>(null)
  const handingOver = useLaunchHeld()
  // Held over its session after a launch, the page keeps showing what it showed when Launch was accepted.
  const showing = open || handingOver

  const errorCallout = useRef<HTMLDivElement>(null)
  const closeNotes = useRef<() => boolean>(null)
  const shown = useRef(true)
  const sharedAccount = account !== '' && account !== ownAccountID
  const codex = useCodexPicker({
    agent: agents ? choice.agent : undefined, owner: ownAccountID, account, permission, open: showing,
    initial: restored?.codexLogin, disabled: launching, onChange: () => setError(null),
  })
  const loginsServer = useLoginsServer()
  const loginsOffered = showing && !sharedAccount && harness === loginAgent && loginsServer
  const [loginAttempt, setLoginAttempt] = useState(0)
  const ownRead = useOwnLogins(api, loginsOffered, loginAttempt)
  const ownLogins = ownRead?.logins ?? null
  const addedRefused = ownRead?.addedRefused ?? undefined
  const severalLogins = !!ownLogins && ownLogins.length > 1
  // A failed read matters only with a login picked or several known from the last read.
  const [knewSeveral, setKnewSeveral] = useState(false)
  if (ownLogins && knewSeveral !== severalLogins) setKnewSeveral(severalLogins)
  const [login, setLogin] = useState(restored?.login ?? null)
  const canSignIn = useCanSignIn()
  const pickAdded = (added: AgentLogin) => {
    setLogin({ id: added.id, name: added.name })
    setLoginAttempt((n) => n + 1)
  }
  // A sign-in opened from here shows what it changed once its dialog closes.
  const signingIn = useSignInDialog((s) => s.target !== null)
  const [wasSigningIn, setWasSigningIn] = useState(signingIn)
  if (signingIn !== wasSigningIn) {
    setWasSigningIn(signingIn)
    if (!signingIn) {
      choice.reload()
      setLoginAttempt((n) => n + 1)
      setSignInsClosed((n) => n + 1)
    }
  }
  const picked = login ? ownLogins?.find((item) => item.id === login.id) : undefined
  const pickedLogin = loginsOffered && picked ? picked.id : ''
  const pickedAdded = pickedLogin && pickedLogin !== 'default' ? picked : undefined
  // A picked login is sent only once a fresh read of the list holds it; until then the launch waits.
  const loginWait = loginsOffered && login && !picked ? (ownRead === null ? 'reading' : ownRead.error !== null ? 'unread' : 'gone') : null
  // For a member who saved "your logins only", read several logins before or picked one, the list decides what is sent:
  // Launch waits while it is read, and a failed read keeps the several-logins form, so the saved choice is sent and saved unchanged.
  const listMatters = loginsOffered && (savedOwnLogins(saved?.defaults, ownAccountID) || knewSeveral || !!login)
  const ownForm = severalLogins || (listMatters && !ownLogins)
  // A lone default login has no other login to start on instead, so its usage changes nothing here.
  const ownUsage = useLoginUsage(api, severalLogins && accountsRead && !accountsReadError && accounts.length === 1 && cap.hasMethod('account.usage')
    ? ownLogins.filter((item) => item.kind === 'subscription') : undefined)
  const accountName = accounts.find((member) => member.id === account)?.display_name ?? account
  const taskMissing = needsTask(mode, task)
  const promptSetting = saved?.permission_prompts
  const promptDefaults = features?.includes(permissionPromptDefaultsFeature) ?? false
  const promptsOffered = promptDefaults || (promptSetting && mode === 'acp' && features?.includes(autoAllowFeature))
  const promptSelection = promptsOffered
    ? permissionPromptSelection({ value: prompts, setting: promptSetting, mode, agent: choice.agent, defaults: promptDefaults })
    : undefined
  const promptsChoice = promptSelection && (
    <PermissionPromptsControl selection={promptSelection} onChange={setPrompts} disabled={launching} />
  )
  useWarmBase(open && cap.hasMethod('workspace.mirror.warm') ? workspaceID : '', task)
  const dictating = useDictating()
  useEffect(() => {
    if (!error) return
    // A refused branch name takes focus, so it can be corrected and launched again with Enter.
    if (branchRefused) document.getElementById('launch-branch')?.focus()
    errorCallout.current?.scrollIntoView({ block: 'nearest' })
  }, [error, branchRefused])

  useEffect(() => {
    shown.current = open
    return () => { shown.current = false }
  }, [open])

  useEffect(() => {
    if (!open) return
    let live = true
    setAccountsRead(false)
    setAccountsReadError(null)
    if (!cap.hasMethod('account.list')) {
      setAccounts(self ? [self] : [])
      setAccount(self?.id ?? ownAccountID)
      setAccountsRead(true)
      return () => { live = false }
    }
    api.accountList().then((access) => {
      if (!live) return
      setAccounts(access.accounts.some((member) => member.id === ownAccountID) || !self ? access.accounts : [self, ...access.accounts])
      setAccount((current) => current || access.accounts[0]?.id || '')
      setAccountsRead(true)
    }).catch((err: unknown) => {
      if (!live) return
      setAccountsReadError(message(err))
      setAccountsRead(true)
    })
    return () => { live = false }
  }, [open, ownAccountID, self, accountAttempt, cap])

  useEffect(() => {
    if (!accountsRead || accountsReadError || accounts.some((member) => member.id === account)) return
    setAccount(accounts.find((member) => member.id === ownAccountID)?.id ?? accounts[0]?.id ?? '')
  }, [account, accounts, accountsRead, accountsReadError, ownAccountID])

  useEffect(() => {
    if (preset === 'done' || !savedRead.fresh || !accountsRead || accountsReadError) return
    if (preset === 'local' && (savedRead.error !== null || !saved)) return
    if (preset === 'local') setPick((n) => n + 1)
    setPreset(savedRead.error === null ? 'done' : 'local')
    if (!saved) return
    const { account_member_id: savedAccount, fallback: savedFallback, permission: savedPermission } = saved.defaults
    if (savedPermission && !permissionPicked.current) setPermission(savedPermission)
    const refused = saved.invalid?.some((issue) => issue.field === 'account_member_id')
    const usable = savedAccount && !refused && accounts.some((member) => member.id === savedAccount)
    if (!accountPicked.current) setAccount((current) => usable ? savedAccount : ownAccountID || current)
    if (!fallbackPicked.current) setFallback(fallbackFromSaved(savedFallback, accounts))
  }, [preset, savedRead.fresh, savedRead.error, saved, accounts, accountsRead, accountsReadError, ownAccountID])

  const current = (): LaunchDraft => ({
    version: 1, id: draftID, workspace: workspaceID, extras, account, fallback,
    permission, childRuns, limits, harness, mode, model, effort, task,
    ...(link ? { linear: link } : {}),
    ...(branch ? { branch } : {}),
    ...(machine ? { machine } : {}),
    ...(selectedStart && { start: selectedStart }),
    ...(login ? { login } : {}),
    ...(codex.pick && { codexLogin: codex.pick }),
    ...(followUp ? { followUp } : {}),
    ...(reopened ? { reopened } : {}),
  })

  useEffect(() => {
    const state = useStore.getState()
    if (ended.current || state.identityKey !== identityKey || (!open && state.launchDraft?.id !== draftID)) return
    const failure = state.setLaunchDraft(current(), !launchDraftError)
    if (failure && !storageFailed.current) toast.error(`Draft could not be saved in this browser: ${failure}`)
    storageFailed.current = failure !== null
  }, [identityKey, draftID, open, workspaceID, extras, account, fallback, permission, childRuns, limits, harness, mode, model, effort, task, branch, machine, selectedStart, link, login, codex.pick, followUp, reopened, launchDraftError])

  /** Keeps the form as the draft New session opens with. */
  const collapse = () => {
    setPickedWorkspace(workspaceID)
    if (task.trim()) setReopened(true)
  }

  /** Ends the form; `keep` adds a form with a task to the closed drafts New session offers to restore, or collapses one with images, which a closed draft cannot hold. */
  const discard = (keep: boolean) => {
    if (keep && pictures.images.length) {
      kept.current = true
      return collapse()
    }
    ended.current = true
    const state = useStore.getState()
    if (state.identityKey !== identityKey) return
    if (keep && task.trim()) {
      const failure = state.closeLaunchDraft(current())
      if (failure) toast.error(`Draft could not be kept in this browser: ${failure}`)
    }
    if (state.launchDraft?.id === draftID) {
      const failure = state.setLaunchDraft(null)
      if (failure) toast.error(`Draft could not be removed from this browser: ${failure}`)
    }
  }

  /** Back to where New session was opened from, with focus on what opened it; with nothing of the app below, to Home. */
  const leave = () => {
    onLeave?.()
    if (historyDepth() > 0) window.history.back()
    else navigate('board')
  }

  const escape = () => {
    if (closeNotes.current?.()) return
    kept.current = true
    collapse()
    leave()
  }

  /** Another page, with the draft kept as it is. */
  const goTo = (name: string, params?: Record<string, string>) => {
    kept.current = true
    navigate(name, params)
  }

  const restoreClosed = (id: string) => {
    if (useStore.getState().identityKey !== identityKey) return
    // Its session has the task while the agent starts.
    const launched = ended.current
    ended.current = true
    const failure = useStore.getState().restoreClosedLaunchDraft(id, task.trim() && !launched ? current() : null)
    if (failure) toast.error(`Draft could not be saved in this browser: ${failure}`)
  }

  const discardClosed = (id: string) => {
    const failure = useStore.getState().discardClosedLaunchDraft(id)
    if (failure) toast.error(`Draft could not be removed from this browser: ${failure}`)
  }

  const saveAccountDefault = () => saveLaunchDefaults((current) => ({
    ...current,
    account_member_id: account === ownAccountID ? '' : account,
    // Read as Off where it cannot show (another agent, or one login), "your logins only" stays saved.
    fallback: !ownForm && !sharedAccount && savedOwnLogins(current, ownAccountID) && ownLoginsOnly(fallback, accounts, account)
      ? current.fallback
      : fallbackToSaved(fallback, accounts, account, ownForm),
  }))

  const setUp = () => goTo('agents')

  const edited = () => {
    choiceEdited.current = true
    setError(null)
  }

  const choosePermission = (next: Permission) => {
    permissionPicked.current = true
    setPermission(next)
    if (savesDefaults) saveLaunchDefaults((current) => ({ ...current, permission: next })).catch((err) => toast.error(`Permission not saved for your next launch: ${message(err)}`))
  }

  // A kept launch whose answer was lost still waits on the server: the same
  // launch sent again carries the same key and gets that one, not a second.
  const sent = useRef<{ params: string; key: string } | null>(null)
  const launchOnce = async (params: RunLaunchParams) => {
    const same = JSON.stringify(params)
    if (sent.current?.params !== same) sent.current = { params: same, key: randomID('launch') }
    try {
      const result = await api.runLaunchOrWait({ ...params, idempotency_key: sent.current.key })
      sent.current = null
      return result
    } catch (err) {
      // A refusal ends the key: nothing is kept under it. Without an answer
      // the launch may be, and the gateway reports a server that did not
      // answer as unavailable, as it does a server short of room.
      if (err instanceof ApiError && err.code !== undefined && (err.code !== codeUnavailable || err.message.includes('waited for room and ended'))) sent.current = null
      throw err
    }
  }

  const launchRun = async () => {
    if (selectedStart && !startOffered) throw new Error('This server cannot start from the branch or pull request in this draft. Update the server or start a new session.')
    if (start && 'number' in start && !start.repository) throw new Error('This draft has no source repository. Choose the pull request again.')
    const trimmed = task.trim()
    const chosenModel = model.trim()
    const signedIn = sameIdentity()
    const parsedLimits = limitsOffered ? parseLimits(limits) : { limits: {} }
    if (parsedLimits.error !== undefined) throw new Error(parsedLimits.error)
    // An older server drops limits it does not know and reports success, so send none it has not confirmed.
    if (Object.keys(parsedLimits.limits).length && serverLimits.limits === null) {
      throw new Error(`Session limits need a server that answers server.run_limits: ${serverLimits.error ?? 'still reading the server limits, try again in a moment'}`)
    }
    if (codex.pick) {
      await codex.verify()
      if (!signedIn() || !shown.current || ended.current) throw new Error('Launch cancelled.')
    }
    const params: RunLaunchParams = {
      workspace_id: workspaceID,
      harness,
      ...(trimmed ? { task: trimmed } : {}),
      mode,
      ...(chosenModel ? { model: chosenModel } : {}),
      ...(effort ? { effort } : {}),
      ...(permissionOffered ? { permission } : {}),
      // Sent whenever the person picked one, their setting's value included, so it holds if the setting changes; untouched, the session follows the setting.
      ...(promptsOffered && prompts ? { permission_prompts: prompts, client: 'dashboard' as const } : {}),
      ...(link ? { linear_issue_url: link.url } : {}),
      ...(start && ('number' in start ? { pull_request: start.number, pull_request_repository: start.repository } : {
        from_branch: start.name,
        ...(start.workspace && { from_workspace: true }),
        ...(start.continue && { continue_branch: true }),
      })),
      ...(!continuing && branch.trim() ? { branch: branch.trim() } : {}),
      ...(sharedAccount ? { account_member_id: account } : {}),
      ...(codex.pick
        ? { login: codex.pick.id, no_fallback: true }
        : { ...(pickedLogin && { login: pickedLogin }), ...fallbackParams(fallback, accounts, account, ownForm) }),
      ...extraRepos,
      ...(machineOffered && machine ? { machine_id: machine } : {}),
      ...(childRunsOffered && childRuns && mode !== 'headless' ? { children: childRuns } : {}),
      ...(Object.keys(parsedLimits.limits).length ? { limits: parsedLimits.limits } : {}),
    }
    // Sent again, a launch joins the session its first try may have made, so it keeps that press.
    if (sent.current?.params !== JSON.stringify(params)) setPress({ began: Date.now(), known: useStore.getState().runs })
    // A server that keeps a launch it has no room for is asked to: the
    // launch then waits, with the server's refusal, instead of failing.
    const { run, waiting, limits: given, limits_asked: asked } = launchWaits ? await launchOnce(params) : { run: await api.runLaunch(params) }
    if (!signedIn()) return
    rememberChoice(harness, mode, chosenModel)
    if (run) upsertRun(run)
    if (waiting) useStore.getState().upsertWaitingLaunch(waiting, true)
    if (imagesOffered && mode === 'acp') handLaunchImages(run?.id ?? waiting?.id ?? '', pictures.images.map((image) => image.file))
    // A waiting launch may still end without starting, so its question stays open until the person dismisses it.
    if (run && followUp) {
      api.questionDismiss(followUp.question).catch((err: unknown) => toast.error(`Session launched, but question ${followUp.question} stays in Needs you: ${message(err)}`))
    }
    // X or a restore during the launch moved this form to the closed drafts.
    if (useStore.getState().closedLaunchDrafts.some((kept) => kept.id === draftID)) discardClosed(draftID)
    if (useStore.getState().launchDraft?.id === draftID) {
      // Closed and restored during the launch, the task is on another form by now, which goes with it.
      const restored = ended.current
      discard(false)
      if (restored) useStore.setState((s) => ({ launchDraftRestores: s.launchDraftRestores + 1 }))
    }
    ended.current = true
    const session = { name: 'run', params: { runId: run?.id ?? waiting?.id ?? '' } }
    const enhanced = mode === 'acp' && (!run || run.acp === true)
    const release = run && enhanced && shown.current ? await conversationBegun(run.id) : undefined
    // The session's page has the stream by then.
    if (release) setTimeout(release, 2000)
    if (!signedIn()) return
    // Left while its session started, New session leaves the person where they went.
    const left = enhanced && (!shown.current || useStore.getState().route.name !== 'launch')
    const { runId } = session.params
    if (left && hasLaunchImages(runId)) {
      void conversationBegun(runId, true).then(async (done) => {
        if (signedIn()) await sendLaunchImages(runId)
        done()
      })
    }
    if (!left) {
      // The session takes the page's place in history, so Back from it returns to where New session was opened from.
      if (shown.current) window.history.replaceState({ ...window.history.state, entered: historyDepth() }, '', hrefFor(window.location.href, session))
      if (run && shown.current && page.current) beginLeave(page.current, run.id, mode)
      navigate(session.name, session.params)
    }
    const lowered = asked && given ? loweredText(asked, given) : ''
    const held = lowered ? `, within the server limit: ${lowered}` : ''
    const offer = left ? { action: { label: 'Open', onClick: () => navigate(session.name, session.params) } } : undefined
    if (run) toast.success(lowered ? `Session launched within the server limit: ${lowered}.` : 'Session launched', ...(offer ? [offer] : []))
    else if (waiting?.refusal) toast.message(`The launch waits and starts by itself${held}.`, { description: waiting.refusal, ...offer })
    else toast.message(`The server has no room yet. The launch waits and starts by itself${held}.`, ...(offer ? [offer] : []))
  }

  const submit = async () => {
    const signedInIdentity = sameIdentity()
    setLaunching(true)
    if (!sent.current) setPress(null)
    setError(null)
    setSetup(null)
    setHolding(null)
    setUnadopted(null)
    try {
      await launchRun()
    } catch (err) {
      // Closed while the request ran, the dialog can no longer show the refusal.
      if (!signedInIdentity()) return
      if (!shown.current || ended.current) toast.error(`Launch failed: ${message(err)}`)
      setLaunching(false)
      setError(message(err))
      setSetup(setupOutput(err))
      const refusedName = err instanceof ApiError && err.data?.reason === 'invalid_branch_name'
      setBranchRefused(refusedName)
      setHolding(holdingSandboxes(err))
      const command = adoptCommand(err)
      setUnadopted(command ? { workspace: workspaceID, command } : null)
    }
  }

  const childRunsRefused = mode === 'headless' ? 'Background sessions cannot start subsessions.' : undefined
  const lastSessionNote = !last || pickedWorkspace !== null || workspaceID !== last.workspace_id ? null
    : harness === last.harness ? 'Same workspace and agent as your last session.' : 'Workspace from your last session.'
  // Ticks while open, so a usage window that resets drops out.
  useClock()
  const now = Date.now()
  const accountReadiness = (member: Member) => codex.pick && member.id === ownAccountID
    ? null : readiness(accountStatus[member.id], harness, member.id === ownAccountID ? undefined : member.display_name, now)
  // With several accounts, only the default login's usage is read, with the accounts'.
  const loginUsage = accounts.length > 1
    ? { default: accountStatus[ownAccountID]?.usage?.find((provider) => provider.provider === loginAgent) }
    : Object.fromEntries(Object.entries(ownUsage).map(([id, read]) => [id, read.provider]))
  const moves = !fallbackParams(fallback, accounts, account, ownForm).no_fallback
  const askedModel = choice.model.trim()
  // No added login runs where the server refuses them.
  const loginsPay = usePayer(api, loginsOffered && !addedRefused && !!ownLogins && modelLimited(ownLogins, loginUsage, now, askedModel), workspaceID) === ''
  const loginModel = loginsPay ? askedModel : ''
  const setMoves = (on: boolean) => { fallbackPicked.current = true; setFallback({ ...fallback, off: !on }) }
  const moveChoice = severalLogins && <MoveChoice accounts={accounts.length > 1} moves={moves} onMoves={setMoves} disabled={launching} />
  const claudePill = loginsOffered && ownLogins && (
    <LoginPicker logins={ownLogins} value={login?.id ?? ''} onChange={(id) => setLogin(id ? { id, name: ownLogins.find((item) => item.id === id)?.name ?? id } : null)} onAdd={canSignIn ? () => openSignIn({ agent: loginAgent, mode: 'add', onAdded: pickAdded }) : undefined} addRefused={addedRefused} usage={loginUsage} now={now} model={loginModel} disabled={launching} />
  )
  const fallbackOffered = accounts.length > 1 || severalLogins
  const accountChoice = fallbackOffered && (
    <div className="flex flex-col gap-4">
      {moveChoice}
      {accounts.length > 1 && <AccountPicker accounts={accounts} ownAccountID={ownAccountID} value={account} onChange={(next) => { accountPicked.current = true; setError(null); setAccount(next) }} agentName={harness ? agentLabel(choice.agent, harness) : ''} status={accountReadiness} disabled={launching} />}
      {!codex.pick && (
        <>
          <FallbackOptions accounts={accounts} ownAccountID={ownAccountID} account={account} logins={ownForm} fallback={fallback} onFallback={(next) => { fallbackPicked.current = true; setFallback(next) }} status={accountReadiness} />
          {savesDefaults && <SaveAccountDefault choice={JSON.stringify([account, fallback])} onSave={saveAccountDefault} saves={severalLogins || loginsOffered || codex.pill || codex.pick ? 'For every device. The login is not saved.' : 'For every device.'} />}
        </>
      )}
    </div>
  )

  const signedOutName = canSignIn && loginsOffered ? error?.match(signedOutLogin)?.[1] : undefined
  const signedOut = signedOutName ? ownLogins?.find((item) => item.name === signedOutName || item.id === signedOutName) : undefined
  const signInAgain = (target: AgentLogin) => openSignIn({ agent: loginAgent, mode: 'again', login: target.id, name: target.name })
  const failure: Note | null = error ? {
    key: 'failure',
    tone: release.freed ? 'done' : 'failed',
    title: release.freed ? 'A sandbox is free. Press Launch to try again.' : `Launch failed: ${error}`,
    quick: signedOut && !addedRefused && quickAction('Sign in', `Sign in to ${signedOut.name} again`, () => signInAgain(signedOut)),
    full: (
      <Callout
        ref={errorCallout}
        tone={release.freed ? 'done' : 'failed'}
        role="alert"
        title={release.freed ? 'A sandbox is free. Press Launch to try again.' : 'Launch failed'}
        actions={signedOut ? (addedRefused ? <span className="font-code text-ui-sm break-words">{addedRefused}</span> : (
          <Button type="button" size="sm" variant="secondary" onClick={() => signInAgain(signedOut)}>Sign in to {signedOut.name} again</Button>
        )) : unadopted && (isAdmin
          ? <Button type="button" size="sm" variant="secondary" onClick={() => goTo('workspace', { workspaceId: unadopted.workspace })}>Open workspace settings</Button>
          : <span className="text-ui-sm text-text">Ask a workspace admin to open Workspace settings &gt; Repository &gt; Review commit.</span>)}
      >
        {unadopted && error.endsWith(' ' + unadopted.command) ? error.slice(0, -unadopted.command.length - 1) : error}
        {setup && <SetupOutput output={setup} />}{unadopted && <AdoptCommand command={unadopted.command} />}
        {holding && <HoldingSandboxes sessions={holding} releases={release.releases} onFree={release.free} />}
      </Callout>
    ),
  } : null
  const permissionChoice = permissionOffered && <PermissionTrack value={permission} onChange={choosePermission} disabled={launching} />
  const childrenOn = childRunsOffered && mode !== 'headless' && (childRuns ? childRuns === 'on' : childSettings?.enabled)
  const showAgents = childrenOn && childSettings && offersAgents(childSettings)
  const childRunsChoice = childRunsOffered && <ChildRunsOption value={childRuns} onChange={setChildRuns} enabled={childSettings?.enabled} readError={childReadError} unavailable={childRunsRefused} disabled={launching} />
  const branchStart = startOffered && workspace && (
    <BranchPicker key={workspaceID} phone={phone} workspaceID={workspaceID} defaultBranch={defaultBranch} start={start} disabled={launching}
      onChange={(next) => { setError(null); setSelectedStart(next) }} />
  )
  const branchChoice = !continuing && <BranchField value={branch} onChange={(next) => { setError(null); setBranch(next) }} base={start && 'name' in start ? start.name : defaultBranch} extras={reposOffered && pickedExtras.length > 0} refused={branchRefused && error !== null} disabled={launching} />
  const reposChoice = reposOffered && <ExtraRepos options={extraOptions} value={extras} onChange={setExtras} disabled={launching} />
  const limitsChoice = limitsOffered && <RunLimitsOption value={limits} onChange={setLimits} effective={serverLimits.limits?.effective} disabled={launching} />
  const machineChoice = machineOffered && <MachinePicker machines={pickable} mainName={mainName} value={machine} onChange={(next) => { setError(null); setMachine(next) }} disabled={launching} />
  const retryLogins = () => setLoginAttempt((n) => n + 1)
  const savedIssues = (saved?.invalid ?? []).filter((issue) => !issue.field.startsWith('agents.') || issue.field.split('.')[1] === harness)
  const branchNote = useBranchNote({ workspaceID, defaultBranch, start, branch: branch.trim() })
  const loginChoice = loginsOffered && ownLogins ? loginNotes({
    logins: ownLogins, value: login?.id ?? '', usage: loginUsage, now, model: loginModel, moves,
    otherAccounts: accounts.length > 1 && !ownLoginsOnly(fallback, accounts, account), isolated: permission === 'isolated',
  }) : []
  // The drawer keeps this order within a tone, and its closed line shows the first.
  const loginWarns = loginChoice.some((item) => item.tone === 'warning')
  const notes = [
    failure,
    launchDraftError && note('draft', {
      tone: 'failed',
      title: launchDraftError === launchDraftGatewayPending ? 'Draft recovery is waiting for the gateway.' : 'Your saved launch draft could not be read or saved.',
      action: <Button type="button" size="card" variant="secondary" onClick={clearLaunchDraftError}>{launchDraftError === launchDraftGatewayPending ? 'Continue in memory' : 'Start a new draft'}</Button>,
      children: `${launchDraftError}${launchDraftError === launchDraftGatewayPending ? ' A reload would lose this form until it answers.' : ''}`,
    }),
    accountsReadError && note('accounts', {
      tone: 'failed', title: 'Accounts could not be read.', children: accountsReadError,
      action: <Button type="button" size="card" variant="secondary" onClick={() => setAccountAttempt((attempt) => attempt + 1)}>Retry account read</Button>,
      quick: quickAction('Retry', 'Retry account read', () => setAccountAttempt((attempt) => attempt + 1)),
    }),
    workspaceID && !workspace && note('workspace', { tone: 'failed', title: 'This workspace no longer exists.', children: 'Pick another workspace; your task is kept.' }),
    agentError && note('agents', { tone: 'failed', title: agentError }),
    // Picked or listed before, the logins decide what Launch sends, so it waits for them.
    loginsOffered && ownRead?.error && (listMatters || (canSignIn && !ownLogins)) && note('logins', {
      tone: 'failed', title: 'Your logins could not be read.', children: `${ownRead.error}${login && listMatters ? ` Launch waits for them, since you picked ${login.name}.` : ''}`,
      action: <Button type="button" size="card" variant="secondary" onClick={retryLogins}>Retry login read</Button>,
      quick: quickAction('Retry', 'Retry login read', retryLogins),
    }),
    savedRead.error && note('saved', {
      tone: 'failed', title: 'Your saved launch choices could not be read.',
      children: `${savedRead.error} ${saved ? 'Showing the choices last read from the server.' : 'Showing this browser\'s last launch.'}`,
      action: <Button type="button" size="card" variant="secondary" onClick={() => setSavedAttempt((n) => n + 1)}>Try again</Button>,
    }),
    childRunsOffered && childReadError && !childSettings && note('subsessions', {
      tone: 'failed', title: 'Your subsessions setting could not be read.', children: childReadError,
      action: <Button type="button" size="card" variant="secondary" onClick={() => setChildAttempt((n) => n + 1)}>Retry subsessions read</Button>,
      quick: quickAction('Retry', 'Retry subsessions read', () => setChildAttempt((n) => n + 1)),
    }),
    showAgents && childSettings.choices_error && note('subsession-agents', { tone: 'failed', title: childSettings.choices_error }),
    loginsOffered && ownLogins && loginWait === 'gone' && login && note('login-gone', { tone: 'failed', title: `You have no login ${login.name} any more. Pick another to launch.` }),
    ...(loginWarns ? loginChoice : []),
    agents && agentError === null && !codex.selected && signedOutNote(choice.agent, sharedAccount ? accountName : undefined, !!pickedAdded && !pickedAdded.problem, canSignIn),
    pickedAdded?.problem && note('added-login', {
      tone: 'warning',
      title: `Your login ${pickedAdded.name} is signed out`,
      action: !addedRefused && canSignIn && <Button type="button" size="card" variant="secondary" onClick={() => signInAgain(pickedAdded)}>Sign in to {pickedAdded.name} again</Button>,
      quick: !addedRefused && canSignIn && quickAction('Sign in', `Sign in to ${pickedAdded.name} again`, () => signInAgain(pickedAdded)),
      children: <><p className="font-code">{pickedAdded.problem}</p>{addedRefused && <p className="font-code">{addedRefused}</p>}</>,
    }),
    loginsOffered && ownLogins?.length === 1 && !ownLogins[0]!.automatic && note('automatic', {
      tone: 'warning',
      title: 'Your only login has Automatic off, so a launch that names no login is refused.',
      children: <>Turn Automatic on, on Agents or with <code className="font-code">{cli} agent logins auto {ownLogins[0]!.name} on</code>.</>,
    }),
    ...(agents && agentError === null ? refusalNotes(agents, accountName, 'Account') : []),
    // Touch never opens a dimmed mode's tooltip; a refusal setup can fix has Set up beside the switch instead.
    ...(agents && agentError === null && harness ? Object.values(refusals(choice.agent, harness)).filter((refusal) => !refusal.setUp).map((refusal) => note(`mode:${refusal.reason}`, { tone: 'warning', title: refusal.reason })) : []),
    savedIssues.length > 0 && { key: 'saved-issues', tone: 'warning' as const, title: 'Saved defaults not used', full: <SavedIssues title="Saved defaults not used" issues={savedIssues} /> },
    noAgents && note('no-agents', {
      tone: 'neutral',
      title: sharedAccount ? `Neither you nor ${accountName} has an agent installed.` : 'No agent is installed in your environment.',
      action: <Button type="button" size="card" variant="secondary" onClick={setUp}>Set up an agent</Button>,
      quick: quickAction('Set up', 'Set up an agent', setUp),
      children: sharedAccount && `A session on ${accountName}'s account uses ${accountName}'s login and your installation of the agent, or ${accountName}'s when you have none.`,
    }),
    allWorkspaces.length === 0 && note('no-workspace', {
      tone: 'neutral', title: 'No workspace to launch in yet.', children: 'A session runs on a workspace\'s repository.',
      action: <Button type="button" size="card" variant="secondary" onClick={() => goTo('workspaces')}>Add a workspace</Button>,
    }),
    childRunsOffered && childRunsRefused && note('background', { tone: 'neutral', title: childRunsRefused }),
    branchStart && branchNote,
    ...(loginWarns ? [] : loginChoice),
    loginsOffered && !ownLogins && listMatters && ownRead === null && note('login-reading', { tone: 'neutral', title: login ? `${login.name}: reading your logins…` : 'Reading your logins…' }),
    ...codex.notes,
    lastSessionNote && note('last-session', { tone: 'neutral', title: lastSessionNote }),
  ].filter((item): item is Note => !!item)
  // agents is null while the chosen account's list is read, and harness may still be the last account's.
  const blocked = !workspace ? (allWorkspaces.length ? 'Pick a workspace to launch in.' : 'Add a workspace to launch in.')
    : !accountsRead ? 'Reading accounts…'
    : accountsReadError !== null ? 'Read the accounts again to launch.'
    : !account ? 'Pick an account to launch on.'
    : !agents ? 'Loading agents…'
    : !harness ? 'Pick an agent to launch.'
    : taskMissing ? 'A Background session needs a task.'
    : dictating ? 'Stop dictating to launch.'
    : listMatters && ownRead === null ? 'Waiting for your logins…'
    : loginWait === 'unread' ? 'Read your logins again to launch.'
    : loginWait === 'gone' || codex.blocked ? 'Pick another login.'
    : null
  const launchDisabled = launching || blocked !== null

  const submitIfReady = () => { if (open && !launchDisabled) void submit() }
  // pageKeyDown hears keys pressed inside the page; Esc with nothing focused, or focus elsewhere, arrives here.
  useKeybindings('launch', open ? { 'leave-launch': escape } : {})
  // Capture, since radios, checkboxes and select triggers take Enter for themselves; an open list or menu keeps its keys.
  const optionKeyDown = (event: React.KeyboardEvent<HTMLElement>) => {
    if (event.defaultPrevented || event.nativeEvent.isComposing || !isPress(event.nativeEvent, 'launch-submit')) return
    const { target } = event
    if (!(target instanceof Element)) return
    if (target.closest(openList) && !(target instanceof HTMLInputElement && target.closest('[data-launch-option]'))) return
    event.preventDefault()
    event.stopPropagation()
    if (!event.repeat) submitIfReady()
  }
  const pageKeyDown = (event: React.KeyboardEvent<HTMLElement>) => {
    if (event.defaultPrevented || event.nativeEvent.isComposing) return
    // A list, menu or popover opened from the page takes its own keys.
    if (!(event.target instanceof Element) || event.target.closest(openList)) return
    if (event.key === 'Escape') {
      event.preventDefault()
      escape()
    } else if (isPress(event.nativeEvent, 'launch-submit')) {
      event.preventDefault()
      if (!event.repeat) submitIfReady()
    }
  }

  // Left by a link, Back or another page: a form with something in it, or a launch on its way, stays the draft.
  const wasOpen = useRef(open)
  useEffect(() => {
    const was = wasOpen.current
    wasOpen.current = open
    if (open || !was) return
    const keep = kept.current
    kept.current = false
    if (ended.current || keep) return
    if (launching || dictating || task.trim() || pictures.images.length) return collapse()
    if ((choiceEdited.current || restored) && harness && useStore.getState().identityKey === identityKey) rememberChoice(harness, mode, model.trim())
    discard(false)
  }, [open])

  const summaryID = useId()
  const summary = harness && agents && !agentError && (
    <LaunchSummary id={summaryID} choice={choice} permission={permissionOffered ? permission : undefined} prompts={promptSelection?.label} />
  )
  const status = launching ? <span className="sr-only">Launching…</span> : blocked
  const enter = shortcutLabel('composer-send')
  const launch = (
    <Tip content={blocked ?? `Launch / ${enter}, or ${shortcutLabel('launch-submit')} anywhere on the page`}>
      <Button type="submit" size="sm" hint={false} aria-describedby={summary ? summaryID : undefined} className="ml-1 h-7.5 gap-1.5 pr-1.25 pl-2.5" busy={launching} disabled={launchDisabled && !launching}>
        Launch
        <Kbd aria-hidden className="coarse:hidden @max-[420px]/composer:hidden">{enter}</Kbd>
      </Button>
    </Tip>
  )
  const actions = (
    <>
      {reopened
        ? <Button type="button" size="sm" variant="danger" onClick={() => { discard(false); leave() }} disabled={launching}>Delete draft</Button>
        : <Button type="button" size="sm" variant="secondary" className="max-md:hidden" onClick={() => { discard(false); leave() }}>Cancel</Button>}
      <Button type="button" variant="ghost" size="icon" label="Close" hint="Close, keeping a task among the closed drafts" onClick={() => { if (!ended.current) discard(true); leave() }}>
        <X />
      </Button>
    </>
  )

  if (!showing) return null
  return (
    <section ref={page} aria-label="New session" aria-describedby={`${summaryID}-page`} tabIndex={-1} className="relative z-10 flex h-full min-h-0 flex-col outline-none" onKeyDown={pageKeyDown}>
      <div aria-hidden data-slot="launch-backdrop" className="absolute inset-0 -z-10 bg-canvas" />
      <p id={`${summaryID}-page`} className="sr-only">Starts an agent in its own sandbox.</p>
      <ViewHeader
        title="New session"
        subtitle={<span className="flex items-center gap-1.5 coarse:hidden"><Kbd>Esc</Kbd>leaves and keeps the draft</span>}
        actions={actions}
      />
      {/* The field lies behind the scroller, so a task longer than the page never scrolls it or shows its end. */}
      <div className="relative isolate min-h-0 flex-1">
        <PageField page={page} />
        <div className="@container/chat relative h-full overflow-y-auto pb-[var(--keyboard-inset,0px)] [scrollbar-gutter:stable_both-edges]">
          {/* Placed by the window's size alone, so a note or error appearing below never moves the box. */}
          <form
            id="launch-form"
            className="mx-auto flex w-full max-w-250 flex-col px-3 pt-[max(--spacing(5),calc(40dvh_-_--spacing(40)))] pb-5 launch-stacked:pt-5"
            onSubmit={(event) => { event.preventDefault(); submitIfReady() }}
          >
            <div data-slot="launch-heading" className="mb-6 max-md:mb-4">
              <h2 className="text-center text-page-title text-text">What should the agent do?</h2>
              {launching && press && <PageTrack key={press.began} press={press} task={task.trim()} workspaceID={workspaceID} harness={harness} mode={mode} agent={{ glyph: choice.agent?.glyph ?? harness, name: agentLabel(choice.agent, harness) }} />}
            </div>
            <div data-slot="launch-notes" className="mb-2.5 flex flex-col gap-2.5 empty:hidden">
              {offers}
            </div>
            <div data-slot="launch-panel" className="relative rounded-composer border border-seam bg-canvas shadow-field">
              {/* The empty box's place, which never sticks. The field parts around it, so a longer task moves no line. */}
              <div aria-hidden data-slot="launch-rest" className="pointer-events-none absolute inset-x-1 top-1 h-26" />
              <div data-slot="launch-box" className="sticky top-0 z-10 rounded-composer bg-canvas px-1 pt-1">
                <LaunchBox
                  mode={mode}
                  task={task}
                  onTask={setTask}
                  shared={shared}
                  images={imagesOffered ? pictures : undefined}
                  chips={link && <LinkedIssue link={link} onUnlink={() => setLink(null)} />}
                  status={status}
                  launch={launch}
                  disabled={launching}
                  onEnter={submitIfReady}
                  onEscape={escape}
                />
              </div>
              <LaunchStations
                workspace={workspace}
                where={{
                  workspace: allWorkspaces.length > 0 && <WorkspacePicker workspaces={allWorkspaces} value={workspaceID} onChange={(id) => { setError(null); setPickedWorkspace(id) }} disabled={launching} />,
                  machine: machineChoice,
                  branch: branchStart,
                  name: branchChoice,
                  repos: reposChoice,
                }}
                agent={{
                  choice, onSetUp: setUp, onChoice: edited, disabled: launching,
                  owner: sharedAccount ? accountName : undefined,
                  picked: codex.selected ? { agent: 'codex', problem: codex.selected.problem } : pickedAdded && { agent: loginAgent, problem: pickedAdded.problem },
                  account: accountChoice ? { label: sharedAccount ? accountName : 'Your account', member: accounts.find((member) => member.id === account), content: accountChoice } : undefined,
                  login: codex.pill ?? claudePill,
                }}
                guardrails={{
                  sandbox: permissionChoice, sandboxTone: permissionTone(permission), prompts: promptsChoice, promptsTone: promptSelection ? promptTone(promptSelection) : 'plain',
                  subsessions: childRunsChoice, limits: limitsChoice,
                  agents: showAgents && <SubsessionAgents id="launch-child-agents" settings={childSettings} onSignIn={setUp} disabled={launching} />,
                }}
                choices={[JSON.stringify([workspaceID, selectedStart, extras, machine]), JSON.stringify([harness, model, effort, mode, account, login?.id, codex.pick?.id]), JSON.stringify([permission, prompts, childRuns])]}
                onKeyDownCapture={optionKeyDown}
              >
                <NotesDrawer ref={closeNotes} notes={notes} openOn={error} />
              </LaunchStations>
            </div>
            {summary}
          </form>
        </div>
      </div>
    </section>
  )
}

/** The page's field, its own component so the hand-off renders only it. */
function PageField({ page }: { page: React.RefObject<HTMLElement | null> }) {
  const { leave } = useLaunchLeave()
  return <StreamField around={() => page.current?.querySelector<HTMLElement>('[data-slot=launch-rest]') ?? null} strength="full" enter leave={fieldLeave(leave)} />
}

/** What Launch starts with, read out as its description. */
function LaunchSummary({ id, choice, permission, prompts }: {
  id: string
  choice: ReturnType<typeof useAgentChoice>
  permission?: Permission
  prompts?: string
}) {
  const { label } = useModelSelection(choice.harness, choice.model.trim(), choice.accountMemberID)
  return (
    <div id={id} className="sr-only">
      <p>Model {label}</p>
      {permission && <p>Sandbox {permissionLabel(permission)}</p>}
      {prompts && <p>Prompts {prompts}</p>}
    </div>
  )
}

const openList = '[role="dialog"], [role="alertdialog"], [role="menu"], [role="listbox"]'

const sharedNotice = 'Shared from another app: review it before launching'
const followUpNotice = 'Your answer from Needs you: review it before launching'

/** Your newest session you started yourself, in a workspace that still exists; subsessions and connector launches do not count. */
function lastSession(s: RootState): Run | undefined {
  const me = s.info?.member.id
  let last: Run | undefined
  for (const run of Object.values(s.runs)) {
    if (run.member_id !== me || run.parent_run_id || run.via || !s.workspaces[run.workspace_id]) continue
    if (!last || run.created_at > last.created_at) last = run
  }
  return last
}

// A hand-off renders the page only as it starts.
const HeldPage = memo(LaunchPage)

/** Mounts New session while its page is open or a draft is kept, so a draft left on another page keeps all it holds. */
export function LaunchHost() {
  const open = useStore((s) => s.route.name === 'launch')
  const identity = useStore((s) => s.identityKey)
  const kept = useStore((s) => s.launchDraft !== null)
  const restores = useStore((s) => s.launchDraftRestores)
  // What had focus as the page opened, kept here since the form remounts when the member becomes known, or unmounts with its draft.
  const [opener, setOpener] = useState<HTMLElement | null>(null)
  const [wasOpen, setWasOpen] = useState(false)
  if (wasOpen !== open) {
    setWasOpen(open)
    if (open) setOpener(document.activeElement instanceof HTMLElement ? document.activeElement : null)
  }
  const refocus = useRef(false)
  const { leave, generation } = useLaunchLeave()
  const shownRun = useStore((s) => (s.route.name === 'run' ? s.route.params.runId : undefined))
  // A hand-off ends early when the person goes anywhere else, New session included.
  useLayoutEffect(() => {
    if (leave && (open || shownRun !== leave.runID)) endLeave()
  }, [leave, open, shownRun])
  useEffect(() => endLeave, [])
  const left = useCallback(() => { refocus.current = true }, [])
  useEffect(() => {
    if (open || !refocus.current) return
    refocus.current = false
    // The Resume new session draft row hides while the page shows, and comes back as a new button with the same `data-launch-opener`.
    const twin = () => opener?.isConnected ? opener : [...document.querySelectorAll<HTMLElement>('[data-launch-opener]')].find((el) => el.dataset.launchOpener === opener?.dataset.launchOpener)
    // After the effect of the page left for, which would otherwise move focus to its heading.
    queueMicrotask(() => twin()?.focus())
  }, [open, opener])
  // A different member's launch starts over from their own accounts and saved choices; a restored draft, or a launch that
  // has handed over, remounts the form.
  return open || kept || leave ? <HeldPage key={`${identity ?? ''}:${restores}:${generation}`} open={open} onLeave={left} /> : null
}
