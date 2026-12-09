import { useEffect, useMemo, useRef, useState } from 'react'
import { Dialog, DialogDescription, DialogFooter, DialogHeader, DialogTitle } from '@/components/ui/dialog'
import { Dialog as DialogPrimitive } from 'radix-ui'
import { toast } from 'sonner'
import { useDictating } from '@/components/dictation/state'
import { launchDraftLinkStatusPending, type LaunchDraft } from '@/components/launch/draft'
import { RefusalNotes, SignedOutNote } from '@/components/launch/agent-picker'
import { AccountPicker, readiness, useAccountStatus } from '@/components/launch/account-picker'
import { agentLabel } from '@/components/launch/modes'
import { loginAgent } from '@/components/agents/agent-logins'
import { LoginPicker, MoveSwitch, useOwnLogins } from '@/components/launch/login-picker'
import { automaticFallback, ChildRunsSwitch, type ChildRunsChoice, fallbackParams, FallbackOptions, ownLoginsOnly, RunLimitsOption, WorkspaceLine } from '@/components/launch/launch-options'
import { PermissionControl, permissionFeature } from '@/components/launch/permission-control'
import { PermissionPromptsControl } from '@/components/launch/permission-prompts-control'
import { ExtraRepos } from '@/components/launch/extra-repos'
import { handLaunchImages, useLaunchImages } from '@/components/launch/launch-images'
import { PhoneLaunchSheet } from '@/components/launch/phone-launch'
import { ClosedDrafts, ContinuedSession, LinkedIssue, OfferedContinue, OfferedFollowUp, OfferedIssue } from '@/components/launch/linked-issue'
import { AgentOptions, needsTask, RunFields, useAgentChoice } from '@/components/launch/run-fields'
import { emptyLimits, loweredText, parseLimits, useServerRunLimits } from '@/components/launch/run-limits'
import { useWarmBase } from '@/components/launch/warm-base'
import { fallbackFromSaved, fallbackToSaved, SaveAccountDefault, SavedIssues, savedOwnLogins } from '@/components/launch/saved-defaults'
import { AdoptCommand, adoptCommand, SetupOutput, setupOutput } from '@/components/launch/setup-output'
import { LoaderCircle, X } from '@/components/icons'
import { Button } from '@/components/ui/button'
import { Callout } from '@/components/ui/callout'
import { Kbd } from '@/components/ui/kbd'
import { SlideOut } from '@/components/ui/slide-out'
import { api, ApiError, codeUnavailable, type RunLaunchParams } from '@/lib/api'
import { launchWaitFeature, type PermissionPrompts } from '@/lib/types'
import { autoAllowFeature } from '@/routes/run/auto-allow'
import { useClock } from '@/lib/clock'
import { mobileScreen, useIsMobile } from '@/lib/breakpoints'
import { message } from '@/lib/format'
import { multiRepoFeature, multiRepoMethod } from '@/lib/repos'
import type { AgentLogin, Member, Permission, Run } from '@/lib/types'
import { useDrag, useReturnFocus } from '@/lib/hooks'
import { isPress, shortcutLabel } from '@/lib/keybindings'
import { splitterTarget } from '@/lib/keys'
import { cn, focusRing, randomID, surface } from '@/lib/utils'
import { type RootState, sameIdentity, useStore } from '@/store'
import { useChildSettings, useChildSettingsRead } from '@/store/children'
import { rememberChoice, saveLaunchDefaults, useLaunchDefaultsRead } from '@/store/launch-defaults'
import { useCapability, useCommandName, useIsAdmin, useLoginsServer, useMainWidth, useSelf } from '@/store/hooks'
import { openSignIn, useCanSignIn, useSignInDialog } from '@/store/sign-in-dialog'
import { stillWaiting, usePastDeadline } from '@/store/optimistic'
import { maxLaunchWidth, minLaunchWidth } from '@/store/ui'

// A launch refused because an added login is signed out names it (internal/scheduler/agent_logins_launch.go).
const signedOutLogin = /\blogin is signed out: login ([^:\s]+): /

