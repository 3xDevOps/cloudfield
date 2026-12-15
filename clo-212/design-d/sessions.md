# Release D: session parts (D-01, D-06)

Line references are to `main` at `2fdecb1e1` unless a branch is named.
"Core" is `core.md` beside this file: the card pipeline, the lists a method
joins, the release switch, push and the shared card payload. This section
does not repeat them.

Both parts add actions to one Assistant tool, `aether_session_control`.
D-01 builds it; D-06 adds two actions to it in D-01's own file. One tool
instead of two saves about 400 bytes of the 3,000 D may add (H.3).

### D-01 Interrupt, retune, wake, release sessions on a card

**Rule.** A person can have the Assistant stop a session's turn, change an
Enhanced session's model or effort, wake a sleeping session, free a
session's sandbox while the session stays open, cancel one of the session's
waits, cancel a launch the member queued that waits for room, retry or
replace a session's lost conversation, and turn a session's subsessions on
or off. Each runs only from a card the person approves (core). On another
member's session the card names the owner. Where another member holds the
session's control, it is refused before any card is made.

**Today.**

| Method | Handler | Who may call it by hand | Scheduler / service |
|---|---|---|---|
| `run.interrupt` | `internal/sshd/interrupt.go:16`, registered with Steer `:13` | collaborator+ with Steer; `admitWithoutLease` refuses while another member holds control (`interrupt.go:30`, `input_respond.go:87-106`) | `Scheduler.Interrupt`, `internal/scheduler/acp_session.go:212`; records "sent an interrupt" on the timeline |
| `run.option.set` | `internal/sshd/option_set.go:18`, Steer `:14` | collaborator+ with Steer; Standard refused (`:31-40`), non-ACP refused (`:41-42`), no sandbox refused (`:44`), `admitWithoutLease` (`:51`) | `Scheduler.ACPSetModelEffort`, `acp_session.go:359`; returns model and effort as the agent reports them (`internal/protocol/acp_rpc.go:97-102`) |
| `run.wake` | `internal/sshd/resume.go:237`, Steer `guard.go:142` | collaborator+ with Steer; ended refused (`resume.go:248`); no sandbox starts one (`:249-252`, `startSandbox` `:191-207`) | `Scheduler.WakeRun`, `internal/scheduler/sleep.go:134` |
| `run.wait.cancel` | `internal/sshd/run_wait.go:177`, Steer `:26` | collaborator+ with Steer; wait details shown whole only to the owner and workspace admins (`run_wait.go:164-171`) | `watch.Service.CancelRunWait`, `internal/watch/wait.go:475` |
| `run.release` | `internal/sshd/handlers.go:631`, Kill `guard.go:134` | collaborator+ with Kill | `Scheduler.Release`, `internal/scheduler/release.go:19`: saves the work, removes the sandbox, leaves the session open |
| `run.conversation` | `internal/sshd/handlers.go:707`, Steer `guard.go:143` | collaborator+ with Steer; `action` is `retry` or `new` (`:715-717`); `admitAgentStart` (`:676-685`) | `Scheduler.OpenConversation`, `internal/scheduler/conversation.go:113` |
| `launch.waiting.cancel` | `internal/sshd/launch_wait.go:213`, `registerMethod` `:22` | the launch's own member, or a super admin for any (`ownLaunchIntent` `:199-213`) | `Store.EndLaunchIntent` (`launch_wait.go:226`) |
| `run.children.allow` | `internal/sshd/children.go:72`, View `:30` | `on`: the session's owner only; `off` or `""`: owner or workspace admin (`internal/children/control.go:117-128`) | `children.Service.Allow`, `control.go:112` |

