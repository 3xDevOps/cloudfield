### D-07 Workspace administration on cards

Was R6-01..R6-04 and the first plan's parity table's candidate pull requests 11 (without the
knowledge methods), 13, 14 and 15. Risk high: it touches authorization. Three
commit ranges, one pull request each, in this order: D-07a, D-07b, D-07c. The
card pipeline, the D switch, the lists a method joins, push and the shared card
payload are in core; this section says only what D-07 adds to them.

**Rule.** With the D switch on, a person can ask the Assistant to save or delete
a template or a schedule, remove a team note, administer a workspace, change
their own profile, notifications and Claude logins, take back what they share,
and have the Assistant do less on its own. Every one of these is a card the
person taps; no rule, grant or auto-approval passes one. The Assistant may
narrow its own authority on a card and never widen it: `grant.set`,
`ceiling.set`, `delegate.resume`, `assistant.settings` (write) and
`assistant.confirm` stay refused, and so does every method in the table "Not
opened by D" below. D-07 acts only on the member's own profile, logins and
links; on other people it opens two things, each for an admin, each on a card
that names the person: `workspace.access.revoke` and
`member.invitation.revoke`.

**Decision: acting on other members (plan C.3 class `teammate`/`authority`).**
D opens the member's own forms only, plus `workspace.access.revoke` (workspace
admin) and `member.invitation.revoke` (the invitation's creator or a super
admin, as by hand, `internal/sshd/identity.go:536`). From the Assistant the
server refuses `member_id` naming anyone but the caller on `member.rename`,
`member.color` and `member.git`, and refuses `connector.revoke` on a connector
the caller does not own. `account.revoke` is the member's own share, so it is
open; its card names the teammate whose sessions move off the account.

**Decision: tools.** Two Assistant-only tools (empty `Scope`, ruling 6), each
with an `action` enum and one `params` object holding the method's own fields.
The narrowing methods join the settings tool: a third tool costs about 330
bytes of fixed text (name, the confirmed-tier sentence that
`internal/ops/ops.go:398-399` adds, the schema frame) for four enum values.

| Tool | Actions → method | Bytes |
|---|---|---|
| `aether_workspace_admin` | `template_save` → `template.save`, `template_delete` → `template.delete`, `schedule_save` → `schedule.save`, `schedule_delete` → `schedule.delete`, `note_remove` → `memory.rm`, `workspace_add` → `workspace.add`, `workspace_import` → `workspace.import`, `workspace_delete` → `workspace.delete`, `settings` → `workspace.settings`, `origin` → `workspace.origin`, `environment` → `workspace.environment.set`, `mirror_warm`/`mirror_refresh`/`mirror_adopt`/`mirror_disable`/`mirror_configure` → `workspace.mirror.*`, `access_revoke` → `workspace.access.revoke`, `subsessions` → `child.settings` | 761 |
| `aether_my_settings` | `notifications` → `notify.prefs.set`, `push_test` → `push.test`, `rename` → `member.rename`, `color` → `member.color`, `git_identity` → `member.git`, `login_rename`/`login_order`/`login_automatic`/`login_remove` → `agent.login.*`, `account_revoke` → `account.revoke`, `linear_disconnect` → `linear.disconnect`, `slack_unlink` → `slack.unlink`, `connector_revoke` → `connector.revoke`, `invitation_revoke` → `member.invitation.revoke`, `pause` → `delegate.pause`, `grant_revoke` → `grant.revoke`, `rules` → `assistant.rules`, `rule_revoke` → `assistant.rules.revoke` | 736 |

Bytes are counted as `TestConnectorToolList` counts them
(`internal/ops/connector_test.go:285`: name, description, compact input
schema), measured on the drafts under "Data shapes". **D-07's share: 1,500 of
D's 3,000.** That is 200 over the plan's 900 + 400. Per sub-part: D-07a 120
(its five enum values and the schedule sentence), D-07b 641 (the rest of the
first tool), D-07c 736. With longer descriptions that list every area by name
the two tools measured 837 + 897 = 1,734; the short form moves those lists to
the guide the tools name. If the lead holds D-07 to 1,300: fold the five
`mirror_*` values into one `mirror` action with `params.step`, and the four
`login_*` into `login` with `params.change` (about 110 bytes), and drop
`push_test` (12); that reaches about 1,380.

**Not opened by D.** Every method the first plan's parity table marks KEEP
PERSON-ONLY ("KEEP PERSON-ONLY (58 methods, plus 2 fields)"), as one
Go list `personOnly` in `internal/assistant/tools/daily_closed_test.go`:

