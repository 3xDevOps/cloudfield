import { create } from 'zustand'
import { createJSONStorage, persist, type StorageValue } from 'zustand/middleware'
import { shallow } from 'zustand/shallow'
import { clampTerminalFontSize } from '@/lib/term-font'
import { batched } from '@/store/batch'
import { createAgentModelsSlice, type AgentModelsSlice } from '@/store/agent-models'
import { createCollaborationSlice, type CollaborationSlice } from '@/store/collaboration'
import { createAssistantSlice, clampAssistantWidth, onPhone, openedForACard, type AssistantSlice } from '@/store/assistant'
import { createBoardSlice, type BoardSlice } from '@/store/board'
import { createCostSlice, type CostSlice } from '@/store/cost'
import { createDevicesSlice, type DevicesSlice } from '@/store/devices'
import { createWaitingLaunchesSlice, type WaitingLaunchesSlice } from '@/store/waiting-launches'
import { createDiffSlice, type DiffSlice } from '@/store/diff'
import { createEdgeSlice, type EdgeSlice, watchEdge } from '@/store/edge'
import { isLiveRun } from '@/routes/files/sources'
import { createFilesSlice, type FileTab, normalizeSavedFileTabs, type FilesSlice } from '@/store/files'
import { createEnvTerminalSlice, type EnvTerminalSlice } from '@/store/env-terminal'
import { createLanesSlice, normalizeLaneHidden, normalizeLaneScopes, normalizeLaneWindow, type LanesSlice } from '@/store/lanes'
import { createLinearSlice, type LinearSlice } from '@/store/linear'
import { createLocalSlice, type LocalSlice } from '@/store/local'
import { createMembersSlice, type MembersSlice } from '@/store/members'
import { createPaletteSlice, type PaletteSlice } from '@/store/palette'
import { createPresenceSlice, type PresenceSlice } from '@/store/presence'
import { createTypingSlice, type TypingSlice } from '@/store/typing'
import { createRunsSlice, type RunsSlice } from '@/store/runs'
import { createServerSlice, type ServerSlice } from '@/store/server'
import { createSessionsSlice, type SessionsSlice } from '@/store/sessions'
import { createSideQuestionsSlice, type SideQuestionsSlice } from '@/store/side-questions'
import { createWorkspacesSlice, type WorkspacesSlice } from '@/store/workspaces'
import { createUpdatesSlice, type UpdatesSlice } from '@/store/updates'
import { createTerminalSlice, type TerminalSlice } from '@/store/terminal'
import { createTilesSlice, normalizeSavedRunPanels, normalizeSavedTiles, panelsFromSavedViews, type TilesSlice } from '@/store/tiles'
import { createTraceSlice, type TraceSlice } from '@/store/trace-log'
import { createTimelineSlice, type TimelineSlice } from '@/store/timeline'
import { createMessagesSlice, messageListViewed, type MessagesSlice } from '@/store/messages'
import { createViewContextSlice, type ViewContextSlice } from '@/store/view-context'
import { createWatchesSlice, type WatchesSlice } from '@/store/watches'
import { createWorkflowSignalsSlice, type WorkflowSignalsSlice } from '@/store/workflow-signals'
import { createEndedItemsSlice, type EndedItemsSlice } from '@/store/ended-items'
import {
  createUiSlice,
  maxLaunchWidth,
  maxRunDetailsWidth,
  maxSidebarWidth,
  minLaunchWidth,
  minRunDetailsWidth,
  minRunPanelWidth,
  minSidebarWidth,
  normalizeRunPanelShares,
  normalizeBoardMapFolded,
  normalizeBoardMapViewports,
  normalizeBoardViews,
  onboardingSteps,
  type OnboardingStep,
  type UiSlice,
} from '@/store/ui'

/**
 * Versions up to 2 persisted the onboarding resume point as an index into the
 * step list before "Git identity" was inserted at position two.
 */
const v0OnboardingSteps = ['Link', 'Workspace', 'Repository', 'Agents', 'First run']

/** Before 8 the wizard had six steps; each maps to the step that absorbed it.
 * Link and Git identity went into Connect, which became the sign-in screen
 * in 15, so they resume where Connect does. */
const v7OnboardingSteps: Record<string, OnboardingStep> = {
  Link: 'Repository',
  'Git identity': 'Repository',
  Workspace: 'Repository',
  Repository: 'Repository',
  Agents: 'Agent',
  'First run': 'First session',
}