None of the eight is in `tiers` (`internal/assistant/tools/tools.go:44-112`).
Today's teammate rule for `run.pause` and `run.resume` (commit `77f8ddec7`):
the tool socket reads the session and promotes the call to a card when it is
another member's session or a resume starts a sandbox
(`tools.go` `pausesOrResumes`); the card names the owner (`ownedBy`,
`tools.go:1106-1111`); approval re-reads the card and refuses when it reads
differently (`internal/assistant/card.go` `unchanged`, called from
`internal/assistant/confirm.go:143-153` and from `runParked`). D-01 follows
it: every D-01 call is a card, the card names the owner and the member in
control, and it is re-read on approval and when a parked card runs.

**Files.**

New:
- `internal/ops/daily_session.go`: the op `aether_session_control`, its input type and one function per action; `init` appends the op to `Ops` (`internal/ops/ops.go:405`), marked with core's release-D flag.
- `internal/assistant/tools/daily_session.go`: `init` adds the eight methods, tier confirmed, to core's release-D tier list (beside R1's `accessTiers`, `internal/assistant/tools/access.go:19` on `origin/cloudfield/assistant-reads`), and eight summarizers to `actSummaries` (`internal/assistant/tools/act.go:18`); the card facts below.
- `internal/grant/daily_session.go`: `init` appends the eight methods to `restricted` (`internal/grant/decide.go:96`), so `Acts` (`:153`) counts them and no grant, rule or auto-approval passes them.
- `internal/coordtransport/daily_session.go`: `init` appends the eight to `ConfirmedMethods` (`internal/coordtransport/client.go:40`), so a call outlasts its card.
- `internal/sshd/daily_session.go`: the two Assistant-only refusals in the handlers' path (Server checks 3 and 4), reached from one line each in `launch_wait.go` and `handlers.go`.
- `internal/protocol/daily_session.go`: `SessionControlFacts` (below).
- `web/src/lib/assistant-tools/daily.ts`: the `aether_session_control` row (`methods` by `action`, `phrase`), spread into `toolRows` (`index.ts:5` on `origin/cloudfield/assistant-track-files`).
- Tests: `internal/ops/daily_session_test.go`, `internal/assistant/tools/daily_session_test.go`, `internal/assistant/daily_session_test.go`, `internal/sshd/daily_session_test.go`, `internal/grant/daily_session_test.go`.

Touched:
- `internal/sshd/launch_wait.go:213` and `internal/sshd/handlers.go:631`: one call each into `daily_session.go`.
- Core's re-read list (today the two-method test at `confirm.go:143`): the eight methods join it.
- `docs/` D guide (core names it): the eight actions, their cards and refusals.
- `internal/assistant/instructions/` D file (S8): one paragraph, "stop, retune, wake, release".

**Data shapes.**

```go
// internal/ops/daily_session.go
type sessionControlInput struct {
	Action       string `json:"action"`                 // enum below
	RunID        string `json:"run_id" jsonschema:"the session, or the waiting launch's id"`
	Model        string `json:"model,omitempty" jsonschema:"set_model: a model aether_launch_options lists"`
	Effort       string `json:"effort,omitempty" jsonschema:"set_model"`
	WaitID       string `json:"wait_id,omitempty" jsonschema:"cancel_wait: an id from aether_get_session"`
	Conversation string `json:"conversation,omitempty"` // retry | new
	Subsessions  string `json:"subsessions,omitempty"`  // on | off | default
}
```

| `action` | Method | Params sent |
|---|---|---|
| `interrupt` | `run.interrupt` | `RunIDParams` |
| `set_model` | `run.option.set` | `RunOptionSetParams{RunID, Model, Effort}` |
| `wake` | `run.wake` | `RunIDParams` |
| `release` | `run.release` | `RunIDParams` |
| `cancel_wait` | `run.wait.cancel` | `RunWaitCancelParams{RunID, WaitID}` |
| `cancel_launch` | `launch.waiting.cancel` | `LaunchWaitingCancelParams{ID: run_id}` |
| `conversation` | `run.conversation` | `RunConversationParams{RunID, Action}` |
| `subsessions` | `run.children.allow` | `RunChildrenAllowParams{RunID, Children}`; `default` sends `""` |