| Group | Methods |
|---|---|
| The Assistant's own authority | `grant.set`, `ceiling.set`, `delegate.resume`, `assistant.settings` (write), `assistant.confirm`, `run.adopt`, `budget.set`, `workspace.child_limits` (set), `server.run_limits`, `server.live_session_limit` |
| Answering for a person | `run.auto_allow.set` (on), `member.permission_prompts.set` |
| Raw credentials and sign-in | `agent.login.add`, `agent.login.result`, `agent.login.cancel`, `agent.login.check`, `agent.login.api_key`, `linear.connect`, `github.connect`, `github.oauth.start`, `github.oauth.status`, `github.oauth.cancel`, `connector.code`, `member.signins.export`, `member.signins.import`, `home.read`, `home.download`, `home.write`, `home.upload`, `home.mkdir`, `home.rename`, `home.remove` |
| Giving people use of a credential | `account.share`, `agent.login.share` |
| Who may act on the server | `workspace.access.grant`, `workspace.owner.set`, `member.invitation.create`, `member.role`, `member.remove` |
| How people sign in | `member.device.revoke`, `member.identity.link`, `member.identity.remove`, `member.reviewer.link`, `member.merge.start`, `member.merge.preview`, `member.merge.propose`, `member.merge.accept`, `member.merge.cancel` |
| Server code, releases and host | `server.update`, `server.auto_update_set`, `server.release_channel_set`, `server.sysbox.install`, `server.edge.claimcode`, `server.owner.transfer`, `host.set`, `host.remove`, `host.workspace.set`, `host.member.set` |
| Fields | secret values in `workspace.environment.set`; `steer_others` in `workspace.settings` |

`TestPersonOnlyMethodsStayClosed` (package `internal/assistant/tools`, written
first): with the release 1 option and the D switch both on, every method in
`personOnly` is answered `method not found` by `dispatch` and by `Reachable`
(the approved-card path), no `AssistantConfirmation` reaches the `Confirm`
stub, and no op in `ops.Ops` with a non-empty `Tier` lists it in its methods.
For the two fields see D-07b checks 4 and 5. A later release that opens one of
these methods must remove it from `personOnly` in the same commit, which a
reviewer sees.

---

#### D-07a Templates, schedules, notes

**Rule.** On a card, the Assistant saves or deletes a workspace's template,
saves or deletes a schedule, and removes team notes. A schedule card says in
plain words that the schedule launches sessions on its timer with no further
card, and shows the whole schedule: when, the task, the agent, the account and
the workspace. Removing notes shows every note's whole text; more notes than a
card shows whole is refused.

**Today.**
- `template.save` `internal/sshd/template.go:75` and `template.delete`
  `:114`: guarded `WorkspaceAdmin` (`:24-25`). A template has no expected
  version on save; it has `Version` on read (`internal/protocol/template.go:38-40`).
- `schedule.save` `:210` and `schedule.delete` `:242`: guarded `Launch`
  (`:28-29`); only the creator or a workspace admin replaces or deletes one
  (`:286-291`). `ScheduleSaveParams` is `workspace_id`, `template`, `cron`
  (`internal/protocol/template.go:131-135`).
- A schedule names its template by name. At each fire the server re-reads the
  template and the creator's `Launch` capability
  (`internal/templates/cron.go:177-191`, `:212-227`) and launches as the
  creator with the template's agent, mode, model and effort and no account
  field (`internal/templates/templates.go:289`), so the account is the
  creator's login the server picks for that agent at launch.
- `memory.rm`: `Push` (`internal/sshd/memory.go:45`); `MemoryRmParams` takes
  `id` or `run_id`, and `run_id` removes every note of that session
  (`internal/protocol/memory.go:209-220`).
- None is in `tiers` (`internal/assistant/tools/tools.go:44-113`).

**Files.**
- `internal/ops/daily_admin.go` (new): `aether_workspace_admin`, its input type
  and the dispatch from `action` to method; appended to `Ops`
  (`internal/ops/ops.go:405`) from `init`. Shared with D-07b, which adds its
  actions in its own commit range.
- `internal/assistant/tools/daily_admin.go` (new): the five rows into D's
  switch map (core), the card writers registered into `actSummaries`
  (`internal/assistant/tools/act.go:18`) from `init`, the strict decode of
  `params` (check 1).
- `internal/grant/daily.go` (new): the five methods appended to `restricted`
  (`internal/grant/decide.go:97`) from `init`. None joins `RuleMethods`
  (`:92`).
- `internal/coordtransport/daily.go` (new): the five methods appended to
  `ConfirmedMethods` (`internal/coordtransport/client.go:40`) from `init`.
- `internal/assistant/tools/daily_admin_test.go`,
  `internal/ops/daily_admin_test.go` (new): tests below; fixtures for
  `internal/assistant/tools/ops_test.go:85` in `daily_admin_fixtures_test.go`.
