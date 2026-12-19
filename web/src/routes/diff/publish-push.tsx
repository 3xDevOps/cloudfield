import { useEffect, useId, useRef, useState } from 'react'
import { Button } from '@/components/ui/button'
import { Callout } from '@/components/ui/callout'
import { Code } from '@/components/ui/code'
import { Collapsible, CollapsibleContent, CollapsibleTrigger } from '@/components/ui/collapsible'
import { FormField } from '@/components/ui/form-field'
import { Input } from '@/components/ui/input'
import { Label } from '@/components/ui/label'
import { Select, SelectContent, SelectItem, SelectTrigger, SelectValue } from '@/components/ui/select'
import { Textarea } from '@/components/ui/textarea'
import { Actual, Attest, Diagnostics, InlineError, Outcome } from '@/routes/diff/publish-parts'
import { stateLabel } from '@/routes/diff/publish-pr'
import type { Publish } from '@/routes/diff/publish-state'
import { githubRepository, pushMatches, sameBranch } from '@/routes/diff/publish-target'

/** Why no push sentence can be written, which also holds the push back. */
function undetermined(p: Publish): string | null {
  const push = p.pushTarget
  if (p.start && !push.remote) return `No single push URL selected for ${p.start.head_repository}:${p.start.head_branch}. Choose a remote for PR #${p.start.number}, or add one with git and refresh.`
  if (!p.status?.remotes?.length) return 'This checkout has no remote. Add one with git in the session’s terminal, then refresh the status.'
  if (!push.remote) return 'This workspace sets no checkout Origin, so no destination is chosen for you. Pick a remote, or add one with git in the session’s terminal.'
  if (!push.repository) return `Remote ${push.remote} has more than one push URL. Choose the exact one.`
  if (!p.status.remotes.some((entry) => entry.name === push.remote && entry.push_urls.includes(push.repository))) {
    return 'The selected push URL is no longer on this remote. Choose a destination again.'
  }
  if (!push.head_branch.trim()) return p.status.detached ? 'The checkout is on a detached HEAD. Name the branch to push this commit as.' : 'Name the branch to push to.'
  return null
}