export type RootState = ServerSlice &
  AgentModelsSlice &
  WorkspacesSlice &
  RunsSlice &
  MembersSlice &
  DevicesSlice &
  WaitingLaunchesSlice &
  WatchesSlice &
  EdgeSlice &
  TerminalSlice &
  EnvTerminalSlice &
  BoardSlice &
  PaletteSlice &
  PresenceSlice &
  TypingSlice &
  CostSlice &
  TimelineSlice &
  LanesSlice &
  TilesSlice &
  FilesSlice &
  DiffSlice &
  CollaborationSlice &
  LocalSlice &
  LinearSlice &
  UpdatesSlice &
  MessagesSlice &
  SessionsSlice &
  SideQuestionsSlice &
  TraceSlice &
  AssistantSlice &
  ViewContextSlice &
  WorkflowSignalsSlice &
  EndedItemsSlice &
  UiSlice

/** Only view preferences and the current dashboard location survive a reload; server data is re-hydrated. */
const persistedUi = (s: RootState) => ({
  theme: s.theme,
  textSize: s.textSize,
  sidebarWidth: s.sidebarWidth,
  launchWidth: s.launchWidth,
  runDetailsWidth: s.runDetailsWidth,
  runPanelWidth: s.runPanelWidth,
  runPanelShares: s.runPanelShares,
  sidebarCollapsed: s.sidebarCollapsed,
  // A phone never reopens the sheet on load.
  assistantOpen: s.assistantOpen && !onPhone(),
  assistantWidth: s.assistantWidth,
  terminalDockHeight: s.terminalDockHeight,
  detailsOpen: s.detailsOpen,
  workflowOpen: s.workflowOpen,
  terminalFontSize: s.terminalFontSize,
  terminalFitWidth: s.terminalFitWidth,
  singleKeyShortcuts: s.singleKeyShortcuts,
  diffWrap: s.diffWrap,
  editorWrap: s.editorWrap,
  activeWorkspace: s.activeWorkspace,
  filesScope: s.filesScope,
  savedFileTabs: s.savedFileTabs,
  ownerFilter: s.ownerFilter,
  route: s.route,
  boardViews: s.boardViews,
  boardMapAllWorkspaces: s.boardMapAllWorkspaces,
  boardMapViewports: s.boardMapViewports,
  boardMapFolded: s.boardMapFolded,
  laneWindow: s.laneWindow,
  laneGroup: s.laneGroup,
  laneHidden: s.laneHidden,
  sessionsLanes: s.sessionsLanes,
  laneScopes: s.laneScopes,
  savedLaunchDefaults: s.savedLaunchDefaults,
  savedRunViews: s.savedRunViews,
  savedRunPanels: s.savedRunPanels,
  savedTiles: s.savedTiles,
  dismissedUpdates: s.dismissedUpdates,
  sysboxNudgeDismissed: s.sysboxNudgeDismissed,
  onboarded: s.onboarded,
  onboardingStep: s.onboardingStep,
  onboardingFurthest: s.onboardingFurthest,
  onboardingWorkspace: s.onboardingWorkspace,
  onboardingSource: s.onboardingSource,
  onboardingRepo: s.onboardingRepo,
  onboardingFirstRun: s.onboardingFirstRun,
  onboardingAgentSkipped: s.onboardingAgentSkipped,
})

/** Partial: an older release stored fewer keys, and a migration may drop one. */
type PersistedState = Partial<ReturnType<typeof persistedUi>>
function normalizePersistedRoute(value: unknown, fallback: RootState['route']): RootState['route'] {
  if (!value || typeof value !== 'object' || Array.isArray(value)) return fallback
  const route = value as { name?: unknown; params?: unknown }
  if (typeof route.name !== 'string' || !route.params || typeof route.params !== 'object' || Array.isArray(route.params)) return fallback
  const params = route.params as Record<string, unknown>
  if (Object.values(params).some((param) => typeof param !== 'string')) return fallback
  return { name: route.name, params: params as Record<string, string> }
}