The op declares `run.get`, `launch.waiting.list` and `server.info` as its
reads (`calling`), and reuses `runAction` (`internal/ops/write.go:917-921`)
for the reply.

Tool description (the Does text; the confirmed-tier wording around it comes
from `Op.description`, `internal/ops/ops.go:390-400`):

> Use this when the user wants a live session's turn stopped (interrupt), its model or effort changed (set_model), a sleeping session woken (wake), its sandbox freed while it stays open (release), a wait cancelled (cancel_wait), a launch waiting for room cancelled (cancel_launch), its lost conversation retried or replaced (conversation), or its subsessions turned on or off (subsessions). Every action shows its card first.

423 bytes. The whole tool entry, counted as `TestConnectorToolList` counts
(`internal/ops/connector_test.go:283`: name + description + compact input
schema): 22 + 552 + 629 = **1,203 bytes**.

Card facts (core's shared payload carries them as lines; a fact's `key` is
what a re-read refusal names):

```go
// internal/protocol/daily_session.go
type SessionControlFacts struct {
	RunID      string `json:"run_id"`
	Title      string `json:"title"`                 // read, never decides
	Owner      string `json:"owner,omitempty"`       // set only for another member's session
	Controller string `json:"controller,omitempty"`  // member in control, if any
	Before     string `json:"before,omitempty"`      // the value the action changes, as read
	After      string `json:"after,omitempty"`       // the value it asks for
	Effect     string `json:"effect"`                // fixed sentence per action (Wording)
}
```

