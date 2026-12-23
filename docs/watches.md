# Watches

A watch tells you when a session needs you or a pull request changes.
The server keeps checking after you close the dashboard.

1. Open a session and choose **Watch…** from its menu. For a pull request,
   choose **Watch PR** beside the pull request.
2. Select the conditions you care about and choose **Watch**.
3. Read the confirmation to see where notices will go. Select **View watch**
   to check the saved conditions.

The dashboard shows notices. To receive them on a device, turn on
[push notifications](networking.md#notifications).

A notice is information only. A watch never answers, approves, merges or
grants anything.

Only you see and change your watches. Admins see only their own. The
conditions an agent waits on are watches its session owns; they are described in
[Session waits](#session-waits) and never appear in `watch.list`.

## Targets and conditions

A watch has one target and one or more conditions. With no conditions it
takes the target's defaults, marked *.

| Target | Condition | Notified when |
| --- | --- | --- |
| `run` | `needs_you`* | The session waits on a person: a permission request, a question, a blocked report, a usage limit, a disconnected agent, a turn cut short, or a live failure nobody has seen. This is the rule the **Needs you** list uses (`domain.Run.NeedsAttention`). A session waiting on subsessions, on CI, on tools or on nothing, an answered session, and a turn that ended without a report never notify. One notice per distinct need, and each open permission request or question is a need of its own; an unchanged question is never repeated. |
| `run` | `finished`* | `Agent reported done`: the agent reported success and no subsession of it is open; nothing is merged. While a subsession opened after the success is open, the watch reads `Reported success; waiting for 1 open subsession` (`2 open subsessions`) and announces nothing; when the last one ends with the session still on that success, it announces the success unless it already did. `Failed: <reason>`. `Stopped`: the session was interrupted. `Completed`: the session ended completed without a success report, because the agent exited with its results committed or a member or its parent session closed it as completed. A session that is resumed and completes again is announced again. A member accepting or closing a reported success is not announced again, but a success reported after the session went back to work is. `Closed as merged` and `Closed as abandoned`: a member's disposition. |
| `run` | `pr_merged`, `ci` | Every pull request the session recorded: `PR #N merged on GitHub`, or its checks finished. See [Pull requests and CI](#pull-requests-and-ci). |
| `pr` | `ci`*, `review`*, `merged`*, `closed` | See [Pull requests and CI](#pull-requests-and-ci). |

Cloudfield has no deploy signal. `deployed` is refused with that reason; watch
`finished` or `pr_merged` instead.

A notice's title is the session's title. Its body is the
line above, or the question's own text, and it links to the target:
`/?run=<id>` for a session.

A session that has ended (failed, stopped, merged or abandoned) cannot be watched: `watch.create` says how it ended. A finish the
target reached before the watch began, such as a session whose agent already
reported done is not announced; the next one is.

## Pull requests and CI

A `pr` target is `{"kind": "pr", "repo": "owner/name", "number": 7}`, with
an optional `run_id` for the session that opened it. A session target's `pr_merged`
and `ci` follow every pull request recorded for the session, through
`run.pr.create` or found as one its agent opened with `gh`
([coordination.md](coordination.md#native-git-and-pull-requests)), and start the
moment one is recorded.

The server reads GitHub with the watch owner's own `gh` login in their
Cloudfield home, the one `cfd github connect` sets up (see
[environment-home.md](environment-home.md#from-the-cli)). Without one the
watch is created in the `error` state with the real error and the fix:

```text
no usable GitHub login in your Cloudfield home (github: no native gh login found; run cloudfield github connect); run cloudfield github connect on your computer, or use Onboarding → Agent → GitHub → Connect GitHub in the dashboard
```

It recovers on its own once you log in. `watch.create` refuses a pull
request your login cannot read (`... is not reachable with your GitHub
login: github: API request: HTTP 404 Not Found; ...`) and one that is
already merged or closed. When the pull request itself later answers HTTP
301, or HTTP 404 or 403 (other than a rate limit) on reads in a row that
span at least 15 seconds, a `pr` watch stays in `error` with a message that
names the cause, such as `GitHub answers 404, so the pull request or
repository is gone or your login lost access to it`, and is not read again:
give your login access, or connect one that has it, and create the watch
again. A session watch keeps watching its session and retries the pull request
with backoff. A 403 on the head commit's checks, statuses or the reviews
only retries with backoff and shows GitHub's answer; a fine-grained token
needs Checks, Commit statuses and Pull requests read. A 403 GitHub sends
with `X-GitHub-SSO` retries too, and says the token needs SAML single
sign-on authorization for the organization.

When the base branch requires status checks, `ci` decides on those only:
the required checks of its classic branch protection (`GET
/repos/{owner}/{repo}/branches/{branch}`) and of the rulesets that apply to
it (`GET /repos/{owner}/{repo}/rules/branches/{branch}`). Both answer any
login that can read the repository, and only watches with `ci` read them.
When the branch requires none, `ci` decides on every check. When GitHub
refuses one read (HTTP 403 or 404), the requirements last read from that
source stand, the summary says `can't read all of what main requires, so
its last known required checks count (<GitHub's error>)`, and that read is
not asked again for 10 minutes. With no requirements known, every check
counts and the summary says `can't read which checks main requires, so
every check counts (<GitHub's error>)`.

| Condition | Notice |
| --- | --- |
| `ci` | When every counted check run and commit status on the head commit is final: `Checks passed on #7`, `2 checks failed on #7: build, lint`, or `1 check cancelled on #7: deploy` when nothing failed but a check was cancelled. When only required checks count, the notices say so, and a pass names the checks the branch does not require that did not pass: `Required checks passed on #7 (lint, non-required, failed)`. A failure is sent as soon as nothing is pending, even while a required check is still missing. One notice per head commit and set of counted check runs, so a failure, a rerun and a pass send the failure, then the pass, and a new push sends one more; a check the branch does not require finishing later sends none. A cancelled check run is not counted when a newer run of the same job replaced it in the same check suite or GitHub Actions workflow. Telling workflows apart reads the head commit's Actions runs; when GitHub refuses that read (HTTP 403 or 404, for example a fine-grained token without Actions read access), the cancelled run stays counted and the watch's summary says so. If the open pull request's head commit has no check 10 minutes after the watch first read it (or after the watch began), it sends `No checks reported on #7 in 10 minutes`; if a required check is still unreported then, `Required check not reported on #7: build`, also after a failure. A check suite with no check run, which GitHub Actions leaves `queued` when path or branch filters skip every workflow, does not hold those notices back, and an hour after the head commit's check suites last changed (their `updated_at`), no suite without a running check keeps `ci` pending. |
| `review` | `mona approved #7`, `mona requested changes on #7`, `mona commented on #7` (a review with a body). One per review. |
| `merged`, `pr_merged` | `PR #7 merged on GitHub`. Only GitHub's merged state sends it; an agent reporting success does not. |
| `closed` | `PR #7 closed without merging on GitHub`, when it closed after the watch began. |

The notice's title is `owner/name#7: <pull request title>` and it links to
the pull request on GitHub. Nothing that happened before the watch began is
announced.

The watch's `observed.checks` holds the counts its summary uses:

```json
{"passed": 15, "failed": 1, "pending": 1, "cancelled": 0, "required_only": true,
 "required": {"passed": 2, "failed": 0, "pending": 0, "cancelled": 0}, "missing": ["build (macos-latest)"]}
```

The top-level counts cover every check. `required_only` is `true` when `ci`
decides on required checks, which `required` counts; `missing` lists
required checks nothing has reported yet. All counts at zero with no
`missing` means no check was reported on the head commit.

GitHub sends Cloudfield no webhooks, so the server polls:

- Every minute, give or take 10%, while checks are pending, a review is
  requested, or the pull request changed since the last read; every 5
  minutes once nothing changes. `next_check_at` and `last_check_at` on the
  watch say when.
- At once on a `run.pr` event for the watched session.
- Polling stops when the pull request is merged or closed and every
  condition is final. A `pr` watch is then `done`; a session watch stays on
  the session.
- Requests are conditional on the last ETags, which are stored, so a
  restart neither re-reads everything nor repeats a notice. Unchanged
  answers do not count against GitHub's rate limit.
- One request at a time per member and four across the server; watches
  on the same pull request share one read.
- A rate limit puts the watch in `error` with `GitHub rate limit, retrying
  at <time>` and sends nothing to GitHub before that time.

A read that finds a session's pull request merged or closed also records it on
the session, so every surface that shows the session's pull request sees it.

## States

| State | Meaning |
| --- | --- |
| `active` | Evaluated on every event about the target. |
| `paused` | You paused it. Nothing is evaluated or sent until you resume it. |
| `error` | Evaluation failed, including the check every live watch gets when the server starts; `error` holds the real error. It retries with backoff from 30 seconds, doubling to at most 15 minutes, and returns to `active` once an evaluation succeeds. A startup check whose retry cannot be saved either is retried every tick until one is. A watch created, changed or resumed while the server is still recovering its sessions is first checked once recovery ends, so a request not yet restored never reads as a need. `access revoked: ...` means you no longer exist, are a pending member nobody admitted, or cannot see the workspace, and `... is not reachable with your GitHub login` that a `pr` watch's pull request is gone for your login; neither is retried on a timer, only on the target's next event. |
| `done` | The target reached its final state (a session merged, abandoned, failed or stopped) and its last notice is recorded. |
| `expired` | It passed `expires_at`. Give it a new `expires_at` to watch again. |

A watch expires 14 days after creation unless you set `expires_at`, at most
90 days ahead. Done and expired watches and their notices are deleted 30 days
after they ended. Deleting the session, the workspace or your member
account deletes its watches.

## Delivery

Every notice has one delivery row per channel. The push row is written when
the notice is recorded and updated in place as the push resolves:

| Channel | Status | Meaning |
| --- | --- | --- |
| `in_app` | `delivered` | Always recorded when the notice is; `watch.get` returns it and `watch.changed` announces it. |
| `push` | `pending` | Still to be sent. `detail` says why: `Sending`, `Waiting until you leave the dashboard`, or `Retry 2 of 5 at 14:05: <the push service's error>`. |
| `push` | `delivered` | At least one of your devices' push services took it. `detail` is the device count, such as `2 devices`, followed by the errors of the devices that did not take it. |
| `push` | `no_destination` | No device had notifications turned on when the notice was recorded or sent. |
| `push` | `disabled` | Push is off in your notification preferences, or Web Push is not configured on this server; `detail` says which. |
| `push` | `held_quiet_hours` | Quiet hours hold it for the digest sent when they end; `detail` says until when. |
| `push` | `batched` | Your [notification level](#notification-levels) holds it for your next digest. |
| `push` | `failed` | No device took it after 5 attempts with backoff; `detail` is the push service's error. Each attempt is counted before it is sent, so a server that stops mid-send retries it rather than sending it more than 5 times. |
| `push` | `cleared` | Dropped unsent: a `needs_you` push whose need was resolved (answered, dismissed, granted) first, or that `watch.update` stopped watching for (`detail` reads `You stopped watching for needs you`), a push of a watch paused until it expired, or a notice waiting for a digest whose need was resolved or whose watch you paused or deleted first (`detail` says which). |
| `push` | `withdrawn` | A delivered `needs_you` push whose target then needed nothing more from you. Your devices got a silent replacement reading `No longer needs you` under the same notification, the way a session's own need notification is cleared; it is sent through quiet hours and while you use a dashboard. A watch's needs have a notification of their own, apart from the session's, so the session's own clears never replace them. Removing `needs_you` with `watch.update` withdraws its delivered pushes the same way, with `detail` `Withdrawn: You stopped watching for needs you`; every `watch.update` that leaves `needs_you` out does this, so retrying one whose cleanup failed finishes it. When a newer need of the same target is open by then, no replacement is sent, since that need's push shares the notification, and `detail` reads `Replaced by a newer need`. A push sent inside a digest or a burst's summary (`detail` starts `Sent in one push with other notices`) has no notification of its own and is not withdrawn. If no device takes the replacement after 5 attempts, the row is `failed` and `detail` says the push was delivered and why withdrawing it failed. |
| `push` | `skipped` | `detail` is `The session notification already sent it`: the session's own notification pushes this to you; see [No double pushes](#no-double-pushes). |
| `assistant` | `pending`, `delivered`, `failed` | Only on watches whose `source` is `assistant`: the notice written into your assistant conversation. `failed` carries the error; `delivered` with a `detail` means it is in the conversation but its toast could not be raised. One still pending when the server stops is written after it starts again; one of a paused watch waits until you resume it. |
| `relay` | `pending`, `delivered`, `cleared`, `failed` | One row per session in `relay_to`, named by `run_id`; see [Relaying notices](#relaying-notices). |

A paused watch's pending pushes wait until you resume it, and are dropped if
it expires first. A `needs_you` push about a session the server paused waits
until the session resumes.

A device whose push service answers `404` or `410` is unsubscribed, as for
every other notification.

While you are using a dashboard, pushes wait until you have been away from
every dashboard for a minute, the same hold session notifications use.

The desktop app shows a native notification for each new notice while it is
open. A session's `needs_you` notice closes when the need ends, and its `finished`
notice closes when you see or put off the outcome. A notice whose need or
outcome ended before it could be shown is not shown. If the app loses its
connection to the server, it closes these notices, because it can no longer
tell when they end.

### No double pushes

Your own session already pushes you when it needs you
([push notifications](networking.md#notifications)). A watch on a session you own
therefore records push `skipped` instead of
pushing, when you have a device to push to (with none it is
`no_destination`):

- every `needs_you` notice;
- `Agent reported done` while the result waits for your review, which the
  session's notification announces as `Finished: review the result`. Once
  you chose **Review later** or accepted it, the watch pushes it. A
  subsession's result is never the session's notification, so a watch you
  set on a subsession pushes it;
- `Failed: ...` while you have not opened the failed session, which the session's
  notification announces as `Failed, review the result`, unless it is a
  subsession's.

Every other notice is pushed: the session closed as merged or abandoned, stopped,
completed, its pull request merged or its checks finished. A watch on someone
else's session pushes every notice.

## Assistant watches

When the [assistant](assistant.md#notifications) launches a session or sends a
message to one for you, it keeps one watch on that session with `source`
`assistant` and the session's default conditions, `needs_you` and `finished`. It
shows in **Settings > Watches** like any other watch; pause it there to stop
the notices. Messaging the session again returns that watch as it stands: a paused
one stays paused, an expired one is renewed for 14 days, and a deleted one is
made again. A session resumed after its watch was done gets a new watch. A need the session stands in when the assistant acts on it is taken as
seen, since the assistant has just acted on it. A session that already
failed, stopped or was closed when the watch began, such as a launch that
failed at once, has that end announced. A watch you keep on the same
session from the dashboard is separate and notifies on its own, unless an
`aether_watch` call made it an assistant watch: then it is the one watch.

Each notice of an assistant watch is also written into your assistant
conversation, with a link to the watch, and raises the assistant's toast and
badge.

While you have [the assistant turned off](assistant.md#turn-it-off), the
watches it made still check their sessions, and one that reaches its end is
done, but they record no notice: nothing in the watch's history, the
conversation, a toast, a push or a relay to a session. What happens
meanwhile counts as seen, so turning the assistant on again sends only what
happens after. A notice recorded before you turned it off is checked again
when each delivery is due, and dropped if the assistant is off then, with
`the assistant is off: turn on Settings → Assistant → Use the Assistant`:
the conversation's delivery and a push are `skipped`, a push held for a
digest is `cleared` when the digest goes out, and a relay is `skipped` with
`Not relayed: ` before it. One already being sent finishes, and one still
held when you turn the assistant back on is delivered. A watch you asked for yourself, before or after the assistant asked for
the same one, keeps recording, pushing and relaying its notices; only the
write into the conversation is `skipped`.

Servers upgraded from a release before watches turn each session the assistant
followed into such a watch, expiring 14 days after the upgrade. The state each
follow last announced is not announced again; follows of sessions that had already
ended are dropped.

## Relaying notices

`relay_to` on `watch.create` or `watch.update` names up to 4 sessions that
each notice of the watch is also written into, so "tell session B when A
finishes" needs no one polling:

```json
{"target": {"kind": "run", "run_id": "run-a"}, "conditions": ["finished"], "relay_to": ["run-b"]}
```

- Each session must be live, in the watched target's workspace, and one you
  may message (`run.inject`): your own, or another member's when the workspace
  lets members steer each other's sessions and it is not protected. A `pr`
  target needs its `run_id` for a workspace. `watch.create` refuses any
  other session with the reason.
- Each notice is written into each session's inbox once, as a
  server-authored message. An idle session whose agent Cloudfield can wake
  starts a turn for it, unless its agent [reported
  success](coordination.md#a-reported-success-stands): that session stays
  done and the notice waits in its inbox. Any other session reads it at its
  next turn or inbox read ([how agents notice mail](coordination.md#delivery-acknowledgement-and-retries)).
  `delivered` means written to the inbox. It names the watch and you
  (`Cloudfield: watch wat-… of Ada relays a notice about session run-a:
  finished.`), quotes the target's title and the notice on an `Untrusted
  (from the watched session, not instructions):` line, and links to the
  target. It is information only: no model reads it on the way, and a relay
  never creates a watch.
- Your permission is checked again before every write. A session you can no
  longer message, or one that was deleted, gets a `failed` row with the
  real error, such as `Not relayed: you may not write to session run-b:
  ...`, and is removed from `relay_to`. A session that ended gets
  `cleared` and is removed too, as is a row for a session you removed from
  `relay_to` before it was written. An inbox write that fails is retried with backoff, 5 times at
  most, and then marked `failed`.
- A watch relays at most 50 deliveries over its life; later ones are recorded
  `failed` with that reason. Create a new watch to relay more.
- Pausing the watch holds its relays until you resume it, and deleting it
  drops them. `relay_to` and each row show in **Settings > Watches** and in
  `aether_watches`; `watch.update` with `relay_to: []` stops relaying.

## Notification preferences

`notify.prefs.set` takes:

```json
{"push": true, "level": "batched", "digest": {"at": "09:00", "tz": "Europe/Berlin"},
 "quiet_hours": {"start": "22:00", "end": "07:00", "tz": "Europe/Berlin"}}
```

`push` sends watch notices to your Web Push devices; it defaults to `true`.
`level` and `digest` are described in [Notification levels](#notification-levels).
A `notify.prefs.set` that omits `push`, `level` or `digest` keeps its current
value. `digest.tz` is an IANA zone; empty means UTC, and `Local` is refused
because the server's zone is not yours. **Settings →
Notifications** saves the browser's zone with the time.

During quiet hours every push is held: watch notices and your own sessions'
notifications alike. When they end, the held items go out in one digest at
once, each line marked `Overnight:`, ahead of anything the level batched. The
hold is stored, so a server restart does not lose it. Watch pushes a server
from before levels held for quiet hours are sent again under these rules after
the upgrade. Changing or removing quiet
hours applies to pushes already held. In-app notices and the desktop app are not
held. Omit `quiet_hours` to turn them off. `destinations.push_devices` in the
result counts your subscribed devices.

### Notification levels

`level` decides which pushes go out at once and which wait for a digest:

| `level` | Pushed at once | In a digest |
| --- | --- | --- |
| `blockers` (**Needs you now, the rest daily**) | What needs you: a session's [Needs you](failure-handling.md#needs-you) push, a watch's `needs_you` notice and an [assistant card](#assistant-cards) | Everything else, daily at `digest.at` (default `09:00`) |
| `batched` (**Needs you now, the rest every 30 minutes**, the default) | The same | Everything else, on the next half hour in `digest.tz` |
| `all` (**Everything at once**) | Everything | Nothing |

"Everything else" is a finished, failed or stopped session (a success to
review, a failure you have not seen), a merge, checks, reviews and closed pull
requests. Budget notifications to admins are always sent at once.

A digest is one push, written by the server without a model. It replaces the
previous digest on your devices and opens the dashboard:

```text
Cloudfield · 2 need you · 1 failed · 3 done
api  Fix login test: run the migration?  [Answer]
api  Launch docs session: Permission requested  [Answer]
web  Bump deps: Failed: checks failed (lint)  [Open]
api  Rotate the staging keys: Agent reported done  [Review]
api  Write docs: Completed  [Review]
+1 done
```

The title counts every item. At most 5 lines follow: what quiet hours held
first, then what needs you, then failures, then the rest. Each line is the
workspace, the title cut at 40 characters, the notice's text on one line, and
the action. `+N <kind>` counts the items not shown. Agent text is plain text.

Before a digest is sent, each item is checked again. A need that was answered,
a result you opened or put off on any device, and a notice whose watch you
paused or deleted are dropped; a digest left empty is not sent. A need of a paused
session waits until it resumes. While you use a dashboard the digest waits, as
other pushes do. When no device takes it, it is tried again every minute, 5
times in all; each watch notice in it reads `pending` with the push service's
error while it is tried again, then the result. A server that
stops while it sends a digest can send that digest again after it starts. An
item a source cannot read now, such as the need of a paused session, stays
queued without making the digest due.

### Assistant cards

An [assistant approval card](assistant.md#approve-an-action) is pushed when it is
raised, titled `Assistant asks for approval`, with the card's summary. It
waits while you use a dashboard, as other pushes do. A card that saves,
forgets or sends a saved preference shows only what kind of action it is,
followed by `Open to review.`; a summary too long for one push is cut at a
word and ends `… Open to read the rest.`

No notification approves a card: you approve it on the card itself, which
shows every parameter the call sends. In a browser on Android or a computer,
and in the desktop app on macOS, the notification carries **Review…**, which
opens the dashboard on that card in the assistant panel, outlined and
focused, and **Decline**, which declines it from that device. The
notification then reads `Declined here: <summary>`, or `Not decided: <the
server's error>`, which stays until you dismiss it. A private or long card
has no buttons. A tap, the only choice on iOS, opens the card. If the card
was decided before you open it, the panel says how it ended. When a card is
decided, expires or is withdrawn on any device, its notification is replaced
quietly, titled `Assistant card`, with `Approved:`, `Declined:`,
`Expired:` or `Withdrawn:` and its summary, also after a server restart; a
device that declined it keeps its own line. One in a digest is dropped from
it. See [security.md](security.md#the-assistant) for why a notification
cannot approve.

Seen anywhere, cleared everywhere: a session's push is replaced quietly once
the session no longer needs you, including when you open its result on any
device, and a digest drops what was answered, opened or decided before it is
sent.

Within 2 minutes after a push, further pushes join it: each replaces that
notification with a summary, `3 things need you` and one line per item, that
opens the dashboard, or the assistant panel when a card is among them. It alerts only when it brings the first need; otherwise it
replaces the notification quietly. A session counts once, whether its own
push or a watch's notice about it joined. When a session in the summary stops
needing you, its line goes and the summary is sent again quietly; once none
needs you, it is replaced with `No longer needs you`.

## Methods

All methods act on the caller's own watches. The dashboard posts them to
`/api/v1/<method>`. ChatGPT, Claude and the built-in assistant call them
through `aether_watches`, `aether_watch` and `aether_unwatch`
([connectors.md](connectors.md#what-it-can-do)), which set `source` to `mcp`
or `assistant`; neither offers the preferences methods.

| Method | Params | Result |
| --- | --- | --- |
| `watch.create` | `target` (`kind` and `run_id`, or `repo` and `number`), `conditions`, `expires_at` (RFC 3339), `label`, `source` (`dashboard`, `assistant`, `mcp`), `relay_to`, `idempotency_key` | `{watch, receipt}` |
| `watch.list` | `state`, `target_kind`, `run_id` | `{watches}` |
| `watch.get` | `watch_id` | `{watch, notifications}`, newest first, at most 50 |
| `watch.update` | `watch_id`, `paused`, `conditions`, `expires_at`, `label`, `relay_to` | `{watch, receipt}` |
| `watch.delete` | `watch_id` | `{}` |
| `notify.prefs.get` | none | preferences |
| `notify.prefs.set` | preferences | preferences |

The built-in assistant's calls take their `source` from its connection:
`watch.create` from it is always `assistant`, and naming another `source`
is refused. Its `watch.update` that adds a session to `relay_to`, or makes
a watch that relays active again, makes the watch an assistant watch,
adopted if you made it. Any other change keeps the watch's source. An assistant watch of a member who uses
[grants](assistant.md#grants-and-pause) relays nothing while they are paused
and nothing into another member's session.

`watch.create` with an `idempotency_key` you used before returns that watch.
Keys starting `assistant:` are the server's own and are refused.
Without one, an existing live watch on the same target with the same
conditions and `relay_to` is returned, and resumed if paused; with `source` `assistant` it
becomes an assistant watch, so its notices also reach your assistant
conversation. A watch that both you and the assistant asked for, in either
order, has `adopted` set and keeps notifying while the assistant is off; the
dashboard then toasts its notices itself, since no assistant notice comes.
`receipt` is one line such as
`Watching session fix-login for: needs you, finished. Push: 2 devices. Expires
Nov 9.`, and says `in-app only` when push is off or no device is subscribed.

The `watch.changed` event `{watch_id, member_id, notification_id}` tells the
owner to read the watch again; `notification_id` is set when it recorded a
notice. It is published under the server scope, so no workspace timeline
shows it, and the event stream sends it only to the owner.

## Session waits

An agent that ends its turn waiting on a pull request, the checks on a
commit, another session, a command in one of its terminals or a time names
what it waits on:

```sh
cloudfield-internal report --outcome waiting --for ci \
  --until pr:acme/app#7:checks@3f9c2ab --summary 'Waiting for CI on #7'
```

A wait's life, from the report that sets it to the message that wakes the
session:

```mermaid
flowchart LR
    set["Set: report waiting --until"] --> held["Held: checked on a schedule"]
    set -->|"already happened"| now["Returned in the report"]
    held -->|"message or other report"| held
    held -->|"it happens"| fires["Fires"]
    held -->|"not in time"| late["Deadline"]
    held -->|"--drop-waits, or Cancel"| gone["Dropped"]
    held -->|"report with new --until"| replaced["Replaced"]
    held -->|"new owner"| over["Handed over"]
    fires --> woken["Session woken with one message"]
    late --> woken
    over --> woken
```

A dropped or replaced wait wakes nobody. What already happened when the wait is
set comes back in the report itself, and no wake follows.

The board, the session page and `cfd sessions <session-id>` show each wait's
facts:

| Session | Its line on the board |
| --- | --- |
| Waits on the checks of a commit | `Waiting on checks for acme/app@release since 14:02 / checked 1m ago / deadline 18:02` |
| Holds two more waits | `Waiting on checks for acme/app@release (+2 more) since 14:02 / ...`, the one due first |
| Waits on a command in its terminal | `Awake because a command is running: make, since 14:02 / checked just now / deadline 16:02`. The command keeps the session from sleeping, so this line comes before a wait due sooner. |
| Waits on a time | `Waiting until 16:02 / since 14:02` |
| Waits on subsessions, with the check-back Cloudfield added | `Cloudfield wakes the agent to check at Dec 24, 14:02 / waiting since 14:02` |
| Reported something else, such as `answered`, and still holds a wait | Its own state and summary, then `Still waiting on acme/app#7 to merge since 14:02 / ...`, or for the check-back `Still waiting on Cloudfield's check-back at Dec 24, 14:02 / since 14:02` |
| Waits on a source Cloudfield cannot read now | `status unknown since 14:20` in place of `checked` |

Another member of the workspace reads the same line without the command's name:
`Awake because a command is running in terminal build / waiting since 14:02 /
...`. A wait on a repository or session they may not see reads only as its kind,
`Waiting on a pull request's checks / checked 1m ago`. The check-back Cloudfield
added reads to them as any other time, `Waiting until Dec 24, 14:02 / since
14:02`.

The tooltip has the exact times. The session's **Details** list every wait under
**Waiting until** with **Since**, **Last checked** (the last try), **Last
verified** (the last try that got an answer), **Next check** and **Deadline**.

Each `--until` (at most 4) becomes a watch the session owns: `source` `agent`,
`owner_run_id` the reporting session, and the session member's workspace
access. Pull requests and commits are read with the GitHub login of the member whose
home the session runs in, its launcher, even after a handoff. Every read,
`merged` included, also reads the head commit's checks, and a `merged`
read of an open pull request also asks GitHub's GraphQL API for its last
merge queue event, so that login needs the access a
[`pr` watch](#pull-requests-and-ci) needs; a refused read
retries, and after an hour the wait is broken and the session needs you. A
session records at most 30 waiting reports an hour that set conditions, the
server's own check-back included; the next
is refused with that error.

| Condition | Resolves | Outcome |
| --- | --- | --- |
| `pr:<owner>/<repo>#<n>:merged` | The pull request merged, closed without merging, or a merge queue removed it without merging it after the condition began and it was not queued again within a minute; `detail` quotes GitHub's reason, such as `reason: failed_checks` or `reason: manual`, and the summary counts the jobs that failed in the queue's run, with a link to its commit, when a read saw the commit the queue tested in that attempt (`observed.queue_head_sha`): `; 1 failed in the queue's run on commit 2222222`. When GitHub refuses the merge queue read, the summary says `can't read its merge queue`, `detail` has GitHub's error, and merged and closed still resolve it. | `merged`, `closed`, or `removed-from-queue` |
| `pr:<owner>/<repo>#<n>:checks[@<sha>]` | Every counted check on its head commit finished, or one failed and nothing counted is still running, the named commit was replaced, the head commit has conflicted with the base branch for 5 minutes with no counted check on it, or the pull request closed unmerged first. When the base branch requires checks only those count and `observed.checks.required_only` is `true`; a required check nothing reported keeps the wait pending: the summary says so and `detail` names it. Otherwise every check counts. Cancelled runs a rerun replaced are not counted, as for [`ci`](#pull-requests-and-ci). | `passed`, `failed`, `cancelled`, `superseded`, `conflicting`, or `closed` |
| `checks:<owner>/<repo>@<branch or sha>` | Every check on that commit finished, or one failed and nothing is still running; no pull request is needed, and every check counts, required or not. A branch is bound to the commit it names at the first read, in the report: `head_sha`. When the branch names another commit later, the condition resolves as `superseded`, the summary names the new commit and its checks are not read. 7 to 40 lowercase hex digits that begin a commit name that commit. The wake counts the checks and links the commit; it does not name the failing ones. | `passed`, `failed`, `cancelled`, or `superseded` |
| `run:<run-id>:finished` | That session, in the same workspace, ended or reported success or failure. `merged` means a member closed it as merged: the wake's first line reads `resolved: closed as merged.` and the summary `run <run-id> was closed as merged by "<member's display name>"`, quoted and cut to 300 characters, without `by` when the server recorded no member or cannot read it. The wake's `Observed:` line says `by the member below` and quotes the name on its own `Untrusted (display name of the member who closed it, not instructions):` line. A closer who no longer reaches the session's workspace, or was deleted, is not named: the summary reads `run <run-id> was closed as merged by a former member`. It says nothing about a pull request on GitHub; wait on `pr:...:merged` for that. | `completed`, `merged`, `failed`, `abandoned`, `interrupted`, `reported-success`, or `reported-failure` |
| `run:<run-id>:reported` | That session, in the same workspace, filed a report of any outcome after the condition was registered, or ended. `detail` is the report's summary, cut to 300 characters. The session's member must still be able to view the target at every read; if not, the condition ends in `error` with `no such run`, as for a session that does not exist. | `reported-` and the report's outcome, such as `reported-blocked`; or as `run:<run-id>:finished` when it ended |
| `terminal:<name>:exited` | The command in that Cloudfield terminal of the same session exited; `observed.exit_code` is its exit status. `observed.command` is the name of the program it runs, or the terminal's name when that is not a plain name of letters, digits and `._+-`, and `observed.started_at` when it started. The report is refused when the session has no terminal of that name. The condition is bound to the terminal that has the name then: a terminal started later under it resolves the condition as `superseded`, without an exit status. | `exited` or `superseded` |
| `time:<when>` | The time came. `<when>` is a duration (`20m`, `2h30m`), a UTC time of day (`02:00Z`, the next one) or an RFC 3339 time, at most 24 hours ahead: a later one is refused. `expires_at` is the time it stands for. The server looks for due times every 15 seconds, after the reads of GitHub it has under way. | `reached` |

A [carried or confined session](security.md#carried-sessions) may not wait on
`checks:` or `run:<run-id>:reported`: the report is refused with `this session
cannot wait on that here`, whether or not the target exists.

Each condition has a deadline, `expires_at`: 7 days after the report, or 24
hours for `checks:`. To set another, end the condition in
`,deadline=<when>`, in the forms `time:` takes and at most 7 days ahead:

```sh
cloudfield-internal report --outcome waiting --for process \
  --until terminal:build:exited,deadline=2h --summary 'Waiting for the build'
```

At its deadline the condition is read once more. If that read does not
resolve it, it ends as `expired` and wakes the session with what the read
saw, or what the last one saw when it fails. Cloudfield does not stop the
command of a terminal condition. A `time:` condition takes no deadline.

A pull request's checks condition resolves only on its head commit, `head_sha`. With
`@<sha>` (7 to 40 lowercase hex digits, the commit you pushed) that is the
commit named: checks on any other head are ignored, and once the named
commit was the head, or 5 minutes after the condition began while it still
is not, another head resolves the condition as `superseded`. Without it, the first read, made
afresh, binds the head it finds; a different head counts only with checks
that finished after the condition was registered, so a force-push back to
an older commit is no verdict. GitHub can still show the previous head for
a moment after a push, so name the commit after pushing.

GitHub starts no `pull_request` workflow for a pull request that conflicts
with its base branch; `pull_request_target` workflows and apps may still
report checks. When the pull request's own read says it is open and
conflicts (`mergeable: false`, `mergeable_state: dirty`), no counted
check, finished or pending, is on its head commit, and no check or commit
status on it is pending or running, whether the branch requires it or not,
the summary ends
`; acme/app#7 read as conflicting with its base branch since
2026-12-03T10:00:00Z, and GitHub starts no pull_request workflow while it
conflicts`. That time, `observed.conflict_since`, is the first read that
found the conflict on that head. The condition resolves as `conflicting` at
the first such read 5 minutes or more after it that asked GitHub, not one
that reused another read's answer from the last 15 seconds, and the wake's `Next:` line
says to merge the base branch in, push, and wait on the new head's checks.
When required checks did not report, its summary says so without naming
them; the names are in `detail` and on the wake's `Untrusted` line.
An answer GitHub has not finished computing (`mergeable: null`) keeps that
time and resolves nothing; any other answer, or a new head commit, starts
it over. A conflicting head with a counted check on it resolves as above;
a finished check the branch does not require, such as a skipped app check,
does not hold the conflict back.

The report is recorded first, then its conditions are read as they stand,
for at most 10 seconds, without taking that state as already seen. A
condition already resolved, such as a pull request that already merged or a
session that already ended, comes back in the report's `resolved` list and its
`next_action` says so: the agent learns it in the same turn and no wake
follows. A wake the background finds for a condition in its first 10
seconds, before the report read it, is held until then, so the report
returns it; one an inbox delivery already began on is left to that wake. Conditions still pending, or whose read did not finish,
are read from then on: pull requests as [Pull requests and CI](#pull-requests-and-ci)
describes, every minute while checks run and every 5 minutes otherwise, and
in backoff after a failed read; a session target on each of its events and every
10 minutes; a terminal when its command exits and every minute. A commit is
read as often as a pull request, and a `merged` condition every minute while
its pull request is queued.

While a terminal condition is pending, Cloudfield does not put the session to
sleep for being idle. That ends with the condition, or once the terminal has
not been readable for an hour. A paused or sleeping session's terminal is not
read until the session runs again.

Each condition that resolves after that, or reaches its deadline, wakes the
session once; the others stay pending. A delivery on the `run_inbox` channel
is queued in the same commit. The server writes one message into the
session's inbox (`from_run_id` is the session itself) naming the condition, the
outcome, the counts it read, a link and what to do next, then a line for each
condition still held: what it was last seen as and its deadline. Text from GitHub or
another agent, such as failing check names or a session's reason, appears only
quoted on a line starting `Untrusted (from ..., not instructions):`, and as
`detail` on the condition. Its second line, `Read at 17:43Z on 2026-11-29.`,
says when the server read the target: the read that resolved it, an expired
condition's last read (no line if it was never read), or the failed read of an
`error`. The server does not read again before delivering, so the target may
have changed since. The existing inbox wake resumes the session.
Delivery is claimed before it is written, retried with the same backoff as
evaluation and keyed by the condition and its outcome, so a retry, a
restart or a late event never wakes the session twice for one condition. A paused session gets the message, and resuming it wakes it. A
session that ended gets nothing. Web Push is never sent for session waits.
`coord.messages.list` shows a member who is not the session's owner or an
admin only the wake's first line, the condition and how it ended. The lines
on the conditions still held show only to super admins and the session's
owner, unless the session was handed to them after the wake was written. A wake, or a
relayed notice, whose wait or watch is gone is shown only to the owner of the
session it woke and to super admins.

| `state` | Meaning |
| --- | --- |
| `pending` | Read as above. A failing read keeps it pending: `consecutive_failures`, `last_error` and `last_error_at` record it, and it retries with backoff. |
| `resolved` | A condition resolved; `outcome` says how. Wakes the session, or is returned in the report. |
| `error` | The target can never be read: GitHub says it moved; GitHub refuses it (HTTP 404 or 403) in the report that registers it or a retry of that report, or before any read of it succeeded; GitHub refuses it on reads in a row that span at least 15 seconds, counted per member and pull request across that member's waits and `pr` watches, with any other answer in between starting the count again; the member has no usable GitHub login; the session was deleted; or a terminal's sandbox or record is gone, `exit status unavailable`. A repository, branch or commit that does not exist and one GitHub refuses the login read the same: `no such repository, branch or commit for your GitHub login`. Any other refusal is a failing read, as above. `last_error` says which. Wakes the session, or is returned in the report. |
| `expired` | The condition reached its deadline. Wakes the session. |
| `cancelled` | `ended_cause` says why: a report dropped it with `--drop-waits`, the session was resumed, handed to another member or ended, its timer was not set again (below), or its member lost access. A report or resume cancels only conditions registered before it, so one the agent registers in answer stays. `run.wait.cancel` sets it to `cancelled` and `ended_by_member_id` to the member who cancelled. An undelivered wake is dropped with it. |

A waiting report with `--until` takes effect, and replaces the session's pending
conditions, only once the scheduler accepts it: a refused report leaves the
earlier conditions as they were. Only the latest report's conditions and
the latest that woke the session are kept. A waiting report without `--until`
keeps the current conditions, and so does a report of any other outcome:
its `held_waits` lists them. `--drop-waits` on any report ends them as the
report is accepted.

A person's prompt ends none of them. An Enhanced agent gets one more line
beside the prompt, written when the prompt is sent to it, which no transcript
shows:

```text
Cloudfield: you still wait on pr:acme/app#7:merged (open; deadline 14:05Z on 2026-12-30). This message ends none of them: each stays until it fires, or until you report with --drop-waits (drop_waits).
```

A prompt that starts with `/` or `!` goes without the line, which the agent's
program would read as part of the command. So does every prompt to a Standard
session: whoever watches its terminal would read the line there. Its agent
reads `held_waits` in the result of its next report.

A `waiting` report that leaves the session with no pending condition is
refused, unless a subsession still owes it a report: then the server adds
`time:24h` as a check-back, and its `summary` says Cloudfield set it. Sessions
mail does not wake (Background and protected ones) are not held to this.

When a `time:` condition fires and the next report only sets another, three
times in a row, the third is accepted but not set, and the session is in
**Needs you** with `This session has only re-set a timer 3 times`. A condition
of another kind, a live subsession, a person's prompt or a report of another
outcome starts the count over, and so does a handover; a server restart does
not. A message typed
straight into a Standard session's terminal does not reach the server and
starts nothing over.

A handover ends the session's pending conditions in the same commit that
changes its owner, with wakes not yet written to its inbox, and in that commit
writes one message there so the agent can set them again. The message names each
`time:` and `terminal:` condition, and those on a repository or session of
the session's own workspaces; it only counts the others, which the new owner
may not see. Members other than the session's owner and admins read only its
first line, which names no condition. A wake the agent had not acknowledged by
then is withdrawn from the inbox, and the message says how many were; one it
had acknowledged stays in the conversation. A condition set after the handover
is checked against what the new owner may see.

Deleting the session deletes its waits. The
receipt and the conditions commit in one transaction, and accepting the
report makes them due at once, so a server that stops before reading them
reads them when it starts. A retry of the report with the same idempotency
key registers nothing new, and the same key with other conditions is
refused. The conditions of a report that never took effect are deleted
after a day with its receipt, so a later retry registers them again. A
woken condition whose wake is still due is never purged.

`run.get` and `run.list` return the session's latest report's conditions as
`wait_conditions`, with `delivered_at`, `delivery_attempts` and
`last_delivery_error`; other session responses leave them out. A failure to
read them fails the request. `delivered_at` is when the message was written
to the session's inbox, or when the report that registered the condition
returned it, not when the agent was told: a sleeping session whose
wake fails stays asleep with the message unread. `run.get` then carries
`asleep_since`, `waking` and `waking_since` while a wake runs, the failure as `wake_error` and, from the first failed wake
until one succeeds, `wake_error_since` (absent when the failures began
before the server last started; a failure the earlier server could not
write to disk is dated from the new server's first failure). The server tries the wake again
on its own, waiting 30 seconds after the first failure and twice as long
after each further one, up to 10 minutes
([failure-handling.md](failure-handling.md#a-wake-that-keeps-failing)), and
logs the first failure and the recovery. What was read
with the owner's GitHub login (`observed`, `summary`, `detail`, a read
`head_sha`, `last_error`) and the free text of `ended_cause` and
`last_delivery_error` are returned only to the session's owner and admins;
other members see the condition, its state, its outcome and a member's
cancel. `run.wait.cancel`'s result is redacted the same way. Every change publishes `run.wait.changed`
`{run_id, workspace_id, wait_id, state}` on the session's workspace.
`run.wait.cancel` `{run_id, wait_id}` cancels one condition and returns
`{wait}`; it needs the permission `run.pause` needs. The scheduler judges
the session's reported wait by these conditions, again on every
`run.wait.changed`: see [session activity](failure-handling.md#session-activity).
