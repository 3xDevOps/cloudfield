import { useEffect, useRef, type ReactNode } from 'react'
import { ChevronRight } from '@/components/icons'
import { Badge } from '@/components/ui/badge'
import { Button } from '@/components/ui/button'
import { Callout } from '@/components/ui/callout'
import { CardControls, CardTitle } from '@/components/ui/card'
import { Code, CodeBlock } from '@/components/ui/code'
import { Dialog, DialogContent, DialogTitle } from '@/components/ui/dialog'
import { FadeStrip } from '@/components/ui/fade-strip'
import { RadioPills, RadioPillsItem } from '@/components/ui/radio-pills'
import { SectionLabel } from '@/components/ui/section-label'
import { Select, SelectContent, SelectItem, SelectTrigger, SelectValue } from '@/components/ui/select'
import { Switch } from '@/components/ui/switch'
import { Tabs, TabsList, TabsTrigger } from '@/components/ui/tabs'
import { ViewHeader } from '@/components/view-header'
import { useIsMobile } from '@/lib/breakpoints'
import { cn } from '@/lib/utils'
import { registerRoute } from '@/routes/registry'

const tabs = ['Overview', 'Rules', 'Preferences', 'Knowledge', 'Lessons', 'Decisions', 'Handoffs', 'Review', 'Sessions']
const counts: Record<string, string> = { Rules: '17', Knowledge: '9', Lessons: '4', Decisions: '7', Review: '7', Sessions: '23' }
const ruleSetNote = 'A rule set is the version of all rules and decisions a session was given.'

const plural = (n: number, one: string, many: string) => `${n} ${n === 1 ? one : many}`

function Meta({ children, className }: { children: ReactNode; className?: string }) {
  return <div className={cn('flex min-w-0 flex-wrap items-center gap-x-1.5 gap-y-1 text-ui-sm text-muted', className)}>{children}</div>
}

const Dot = () => <span aria-hidden className="max-sm:hidden">·</span>

function Item({ title, onOpen, dim, children }: { title: ReactNode; onOpen?: () => void; dim?: boolean; children?: ReactNode }) {
  return (
    <article className="relative flex min-w-0 flex-col gap-1.5 border-b border-seam px-4 py-3 last:border-b-0">
      <CardTitle onOpen={onOpen ?? (() => {})} className={cn('pr-6 font-normal [&>button]:after:rounded-none', dim && 'text-muted')}>
        {title}
      </CardTitle>
      {onOpen && <ChevronRight aria-hidden className="absolute top-3.5 right-4 size-3.5 text-muted" />}
      {children}
    </article>
  )
}

function Actions({ children }: { children: ReactNode }) {
  return <CardControls className="mt-0.5 flex-wrap gap-2">{children}</CardControls>
}

function Pills({ value, items, extra }: { value: string; items: [string, string][]; extra?: ReactNode }) {
  return (
    <div className="flex flex-wrap items-center justify-between gap-2 px-4 py-2">
      <RadioPills value={value} aria-label="Show" className="w-auto flex-wrap">
        {items.map(([v, n]) => (
          <RadioPillsItem key={v} value={v}>
            {v} <span className="text-muted tabular-nums">{n}</span>
          </RadioPillsItem>
        ))}
      </RadioPills>
      {extra}
    </div>
  )
}

function Note({ children }: { children: ReactNode }) {
  return <p className="border-b border-seam px-4 py-2 text-ui-sm text-muted">{children}</p>
}

const Scope = ({ children }: { children: ReactNode }) => <Badge tone="review">{children}</Badge>
const Link = ({ children }: { children: ReactNode }) => <Button variant="link" size="sm" className="text-ui-sm">{children}</Button>

const hold = (
  <div className="px-4 pt-3">
    <Callout tone="needs-you" title="HOLD merges to main" actions={<Button size="sm" variant="secondary">Lift hold</Button>}>
      Directive · expires in 5h · by Dana. No session may merge to main until it is lifted or expires.
    </Callout>
  </div>
)

function Overview({ go }: { go: () => void }) {
  const card = (title: string, body: ReactNode, button: string, attention?: boolean) => (
    <article className={cn('flex min-w-0 flex-col gap-2 rounded-panel border p-4', attention ? 'border-state-needs-you/40' : 'border-seam')}>
      <h3 className="text-ui-sm text-muted">{title}</h3>
      <p className={cn('text-prose font-medium', attention && 'text-state-needs-you')}>{body}</p>
      <div><Button size="sm" variant="secondary">{button}</Button></div>
    </article>
  )
  return (
    <>
      {hold}
      <div className="flex flex-col gap-3 p-4">
        <Callout
          tone="needs-you"
          title="3 sessions run an outdated rule set"
          actions={<><Button size="sm" variant="secondary" onClick={go}>Show</Button><Button size="sm" variant="secondary">Send update</Button></>}
        >
          They run rule set v12; the current one is v13. {ruleSetNote}
        </Callout>
        <div className="grid grid-cols-1 gap-3 sm:grid-cols-2">
          {card('Preferences and decisions (yours)', '6 standing preferences · 2 items on your Keep or Remove list', 'Open Keep or Remove', true)}
          {card('Rules', '14 active · 2 proposed', 'Open Rules')}
          {card('Review', '5 proposals waiting', 'Open Review')}
          {card('Stale', '5 items cite code that changed (4 notes, 1 lesson)', 'Show', true)}
        </div>
        <p className="text-ui-sm text-muted">Delivery: median 2.1 KB per session, 0 overflow.</p>
      </div>
    </>
  )
}

function RuleRow({ title, scope, v, by, ack, outdated, onOpen }: { title: ReactNode; scope: string; v: string; by: string; ack: string; outdated?: boolean; onOpen?: () => void }) {
  return (
    <Item title={title} onOpen={onOpen ?? (() => {})}>
      <Meta>
        <Scope>{scope}</Scope>
        <Badge>{v}</Badge>
        <span>approved by {by}</span>
        <Dot />
        <span>acknowledged by {ack} live sessions</span>
        {outdated && <><span className="text-state-needs-you">3 outdated</span><Link>Show</Link></>}
      </Meta>
      <Actions>
        <Button size="sm" variant="secondary" onClick={onOpen}>Edit</Button>
        <Button size="sm" variant="ghost">Withdraw</Button>
      </Actions>
    </Item>
  )
}