/** Nothing is pushed or opened unless the sentence naming its destination is on screen. */
export function PushStep({ p }: { p: Publish }) {
  const ids = useId()
  const status = p.status
  const found = p.currentPRReview
  const gap = undetermined(p)
  const refused = Boolean(
    p.errors.push || (p.push && !p.push.pushed) || p.errors.discover || found?.result.error || p.errors.create || p.creation?.error,
  )
  const opened = useRef(false)
  if (gap || refused || p.sourceError) opened.current = true
  const [toggled, setToggled] = useState<boolean>()
  const pushOutcome = useRef<HTMLDivElement>(null)
  const creationOutcome = useRef<HTMLDivElement>(null)
  useEffect(() => {
    pushOutcome.current?.scrollIntoView({ block: 'nearest' })
  }, [p.push])
  useEffect(() => {
    creationOutcome.current?.scrollIntoView({ block: 'nearest' })
  }, [p.creation])
  if (!status) return null

  const { pushTarget: push, target, start } = p
  const urls = status.remotes?.find((remote) => remote.name === push.remote)?.push_urls ?? []
  const pr = found?.result.pull_request
  const identity = found?.result.identity || status.identity
  const advanced = toggled ?? opened.current
  const existing = pr?.state === 'open'
  const merged = pr?.state === 'merged' && !!status.head && pr.head_oid === status.head
  const matches = pushMatches(push, target)
  const replacement = existing && matches && !!start && pushMatches(push, start) &&
    (pr.number !== start.number || pr.repository.toLowerCase() !== start.repository.toLowerCase())
  const opens = !existing && !merged && !p.uncertain && p.wantsPR
  const canDiscover = p.caps.hasMethod('run.pr.status')
  const canPush = !p.busy && p.canWrite && p.caps.hasMethod('run.git.push') && !!p.expected?.head && !gap
  const canOpen =
    !p.busy && p.canWrite && p.caps.hasMethod('run.pr.create') && !!p.expected && !p.uncertain && !!found && !found.result.error && !!found.result.identity &&
    !!p.title.trim()
  const pushOnly = () => void p.perform('push', p.pushBranch)

  return (
    <div className="grid min-w-0 gap-4">
      <section aria-label="Destination" className="grid min-w-0 gap-2 text-ui text-text">
        {gap ? (
          <p>{gap}</p>
        ) : (
          <div className="grid min-w-0 gap-1 text-ui-sm [overflow-wrap:anywhere]">
            <p><span className="text-muted">Push to </span><Code>{push.repository}</Code></p>
            <p><span className="text-muted">Branch </span>{status.branch !== push.head_branch && <><Code>{status.branch || status.head.slice(0, 8)}</Code> → </>}<Code className="inline-block max-w-full align-top">{push.head_branch}</Code></p>
          </div>
        )}
        <InlineError>{p.errors.push}</InlineError>
        {p.push && (
          <div ref={pushOutcome}>
            <Outcome label="Push outcome">
              <p>Pushed: {p.push.pushed ? 'yes' : 'no'}</p>
              <p className="font-code break-all">
                {p.push.head} → {p.push.target.repository} · {p.push.target.head_branch}
              </p>
              <Actual actual={p.push.actual} />
              <Diagnostics output={p.push.output} error={p.push.error} />
            </Outcome>
          </div>
        )}
        {pr && (
          <div className="grid min-w-0 gap-0.5 [overflow-wrap:anywhere]">
            <a className="justify-self-start text-accent underline-offset-2 hover:underline" href={pr.url} target="_blank" rel="noreferrer">
              #{pr.number}: {pr.title}
            </a>
            <p className="text-ui-sm text-muted">
              {stateLabel(pr)} · {pr.head_repository}:{pr.head_branch} → {pr.repository}:{pr.base_branch}
              {existing && !gap && (matches ? ` · Pushing updates #${pr.number}.` : ` · This push won’t update #${pr.number}.`)}
              {merged && ' · This commit was already merged.'}
            </p>
          </div>
        )}
        {replacement && (
          <p className="text-ui-sm text-state-needs-you">This branch now updates {pr.repository}#{pr.number}, not the session’s starting pull request {start.repository}#{start.number}.</p>
        )}
        {start && !gap && !pushMatches(push, start) && (
          <p className="text-ui-sm text-state-needs-you">This push won’t update {start.repository}#{start.number}. Its head is {start.head_repository}:{start.head_branch}.</p>
        )}
        {p.action === 'discover' && !p.uncertain && <p role="status" className="text-ui-sm text-muted">Looking for an existing pull request…</p>}
        <InlineError>{p.sourceError}</InlineError>
        <InlineError>{p.errors.discover}</InlineError>
        {found && (
          <>
            <Actual actual={found.result.actual} />
            <Diagnostics output={found.result.output} error={found.result.error} />
          </>
        )}
        <InlineError>{p.errors.create}</InlineError>
        {p.creation && (
          <div ref={creationOutcome}>
            <Outcome label="PR creation outcome">
              <p>
                Created: {p.creation.created ? 'yes' : 'no'} · Reconciled: {p.creation.reconciled ? 'yes' : 'no'}
              </p>
              <Actual actual={p.creation.actual} />
              <Diagnostics output={p.creation.output} error={p.creation.error} />
            </Outcome>
          </div>
        )}
        <Collapsible open={advanced} onOpenChange={setToggled} className="min-w-0">
          <CollapsibleTrigger>
            <span className="text-ui-sm text-muted">Change destination</span>
          </CollapsibleTrigger>
          <CollapsibleContent>
            <div className="mt-1 grid min-w-0 gap-3 rounded-panel border border-seam bg-chrome p-3">
              <fieldset disabled={p.busy} className="grid min-w-0 gap-3 sm:grid-cols-[minmax(0,3fr)_minmax(0,5fr)_minmax(0,4fr)]">
                <div className="grid min-w-0 gap-1.5">
                  <Label htmlFor={`${ids}-remote`}>Push remote</Label>
                  <Select
                    value={push.remote}
                    onValueChange={(remote) => {
                      const next = status.remotes?.find((entry) => entry.name === remote)?.push_urls ?? []
                      p.changePushTarget({ remote, repository: next.length === 1 ? next[0]! : '' })
                    }}
                  >
                    <SelectTrigger id={`${ids}-remote`} className="min-w-0">
                      <SelectValue placeholder="Choose remote" />
                    </SelectTrigger>
                    <SelectContent>
                      {status.remotes?.map((remote) => (
                        <SelectItem key={remote.name} value={remote.name}>
                          {remote.name}
                        </SelectItem>
                      ))}
                    </SelectContent>
                  </Select>
                </div>
                <div className="grid min-w-0 gap-1.5">
                  <Label htmlFor={`${ids}-url`}>Writable push URL</Label>
                  <Select value={push.repository} onValueChange={(repository) => p.changePushTarget({ repository })}>
                    <SelectTrigger id={`${ids}-url`} className="min-w-0" disabled={!urls.length}>
                      <SelectValue placeholder="Choose exact URL" />
                    </SelectTrigger>
                    <SelectContent>
                      {urls.map((url) => (
                        <SelectItem key={url} value={url}>
                          {url}
                        </SelectItem>
                      ))}
                    </SelectContent>
                  </Select>
                </div>
                <FormField label="Push head branch">
                  <Input value={push.head_branch} onChange={(event) => p.changePushTarget({ head_branch: event.target.value })} />
                </FormField>
              </fieldset>
              <dl className="grid min-w-0 grid-cols-[auto_minmax(0,1fr)] gap-x-4 gap-y-1 text-ui-sm">
                <dt className="text-muted">HEAD</dt>
                <dd className="font-code break-all">{status.head || '(unborn)'}</dd>
                <dt className="text-muted">Agent account</dt>
                <dd className="break-words">
                  {status.account_name || status.account_member_id} <span className="font-code text-muted">{status.account_member_id}</span>
                </dd>
                {status.upstream && (
                  <>
                    <dt className="text-muted">Upstream</dt>
                    <dd className="font-code break-all">
                      {status.upstream.remote}/{status.upstream.branch}
                    </dd>
                  </>
                )}
              </dl>
            </div>
          </CollapsibleContent>
        </Collapsible>
        {!existing && !merged && !p.uncertain && canDiscover && p.caps.hasMethod('run.pr.create') && (githubRepository(push.repository) || opens) && (
          <Attest checked={opens} disabled={p.busy} onChange={p.togglePR}>Open a pull request</Attest>
        )}
        {(advanced || opens) && (
          <fieldset aria-label="GitHub pull request" disabled={p.busy || p.uncertain} className={advanced ? 'grid min-w-0 gap-4 sm:grid-cols-2' : 'grid min-w-0 gap-4'}>
            {advanced && (
              <FormField label="PR repository (owner/name)">
                <Input value={target.repository} onChange={(event) => p.changeTarget('repository', event.target.value)} />
              </FormField>
            )}
            <FormField label="PR base branch">
              <Input value={target.base_branch} onChange={(event) => p.changeTarget('base_branch', event.target.value)} />
            </FormField>
            {advanced && (
              <>
                <FormField label="PR head repository (owner/name)">
                  <Input value={target.head_repository} onChange={(event) => p.changeTarget('head_repository', event.target.value)} />
                </FormField>
                <FormField label="PR head branch">
                  <Input value={target.head_branch} onChange={(event) => p.changeTarget('head_branch', event.target.value)} />
                </FormField>
              </>
            )}
          </fieldset>
        )}
        {opens && sameBranch(target) && <p className="text-ui-sm text-state-needs-you">Choose a different base branch or push without a pull request.</p>}
        {(opens || p.uncertain) && p.targetComplete && (
          <p className="break-all">
            PR <Code>{target.head_repository}:{target.head_branch}</Code> → <Code>{target.repository}:{target.base_branch}</Code>
            {identity && <> as {identity}</>}
          </p>
        )}
        {opens && !gap && !matches && p.targetComplete && (
          <p className="text-ui-sm text-state-needs-you">The push destination differs from the PR head. Match them to push and open together.</p>
        )}
        {opens && (!found || found.result.error) && p.action !== 'discover' && (
          <div>
            <Button variant="secondary" disabled={p.busy || !p.expected || !p.targetComplete || !canDiscover} onClick={() => void p.perform('discover', p.discoverPR)}>
              Discover existing PR
            </Button>
          </div>
        )}
        {advanced && found && !pr && !found.result.error && <p className="text-ui-sm text-muted">No existing PR for this exact repository, base and head.</p>}
      </section>
      {opens && p.targetComplete && (
        <div className="grid min-w-0 gap-4">
          <FormField label="PR title" help={p.title.trim() ? undefined : 'A pull request needs a title.'}>
            <Input value={p.title} disabled={p.busy} onChange={(event) => p.setTitle(event.target.value)} />
          </FormField>
          <FormField label="PR description">
            <Textarea className="max-h-80" value={p.body} disabled={p.busy} onChange={(event) => p.setBody(event.target.value)} />
          </FormField>
          <Attest checked={p.draft} disabled={p.busy} onChange={p.setDraft}>
            Draft PR
          </Attest>
        </div>
      )}
      {p.uncertain && (
        <Callout tone="needs-you" role="alert">
          Creation outcome is uncertain. Keep this exact target and reconcile read-only; creation will not be retried.
        </Callout>
      )}
      <div className="flex flex-wrap items-center gap-2">
        {p.uncertain ? (
          <Button disabled={p.busy || !p.expected || !p.caps.hasMethod('run.pr.status')} onClick={() => void p.perform('discover', p.discoverPR)}>
            Reconcile PR read-only
          </Button>
        ) : !opens || !p.targetComplete ? (
          <Button disabled={!canPush} onClick={pushOnly}>
            {replacement ? `Push to #${pr.number} instead` : 'Push branch'}
          </Button>
        ) : p.pushed || gap || (!matches && canOpen) ? (
          <Button disabled={!canOpen} onClick={() => void p.perform('create', p.createPR)}>
            Open pull request
          </Button>
        ) : (
          <Button disabled={!canPush || !canOpen || !matches} onClick={() => void p.perform('push', p.pushAndOpen)}>
            Push and open pull request
          </Button>
        )}
        {((opens && p.targetComplete) || p.uncertain) && (
          <Button variant="secondary" disabled={!canPush} onClick={pushOnly}>
            Push only
          </Button>
        )}
      </div>
    </div>
  )
}
