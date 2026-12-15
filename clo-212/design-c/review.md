# Release C design: requirements from the review round

One review round was run on this design, limited to authority, secrets, feasibility, and
whether anything can wait unseen. It raised 39 points. 36 of them became 45 requirements,
listed below per release; four points were answered without a change. Each requirement is
one rule, listed in its part under "Requirements added before the build", and is checked by
its named test in the build. A requirement that binds several parts is listed once, under
the part that builds it; the other parts name it under "Also held here".

## C1a

| Requirement | Part | Rule | Test |
|---|---|---|---|
| R-01-1 | C-01a | Whether a run is to be confined is decided before a spare is claimed, and a marked run never takes a spare. A cold launch and a reopen set every checkout's `origin` to the endpoint before the sandbox is exposed to the agent; an idle wake that reuses the same runtime is not a sandbox start, and the mode stays what it was until the sandbox is recreated. | `internal/scheduler` `TestCarryWarmColdReopenAndIdle` |
| R-01-2 | C-01b | The confined home view hides every forge credential store on one explicit list, with one canary case per store; forge token variables, and workspace secrets whose value has a forge token shape, are emptied. | `internal/scheduler` `TestCarryHasNoForgeCredentialInTheView` (Docker and VM) |
| R-01-3 | C-01b | `origin` is the endpoint before the sandbox is exposed to the agent, on a cold launch and on a reopen; an idle wake that reuses the runtime changes nothing. | `TestCarryWarmColdReopenAndIdle` (R-01-1) |
| R-01-4 | C-01c | At every forward, creation and retry included, the server reads the forge's effective rules for the exact destination ref, patterns included; a protected destination is refused with a request to the person, and a failed read refuses that push with a retry line that counts toward three in a row. | `TestProtectedDestinationIsRefused` |
| R-01-5 | C-01c | A push whose old id is zero is accepted only when the server has proven the ref absent on the forge or has its own `carry_forwards` row for it; every forward carries a lease on the previous tip the server recorded; a first push is not a rewrite. | `TestFirstPushAndStaleOldRef` |
| R-01-6 | C-01c | The redaction of the credential in git output and fetch bodies holds across chunk boundaries and covers basic-auth base64 and URL userinfo. | `TestForwardOutputRedactsTokenAcrossChunks` |
| R-01-7 | C-01c | A push kept because only a person can publish it raises one publish request to the tree's owner at once, naming the branch and since when it has waited; one open request per run and branch, updated by later pushes. | `TestKeptBranchPublicationReachesOwner` |
| R-01-8 | C-01c | The endpoint and the forwarder take the forge base URL, the CA file and the dial map through exported, test-only constructor options; every integration test asserts the fake forge recorded every outbound request and nothing dialled another address. | `TestProofUsesOnlyFakeForge` |
| R-01-9 | C-01d | The host-side merge of a carried run's pull request runs only for a person on a signed-in device; a connector call and an Assistant call are refused at the host write itself, whatever scope they hold, until C2's merge condition exists. | `TestConnectorCannotMergeCarriedRun` (Assistant case in the same table) |
| R-01-10 | C-01d | A merge request stores the repository, pull request number, head, base, login and merge method it showed; the person's tap merges, pinned to that head, only if all still match, and otherwise withdraws the request and raises and pushes a new one. | `TestCarryMergeTapBindsShownTarget` |
| R-01-11 | C-01d | Every error and output `forgewrite` returns to a session, a log or a store is redacted of the credential in raw and encoded forms before it leaves the package. | `internal/forgewrite` `TestForgeWriteErrorsCarryNoCredential` |
| R-01-12 | C-01d | `forgewrite.Service` takes the API base URL and the HTTP transport through constructor options, and the integration tests assert the fake forge saw every request and nothing dialled another address. | `TestProofUsesOnlyFakeForge` |
| R-01-13 | C-01e | Confinement is independent of the lift: a lifted tree whose sandbox is recreated starts confined, the lift changes only the merge floor, and `carry.lift.undo` works in every mode. | `TestLiftSurvivesRebuildWithoutOpeningSandbox` |
| R-01-14 | C-01e | Mode `running` clears only when the sandbox is recreated; an idle wake that reuses the runtime is not a start. | `TestCarryWarmColdReopenAndIdle` (R-01-1) |
| R-01-15 | C-01e | A carry request appears in Needs you with its own typed options through a request adapter in the attention read, goes with its push to the member who may allow it (the tree root's owner) also while another member controls the session, and is re-sent when control changes. | `TestCarryRequestReachesAuthorizedResponder` |
| R-01-16 | C-01e | The merge request row stores the repository, pull request number, head, base, login and merge method that R-01-10 compares. | `TestCarryMergeTapBindsShownTarget` (R-01-10) |
| R-01-17 | C-01e | The request kind `publish` exists with options **Publish myself** and **Not now**, the tree's owner as recipient, and one open request per run and branch. | `TestCarryRequestReachesAuthorizedResponder` (R-01-15) |
| R-01-18 | C-01g | The fake forge serves review reads, fails the test on any review write and on any request the test did not expect, and gives a git child process the settings to reach it. | `TestProofUsesOnlyFakeForge` |

## C1b

| Requirement | Part | Rule | Test |
|---|---|---|---|
| R-02-1 | C-02 | `touches` and the other class inputs are part of every question dedup path; a repeat that adds a class raises the stored class in the same transaction, invalidates a pending pick and notifies. | `TestDifferentKeyCannotLoseTouches` |
| R-02-2 | C-02 | The class columns are backfilled before their CHECK is enforced, and the class is computed from the final row inside the question's create. | `TestUpgradeAndInheritedInPerson` |
| R-03-1 | C-03 | A lasting permission policy (an "always" reply, a launch with permission prompts allowed) is written only for a person on a signed-in device; every other actor's reply is taken once, whether or not the step option is on. | `TestConnectorCannotSetStandingPermission` |
| R-03-2 | C-03 | The floor adapter classifies from the snapshot the control admission passes it and takes no second lock. | `TestFloorAnswerUnderRealLease` |
| R-03-3 | C-03 | A prompt that does not come from a person leaves a session's needs-input and blocked report, and its push, in place, on first delivery and on a retry. | `TestInjectPreservesReportAndPersonalPush` |
| R-04-1 | C-04 | `run.kill` is always brought, and the class and floor gates run before any approval-rule shortcut. | `TestCleanKillNeverPassesByRule` |
| R-04-2 | C-04 | In `internal/class` the function is `class.Floor` and the kind constant `class.KindFloor`; the leaf takes an actor kind of its own type until W-03's `domain.Actor` lands; persisted reason codes live in the leaf package `internal/carry/reason`, which `store` may import. | `internal/class` `TestClassLeafBuildsOnMain` |
| R-05-1 | C-05 | With `assistant-carry-answers` off, no grant version a level wrote passes anything in any door; grants written before C keep the behaviour they have on `main`. | `TestOffAfterLevelSave` |
| R-05-2 | C-05 | The steps a member accepted are stored explicitly; the withheld steps are derived from them on every path (save, join, first need) before capabilities are checked. | `TestStepSwitchOldAndNewWorkspace` |
| R-05-3 | C-05 | The merge answer is stored as the member's own, is part of the effective grant on every level save and workspace join, and is removed on revoke. | `TestMergeYesSurvivesLevelReapply` |
| R-05-4 | C-05 | One settings contract: C-05 provides `assistant.level.get` and `assistant.level.set` for C-13; C-14 provides `delegate.scope.pause` and `delegate.scope.resume` for the workspace section; C-10 owns the **Turn on** control for a widening. | `TestSettingsAgainstAdvertisedMethods` |
| R-06-1 | C-06 | The pass decision's facts (mark, mode, grant version, rules, cap, Pause, controller) are read again in the same transaction as the answer write or immediately before the ACP delivery; a change ends the call as `superseded`, refunds the budget and releases the held push. | `TestTakeoverBetweenPassAndAct` |
| R-06-2 | C-06 | Conditions are dispatched by capability (seam S2), several capabilities may name one method, and every condition has the one `Recheck(ctx, facts, shown)` contract. | `TestConditionDispatchAndParkedRecheck` |
| R-07-1 | C-07 | A wake failure shown as is is the error after the same credential redaction as the forge paths. | `TestCanaryAbsentFromForgeAndWakeErrors` |
| R-07-2 | C-07 | The push path tracks what is owed per recipient, need and version, enumerates every due need on a run, and exempts a need that waits on a person from the digest. | `TestParallelNeedsRestartAndDigest` |
| R-07-3 | C-07 | A change of a member's limit, the team's bound or a ceiling re-evaluates every open hold at once. | `TestLowerLimitWhileAlreadyHeld` |
| R-08-1 | C-08 | `Marked` includes a lifted tree; a lift changes only the merge floor. | `internal/store` `TestMarkedImplementsCarryMarks` (lifted case) |
| R-08-2 | C-08 | A session is marked carried at launch only for a member with an applied level and an eligible grant; the existing-member card and **Keep current settings** carry nothing. | `TestInvitationAloneDoesNotCarry` |
| R-09-1 | C-09 | A parked or approved card persists a private snapshot (run id, class set, the facts it showed); after a restart a changed or missing fact invalidates the approval, rebuilds the card and pushes it. | `TestParkRestartControllerRebuild` |
| R-10-1 | C-10 | A widening passes only on complete positive typed evidence covering every class in the call's set; an unread or truncated fact never widens. | `TestUnknownPathCannotWiden` |
| R-12-1 | C-12 | `assistant.setup.save`, dismiss-to-default and rule removal need a verified member device. | `TestDeviceLessSetupCannotWiden` |
| R-15-1 | C-15 | The 200 decisions are counted on a cohort recorded before switch-on with a simulated switch, level and carried state and the session's actual mode; unknowns and seeded items are excluded. | `TestPreSwitchShadowCanCountWithoutActing` |
| R-15-2 | C-15 | The proof's ask carries its default; the acceptance table uses the exact walk names `TestCarryModeGateWalk` and `TestGateWalkHeldPush`; the proof fails if a named walk ran zero cases. | `TestProofManifestAndAskFixture` |

## C2

| Requirement | Part | Rule | Test |
|---|---|---|---|
| R-19-1 | C-19 | A required check pinned to an app is satisfied only by that app's result. | `TestStatusCannotSatisfyPinnedApp` |
| R-19-2 | C-19 | Product-path globs have a writer and are matched against the pull request's full head-to-base diff; an unknown or truncated diff brings the merge. | `TestProductPathOnLaterDiffPage` |
| R-19-3 | C-19 | When a merge waits only on a missing review, the server raises one review need to the person at once; a wait on checks is watched and raised when it stalls. | `TestReviewMissingWithoutAnotherEvent` |
| R-22b-1 | C-22b | The step decision's push is owed in the same transaction as the first wait and retried by a stable key until acknowledged; C2 owns the question source value and the option action. | `TestFirstStepWaitCrashAndReplay` |

C1b requirements that C2 parts also build on: R-03-3 (C-17), R-04-1 (C-21), R-05-2 (C-22b),
R-05-3 (C-22), R-06-2 (C-17 to C-19).

## Answered without a change

- Connectors and the bring list: the plan holds connectors to the floor; raised as a decision.
- The mode `fallback` stays as decided.
- An unread workflow default with a clean scan stays `confined`, as decided (ruling 5).
- The timeout default of an in-person question belongs to the decision-questions work
  (CLO-177); raised as a decision.