function Rules({ open }: { open: () => void }) {
  return (
    <>
      {hold}
      <Pills value="All" items={[['All', '17'], ['Active', '14'], ['Proposed', '2'], ['Directives', '1']]} extra={<Button size="sm">New rule</Button>} />
      <Item title={<>Run <Code>go test -race</Code> on the packages you touched before marking a pull request ready</>}>
        <Meta>
          <Badge tone="needs-you">Proposed</Badge>
          <Scope>repo acme/api</Scope>
          <span>proposed by session run-docs-sweep (agent, claude-opus), 4 Dec</span>
        </Meta>
        <Actions>
          <Button size="sm" variant="confirm">Approve</Button>
          <Button size="sm" variant="secondary">Reject</Button>
          <Button size="sm" variant="ghost">Edit</Button>
        </Actions>
      </Item>
      <RuleRow title="Scheduler changes need a test that restarts the server" scope="path internal/scheduler/**" v="v3" by="Dana, 2 Dec" ack="20 of 23" outdated onOpen={open} />
      <RuleRow title={<>Run <Code>make lint</Code> before every commit</>} scope="workspace api" v="v1" by="Dana, 28 Nov" ack="23 of 23" onOpen={open} />
      <RuleRow title="Commit messages follow Conventional Commits" scope="repo acme/api" v="v2" by="Dana, 30 Nov" ack="23 of 23" onOpen={open} />
      <RuleRow title="Never edit a migration that main already has" scope="path migrations/**" v="v1" by="Dana, 26 Nov" ack="20 of 23" outdated onOpen={open} />
      <div className="flex items-center justify-between px-4 py-2"><span className="text-ui-sm text-muted">Showing 5 of 17</span><Button size="sm" variant="secondary">Show all 17</Button></div>
    </>
  )
}