export function createRootStore() {
  const storage = createJSONStorage<PersistedState>(() => localStorage)
  let written: PersistedState | undefined
  const store = create<RootState>()(
    batched(persist(
      (...a) => ({
        ...createServerSlice(...a),
        ...createAgentModelsSlice(...a),
        ...createWorkspacesSlice(...a),
        ...createRunsSlice(...a),
        ...createMembersSlice(...a),
        ...createDevicesSlice(...a),
        ...createWaitingLaunchesSlice(...a),
        ...createWatchesSlice(...a),
        ...createEdgeSlice(...a),
        ...createEnvTerminalSlice(...a),
        ...createTerminalSlice(...a),
        ...createBoardSlice(...a),
        ...createPaletteSlice(...a),
        ...createPresenceSlice(...a),
        ...createTypingSlice(...a),
        ...createCostSlice(...a),
        ...createTimelineSlice(...a),
        ...createLanesSlice(...a),
        ...createTilesSlice(...a),
        ...createDiffSlice(...a),
        ...createFilesSlice(...a),
        ...createCollaborationSlice(...a),
        ...createLocalSlice(...a),
        ...createLinearSlice(...a),
        ...createUpdatesSlice(...a),
        ...createMessagesSlice(...a),
        ...createSessionsSlice(...a),
        ...createSideQuestionsSlice(...a),
        ...createTraceSlice(...a),
        ...createAssistantSlice(...a),
        ...createViewContextSlice(...a),
        ...createWorkflowSignalsSlice(...a),
        ...createEndedItemsSlice(...a),
        ...createUiSlice(...a),
      }),
      {
        name: 'aether.ui',
        version: 15,
        // Before 2 the Repository step record is unusable and is dropped, so
        // the step asks the gateway again. Before 3 the resume point is an
        // index. Before 4 there is no furthest step, so the resume point
        // stands in, or the header would turn every later step inert. Before 6
        // the stored width sized the old run pane, not the sidebar. Before 8
        // the step names are the six-step wizard's and the run dock height is
        // still stored. Before 9 map cameras frame the old packed geometry.
        // Before 10 launch defaults are not kept per member, so whose they
        // are is unknown and they are dropped. Before 12 every theme that was
        // never chosen was stored as 'system', so 'system' gives way to the
        // dark default. Before 13 a Mine switch stood where the owner filter
        // is; the filter starts at everyone. Before 14 Changes, Files and the
        // Browser filled a tile; on a desktop they open beside the main view.
        // Before 15 the wizard opened on Connect, which is now the sign-in
        // screen ahead of it, so a walk stopped there resumes at Repository.
        migrate: (persisted, version): PersistedState => {
          const state: PersistedState = { ...((persisted ?? {}) as PersistedState) }
          if (version < 2) {
            delete state.onboardingRepo
          }
          if (version < 3) {
            // Not via PersistedState: that collapses the field to the current
            // name type and the compiler stops checking this conversion.
            const step = (persisted as { onboardingStep?: unknown } | null)
              ?.onboardingStep
            ;(state as { onboardingStep?: string }).onboardingStep =
              typeof step === 'number' && v0OnboardingSteps[step]
                ? v0OnboardingSteps[step]
                : 'Link'
          }
          if (version < 4 && state.onboardingStep) {
            state.onboardingFurthest = state.onboardingStep
          }
          if (version < 5) delete (state as { groupBy?: unknown }).groupBy
          if (version < 6) delete state.sidebarWidth
          if (version < 6) delete (state as { lastHarnessByAccount?: unknown }).lastHarnessByAccount
          if (version < 7) {
            delete (state as { boardView?: unknown }).boardView
            delete (state as { boardMapViewports?: unknown }).boardMapViewports
          }
          if (version < 8) {
            const walk = state as { onboardingStep?: string; onboardingFurthest?: string }
            state.onboardingStep = v7OnboardingSteps[walk.onboardingStep ?? ''] ?? onboardingSteps[0]
            state.onboardingFurthest = v7OnboardingSteps[walk.onboardingFurthest ?? ''] ?? state.onboardingStep
            delete (state as { runDockHeight?: unknown }).runDockHeight
          }
          if (version < 9) delete state.boardMapViewports
          if (version < 10) delete (state as { launchDefaults?: unknown }).launchDefaults
          if (version < 11) {
            const walk = state as { onboardingStep?: string; onboardingFurthest?: string }
            if (walk.onboardingStep === 'First run') walk.onboardingStep = 'First session'
            if (walk.onboardingFurthest === 'First run') walk.onboardingFurthest = 'First session'
          }
          if (version < 12 && state.theme === 'system') delete state.theme
          if (version < 13) delete (state as { mineOnly?: unknown }).mineOnly
          if (version < 14 && !onPhone()) Object.assign(state, panelsFromSavedViews(state.savedRunViews, normalizeSavedTiles(state.savedTiles)))
          if (version < 15) {
            const walk = state as { onboardingStep?: string; onboardingFurthest?: string }
            if (walk.onboardingStep === 'Connect') walk.onboardingStep = 'Repository'
            if (walk.onboardingFurthest === 'Connect') walk.onboardingFurthest = 'Repository'
          }
          return state
        },
        // `migrate` only runs on a version change, and xterm does not validate
        // `fontSize`, so a corrupted `terminalFontSize` is guarded here.
        merge: (persisted, current) => {
          const stored = (persisted ?? {}) as PersistedState
          const query = typeof window === 'undefined' ? null : new URLSearchParams(window.location.search)
          const addressHasRoute = query?.has('run') === true || query?.has('page') === true
          return {
            ...current,
            ...stored,
            // A deep link or a phone's bare address wins; a desktop relaunch
            // starts at the gateway root and resumes the saved location.
            route: current.route.name === 'board' && !addressHasRoute ? normalizePersistedRoute(stored.route, current.route) : current.route,
            theme: stored.theme === 'light' || stored.theme === 'system' ? stored.theme : current.theme,
            boardViews: normalizeBoardViews(stored.boardViews),
            boardMapAllWorkspaces: stored.boardMapAllWorkspaces === true,
            boardMapViewports: normalizeBoardMapViewports(stored.boardMapViewports),
            boardMapFolded: normalizeBoardMapFolded(stored.boardMapFolded),
            laneWindow: normalizeLaneWindow(stored.laneWindow),
            laneGroup: stored.laneGroup === 'owner' ? 'owner' : 'status',
            laneHidden: normalizeLaneHidden(stored.laneHidden),
            sessionsLanes: stored.sessionsLanes === true,
            laneScopes: normalizeLaneScopes(stored.laneScopes),
            savedTiles: normalizeSavedTiles(stored.savedTiles),
            savedRunPanels: normalizeSavedRunPanels(stored.savedRunPanels),
            savedFileTabs: normalizeSavedFileTabs(stored.savedFileTabs),
            sidebarWidth: Math.min(maxSidebarWidth, Math.max(minSidebarWidth, Number(stored.sidebarWidth) || current.sidebarWidth)),
            launchWidth: Math.min(maxLaunchWidth, Math.max(minLaunchWidth, Number(stored.launchWidth) || current.launchWidth)),
            runDetailsWidth: Math.min(maxRunDetailsWidth, Math.max(minRunDetailsWidth, Number(stored.runDetailsWidth) || current.runDetailsWidth)),
            runPanelWidth: Math.max(minRunPanelWidth, Number(stored.runPanelWidth) || current.runPanelWidth),
            runPanelShares: normalizeRunPanelShares(stored.runPanelShares),
            // A card's notification opens the panel whatever was stored.
            assistantOpen: openedForACard() || (stored.assistantOpen === true && !onPhone()),
            assistantWidth: clampAssistantWidth(Number(stored.assistantWidth) || current.assistantWidth),
            terminalFontSize: clampTerminalFontSize(
              Number(stored.terminalFontSize ?? current.terminalFontSize),
            ),
            terminalFitWidth: stored.terminalFitWidth !== false,
          }
        },
        partialize: persistedUi,
        storage: storage && {
          ...storage,
          setItem: (name: string, value: StorageValue<PersistedState>) => {
            if (shallow(value.state, written)) return
            storage.setItem(name, value)
            written = value.state
          },
        },
      },
    )),
  )
  // A session leaves by a removal, a snapshot without it, or a reset; its kept message list goes with it.
  store.subscribe((state, previous) => {
    if (state.runs === previous.runs) return
    for (const [key, { scope }] of Object.entries(state.messageLists)) {
      if (scope.kind === 'run' && !(scope.runID in state.runs) && !messageListViewed(key)) state.dropMessageList(key)
    }
  })
  // The signed-in member's tabs, minus those of sessions that ended, are kept for the next load.
  store.subscribe((state, previous) => {
    const who = state.identityKey
    if (!who || who !== previous.identityKey || state.identityEpoch !== previous.identityEpoch) return
    if (state.fileTabs === previous.fileTabs && state.activeFileKey === previous.activeFileKey && state.runs === previous.runs) return
    // A list of the sessions, a reload's first included, closes the tabs of those it shows ended, except tabs holding unsaved edits.
    const ended = (tab: FileTab) => tab.kind === 'workspace' && tab.runID in state.runs && !isLiveRun(state.runs[tab.runID]!) && !(tab.key in state.drafts)
    if (state.runSnapshots !== previous.runSnapshots && state.fileTabs.some(ended)) {
      const open = state.fileTabs.filter((tab) => !ended(tab))
      store.setState({ fileTabs: open, activeFileKey: open.some((tab) => tab.key === state.activeFileKey) ? state.activeFileKey : open.at(-1)?.key ?? null })
      return
    }
    const tabs = state.fileTabs.filter((tab) => tab.kind === 'home' || !tab.runID || (tab.runID in state.runs && isLiveRun(state.runs[tab.runID]!)))
    const active = tabs.some((tab) => tab.key === state.activeFileKey) ? state.activeFileKey : null
    const saved = state.savedFileTabs[who] ?? { tabs: [], active: null }
    if (saved.active === active && shallow(saved.tabs, tabs)) return
    store.setState({ savedFileTabs: { ...state.savedFileTabs, [who]: { tabs, active } } })
  })
  watchEdge(store)
  return store
}

export type RootStore = ReturnType<typeof createRootStore>

export const useStore = createRootStore()

/** Whether the signed-in identity is still the one at this call. A sign-in change clears the old member's state, so an answer for them must not land in the new member's. */
export function sameIdentity(): () => boolean {
  const { identityKey } = useStore.getState()
  return () => useStore.getState().identityKey === identityKey
}
