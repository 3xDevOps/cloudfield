# Team · Assistant lookups

A lookup is a question from A's Assistant to B's in one workspace they both reach.
The server answers questions about visible work. For reasons and preferences B
can also let a short-lived copy of their Assistant answer. Both people can
inspect the exchange afterwards. Only a question for a person interrupts one.

Design inputs are plan v2 at `848b27f7d` (C, D.7, E, H), Wake at
`fbc165048` (W-02/03/04/10/17) and Memory at `00ab42703`
(M-02/05/06/12). These are build contracts. Source references below use
`2fdecb1e1`. All new names, limits and sizes are proposals.

## Authority and delivery

1. Bind A, the turn, context and any approval to the authenticated listener.
   Only the conversation and wake listeners can initiate. The responder
   listener serves just its request. A device can approve an exact frozen
   request. A session, connector, report, reply or an id alone has no standing.
2. Require live distinct participants and the same workspace throughout.
   Participation starts with a recorded personal Assistant setup choice after
   sign-in, including for existing users. An enabled setting alone is insufficient.
   Check this before touching B's work, memory, agent or notification channels.
   Someone who never participates gets no session, board, brief or Needs you
   changes. Both members must still be active collaborators or admins there.
3. Check server, workspace, member, pause, sign-in, mute, scope, current role,
   context and target at admission, each read, publication, replay and delivery.
   Recheck after every external call. Serialize final release with revocation
   using a fresh transaction. A response already released cannot be recalled.
   T-05 is the sole path to a person with the Assistant off. Only an explicit
   human question to an enrolled recipient can use this exception.
4. A receives the intersection of what A can inspect, what belongs to B in
   this workspace and what the method projects, plus what B deliberately
   shared there and any reply B gives A. Give the responder exactly that
   ceiling too. Suppress internal locators, reasons, raw rows and unrelated
   records. A missing subject, no eligible entry, mute, off, lost access or
   sign-out gives the same `unavailable` envelope, including on replay. Keep
   recipient diagnostics out of state, clocks, counts, links and errors seen by A.