- `web/src/lib/assistant-tools/daily.ts` (core's file): the tool's row.
- `docs/assistant-admin.md` (new guide; the topic both tools name): what each
  action asks for and its fields; linked from `docs/README.md` under the
  Assistant task.

**Data shapes.**

```go
// internal/ops/daily_admin.go
type workspaceAdminInput struct {
	Action string          `json:"action"`
	Params json.RawMessage `json:"params"`
}
```

Measured draft of the encoded tool (761 bytes):

```json
{"name":"aether_workspace_admin",
 "description":"Confirmed tier: asks the member to approve first, and blocks until they answer. Use this when the member asks to add, import, delete or change a workspace. params: the method's fields (aether_docs assistant-admin). A schedule then launches with no card. Fails if the member declines or does not answer.",
 "inputSchema":{"type":"object","properties":{"action":{"type":"string","enum":["template_save","template_delete","schedule_save","schedule_delete","note_remove","workspace_add","workspace_import","workspace_delete","settings","origin","environment","mirror_warm","mirror_refresh","mirror_adopt","mirror_disable","mirror_configure","access_revoke","subsessions"]},"params":{"type":"object"}},"required":["action","params"],"additionalProperties":false}}
```

Card payload (core's shape) for `schedule.save`:

```json
{"title":"Run a template on a schedule",
 "target":"workspace web-app · template nightly-deps",
 "lines":[
  {"label":"When","value":"0 3 * * 1-5 (03:00 UTC, Monday to Friday); next 2026-12-16 03:00 UTC"},
  {"label":"Runs as","value":"you, on your Claude login the server picks at each run (today: work)"},
  {"label":"Agent","value":"claude · headless · model default · effort default"},
  {"label":"Template version","value":"v7"},
  {"label":"Replaces","value":"0 4 * * * (set by you on 2026-11-30)"}],
 "body":{"kind":"text","text":"<the template's whole task text>"}}
```

`template.save` uses `body.kind = "diff"` against the stored template (task
text) and lines for each changed field, before → after. `memory.rm` uses
`body.kind = "table"`: one row per note (id, kind, author, whole text).

**Server checks.**
1. `params` is decoded into the method's protocol type with unknown fields
   refused, then re-encoded; the card and the call both carry the re-encoded
   params, so the call carries only what the card shows.
   `TestAdminParamsUnknownFieldRefused` (`internal/assistant/tools`), written
   first.
2. At card time the server reads the caller's role on the workspace and
   refuses before any card what the handler would refuse (`template.*` need
   workspace admin; `schedule.*` need `Launch`; replacing or deleting a
   schedule another member made needs workspace admin).
   `TestTemplateCardRefusedBelowAdmin`, `TestScheduleCardRefusedForAnotherMembersSchedule`.
3. `schedule.save`: the card pins the template's `Version` it shows. At run,
   the server re-reads the template; a different version, or a template gone,
   refuses with the fact named. The cron is parsed at card time with the
   handler's own parser (`internal/templates/cron.go`) to show the next run;
   a rule it refuses is refused before the card.
   `TestScheduleCardRefusesChangedTemplate`, `TestScheduleCardShowsNextRun`.
4. `template.save` and `template.delete`: the card pins the stored version (or
   "no template of that name"); at run a different version refuses.
   `TestTemplateSaveCardRefusesChangedVersion`.
5. `memory.rm`: the card lists every note the call removes (for `run_id`, all
   of that session's notes), read at card time; at run the set is re-read and
   a different set refuses. More than 20 notes, or a body over 16 KiB, is
   refused with the limit named. `TestNoteRemoveCardListsEveryNote`,
   `TestNoteRemoveRefusesOverLimit`, `TestNoteRemoveRefusesChangedSet`.
6. All five are in `restricted`, none in `RuleMethods`.
   `TestDailyMethodsRestricted` (`internal/grant`), written first, covers every
   D-07 write method.

**The card.** Title as in "Wording". `schedule.save` card: the sentence "This
schedule starts a session on its own at each time below. You will not be asked
again." sits above the lines, in the card's warning style; lines When, Runs
as, Agent, Template version, Replaces (only when one exists); the task as the
body. Buttons: **Save schedule** and **Decline**. Delete cards use a danger
button (**Delete template**, **Delete schedule**, **Remove 3 notes**).
Refused at run: the card turns to its refused state with the fact, for example
"The template changed since this card (v7 → v8). Nothing was saved." Expired:
core's state. At 390 wide the lines stack label over value, the task body
folds at six lines with **Show all**, and the buttons go full width, the
primary one last (core).

**Tests** (package `internal/assistant/tools` unless named).
- Written first: `TestAdminParamsUnknownFieldRefused`, `TestDailyMethodsRestricted` (`internal/grant`).
- `TestScheduleCardSaysItLaunchesAlone`: the card holds the sentence and every line.
- `TestScheduleCardRefusesChangedTemplate`, `TestScheduleCardShowsNextRun`,
  `TestTemplateSaveCardRefusesChangedVersion`, `TestTemplateCardRefusedBelowAdmin`,
  `TestScheduleCardRefusedForAnotherMembersSchedule`,
  `TestNoteRemoveCardListsEveryNote`, `TestNoteRemoveRefusesOverLimit`,
  `TestNoteRemoveRefusesChangedSet`.
- `TestWorkspaceAdminActionsCallTheirMethod` (`internal/ops`): each action calls
  exactly its method.
- `TestEveryConfirmedMethodHasItsOwnSummary` keeps its body and sees the new rows.
- Dashboard: `daily.test.ts` row for the tool (core's file).

**Size.** About 450 lines with tests and the guide's first part.
**Needs:** S1 seams, core. **Can be built beside:** D-01 to D-06, D-08.

**Wording.**
- Titles: "Save template {name}", "Delete template {name}", "Run a template
  on a schedule", "Stop schedule for {template}", "Remove {n} team notes".
- [promise] "This schedule starts a session on its own at each time below.
  You will not be asked again."
- "Runs as: you, on your {agent} login the server picks at each run (today:
  {login})."
- [data] "Deleting a template also stops nothing already running."
  (Shown on template.delete; a schedule naming it is listed by name: "Schedule
  {cron} uses this template and will skip until it exists again.")
- [data] "These notes are deleted for everyone in {workspace}. This cannot be undone."
- [limit] "{n} notes is more than a card shows whole (at most 20). Remove them
  in Memory, or ask for fewer."
- Refusals: "The template changed since this card ({old} → {new}). Nothing was
  saved." · "Template {name} no longer exists." · "Only the schedule's creator
  or a workspace admin may change it." · "The notes to remove changed since
  this card."
- Buttons: "Save template", "Delete template", "Save schedule", "Stop
  schedule", "Remove {n} notes", "Decline".

---

#### D-07b Workspace administration

**Rule.** On a card, the Assistant adds, imports or deletes a workspace,
changes its settings (questions, knowledge, branch prefix), its origin, its
setup script and plain variables, its egress list, its mirror, revokes a
member's access, and sets the member's own subsession default. The server
refuses from the Assistant `steer_others`, any secret value, and any change to
a variable that holds a secret. Deleting a workspace shows what is deleted and
needs one tap on a red button that names the workspace.

**Today.**
- `workspace.add` `internal/sshd/admin.go:56`: `CreateWorkspace`, checked
  again under `authorizationMu` (`:57-68`).
- `workspace.import` `internal/sshd/workspace_import.go:24`:
  `CreateWorkspace` (`:20`), deploy-key imports need a super admin (`:53-57`).
- `workspace.delete` `internal/sshd/admin.go:95`: workspace admin, checked
  twice (`:104`, `:116`); the deletion refuses while any session is not ended
  or is still cleaning up (`internal/scheduler/workspace_delete.go:43-53`) and
  deletes every session, the mirror, the server repository and the secrets
  (`internal/server/workspace_delete.go:26-58`). The dashboard deletes on one
  confirm, no typed name (`web/src/routes/workspace.tsx:186-191`).
- `workspace.settings` `internal/sshd/settings.go:30`: workspace admin
  (`:22`, again `:69-71`); `steer_others` at `internal/protocol/wire.go:1030`.
- `workspace.origin` `internal/sshd/settings.go:198`: `Push` (`:23`).
- `workspace.environment.set` `internal/sshd/environment.go:93`: workspace
  admin (`:22`); a plain `set` of a name that holds a secret replaces the
  secret, and `unset` removes secrets too (`:152-167`); egress fields at
  `internal/protocol/environment.go:34-42`.
- `workspace.mirror.*` `internal/sshd/mirror.go:19-24`: `warm` needs
  `Launch`, the rest workspace admin; `configure` with `deploy-key` needs a
  server admin (`:116-121`); `adopt` takes `generation` and `expected_commit`
  (`internal/protocol/mirror.go:22-26`).
- `workspace.access.revoke` `internal/sshd/workspace_access.go:146`: workspace
  admin; refused while the member has a live session or a schedule there
  (`:140-143`).
- `child.settings` `internal/sshd/children.go:42`: the caller's own setting.

**Files.**
- `internal/ops/daily_admin.go`: the thirteen actions added (same file as D-07a).
- `internal/assistant/tools/daily_workspace.go` (new): rows, card writers, the
  field refusals (checks 4-6), the deletion inventory (check 7).
- `internal/grant/daily.go`, `internal/coordtransport/daily.go`: the methods
  appended, as in D-07a.
- `internal/assistant/tools/daily_workspace_test.go` (new).
- `docs/assistant-admin.md`: the workspace part.

**Data shapes.** Same tool. Card for `workspace.delete`:

```json
{"title":"Delete workspace web-app",
 "target":"workspace web-app (ws-…)",
 "lines":[
  {"label":"Sessions deleted","value":"41, all ended"},
  {"label":"Unmerged work","value":"3 sessions have work on no branch the server knows is merged"},
  {"label":"Also deleted","value":"4 templates, 2 schedules, 12 team notes, the server repository, the mirror, 3 secrets"},
  {"label":"Members who lose it","value":"Ana, Bo (and you)"},
  {"label":"Stays","value":"members, their environments, the external repository"}],
 "body":{"kind":"table","columns":["Session","Title","Unmerged work"],"rows":[["run-…","Fix login","2 commits"]]}}
```

`workspace.environment.set` card: lines per change, before → after, with
values for plain variables, "(secret, value not shown)" for a secret being
unset, the egress switch and hosts; the setup script as `body.kind = "diff"`.

**Server checks.**
1. Strict decode and re-encode of `params` (D-07a check 1).
2. Role at card time and at run: the handler's own capability for each method
   (table in "Today"); a role lost between card and run refuses naming it.
   `TestWorkspaceCardRefusesLostRole`.
3. Before-values: settings, origin, environment and mirror cards show the
   values read at card time; at run the server re-reads them and a changed
   value refuses with the field named. `TestWorkspaceSettingsCardRefusesChangedValue`,
   `TestEnvironmentCardRefusesChangedValue`, `TestOriginCardRefusesChangedOrigin`.
4. `workspace.settings` with `steer_others` present in the decoded params
   (any key case, because the decode is the protocol type's) is refused before
   any card and again in the handler when the call is the Assistant's (a
   `fromAssistant` check added in a D file that the handler's D hook calls).
   `TestSteerOthersRefusedFromAssistant` (`internal/sshd` and
   `internal/assistant/tools`), written first.
5. `workspace.environment.set` from the Assistant refuses: any `set` entry
   with `secret: true`; a plain `set` or an `unset` of a name that holds a
   secret today; the same in the handler for the Assistant's call. The card
   never shows a secret value. `TestSecretValueRefusedFromAssistant`,
   `TestSecretNameNotOverwrittenFromAssistant` (`internal/sshd` and
   `internal/assistant/tools`), written first.
6. `workspace.mirror.configure` and `workspace.import` with
   `auth: deploy-key` are refused from the Assistant (a server-held
   credential). `TestDeployKeyRefusedFromAssistant`, written first.
7. `workspace.delete`: at card time the server reads every session of the
   workspace, refuses before any card when one is not ended (the handler's own
   rule, said in plain words), runs `run.close_check` in batches of
   `MaxCloseCheckRuns` (`internal/protocol/close_check.go:8`) for
   `unmerged_work`, counts templates, schedules, notes, secrets by name and
   members with access. At run it re-reads the session list; a session added
   or reopened since refuses. More than 200 sessions shows the counts and the
   200 newest rows with "and {n} older, all ended": counts are whole, rows are
   a list the card names as partial (ruling 2 holds for the input, which is
   one workspace id). `TestDeleteCardCountsSessionsAndUnmergedWork`,
   `TestDeleteCardRefusesNewSession`, `TestDeleteCardRefusesLiveSession`.
8. `workspace.access.revoke`: the card names the person, their role, and the
   handler's own refusals are read at card time (live sessions, schedules).
   `TestAccessRevokeCardNamesPerson`.
9. `workspace.mirror.adopt`: the card shows the candidate commit and its
   generation from `workspace.mirror.status`; at run a different generation
   refuses (the handler's own `expected_commit` also holds).
   `TestMirrorAdoptCardPinsGeneration`.
10. All in `restricted`. `TestDailyMethodsRestricted` (`internal/grant`).

**Decision: typed name on delete.** No typed name. The dashboard deletes on
one confirm today, a card must answer in one tap from a phone (ruling 9), and
the server refuses while any session is live. Instead the button reads
**Delete web-app** in the danger style, the unmerged-work line is first when
it is not zero, and there is no **Always** on this card.

**The card.** `workspace.delete`: title "Delete workspace {name}", the
irreversible sentence in the warning style, the lines above, the session table
as the body. Buttons: **Delete {name}** (danger) and **Keep it**. Refused
states: "Session {id} is {status}; close or stop unfinished sessions first",
"A session was added to {name} since this card." Settings, origin,
environment, mirror: before → after lines; the origin card says "Sessions push
here from their next push". At 390 wide: the table becomes one stacked row per
session (title, then unmerged work), counts stay above it, buttons full width.

**Tests** (package `internal/assistant/tools` unless named).
- Written first: `TestSteerOthersRefusedFromAssistant` (`internal/sshd`,
  `internal/assistant/tools`), `TestSecretValueRefusedFromAssistant`,
  `TestSecretNameNotOverwrittenFromAssistant` (both packages),
  `TestDeployKeyRefusedFromAssistant`.
- `TestWorkspaceCardRefusesLostRole`, `TestWorkspaceSettingsCardRefusesChangedValue`,
  `TestEnvironmentCardRefusesChangedValue`, `TestOriginCardRefusesChangedOrigin`,
  `TestDeleteCardCountsSessionsAndUnmergedWork`, `TestDeleteCardRefusesNewSession`,
  `TestDeleteCardRefusesLiveSession`, `TestAccessRevokeCardNamesPerson`,
  `TestMirrorAdoptCardPinsGeneration`.
- `TestEnvironmentCardNeverShowsSecretValue`: a workspace with a secret; the
  card JSON holds its name and not its value.
- Dashboard: the delete card at 390 (`web/src/components/assistant/…` test in
  core's card component file).

**Size.** About 900 lines with tests and guide. **Needs:** D-07a (the tool
file). **Can be built beside:** D-07c.

**Wording.**
- Titles: "Add workspace {name}", "Import {source} as a workspace", "Delete
  workspace {name}", "Change {name} settings", "Set {name}'s origin", "Change
  {name}'s environment", "Warm {name}'s mirror", "Refresh {name}'s mirror",
  "Use commit {short} as {name}'s base", "Turn off {name}'s mirror", "Set up
  {name}'s mirror", "Remove {person} from {name}", "Change your subsession default".
- [data] "This deletes the workspace, its {n} sessions, the work Cloudfield
  kept for them, its files, history and server repository. It cannot be
  undone. Members, their environments and the external repository stay."
- [data] "{n} sessions have work on no branch the server knows is merged."
- [data] "Sessions push here from their next push."
- [data] "{person} loses access to {name}. Their sessions there must be ended
  first."
- Refusals: "steer_others is changed only by you, in the workspace's settings."
  · "Only you set a secret, in the workspace's environment settings." · "{NAME}
  holds a secret; only you change or remove it." · "A deploy key is set up
  only by a server admin, by hand." · "Session {id} is {status}; close or stop
  unfinished sessions before deleting the workspace." · "{field} changed since
  this card ({old} → {new}). Nothing was changed." · "You are no longer an
  admin of {name}."
- Buttons: "Delete {name}", "Keep it", "Save", "Set origin", "Remove
  {person}", "Use this commit", "Decline".

---

#### D-07c The member's own settings, and narrowing

**Rule.** On a card, the Assistant changes the member's notifications, tests
a push to one device, renames, recolors or sets the git identity of the member
(never another member), renames, reorders, switches or removes the member's
Claude logins, stops sharing the member's account with a teammate,
disconnects Linear, Slack or one of the member's connectors, revokes an
invitation, and narrows itself: pause every grant, revoke one workspace's
grant, remove an approval rule. It lists its own approval rules with no card.
The widening methods stay refused from the Assistant, and no card carries one.

**Today.**
- `notify.prefs.set` `internal/sshd/watch.go:56` (own; `NotifyPrefs` at
  `internal/protocol/watch.go:241-250`); `push.test` `internal/sshd/push.go:97`
  (own, takes a device `endpoint`).
- `member.rename` `internal/sshd/rename.go:23`, `member.color`
  `internal/sshd/color.go:19`, `member.git` `internal/sshd/gitidentity.go:19`:
  self or a super admin through `editing` (`internal/sshd/identity.go:66-74`).
- `agent.login.rename` `:376`, `remove` `:405`, `order` `:461`, `automatic`
  `:490` in `internal/sshd/agent_logins.go`: own; Codex logins only in person
  (`:91-93`); the default login is not renamed or removed (`:106-107`);
  `remove` deletes the login's directory and does not sign out at the vendor
  (`:402-404`).
- `account.revoke` `internal/sshd/account.go:96`: own share; moves the
  teammate's running sessions off the account (`:111-130`).
- `linear.disconnect` `internal/sshd/linear.go:64`, `slack.unlink`
  `internal/sshd/slack.go:91`: own.
- `connector.revoke` `internal/sshd/connector.go:466`: own, or any for a
  super admin (`:489`). `member.invitation.revoke`
  `internal/sshd/identity.go:520`: creator or super admin (`:536`).
- `delegate.pause` `internal/sshd/grant.go:220`: no `memberOnly`; the comment
  says the Assistant may stop itself (`:219`). `grant.revoke` `:158`,
  `assistant.rules` `internal/sshd/assistant.go:254` and
  `assistant.rules.revoke` `:269` refuse every Assistant and connector call
  through `memberOnly` (`:243-252`). `grant.set` `:108`, `ceiling.set` `:196`,
  `delegate.resume` `:228` refuse through `memberOnly`; `assistant.confirm`
  with `always` refuses through `memberOnly` (`:233`); `assistant.settings`
  is not served by the tool socket (`:290-292`).

**Files.**
- `internal/ops/daily_settings.go` (new): `aether_my_settings`.
- `internal/assistant/tools/daily_settings.go` (new): rows, card writers;
  `assistant.rules` as a read row, the other seventeen confirmed.
- `internal/sshd/daily_narrow.go` (new): `narrowFromAssistant(ctx, method)`:
  passes a call from the Assistant for `grant.revoke`, `assistant.rules` and
  `assistant.rules.revoke` while the D switch is on, and refuses connectors as
  `memberOnly` does; the own-only refusals (checks 3, 4).
- `internal/sshd/grant.go:159`, `internal/sshd/assistant.go:255`, `:270`
  (touched, one line each): `memberOnly(...)` becomes
  `narrowFromAssistant(...)`. Handlers are not lists, so ruling 4 holds; no
  other line of either file changes. `grant.set`, `ceiling.set`,
  `delegate.resume`, `assistant.confirm` keep `memberOnly`.
- `internal/sshd/audit.go:94` `assistantReads`: `assistant.rules` appended
  from `init` in `daily_narrow.go`.
- `internal/grant/daily.go`, `internal/coordtransport/daily.go`: the
  seventeen write methods appended.
- `internal/sshd/daily_narrow_test.go`,
  `internal/assistant/tools/daily_settings_test.go`,
  `internal/assistant/tools/daily_closed_test.go` (new).
- `docs/assistant-admin.md`: the settings part. `docs/assistant.md`: one
  sentence in "Grants and Pause" that the Assistant can pause and revoke on a
  card, never grant (C1 rewrites that section; this sentence goes into its
  rewrite if C1 merges first).

**Data shapes.**

```json
{"name":"aether_my_settings",
 "description":"Confirmed tier: asks the member to approve first, and blocks until they answer. Use this when the member asks to change their own settings, or to have you do less alone; rules lists your rules with no card. params: the method's fields (aether_docs assistant-admin). Fails if the member declines or does not answer.",
 "inputSchema":{"type":"object","properties":{"action":{"type":"string","enum":["notifications","push_test","rename","color","git_identity","login_rename","login_order","login_automatic","login_remove","account_revoke","linear_disconnect","slack_unlink","connector_revoke","invitation_revoke","pause","grant_revoke","rules","rule_revoke"]},"params":{"type":"object"}},"required":["action"],"additionalProperties":false}}
```

Card for `grant.revoke`:

```json
{"title":"Revoke my grant in web-app",
 "target":"your grant in workspace web-app (version 4)",
 "lines":[{"label":"Now","value":"observe, answer.questions; expires 2026-12-31"},
          {"label":"After","value":"no grant: I ask you before every action in web-app"}]}
```

**Server checks.**
1. Strict decode and re-encode of `params` (D-07a check 1).
2. The widening five stay refused with the D switch on, in the handler and at
   the socket: `grant.set`, `ceiling.set`, `delegate.resume` (`memberOnly` in
   the handler; not in any tier map), `assistant.settings` write and
   `assistant.confirm` (not in any tier map; `always` also `memberOnly`). No op
   offered to the Assistant lists any of them, so no card can be made for one
   and `Reachable` refuses an approved card that names one.
   Tests, one per method, written first (list under "Tests").
3. `member.rename`, `member.color`, `member.git` from the Assistant with a
   `member_id` other than the caller's are refused before the card and in the
   handler's D hook. `TestProfileOfAnotherMemberRefusedFromAssistant`, written first.
4. `connector.revoke` from the Assistant on a connector whose member is not the
   caller is refused, also for a super admin. `member.invitation.revoke` keeps
   the handler's rule (creator or super admin); the card names the invited
   person or the invitation's label and who made it.
   `TestConnectorRevokeOnlyOwnFromAssistant`, written first;
   `TestInvitationRevokeCardNamesInvitee`.
5. `grant.revoke`: the card pins the grant's `Version`; at run a different
   version refuses ("Your grant changed since this card"). `delegate.pause`:
   at run an existing pause makes it a no-op reported as "already paused".
   `assistant.rules.revoke`: the card shows the rule's whole text; at run a
   rule gone refuses. `TestGrantRevokeCardPinsVersion`,
   `TestRuleRevokeCardShowsWholeRule`.
6. Every narrowing method is confirmed (a card) except `assistant.rules`,
   which is a read; all writes are in `restricted`.
   `TestNarrowingMethodsAreCards` (`internal/assistant/tools`), written first.
7. `account.revoke`: the card lists the teammate's running sessions on the
   account, read at card time; at run a changed list refuses.
   `TestAccountRevokeCardListsMovedSessions`.
8. `agent.login.*`: before-values (name, order, automatic) read at card time,
   re-read at run; `remove` names the login's email and plan as
   `agent.login.list` returns them. Codex stays refused (handler, `:91-93`).
   `TestLoginOrderCardRefusesChangedOrder`, `TestLoginRemoveCardSaysNoVendorSignOut`.
9. `notify.prefs.set`: before → after per field; a change that turns pushes
   off says what still reaches the member, read from the rule core's push
   path uses. `TestNotifyPrefsCardSaysWhatStillPushes` (no stall, ruling 9).
10. `push.test`: the card names the device as `push.status` labels it; the
    result shows the push service's own error text unchanged.
    `TestPushTestShowsServiceError`.

**The card.** Profile, notification and login cards: before → after lines,
buttons **Change** and **Decline**. Revoke and disconnect cards: what stops
working, in the warning style; buttons **Revoke** / **Disconnect** (danger)
and **Keep it**. Narrowing cards: Now and After lines in the member's words
("I ask you before every action in web-app"). There is no **Always** on any
narrowing card. At 390 wide: lines stack, buttons full width (core).

**Tests** (package `internal/assistant/tools` unless named).
- Written first, one per widening method, each with the D switch on:
  `TestGrantSetStaysRefusedFromAssistant`, `TestCeilingSetStaysRefusedFromAssistant`,
  `TestDelegateResumeStaysRefusedFromAssistant` (each in `internal/sshd`: the
  handler refuses an Assistant call; and in `internal/assistant/tools`: method
  not found, no card made, `Reachable` refuses),
  `TestAssistantSettingsWriteStaysRefusedFromAssistant`,
  `TestAssistantConfirmStaysRefusedFromAssistant` (`internal/assistant/tools`;
  plus `internal/sshd` for `always`).
- Written first: `TestNarrowingPassesOnlyWithSwitch` (`internal/sshd`: with the
  switch off, `grant.revoke`, `assistant.rules`, `assistant.rules.revoke` from
  the Assistant are refused as today; on, they pass; from a connector they are
  refused either way), `TestNarrowingMethodsAreCards`,
  `TestPersonOnlyMethodsStayClosed`,
  `TestProfileOfAnotherMemberRefusedFromAssistant` (`internal/sshd`),
  `TestConnectorRevokeOnlyOwnFromAssistant` (`internal/sshd`).
- `TestGrantRevokeCardPinsVersion`, `TestRuleRevokeCardShowsWholeRule`,
  `TestInvitationRevokeCardNamesInvitee`, `TestAccountRevokeCardListsMovedSessions`,
  `TestLoginOrderCardRefusesChangedOrder`, `TestLoginRemoveCardSaysNoVendorSignOut`,
  `TestNotifyPrefsCardSaysWhatStillPushes`, `TestPushTestShowsServiceError`.
- `TestMySettingsActionsCallTheirMethod` (`internal/ops`).

**Size.** About 700 lines with tests and docs (own settings about 400,
narrowing about 300). **Needs:** S1 seams, core; the security pass after the
review rounds (authorization). **Can be built beside:** D-07b.

**Wording.**
- Titles: "Change your notifications", "Send a test push to {device}",
  "Rename you to {name}", "Change your color", "Set your git identity",
  "Rename login {old}", "Reorder your Claude logins", "Turn {on|off} automatic
  use of {login}", "Remove login {login}", "Stop sharing your account with
  {person}", "Disconnect Linear", "Unlink Slack", "Revoke connector {client}",
  "Revoke the invitation for {invitee}", "Pause all my grants", "Revoke my
  grant in {workspace}", "Remove approval rule".
- [data] "Removing a login deletes its sign-in from Cloudfield. It does not
  sign you out at Anthropic."
- [data] "{person}'s {n} running sessions on your account move off it."
- [promise] "After: I ask you before every action in {workspace}."
- [promise] "After: I act on no grant until you resume them with
  `cloudfield grant resume`."
- [promise] "Cards waiting for you still push." (shown only when true, check 9)
- Refusals: "Only you change another member's profile, from Members." ·
  "Only the connector's owner revokes it from the Assistant." · "Your grant
  changed since this card." · "That rule no longer exists." · "{method}: only
  you can change what the Assistant may do without asking, from the
  Cloudfield app or the cloudfield CLI" (today's text,
  `internal/sshd/assistant.go:249`).
- Buttons: "Change", "Send test", "Remove login", "Stop sharing",
  "Disconnect", "Revoke", "Pause grants", "Remove rule", "Keep it", "Decline".