**Server checks.** Every check runs when the card is made and again when it
runs (core's re-read); a changed fact refuses with its key.

1. Each of the eight methods is in `restricted`; no grant, rule or auto-approval passes one. `TestDailySessionMethodsRestricted` (`internal/grant`), first.
2. Off switch: the eight are not served and the tool is not offered. `TestDailySessionOffNotServed` (`internal/assistant/tools`), first.
3. `launch.waiting.cancel` from the Assistant cancels only the member's own waiting launch; the super-admin path is a person's. Refusal: "launch.waiting.cancel: the Assistant cancels only your own waiting launches". `TestDailyLaunchCancelOwnOnly` (`internal/sshd`), first.
4. `run.release` from the Assistant runs under `admitWithoutLease`, as `run.interrupt` does: refused while another member holds control, with `controlRefusal`'s text (`input_respond.go:110-122`, theirs = "its sandbox is theirs to release"). `TestDailyReleaseRefusedWhileOtherControls` (`internal/sshd`), first.
5. Card-time refusal while another member holds control, for `interrupt`, `set_model`, `release` and a Standard `conversation`: the summarizer reads `controller_member_id` from `run.get` and refuses with the same text the handler would give, so no card is made that cannot run. `TestDailyControlledByOtherNoCard` (`internal/assistant/tools`), first.
6. `set_model`: `model` and `effort` at most 120 characters each (`maxSummaryText`, `tools.go:1132`), so the card shows them whole; a longer value is refused naming the limit. At least one is required (handler `option_set.go:23-25`). `TestDailySetModelLimitNamed` (`internal/assistant/tools`), first.
7. Re-read at run, per action: owner and controller (all); model and effort before (`set_model`); asleep, sandbox state (`wake`, `release`); the wait's state is pending (`cancel_wait`); the launch's state is open (`cancel_launch`); `conversation_error` still set (`conversation`); the session's `children` value (`subsessions`). A title change alone does not refuse, as for pause (`card.go` `untitled`). `TestDailySessionCardRefusesChangedFact` (`internal/assistant`, table of eight), first.
8. `subsessions: on` on another member's session is refused at card time with the service's text (`control.go:120`). `TestDailySubsessionsOnOwnerOnly` (`internal/assistant/tools`).
9. The approval of each card is recorded with who approved it and on which device (core, F-01). `TestDailySessionApprovalRecorded` (`internal/assistant`).

**The card.**

Title per action, then lines, then **Approve** and **Decline** (core):

| Action | Title | Lines |
|---|---|---|
| interrupt | Stop the current turn | Session · Owner (if not you) · "Its agent stops what it is doing and waits for your next message." |
| set_model | Change model and effort | Session · Model: `before` → `after` · Effort: `before` → `after` (an unchanged one reads "unchanged") · "The agent may report a value under another name; the session's page shows what it took." |
| wake | Wake session | Session · Asleep since `time`, or "No sandbox: a new one starts on `account`" |
| release | Free the sandbox | Session · Freed: the sandbox, its running processes and terminals · Kept: the session, its checkout, branch and conversation · "Resume starts a new sandbox." |
| cancel_wait | Cancel a wait | Session · Waits for: `spec` whole · "The session's `wait` returns cancelled." |
| cancel_launch | Cancel a waiting launch | Workspace · Agent · Task (whole) · Waiting since `time` |
| conversation | Retry the conversation / Start a new conversation | Session · Error: `conversation_error` · retry: "Restores the conversation the session recorded." · new: "Replaces it with a new conversation that starts with a brief of the old one. The sandbox is not touched." (Standard: "Starts the agent in place of the shell in its terminal.") |
| subsessions | Turn subsessions on / off / to your setting | Session · Now: `before` · After: `after` · on: "Subsessions it starts spend your accounts." |

Refused: the card shows the refusal text whole and no buttons. Expired: as
core. A changed fact at run: "Nothing was run: `<fact>` changed. You approved:
… It now reads: …". At 390 wide: lines stack one per row; `before → after`
wraps to two lines; buttons pinned at the bottom (core).

**Tests.** (W = written first)

- `TestDailySessionMethodsRestricted` (`internal/grant`) W
- `TestDailySessionOffNotServed` (`internal/assistant/tools`) W
- `TestDailyLaunchCancelOwnOnly` (`internal/sshd`) W
- `TestDailyReleaseRefusedWhileOtherControls` (`internal/sshd`) W
- `TestDailyControlledByOtherNoCard` (`internal/assistant/tools`) W
- `TestDailySetModelLimitNamed` (`internal/assistant/tools`) W
- `TestDailySessionCardRefusesChangedFact` (`internal/assistant`) W
- `TestDailySubsessionsOnOwnerOnly` (`internal/assistant/tools`) W
- `TestDailySessionApprovalRecorded` (`internal/assistant`)
- `TestSessionControlActions` (`internal/ops`): each action calls its method with its params, and only it.
- `TestSessionControlCardsTeammate` (`internal/assistant/tools`): every action on another member's session names the owner, as `TestPauseAndResumeAskFirstForAnotherMembersSessionOrNoSandbox` (`tools_test.go:480`) does for pause.
- `TestDailySessionToolBytes` (`internal/ops`): the tool entry is at most 1,250 bytes.
- No wait goes unseen: the card is pushed (core); `TestDailySessionCardPushed` (`internal/assistant`).
- Dashboard: `daily.test.ts` (`web/src/lib/assistant-tools/`): the row maps each action to its method and phrase.

**Size.** About 750 lines with tests and docs (the plan's 350 counted no
tests). **Needs:** S1 seams, core (switch, card payload, re-read list), F-01.
**Can be built beside:** D-02 to D-05, D-07, D-08.

**Wording.**

- Tool title: "Control a session".
- Card titles: "Stop the current turn", "Change model and effort", "Wake session", "Free the sandbox", "Cancel a wait", "Cancel a waiting launch", "Retry the conversation", "Start a new conversation", "Turn subsessions on", "Turn subsessions off", "Follow your subsession setting".
- "Its agent stops what it is doing and waits for your next message."
- "The agent may report a value under another name; the session's page shows what it took."
- "No sandbox: a new one starts on <account>." **[states what happens to a person's spend]**
- "Freed: the sandbox, its running processes and terminals." **[what happens to a person's data]**
- "Kept: the session, its checkout, branch and conversation." **[what happens to a person's data; a promise]**
- "Resume starts a new sandbox."
- "The session's wait returns cancelled."
- "Restores the conversation the session recorded."
- "Replaces it with a new conversation that starts with a brief of the old one. The sandbox is not touched." **[what happens to a person's data]**
- "Starts the agent in place of the shell in its terminal." **[what happens to a person's data]**
- "Subsessions it starts spend your accounts." **[states a price]**
- "Owned by <name>." / "Controlled by <name>."
- "unchanged"
- "launch.waiting.cancel: the Assistant cancels only your own waiting launches"
- "run.release: <name> controls session <id>, so its sandbox is theirs to release; ask them, or take control in the dashboard" (shape of `controlRefusal`)
- "set_model: model is <n> characters; the limit is 120" **[a limit]**
- "Nothing was run: <fact> changed."

### D-06 Republish branches, switch subscriptions on a card

**Rule.** A person can have the Assistant publish an ended session's
unpublished branches again now, and move a live session to another
subscription the member may use. Both run only as the call of a card a
person approved on a signed-in Cloudfield device (core, F-01): the handler
itself checks the approved card, so no other path runs them for the
Assistant. Opening them needs the owner's liaison (open decision below).

**Today.**

- `run.republish`: `internal/sshd/run_republish.go:22`, registered with Kill (`:14`); refused from the Assistant by name (`:23-26`); `keptRun` refuses a session on another machine (`:58-71`); calls `Scheduler.RetryPublish` (`internal/scheduler/publish_refused.go:196`), the hourly try run now, for at most `protocol.RunRepublishTimeout`. By hand: whoever may close the session (`docs/teams.md:623-628`).
- `run.subscription.list`: `internal/sshd/subscription_switch.go:17`, Steer (`:13`); calls `Scheduler.SubscriptionChoices` (`internal/scheduler/subscription_switch.go:44`); each choice has `account_member_id`, `login`, `label`, `refusal` (`internal/protocol/subscription_switch.go:12-17`). Release 1 on `origin/cloudfield/assistant-reads` does not offer it (its `accessTiers` is empty, `internal/assistant/tools/access.go:19`), so D-06 adds it as a read.
- `run.subscription.switch`: `subscription_switch.go:38`, Steer (`:14`); refused from the Assistant (`:43-45`); runs under `admitControl` (`internal/sshd/mode_switch.go:49-67`), which with no lease refuses while anyone holds control; the scheduler allows only the session's owner and a running Claude Code or Codex session, not a named Codex login (`internal/scheduler/subscription_switch.go:30-40`). The switch replaces the sandbox; the session keeps checkout, branch and conversation (`docs/teams.md:1265-1283`).
- How a card's call is told apart inside a handler: the Assistant's calls carry `fromAssistant(ctx)` (`internal/sshd/local.go:36-46`, set in `Local.Call` `:73-75`). The assistant's caller puts a `grant.Voucher` on each call (`internal/assistant/confirm.go:501-506`): `Card` is the `ConfirmationID` of a card a person decided (`confirm.go:138`, `card.go` `runParked`), empty for any other call. `grantBackstop` reads the stored card and matches it to the call (`internal/sshd/grant_backstop.go:24-40`: state `running`, same method, same params). D-06's check uses the same match, unconditionally, plus F-01's device record.

**Files.**

New:
- `internal/sshd/daily_card.go`: `cardCall(ctx, member, method, params)`, the check below.
- `internal/assistant/tools/daily_account.go`: `init` adds `run.republish` and `run.subscription.switch` (confirmed) and `run.subscription.list` (read) to core's release-D tier list; summarizers into `actSummaries` (`act.go:18`).
- `internal/grant/daily_account.go`: `init` appends the two writes to `restricted` (`decide.go:96`).
- `internal/coordtransport/daily_account.go`: `init` appends the two writes to `ConfirmedMethods` (`client.go:40`).
- Tests: `internal/sshd/daily_card_test.go`, `internal/assistant/tools/daily_account_test.go`, `internal/assistant/daily_account_test.go`.

Touched:
- `internal/sshd/run_republish.go:23-26` and `internal/sshd/subscription_switch.go:43-45`: the two refusals become `cardCall`; `subscription_switch.go` also calls `assistantLease` (`local.go:49-55`) so the Assistant names no lease.
- `internal/ops/daily_session.go` (D-01's own file): two actions, two fields.
- `web/src/lib/assistant-tools/daily.ts`: the two actions in the row.
- `docs/teams.md:626-628` ("a connector and the assistant may not") and the Switch-subscriptions section `:1265`; `docs/connectors.md:813` keeps "no connector can" and drops "Only a person"; the D guide.

**Data shapes.**

Added to `sessionControlInput`:

```go
	AccountMemberID string `json:"account_member_id,omitempty" jsonschema:"switch_subscription: a choice it listed"`
	Login           string `json:"login,omitempty" jsonschema:"switch_subscription: the choice's login"`
```

| `action` | Method | Params |
|---|---|---|
| `republish` | `run.republish` | `RunIDParams` |
| `switch_subscription` without `account_member_id` | `run.subscription.list` (read, no card) | `RunIDParams`; returns the choices, refusals included |
| `switch_subscription` with it | `run.subscription.switch` | `RunSubscriptionSwitchParams{RunID, AccountMemberID, Login}`, no lease |

Description becomes:

> Use this when the user wants a live session's turn stopped (interrupt), its model or effort changed (set_model), a sleeping session woken (wake), its sandbox freed while it stays open (release), a wait cancelled (cancel_wait), a launch waiting for room cancelled (cancel_launch), its lost conversation retried or replaced (conversation), its subsessions turned on or off (subsessions), an ended session's unpublished branches published again (republish), or a live session moved to another subscription (switch_subscription; without account_member_id it lists the choices and changes nothing). Every action shows its card first.

631 bytes; whole tool entry 22 + 760 + 839 = **1,621 bytes** (D-06 adds
418). A separate tool would cost 796.

The check:

```go
// internal/sshd/daily_card.go

// cardCall refuses a call of the Assistant that is not the call of a card
// a person approved on a signed-in device for exactly method and params. A
// person's own call passes.
func (s *Server) cardCall(ctx context.Context, member domain.MemberID, method string, params json.RawMessage) *protocol.Error {
	if !fromAssistant(ctx) {
		return nil
	}
	refuse := &protocol.Error{Code: protocol.CodeDenied, Message: method + ": the Assistant runs this only from a card you approve in the Cloudfield app"}
	v := grants.VoucherOf(ctx)
	if v.Card == "" {
		return refuse
	}
	card, err := s.cfg.Store.AssistantCard(ctx, member, v.Card)
	if errors.Is(err, store.ErrNotFound) {
		return refuse
	}
	if err != nil {
		return rpcError(err)
	}
	if card.State != protocol.AssistantCardRunning || card.Method != method || card.Params != string(params) || !approvedOnDevice(card) {
		return refuse
	}
	return nil
}
```

`approvedOnDevice` reads the record F-01 adds to the card (the device a
person approved it on); a card without it refuses. A `Turn` voucher alone
never passes.

Card facts: `SessionControlFacts` (D-01), plus for `republish` the list of
`PublishRefusal` rows (`internal/protocol/wire.go:331-344`): branch, head,
outcome, and whether this try covers it (`retry`).

**Server checks.**

1. `cardCall` refuses an Assistant call with no card voucher, an unknown card, a card not `running`, another method or other params, or no F-01 device record. `TestDailyCardCallRefusals` (`internal/sshd`, table of six), first.
2. A person's own call (no `fromAssistant`) is unchanged. `TestDailyCardCallPersonUnchanged` (`internal/sshd`), first.
3. Both writes in `restricted`. `TestDailyAccountMethodsRestricted` (`internal/grant`), first.
4. `run.subscription.switch` from the Assistant with `control_session_id` or `control_generation` is refused (`assistantLease`). `TestDailySwitchNoLeaseFromAssistant` (`internal/sshd`), first.
5. Card time, `switch_subscription`: the chosen account is in `run.subscription.list` with no `refusal`; one with a refusal is refused with that text. Re-read at run: the session's current account, the choice still listed without refusal, owner, controller. `TestDailySwitchChoiceReRead` (`internal/assistant`), first.
6. Card time, `republish`: the session is ended, on this server, with at least one `publish_refusals` row whose `retry` is true; otherwise refused with what it reads. Re-read at run: the same rows. Another member's session: the card names the owner. `TestDailyRepublishCardRows` (`internal/assistant/tools`), first.
7. Switch off: none of the three served. Covered by `TestDailySessionOffNotServed`, extended.

**The card.**

| Action | Title | Lines |
|---|---|---|
| republish | Publish branches again | Session · Owner (if not you) · each branch: name, head, "will be tried" or why not · "Runs the hourly try now, for at most 5 minutes." |
| switch_subscription | Switch subscription | Session · Now on: `label` · Moves to: `label` · "Cloudfield replaces the sandbox: running processes and terminals stop. The session keeps its checkout, branch and conversation." · mid-turn: "The agent is asked to continue." |

Buttons, refusal, expired and 390 wide as D-01. No **Always** on either
card (core: `restricted`).

**Tests.** (W = written first)

- `TestDailyCardCallRefusals` (`internal/sshd`) W
- `TestDailyCardCallPersonUnchanged` (`internal/sshd`) W
- `TestDailyAccountMethodsRestricted` (`internal/grant`) W
- `TestDailySwitchNoLeaseFromAssistant` (`internal/sshd`) W
- `TestDailySwitchChoiceReRead` (`internal/assistant`) W
- `TestDailyRepublishCardRows` (`internal/assistant/tools`) W
- `TestDailyApprovedCardRunsRepublish` (`internal/assistant`): end to end through the tool socket, card approved on a device, `RetryPublish` runs once.
- `TestSessionControlSubscriptionList` (`internal/ops`): no `account_member_id` calls only `run.subscription.list`, makes no card.

**Size.** About 300 lines with tests and docs. **Needs:** D-01 (the tool),
F-01 (the device record), core, and the owner's yes. **Can be built
beside:** everything but D-01's op file.

**Open decision (owner's liaison).** Open `run.republish` and
`run.subscription.switch` to the Assistant on a card. Today both refuse it by
design (`run_republish.go:18-26`, `subscription_switch.go:43-45`).
Options: (a) open both on a card with `cardCall`; (b) open `run.republish`
only; (c) keep both person-only. **Pick (a):** republish runs the server's own
hourly try, and the switch is the account choice the launch card already
offers; `cardCall` keeps both to a person's tap on a signed-in device.

**Wording.**

- Card titles: "Publish branches again", "Switch subscription".
- "Runs the hourly try now, for at most 5 minutes." **[a limit]**
- "will be tried" / "not tried: <retry_reason>"
- "Now on: <label>" / "Moves to: <label>"
- "Cloudfield replaces the sandbox: running processes and terminals stop. The session keeps its checkout, branch and conversation." **[what happens to a person's data]**
- "The agent is asked to continue."
- "<method>: the Assistant runs this only from a card you approve in the Cloudfield app"
- "run.subscription.switch: control_session_id and control_generation are not accepted from the Assistant; it holds no control lease" (today's `assistantLease` text)
- `docs/teams.md` new sentence: "Whoever may close the session may ask, from the dashboard or the CLI, or approve the Assistant's card; a connector may not."
- `docs/teams.md` Switch subscriptions: "The Assistant can ask to switch on a card; it never switches without your tap."  **[a promise]**
