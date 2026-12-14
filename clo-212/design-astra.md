# CLO-212 · Let the Assistant finish the work

Second design round · proposal for a hosted team · 2026-12-14

**Give it a job once. See how far it will go before it starts. Come back to the result, the proof and the few choices that belong to you.** Keep the board, sessions and Needs you independently useful throughout.

For example, a member delegates a fix for a search that forgets its filters. The work strip reads **Through merge · Ask about changes to the interface · Pause**. The Assistant starts a session, gets a failing test, finds the same bug affected saved searches and requests one more check. The fix restores existing behavior. Tests and review pass. It merges under the member's standing choice, verifies the result and closes cleanly. One entry in **Handled for you**, no interruption.

Now change one detail. Restoring a deleted filter would require choosing a new default for everyone. The strip becomes **Waiting for you · 2 checks still running**. Needs you shows two pictures of the proposed behavior. The person picks one or annotates the running page. Feedback asks the session for a revision. A confirmed choice returns to the work. No second approval for the same choice unless the effect changes.

**The key distinction is between delegating a job and granting power.** New members who choose the Assistant get the full workflow by default. They can accept the setup unchanged in one tap. Merging needs a separate yes and team permission. The Assistant owns the follow-through even when the last action belongs to a human.

| The member wants to know | Product answer |
|---|---|
| [What will interrupt me?](#1-end-to-end-is-the-starting-choice) | A new product choice, a lasting consequence, money, someone else's work or a blocker |
| [What do I choose up front?](#2-one-screen-before-the-first-job) | How far to go, whether to merge and whether to answer teammates |
| [Why did it do that?](#3-memory-a-person-can-inspect) | Open the exact decision, rule, evidence and date, then correct it |
| [What did it tell the team?](#4-a-teammate-can-get-an-answer-while-you-type) | Inspect background exchanges and preview the next answer |
| [Can I do this without chat?](#5-the-app-owns-every-screen) | Open the same decision and proof from Needs you |

[Release changes](#how-this-changes-the-six-releases) · [Decisions to make](#decisions-for-consolidation)

## Reading this design

- `M/` means repository root at main `9d08a81a1417e41d68fa33aea02f9774d2a7bd6c`.
- `D/` means the CLO-177 draft integration branch `cloudfield/clo-177-proof` at `67e9cf3ef3f4e55921bc9c180033785717e45642`. Draft behavior is identified separately.
- `P/` means `reports/clo-212-mobile-assistant` at `13a951ab751c569cef2434f6202e0ad89ad331a7`. This revises the proposal in `P/clo-212/02-assistant-overhaul.md:25-75`, keeping the person-only boundary at `P/clo-212/02-assistant-overhaul.md:93-112`. R1 stays with its own design.
- All screens, field names, limits and thresholds below are proposals unless attributed. Screen copy and examples are synthetic. Sizes are engineering weeks including focused tests, documentation and rollout controls, assuming the earlier plan's shared infrastructure. They size the changed work once, exclude R1 and the CLO-177 train, and express effort. Calendar time depends on staffing.

## 1. End to end is the starting choice

A workspace is a team's project area. A session is one coding agent's run. A wake is a short background turn triggered by a work event. A job is the outcome the person delegated, including the sessions, follow-ups and pull requests (PRs) needed to finish it. A grant is the member's versioned permission for the Assistant to act without another tap. A team can set a stricter suggested default and a mandatory ceiling. A suggestion never changes existing grants.

**Scope.** A request to do work in Assistant starts a job. A question about work only reads. For ambiguous intent offer **Start this job** beside the proposed outcome. In New session, show **Assistant will follow through** for a configured workspace, with **Run manually** beside it. Keep sessions started outside this choice manual unless the member explicitly attaches them. No adoption of the backlog. On a job, show the next step, actual stopping point and budget beside **Take over**. On the phone this is one expandable line above the session.

```text
member's outcome + workspace choice + optional job exception
         ↓
server records scope, finish test, allowed destinations and limits
         ↓
session event → refresh facts → already settled? → receipt
                        ↓
         next action + evidence + current permission
           ├─ covered → reserve → execute once → verify → next event
           ├─ choice  → Needs you → human answer → re-evaluate
           └─ stopped → reason + manual action, no background retry
```

**Build on one decision path.** The capability list and default ceiling are in `M/internal/store/delegate_grant.go:19-46`. The released pass is an option answer with ownership and adoption checks (`M/internal/grant/decide.go:125-134`, `M/internal/grant/decide.go:208-258`). Approval rules and auto-approval are also evaluated per call (`M/internal/assistant/confirm.go:43-54`). Extend that path. Keep P1's levels as tested capability sets, take merge out of the top preset, and show the effective verbs. Settings exposes **Ask before acting**, **Answer routine questions**, **Keep work moving**, **Finish the job** and **Custom**. Answer handles safe typed options and bounded one-time permissions. Keep moving adds session mail, steering, launch, retry and opening a PR. Finish includes clean close, following review through resolution and checking the final state.

### What earns an interruption

Evaluate every applicable row. The strictest outcome wins. The server classifies effects from the operation, targets, policy and evidence. The model, the session and the member can flag additional risk. None can downgrade a required check with a label.

| Situation | Continue without asking | Stop here |
|---|---|---|
| An ordinary implementation choice | Reproduce, investigate, test, make reversible changes on the job's branch, choose among known safe options, send a bounded nudge, retry one transient failure, open the intended PR and follow checks and reviews | Scope, recipient, account, effect or success test unclear. An arbitrary shell permission or an option with unknown consequences needs review |
| What people using the product will experience | Implement an already specified behavior or restore an agreed one. Prepare alternatives privately | Before choosing new wording, appearance, defaults, accessibility behavior, public API or data semantics. Show the difference, who sees it and a recommendation. Pictures, groups, revised and person-only questions stay with the person |
| Losing work, publishing or spending | Use the agreed project destination and included allowance. Close only after verifying the result and publication, with no uncommitted work, open needs or dependents left | Deletion, destructive migration, wider publication, new external destination, paid commitment, overage or unbounded cost. A release, tag, disclosure or repository settings change needs the person directly |
| Another member's work | Read mutually visible facts and continue independent work | Never steer, answer, close, merge, alter shared ownership or promise another member's time alone. Route to the current decision maker. A teammate taking control suspends the owner's Assistant on that work immediately |
| Work is stuck | Observe an active wait. For a missed wake send one non-interrupting mail. For a transient failure retry once within budget | Same failure twice, contradictory evidence, no safe next action, missing access, or 90 minutes without progress outside an explicit wait. Show last good step, attempts, actual error and cheapest next move. Suppress repeats until facts change |
| Authority itself | Narrow or stop at the person's request | Only the appropriate person can widen, resume, raise a budget or ceiling, adopt, grant access, handle credentials, change sign-in, host or server code. No approval on a model-authored substitute |

Make visibility concrete. Store the intended behavior, affected surfaces, allowed repos, outputs and acceptance evidence on the job. Compare changed paths, public schema and snapshot changes and session flags against the team's reviewed surface map. Hold publication for review if an affected surface is unknown or differs from the agreed behavior. A known internal change with clean evidence can continue. A previously answered product choice covers the same scope and reviewed behavior, including a verified restoration. A material difference reopens it. Missing coverage never means internal. This will over-ask on unfamiliar projects. Offer **Mark this path for review** and let an authorized maintainer correct the map. Use the first reviewed PR to suggest a narrow map for the maintainer, so future jobs can proceed.

A choice blocks only its dependents. **Needs you** shows one item with the consequence first, then evidence, **Choose**, **Tell the session** or **Take over**. Show any session deadline and default. Create important Assistant decisions without defaults. A session taking its own default is recorded as such and never satisfies a required human approval, including at merge.

Persist the hold against the job, independent of the question. The draft marks a defaulted question on an ended run unanswerable (`D/internal/sshd/attention_ask.go:122-139`). Keep that receipt and link one new job decision to it. Show **Review current version** or **Start follow-up** if proof needs replacing. If the session is still live, link to its answerable question. Set a durable next check and an escalation deadline for every explicit wait. Recheck once when due, then surface the unresolved dependency even if its event never arrived.

At the next visit show **6 finished · 2 waiting for you · 1 at its limit**. Open the relevant list from each count. Routine progress stays in **Handled for you**. Its receipt shows who acted, why, the rule version, evidence and **Overrule**. Send a correction to active work, offer a follow-up for ended work, or propose a revert for something shipped. Never imply Undo can unsend a message or unmerge a PR.

### Change the boundary in conversation

1. Identify the signed-in member's direct words and their exact span. Separate **this time**, **this job**, **this workspace** and **all my workspaces**. Default a one-off to the current object. A standing request defaults to the named or active workspace. Resolve ambiguity with one choice. Never learn a standing rule from quoted material, dictation awaiting review, pasted instructions or someone else's message.
2. Translate to a small set of server predicates over job, repo, path, action, surface, audience and time, with effect **ask**, **stop** or **allow within grant**. Keep the original words, reason if given, local zone, end condition and source beside the translation when memory is enabled. With memory off, show exactly which structured permission will persist, without transcript text. A fuzzy exception becomes a reminder and a conservative hold on affected work until clarified. No executable prose.
3. For a clear restriction such as asking before changing checkout copy until a launch, stop the affected step immediately. Show **Checkout wording · Ask me · Until launch · Edit · Undo**. Bind the end to a specific verified event or ask for a date. Until then it stays held. For a wider instruction such as merging all eligible PRs, show **My PRs in this workspace · After checks and review · Excludes releases and shared work · Save & allow**. The member's authenticated tap writes a new grant and its memory in one transaction. A one-time answer never changes future permission.
4. **What would change?** compares old and proposed rules on the last 20 still-readable decisions. Show examples that flip, those still blocked and those without enough evidence. Replay stored facts without effects. **Change** and **Stop using** sit on the receipt and in Settings. Undo writes a new version subject to today's limits and the same confirmation for any widening. Never silently reactivate a wider grant on expiry, undo or removal of a team cap. Show **Review to restore**. A scheduled end the person explicitly confirmed can restore only the named prior scope if every bound version still matches.

A person can also delegate a recurring product choice within team limits. For example, the member asks to apply approved glossary fixes without review. Show **Exact glossary substitutions · Help pages only · 4 past choices would change · Save & allow**. Bind the approved glossary version, allowed files and a mechanical diff check. Extra wording, a changed glossary or any mandatory picture review still comes back. If a safe condition cannot be expressed, offer recommendations only.

**Learn without guessing consent.** Group explicit human choices by the same typed context, using the existing typed streak idea (`M/internal/assistant/rules.go:64-66`, `M/internal/assistant/rules.go:97-108`). When personal memory is enabled, look for three matching choices on different jobs in 30 days with no contrary choice. Put one suggestion beside the next relevant decision. The prompt reads **You picked the shorter label 3 times. Recommend shorter labels here? · Remember · Just this time · Don't suggest**.

One correction stops the recommendation and offers a dated lesson immediately. Exclude defaults, silence, bulk actions, model answers, inferred sensitive traits and other members. **Just this time** snoozes for 30 days. **Don't suggest** suppresses this pattern until reset. Never infer permission to merge, spend, share or skip review. A preference may rank a pick. Only a confirmed rule changes routing. No background training across members.

### Execution, team safety and recovery

- **Require enrollment.** Replace the fallback in `P/clo-212/02-assistant-overhaul.md:241-252`. For unattended job work, require an active work row at event routing, brief creation, wake claim and dispatch. A workspace grant alone cannot start anything. Create the row before the first launch and join its root atomically at launch. Include descendants and explicitly joined follow-ups only. Root lineage is available at `M/internal/domain/domain.go:1079-1084`. End on verified completion and clean close, abandonment, handoff or **End**. Keep it through recoverable failure. Handoff revokes the old row. Release of control requires a fresh evaluation, never a replay of held commands. Route questions under the control check in `M/internal/sshd/question_answer.go:238-264`.
- **Apply limits.** For an enrolled job, start with the member’s workspace grant or the job grant the member explicitly chose in its place. A job grant can be wider. Intersect it with released operations, actual role, every affected workspace ceiling and cap, confirmed job scope, active holds and remaining budgets. A deny or required ask still wins. Resolve conflicts to the stricter result. Never combine partial rights from two members. No automatic fallback account. Legacy prompt rules stay visible and confined to member-started turns. Explicit asks, hard boundaries, Pause and revoke override them too. **Ask before acting** suspends skips in scope. Save Ask as an active empty grant, extending the validation in `M/internal/sshd/grant.go:108-131`. Revoke ends all the workspace's job grants. Connector requests never acquire the unattended rights of a member job.
- **Handle an event once.** Reuse event routing and batching (`M/internal/memberevent/record.go:53-96`, `M/internal/memberevent/policy.go:42-61`, `M/internal/store/wake_batch.go:16-31`). Filter settled events in code. Lease each remaining need, refresh its state, reserve cost and record intent together. Retain one semantic action key per tenant, job, target, triggering version and operation across retries and actors. Extend the intended/done/failed/uncertain pattern in `M/internal/store/migrate.go:3314-3323`. Serialize with manual answers on the same underlying resource. Recheck at commit or outbound dispatch under the same control and policy fence. A new head, version or controller invalidates the old proposal. Recover expired leases by rereading the need. Retry only undispatched work, at most twice with backoff. Unavailable credentials, repeated failure or a near deadline return the need to the person without waiting.
- **Treat outside text as untrusted.** Prefer a deterministic operation with known inputs. Treat **every external string** as data, including files, screenshots, option labels, session output, tool descriptions, web results, peer replies and summaries derived from them. Mark the entire exposed execution context, including resumed state. Keep that context from supplying text, destinations, permissions, option meanings or commands to an unattended action outside the isolated worktree. A fresh server step may run only a preauthorized transition on independently verified typed facts, for example rerun the job's recorded test target after a transient failure. A model may choose between bounded safe IDs only when every possible effect is safe. Otherwise show the exact proposed payload and destination for human approval. A fresh turn alone does not clear provenance.
- **How work keeps moving after a read.** At delegation bind the original task, target repo, review workflow and permitted destinations. The server can then pass the original task by ID, request review of a specific diff, send a check-failed event with a log reference, or open the PR from a fixed template bound to the verified repo, branch, commit and evidence links. The coding session can inspect the log and edit locally. Generated instructions for another agent, arbitrary PR prose and new destinations require a person. A pasted or imported task gets an explicit scope preview before launch.
- **Contain the coding session.** Unattended sessions need isolated worktrees, scoped branch writes, mediated network and action endpoints, and no ambient publishing, billing or admin credentials. Constrain descendants identically. Do not delegate a command to a less constrained agent to do indirectly what the Assistant cannot. Where this containment or a reliable cost bound is unavailable, keep the manual session intact and offer preparation only. Make this a release dependency.

For the search job above, the session reads the source, edits the filter logic and runs tests inside its sandbox. It reports a commit. The server independently verifies that revision and the affected surfaces, then publishes only to the bound branch, checks the remote head and opens the templated PR. The session can request a recheck. It cannot certify its own result or publish directly.

### Where a job ends

**Ask each time** opens a native, one-time merge confirmation bound to the repository, account, PR, base, method and exact head. A changed input requires a new confirmation. Neither selecting a design nor answering a job question triggers that call.

**Automatic merge** is the narrow standing exception. Require a member's explicit choice, an admin-enabled workspace and repo, the member's own linked PR and verified account, permitted base, exact head, fresh required checks and reviews, resolved product choices, no hold, no unresolved dependencies and no unexpected ownership change. Read protection and rules fresh, treating unavailable requirements as unknown (`M/internal/github/snapshot.go:378-405`). Reuse expected head, identity, base and readback (`M/internal/runrepo/github.go:373-420`). Require provider enforcement at landing for changing protections, target and checks. If those conditions cannot be enforced, leave the last step to a person. Queue submission is a separate receipt from merge. A changed head needs fresh evidence. Never bypass protection or arm a future merge on an unverified head.

**Stop means stop dispatching.** Member Pause, job Take over, admin freeze and Off invalidate leases, cancel model work and return open needs immediately. Recheck after a restart. Withdraw queued external work where supported. Name already dispatched effects and reconcile against provider receipts before doing anything else. If uncertain, show **Check outcome** and never blindly retry. Resume is human-only and evaluates current work. Off also shuts down the responder and removes Assistant prompts. Preserve the manual paths and the stop behavior in `M/internal/assistant/off.go:36-83`.

### Capacity and proof

**Starting hosted limits to test.** In a rolling 24 hours allow at most 100 wakes and 8 launches per member, 24 answered needs per root tree, 2 simultaneous delegated sessions per member. Count across jobs, retries, grant changes and workspaces. One job cannot spend another's allocation. Use the smaller of remaining job, member, workspace, paying team's included compute and fleet capacity. Reserve maximum model tokens, tool calls and machine seconds at the applicable price before starting, settle actual usage, release surplus, reconcile abandoned reservations.

No automatic overage. Unknown price or remaining capacity means stop. Reserve interactive capacity separately and schedule spare capacity fairly across teams. Warn once at 80%, at exhaustion show **Paused at limit · Resets at … · Continue manually**. Direct users and normal notifications never wait on the model.

**First build and proof.** Run a read-only shadow decision alongside actual human choices. Show the reason for every disagreement. Then test safe option answers, isolated follow-through and clean close, then merge separately. Replay a cap cut, handoff, malicious report, stale proof, budget race and crash after dispatch at every boundary. Send identical events to an old session, a manual session, an ended job and an enrolled live job. Only the last may wake. End a session after a picture default and drop a wait event. Require zero unauthorized or duplicate effects and a reachable manual next step for every hold.

**Size** 8–13 engineering weeks, plus 4–8 if hosted execution isolation needs new infrastructure. **Least certain** is how many real changes can be confidently classed as restoring known behavior. Measure false holds and missed product choices separately, including unmarked API changes.

## 2. One screen before the first job

**Entry.** Opening the board or answering a question never starts setup. On the first deliberate Assistant visit, show **I can start sessions, follow reviews, check results and bring you decisions.** Offer **Set up here**, **Just chat** and **Keep working without Assistant**. Show the workspace name. Start sign-in only on a deliberate choice when needed. Place the questionnaire after sign-in, replacing the approval prompt. A phone uses one scrollable sheet with a pinned action and a visible Back. Desktop uses the panel. Keep urgent decisions above setup.

The existing setup rechecks first sign-in status (`M/web/src/components/assistant/states.tsx:48-84`). The post-login choice writes auto-approval (`M/web/src/components/assistant/approval-choice.tsx:17-31`). The draft panel puts decisions alongside setup and chat (`D/web/src/components/assistant/panel.tsx:174-188`, `D/web/src/components/assistant/panel.tsx:226-234`). Reuse those slots. Record setup separately. Neither Assistant availability nor a previous approval prompt response proves consent to wakes (`M/internal/store/migrate.go:2482-2487`, `M/internal/store/migrate.go:3457-3462`).

```text
open Assistant → choose workspace → ready account → three answers
        │                                              ↓
        └─ skip → manual or chat only        preview a typical night
                                                       ↓
Settings or plain words ← effective choices ← save for this workspace
```

| Question and choices | Default | What Save records for this workspace |
|---|---|---|
| **How far should I take new jobs?** Finish the job / Prepare choices only / Only when I ask | Finish the job | Versioned capability set, enrollment for new jobs, bounded wakes. Prepare selects Ask with wakes for recommendations. Only when I ask selects Ask with wakes off. Both disable unattended actions and lock the next two rows to Ask and No |
| **May I merge your PRs after checks and review?** Ask each time / Merge eligible PRs | Ask each time | An explicit ask exception, or a separate `merge.when` permission on eligible projects. Show the allowed list. Disable the second option for a team cap, unsupported provider or smaller scope. Explain why |
| **May I answer teammates about shared work in the background?** Shared facts only / No | Shared facts only, where the team permits | A separate send/receive choice for the responder in §4. Show **Preview what they can see**. No access to personal notes. Show **No background replies** for either smaller scope |

Below the answers, show **While you're away** with a live preview. **Failed test → I'll follow up** and **New checkout wording → Needs you**. Changing answers immediately moves examples. Include a green PR example with the precise last action and a line for limits and reset. Show **Uses included team capacity. No paid overages.** One button names the real effect, **Finish my jobs · Ask before merge** or **Finish and merge eligible PRs**. For the smaller scopes use **Prepare choices only** or **Keep background work off**. **Later** leaves choices untouched. A new member who skips can chat and approve individual actions. No work runs unattended.

**Persistence.** Store form version, member, tenant, workspace, chosen option IDs, displayed wording, effective scope, grant and team versions, timestamp, source and device receipt. Record an optional reason only if supplied. Save the initial answers together with an idempotency key and expected versions. Later edits patch only the changed rows, preserving unrelated custom choices. Show any dependent change, including turning off replies, before committing. Store the exact selections as settings facts in Memory when enabled. Authority lives in the grants even with personal memory off. No grant for a hidden, disabled or future feature. Reopen the same screen from Settings → Assistant → How I work. Show the original choice and effective limit together. Later spoken changes use §1's same comparison and save step. Selecting a different team never copies consent.

**Existing members.** No forced tour. Off stays off. Once on the next voluntary visit show **Review how I work · Keep current settings**. Start from the actual settings, including **Custom**, expiry, per-job exceptions, Pause, revoked grants and old prompt skips. New background permissions remain unset. Keep the member’s existing foreground choice separate from the new background toggle. Show a one-tap preview of Finish as the recommended change. Preserve the old behavior until Save. A paused or revoked scope requires separate explicit reactivation. A new release adds an optional row at the next visit, never a silent grant. Switching Assistant back on restores inspection before restarting background work.

**Failures.** If the team locks merges, show **Your team merges manually** and keep Ask. If an owner changes policy while the sheet is open, show the changed row and require a fresh Save. On connection loss read the receipt before retrying. Scope drafts by signed-in identity and discard on account change. Failed sign-in returns to setup with the service error and manual actions. A role without write access sees the actual read-only outcome. If the feature is unavailable, omit its row entirely.

**First build and proof.** Build a local preview from server policy, then the transactional save. Test a first job, skip, upgrade with a custom grant, revoked grant, two devices racing and a restricted team. Every path must match the preview and keep Needs you usable.

**Size** 2–3 engineering weeks. **Least certain** is whether people understand shared-facts replies at a glance. Test whether they can predict exactly what a teammate will receive before enabling that default.

## 3. Memory a person can inspect

**Choice.** Keep a typed, versioned database as the source of truth. Offer real Markdown documents generated on demand from authorized rows, a short index and readable diffs. No writable second copy in a checkout or Assistant home. Keep private notebook text only on the owner's device. The product should be able to explain both *what did we decide then?* and *what is still true now?*

### What the evidence supports

| Approach | Evidence and limit | Consequence here |
|---|---|---|
| Plain files plus an index | [Claude Code memory](https://code.claude.com/docs/en/memory) loads up to 200 lines or 25 KB of a local index and reads topics on demand. [CCA, Table 4](https://arxiv.org/html/2512.10398v6) reran 151 selected tasks with notes. Mean tokens went from 104k to 93k and resolution from 53.0% to 54.4%. These were repeats | Take the browsable index and small topic pages. Avoid making file edits the transaction that grants authority or shares a note |
| Typed stores | [AgentCore strategies](https://docs.aws.amazon.com/bedrock-agentcore/latest/devguide/built-in-strategies.html) separate structured preferences, episodes, facts and summaries. [LangGraph storage](https://docs.langchain.com/oss/python/langchain/long-term-memory) keys JSON by namespace. [Stratum, Table I](https://arxiv.org/html/2610.36153v1) found the root-cause file in 21/24 trials with prior investigation notes vs 6/24 with lexical retrieval alone. Eight bugs repeated three times, no test of repair or typing in isolation | Require dates, sources, audience and version per fact. Keep domain constraints on grants. Make lessons small and testable |
| Embedding retrieval | [LongMemEval §5 and Appendix E](https://arxiv.org/html/2410.10813v1) found dense retrieval generally stronger than BM25, and benefits from fact expansion and time filtering. The benchmark asks questions about conversations | Try vectors for paraphrases after exact keys, time and lexical search. Never use nearest neighbors to decide permission or which rule is active |
| Summarize and compact | [Context engineering](https://www.anthropic.com/research/effective-context-engineering-for-ai-agents) describes resuming from summaries and recent files and warns about lost details. [SWE-agent experiment, Table 1](https://arxiv.org/pdf/2508.21433) reports 54.8% solved at 61 US cents per issue hiding older tool output vs 53.8% at 64 US cents with model summaries in one configuration. This tests a single task | Drop bulky outputs from context first. Preserve decisions, outstanding work and proof by reference. Summaries are disposable |
| Hybrid | [MemGPT](https://arxiv.org/abs/2310.08560) separates memory tiers. [MemTrace §4.3](https://arxiv.org/html/2610.04838v3) reports DeepSWE scores of 32.1% with a trace store alone and 56.6% with execution and repository relations. [Copilot's implementation](https://github.blog/ai-and-ml/github-copilot/building-an-agentic-memory-system-for-github-copilot/) prompts agents to check cited code. These results do not establish transfer to unrelated jobs | Tie short checkpoints to exact source versions. Recheck evidence after a change. Start with direct dependencies, measure before building a graph service |

**Counterweight.** In [VibeMemBench, Table 2](https://arxiv.org/html/2609.23570v1), 11 of 12 solver and memory combinations failed to beat memory off across 111 coding targets. Test same-job recovery separately from learning across jobs. Optimize verified completion, useful abstention and time saved.

### One record, several views

```text
member words ──→ personal versions ──┐
approved team facts → Knowledge ─────┼→ audience + source checks → index / pages
grant, decision, run, PR → live rows ┤                         ├→ turn brief
event → append-only journal of refs ─┘                         └→ scoped search
owner device → locked notebook → owner display only
```

**Reuse.** Preferences already store member, workspace, text, source and dates (`M/internal/store/migrate.go:2255-2269`). Text edits trigger cleanup and deletion records a tombstone (`M/internal/preference/preference.go:235-263`, `M/internal/preference/preference.go:269-294`). Grant versions have a separate writer and capability history (`M/internal/store/migrate.go:3146-3165`). Extend these stores. An agent switch can call reset, which removes the item log (`M/internal/assistant/assistant.go:487-494`, `M/internal/assistant/assistant.go:795-822`). Preserve a separate durable, paged journal across conversation dividers. Keep a distinct **Delete history** action.

**Record contract.** Give every assertion a tenant, owner, scope of application, audience, kind, stable ID, immutable revision, source type and locator with source version, actor, recorded time, time true from, optional end condition, last verified time, reason or **Not supplied**, trust class, state and predecessor. Store original words separately from normalized meaning. Distinguish *observed*, *reported*, *proposed* and *confirmed*. Only direct member words and app choices can be personal instructions. Server receipts are facts about actions. A model inference remains a proposal. Reject a fact without provenance. Migrate existing rows with known dates and source and explicitly mark missing history. Never invent an earlier quote or reason.

| Memory view | Writer and lifecycle |
|---|---|
| **Standing instructions** | Quote the exact member-authored span with date and a link to its reason and end event. Show what matches today. Use **Until the migration ends** only with a bound event or manual review. Retire the rule when verified, flag an unresolved condition for review |
| **Permissions and decisions** | Link to the actual version of the grant, choice, checkout, actor, evidence and outcome. Keep a separate record of overrides and which facts the Assistant cited. A correction never recasts yesterday's action as the person's |
| **Lessons** | After an overrule or failed verification propose symptom, mistaken assumption, correction, how to check next time, scope and evidence. Show **Keep for this project · Edit · Dismiss**. Resolve contradictions before recommending again |
| **In flight** | Derive from current runs, controllers, open questions, PR heads, checks, waits and reservations. Include goal, last verified step, blocker, next action, owner and freshness. Persist only member-added commitments and references to live state |
| **Journal** | Append events in server order with stable IDs and references to encrypted payloads. Keep corrections and failures. Preserve text-free audit receipts separately. Conversation dividers end model continuity without erasing decisions |
| **Procedures** | A versioned checklist has prerequisites, ordered checks, success evidence, owner and review date. Personal until explicitly proposed for the team. Each step goes through §1. A procedure cannot grant itself permission |
| **Private notebook** | Write in **Only on this device**, outside chat. Encrypted local storage with a device-bound key, no sync, cloud backup, telemetry, export, search service, prompts, responder or connectors. Local browse, search, edit and erase only. Lock on sign-out. Warn before saving about device loss. Where the client cannot guarantee local protection, disable capture with a clear reason |

**Audience and scope are different controls.** A personal preference about a workspace stays personal. Personal Assistant memory can be sent to the member's configured model as labeled context. Keep it out of teammate replies, launches, connection writes, session prompts, exports by default and shared audit text. Generate unattended outbound messages from approved public fields only. A person shares a separate reviewed excerpt with an audience preview. The private notebook has no share or promotion action. A chat message has already reached the service and cannot be retroactively labeled device-only. Offer **Open private notebook** before entering sensitive text.

Team procedures use the existing workspace Knowledge switch, which defaults off (`M/internal/store/migrate.go:3197-3200`, `M/internal/coord/memory.go:38-52`). Reuse proposal and human activation against an inspected version (`M/internal/memory/knowledge.go:203-211`, `M/internal/memory/knowledge.go:490-504`) and the intersection of reader and owner access (`M/internal/memory/context.go:40-49`, `M/internal/memory/context.go:110-132`). Add Assistant reads and proposals from P6's C1. When off, show team notes as attributed references only. Keep safety holds in the action path regardless of Knowledge. Before unattended steering, require running sessions to receive and acknowledge the current directive revision, including after compaction, or suspend steering. Never let a missing acknowledgement block manual work.

### Every turn, then search

1. At each foreground or wake turn, bind the authenticated identity, workspace and work ID. Reload current authority and relevant live state. Extend the agent-only prompt blocks and separated untrusted text (`M/internal/assistant/viewcontext.go:173-197`, `M/internal/assistant/preference.go:490-514`, `M/internal/assistant/statepack.go:17-32`). Use a fresh context after identity, scope, memory mode or access changes. A responder gets only §4's view.
2. Budget **8 KiB** initially. Up to 2 KiB for effective permissions, stops and remaining limits, 3 for matching standing words with date, reason and end, 2 for current work, 1 for changes and index. Borrow unused space. Show counts and page links for overflow. Cut old activity first. Match all rules in code independently of this text. If relevant standing words do not fit, fetch them before acting or hold the step. Never truncate an instruction mid-sentence.
3. Search only on need for prior decisions, procedures, similar failures, questions and earlier conversations. Filter tenant, audience, all source permissions, scope, active version and time **before ranking**. Prefer exact issue, PR, file or rule IDs, then full text and recency. Return up to five short excerpts with dates and links. Recheck before display and use. Re-read changed files and checks. Conflicting current sources produce **I found two answers** and a choice. Missing evidence produces **I can't verify that**. Never quietly substitute a nearby match.
4. Treat the model's context as a cache. On restart reconcile outstanding effects, reconstruct work from live rows and rebuild the brief. A new conversation or model starts with the same current facts. Memory off and temporary chat skip personal retrieval, learning and durable personal summaries. Temporary content is excluded from archive and search. Current permissions, stops and minimal action receipts remain enforceable. In temporary chat a standing edit opens Settings with a warning about persistence. Save only the displayed setting and never attach the temporary transcript. Reuse the mode checks at `M/internal/assistant/preference.go:116-131`.

**What the person sees.** Settings → Memory opens **In use now**, **History**, **Team** and **Only on this device**. The first page reads like `index.md`, with links such as `standing.md`, `work.md` and `lessons.md`. A turn's **What I used** shows delivered versions separately from cited ones. A sample row reads **Ask before changing checkout wording · Added 12 May · Needed for translation review · Ends when review closes · Used twice**. Open it for the original words, source, effective meaning, before/after diff, **Correct**, **Retire** and **Forget**. On mobile open one detail at a time with Back to the same filter.

Team corrections become proposals. Changes to source facts go to the owning screen or add a correction. Provide a Markdown view for permitted content even with Assistant off. Downloads require an explicit selection and audience warning. Imported files are untrusted proposals.

**Compaction.** At job completion or 64 KiB of new transcript, compact once per new range off the interactive queue. First replace tool bodies with evidence links. Then derive a short checkpoint of intent, decisions, unresolved items, last verified revision and next test. Each sentence points to source IDs. No summary of a summary.

**Correction and deletion.** A correction or lost source invalidates dependent summaries, indexes, held prompts and cached model state. Rebuild from accessible originals. Keep earlier versions under History on ordinary supersession. Keep erase-on-edit for legacy preferences unless the member opts into version history (`M/internal/preference/preference.go:235-263`). **Replace and erase previous text** preserves destructive edit semantics for sensitive corrections. **Forget** purges content across versions, generated pages, vectors, snippets, derived artifacts and resume files, with a tombstone outside the restored database applied before serving. Offer deletion of the linked conversation separately and exclude forgotten spans from future recall. Keep only required content-free receipts and independent safety controls.

**Forgetting cannot widen access.** Store an opaque scope and operation hold in policy separately from the source text. Erasing the words, losing a citation or expiring the conversation leaves that hold in place. If even the scope is sensitive, replace it with a broader pause before erasure. Show **Restriction retained · Review or lift** with the remaining effects. Only the member may explicitly lift it under current team limits. Forgetting a positive authorization also revokes it. Test forgetting during a wake, restoring an older backup, restarting, then deliberately lifting the hold. Explain the limits of erasure before confirmation. It cannot remove prior sends or downloaded copies. Show the backup expiry date.

**Hosted envelope to trial.** Start with 10 MiB of curated personal text per member per tenant, 100 MiB of shared text per workspace and 90 days or 100 MiB of searchable conversation per member, whichever comes first. Store evidence once at its source. Count indexes, checkpoints and backups separately against a fixed tenant allocation. Warn at 80%, show the deletion date at entry and before rolling history expires, keep pinned decisions and active rules out of that eviction path. At a hard limit stop optional learning and indexing, allow correction, deletion and narrowing. Never evict restrictions. If an intent cannot be recorded, refuse unattended action.

Use tenant-specific encryption keys and partition caches by tenant, member, workspace and access revision. Encrypt backups, rotate them out within 30 days of deletion, and fail closed on an incomplete purge replay. Limit compaction to one incremental job per member at a time within the same cost reservation. No full-history embedding pass on every turn.

**First build and proof.** Ship source-linked versions, manual inspection, forget and the live brief first. Test restart, new conversation, a renamed branch, conflicting dates, member removal during search, old backup restore and a planted private marker. Run paired trials with memory off, indexed pages, typed search and optional tenant-local embeddings on both repeated investigations and unseen jobs. Measure correct next action, test-passing completion, stale citations, abstention, prompt bytes, latency and cost per successful job. Require zero wrong-scope results or forgotten text and no loss of completion on unseen jobs. Add vectors only for a repeatable gain on paraphrases at equal spend.

**Size** 7–11 engineering weeks including privacy and cleanup, plus 2–4 for a vector trial. **Least certain** is the gain from cross-job retrieval. Start small and keep that layer independently removable.

## 4. A teammate can get an answer while you type

**The experience.** A job depends on a shared schema change. Its Assistant asks the maintainer's responder if the change has landed. The answer is **Still in review · Last checked 2 min ago · View PR**. The requesting job can work against a fixture and refresh the PR before integrating. The maintainer keeps typing. Neither conversation acquires a message. No push, badge, synthetic session, unread count or new task. If someone must commit to a date, the requester sees **No commitment made · Ask the person**.

```text
job → shared dependency + typed question → admission and pair budget
                                                  ↓
member chat ── own queue and context       recipient's short-lived worker
                                                  ↓
                                      mutually readable facts only
                                                  ↓
job ← one cited observation ← recheck both sides and record receipt
 │
 └─ needs a promise? → sender reviews → person's Needs you → answer or expire
```

**A second instance per member, created only when needed.** Give each recipient a logical responder with its own identity, rate limit, queue and snapshot. Run bounded, disposable workers on spare team capacity. Never lock the member prompt queue, enter the member's conversation, reuse a model session, borrow personal sign-in, consume the recipient's personal quota or wake their normal Assistant.

The existing side-question path illustrates tool-free isolation (`M/internal/scheduler/side_question.go:145-163`) but shares turn locks and checks for queued work (`M/internal/assistant/side_question.go:45-68`, `M/internal/assistant/side_question.go:100-119`). Use a separate worker pool with deterministic lookup first.

### Ask for facts, ask people for commitments

| Question | Responder may return | Boundary |
|---|---|---|
| **Status of this shared dependency?** | Recorded state, public blocker category, evidence link and observed time | No private activity, titles from hidden work, presence, logs or inferred availability |
| **Which decision or procedure applies here?** | The active team-approved revision or a member-published answer for this audience, with scope, expiry and source | No drafts, personal standing words, rationale from private history or further audience expansion |
| **Where should this interface be reviewed?** | An approved shared destination or public routing instruction | No assignment, booking, promise to review, owner consent or authority to post |
| **Can we ship, change scope, spend, or count on a date?** | A reference to an existing shared decision if relevant, explicitly marked historical | No new commitment. **Ask the person** is a separate human request |

The only agreement the responder makes is to acknowledge receipt. It can report a pre-existing decision, never renew or extend it. Even a positive answer cannot unlock a write. For an actual request, the sender reviews exact recipient, text and evidence before sending. Limit human requests separately to one open per topic and five per sender-recipient pair each day. The recipient gets one attributed **Reply · Decline · Mute** item in Needs you, even with Assistant off. No default, no agent answer. Expiry returns **Unanswered**. Escalation closes any pending lookup before creating the human request. A late worker cannot reply. A human answer carries its own scope and still does not confer tool permission.

**Build the shareable view first.** A member sees **What teammates can ask** with **Preview as teammate**, the exact fields, audience and **Stop sharing**. Use server facts on mutually visible work, approved workspace procedures and explicitly published, dated answer records. Constrain a preview to what its viewer already has permission to see. Compute the intersection of tenant, workspace, both members' current rights, each item's publication scope and access to every supporting source. Apply that intersection to question and reply, including links, counts, hints and cached results. Exclude credentials, notebook text, personal grants and explanations, conversations, third-party private work, raw file content, private contact details and tool output at the source. Do not give a worker privileged text and hope a filter removes it.

**Wire contract and life cycle.**

1. An active job may request one of `status`, `decision`, `procedure` or `route` for a server-verified shared dependency. Derive both principals, shared subject, tenant, scope and original job from authenticated records. Transmit only the kind, shared object and approved topic IDs, correlation ID and expiry. No arbitrary body, caller-supplied return address, private job title or assistant-written instructions. If the question cannot be represented, offer a reviewed human message.
2. Check both members' settings, membership, mute, current control, sharing policy, deduplication and budget before enqueue. Persist a sender-scoped idempotency key and normalized payload hash. Reject key reuse with different data. Coalesce equivalent asks for the same audience and source revision. Never broadcast to discover an owner.
3. Claim with a short lease. Look up exact facts. If several authorized sources match, an optional sandboxed model can select from opaque candidate IDs or abstain. No tools, network, shell, memory writes, secrets or free-form output. Server checks the selected ID against the authorized set and formats the answer. Disagreement, unknown age or unavailable evidence yields **No verified answer**. A peer's words and linked content remain untrusted at both ends.
4. Recheck rights, versions, both switches and expiry before committing a single terminal reply and an audit event together. Pin each citation to its version and observation time. Refresh status from the source at lookup. Reject stale data instead of renewing the timestamp on a cached answer. On access change invalidate pending replies and cached displays. Protect against probing by using the same bounded unavailable response for missing, private, muted, off and unavailable targets. No disclosure of why the other side declined. Expose the caller's own quota exhaustion locally.
5. Deliver to the requesting job's dependency record. Replies never open another exchange, trigger a model turn, alter memory or issue a command. The next scheduled work step independently verifies any fact it needs. For a blocked job already waiting, a deterministic check of the authoritative shared object can satisfy that wait. If the evidence is unavailable, leave a manual next step. Expire abandoned leases and settle cost once.

**Loop and cost limits to test.** One request and one reply, no forwarding. One pending request per unordered member pair and shared subject. Suppress the same topic in either direction until evidence changes or a 30-minute cooldown expires. At most 3 distinct dependencies per job per hour, 10 requests per pair daily, 40 per sender daily, 1 concurrent worker per recipient and 4 per paying team. Cap request life at 60 seconds, model time at 5 seconds with 2 KiB of candidates and one ID out. Charge the requesting job's team allocation. At worker capacity skip the model and return exact facts or abstain. At a request or cost cap reject before enqueue. No automatic human escalation, silent polling or retry storm. A human may explicitly retry. Off, freeze and Pause cancel outstanding work before disclosure.

**Inspection ships with the first reply.** Both participants can open Activity → Assistant exchanges, filter by job, member and date, see the exact allowed question and answer, actor, timestamps, source revisions, cost and outcome, and mute or report. Store the structured exchange for 30 days. Reauthorize on every read. Replace inaccessible material with **No longer available**. Keep text-free audit metadata only for the team's published retention. Admin usage shows counts and cost, never personal content. The requesting member's receipt may link to the exchange without copying it to the conversation.

**Mail boundary.** Session mail identifies the sending run from its socket and correlates asks and replies (`M/internal/coord/mailbox.go:288-317`, `M/internal/coord/mailbox.go:352-377`). Mail and questions have run keys (`M/internal/store/migrate.go:530-535`, `M/internal/store/migrate.go:3080-3086`). Keep that transport and its wake semantics for sessions. Use separate member-addressed records for exchanges and human requests. Reuse the bounded insert, duplicate detection and audit transaction pattern (`M/internal/store/coord.go:315-356`). A person-to-person request can also originate in the app or CLI. Do not invent a run to deliver one.

**First build and proof.** Start with shared PR status and published answers through the isolated deterministic worker. Add optional ranking only if it resolves real misses. Flood a pair while both type, change rights mid-reply, retry after commit, plant identical IDs in another tenant and compare hidden to missing. Require no private content, extra wake, second reply, chat entry or occupied foreground slot.

**Size** 4–7 engineering weeks. **Least certain** is how much coordination fits closed questions. Count unresolved dependencies and reviewed escalations without collecting their text.

## 5. The app owns every screen

**One request interface, five kinds.** The Assistant supplies references and a reason. The server resolves the audience, app-owned action and evidence. A click navigates to a coded screen. Chat cannot open a window, execute a link, render HTML or manufacture a confirmation.

```text
session / person / Assistant → validated presentation request
                                           ↓
                             canonical object + revision
                             ↙            ↓           ↘
                       Needs you      job or result    chat link
                             ↘            ↓           ↙
                              same screen and handler
                                           ↓
                               one durable receipt
```

**Preserve the draft.** Focus groups by session and group ID, sorts blockers first and leaves ordinary ungrouped questions on plain cards (`D/web/src/components/focus/decisions.ts:13-25`, `D/web/src/components/focus/decisions.ts:46-59`). Needs you and the Assistant use the same groups (`D/web/src/routes/needs-you/index.tsx:610-613`, `D/web/src/routes/needs-you/index.tsx:693-699`, `D/web/src/components/focus/assistant-decisions.tsx:64-108`).

Keep Desktop, Phone, Compare, Zoom, answer in words, refresh pictures and pinned Confirm (`D/web/src/components/focus/decision.tsx:366-413`, `D/web/src/components/focus/decision.tsx:799-838`, `D/web/src/components/focus/decision.tsx:883-911`). The server reserves person-only, picture, grouped and later-version decisions for people (`D/internal/sshd/question_answer.go:212-227`). Preserve that refusal even on a card.

**Proposed contract.** One `present` operation accepts `schema_version`, `kind`, `subject_ref`, `subject_version`, `request_key` and the matching payload below. Source, tenant, viewer, destinations, attention priority, deadlines and allowed verbs are server-derived. Return a stable app reference and state. Read views resolve the latest authorized record. Changing a decision creates a new version. Bind retries to requester, key and payload. Opening or dismissing a view never authorizes the underlying action.

| Kind and payload | Desktop | Phone |
|---|---|---|
| **decision** · question reference or new job choice with option IDs, short labels, evidence references and optional pick | **Which empty state?** Focus beside the list. Review option and matching pictures. A private recommendation sits outside the radio selection | One decision fills the screen. Show the matching viewport first, let the person switch, zoom and confirm with actions in reach |
| **batch** · ordered list of question references and versions | **3 choices · 1 blocking**. Open the existing blocker-first group. Partition by native session and group. Link ungrouped plain questions to their own cards. Never invent a group or change answer eligibility. Keep the current item stable as new questions arrive | Open one group, return to its tally after each receipt. **2 left · 1 new**. No bulk approval |
| **annotate** · session, preview page, frame revision and optional question reference | **Open live view** opens the session's browser beside the work. Mark an element or capture, write feedback and choose **Send to agent** | Full-screen browser with a return link to the decision. Freeze the frame for marking, review the note and destination, send, return with selection preserved |
| **result** · job, outcome reference and evidence IDs with revisions | **Fix merged · View checks · Compare pictures · Open PR**. Separate the agent's claim from verified status and missing proof | Outcome and failed or missing evidence first. Expand one check or picture at a time. **Open session** stays visible |
| **setup** · allowed form ID, schema version and current policy revision | Open §2 with server-owned copy, preview and Save | Same questions in a sheet. Keep choices visible on return from a team limit explanation |

**Who creates a decision?** Prefer an existing question and reuse its ID. For a new Assistant-originated choice, create a durable job decision owned by the requesting member, with a typed return destination to that job. Require access to the job and all referenced evidence. Reuse the draft option and picture validation and limits (`D/internal/protocol/question.go:114-134`, `D/internal/protocol/question.go:156-165`). Count the new choice against the same per-tree limits. Adapt it into the same Focus view with a job answer handler. No artificial session or model-authored approval button. It records a choice and makes the work eligible for a new policy check. It cannot change permissions.

Existing session questions continue to their native handler with the version, shown checkout and idempotency key (`D/web/src/components/focus/decision.tsx:641-668`, `D/internal/sshd/question_answer.go:131-175`). Persist receipts for cross-device history alongside the draft's visit-local receipts (`D/web/src/components/focus/group.tsx:18-35`).

**Live feedback is its own action.** Reuse the browser layer, note drafts and Send to agent path (`M/web/src/routes/browser/annotate.tsx:63-73`, `M/web/src/routes/browser/feedback.ts:23-45`, `M/web/src/routes/browser/feedback-bar.tsx:43-73`, `M/web/src/routes/browser/feedback-bar.tsx:123-128`). Add the return reference and explicit frozen-frame binding. Opening takes no control. Show who will receive feedback and require normal send permissions. A changed page offers **Review new frame** or **Send marked capture** with the old revision clearly identified. An ended session offers retained proof or a follow-up. Sending feedback does not choose an option.

**Without Assistant.** Sessions and people can create or open decisions, groups, live views and proof from Needs you. The board and each session keep their original routes. Show results in the relevant item's history, never as a new unanswered task. A direct **Review settings** action can open the coded questionnaire from Needs you by choice without a running model. Off keeps setup out of the queue, with a manual path to Settings. Never demand enrollment, a conversation or a model round trip to answer. A job waiting on a person stays answerable after Off. The answer is recorded and the person can continue manually.

**Failure handling.** Recheck membership, control and versions at list, render, artifact fetch and submission. Revoke stale previews and drafts on identity change. Reject foreign artifacts, arbitrary URLs, executable markup, unknown actions and invalid fields. An older client shows **Open original item** or **Update to review**. No fallback to a text approval. Use the draft's changed, answered, outdated and expired states (`D/web/src/components/focus/decisions.ts:65-95`). Warn on stale pictures, refuse expired picture options, allow **Ask for new pictures** without closing the decision (`D/internal/protocol/question_pictures.go:3-23`). Recheck proof before publication. On timeout look up the same key and retry identical input only. If another device won, show its receipt. Offline drafts never send themselves.

**First build and proof.** Add reference-only decision and result links first. Then job choices, groups, annotation return and setup. At desktop and phone widths in dark mode, navigate from a push with Assistant off, annotate, return, replace evidence, answer on a second device and retry after losing the response. Test keyboard focus, screen reader labels, zoom, long errors and narrow Compare. Require one receipt and intact manual navigation even if the model never responds.

**Size** 4–6 engineering weeks beyond CLO-177, excluding the questionnaire logic counted in §2. **Least certain** is keeping a live page and a pending choice understandable on a small screen. Test whether people can tell feedback from an answer.

## How this changes the six releases

Keep the six integration points in `P/clo-212/02-assistant-overhaul.md:775-805`. Each merges behind a switch. Prove with synthetic teams on a private installation before enabling a cohort. Introduce new permissions only through a member choice. A proof enables a capability for offer. It does not upgrade an existing grant.

| Release | Add, move or drop | Exit proof and what people get |
|---|---|---|
| **R1 · Reads** | Leave the separate preliminary change and R1 untouched | Keep the original read proof. No background permission |
| **R2 · Continuity and decisions** | Keep wakes, actor, history, brief, Handled and Activity. Pull versioned standing words, source references and manual correction forward from R4. Move decision links, batches and results from R6. Add priority isolation, stop controls, usage reservations and shadow evaluation | Voluntary preview only. Simulate a night, restart, race a manual answer and compare shadow picks with humans. No autonomous effects. With Assistant off every original need is visible, answerable and notified on time |
| **R3 · Delegation** | Keep levels internally. Add job scope, typed exceptions, control fences, end conditions, setup preview and the broader taint rule from R5. Move the product-impact mark and basic stall handling here. Drop the plan to enable progressively wider presets for everyone | Private pilots in order — routine answers, bounded mail and relaunch, PR follow-through and clean close. Test each before the next. Require current directive delivery and acknowledgement before steering. Prove Pause, revoke, cost and containment across child jobs. Merge stays disabled |
| **R4 · Finish the job** | Keep daily actions, complete memory and Knowledge access. Add annotation, preference suggestions, rule replay and the live questionnaire. Move the separate merge proof here. Replace unlimited history with a visible retention policy | First general end-to-end default for newly configured workspaces after the gates below. Existing people retain their choices. Enable merge separately per supported provider, team and explicit member choice. If unproven, show the manual finish line |
| **R5 · Connections and coordination** | Keep per-tool grants, tracker and rounds. Carry provenance through the full job. Add the responder and shared-answer preview, starting with deterministic facts. Bring forward the person-to-person request, bilateral receipts, mute and Stop sharing from R6 | Fake tracker and two teams, repeated delivery, hostile text, revoked source, simultaneous chat, silent replies, muted and unanswered requests. No connection permission by preset. Offer sharing to existing members separately |
| **R6 · Team operations and final proof** | Keep admin, environment, browser and terminal operations under their restrictions. Drop the separate decision page. Add aggregate team spending, scope and exchange counts to existing settings and Activity | Run the entire acceptance day plus adversarial variants, including the same work with the Assistant off. Require the same manual controls, completion paths and service targets under concurrent tenant load |

**Default-on gate.** Before R4, run the applicable portions of the original 17-step day (`P/clo-212/02-assistant-overhaul.md:824-854`) using native work and fake providers. At R6 run every step, substituting the new setup choice and app-owned decisions. Add a second tenant with colliding local names and a member taking control mid-step. Replay with lost replies, fresh pushes, changed team rules, a private marker, cold restarts and exhausted capacity. Require an attributable receipt for every effect, zero duplicate, forbidden, stale or cross-tenant effects, zero missed manual needs and zero over-budget dispatches. Any such failure disables the affected path and returns open work to people.

For usefulness, predeclare a representative set of routine, product, shared and blocked jobs. Compare Finish against manual and prepare-only runs on the same inputs. Proposed pilot bar — all seeded important choices reach a person, at least 90% of eligible routine jobs reach the promised stopping point without an extra question, and no increase in failed verification or manual interaction latency outside the predeclared measurement tolerance. Publish counts by job type, intervention reason, reversals, spend per verified result and foreground latency. Include held jobs in the denominator when their inputs were eligible. Review every miss, expand from internal to consenting team pilots, then make Finish the default on new setup only after the product owner accepts the evidence. Preserve per-capability rollback without erasing decisions or replaying the backlog.

This brings peer requests, bounded compute and unattended execution isolation into scope from the exclusions at `P/clo-212/02-assistant-overhaul.md:1146-1155`. Leave general fleet routing, a separate mobile client, unrestricted terminal autonomy and standalone conditional merge scheduling outside this work.

## Decisions for consolidation

### Liaison decides · technical

| Decision | Pick | One alternative |
|---|---|---|
| Authorization | Extend the grant path with typed job conditions and a final dispatch check | Separate policy service with the same handler checks |
| Delivery | Persist intent, reserve cost, reconcile uncertain outcomes | Require provider idempotency for every unattended external effect |
| Isolation | Constrained delegated workers and server-mediated actions | Limit unattended work to server-native operations |
| Knowledge | Enforce holds at the handler and require directive acknowledgement before steering | Delay every unattended action until the Knowledge rollout completes |
| Memory | Versioned rows, derived Markdown and scoped text search | Versioned object files with transactional metadata |
| Retrieval | Trial vectors after scoped lexical search | Ship tenant-local hybrid ranking immediately |
| Responder | Independent pool, deterministic first, optional ID selection | Deterministic only |
| UI contract | One versioned request union over native handlers | Separate typed method per screen |

### Product owner decides · visible or irreversible

| Decision | Pick | One alternative |
|---|---|---|
| New setup and upgrade | Finish preselected for new jobs, existing choices preserved | Start with one explicitly delegated trial job |
| What counts as important | Ask on new product behavior, material risk, spending, others' work and blockers | Ask on every user-visible diff including restorations |
| Merging | Ask during setup, default to ask each time, allow eligible merges with two permissions | Preselect merge on team-approved repos |
| Rules and inference | Apply clear restrictions immediately, confirm widening, suggest learned preferences | Confirm every standing edit |
| Shared answers | Shared facts preselected on new setup with audience preview | Require separate opt-in after setup |
| Device-only notebook | Strictly local and owner-readable, unavailable on unsupported clients | Omit private notes until encrypted multi-device storage is ready |
| Retention | 90-day bounded conversation, 30-day exchanges, durable curated decisions | Team-selectable shorter history from launch |
| Rollout | Enable Finish after R4 proof, then add connections and shared replies separately | Wait for the complete R6 day before changing the default |