/** A collapsed draft stays mounted; `visible` keeps its surface only through the closing slide. */
export function LaunchDialog({ open = true, visible = true }: { open?: boolean; visible?: boolean }) {
  const returnFocus = useReturnFocus()
  const phone = useIsMobile()
  const launchWidth = useStore((s) => s.launchWidth)
  const setLaunchWidth = useStore((s) => s.setLaunchWidth)
  const launchMaxWidth = Math.min(maxLaunchWidth, useMainWidth())
  const visibleLaunchWidth = Math.min(launchWidth, launchMaxWidth)
  const beginDrag = useDrag()
  const [identityKey] = useState(() => useStore.getState().identityKey)
  const [restored] = useState(() => useStore.getState().launchDraft)
  const [draftID] = useState(() => restored?.id ?? randomID('launch-draft'))
  const ended = useRef(false)
  const outsideClick = useRef(false)
  const [reopened, setReopened] = useState(restored?.reopened ?? false)
  const storageFailed = useRef(false)
  const choiceEdited = useRef(false)
  const [pickedWorkspace, setPickedWorkspace] = useState<string | null>(() => (restored ? restored.workspace ?? null : useStore.getState().paletteLaunchFollowUp?.workspace ?? useStore.getState().paletteLaunchContinue?.workspace ?? null))
  const [last] = useState(() => (window.matchMedia(mobileScreen).matches ? lastSession(useStore.getState()) : undefined))
  const activeWorkspace = useStore((s) => s.activeWorkspace)
  const workspaces = useStore((s) => s.workspaces)
  const linkStatus = useStore((s) => s.linkStatus)
  const suggestedWorkspace = last?.workspace_id && workspaces[last.workspace_id] ? last.workspace_id : activeWorkspace
  const workspaceID = pickedWorkspace
    ? workspaces[pickedWorkspace] ? pickedWorkspace : activeWorkspace
    : suggestedWorkspace
  const workspace = useStore((s) => s.workspaces[workspaceID])
  const close = useStore((s) => s.closePaletteDialog)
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
  // The panel stays open while the sidebar switches workspace, so the new primary may be among the picked extras.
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
  const childSettings = useChildSettingsRead()
  const childReadError = useChildSettings((s) => s.error)
  const launchDraftError = useStore((s) => s.launchDraftError)
  const clearLaunchDraftError = useStore((s) => s.clearLaunchDraftError)
  const [childRuns, setChildRuns] = useState<ChildRunsChoice>(restored?.childRuns ?? '')
  const limitsOffered = cap.hasMethod('server.run_limits')
  const serverLimits = useServerRunLimits(api, limitsOffered)
  const [limits, setLimits] = useState(restored?.limits ?? emptyLimits)
  const permissionOffered = features?.includes(permissionFeature) ?? false
  const launchWaits = features?.includes(launchWaitFeature) ?? false
  const [permission, setPermission] = useState<Permission>(restored?.permission ?? 'default')
  // A saved choice read after the member picked a tier must not replace it.
  const permissionPicked = useRef(false)
  // Null follows the member's own setting; a Background session never asks, so it gets no choice.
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
  const pictures = useLaunchImages()
  const imagesOffered = cap.hasMethod('terminal.image') && cap.hasMethod('run.inject')
  const offeredFollowUp = useStore((s) => s.paletteLaunchFollowUp)
  // The follow-up whose question a successful launch settles, and the last follow-up offer the person used or kept the draft over.
  const [followUp, setFollowUp] = useState(() => (restored ? restored.followUp ?? null : offeredFollowUp))
  const [answeredOffer, setAnsweredOffer] = useState(() => (restored ? null : offeredFollowUp))
  const closedDrafts = useStore((s) => s.closedLaunchDrafts)
  const offeredContinue = useStore((s) => s.paletteLaunchContinue)
  // The session this launch continues, and the last continue offer the person used or kept the draft over.
  const [continues, setContinues] = useState(() => (restored ? restored.continues ?? null : offeredContinue))
  const [answeredContinue, setAnsweredContinue] = useState(() => (restored ? null : offeredContinue))
  const pendingContinue = offeredContinue && offeredContinue !== answeredContinue && offeredContinue.run !== continues?.run ? offeredContinue : null
  const pendingFollowUp = offeredFollowUp && offeredFollowUp !== answeredOffer && (offeredFollowUp.question !== followUp?.question || offeredTask !== task) ? offeredFollowUp : null
  // Text from the Linear page is the member's own pick, not text shared from another app.
  const [handed, setHanded] = useState(() => (offered || !prefill ? null : { text: prefill, title: offeredFollowUp ? followUpNotice : offeredContinue ? continueNotice : sharedNotice }))
  const shared = handed && task === handed.text ? handed.title : undefined
  const closedOffer = closedDrafts.length > 0 && <ClosedDrafts drafts={closedDrafts} onRestore={(id) => restoreClosed(id)} onDiscard={(id) => discardClosed(id)} />
  const linked = (
    <>
      {phone && closedOffer}
      {link && <LinkedIssue link={link} onUnlink={() => setLink(null)} />}
      {continues && <ContinuedSession title={continues.title} />}
      {pendingContinue && (
        <OfferedContinue
          title={pendingContinue.title}
          onUse={() => {
            setTask(offeredTask)
            setHanded({ text: offeredTask, title: continueNotice })
            setPickedWorkspace(pendingContinue.workspace)
            setLink(null)
            setFollowUp(null)
            setExtras([])
            setContinues(pendingContinue)
            setAnsweredContinue(pendingContinue)
          }}
          onKeep={() => setAnsweredContinue(pendingContinue)}
        />
      )}
      {pending && <OfferedIssue draft={link} offered={pending} onUse={() => { setTask(offeredTask); setLink(pending); setTaken(pending); setFollowUp(null); setContinues(null) }} />}
      {pendingFollowUp && (
        <OfferedFollowUp
          onUse={() => {
            setTask(offeredTask)
            setHanded({ text: offeredTask, title: followUpNotice })
            setPickedWorkspace(pendingFollowUp.workspace)
            setLink(null)
            setContinues(null)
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
  const [unadopted, setUnadopted] = useState<{ workspace: string; command: string } | null>(null)
  const isAdmin = useIsAdmin()
  const cli = useCommandName()
  const [launching, setLaunching] = useState(false)
  const late = usePastDeadline(launching)

  const errorCallout = useRef<HTMLDivElement>(null)
  const shown = useRef(true)
  const sharedAccount = account !== '' && account !== ownAccountID
  const loginsServer = useLoginsServer()
  const loginsOffered = open && !sharedAccount && harness === loginAgent && loginsServer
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
  const accountName = accounts.find((member) => member.id === account)?.display_name ?? account
  const taskMissing = needsTask(mode, task)
  const sameAgent = continues !== null && harness === continues.harness
  const promptSetting = saved?.permission_prompts?.state
  const promptsOffered = (features?.includes(autoAllowFeature) ?? false) && promptSetting !== undefined && mode === 'acp'
  const promptsChoice = promptsOffered && <PermissionPromptsControl value={prompts ?? promptSetting} setting={promptSetting} onChange={setPrompts} disabled={launching} />
  useWarmBase(open && cap.hasMethod('workspace.mirror.warm') ? workspaceID : '', task)
  const dictating = useDictating()
  useEffect(() => {
    if (error) errorCallout.current?.scrollIntoView({ block: 'nearest' })
  }, [error])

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
    ...(login ? { login } : {}),
    ...(followUp ? { followUp } : {}),
    ...(continues ? { continues } : {}),
    ...(reopened ? { reopened } : {}),
  })

  useEffect(() => {
    const state = useStore.getState()
    if (ended.current || state.identityKey !== identityKey || (!open && state.launchDraft?.id !== draftID)) return
    const failure = state.setLaunchDraft(current(), !launchDraftError)
    if (failure && !storageFailed.current) toast.error(`Draft could not be saved in this browser: ${failure}`)
    storageFailed.current = failure !== null
  }, [identityKey, draftID, open, workspaceID, extras, account, fallback, permission, childRuns, limits, harness, mode, model, effort, task, link, login, followUp, continues, reopened, launchDraftError, linkStatus])

  const collapse = () => {
    setPickedWorkspace(workspaceID)
    if (task.trim()) setReopened(true)
    close()
  }

  const startResize = (event: React.PointerEvent) => {
    event.preventDefault()
    const startX = event.clientX
    const drag = beginDrag()
    window.addEventListener('pointermove', (ev) => setLaunchWidth(Math.min(launchMaxWidth, Math.max(minLaunchWidth, visibleLaunchWidth + ev.clientX - startX))), { signal: drag.signal })
    for (const end of ['pointerup', 'pointercancel']) window.addEventListener(end, () => drag.abort(), { signal: drag.signal })
  }

  const resizeKey = (event: React.KeyboardEvent) => {
    const next = splitterTarget(event.key, { value: visibleLaunchWidth, min: minLaunchWidth, max: launchMaxWidth, grow: 'ArrowRight', shrink: 'ArrowLeft' })
    if (next === null) return
    event.preventDefault()
    setLaunchWidth(Math.min(launchMaxWidth, Math.max(minLaunchWidth, next)))
  }

  /** Ends the form; `keep` adds a form with a task to the closed drafts New session offers to restore, or collapses one with images, which a closed draft cannot hold. */
  const discard = (keep: boolean) => {
    if (keep && pictures.images.length) return collapse()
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
    close()
  }

  const restoreClosed = (id: string) => {
    if (useStore.getState().identityKey !== identityKey) return
    ended.current = true
    const failure = useStore.getState().restoreClosedLaunchDraft(id, task.trim() ? current() : null)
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

  const setUp = () => {
    close()
    navigate('agents')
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
    const trimmed = task.trim()
    const chosenModel = model.trim()
    const signedIn = sameIdentity()
    const parsedLimits = limitsOffered ? parseLimits(limits) : { limits: {} }
    if (parsedLimits.error !== undefined) throw new Error(parsedLimits.error)
    // An older server drops limits it does not know and reports success, so send none it has not confirmed.
    if (Object.keys(parsedLimits.limits).length && serverLimits.limits === null) {
      throw new Error(`Session limits need a server that answers server.run_limits: ${serverLimits.error ?? 'still reading the server limits, try again in a moment'}`)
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
      ...(continues ? { continue_run_id: continues.run } : {}),
      ...(sharedAccount ? { account_member_id: account } : {}),
      ...(pickedLogin ? { login: pickedLogin } : {}),
      ...fallbackParams(fallback, accounts, account, ownForm),
      ...(continues ? {} : extraRepos),
      ...(childRunsOffered && childRuns && mode !== 'headless' ? { children: childRuns } : {}),
      ...(Object.keys(parsedLimits.limits).length ? { limits: parsedLimits.limits } : {}),
    }
    // A server that keeps a launch it has no room for is asked to: the
    // launch then waits, with the server's refusal, instead of failing.
    const { run, waiting, limits: given, limits_asked: asked, continue_error: continueError } = launchWaits ? await launchOnce(params) : { run: await api.runLaunch(params) }
    if (!signedIn()) return
    rememberChoice(harness, mode, chosenModel)
    if (run) upsertRun(run)
    if (waiting) useStore.getState().upsertWaitingLaunch(waiting, true)
    if (imagesOffered && mode === 'acp') handLaunchImages(run?.id ?? waiting?.id ?? '', pictures.images.map((image) => image.file))
    // X or a restore during the launch moved this form to the closed drafts.
    if (useStore.getState().closedLaunchDrafts.some((kept) => kept.id === draftID)) discardClosed(draftID)
    if (useStore.getState().launchDraft?.id === draftID) discard(false)
    navigate('run', { runId: run?.id ?? waiting?.id ?? '' })
    const lowered = asked && given ? loweredText(asked, given) : ''
    const held = lowered ? `, within the server limit: ${lowered}` : ''
    if (run) toast.success(lowered ? `Session launched within the server limit: ${lowered}.` : 'Session launched')
    else if (waiting?.refusal) toast.message(`The launch waits and starts by itself${held}.`, { description: waiting.refusal })
    else toast.message(`The server has no room yet. The launch waits and starts by itself${held}.`)
    if (continueError) toast.error(continueError)
    // A waiting launch may still end without starting, so its question stays open until the person dismisses it.
    if (run && followUp) {
      api.questionDismiss(followUp.question).catch((err: unknown) => toast.error(`Session launched, but question ${followUp.question} stays in Needs you: ${message(err)}`))
    }
  }

  const submit = async () => {
    const signedInIdentity = sameIdentity()
    setLaunching(true)
    setError(null)
    setSetup(null)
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
      const command = adoptCommand(err)
      setUnadopted(command ? { workspace: workspaceID, command } : null)
    }
  }

  const notes = (
    <>
      {launchDraftError && (
        <Callout
          tone="failed"
          role="alert"
          title={launchDraftError === launchDraftLinkStatusPending ? 'Draft recovery is waiting for the local gateway.' : 'Your saved launch draft could not be read or saved.'}
          actions={<Button type="button" size="sm" variant="secondary" onClick={clearLaunchDraftError}>{launchDraftError === launchDraftLinkStatusPending ? 'Continue in memory' : 'Start a new draft'}</Button>}
        >
          {launchDraftError}
          {launchDraftError === launchDraftLinkStatusPending
            ? ' The current form stays in memory until the link check finishes.'
            : ' Start a new draft to replace the unreadable saved data.'}
        </Callout>
      )}
      {accountsReadError && (
        <Callout
          tone="failed"
          role="alert"
          title="Accounts could not be read."
          actions={<Button type="button" size="sm" variant="secondary" onClick={() => setAccountAttempt((attempt) => attempt + 1)}>Retry account read</Button>}
        >
          {accountsReadError} Retry before launching to confirm the selected account is still available.
        </Callout>
      )}
      {workspaceID && !workspace && (
        <Callout tone="failed" role="alert" title="This workspace no longer exists.">
          {phone ? 'Choose another repository; your task is kept.' : 'Pick another workspace in the sidebar; your task is kept.'}
        </Callout>
      )}
      {sameAgent && <p className="text-ui-sm text-state-needs-you">{continues.title} already runs {agentLabel(choice.agent, harness)}. Pick another agent to continue it.</p>}
      {agentError && <Callout tone="failed" role="alert">{agentError}</Callout>}
      {listMatters && ownRead?.error && (
        <Callout
          tone="failed"
          role="alert"
          title="Your logins could not be read."
          actions={<Button type="button" size="sm" variant="secondary" onClick={() => setLoginAttempt((n) => n + 1)}>Retry login read</Button>}
        >
          {ownRead.error}{login && ` Launch waits for them, since you picked ${login.name}.`}
        </Callout>
      )}
      {loginsOffered && ownLogins?.length === 1 && !ownLogins[0]!.automatic && (
        <p className="text-ui-sm text-state-needs-you">
          Your only login has Automatic off, so a session that names no login is refused until you turn Automatic on, on Agents or with <span className="font-code">{cli} agent logins auto {ownLogins[0]!.name} on</span>.
        </p>
      )}
      {noAgents && (
        <Callout
          tone="neutral"
          title={sharedAccount ? `Neither you nor ${accountName} has an agent installed.` : 'No agent is installed in your environment.'}
          actions={<Button type="button" size="sm" onClick={setUp}>Set up an agent</Button>}
        >
          {sharedAccount
            ? `A session on ${accountName}'s account uses ${accountName}'s login and your installation of the agent, or ${accountName}'s when you have none. Set up an agent opens Agents, where Add agent installs it in your environment.`
            : 'Set up an agent opens Agents, where Add agent installs it.'}
        </Callout>
      )}
      {agents && agentError === null && <RefusalNotes agents={agents} accountName={accountName} accountPlace={phone ? 'More options → Account' : 'Account'} />}
      {agents && agentError === null && <SignedOutNote agent={choice.agent} owner={sharedAccount ? accountName : undefined} signedIn={!!pickedAdded && !pickedAdded.problem} />}
      {pickedAdded?.problem && (
        <Callout
          tone="needs-you"
          role="status"
          title={`Your login ${pickedAdded.name} is signed out`}
          actions={addedRefused
            ? <span className="font-code text-ui-sm break-words">{addedRefused}</span>
            : canSignIn && <Button type="button" size="sm" variant="secondary" onClick={() => openSignIn({ agent: loginAgent, mode: 'again', login: pickedAdded.id, name: pickedAdded.name })}>Sign in to {pickedAdded.name} again</Button>}
        >
          <p className="font-code text-ui-sm">{pickedAdded.problem}</p>
        </Callout>
      )}
      {savedRead.error && (
        <Callout
          tone="failed"
          role="alert"
          title="Your saved launch choices could not be read."
          actions={<Button type="button" size="sm" variant="secondary" onClick={() => setSavedAttempt((n) => n + 1)}>Try again</Button>}
        >
          {savedRead.error} {saved ? 'The choices shown are the ones last read from the server.' : 'The choices shown are this browser\'s last launch.'}
        </Callout>
      )}
      {saved && <SavedIssues title="Saved defaults not used" issues={(saved.invalid ?? []).filter((issue) => !issue.field.startsWith('agents.') || issue.field.split('.')[1] === harness)} />}
    </>
  )
  // Ticks while open, so a usage window that resets drops out.
  useClock()
  const now = Date.now()
  const accountReadiness = (member: Member) => readiness(accountStatus[member.id], harness, member.id === ownAccountID ? undefined : member.display_name, now)
  // Only the default login's usage is read here, with the account's when there are several accounts.
  const loginUsage = { default: accountStatus[ownAccountID]?.usage?.find((provider) => provider.provider === loginAgent) }
  const moves = !fallbackParams(fallback, accounts, account, ownForm).no_fallback
  const setMoves = (on: boolean) => { fallbackPicked.current = true; setFallback({ ...fallback, off: !on }) }
  const moveSwitch = severalLogins && <MoveSwitch accounts={accounts.length > 1} moves={moves} onMoves={setMoves} disabled={launching} />
  const loginChoice = loginsOffered && (ownLogins
    ? (
      <div className="flex flex-col gap-1">
        <LoginPicker logins={ownLogins} value={login?.id ?? ''} onChange={(id) => setLogin(id ? { id, name: ownLogins.find((item) => item.id === id)?.name ?? id } : null)} onAdd={canSignIn ? () => openSignIn({ agent: loginAgent, mode: 'add', onAdded: pickAdded }) : undefined} addRefused={addedRefused} usage={loginUsage} now={now} moves={moves} move={moveSwitch} disabled={launching} />
        {loginWait === 'gone' && login && <p role="alert" className="text-ui-sm text-state-failed">You have no login {login.name} any more. Pick another to launch.</p>}
      </div>
    )
    : listMatters
      ? (login || ownRead === null) && (
        <p className="flex flex-col gap-1 text-ui-sm text-muted">
          <span className="text-ui font-medium text-text">Login</span>
          {login ? `${login.name}: ${ownRead === null ? 'reading your logins…' : 'your logins could not be read.'}` : 'Reading your logins…'}
        </p>
      )
      : canSignIn && ownRead?.error && (
        <div className="flex flex-col items-start gap-1">
          <span className="text-ui font-medium text-text">Login</span>
          <p role="alert" className="text-ui-sm text-state-failed">Your logins could not be read: {ownRead.error}</p>
          <Button type="button" size="sm" variant="secondary" onClick={() => setLoginAttempt((n) => n + 1)}>Retry login read</Button>
        </div>
      ))
  const fallbackOffered = accounts.length > 1 || severalLogins
  const saves = severalLogins
    ? accounts.length > 1
      ? 'Saves this account, the fallback accounts and whether a session may move to another login or account, for launches on every device; not the login.'
      : 'Saves whether a session may move to another login, for launches on every device; not the login.'
    : `Saves ${accounts.length > 1 ? 'this account and fallback' : 'the fallback'} for launches on every device${loginChoice ? '; not the login' : ''}.`
  // A phone keeps the login and its switch above More options, in sight with it shut.
  const accountChoice = (fallbackOffered || (!phone && loginChoice)) && (
    <div className="flex flex-col gap-2">
      {accounts.length > 1 && <AccountPicker accounts={accounts} ownAccountID={ownAccountID} value={account} onChange={(next) => { accountPicked.current = true; setError(null); setAccount(next) }} agentName={harness ? agentLabel(choice.agent, harness) : ''} status={accountReadiness} disabled={launching} />}
      {!phone && loginChoice}
      {fallbackOffered && (
        <>
          <FallbackOptions accounts={accounts} ownAccountID={ownAccountID} account={account} logins={ownForm} fallback={fallback} onFallback={(next) => { fallbackPicked.current = true; setFallback(next) }} status={accountReadiness} />
          {savesDefaults && <SaveAccountDefault choice={JSON.stringify([account, fallback])} onSave={saveAccountDefault} saves={saves} />}
        </>
      )}
    </div>
  )

  const signedOutName = canSignIn && loginsOffered ? error?.match(signedOutLogin)?.[1] : undefined
  const signedOut = signedOutName ? ownLogins?.find((item) => item.name === signedOutName || item.id === signedOutName) : undefined
  const failure = error && (
    <Callout
      ref={errorCallout}
      tone="failed"
      role="alert"
      title="Launch failed"
      actions={signedOut ? (addedRefused ? <span className="font-code text-ui-sm break-words">{addedRefused}</span> : (
        <Button type="button" size="sm" variant="secondary" onClick={() => openSignIn({ agent: loginAgent, mode: 'again', login: signedOut.id, name: signedOut.name })}>Sign in to {signedOut.name} again</Button>
      )) : unadopted && (isAdmin
        ? <Button type="button" size="sm" variant="secondary" onClick={() => { close(); navigate('workspace', { workspaceId: unadopted.workspace }) }}>Open workspace settings</Button>
        : <span className="text-ui-sm text-text">Ask an admin to adopt it with Review source mirror → Adopt candidate under Advanced on the workspace settings page.</span>)}
    >
      {unadopted && error.endsWith(' ' + unadopted.command) ? error.slice(0, -unadopted.command.length - 1) : error}
      {setup && <SetupOutput output={setup} />}{unadopted && <AdoptCommand command={unadopted.command} />}
    </Callout>
  )
  const launchLabel = (
    <>
      {launching && <LoaderCircle className="animate-spin motion-reduce:animate-none" aria-hidden />}
      {late ? stillWaiting : launching ? 'Launching…' : 'Launch'}
    </>
  )
  // agents is null while the chosen account's list is read, and harness may still be the last account's.
  const launchDisabled = launching || !accountsRead || accountsReadError !== null || !workspace || !account || !harness || !agents || taskMissing || dictating || loginWait !== null || (listMatters && ownRead === null) || sameAgent

  const submitIfReady = () => { if (open && !launchDisabled) void submit() }
  const launchKeyDown = (event: React.KeyboardEvent<HTMLDivElement>) => {
    if (event.defaultPrevented || event.nativeEvent.isComposing || !isPress(event.nativeEvent, 'launch-submit')) return
    if (!(event.target instanceof Element) || event.target.closest('[role="dialog"], [role="alertdialog"], [role="menu"], [role="listbox"]') !== event.currentTarget) return
    event.preventDefault()
    if (!event.repeat) submitIfReady()
  }

  if (!visible) return null

  if (phone) {
    return (
      <PhoneLaunchSheet
        open={open}
        onClose={() => discard(true)}
        onDelete={reopened ? () => discard(false) : undefined}
        onSubmit={submitIfReady}
        onKeyDown={launchKeyDown}
        task={task}
        onTask={setTask}
        images={imagesOffered ? pictures : undefined}
        shared={shared}
        linked={linked}
        choice={choice}
        onAgent={(name) => { setError(null); choice.choose(name) }}
        workspaces={allWorkspaces}
        workspace={workspace}
        onWorkspace={(id) => { setError(null); setPickedWorkspace(id) }}
        accountName={sharedAccount ? accountName : undefined}
        login={loginChoice || undefined}
        lastSession={!last || pickedWorkspace !== null || workspaceID !== last.workspace_id ? 'none' : harness === last.harness ? 'repository and agent' : 'repository'}
        onAddWorkspace={() => { close(); navigate('workspaces') }}
        options={
          <>
            {permissionOffered && <PermissionControl value={permission} onChange={choosePermission} disabled={launching} />}
            {promptsChoice}
            {accountChoice}
            <AgentOptions choice={choice} onSetUp={setUp} onChoice={() => setError(null)} disabled={launching} />
            {limitsOffered && <RunLimitsOption value={limits} onChange={setLimits} effective={serverLimits.limits?.effective} disabled={launching} />}
            {childRunsOffered && <ChildRunsSwitch value={childRuns} onChange={setChildRuns} enabled={childSettings?.enabled} settings={childSettings} readError={childReadError} unavailable={mode === 'headless' ? 'Background sessions cannot start subsessions.' : undefined} disabled={launching} />}
            {reposOffered && !continues && <ExtraRepos options={extraOptions} value={extras} onChange={setExtras} disabled={launching} />}
          </>
        }
        notes={notes}
        failure={failure}
        disabled={launching}
        onSetUp={setUp}
        returnFocus={returnFocus}
        launch={<Button type="submit" form="launch-form" className="w-full" disabled={launchDisabled}>{launchLabel}</Button>}
      />
    )
  }

  return (
    <Dialog open={open} modal={false} onOpenChange={(next) => { if (!next) discard(true) }}>
      <SlideOut open={open} width={`${visibleLaunchWidth}px`}>
      <DialogPrimitive.Content
        {...returnFocus}
        forceMount
        onKeyDown={launchKeyDown}
        onCloseAutoFocus={(event) => {
          if (outsideClick.current) { event.preventDefault(); outsideClick.current = false }
          else returnFocus.onCloseAutoFocus(event)
        }}
        onPointerDownOutside={(event) => {
          event.preventDefault()
          if (!open) return
          outsideClick.current = true
          if (launching || dictating || task.trim() || pictures.images.length) {
            collapse()
            return
          }
          if ((choiceEdited.current || restored) && harness && useStore.getState().identityKey === identityKey) {
            rememberChoice(harness, mode, model.trim())
          }
          discard(false)
        }}
        onEscapeKeyDown={(event) => { event.preventDefault(); collapse() }}
        onInteractOutside={(event) => event.preventDefault()}
        className={cn(surface, 'relative grid h-full w-full grid-rows-[auto_minmax(0,1fr)_auto] gap-3 overflow-hidden rounded-none border-y-0 border-l-0 p-4 pt-[calc(1rem+var(--safe-top))] shadow-dialog outline-none')}
      >
        <DialogHeader>
          <DialogTitle>New session</DialogTitle>
          <DialogDescription className="text-pretty">Starts an agent in its own sandbox on the workspace's base branch.</DialogDescription>
        </DialogHeader>
        <form
          id="launch-form"
          className="-mx-1 flex min-h-0 flex-col gap-4 overflow-y-auto px-1 py-1 [&>*]:shrink-0"
          onSubmit={(event) => { event.preventDefault(); submitIfReady() }}
        >
          {closedOffer}
          {permissionOffered && <PermissionControl value={permission} onChange={choosePermission} disabled={launching} />}
          {promptsChoice}
          <RunFields choice={choice} task={task} onTask={setTask} onSetUp={setUp} onChoice={() => { choiceEdited.current = true; setError(null) }} disabled={launching} autoFocus shared={shared} linked={linked} account={accountChoice} owner={sharedAccount ? accountName : undefined} picked={pickedAdded && { agent: loginAgent, problem: pickedAdded.problem }} images={imagesOffered ? pictures : undefined} />
          {limitsOffered && <RunLimitsOption value={limits} onChange={setLimits} effective={serverLimits.limits?.effective} disabled={launching} />}
          {childRunsOffered && <ChildRunsSwitch value={childRuns} onChange={setChildRuns} enabled={childSettings?.enabled} settings={childSettings} readError={childReadError} unavailable={mode === 'headless' ? 'Background sessions cannot start subsessions.' : undefined} disabled={launching} />}
          {reposOffered && !continues && <ExtraRepos options={extraOptions} value={extras} onChange={setExtras} disabled={launching} />}
          {notes}
          {failure}
        </form>
        <DialogFooter className="sm:items-center">
          <div className="min-w-0 max-sm:order-last sm:mr-auto">
            <WorkspaceLine workspace={workspace} />
          </div>
          {reopened
            ? <Button variant="ghost" className="text-state-failed hover:not-aria-disabled:text-state-failed" onClick={() => discard(false)}>Delete draft</Button>
            : <Button variant="secondary" onClick={() => discard(false)}>Cancel</Button>}
          <Button type="submit" form="launch-form" disabled={launchDisabled}>
            {launchLabel}
            <Kbd size="sm" aria-hidden className="border-current/35 text-current coarse:hidden">{shortcutLabel('launch-submit')}</Kbd>
          </Button>
        </DialogFooter>
        <DialogPrimitive.Close asChild>
          <Button variant="ghost" size="icon-sm" label="Close" hint="Close, keeping a task as a draft" className="absolute top-2 right-2 z-20">
            <X />
          </Button>
        </DialogPrimitive.Close>
        <div
          role="separator"
          aria-orientation="vertical"
          aria-label="Resize launch panel"
          aria-controls="launch-form"
          aria-valuenow={Math.round(visibleLaunchWidth)}
          aria-valuemin={minLaunchWidth}
          aria-valuemax={launchMaxWidth}
          tabIndex={0}
          onPointerDown={startResize}
          onKeyDown={resizeKey}
          className={cn(focusRing, 'absolute inset-y-0 right-0 z-10 w-2 cursor-col-resize touch-none hover:bg-hover-chrome coarse:w-4')}
        />
      </DialogPrimitive.Content>
      </SlideOut>
    </Dialog>
  )
}

const sharedNotice = 'Shared from another app: review it before launching'
const followUpNotice = 'Your answer from Needs you: review it before launching'
const continueNotice = 'Written from the session you continue: review it before launching'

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
