import { useContext, useEffect, useState } from 'react'
import { MissingRun } from '@/components/missing-run'
import { ReconnectPill } from '@/components/shell/connection'
import { StaleBanner } from '@/components/shell/stale-banner'
import { TopBar } from '@/components/shell/top-bar'
import { PanelRight } from '@/components/icons'
import { Button } from '@/components/ui/button'
import { EmptyState } from '@/components/ui/empty-state'
import { answerInDashboard, keepDashboardTold, moveBack, type PoppedView } from '@/lib/pop-out'
import { useKeybindings } from '@/lib/keybindings'
import { runLabel } from '@/lib/status'
import { BrowserView } from '@/routes/browser'
import { ChangesView } from '@/routes/diff'
import { RunAgentContext, RunParamsContext } from '@/routes/run/agent-context'
import { controlMoving } from '@/routes/run/control-moving'
import { CapturesDialog } from '@/routes/run/captures'
import { RunSession } from '@/routes/run/session-host'
import { TerminalView } from '@/routes/run/terminal-view'
import { runViewIcon } from '@/routes/run/view-icons'
import { offeredViews, runViewLabel } from '@/routes/run/views'
import { useStore } from '@/store'
import { useCapability } from '@/store/hooks'
import type { RunRecord } from '@/store/runs'

function View({ run, view }: { run: RunRecord } & Pick<PoppedView, 'view'>) {
  const { agent, agentName, shells } = useContext(RunAgentContext)!
  const [captures, setCaptures] = useState<HTMLElement | true | null>(null)
  useEffect(() => {
    if (view === 'terminal' && controlMoving.delete(run.id)) agent.session.takeControl()
  }, [])
  const openCaptures = (opener: HTMLElement | null) => setCaptures(opener ?? true)
  return (
    <>
      {view === 'terminal' && <TerminalView run={run} agent={agent} shells={shells} onCaptures={openCaptures} />}
      {view === 'changes' && <ChangesView runID={run.id} agent={agent} agentName={agentName} />}
      {view === 'browser' && <BrowserView runID={run.id} agent={agent} agentName={agentName} onCaptures={openCaptures} />}
      <CapturesDialog
        runID={run.id}
        workspaceID={run.workspace_id}
        open={captures !== null}
        returnTo={captures === true ? null : captures}
        onOpenChange={(open) => { if (!open) setCaptures(null) }}
        onAnswer={(fact) => {
          setCaptures(null)
          answerInDashboard(run.id, fact)
        }}
      />
    </>
  )
}

/** Names the window. The framework writes the page's own title too, at times after this one, so the name is put back. */
export function useWindowTitle(name: string) {
  useEffect(() => {
    const write = () => { if (document.title !== name) document.title = name }
    write()
    const watch = new MutationObserver(write)
    watch.observe(document.head, { childList: true, subtree: true, characterData: true })
    return () => watch.disconnect()
  }, [name])
}

/** One view of one session, filling a window of its own. Everything that leads elsewhere leads to the dashboard. */
export function PopOutWindow({ own }: { own: PoppedView }) {
  const run = useStore((s) => s.runs[own.runId])
  const params = useStore((s) => s.route.params)
  const offered = offeredViews(run ?? ({ status: 'running' } as RunRecord), useCapability()).includes(own.view)
  const label = runViewLabel[own.view]
  const Icon = runViewIcon[own.view]
  const title = run && runLabel(run)
  // Not before the session is read: signing in to the store drops what the dashboard would hand over by then.
  const read = Boolean(run)
  const [ready, setReady] = useState(false)
  useEffect(() => read ? keepDashboardTold(own, {
    ready: () => setReady(true),
    show: ({ params: to, address }) => {
      if (to) useStore.setState({ route: { name: 'run', params: to } })
      if (address !== undefined) useStore.getState().requestBrowser(own.runId, address)
    },
  }) : undefined, [own, read])
  useKeybindings('browser', {
    'browser-address': own.view === 'browser' ? (event) => {
      event.preventDefault()
      event.stopPropagation()
      useStore.getState().requestBrowser(own.runId, '')
    } : undefined,
  })
  useWindowTitle(title ? `${label}: ${title}` : label)
  return (
    <div className="flex h-full min-h-0 flex-col bg-chrome text-ui text-text">
      <TopBar
        navigation={false}
        leading={(
          <span className="flex min-w-0 items-center gap-1.75 pl-2">
            <Icon aria-hidden className="size-3.5 shrink-0 text-icon-faint" />
            <h1 className="shrink-0 font-medium">{label}</h1>
            {title && <span className="min-w-0 truncate text-muted">{title}</span>}
          </span>
        )}
        trailing={(
          <Button variant="ghost" size="sm" hint="Closing the window does this too. Unsent work comes along." onClick={() => moveBack(own)}>
            <PanelRight aria-hidden />
            Move back to session
          </Button>
        )}
      />
      <StaleBanner />
      <main id="main" tabIndex={-1} className="relative mx-(--panel-gap) mb-(--panel-gap) min-h-0 flex-1 overflow-clip rounded-panel bg-canvas shadow-panel outline-none forced-colors:outline-1 forced-colors:outline-solid">
        {!run ? <MissingRun runId={own.runId} tiled />
          : !offered ? <EmptyState icon={<Icon />} title={`${label} is not available`}>This session has ended.</EmptyState>
            : (
              <RunSession run={run} views={[own.view]}>
                <RunParamsContext value={params}>{ready && <View run={run} view={own.view} />}</RunParamsContext>
              </RunSession>
            )}
      </main>
      <ReconnectPill />
    </div>
  )
}
