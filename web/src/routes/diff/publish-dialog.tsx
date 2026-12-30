import { createContext, useContext, useEffect, useRef, useState, type ReactNode } from 'react'
import { create } from 'zustand'
import { RefreshCw } from '@/components/icons'
import { Button } from '@/components/ui/button'
import { Code } from '@/components/ui/code'
import { Dialog, DialogContent, DialogDescription, DialogHeader, DialogTitle, DialogTrigger } from '@/components/ui/dialog'
import { Tabs, TabsContent, TabsList, TabsTrigger } from '@/components/ui/tabs'
import { api, type Api } from '@/lib/api'
import { coarsePointer, useMediaQuery } from '@/lib/hooks'
import { poppedView, publishInDashboard } from '@/lib/pop-out'
import { cn } from '@/lib/utils'
import { CommitStep } from '@/routes/diff/publish-commit'
import { Diagnostics, InlineError, Warning } from '@/routes/diff/publish-parts'
import { PushStep } from '@/routes/diff/publish-push'
import type { ScopedRun } from '@/routes/diff/publish-pr'
import { usePublish, type Publish } from '@/routes/diff/publish-state'
import { useStore } from '@/store'

const useRequests = create<Record<string, true>>(() => ({}))

/** Opens the run's Publish dialog, now or when the Changes view first mounts it. */
export function openPublish(runID: string) {
  useRequests.setState({ [runID]: true })
}

const Hosted = createContext(false)

function requestKeyOf(run: ScopedRun): string {
  return run.repo ? `${run.id}#${run.repo}` : run.id
}

/** Mounts one Publish dialog per repo of a multi-repo run, so a typed message or
 * an uncertain PR creation survives switching repo tabs. Inside it, each
 * `PublishDialog` is only the button that opens its repo's dialog. */
export function PublishHosts({ repos, children }: { repos: { run: ScopedRun; name?: string }[]; children: ReactNode }) {
  return (
    <Hosted.Provider value>
      {!poppedView && repos.map(({ run, name }) => (
        <PublishPanel key={requestKeyOf(run)} run={run} repoName={name} />
      ))}
      {children}
    </Hosted.Provider>
  )
}

/** Stays mounted while the run is open so a typed message or an uncertain
 * PR creation survives closing the dialog and switching views. `quiet` gives
 * the view's one filled button to another action. */
export function PublishDialog({ run, client = api, quiet = false, repoName }: { run: ScopedRun; client?: Api; quiet?: boolean; repoName?: string }) {
  const hosted = useContext(Hosted)
  // What is typed in a Publish dialog lives in the dashboard, which keeps Changes mounted while it is away.
  if (poppedView) return <Button size="sm" variant={quiet ? 'secondary' : 'primary'} onClick={() => publishInDashboard(run.id, requestKeyOf(run))}>Publish…</Button>
  if (!hosted) return <PublishPanel run={run} client={client} quiet={quiet} repoName={repoName} />
  return <Button size="sm" variant={quiet ? 'secondary' : 'primary'} onClick={() => openPublish(requestKeyOf(run))}>Publish…</Button>
}

function PublishPanel({ run, client = api, quiet, repoName }: { run: ScopedRun; client?: Api; quiet?: boolean; repoName?: string }) {
  const hosted = useContext(Hosted)
  const [open, setOpen] = useState(false)
  const requestKey = requestKeyOf(run)
  const requested = useRequests((all) => all[requestKey])
  useEffect(() => {
    if (!requested) return
    setOpen(true)
    useRequests.setState(({ [requestKey]: _, ...rest }) => rest, true)
  }, [requested, requestKey])
  const p = usePublish(run, client, open)
  const [chosen, setStep] = useState<string>()
  // Nothing left to commit when the first status arrives: open on the push.
  const first = useRef<string>(undefined)
  if (p.status) first.current ??= p.status.changes?.length ? 'commit' : 'push'
  const step = chosen ?? first.current
  const wrapping = useStore((s) => s.diffWrap)
  const coarse = useMediaQuery(coarsePointer)
  return (
    <Dialog open={open} onOpenChange={setOpen}>
      {!hosted && (
        <DialogTrigger asChild>
          <Button size="sm" variant={quiet ? 'secondary' : 'primary'}>Publish…</Button>
        </DialogTrigger>
      )}
      <DialogContent size="lg">
        <DialogHeader>
          <DialogTitle>{repoName ? `Publish ${repoName}` : 'Publish'}</DialogTitle>
          <DialogDescription>
            Commit or push as the session’s account. Opening a pull request is optional.
          </DialogDescription>
        </DialogHeader>
        <Checkout p={p} showBranch={step !== 'push'} />
        {!p.canWrite && (
          <p className="text-ui-sm text-muted">You can read this checkout. Committing, pushing and opening a pull request need the collaborator role.</p>
        )}
        {p.status && (
          <Tabs value={step} onValueChange={setStep} className="grid min-w-0 gap-3">
            <TabsList look="segmented" className="justify-self-start">
              <TabsTrigger value="commit">Commit <span className="text-muted tabular-nums">{p.status.changes?.length ?? 0}</span></TabsTrigger>
              <TabsTrigger value="push">Push</TabsTrigger>
            </TabsList>
            <TabsContent value="commit">
              <CommitStep p={p} wrap={wrapping ?? coarse} onContinue={() => setStep('push')} />
            </TabsContent>
            <TabsContent value="push">
              <PushStep p={p} />
            </TabsContent>
          </Tabs>
        )}
      </DialogContent>
    </Dialog>
  )
}

function Checkout({ p, showBranch }: { p: Publish; showBranch: boolean }) {
  const status = p.status
  return (
    <section aria-label="Session checkout" className="grid min-w-0 gap-1">
      <div className="flex min-w-0 items-center gap-2 text-ui-sm text-muted">
        {status ? (
          <p className="min-w-0 flex-1 break-words">
            {(showBranch || status.detached) && <><span className="font-code text-text">{status.branch || '(detached)'}</span> at{' '}</>}
            <span className="font-code text-text" title={status.head}>{status.head.slice(0, 8) || '(unborn)'}</span> as{' '}
            {status.account_name || status.account_member_id}, <span className="whitespace-nowrap">GitHub <span className="text-text">{status.identity || 'login unavailable'}</span></span>
          </p>
        ) : (
          <p className="min-w-0 flex-1">{p.errors.status ? 'Native Git status is unavailable.' : 'Loading native Git status…'}</p>
        )}
        <Button variant="ghost" size="icon-sm" hint="Refresh status" className="-mr-2" label="Refresh status" disabled={p.busy} onClick={() => void p.perform('status', p.refreshStatus)}>
          <RefreshCw className={cn(p.action === 'status' && 'animate-spin motion-reduce:animate-none')} />
        </Button>
      </div>
      <InlineError>{p.errors.status}</InlineError>
      {status && !p.statusReady && !p.busy && (
        <Warning role="status">
          Showing the last known checkout state. Refresh the status before another change; a lost response does not establish
          whether an earlier action succeeded.
        </Warning>
      )}
      {status?.identity_error && (
        <>
          <InlineError>{status.identity_error}</InlineError>
          <p className="text-ui-sm text-muted">
            A pull request is opened with this account’s GitHub login. Run <Code>gh auth login</Code> in the session’s terminal, then refresh the
            status.
          </p>
        </>
      )}
      {status && <Diagnostics output={status.output} error={status.error} />}
    </section>
  )
}