function RuleDetail() {
  const mobile = useIsMobile()
  return (
    <Dialog open>
      <DialogContent variant={mobile ? 'bottom' : 'side'} aria-describedby={undefined} style={mobile ? undefined : { width: 460 }}>
        <div className={cn('flex min-h-0 flex-col gap-3', mobile ? '' : 'overflow-y-auto p-4')}>
          <DialogTitle>Scheduler changes need a test that restarts the server</DialogTitle>
          <Meta>
            <Scope>path internal/scheduler/**</Scope>
            <Badge>v3</Badge>
            <span>approved by Dana, 2 Dec</span>
            <span>acknowledged by 20 of 23 live sessions</span>
          </Meta>
          <section className="flex flex-col gap-1">
            <SectionLabel as="h3">Rule text (what sessions get)</SectionLabel>
            <p className="text-ui">A change under <Code>internal/scheduler/**</Code> is not done until a test restarts the server and shows the session is still reattached. Say which test in the pull request.</p>
          </section>
          <section className="flex flex-col gap-1">
            <SectionLabel as="h3">Dana's words</SectionLabel>
            <blockquote className="border-l-2 border-seam pl-3 text-ui text-muted">"Any scheduler change has to be proven with a restart test. I have been burned by reattach twice."</blockquote>
          </section>
          <section className="flex flex-col gap-1">
            <SectionLabel as="h3">Reason</SectionLabel>
            <p className="text-ui">Reattach bugs only show after a server restart.</p>
          </section>
          <section className="flex flex-col gap-1">
            <SectionLabel as="h3">Versions</SectionLabel>
            <ul className="flex flex-col gap-0.5 text-ui-sm">
              <li><span className="font-medium">v1</span> <span className="text-muted">26 Nov</span> · scheduler changes need a test</li>
              <li><span className="font-medium">v2</span> <span className="text-muted">29 Nov</span> · the test must restart the server</li>
              <li><span className="font-medium">v3</span> <span className="text-muted">2 Dec</span> · limited to <Code>internal/scheduler/**</Code>, was the whole repo</li>
            </ul>
            <p className="mt-1 text-ui-sm text-muted">Change from v2 to v3</p>
            <CodeBlock>{'- scope: repo acme/api\n+ scope: path internal/scheduler/**'}</CodeBlock>
          </section>
          <Callout tone="needs-you" title="Sessions still on rule v2 (rule set v12)" actions={<Button size="sm" variant="secondary">Send update again</Button>}>
            <span className="flex flex-wrap items-center gap-x-3"><Link>run-docs-sweep</Link><Link>run-api-lint</Link><Link>run-migrate-check</Link></span>
          </Callout>
          <div className="flex gap-2">
            <Button size="sm" variant="secondary">Edit</Button>
            <Button size="sm" variant="ghost">Withdraw</Button>
          </div>
        </div>
      </DialogContent>
    </Dialog>
  )
}

function Pref({ words, where, scope, uses, chip, listed, switchOn, note, buttons, stopped }: { words: string; where: ReactNode; scope?: string; uses: string; chip: ReactNode; listed?: string; switchOn?: boolean; note?: string; buttons: ReactNode; stopped?: boolean }) {
  return (
    <Item title={<span>"{words}"</span>} dim={stopped}>
      <div className="flex min-w-0 flex-col gap-1.5 sm:flex-row sm:flex-wrap sm:items-center sm:gap-x-3">
      <Meta>
        {chip}
        <span>{where}</span>
        <Dot />
        <span className="max-sm:basis-full">{scope ?? 'this workspace'}</span>
      </Meta>
      <Meta>{uses}{note && <span> · {note}</span>}</Meta>
      </div>
      {listed && (
        <div className="flex flex-wrap items-center gap-2 text-ui-sm text-state-needs-you">
          <span>Listed because: {listed}</span>
          <Button size="sm" variant="secondary">Keep</Button>
          <Button size="sm" variant="secondary">Remove</Button>
          <span className="text-muted">Remove stops applying it</span>
        </div>
      )}
      <Actions>
        {buttons}
        {switchOn !== undefined && (
          <label className="ml-auto flex items-center gap-2 text-ui-sm text-muted">
            Use in my sessions <Switch defaultChecked={switchOn} aria-label={`Use in my sessions: ${words}`} />
          </label>
        )}
      </Actions>
    </Item>
  )
}

const std = <><Button size="sm" variant="secondary">Edit</Button><Button size="sm" variant="secondary">Stop applying this</Button><Button size="sm" variant="ghost">Forget</Button></>
const session = <><Button size="sm" variant="secondary">Make standing</Button><Button size="sm" variant="secondary">Stop applying this</Button><Button size="sm" variant="secondary">Edit</Button><Button size="sm" variant="ghost">Forget</Button></>

function Preferences() {
  return (
    <>
      <Note>Your list is private. A preference delivered to a session is visible to anyone who can open that session. <span className="text-text">Stop applying this</span> stops it everywhere, the Assistant included; <span className="text-text">Use in my sessions</span> only decides whether a standing preference may reach your sessions.</Note>
      <div className="border-b border-seam px-4 py-3">
        <Callout
          tone="review"
          title="Suggested: remember “use bun, not npm”?"
          actions={<><Button size="sm" variant="secondary">Remember</Button><Button size="sm" variant="ghost">Not now</Button><span className="text-ui-sm text-muted">asks again in 30 days</span></>}
        >
          You said it in 3 sessions:
          <ul className="mt-0.5 text-ui-sm text-muted">
            
            <li>"use bun, not npm" · run-lint-sweep, 20 Nov</li>
            <li>"use bun, not npm" · run-docs-links, 1 Dec</li>
            <li>"use bun, not npm" · run-fix-reattach, 3 Dec</li>
          </ul>
        </Callout>
      </div>
      <Pref words="Keep pull requests under 400 lines" where="said in run-fix-reattach, 28 Nov · made standing by you, 28 Nov" uses="applied 14 times, last 4 Dec · overruled 1" chip={<Badge tone="done">Standing</Badge>} switchOn buttons={std} />
      <Pref words="Do not touch generated files" where="said to the Assistant, 1 Dec" uses="applied 0 times · overruled 0" note="from the Assistant; not in your sessions until you turn it on" chip={<Badge tone="done">Standing</Badge>} switchOn={false} buttons={std} />
      <Pref words="Squash fixup commits before pushing" where="said in run-docs-links, 12 Nov" uses="applied 5 times, last 3 Dec in run-docs-links · overruled 2" listed="overruled twice since it was made standing" chip={<Badge tone="needs-you">On your Keep or Remove list</Badge>} switchOn buttons={<><Button size="sm" variant="secondary">Edit</Button><Button size="sm" variant="ghost">Forget</Button></>} />
      <Pref words="Rebase on main before opening a pull request" where="said in run-lint-sweep, 9 Nov" uses="stopped by you, 2 Dec · applied 9 times · overruled 0" chip={<Badge tone="closed">Stopped</Badge>} switchOn stopped buttons={<><Button size="sm" variant="secondary">Edit</Button><Button size="sm" variant="secondary">Turn back on</Button><Button size="sm" variant="ghost">Forget</Button></>} />
      <Pref words="Use the staging database" where="said by Dana in run-fix-reattach, 4 Dec" scope="run-fix-reattach only" uses="applied 2 times" chip={<Badge tone="neutral">This session only</Badge>} buttons={session} />
      <Pref words="Run the integration suite with -count=1" where="speaker unknown (recorded by the agent) in run-fix-reattach, 4 Dec" scope="run-fix-reattach only" uses="applied 1 time" note="Make standing makes you its speaker" chip={<Badge tone="neutral">This session only</Badge>} buttons={session} />
    </>
  )
}

type TrustKind = 'agent' | 'validated' | 'validatedPr' | 'alex' | 'suspended'
function Trust({ kind }: { kind: TrustKind }) {
  if (kind === 'agent') return <Badge tone="neutral">Unverified agent note</Badge>
  if (kind === 'validated') return <Badge tone="done">Validated: PR #312 merged, check unit-tests passed</Badge>
  if (kind === 'validatedPr') return <Badge tone="done">Validated: PR #1204 merged, check unit-tests passed</Badge>
  if (kind === 'alex') return <Badge tone="review">Confirmed by Alex</Badge>
  return <Badge tone="failed">Suspended: cited file deleted</Badge>
}

function Cite({ file, sha, state, kind }: { file: string; sha: string; state: string; kind?: 'changed' | 'deleted' }) {
  return (
    <Meta className={cn(kind === 'changed' && 'text-state-needs-you', kind === 'deleted' && 'text-state-failed')}>
      <span className="min-w-0 break-words">cites <Code>{file}</Code> @ <Code>{sha}</Code> — {kind === 'changed' ? <Link>{state}</Link> : state}</span>
    </Meta>
  )
}

const KnowledgeNote = 'Stale: cited code changed since the note was written. Suspended: cited file deleted.'
const stateFilters: [string, string][] = [['All', '9'], ['Unverified', '5'], ['Validated', '2'], ['Confirmed', '2'], ['Stale', '4'], ['Suspended', '0']]

function Knowledge() {
  return (
    <>
      <Pills value="All" items={stateFilters} />
      <Note>Agent notes reach other sessions as a title and id only until a merged pull request and a required check, or a person, validate them. {KnowledgeNote}</Note>
      <Item title="Reattach has to finish before the lease sweeper starts">
        <Meta><Trust kind="agent" /><span>expires in 12 days unless used</span><span>· recorded signal: PR #1198 merged; no required check yet</span></Meta>
        <Cite file="internal/scheduler/reattach.go" sha="3f30337" state="file changed since" kind="changed" />
        <Meta><Code>kn-7vdys4dfm4</Code> · session run-fix-reattach · claude-opus</Meta>
        <Actions><Button size="sm" variant="secondary">Show change</Button><Button size="sm" variant="secondary">Confirm</Button><Button size="sm" variant="ghost">Invalidate</Button></Actions>
      </Item>
      <Item title={<><Code>TestReattachAfterRestart</Code> only catches the double claim with <Code>-race</Code></>}>
        <Meta><Trust kind="validated" /></Meta>
        <Cite file="internal/scheduler/reattach_test.go" sha="9ab41c2" state="unchanged" />
        <Meta><Code>kn-2m9q4x7c1b</Code> · session run-api-lint · claude-sonnet</Meta>
        <Actions><Button size="sm" variant="secondary">Confirm</Button><Button size="sm" variant="ghost">Invalidate</Button></Actions>
      </Item>
      <Item title="A sandbox is named after its run id; never reuse the name after a failed launch">
        <Meta><Trust kind="alex" /></Meta>
        <Cite file="internal/runtime/names.go" sha="51c0de7" state="unchanged" />
        <Meta><Code>kn-8d1w5k3t6r</Code> · session run-docs-sweep · claude-opus</Meta>
        <Actions><Button size="sm" variant="ghost">Invalidate</Button></Actions>
      </Item>
    </>
  )
}

function Lessons() {
  return (
    <>
      <Pills value="All" items={[['All', '4'], ['Unverified', '2'], ['Validated', '1'], ['Confirmed', '0'], ['Stale', '1'], ['Suspended', '1']]} />
      <Note>{KnowledgeNote}</Note>
      <Item title="Waking a session twice in a row delivered the same notice twice">
        <Meta className="text-text">Next time: check that the earlier notice was acknowledged before sending another.</Meta>
        <Meta><Trust kind="agent" /><span>expires in 27 days unless used</span></Meta>
        <Cite file="internal/scheduler/wake.go" sha="3f30337" state="file changed since" kind="changed" />
        <Meta><Code>kn-4t6z8e2h9y</Code> · session run-fix-reattach · claude-opus</Meta>
        <Actions><Button size="sm" variant="secondary">Show change</Button><Button size="sm" variant="secondary">Confirm</Button><Button size="sm" variant="ghost">Invalidate</Button></Actions>
      </Item>
      <Item title="A rebase left two migrations with the same number">
        <Meta className="text-text">Next time: compare migration numbers with main right before merging.</Meta>
        <Meta><Trust kind="validatedPr" /></Meta>
        <Meta><span>cites PR #1204, merged into main — unchanged</span></Meta>
        <Meta><Code>kn-6c3v1n8s5a</Code> · session run-api-lint · claude-sonnet</Meta>
        <Actions><Button size="sm" variant="secondary">Confirm</Button><Button size="sm" variant="ghost">Invalidate</Button></Actions>
      </Item>
      <Item title="The retry helper hid a failed push" dim>
        <Meta className="text-text">Next time: read the push output instead of the helper's exit code.</Meta>
        <Meta><Trust kind="suspended" /></Meta>
        <Cite file="internal/gitutil/retry.go" sha="0be4a1f" state="file deleted" kind="deleted" />
        <Meta><Code>kn-1p7f9b4d2k</Code> · session run-docs-sweep · claude-opus</Meta>
        <Actions><Button size="sm" variant="secondary">Edit citation</Button><Button size="sm" variant="ghost">Invalidate</Button></Actions>
      </Item>
    </>
  )
}

const decisionRoles = 'Only the decider or an admin of its scope can withdraw a decision; anyone else can stop it in their own sessions.'

function DecisionsOther() {
  return (
    <>
      <Pills value="All" items={[['All', '7'], ['Current', '4'], ['Recorded', '1'], ['Expired', '1'], ['Superseded', '1']]} />
      <Note>{decisionRoles}</Note>
      <Item title="May a session mark a draft pull request ready after two clean review rounds?">
        <p className="text-ui">Yes.</p>
        <Meta><Badge tone="working">Assistant</Badge><span>decided for Dana under grant <Link>review gates</Link>, 1 Dec</span><Dot /><Scope>repo acme/api</Scope><Dot /><span>no expiry</span></Meta>
        <Actions><Button size="sm" variant="secondary">Stop in my sessions</Button><span className="text-ui-sm text-muted">stops it only in sessions you own; Dana or an admin of repo acme/api can withdraw it for everyone</span></Actions>
      </Item>
      <Item title="May a lead run a fourth review round?" dim>
        <p className="text-ui">Yes, without asking, when the change is scoped to one security fix.</p>
        <Meta><span>decided by Dana, 3 Dec</span><Dot /><Scope>workspace api</Scope><Dot /><span>expires 31 Dec</span></Meta>
        <Meta className="text-state-needs-you"><span>stopped in your sessions, 4 Dec</span></Meta>
        <Actions><Button size="sm" variant="secondary">Undo</Button></Actions>
      </Item>
      <Item title="Which branch do hotfixes start from?" dim>
        <p className="text-ui text-muted">release/1.4</p>
        <Meta><Badge tone="closed">Superseded</Badge><span>decided by Dana, 20 Nov · replaced 1 Dec by <Link>release/1.5</Link> (Dana)</span></Meta>
        <Actions><Button variant="link" size="sm" className="text-ui-sm" hint="kn-5hb2d8m4ve → kn-9wk3t7c2pa">Show chain</Button></Actions>
      </Item>
      <div className="flex items-center justify-between px-4 py-2"><span className="text-ui-sm text-muted">Showing 3 of 7</span><Button size="sm" variant="secondary">Show all 7</Button></div>
    </>
  )
}

function Decisions() {
  return (
    <>
      <Pills value="All" items={[['All', '7'], ['Current', '4'], ['Recorded', '1'], ['Expired', '1'], ['Superseded', '1']]} />
      <Note>{decisionRoles}</Note>
      <Item title="May a lead run a fourth review round?">
        <p className="text-ui">Yes, without asking, when the change is scoped to one security fix.</p>
        <Meta><span>decided by Dana, 3 Dec</span><Dot /><Scope>workspace api</Scope><Dot /><span>expires 31 Dec</span></Meta>
        <Meta><span>stopped in their own sessions by Sam, 4 Dec</span></Meta>
        <Actions><Button size="sm" variant="secondary">Supersede</Button><Button size="sm" variant="ghost">Withdraw</Button></Actions>
      </Item>
      <Item title="May a session mark a draft pull request ready after two clean review rounds?">
        <p className="text-ui">Yes.</p>
        <Meta><Badge tone="working">Assistant</Badge><span>decided for Dana under grant <Link>review gates</Link>, 1 Dec</span><Dot /><Scope>repo acme/api</Scope><Dot /><span>no expiry</span></Meta>
        <Actions><Button size="sm" variant="secondary">Supersede</Button><Button size="sm" variant="ghost">Withdraw</Button></Actions>
      </Item>
      <Item title="May acme/api#1210 merge with one approval?">
        <p className="text-ui">Yes.</p>
        <Meta><Badge tone="needs-you">Expired</Badge><span>decided by Dana, 4 Dec</span><Dot /><Scope>repo acme/api</Scope><Dot /><span>subject <Code>acme/api#1210@3f30337</Code></span></Meta>
        <Meta className="text-state-needs-you"><span>head changed from <Code>3f30337</Code> to <Code>8c21d0e</Code>; no longer applied</span></Meta>
        <Actions><Button size="sm" variant="secondary">Approve the new head</Button><Button size="sm" variant="ghost">Withdraw</Button></Actions>
      </Item>
      <Item title="Which test runner does the api repo use?">
        <p className="text-ui">go test, with -race on CI.</p>
        <Meta><Badge tone="neutral">Recorded, not approved</Badge><span>recorded by session run-api-lint (agent, claude-sonnet), 2 Dec</span><Dot /><Scope>repo acme/api</Scope></Meta>
        <p className="text-ui-sm text-muted">Reference data only: sessions see it as unverified until a person approves it.</p>
        <Actions><Button size="sm" variant="confirm">Approve</Button><Button size="sm" variant="secondary">Edit</Button><Button size="sm" variant="ghost">Reject</Button></Actions>
      </Item>
      <Item title="Which branch do hotfixes start from?" dim>
        <p className="text-ui text-muted">release/1.4</p>
        <Meta><Badge tone="closed">Superseded</Badge><span>decided by Dana, 20 Nov · replaced 1 Dec by <Link>release/1.5</Link> (Dana)</span></Meta>
        <Actions><Button variant="link" size="sm" className="text-ui-sm" hint="kn-5hb2d8m4ve → kn-9wk3t7c2pa">Show chain</Button></Actions>
      </Item>
      <div className="flex items-center justify-between px-4 py-2"><span className="text-ui-sm text-muted">Showing 5 of 7</span><Button size="sm" variant="secondary">Show all 7</Button></div>
    </>
  )
}

function Proposal({ type, tone, title, scope, text, reason, from }: { type: string; tone: 'needs-you' | 'review' | 'working'; title: ReactNode; scope: string; text?: ReactNode; reason: string; from: string }) {
  return (
    <Item title={title} onOpen={() => {}}>
      <Meta><Badge tone={tone}>{type}</Badge><Scope>{scope}</Scope><span>{from}</span></Meta>
      {text && <p className="line-clamp-2 text-ui-sm text-text">{text}</p>}
      <p className="text-ui-sm text-muted">Reason: {reason}</p>
      <Actions>
        <Button size="sm" variant="confirm">Approve</Button>
        <Button size="sm" variant="secondary">Reject</Button>
        <Button size="sm" variant="ghost">Edit</Button>
      </Actions>
    </Item>
  )
}

function Listed({ type, words, why, last, by, keep, remove, effect }: { type: string; words: string; why: string; last: string; by?: ReactNode; keep: string; remove: string; effect?: string }) {
  return (
    <Item title={type === 'Preference' ? `"${words}"` : words}>
      <Meta><Badge tone="needs-you">Keep or Remove</Badge><Badge>{type}</Badge>{by}<span>{last}</span></Meta>
      <p className="text-ui-sm text-state-needs-you">Listed because: {why}</p>
      <Actions>
        <Button size="sm" variant="secondary">{keep}</Button>
        <Button size="sm" variant="secondary">{remove}</Button>
        {effect && <span className="text-ui-sm text-muted">{effect}</span>}
      </Actions>
    </Item>
  )
}

function ReviewOther() {
  return (
    <>
      <Pills value="Keep or Remove" items={[['All', '7'], ['Keep or Remove', '2'], ['Rules', '2'], ['Decisions', '2'], ['Promotions', '1']]} />
      <Listed type="Preference" words="Prefer table-driven tests" why="not used or confirmed in 30 days" last="last applied in run-ci-flake, 1 Nov" keep="Keep" remove="Remove" effect="Remove stops applying it" />
      <Listed type="Decision" words="May a session mark a draft pull request ready after two clean review rounds? Yes." why="you overruled its answer twice" by={<><span>decided by the Assistant for Dana</span><Scope>repo acme/api</Scope></>} last="last applied in run-vet-pass, 3 Dec" keep="Keep" remove="Stop in my sessions" effect="stops it only in sessions you own" />
    </>
  )
}

function Review() {
  return (
    <>
      <Pills value="All" items={[['All', '7'], ['Keep or Remove', '2'], ['Rules', '2'], ['Decisions', '2'], ['Promotions', '1']]} />
      <Listed type="Preference" words="Squash fixup commits before pushing" why="overruled twice since it was made standing" last="last applied in run-docs-links, 3 Dec" keep="Keep" remove="Remove" effect="Remove stops applying it" />
      <Listed type="Decision" words="May a session rerun a failed CI job once without asking? Yes." why="not used or confirmed in 30 days" by={<><span>decided by Dana</span><Scope>repo acme/api</Scope></>} last="last applied in run-ci-flake, 2 Nov" keep="Renew" remove="Withdraw" effect="Withdraw ends it for everyone" />
      <Proposal type="Rule" tone="needs-you" scope="repo acme/api" title={<>Run <Code>go test -race</Code> on touched packages before marking a pull request ready</>} text="Before marking a pull request ready, run go test -race on every package the diff touches and paste the result in the pull request." reason="two flaky data races reached main last week" from="proposed by session run-docs-sweep (agent, claude-opus), 4 Dec" />
      <Proposal type="Rule" tone="needs-you" scope="workspace api" title="Pin base images by digest in every Dockerfile" text="A Dockerfile in this workspace names its base image by digest, not by tag." reason="a tag moved and broke a build" from="proposed by session run-api-lint (agent, claude-sonnet), 3 Dec" />
      <Proposal type="Decision" tone="review" scope="repo acme/api" title="Which merge style do release branches use?" text="Squash." reason="Alex answered this in run-docs-sweep and said it applies to every release branch" from="candidate from Alex's answer, 3 Dec" />
      <Proposal type="Decision" tone="review" scope="workspace api" title="Do two clean review rounds suffice for a docs-only change?" text="Yes." reason="Dana answered this in run-fix-reattach" from="candidate from Dana's answer, 2 Dec" />
      <Proposal type="Promotion" tone="working" scope="path internal/scheduler/**" title={<>Make a rule: run reattach tests with <Code>-race</Code></>} text={<>Run <Code>TestReattachAfterRestart</Code> with <Code>-race</Code> when a change touches reattach.</>} reason="PR #312 merged and required check unit-tests passed" from="from note kn-2m9q4x7c1b, asked by session run-api-lint" />
    </>
  )
}

const sessionRows = [
  ['run-docs-sweep', 'Alex', 'claude · opus', 'v12', '13:41', 0, 1],
  ['run-api-lint', 'Sam', 'claude · sonnet', 'v12', '13:20', 0, 1],
  ['run-migrate-check', 'Alex', 'codex', 'v12', '12:58', 1, 0],
  ['run-fix-reattach', 'Dana', 'claude · opus', 'v13', '14:02', 1, 0],
  ['run-ci-flake', 'Sam', 'opencode', 'v13', '14:02', 1, 0],
  ['run-docs-links', 'Dana', 'claude · sonnet', 'v13', '14:02', 0, 0],
  ['run-lint-sweep', 'Dana', 'claude · sonnet', 'v13', '14:02', 0, 0],
  ['run-vet-pass', 'Sam', 'claude · opus', 'v13', '14:01', 0, 0],
] as const

const cols = 'md:grid md:grid-cols-[minmax(0,1.5fr)_4rem_minmax(0,1.1fr)_6.5rem_5.5rem_5rem_5rem_6rem] md:items-center md:gap-3'

function Sessions() {
  return (
    <>
      <div className="flex flex-wrap items-center justify-between gap-2 border-b border-seam px-4 py-3">
        <p className="text-ui-sm text-muted">23 live sessions · 3 outdated · current rule set v13</p>
        <Button size="sm">Send update to outdated sessions</Button>
      </div>
      <div className="flex flex-wrap items-center gap-2 border-b border-seam px-4 py-2">
        <label className="flex items-center gap-2 text-ui-sm text-muted">Mine <Switch aria-label="Mine" defaultChecked /></label>
        <Select value="all" onValueChange={() => {}}><SelectTrigger aria-label="Owner" className="w-32"><SelectValue /></SelectTrigger><SelectContent><SelectItem value="all">All owners</SelectItem></SelectContent></Select>
        <Select value="all" onValueChange={() => {}}><SelectTrigger aria-label="Agent" className="w-32"><SelectValue /></SelectTrigger><SelectContent><SelectItem value="all">All agents</SelectItem></SelectContent></Select>
      </div>
      <p className="border-b border-seam px-4 py-2 text-ui-sm text-muted">
        {ruleSetNote} Most overridden: rule "Run make lint before every commit" (3 sessions).
      </p>
      <div className={cn('hidden border-b border-seam px-4 py-2 text-ui-sm text-muted', cols)}>
        <span>Session</span><span>Owner</span><span>Agent</span><span>Rule set</span><span>Last acknowledged</span><span>Overrides</span><span>Proposals</span><span />
      </div>
      {sessionRows.filter((r) => r[1] === 'Dana').map(([id, owner, agent, v, ack, ov, pr]) => {
        const old = v === 'v12'
        const badge = old ? <Badge tone="needs-you">{v} outdated</Badge> : <Badge tone="done">{v} current</Badge>
        return (
          <article key={id} className={cn('border-b border-seam px-4 py-2.5 text-ui', cols)}>
            <div className="flex items-center justify-between gap-2 md:contents">
              <Button variant="link" size="sm" className="min-w-0 justify-start truncate text-ui font-medium text-text">{id}</Button>
              <span className="md:hidden">{badge}</span>
            </div>
            <span className="text-muted max-md:hidden">{owner}</span>
            <span className="text-muted max-md:hidden">{agent}</span>
            <span className="max-md:hidden">{badge}</span>
            <span className="text-muted tabular-nums max-md:hidden">{ack}</span>
            <span className="max-md:hidden">{ov > 0 ? <Link>{ov}</Link> : <span className="text-muted">0</span>}</span>
            <span className="text-muted tabular-nums max-md:hidden">{pr}</span>
            <p className="mt-0.5 text-ui-sm text-muted md:hidden">{owner} · {agent} · last acknowledged {ack} · {plural(ov, 'override', 'overrides')} · {plural(pr, 'proposal', 'proposals')}</p>
            <span className="flex max-md:mt-1">{old && <Button size="sm" variant="secondary">Send update</Button>}</span>
          </article>
        )
      })}
      <div className="flex items-center justify-between px-4 py-2">
        <span className="text-ui-sm text-muted">Mine is on: showing your 3 of 23 live sessions. None of yours is outdated; the 3 outdated sessions belong to Alex and Sam.</span>
        <Button size="sm" variant="secondary">Show all 23 (turns Mine off)</Button>
      </div>
    </>
  )
}

function Context({ outdated, other }: { outdated?: boolean; other?: boolean }) {
  const line = (title: ReactNode, why: ReactNode, source: string, controls?: ReactNode, lift?: boolean, grid?: boolean) => (
    <li className="flex min-w-0 flex-col gap-0.5 py-1.5">
      <span className="min-w-0 break-words text-ui">{title}</span>
      <span className="flex min-w-0 flex-wrap items-center gap-x-1.5 gap-y-1 text-ui-sm text-muted">
        <Badge>{source}</Badge>
        <span>why: {why}</span>
        {lift && <Button size="sm" variant="secondary" className="ml-auto">Lift hold</Button>}
      </span>
      {controls && <CardControls className={cn('flex-wrap items-center gap-2', grid && 'max-sm:grid max-sm:grid-cols-2')}>{controls}</CardControls>}
    </li>
  )
  const stop = <Button size="sm" variant="secondary">Stop applying this</Button>
  const pref = <>{stop}<Button size="sm" variant="secondary">Change</Button><Button size="sm" variant="ghost">Forget</Button></>
  const sessionPref = <><Button size="sm" variant="secondary">Make standing</Button>{pref}</>
  const decision = <>{stop}<span className="text-ui-sm text-muted">withdraws it for everyone</span></>
  const listed = <span className="text-state-needs-you">on your Keep or Remove list: overruled twice</span>
  const group = (name: string, n: number, children: ReactNode) => (
    <div className="flex flex-col">
      <SectionLabel as="h3" className="flex items-center gap-1.5">{name} <span className="text-text tabular-nums">{n}</span></SectionLabel>
      <ul className="flex flex-col divide-y divide-seam">{children}</ul>
    </div>
  )
  const rule = (t: ReactNode) => <Button variant="link" size="sm" className="h-auto whitespace-normal text-left text-ui text-text">{t}</Button>
  if (other) {
    return (
      <>
        <p className="text-ui">Rule set v13 · delivered at launch, updated 14:02, acknowledged 14:01 <Badge tone="done" className="ml-1">current</Badge></p>
        <p className="text-ui-sm text-muted">{ruleSetNote}</p>
        {group('Directives', 1, line(<>HOLD merges to main <span className="text-muted">· expires in 5h</span></>, 'workspace api', 'Directive, Dana', false, true))}
        {group('Rules', 3, <>
          {line(rule('Scheduler changes need a test that restarts the server'), 'path internal/scheduler/** matched a changed file', 'Rule v3 · Dana')}
          {line(rule(<>Run <Code>make lint</Code> before every commit</>), 'always on for workspace api', 'Rule v1 · Dana')}
          {line(rule('Commit messages follow Conventional Commits'), 'always on for repo acme/api', 'Rule v2 · Dana')}
        </>)}
        {group('Decisions', 1, line(
          'A draft pull request may be marked ready after two clean review rounds',
          'always on for repo acme/api',
          'Decision · Assistant for Dana',
          <><Button size="sm" variant="secondary">Stop in my sessions</Button><span className="text-ui-sm text-muted">stops it only in sessions you own; Dana or an admin of repo acme/api can withdraw it for everyone</span></>,
        ))}
        {group('Preferences', 1, line('Prefer table-driven tests', 'always on for this workspace', 'standing, Sam', pref))}      </>
    )
  }
  return (
    <>
      {outdated ? (
        <Callout tone="needs-you" title="Rule set v12 · v13 sent 14:02, not acknowledged" actions={<Button size="sm" variant="secondary">Send update again</Button>}>
          This session acknowledged v12 at 13:41. It still works from the rules below; changes in v13 are marked. {ruleSetNote}
        </Callout>
      ) : (
        <p className="text-ui">Rule set v13 · delivered at launch, updated 14:02, acknowledged 14:02 <Badge tone="done" className="ml-1">current</Badge></p>
      )}
      {!outdated && <p className="text-ui-sm text-muted">{ruleSetNote}</p>}
      {!outdated && <Callout
        tone="review"
        title="The agent followed your instruction over 'Keep pull requests under 400 lines'."
        actions={<><Button size="sm" variant="secondary">Just this time</Button><Button size="sm" variant="secondary">Update preference</Button><Button size="sm" variant="ghost">Forget it</Button></>}
      >
        You asked for the whole migration in one pull request.
      </Callout>}
      {group('Directives', 1, line(<>HOLD merges to main <span className="text-muted">· expires in 5h</span></>, outdated ? 'new in v13, not yet acknowledged' : 'workspace api', 'Directive, Dana', false, true))}
      {group('Rules', outdated ? 4 : 3, outdated ? <>
        {line(rule('Scheduler changes need a test that restarts the server'), 'always on for repo acme/api; v3 waiting: scope narrowed to internal/scheduler/**', 'Rule v2 · Dana')}
        {line(rule(<>Run <Code>make lint</Code> before every commit</>), 'always on for workspace api', 'Rule v1 · Dana')}
        {line(rule('Commit messages follow Conventional Commits'), 'always on for repo acme/api', 'Rule v2 · Dana')}
        {line(rule('Never edit a migration that main already has'), 'new in v13, not yet acknowledged', 'Rule v1 · Dana')}
      </> : <>
        {line(rule('Scheduler changes need a test that restarts the server'), 'path internal/scheduler/** matched a changed file', 'Rule v3 · Dana')}
        {line(rule(<>Run <Code>make lint</Code> before every commit</>), 'always on for workspace api', 'Rule v1 · Dana')}
        {line(rule('Commit messages follow Conventional Commits'), 'always on for repo acme/api', 'Rule v2 · Dana')}
      </>)}
      {group('Decisions', 2, <>
        {line('A lead may run a fourth review round when the change is one security fix', `the task mentions a review round`, 'Decision · you', decision)}
        {line('A draft pull request may be marked ready after two clean review rounds', `always on for repo acme/api`, 'Decision · Assistant for you', decision)}
      </>)}
      {group('Preferences', outdated ? 2 : 5, outdated ? <>
        {line(<>Open one pull request per package <span className="text-muted">· changed since this was applied</span></>, 'always on for this workspace', 'standing, Alex')}
        {line(<>Use <Code>bun</Code>, not <Code>npm</Code></>, 'Alex said it in this session', 'this session, said by Alex')}
      </> : <>
        {line('Keep pull requests under 400 lines', 'always on for this workspace', 'standing, Dana', pref)}
        {line('Squash fixup commits before pushing', <>always on for this workspace; {listed}</>, 'standing, Dana', pref)}
        {line(<>Use <Code>bun</Code>, not <Code>npm</Code></>, 'Dana said it in this session', 'this session, said by Dana', sessionPref, false, true)}
        {line('Use the staging database', 'Dana said it in this session', 'this session, said by Dana', sessionPref, false, true)}
        {line(<>Run the integration suite with <Code>-count=1</Code></>, 'recorded by the agent from terminal input', 'this session, speaker unknown', sessionPref, false, true)}
      </>)}
      <p className="text-ui-sm text-muted">Held back 1: "The retry helper hid a failed push" (cited file deleted).</p>
      {!outdated && <p className="text-ui-sm text-muted">Changed files not fully known; path rules may arrive late.</p>}
    </>
  )
}

function Facts({ outdated, other }: { outdated?: boolean; other?: boolean }) {
  const row = (k: string, v: string) => (
    <div className="grid grid-cols-[6.5rem_minmax(0,1fr)] gap-2 py-0.5"><dt className="text-muted">{k}</dt><dd className="min-w-0 break-words">{v}</dd></div>
  )
  return (
    <dl className="flex flex-col text-ui">
      {row('Owner', other ? 'Sam' : outdated ? 'Alex' : 'Dana')}{row('Agent', 'claude · opus')}{row('Branch', `cloudfield/${other ? 'run-vet-pass' : outdated ? 'run-docs-sweep' : 'run-fix-reattach'}`)}
    </dl>
  )
}

function DetailsSection({ title, inset, children }: { title: string; inset: boolean; children: ReactNode }) {
  return (
    <section aria-label={title} className={cn('flex flex-col gap-2 border-b border-seam py-3 last:border-b-0', inset && 'px-4')}>
      <SectionLabel as="h2">{title}</SectionLabel>
      {children}
    </section>
  )
}

function RunBackdrop({ id }: { id: string }) {
  return (
    <div className="flex flex-col gap-2 p-4 text-ui">
      <p className="text-title">{id}</p>
      <Tabs value="Chat">
        <TabsList>
          {['Chat', 'Terminal', 'Changes', 'Files'].map((t) => <TabsTrigger key={t} value={t}>{t}</TabsTrigger>)}
        </TabsList>
      </Tabs>
    </div>
  )
}

function RunContext({ outdated, other }: { outdated?: boolean; other?: boolean }) {
  const mobile = useIsMobile()
  const id = other ? 'run-vet-pass' : outdated ? 'run-docs-sweep' : 'run-fix-reattach'
  const body = (inset: boolean) => (
    <>
      <DetailsSection title="Context" inset={inset}><Context outdated={outdated} other={other} /></DetailsSection>
      <DetailsSection title="Details" inset={inset}><Facts outdated={outdated} other={other} /></DetailsSection>
    </>
  )
  if (mobile) {
    return (
      <>
        <RunBackdrop id={id} />
        <Dialog open>
          <DialogContent variant="bottom" aria-describedby={undefined}>
            <div className="flex min-h-0 flex-col gap-1">
              <DialogTitle>Session details</DialogTitle>
              {body(false)}
            </div>
          </DialogContent>
        </Dialog>
      </>
    )
  }
  return (
    <div className="flex min-h-0 flex-1">
      <div className="min-w-0 flex-1"><RunBackdrop id={id} /></div>
      <aside aria-label="Session details" className="flex max-h-[calc(100dvh-45px)] w-[420px] shrink-0 flex-col overflow-y-auto border-l border-seam">
        <div className="px-4 pt-3 text-title">Session details</div>
        {body(true)}
      </aside>
    </div>
  )
}

const screens: Record<string, { tab: string; view: (open: () => void, go: () => void) => ReactNode }> = {
  '01': { tab: 'Overview', view: (_o, go) => <Overview go={go} /> },
  '02': { tab: 'Rules', view: (open) => <Rules open={open} /> },
  '03': { tab: 'Rules', view: (open) => <Rules open={open} /> },
  '04': { tab: 'Preferences', view: () => <Preferences /> },
  '05': { tab: 'Knowledge', view: () => <Knowledge /> },
  '06': { tab: 'Lessons', view: () => <Lessons /> },
  '07': { tab: 'Decisions', view: () => <Decisions /> },
  '07b': { tab: 'Decisions', view: () => <DecisionsOther /> },
  '08': { tab: 'Review', view: () => <Review /> },
  '08b': { tab: 'Review', view: () => <ReviewOther /> },
  '10': { tab: 'Sessions', view: () => <Sessions /> },
}

function KnowledgeMock() {
  const mobile = useIsMobile()
  const screen = new URLSearchParams(window.location.search).get('screen') ?? '01'
  const list = useRef<HTMLDivElement>(null)
  useEffect(() => {
    list.current?.querySelector('[data-state=active]')?.scrollIntoView({ inline: 'center', block: 'nearest' })
  }, [])
  const select = (
    <Select value="api" onValueChange={() => {}}>
      <SelectTrigger aria-label="Workspace" className="w-40 max-w-full"><SelectValue /></SelectTrigger>
      <SelectContent><SelectItem value="api">api</SelectItem></SelectContent>
    </Select>
  )
  if (screen === '09' || screen === '09b' || screen === '09d') {
    return <div className="flex min-h-0 flex-1 flex-col"><RunContext outdated={screen === '09b'} other={screen === '09d'} /></div>
  }
  const spec = screens[screen] ?? screens['01']
  return (
    <div className="flex min-h-0 flex-1 flex-col">
      <ViewHeader title="Knowledge" actions={mobile ? undefined : select} />
      <div className="min-h-0 flex-1 overflow-y-auto">
        <div className="mx-auto flex max-w-4xl flex-col sm:my-4 sm:rounded-panel sm:border sm:border-seam">
          {mobile && <div className="flex items-center justify-between border-b border-seam px-4 py-2"><span className="text-ui-sm text-muted">Workspace</span>{select}</div>}
          <Tabs value={spec.tab}>
            <div ref={list} className="flex border-b border-seam px-4">
              <FadeStrip>
                <TabsList className="w-max gap-4">
                  {tabs.map((t) => (
                    <TabsTrigger key={t} value={t}>
                      {t}{counts[t] && <span className="text-muted tabular-nums">{counts[t]}</span>}
                    </TabsTrigger>
                  ))}
                </TabsList>
              </FadeStrip>
            </div>
          </Tabs>
          {spec.view(() => {}, () => {})}
        </div>
      </div>
      {screen === '03' && <RuleDetail />}
    </div>
  )
}

registerRoute('knowledge-mock', KnowledgeMock)
registerRoute('session-mock', KnowledgeMock)