5. A's Assistant asked. Record separately who authorized sending, who supplied
   evidence, who answered (server, B's responder, B on a device), and who
   lifted any hold. A quote is attributed to its source. A prediction is
   attributed to the responder. Neither gives consent or changes a grant.
6. Never put transport events in a conversation, timeline, session inbox or
   wake batch. A tool can consume a result in its current turn. A later result
   is available in Activity or by explicit retrieval during an independently
   started turn. Persist no raw peer tool payloads in item history, logs,
   search, metrics, crash reports or pushes. Use request references for
   authorized rendering and enforce the same purge and expiry on every copy.
7. No session waits for a lookup. Return promptly with facts, unavailable or
   a receipt and expiry. Continue unrelated work. When an action needs a
   decision and the answer is absent, keep the action with its owner through
   the original visible need and one deduplicated push. A lookup never claims,
   hides or extends an existing need. No deadline supplies consent. A reply
   cannot open another request, create a watch, write memory or start a turn.

## T-01 · Store and attribution

About 1,300 lines including tests. First range. New `internal/peer/request.go`,
`schema.go`, `store.go` and corresponding tests. New `internal/store/peer.go`
adapts the server database. Keep the provisional schema in the new package,
apply it in tests and append it once to the release migration at integration.
Use the store's immediate transactions (`internal/store/sqlite.go:35-62`),
`newID("prq")` (`internal/store/id.go:16-28`), membership snapshot
(`internal/store/workspace_access.go:49-79`), `RoleIn`
(`internal/permissions/permissions.go:95-117`) and `addAudit` in the
same transaction (`internal/store/audit.go:99-110`). No second database.

The wire takes workspace, recipient, kind, subject, topic, optional note and
a required idempotency key. Accept one exact JSON object. Reject unknown or
duplicate fields, malformed UTF-8, empty or mismatched identifiers, extra
values and self requests. Bound the key as in `internal/protocol/coord.go:73-74`.
Only server-resolved subject references may be shown to B. Treat any supplied
path, branch, slug or tag as team text until matched to an allowed shared
value. Never transmit a key. Hash the canonical typed payload including
workspace and recipient, excluding the key, actor, clock and turn.

| Table | Fields and invariants |
| --- | --- |
| `peer_request` | `id` PK, `workspace_id,from_member,to_member,origin,kind,subject,topic_tag,note,idempotency_key,payload_hash,state,answered_by,created_at,closed_at`. Unique sender and key. Subject ≤1,024 encoded bytes, tag 1–64 ASCII lowercase letters, digits or hyphens. Note ≤280 bytes only for `ask_person,fyi,why,prefers,doing`. Store requested and effective kind separately on conversion. |
| `peer_answer` | One per request, `answer_kind,facts,cites,observed_at`. Typed JSON up to 4,096 bytes, at most five references with kind, target and version or head. Check each against this request's reads. |
| `peer_read` | Ordered rows with request, method, target, version, as_member, at. Each observation records its effective reader. Keep a reverse index on source and version for purge. |
| `peer_hold` | ID, unique request, owner_member, asker_member, workspace, typed target, created_at, until, state, lifted_by. Active, lifted or expired. Enforce the 24-hour ceiling in storage. |

Bind children to their parent by foreign key with cascade. Use server UTC
nanoseconds and conditional transitions. Begin pending. End once as answered,
unavailable or expired, or move to passed_to_person then person_answered,
declined, unavailable or expired. T-06 and T-12 add their intermediate states.
Only a method-specific writer chooses actor and result. Audit each transition
by request ID with actor, method, approval and time. Keep question text,
recipient details, tags and citations out of the general audit. Roll back
on any recording error. Never expose data before commit.

Read the sender/key row first under the write lock, as in
`internal/store/coord.go:286-311`. Reject a changed payload. Same payload
returns the original receipt subject to fresh authorization, never a second
effect. Record unsuccessful requests against A alone where B cannot
participate, with a uniform result and no B-facing event. Delete the exchange
and dependencies after 30 days, including on startup and with switches off.
Enforce expiry on reads even before cleanup. Keep only the text-free audit
under its own retention. Delete scoped data on workspace or member deletion.

Start with `TestPeerSenderFromBinding`, `TestPeerClosedPayload`,
`TestPeerConcurrentRetryHasOneEffect`, `TestPeerKeyBindsPayload`,
`TestPeerAuditFailureRollsBack`, `TestPeerReceiptsRequireCurrentAccess`,
`TestPeerTerminalStateIsFinal`, `TestPeerExpiryWithSwitchOff`,
`TestPeerNeverUsedHasNoEffects`. T-08 supplies the real socket test.

### Request and response shapes

The request is a flat object with `workspace_id, to_member, kind, subject,
topic_tag, note?, idempotency_key`. Only `subject` nests. One of these
forms is valid. Names refer to fields, with `number` a positive integer.

| Subject | Allowed kinds |
| --- | --- |
| `{run_id}` | working_on, owner_of, may_i |
| `{run_id, repository, number}` | status, may_i |
| `{path}` | working_on |
| `{branch}` | working_on, may_i |
| session or PR above with `until` as a future UTC instant | hold |
| any one subject above without `until`, or `{}` for topic alone | decision, preference, why, prefers, doing, ask_person, fyi |

A receipt carries `request_id, state, expires_at?`. A result adds
`answered_by, answer_kind, facts, cites, observed_at` only when authorized.
Each citation names a method and exact observed reference. A person reply
uses the signed answer record. A hold uses its own ID. Both are displayed
as such. A missing result never includes a reason, recipient state or
recipient-dependent timestamp. Any later action requires its
own independently authorized command.

Use a five-second deadline on synchronous work, with the shorter two-second
limit for work projections. Cancellation rolls back an uncommitted attempt.
An already committed pending receipt has an absolute deadline in the row.
On expiry a reader returns the terminal fallback even before cleanup.
Startup and periodic reconciliation close abandoned reservations.
Test `TestPeerEveryPendingStateHasAFallback` stops the server before and
after each transition and advances the clock with workers stopped.

### Admission requirements

* Keep the transition audit personal, with workspace empty and only an opaque
  request ID. Apply this to automatic call auditing too. Workspace admins
  see aggregates only. Test `TestPeerAuditHiddenFromWorkspaceAdmin`.
* A revoked answer stays terminal. Delete its body. Project the original
  and all references as unavailable, with no new work, even after rejoining.
  Test `TestPeerRevokedAnswerReplaysUnavailable`.
* Require `origin` as the authenticated turn ID. Add nullable `reuse_of`
  referencing the original with cascade, `recipient_visible` false until a
  permitted exchange, and `expires_at` for pending work. Preserve the hit's
  own ID on retry. Test `TestPeerCacheHitRowFollowsOriginalPurge`.
* Reject only malformed inputs, self, key conflict and sender errors before
  admission. Every syntactically valid but unavailable recipient gives the
  charged, indistinguishable result. Test `TestPeerRecipientStateNeverChangesError`.

## T-02 Work facts as the asker

High risk, about 1,350 lines including tests. Start beside T-01 on its types and SQLite fixture.
Own `internal/peer/work/work.go` and `work_test.go`. Add the controller adapter in
`internal/sshd/peer_work.go` at T-08 integration. T-03 and T-04 supply the two inputs to `may_i`.

Use only the following projections. A is the asker, B owns the work. The server chooses the
method and derives every reference from rows it can show A. The same code serves T-12.

| Kind and subject | Method and source | Facts allowed out |
|---|---|---|
| `working_on` session or branch | `run.list`, filtered by reach at `internal/sshd/run_list.go:74-90`, live status per `internal/store/runs.go:287-315` | Matching live session IDs and status enums, up to five, with observation time |
| `working_on` path | As above, then `workspace.timeline` restricted to each session's newest primary `run.diff` (`internal/sshd/timeline.go:39-56`, `internal/events/event.go:384-393,418-423`, index `internal/store/migrate.go:3286-3289`) | Same, with the snapshot time. Match a path exactly or under a slash boundary. Omit uncertain snapshots. Never return paths or event text |
| `owner_of` session | `run.get` (`internal/sshd/handlers.go:513-536,600-605`) | Session ID, owner ID and current controller ID if present, as of the lease sample |
| `status` PR | `run.get` recorded PRs (`internal/sshd/handlers.go:522-536`, `internal/store/insights.go:265-289`) | Exact session, repository and number, state enum and checked time. Cite the head only with an exact shared head observation. A recorded status is dated and advisory |
| `may_i` session, PR or branch | Resolve through the above list, then T-04 target restriction and T-03's matching shareable policy | Held flag and whole allowed quotes. No holder identity, authorization or action |

1. Reserve in a short T-01 write. Check participation and require collaborator or admin in the workspace for both. Resolve each current member
   with active, approved identity and current scope (`internal/sshd/errors.go:43-55`,
   `internal/store/sqlite.go:708-725`, `internal/store/workspace_access.go:49-79`).
   Require the named workspace, B’s ownership of the session, and `permissions.Check(View, actor, target)`
   for both with every extra repository in `Target.Extra` (`internal/permissions/permissions.go:119-132,158-195`,
   `internal/sshd/workspace_scope.go:69-91`). Use `visible_runs` and `run_repos`
   (`internal/store/migrate.go:2804,1933-1945`). For a PR bind its primary repository,
   number and session together. No forge, checkout or member account access.
2. Filter before counts, limits or content. Use the timeline's visibility and reach predicates
   (`internal/events/stream.go:134-143,171-205`) and the path validator
   (`internal/gitengine/files.go:65-85`) with a nonempty input. Compare exact branch strings.
   Emit only positively established matches. No match, ambiguous policy target, unknown
   state or stale snapshot yields `unavailable`. Read at most 20 visible candidates in stable ID
   order for a path lookup and label positive results as samples. Finish within two seconds or
   return `unavailable`, with no waiter.
3. Append `peer_read(method,target,as_member=A,at)` for every logical read, including empty
   results. Commit before output. Use a read-only snapshot outside the writer for work data. For the in-memory lease, reserve the read after access
   checks, sample `Control.Status` outside SQLite (`internal/control/lease.go:659-677,731-733`),
   then recheck and finish all methods under a second short write transaction. Verify current source identities and revisions without decoding payloads under the write lock. On restart expire unfinished reads.
   Recheck every source before delivery, reuse and Activity. Keep inaccessible references
   and read counts out of the other side's view.

Tests first. `TestWorkReadsDoNotHoldWriteLock`, `TestWorkRefusesViewerParticipant`, `TestWorkMatchesAskerViewIncludingExtras`, `TestWorkProjectsOnlyTypedFacts`,
`TestWorkingOnUsesLatestPrimaryDiffAndPathBoundary`, `TestStatusBindsRecordedRepoRunAndNumber`,
`TestOwnerSampleRechecksHandoffAndAccess`, `TestEveryWorkReadCommitsBeforeReturn`,
`TestWorkDeadlineAndRestartLeaveNoWait`, `TestMayIIsAdviceOnly`.

## T-03 Shared memory and preview · high · 1,300 lines

After T-01, T-02, T-07 and M1 (M-02, M-05, M-06, M-08). One builder owns
`internal/peer/shared.go`, `internal/store/peer_memory.go`, M's
`assistant_memory_share.go` and `assistant_memory_forget.go`. Another owns
`internal/{protocol,sshd}/peer_preview.go`, `web/src/lib/api-peer-preview.ts`
and `web/src/routes/settings/{memory-share,peer-preview}.tsx`.

- Bind B and workspace to the admitted request. Use M-02's
  `SharedMemoryEntries` through a transaction form with `AudienceTeammate`.
  Check both still reach the workspace, both still participate and all relevant
  switches and mute settings allow this read. Require memory on, no temporary
  chat, B's exact workspace, `shareable`, active, in date, end event still
  pending if set, `NeverShareable` clear. Exclude rule entries. A body edit,
  scope change or restore starts at `mine` for a shareable kind. Only B's
  device can share that version. Filter before matching, ranking or limiting.
- Match the topic to the exact slug or a verified session subject to the entry's
  session source. Use decisions for `decision`, context and procedures for
  `preference` and branch policy, and matching eligible notes for `why`,
  `prefers`, `doing`. For server decisions and preferences also search live
  workspace team notes by kind (including conventions), topic or path, as A,
  restricted to workspace scope, B as author and visible to both. Reuse the reach-filtered search
  (`internal/memory/memory.go:432-451`) and author/source fields
  (`internal/protocol/memory.go:53-82`). Keep team notes out of T-12.
- Newest first, id breaks ties. Return only whole inert quotes that fit the
  serialized 4 KiB facts and five citations. Each has body, date, source kind,
  writer kind and id@version (team note id and update time). Omit reason,
  source ref, links, header, history, file list and counts. Apply the lower of
  team and source trust. No deliverable quote gives the common `unavailable`
  for a quote-only lookup. Record each search and each quote returned, with
  the identity used. No match detail in the public read log.
- B's signed-in device calls `assistant.memory.peer_preview{workspace_id,id,expected_version}`.
  Use the identical projection and size test beside M-08's share control.
  Show B exactly the quote an eligible teammate can receive, or its absence.
  No target member parameter, model, push, lookup charge or audit as a teammate.
- In the same transaction as an unshare, change, expiry, removal or M-06 purge
  (every lineage id, tombstone replay included), revoke dependent requests,
  delete their answers and invalidate pending replies. Index `peer_read(method,target,version)`.
  Include every responder input even when omitted from the final citations
  and every reuse. Apply the same transaction rule to team notes on edit,
  supersede, deletion, bulk removal by run and run deletion, including
  cascades (`internal/store/memory.go:275,698,725,751`).
  Test `TestTeamNoteDeletePurgesStoredQuotes`. Run cleanup with T off. Recheck all dependencies on answer
  commit and each delivery, including Activity and same-key retries. A changed
  source yields no text. Text already delivered cannot be recalled.

Tests include `TestPeerSharedWorkspaceMatrix`, `TestTeamQuoteRequiresBothReaders`,
`TestWholeQuoteAndPreviewMatch`, `TestChangedBodyNeedsNewShare`,
`TestUnshareRacingReplyAndReplay`, `TestForgetPurgesEveryDerivedAnswerWithTeamOff`,
`TestSharedReadDeadlineReturnsUnavailable`, `peer-preview.spec.ts`.

## T-04 Holds on autonomous actions

High risk, about 1,150 lines after T-02, C-17 and C-19. Own `internal/peer/hold.go`,
`internal/grant/peer_hold.go`, `internal/sshd/peer_hold.go`, `internal/assistant/standing/peer_hold.go`,
`web/src/components/assistant/peer-hold.tsx` and matching tests. Connect to C2's final
steer and merge checks and the session header once those parts land.

- Require an explicit typed hold request, including for a responder proposal. A repeat after a person approves uses a dedicated versioned hold decision, separate from a free-text reply. The server alone
  decides. Under T-01 admission verify a live B-owned session or a B-owned open PR in this
  workspace. Resolve aliases to the same target keys, session ID and canonical repository
  plus number for its PR. A session hold covers its PRs and a PR hold covers steering its
  session on that work. No other member's work changes. Record the responsible server,
  requester A and owner B. Never attribute agreement to B.
- Atomically check conflicting active holds and admitted actions, then write the hold and
  audit. One per asker and target in a rolling seven days, including lifted holds. Another
  requires B's signed device tap on T-05’s device-only decision surface. Expire at the requested future time within
  24 hours. An optional earlier end is a typed A-owned PR in the same workspace observed
  merged through T-02. A missing observation never extends the deadline.
- Serialize hold admission with C2's final action reservation on the same keys. An action
  already reserved prevents a new hold until settled. Every autonomous attempt, including
  parked retries, checks `active && now < until` immediately before reservation. While held,
  skip the autonomous action. Never pause a session or prevent B's own action. Show B the
  reason, expiry and **Lift** on the header and in the brief. No push on creation.
- Lift by B's signed device even with the Assistant off, or end on handoff, loss of eligibility
  or disablement. Persist end time and actor once. Reconcile at startup and on a 15-second
  tick. An end triggers fresh evaluation of deferred work with all C2 checks, never replay.
  If a decision blocks progress, release one actionable push to B through C-07 immediately.
  Existing needs retain their deadlines.

Tests first. `TestHoldOwnerAliasesAndRollingWeek`, `TestHoldRaceWithFinalActionReservation`,
`TestHoldAppliesOnlyToAutonomousMergeAndSteer`, `TestHoldLiftRequiresOwnerDevice`,
`TestHoldRestartExpiresAndRechecksWork`, `TestHoldEndsOnHandoffOrDisable`,
`TestHoldNeverHidesABlockingNeed`, `peer-hold.spec.ts` covers both widths.

## T-05 A question for the person · high · 1,900 lines

After T-01, T-07, M2's M-12 and the person-device check. Store builder owns
`internal/peer/person.go`, `internal/store/peer_question.go` and
`internal/sshd/{question_answer_own,attention_proposals}.go`. Delivery builder
owns `internal/push/peer_question.go` and `internal/protocol/peer_question.go`.
Client builder owns `web/src/components/focus/{proposals.ts,member-decision.tsx}`
and `cmd/aether/answer.go`.

- Explicit `ask_person` reaches a participating B even with B's Assistant off.
  Apply mute, lookup and workspace switches. Convert **Ask me each time** before
  any work or memory read, hold, FYI delivery or model reservation. Retain the
  original typed question. The person's answer runs no action. Enforce the
  human quota on both paths. Return immediately to A with the request id,
  state and expiry. Neither session nor turn waits.
- Add nullable unique `question_id` and push state to `peer_request`. One
  transaction enters `passed_to_person`, inserts M-12's `questions` row
  (owner B, source `member`, run and deadline NULL, key `peer:<request id>`,
  version 1, in person, soon, no default), writes audit and queues push.
  Keep text generic on that row. Resolve note, sender, subject and expiry
  only for B's app or CLI from the live request. Keep words out of search,
  assistant prompts, event bodies, logs and push payloads.
- Emit one recipient-only change. Route this source exclusively through the
  pending push record. Send immediately via `Deliver` with `QuestionLink`
  (`internal/push/deliver.go:28-68`, `internal/push/need.go:179`), topic
  `decision:<question id>`. Retry transient failures under that same tag
  within a minute, recover pending sends on startup, clear on close. One
  logical notification per question. Keep the row visible and show B the real
  delivery error on failure. The push opens `ask:member` directly. One tap
  sends a fixed acknowledgement, declines or mutes. **Reply** accepts custom
  words. No lock-screen answer. Older clients get M-11b's update row.
- Branch inside M-12's owner-only `question.answer` after its device checks.
  Accept exactly one fixed option or words fitting the answer envelope. Check
  both participants, workspace, open version and expiry in the closing write.
  Compare key and payload on retries. Commit both rows, person actor B,
  connection device, door, reply, audit and any mute together. A sees
  `person_answered` with team text or `declined` (also on mute or dismiss).
  No raw device id or mute reason reaches A. No action, wake, mail or memory.
  Exclude member questions from W-14 picks and C-06 grant passes.
  Test `TestPeerQuestionAlwaysNeedsRecipientDevice`.
- At creation + 72 h mark `expired` and withdraw the question, with no answer.
  Enforce on reads and writes, sweep each minute and at startup. Access loss
  or participation ending withdraws immediately with `unavailable`. A reads
  outcomes on demand. Neither side needs another turn to close the record.

Tests include `TestOnlyRecipientDeviceAnswersMemberQuestion`,
`TestAssistantOffParticipantGetsOneQuestionNeverUserGetsNone`,
`TestAskEachTimePrecedesReadsAndChargesHumanQuota`,
`TestMemberQuestionPushSurvivesRestartAndSessionsContinue`,
`TestNoDeviceLeavesQuestionVisibleUntilExpiry`,
`TestReplyMuteExpiryRaceHasOneActor`, `TestMemberRequestWordsStayOutOfSearchAndWakes`,
`member-decision.mobile.spec.ts` (push to one-tap answer, replay, stale link).

## T-06 · FYI

About 420 lines. After T-01/07 and W-11. Add `internal/peer/fyi.go`,
`internal/store/peer_fyi.go`, `internal/assistant/standing/peer.go` and
`internal/sshd/peer_fyi.go`. Store one open FYI per asker with a 24-hour
expiry. Follow the note rules and human conversion before storing. B's brief
gets an integer count only. B can open it in Activity. B's Assistant can
retrieve it only through T-08, at team level or lower. First authorized open
marks read and closes once, with no acknowledgement sent. Revoke or expire
on the same clock and sweep as T-05. No wait or push. Test
`TestFYICountOnlyUntilAuthorizedRead`, `TestFYIOneOpenAcrossWorkspaces`,
`TestFYIExpiresWithoutWakeOrWait`.

## T-07 · Limits and reuse

About 700 lines, after T-02. Build `internal/peer/limits.go` and
`limits_test.go` concurrently with work projections once T-01's row shape
is fixed. Index by sender and creation time, sender and origin, ordered pair
and topic, and sender and payload hash. Serialize counting and insertion
in T-01's write transaction. Use rolling windows across workspaces, the
server clock, and an exclusive lower bound. An identical key is a retry.

* Admit three requests per authenticated turn, 30 per asker in 24 hours,
  ten per ordered pair in 24 hours. Charge fresh keys including misses
  and cache hits. Limit effective human asks to five per pair in 24 hours.
  Keep denials uniform. Track limits without depending on a recipient's
  enrollment, sign-in or share state.
* Permit one outstanding request per unordered pair and topic, including
  human requests, and one open FYI per asker. Apply a 30-minute cooldown
  in both directions from admission. Count reverse rows only where the exchange is visible to the new asker. Keep human quotas directional. Expire overdue rows before counting.
  Return immediately on any bound. Never schedule a retry.
* Before cooldown, allow a read-only repeat of an identical successful
  lookup under a fresh key for less than ten minutes from the original
  observation. Match the full payload, asker, recipient and workspace.
  Recheck eligibility, revisions, all reads and scope. A hit points to the
  original, never extends its life or resends a note. No human, FYI or
  hold reuse. Missing, stale or purged evidence yields no cached text.
  Replays cannot prolong the cooldown. No forwarding or reply-triggered work.

Tests include `TestPeerRollingLimits` (4th, 31st, 11th and 6th, boundary times,
parallel writers and restart), `TestPeerTopicBoundIgnoresRequestsHiddenFromAsker`, `TestPeerTopicBothDirections`,
`TestPeerCacheScopeAndOriginalClock`, `TestPeerCacheRechecksAllSources`,
`TestPeerLimitReturnsWithoutWaiting`, `TestPeerReplyEndsChain`.

## T-08 · One Assistant tool

About 850 lines. After S1/S3/S8, W-17, M-05 and T-07/09. Add
`internal/protocol/peer.go`, `internal/ops/peer.go`, the S1 row in
`peer.go`, `internal/assistant/peer.go` and S8's `peer.md`.
Use the socket dispatch point (`internal/assistant/tools/tools.go:238-276`).
One `peer` operation within 1,500 additional tool bytes. Disjoint shapes
for request (T-01), result by request ID (A only) and FYI read (B only).
No cross-member list tool. Read ordinary shared work first. A watch belongs
to A. Commitments go to a person. Display final facts, never the traffic.

* Apply W-17 and M before any grant. Bind a card to sender, workspace,
  recipient, payload, turn and expiry, then repeat current policy checks on
  execution. Only person/server contexts can send free text alone. Treat
  notes, unmatched tags and path or branch strings as such. A private read
  forces a device card for words. Team/outside contexts require a card
  even for a typed cross-member request. Park in a wake, surface the one
  decision with its push immediately, expire after ten minutes or the
  original deadline if sooner. Only the sender's signed-in device approves.
* Resolve known subject IDs against live shared data. Reject arbitrary
  methods, new fields and mixed variants. Never expose another member's
  server error. Bound a synchronous invocation to five seconds. On timeout
  give the same unavailable result, with no orphan pending work. Server facts
  lower as server, quotes, notes, replies and synthesized text as team or
  lower. Persist the drop before release. Forbid additional requests driven
  by a reply, including on the same origin. A result poll is a read only.

Tests include `TestPeerSocketBindsTurnAndMember`, `TestPeerCardBindsWholeRequest`,
`TestPeerTextAudienceMatrix`, `TestPeerDropPrecedesResult`,
`TestPeerReceiptIsNotAuthority`, `TestPeerCardVisibleUntilDeadline`,
`TestPeerCallDeadlineLeavesNoWait`, `TestPeerSchemaBudget`.

## T-09 · Activity and controls

About 2,300 lines. After T-02/07 and W-15. Store and protocol builder
owns `internal/{store,sshd,protocol}/peer_activity.go` and
`internal/peer/policy.go`. UI builder owns `web/src/lib/api-peer.ts`,
`web/src/routes/activity/between-assistants.tsx` and
`web/src/routes/settings/assistant-team.tsx` after S5/6/7.

* Store member policy by member and workspace (enrolled time, mode
  automatic/ask/off, responder opt-in, revision), workspace enabled and
  revision, and mute by recipient and asker. Default automatic for personal
  setup participants only. Default responder off. Require the member's
  device, expected revision and active scope for changes. Mute covers all
  workspaces. Restrict workspace writes to a current workspace admin.
  Audit without content. Revoke open work, cached delivery, proposals and
  notices on policy loss. Effective off blocks new traffic. Keep prior
  history inspectable by participants with live scope and source rights,
  even with the Assistant UI off. Keep Lift available.
* Device-only list and detail recheck both parties and workspace per page.
  Cursor by time and ID. Each side sees the sender, actor, typed question,
  time, answer, citations, authorized read receipts, hold, state and reported
  exchange cost. For unavailable show A just their request and the common
  outcome, with no details of B's reads or eligibility. Exclude other members,
  admins acting as observers, shared feeds, connectors, exports and search.
  Use inert text, no link previews, and discard local data on scope change.
* Workspace admins get enabled and aggregate counts for that workspace.
  No subjects, text, drill-through or member-pair breakdown. T-11 owns
  settings summaries. Keep mute, off and ask controls next to their scope.

Tests include `TestActivityOnlyCurrentParticipants`, `TestPeerUnavailableViewsMatch`,
`TestPeerRevocationClosesPendingWork`, `TestPeerWorkspaceAdminCountsOnly`,
`TestPeerControlsRequireDeviceAndRevision`, `between-assistants.spec.ts`
(desktop, 360 and 430 px, dark, pagination and switches).

## T-10 A share suggestion for B · high · 460 lines

After T-03, alongside T-05. Owns `internal/peer/suggest.go`,
`internal/sshd/peer_suggest.go` and `web/src/components/assistant/peer-suggestion.tsx`.
After a permitted quote search closes empty, B's own brief can check the same
workspace and exact slug for an active `mine` entry eligible under T-03 except
for share. Match metadata only. Check eligibility again before matching.
Add owner-only nullable match id, version and disposition to `peer_request`.
Coalesce by B, entry and version. Show only in B's signed-in app, with the
exact proposed quote and workspace. No model input, push, automatic retry or
wait. A has already received the same `unavailable` whatever B sees or taps.
**Share it** calls M-02's version-checked `SetMemoryShare` as B for future
requests. **Not this one** dismisses that version. Clear on change or purge.

Tests include `TestSuggestionOnlyForEligibleMine`, `TestSuggestionInvisibleToAskerAndResponder`,
`TestShareSuggestionChecksDeviceAndVersion`, `TestSuggestionNeverWaitsOrReplays`.

## T-11 Workspace admin view

High risk, about 650 lines after C-14 and T-09's settings protocol. Own
`internal/{protocol,sshd,store}/peer_admin.go`, `web/src/lib/peer-admin.ts`,
`web/src/routes/settings/peer-admin.tsx` and their tests. Add a read-only table to C-14.

`peer.admin.settings({workspace_id,after_member_id})` returns up to 50 rows in member ID
order with a continuation. Each row holds member ID, effective level, autonomous merge
setting, workspace limits, workspace lookup policy and workspace responder ceiling. Compute from the
workspace cap, eligible grant, Pause and T-09 switches in one snapshot. The authority
fields are defined at `internal/store/delegate_grant.go:78-94,108-136`. Return only
workspace-effective values for current participants. Omit personal lookup mode,
participation diagnostics, sign-in and personal responder choice even when
the asker administers the workspace. Test `TestPeerAdminViewOmitsMemberLookupMode`. No rules, reasons, account details,
mute lists, request IDs, content, other workspaces or global usage.

Require a person's signed device and `permissions.WorkspaceAdmin` on every page
(`internal/sshd/grant.go:30-47`, `internal/permissions/permissions.go:97-110,158-186`).
Derive the workspace roster from current reach. Drop loaded rows when the viewer or
workspace changes or access ends. Counts stay in T-09. Tests first.
`TestPeerAdminRechecksWorkspaceRoleEveryPage`, `TestPeerAdminOnlyWorkspaceSettings`,
`TestPeerAdminExcludesNonparticipants`, `peer-admin.spec.ts` verifies switching workspaces
and the phone view.

## T-12 A short-lived responder

**Order and ownership.** After T-02, T-03, T-07, W-01/02/04/10/17 and M-05.
One builder owns `internal/peer/responder.go`, `internal/store/peer_responder.go`,
`internal/server/peer_responder.go` and their tests. In parallel a second owns
`internal/assistant/{oneoff,responder,queue}.go`, `internal/scheduler/assistant_responder.go`,
`internal/harness/responder.go` and `internal/server/peer_responder_integration_test.go`.
T-09 owns the settings and budget display. T-04 owns hold admission. Estimate 3,250 lines
including about 1,550 tests and proof. High risk. Prove the adapter limits first.

**Admission.** Only `why`, `prefers`, `doing`. Check T-01 eligibility and T-09 policy before
any work or memory query. T-03 supplies matching whole shareable entries for this workspace.
For `doing`, T-02 can also supply matching work facts as A. Search and record only permitted
rows. Without eligible evidence return the common `unavailable` immediately, including in
Activity. No queue, prompt, usage, pending marker or count of private matches. With
T-15 or B's model choice off, or an unsupported model, give the permitted server quotes
only. Never change B's model or account. B's signed-in device enables spending separately.

**Queue and deadlines.** Add to `peer_request` a responder phase
(`queued | starting | running | ended`), queue and run deadlines, exec identity, start,
send and end times, optional token counts and USD, and a brief flag. A partial unique
index on B covers starting and running. Return the request id and deadline at once.
A can continue without the answer and use T-08 to retrieve it on an existing turn.
No session wait, held push, new turn, email, conversation item or forwarding.
The worker takes oldest first per B after people's prompts and due wakes, on change or
every 15 seconds. At ten minutes from admission a queued request expires.
Check the deadline on every read and transition, even during recovery. Use W-02's
`RunOneOff` with `OneOffResponder`, request id as Ref, a fresh session, and a two-minute
deadline including startup. B's prompt preempts a running responder and goes through
W-02's immediate advance. Show W-02's end time and Stop during shutdown. A failed
teardown fences the sandbox and surfaces the error on B's pending prompt.

**Atomicity.** Register cancellation before checking eligibility. Check again at claim,
immediately before dispatch, on each tool, before saving and before delivering results.
Serialize revocations with these operations. Off, pause, revoke, mute, leaving, loss of
sign-in or access and evidence withdrawal cancel affected work. Claim and charge
W-04's ledger in one write transaction, kind `responder`, ref request id, B's rolling
24-hour limit 20 across all workspaces, subject to B's lower ceiling and workspace
and live capacity. Busy before launch returns to queued with the original deadline and
a refund. Refund only provably unsent starts. Record W-02 Started and Sent callbacks.
A restart stops each starting or running exec before new work, even with an empty identity.
Keep uncertain charges and never repeat a prompt. Timeout, budget exhaustion, cancellation,
interruption or failed start ends `unavailable`. Check deadlines independently of worker
progress. Preserve an already committed reply under T-03's revocation rules.

**Isolation.** Use W-01's restricted network and Claude tool options. Select a fresh
mount plan in W-02 under its exclusive slot. Give the adapter a disposable home with
only B's verified agent sign-in bound for the agent, the pinned install, fixed instructions,
policy, one-off and egress sockets. Exclude the conversation home and ready sandbox,
session files, standing block, MEMORY.md, rules, history and page context. Add a kind-specific
log policy to W-02 in T-12. Use an ephemeral item log outside the Assistant
directory and every history and search path. Test `TestResponderLeavesNoItemLog`
on clean exit, timeout, kill and restart. Remove the home, log and
container on every exit and sweep on restart. No raw stdout, ACP reply, diagnostic
text or account metadata enters the answer. Bind the listener to the request, A, B and
workspace from the row. Extend W-17's context kind with `responder`, keyed by request id,
initial level `team`. Encode the subject, tag, kind and optional 280-byte note as untrusted
data. Only these methods exist on that listener. Deny agent permission and input requests.

| Method | Contract |
|---|---|
| `peer.shared` | No caller-selected owner, workspace or query. Return T-03's matching projection, each entry with an opaque receipt. |
| `peer.work` | No parameters. T-02's typed result as A for this subject and its receipt. |
| `peer.reply` | One of `answer`, `unavailable`, `ask_person`, with receipts, optional prose for an answer, and optional hold and brief proposals. |

Allow each read once. Issue a receipt only after recording the read in `peer_read` with
the request, principal, target, version or head, and time. Cap all evidence at five
references. Serialize calls. Accept one answer of at most 4 KiB with nonempty receipts
from this execution. Check every read again, bind **all** evidence to purge and replay
even if omitted by the model, and reject stale evidence. Commit the reply, attribution,
read dependencies and audit together. End the process on reply. A receives plain text
labelled as B's Assistant's synthesis at `team` or lower. No grant, promise or consent.
`ask_person` is advice only. T-05 requires a separate authorized human request.
Only a target and duration explicitly requested by A may go to T-04 for its independent
decision. The three responder kinds carry no hold authority. Any hold proposal
therefore remains advice until a separate typed request is admitted. A brief proposal becomes a server-written count for B.

**Token and cost proof.** Require a pinned adapter with an enforceable model-call
limit and output ceiling. Proposed cap 3 model calls of 1,024 generated tokens each,
including thinking, auxiliary calls and retries. Set these bounds on the adapter's
model request loop and verify each outbound generation limit and attempt count. Bound Cloudfield input separately to
16 KiB total including tools, instructions and results. Prove the pin against W-01's
recording mock, including retry and continuation, before adding it to the supported list.
Require the adapter to bound every attempt before transmission. Leave CONNECT opaque.
Turn-end usage supplies measurement (`internal/acphost/conn.go:392-417`,
`internal/acphost/spend.go:10-19`). Show reported cost per successful exchange to both,
unknown when absent. Only B sees aggregate usage and limits. Keep thresholds quiet.

**Tests and private proof.** `TestResponderNeedsVisibleEvidence`, `TestResponderUsesOnlyThreeTools`,
`TestResponderModelInputsContainOnlySharedFacts` (markers across mounts, prompts, errors,
logs, restart and subsequent conversations), `TestResponderReceiptsBelongToThisExecution`,
`TestEveryResponderReadParticipatesInPurge`, `TestResponderNeverCommitsForMember`,
`TestResponderRevocationAtEveryBoundary`, `TestResponderYieldsToPromptsAndWakes`,
`TestResponderQueueExpiresWithoutBlockingEitherMember`, `TestResponderStopsAtTwoMinutes`,
`TestPromptAdvancesOnResponderStopOrShowsTeardownError`,
`TestResponderRestartNeverRepeatsPrompt`, `TestResponderTwentiethChargeIsAtomic`,
`TestResponderAdapterBoundsEveryAttempt`. Run with two made-up members and a mock vendor.
Record every model call, cost source and sample size. Include requests to approve, merge
and promise, substituted receipt ids, changed sharing, a busy member and the 21st run.
A synthetic price exercises accounting only. T-15 requires measured cost before switch-on.

## T-13 · Acceptance and release order

About 1,100 lines. Add `internal/server/peer_integration_test.go`,
`internal/assistant/eval/testdata/peer.json`, `web/e2e/assistant-team.spec.ts`,
`docs/assistant-team.md`, its link in `docs/README.md` and retention in
`docs/privacy.md`. Reuse the R1 scripted Assistant and fake forge. Run
`TestTwoMembersNoInterruptions` on a private instance with made-up
member-a and member-b, separate devices, fake pushes and a stepped clock.

1. With both options off, then with B never enrolled, compare sessions,
   board and needs with baseline. Assert zero responder reads, runs and pushes.
2. Enroll both. Get cited visible work, inspect both sides, zero notices.
   Compare unavailable results for private, unshared, wrong workspace,
   signed-out and muted cases. Unshare during reply and replay. Check the
   preview, audit, history, search, logs, caches and per-member cost.
3. Cross ten distinct topics over multiple turns. Refuse number eleven.
   Race two holds, block only B's autonomous action and lift as B.
4. Turn off B's Assistant. Send one explicit question. Restart, open the
   one push, reply once, inspect both views. Repeat with no device, expiry,
   mute and lost access. Verify ordinary work continued throughout.
5. Run T-12's separate proof, the combined instructions eval with scripted
   inputs and the mobile flows. Record the exact build, timing, counts,
   outcomes and cost source. Verify release defaults again.

### Builders and review

One integration branch and one draft release PR. Ranges are ordered by
dependency, with failing tests first for cross-member reads, refusals and
actor records. T-01 owns the schema. T-02 and T-07 write separate files
against its contract in parallel. Integrate 01 → 02 → 07. Register no
surface during this stage.

Next take the option fields and T-09 policy, then split work by files.
Run memory and suggestion (03 → 10), person delivery (05), brief (06),
tool (08), settings and Activity (09 → 11) in parallel after their stated
dependencies. T-12's adapter proof can overlap the UI. Integrate its queue
after W and M. T-04 follows C2. One integrator owns shared registration,
migration, switches and guide. Consolidate schema in the final commit
according to `internal/store/migrate.go:16-19,3653-3655`. Release after C2.

Give each range one independent Opus review and all authority, data,
concurrency or delivery ranges an independent Astra review too. Check
behavioral fixes in a second round. Review the complete release and then
run a fresh security pass. Review dark phone and desktop captures separately.
Keep the release switched off through proof, current-head CI and squash merge.

### Estimates and dependencies

| Stage | Parts | Parallel ownership |
| --- | --- | --- |
| Early package | 01, 02, 07 | Store, work projections, limits |
| Shared contracts | 14, 15, 09 policy | Integrator and policy builder |
| After W, M and Seams contracts | 03, 05, 06, 08, 09 views, 10, 12 | Memory, decisions, brief, tool, Activity, runtime |
| After C-14 | 11 | Admin view |
| After C-17 and C-19 | 04 | Holds and final action checks |
| Release | 13, final wiring of 14 and 15 | Proof, docs, migrations and review |

Treat every part except T-13 as high risk. T-06 and T-10 persist state,
and T-08 governs who can ask. The estimates include tests and docs.
Total about 17,150 lines. The largest pieces include the responder's
independent budget proof and isolation, the human question's delivery and
recovery, and per-participant history with revocable sources.

## T-14 and T-15 · Independent switches

Two high-risk ranges, about 240 and 180 lines. One builder owns
`cmd/aether-server/peer.go`, `internal/server/peer.go` and option tests.
Add server booleans `-assistant-team` and `-assistant-team-responder`, both
false. Wire fields before handlers. Verify all routes at final integration.
Require W's active context gates for Team. Require Team and W's sandbox
for the responder. Reject inconsistent startup options. Hide methods and
new controls when Team is off. Drain pending requests to unavailable on
disable, clear related questions, stop executors, expire holds, keep purge
and cleanup active. Disabling only the responder preserves server quotes.
No automatic switch-on, even after proof. Each enablement is a separate
later decision. Tests include `TestTeamSwitchMatrix`, `TestTeamOffPreservesNonparticipant`,
`TestTeamDisabledAtRestartLeavesNoPendingNeed`, `TestResponderOffUsesOnlyQuotes`.

## Review

An independent Opus review covered member data, authority and feasibility.
The requirements and named tests above include the review decisions.
The responder uses a separate log policy. Administrators see effective work
settings and workspace policy. A member’s personal lookup choices stay private.

## Wording for review

Flags identify names, data use, limits, promises and prices. Braces mark
values supplied by the server.

| Flag | Copy |
| --- | --- |
| Name | **Between Assistants** · **Team lookups** · **Preview as teammate** · **Assistant settings by member** |
| Data, promise | Your Assistant can ask about work you can see and notes a teammate shared in this workspace. You can both open the exchange here. |
| Data, limit | Cloudfield keeps exchanges for 30 days. The audit keeps a record without the text. |
| Data | **Automatic** · **Ask me each time** · **Off** · **Mute** · **Unmute** · **Allow lookups in this workspace** |
| Data, promise | Switching off lookups stops new requests. If you only turn off your Assistant, teammates can still ask you directly. |
| Data | Asked by {member}’s Assistant · Answered by {actor} · Sources · Reads · Checked at {time} · Matching sessions include {sessions}. |
| Promise | This answer grants no permission. |
| Limit | Up to 3 requests per turn, 30 in 24 hours and 10 to the same teammate. Up to 5 of those can go to the person. Wait 30 minutes before asking about the same topic again. |
| Limit | Unavailable · Expires {time} · You can keep working. |
| Data | A teammate’s Assistant can receive this note in {workspace}. / This note isn’t available to teammates’ Assistants. |
| Data | From {member}’s shared notes · {date} · {source}. Only {member} can give permission. |
| Limit, data | A whole note must fit in a 4 KiB answer. Changing its text or workspace makes it yours alone until you share it again. |
| Data, promise | Unsharing or forgetting removes saved answers that used this note. It can’t take back words already delivered. |
| Data | A teammate’s Assistant asked about {topic}. Share this note with teammates’ Assistants in {workspace} for future requests? **Share it** · **Not this one** |
| Limit | Held for {member}’s Assistant until {time}. **Lift** |
| Promise, limit | You can still merge or steer this session yourself. A hold lasts up to 24 hours. Another hold from that teammate on the same work within 7 days needs your approval. |
| Data, push | **Cloudfield** · A teammate’s Assistant has a question for you. |
| Data, limit | {member}’s Assistant asks about {subject} in {workspace}. Your reply goes to {member} and their Assistant. This request expires {date and time}. |
| Data | **Reply** · **Send** · **Decline** · **Mute** · Mute declines this request and stops further requests from {member}. |
| Promise | **I’ve seen this** sends “I’ve seen this.” This reply takes no action on your work. |
| Error | Push delivery failed. {actual error} |
| Data | {count} updates from teammates’ Assistants · **Open** |
| Name, price, data | **Use my Assistant to answer teammates** · Uses your model account to answer from notes you shared here and work the asker can see. Teammates can still get shared notes when this is off. |
| Limit | Up to 20 runs in 24 hours. Each can run for 2 minutes. A request waiting 10 minutes expires. |
| Data, promise | {member}’s Assistant summarized these sources. Only {member} can agree to a request. |
| Price | Reported cost {amount} / Cost unavailable |
| Data | Member · Level · Merge · Workspace limits · Lookups · Responder · Workspace admins can see your work settings here and activity counts. On a small team, counts may suggest who asked. They can’t open exchanges through this page. |
