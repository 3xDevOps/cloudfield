# Dashboard gateways (`cfd gui` and `cloudfield-server --web-port`)

The embedded dashboard is served through two transports. `cfd gui` serves
it on the user's machine and proxies the shared API and WebSocket surfaces to
the linked server. `cloudfield-server --web-port` serves the same bundle directly
over HTTPS on the server's tailnet addresses. Both use `internal/webgate`, so
routes, framing, timeouts, close reasons, capability checks and the control
method shapes are the same; only authentication, backend and machine-local
surfaces differ. See [dashboard gateway security](security.md#the-dashboard-gateways).

`cfd gui` uses a token on its loopback listener and an SSH-backed backend.
The server gateway has no browser token: Tailscale WhoIs identifies the source
address on every request, and the request is dispatched in-process for that
member.

## Which gateway serves what

A server with `web-port` set serves the same dashboard over HTTPS on its
tailnet addresses, identifying each request by Tailscale WhoIs
(`internal/servergw`; how to turn it on and what it needs are in
[networking.md](networking.md#the-dashboard)). Everything below describes both
gateways except where this table says otherwise: the routes, framing, timeouts
and close reasons are one implementation (`internal/webgate`), and each
gateway supplies only the identity and backend behind it.

| Surface | `cfd gui` | `cloudfield-server --web-port` |
| --- | --- | --- |
| Listener | `127.0.0.1` on an ephemeral or `--port` port, plain HTTP | the host's tailnet addresses, HTTPS with the tailnet certificate; HTTP/2 for requests, HTTP/1.1 for WebSockets |
| Identity | per-process bearer token; the SSH backend acts for that linked member | Tailscale WhoIs on the request's source address, per request; no browser token |
| `/api/v1/*`, `/ws/events`, `/ws/attach`, `/ws/terminal` | yes | yes |
| `/local/v1/*` | yes | no - those verbs need the caller's machine |
| Backend | shared webgate over one SSH connection to the linked server | shared webgate in-process, using the same handlers as the SSH transport |
| Counts as connected for presence | while that SSH connection is open | while the browser holds a stream; `/ws/events` is one for as long as the dashboard is open |

## Running it

```sh
cfd gui               # bind an ephemeral loopback port, print the URL, open a browser
cfd gui --port 8080   # bind a fixed loopback port (the SPA dev proxy expects 8080)
cfd gui --url         # print the URL instead of opening a browser
cfd gui --json        # print one JSON line, then keep serving
cfd gui --server prod # serve a named link profile (cfd link --name)
```

Run `cloudfield unlink prod` to remove the named link `prod` from this
computer. It prints `Removed saved link "prod" from this computer.`
The default link, other names, clones and server membership stay in place.
If the dashboard was using that name, restart it to use the default link.

A dashboard on a named `--port` keeps nothing in the browser (no saved
snapshot, New session draft or terminal history), because another program can
listen on that port later. Without `--port`, the gateway reports
`fresh_port` in `/api/v1/capabilities` and the dashboard keeps them.

The gateway binds `127.0.0.1` only - there is no exposure flag - and mints
a per-process bearer token that every request must carry (as
`Authorization: Bearer`, or `?token=` on WebSocket handshakes and the
initial browser tab). The printed URL is
`http://127.0.0.1:<port>/?token=<token>`. The process serves until
`SIGINT`, `SIGTERM`, or `SIGHUP`; the token dies with it.

The dashboard moves the token out of the address bar into the tab's
session storage on first load, so it is held per browser tab: a second tab
opened from a bookmark, or the same tab after `cfd gui` restarted with a
fresh token, has no usable credential. Both cases answer `401` with

```json
{"error":{"code":-32001,
  "message":"a valid gateway token is required; restart `cloudfield gui` for a fresh URL"}}
```

which the dashboard reports as an expired link, showing that message, rather
than retrying a credential the gateway has already rejected. Open the URL
`cfd gui` printed again to get a working one.

`run` is the other query parameter the dashboard reads on first load.
`?run=<run_id>` opens that session's terminal, even when the local gateway has no
project clone, and stays in the address bar: the dashboard keeps its current
view in the query string, so a reload reopens the session. An authorized session link
takes precedence over optional local onboarding. A session the member cannot see
is replaced, without a history entry (`replaceState`), by the board, or by
onboarding for a member who has not finished it. This is how both shells
deliver a `cloudfield://run/<id>` deep link - the desktop shell
(`desktop/main.js`) and the Android app (`android/`) append it to the
dashboard URL and load that.

The fragment keys `join` and `claim` carry the other two deep links,
`cloudfield://join?edge=<relay origin>&server=<server id>&invitation=<invitation id>#<secret>`
and `cloudfield://claim?edge=<relay origin>&server=<server id>#<secret>`
([edge.md](edge.md#join-page)). The desktop shell and the Android app in Edge mode, whose
dashboard is a local gateway, handle them; the Android app in Tailscale mode
loads a server-hosted dashboard and does not. The shell checks every part of
the link and refuses any other shape, then appends the whole link,
URL-encoded as
`#join=<link>` or `#claim=<link>`; a browser never sends a fragment to the
dashboard's server. The dashboard takes the fragment off the address
(`replaceState`) on first load, or on `hashchange` when the page is
already open, so the secret stays in neither the address bar nor history,
and opens the sign-in screen with the link.

Onboarding is an initial landing page, not a reconnect redirect. A gateway that already has a configured server, linked through the edge or through a clone, opens the board instead. Choosing
**Manage workspaces** during startup keeps that route, and linking a clone
must not erase an in-progress wizard's workspace or first-session draft. Public
and private remote import need no local clone and remain available from
onboarding and workspace management on hosted gateways.

### Forwarding a port

A forward opens a port on `127.0.0.1` of the machine it is started on and
carries each connection to the same port in a session's sandbox, or in your
environment's. It needs the caller's machine, so the CLI and the local gateway
can start one and the server gateway cannot:

```sh
cfd forward <session-id> <port>               # a session's port on this machine
cfd forward terminal <port>               # a port in your environment
cfd forward <session-id> 5173 --local 8080    # on another local port
```

`run:<session-id>` names the same session as `<session-id>`. The command forwards until
it is interrupted.

In the desktop app or `cfd gui`, start a website in your session or ask the
agent to. The dashboard forwards detected websites in your running sessions
to this computer, even with **Browser** closed. This needs a current server
and an HTML page or redirect in response to `HEAD /`. In **Browser > Ports**,
select the address for the shared preview or the arrow icon at the right to
open the site in your own browser. The copy icon copies the local address.
If port 5173 is busy, `localhost:5173 → 43100` means the site is available
on this computer at `localhost:43100`. Each session keeps its own forward.
Turn off the switch beside the address to stop forwarding without stopping
the site in the session. It stays off until you switch it back on or restart
the gateway. Use **More > Forward a port…** for other services.
A session forward reaches servers listening on the
session's own `127.0.0.1` or `::1` too. You don't have to bind to `0.0.0.0`.

In the desktop app, **Browser** runs the page on your computer and shares it
with the agent. It opens the site you last had open in that session, or the
only site there is; with several, pick one the first time. If the server
browser already shows a site of the session and nobody is driving it, the site
opens afresh on your computer, without its logins or form entries. Scroll,
click and type as in any browser. **Annotate** picks elements on the shared
page, which still scrolls while you pick. While the agent drives, **Take
control** gives you control. Click outside the pane to give it back.

Choose **Viewport** (under **Browser actions** in a narrow pane) to try
**Desktop**, **Tablet** or **Phone**. Reloading keeps the size. Choose
**Fit the pane** to follow the pane size again.

To use the server browser instead, open **Browser actions** (the three dots)
and choose **Server browser**. The session stays on it until you choose
**This computer** or restart the app. Closing the pane or disconnecting ends the
local preview. The server browser has its own tabs and cookies. Use it for
sites outside the session.

To work on a larger screen, choose **Open Browser in its own window** in the
pane's header. Changes and Terminal have the same button, in the desktop app
and in a browser that allows pop-ups. The view moves: its button in the session
brings the window up, and **Move back to session** or closing the window returns
it. Annotations and review comments you haven't sent move with it. A site in
Browser opens afresh in the new window. In the desktop app, closing the
dashboard closes its windows too.

The shared desktop preview only loads resources from this session's forwarded
sites. If a site uses a separate API, forward its port too. For third-party
services, CDN assets, popups or workers, use the server browser or open the
local link in your own browser. When a page asks for something from another
site, a notice names that site and offers **Open in the server browser**. When you restart a development server, wait
for its address to return in **Ports**, then reload the page if needed.

The agent can see and operate the shared preview, not a separate tab you open
at the forwarded address. Both reach the same app and database. Use test
accounts. A browser-only dashboard keeps the shared browser on the server.
A server-hosted dashboard cannot listen on your device; copy the `cloudfield
forward` command it shows and run it there.

### Agent OAuth logins

When an agent prints an OAuth URL in the dashboard, click it. If the URL
contains an HTTP loopback callback, the dashboard opens a blank browser tab,
starts the local forward, and only then loads the authorization page. The
forward targets the session or the environment where the link appeared.

The server gateway has no `forward.start` verb to do that with, and the
callback port only exists on the machine that runs the forward, so opening
the link there would strand the login. Instead the dashboard leaves the link
unopened and shows a toast carrying it, the command to run on the machine
where the login will be finished, and a **Copy link** action:

```sh
cfd forward run:<session-id> <port>     # a link that appeared in a session's terminal
cfd forward terminal <port>         # a link in your environment
```

Links whose callback is not a loopback address open normally on both
gateways.

For a CLI terminal, or as a dashboard fallback, forward the callback port
before completing authorization:

```sh
cfd forward <session-id|terminal> 1455
```

The local port defaults to the container port; use `--local <port>` only when
the OAuth redirect URI is configured for a different local port. Starting the
same dashboard forward again is a no-op, so repeated clicks keep the listener
ready.

`--json` prints exactly one line and then serves:

```json
{"url":"http://127.0.0.1:43871/?token=...","addr":"127.0.0.1:43871"}
```

That line is the contract with the desktop shell sidecar, which spawns
`cfd gui --json`, parses the line, and renders the SPA itself.

Exit statuses are the other half of that contract. `cfd gui --json`
exits **75** to tell the shell that `update.apply` rebuilt the desktop app
on disk: the shell calls `app.relaunch()` rather than respawning the
sidecar, so the new window and the new gateway come up together. Every
other exit keeps the shell's respawn-with-backoff behavior, which is what a
failed rebuild wants - the CLI half of the update did land, and the shell
should come back on the new binary.

On Windows the shell cannot be relaunched that way: it runs from the app
directory the update has to rename, and Windows refuses to rename a running
app's directory. There the gateway exits **76**, meaning "quit; an updater
restarts you". The shell calls `app.exit(0)` without relaunching or
respawning (`desktop/sidecar-exit.js` maps every exit status to its action).
A shell says it understands 76 by setting `CLOUDFIELD_SHELL_QUITS_ON_76=1` in
the sidecar's environment. An older shell respawns on 76 and never quits, so
without that variable a supervised Windows gateway starts no helper: it
records "this desktop app is too old to update itself on Windows: quit it
and run `cfd gui build`, or reinstall the desktop app" as the build
error, exits **0**, and the older shell respawns on the new CLI.

## Design

Both transports use `internal/webgate` for HTTP and WebSocket dispatch. The
local gateway supplies an SSH-backed backend: reads and writes go through one
lazy, shared control-channel connection to the linked server, using the same
handlers as the server-hosted gateway. The server gateway supplies an
in-process backend for the member identified by Tailscale WhoIs. This keeps
the API and stream behavior independent of whether the browser is local or on
the tailnet.

For the local backend, opening a control channel on the connection costs two
round trips to the server before the call's own, so a channel whose call was
answered is kept (up to 8) and carries a later call, one call at a time.
Calls in flight together each have their own channel. A channel whose call
was cancelled or timed out is closed, never reused. A call takes a kept
channel only when it is one of the reads a page makes as it loads
(`keptReads` in `internal/localgw/backend.go`; nothing that writes) and the server sent something on the
connection in the last second (any byte: another call's answer, an event,
terminal output); otherwise it opens its own, which proves the connection
answers before the call's time limit starts. The price of skipping that
proof: when the link dies or the server stalls within that second, the call
gets no answer and fails at its time limit, where a call that opens its own
channel waits, for the stall to end or for the connection to be dropped and
redialed. If a kept channel has ended, the call is sent again on a new
channel of the same connection, which keeps a live connection and its
streams up. That second send is the call's one replay: if it is lost too,
the connection is dropped and the call fails with `-32004`. If no new
channel opens, nothing was sent on it, and the call is replayed after a redial.

A replay-safe call that fails on transport (a server
restart or dropped network) redials once and retries once before surfacing
`-32004` (unavailable); one already sent again on a new channel is not
sent a third time. A method unsafe to run twice is not replayed: one
whose second run creates a duplicate (`run.launch`, `template.launch`,
`workspace.add`, `member.invitation.create`), repeats an external side effect
(`server.update`, `terminal.exec`, `github.connect`, `run.git.*`,
`run.pr.*`, `dev.*`, `agent.login.api_key`), or fails where the first succeeded (`run.delete`,
`run.pause`, `run.restore_branch`, `agent.remove`, `home.rename`). The full list is `noReplay`
in `internal/localgw/backend.go`. Their lost response may follow a committed write,
so uncertainty surfaces immediately. A subsequent explicit request can
reconnect. A call with no answer after 60 seconds fails with `-32004`
`server did not answer <method> within 1m0s` and is not retried;
`home.upload`, `home.download`, `files.upload`, `files.download` and
`terminal.file`, which carry up to 64 MiB, and `workspace.import`, whose first fetch of a large repository is
slow, get 15 minutes. `agent.login.result` waits for a Claude Code
sign-in: up to 10 minutes for its terminal to open, 5 for its container to
start and 15 for the sign-in after that, so it gets those 30 minutes plus 60
seconds. `agent.login.cancel` waits up to 6 minutes for the sign-in to end,
so it gets those plus 60 seconds.
Only that call's channel closes: a slow server
handler is not a dead connection, so the connection, its streams and its
other calls stay up. The keepalive below drops a dead one. A `run.launch`
the server had not yet admitted when its channel closed starts no session.
A server refusal passes through untouched as that `protocol.Error`;
in particular, busy retention admission requires an explicit retry, not
automatic replay. Streams have a separate guard: a channel that fails to open
triggers a redial only when a keepalive, given 60 seconds to answer, shows the
connection is actually gone, because tearing down a healthy connection would
kill its other live streams.

A network that goes away without a reset, as when a phone sleeps or moves
between Wi-Fi and mobile data, leaves the connection open and silent. Any
byte from the server, a keepalive reply or a stream's data, proves the
connection alive, so a large download on a slow link is never mistaken for
a dead one. After 30 seconds without one the gateway sends an SSH keepalive,
and after 5 minutes without one it drops the connection, so an idle phone's
radio can sleep. The window is that long because a server on a saturated
host can stall for a minute or more under memory pressure and still be alive;
dropping it would end every stream it carries. On Linux and Android a link
to an address or tailnet name, not the edge, also sets `TCP_USER_TIMEOUT` to
90 seconds: the kernel keeps acknowledging for a starved server, so a dead
network, such as a NAT timeout or a Wi-Fi switch, trips it and that
connection goes within about two minutes. On Linux 5.11 and newer, and older
kernels that carry the backport of "tcp: fix TCP_USER_TIMEOUT with zero
window", it also aborts a large upload (`home.upload`, `files.upload`,
`terminal.file`) to a server that is alive but reads nothing for 90 seconds
while the upload fills its receive buffer. Older kernels without that change,
common on older Android phones, keep such a connection. Elsewhere, and through
the edge, a dead network takes up to six minutes, and the events stream shows
nothing new meanwhile. Through the edge the longer window does not help either: the
edge marks a server offline after 60 seconds without control traffic.
Every call and stream waiting on a dropped connection then fails or redials.
A call already sent on it is replayed under the rule above; one that is not fails
with `-32004` and `the server stopped answering keepalives`. Requests that
arrive while a dial is in progress wait for that one dial, each only as long
as its own request lasts, and a dial gives up after 90 seconds. A dial
abandoned because the link changed, by `link.apply` or a config reload,
hands its waiting requests to a dial of the new link. The gateway reloads
`config.json` on every request whose file has changed, so `cfd link` in
a terminal moves the next request onto the server it names, stopping the
forwards and syncs `link.switch` stops. A request that arrives while a
switch, a sync start or a forward start is in progress serves the current
link and leaves the reload to a later request rather than wait. A link (`link.apply`, `edge.link`, `edge.claim`,
`edge.join`) is bounded the same way, including the `server.info` call that
completes it.

A `-32004` for a failed connection carries a message prefix that says who
has to fix it, and both map to HTTP 503 as before. `network unreachable: ` means this machine could
not even attempt the connection (DNS resolution failed, or the kernel
reported no route or an interface down), so the user fixes their own
connectivity. `server unreachable: ` is everything else and is the default: a
refused connection, a dial timeout, or a failed SSH handshake, where the
server is the thing to check. The split stops at unambiguous cases
on purpose, since a refusal or a timeout cannot tell a stopped server from a
firewall, and a wrong guess sends the user to fix the wrong thing. Dial
failures are classified inside the shared dial path, so the `/ws/events`
refusal frame carries the same code and prefix as a `POST /api/v1` error.

A server whose release is newer than the CLI behind `cfd gui` refuses
that CLI with `-32005` (upgrade required). The gateway passes the refusal
through as HTTP 426, with `data` set to
`{"client_version":"v0.7.0","server_version":"v0.8.0","min_client_version":"v0.8.0","command":"cloudfield update"}`.
The CLI prints `cfd update` when `cfd` on PATH runs this client.
A WebSocket gets the same code and `data` in its ack frame, then close
1008. The gateway never redials or retries on `-32005`, because only an
update fixes it. `server.info` and `server.update_status` still answer,
and so do the `update.*` verbs, which never call the server. The server
gateway is never refused, because it runs inside the server.

A failure on the way through an edge also carries error data naming the
layer that failed, so the dashboard never reports one layer as another:

```json
{"refusal":{"kind":"server-not-connected","refusal":"server is not connected to the edge"},
 "edge_path":{"layer":"server-registration","server_id":"<server id>","edge":"edge.cloudfield.ai",
                            "account":"github account dana",
              "online":[{"id":"<other id>","name":"prod","online":true,"role":"admin",
                         "access_policy":"account","kind":"self-hosted"}]}}
```

| `layer` | What failed | Typical cause |
| --- | --- | --- |
| `client-edge` | This machine reaching the edge | DNS, TCP, TLS or a proxy failed, the edge speaks another protocol version, or it rate-limited this address |
| `authorization` | This device's standing | Not signed in to the edge, a revoked token, not a member, a revoked device or one an older server has not approved, an account mismatch |
| `server-registration` | The server's own connection to the edge | Kinds `server-not-connected` (no live registration), `server-not-claimed` (connected while its claim is still being recorded; retry), `unknown-server`, or a server that did not attach |
| `end-to-end` | The relayed connection to the server | The SSH handshake, a host key that does not derive the server id, a call with no answer, or a connection the server stopped answering |

`refusal` is present when the server, the edge or this client refused,
with the refusal's `kind`. `server_id` is the server the gateway dialed and
`edge` the edge host it dialed through; `account` is the account this
device is signed in to that edge as. `online`, only for
`server-registration`, lists the other servers of that account the edge
sees online, each as the edge's server list reports it: a server
reinstalled under a new id shows up there while the link still names the
old one, and the message names `cfd link --from-edge <id>`.

A link with an address carries `edge_path` only when a dial fails on both
paths, with the edge path's layer. A failure on a connection already open
carries no `edge_path`, since that connection may run over either path; a
link with an address and no edge never carries one.

The server gateway performs the equivalent identity lookup on each request.
WhoIs failures are refused before dispatch; a tagged node is denied and an
unavailable identity service is reported as `-32004`.

## Routes

| Method | Path | Purpose |
| --- | --- | --- |
| `GET` | `/` and any other non-API path | the SPA (fallback to `index.html`) |
| `POST` | `/api/v1/<rpc.method>` | any control-channel method but `knowledge.*` ([knowledge.md](knowledge.md)), dispatched through the shared webgate |
| `GET` | `/api/v1/run/<run_id>/patch` | `run.patch` |
| `GET` | `/api/runs/<run_id>/terminal-history` | non-dashboard compatibility stream of the complete retained raw ANSI archive |
| `POST` | `/api/runs/<run_id>/terminal-history` | legacy form compatibility for that raw archive; not a dashboard action |
| `POST` | `/api/runs/<run_id>/parks/<checkout>/<manifest>` | form download of one [parked checkout](failure-handling.md#a-parked-checkout) as a raw disk image, for the session's own member |
| `GET` | `/api/v1/disk` | `server.disk` |
| `GET` | `/api/v1/capabilities` | what this gateway can do |
| `GET` | `/ws/events` | event subscription (WebSocket) |
| `GET` | `/ws/attach/<run_id>` | PTY attach (WebSocket) |
| `GET` | `/ws/attach/<run_id>?shell=<tab>` | writable session-container shell tab (WebSocket) |
| `GET` | `/ws/acp/<run_id>` | the session item stream of a session with `acp: true` (WebSocket) |
| `GET` | `/ws/assistant` | the caller's assistant: `AssistantFrame` lines, each an item, a reset, or the whole `AssistantStatus` (WebSocket). A status frame follows the ack and every change of the state or the pending confirmations. Header `{"after_seq":0}`; the ack is an `ACPStreamResponse`. There is no control lease. Every end other than a revocation closes 1012 and the client resubscribes from its last seq |
| `GET` | `/ws/terminal?tab=<tab>` | persistent member environment terminal (WebSocket); with `assistant_login=<agent>` instead, that agent's sign-in for the caller's assistant |
| `GET` | `/ws/dev/browser/<run_id>` | observation-only binary browser frame stream |
| `GET` | `/ws/dev/preview` | desktop session preview, local gateway only |
| `GET` | `/api/v1/dev/<run_id>/artifacts/<artifact_id>` | transient capture bytes; add `?evidence_packet_id=<packet_id>` for the retained copy |
| `GET` | `/api/v1/run/<run_id>/messages/<message_id>/attachments/<index>` | persisted chat image bytes; zero-based attachment index, requires View on the session |
| `POST` | `/local/v1/<verb>` | client-machine verbs, on `cfd gui` only |

Anything that is not `/api/`, `/ws/`, or `/local/` is served from the
embedded `web/dist`, without authentication - the SPA bundle is not secret
and has to load before the gateway can authenticate API calls. Unknown paths
fall back to `index.html` so client-side routing works on a hard refresh. A
missing file under `_next/` is a 404: a CLI update replaces these files, and
a tab opened before it that got the page in place of a script would wait on
that view's placeholder forever instead of showing the load error.
Files under `_next/static/`, whose names change with their content, carry
`Cache-Control: public, max-age=31536000, immutable`; everything else,
`index.html` included, carries `no-cache` and an `ETag`, so a browser
revalidates it on each load and picks up a server update on the next one.
A client that is not on loopback and sends `Accept-Encoding: gzip` gets a
file gzipped when that saves at least a tenth; each file is compressed once,
on its first such request (`internal/webgate/static.go`). `cfd gui`'s
loopback client gets the files uncompressed, because compressing them would
cost CPU on every launch and save no transfer time. An
`/api/`, `/ws/`, or `/local/` path hit with the wrong method is the exception:
it answers `405` with a JSON error body instead of falling through to the SPA,
so a wrong-verb client bug cannot masquerade as a `200`. Ordinary JSON request
bodies, including `/local/v1` calls, are capped at 1 MiB. `terminal.image` has
a 12 MiB HTTP body cap for base64 and JSON framing; decoded images are capped
separately at 8 MiB. `terminal.file` has 96 MiB for a decoded 64 MiB file.
`dictation.transcribe` has 6 MiB for a 120 s clip in base64, and `cfd gui`
waits 4 minutes for its answer and never repeats it; it waits as long for a
`dictation.stream` call and may repeat one, which the server applies once
([dictation.md](dictation.md)).
File and configuration exceptions are listed below.

### Chat image previews

The chat image route identifies a persisted room message and its attachment
index, never a client-selected filesystem path. The message must belong to the
requested session and workspace. Both gateways stream the validated PNG, JPEG,
GIF or WebP bytes through the existing binary artifact transport, with
`no-store`, `nosniff` and sandbox headers. It works after the container stops;
deleting the session/message or revoking View access prevents further downloads.

The artifact stream request carries `room_message_id` and `attachment_index`
with canonical `artifact_id: "room:<message_id>:<index>"`. These selectors
cannot be combined with `evidence_packet_id`; room images use View authority,
not the Steer authority of live development captures.

### Development streams and retained captures

Development control calls use the existing `POST /api/v1/dev.*` RPC routes.
Transient capture downloads, browser observation and development-terminal
attaches require **Steer** and access to the session's backing account. Adding
`evidence_packet_id` to the existing artifact route selects the immutable
retained copy instead: the server checks packet/run/artifact identity and
existing evidence **View** permission and expiry, including during transfer.
This broader access is why retention must be deliberate. Downloads stream
bytes with the recorded content type and length, `Cache-Control: no-store`
and attachment headers; they do not return base64 in a control response.

`/ws/dev/preview` accepts `{"run_id":"<session-id>"}` from the session owner.
One desktop at a time can host the shared preview. The acknowledgement gives
that browser's `session_id`. The session's normal `dev.browser.*` operations
and control leases apply. After a disconnect, read `dev.browser.status`
again before taking control; the old page and input identifiers are stale.

`/ws/dev/browser/<run_id>` accepts a JSON page target (`session_id`, `page_id`,
`page_revision`) and returns a JSON acknowledgement or refusal. Each following
binary message is one complete frame: two big-endian 32-bit lengths, JSON
metadata (at most 16 KiB), then image bytes (at most 2 MiB). Metadata carries
session/page/revision/viewport identity and the page's CSS width and height;
the image may have more pixels (from a current companion, up to twice each
way and at most 2560x1600).
Clients must honor these fences. Input goes through `dev.browser.action`,
never this stream.
Late subscribers receive the latest complete frame of the active stream;
slow viewers skip obsolete frames rather than building an image backlog.

The existing `/ws/attach/<run_id>?shell=<terminal_id>` attaches to the shared
development terminal, including one started by an agent. Retain the
acknowledgement's `terminal_id` and `incarnation`; reconnect with the incarnation
to avoid attaching to an explicit replacement. `server_owned_responder: true`
means the server answers terminal queries; viewers must not send competing
device replies. Writer ownership is fenced by surface, incarnation,
`control_session_id` and `control_generation`. Viewer attach does not resize
the app; resize and stop require explicit control. `dev.terminal.list` names
who started each terminal in `started_by` (`run_agent` or `member`).
Development control changes
use `dev.control.*` and reconnect, not interactive primary-agent attach.

`dev.port.list` takes `{"run_id":"..."}`. Set `owned_only` to `true` for
automatic discovery to stop when you hand the session off. It returns the TCP
ports listening in the session's network namespace, lowest first:

```json
{"ports":[{"port":5173,"address":"::1","process":"node"},
          {"port":8000,"address":"0.0.0.0","process":"python3.12"}]}
```

`address` is what the port is bound to. `process` is the owner's executable
name, absent when the session's user cannot see the owner. A port bound more than
once is listed once, preferring the binding reached on the session's
loopback. The server reads the list with one `/bin/sh` exec in
the session sandbox, which needs `grep` and `ls` there, so the session must be live
and not paused. Session agents cannot call it; they are inside that namespace.

Cancellation and authority revocation stop source work and close download
readers before waiting for SSH status or close messages. A stalled SSH close
has a bounded grace period before the underlying transport is aborted; this
can end sibling streams on that connection. Responsive peers retain their
other channels. HTTP downloads also have bounded writes and abort on
interrupted/short sources rather than returning a successful truncated capture.
These transport bounds do not automatically replay a development mutation.

### Terminal history

The dashboard browses recorded output through
`POST /api/v1/terminal.history`. Like every gateway RPC, it uses the local
bearer token or server-side Tailscale WhoIs identity; the guarded method also
requires **View** permission for the named session. A member who cannot view the
session cannot page or search its transcript.

The request names `run_id`, an optional opaque `before` cursor returned as
`next_cursor` by the previous response, an optional case-insensitive literal
`query`, and a bounded `limit`. An omitted or zero limit defaults to 100; the
server caps it at 200. Queries are limited to 256 UTF-8 bytes. A cursor must be
returned unchanged and used with the same session and query; it is authenticated
server state, not an offset for clients to construct or edit. Malformed,
tampered, or mismatched cursors are rejected as invalid parameters.
An authenticated cursor whose segment has since been pruned instead returns
unavailable (`-32004`, `earlier terminal history has expired`). Clients must
not substitute an empty page or silently restart at the newest output.

The first request starts at the newest retained output. Every response orders
its normalized text lines chronologically and returns `has_more`; when another
window is available it also returns `next_cursor`, which requests the next
older window. Search applies the literal query while scanning retained casts
and returns only matching normalized lines. Escape sequences and terminal
controls are interpreted into text rather than sent to the browser.
`truncated_before:true` means an earlier prefix has expired. It is derived
from the same retained-history snapshot as the page, including empty pages;
`has_more:false` means the retained boundary, not necessarily the session's start.

Line count is not the only bound. Each request also limits raw disk reads,
decoded bytes and events, decoding time, cast segments per page and concurrent
readers; searches have their own lower concurrency cap. Directory discovery
streams with bounded memory and caller cancellation, not a total-history
entry cutoff. A page or search may therefore return fewer than the requested
number of lines, including none, with `has_more:true`. Continuing uses an older-page request
with `next_cursor`; the live attach does not do this work. The dashboard's
integrated upward scroller starts at the newest page and prefetches older
windows near the loaded edge, automatically continuing empty scan windows.
It never writes archive pages into xterm. Its existing Find searches retained
loaded pages and frozen screen rows locally, rather than issuing server-search
queries. The protocol's `query` option and bounds remain available unchanged.

The browser renders a bounded visible-row window, retaining pages and saved
view state in IndexedDB with an eight-page resident text LRU rather than
discarding older lines. Prepending pages preserves the cursor-linked row,
relative pixel offset and horizontal offset. A frozen VT presentation is
separated from normalized recorded text by an inline boundary; the two are
not text-deduplicated, and normalized history is not exact historical VT
reconstruction. Leaving a session closes its main attach but keeps its static
read position. A fresh live bootstrap on return does not overwrite that view.
Scrolling down to the bottom or `End` returns live; only a subsequent new
reading episode refreshes paging from the newest archive head.

Cache state is fenced by identity, terminal-data epoch and run creation
identity, and invalidated for deleted sessions. Storage failures are reported;
an in-memory fallback when storage is unavailable is not a persistence
guarantee. These are browser policies, not changes to the request, cursor or
authorization contract.

The raw `GET /api/runs/<run_id>/terminal-history` route remains only for
non-dashboard compatibility consumers that need all currently retained raw
bytes, not a guarantee of the complete recording from session start. The
dashboard neither calls it nor exposes a full-history download action. The
route performs the normal gateway and member authorization, then streams the
available cast incarnations as raw ANSI bytes with
`Content-Type: application/octet-stream`, `Cache-Control: no-store`, and
`Content-Disposition: attachment; filename="terminal-history-<run_id>.ansi"`.
It supplies the archive byte count as `Content-Length`; the stream ends at the
finite archive boundary captured for the request even if the session is live. It
does not parse the bytes into a screen snapshot, buffer the archive in memory,
acquire control, or write to the PTY. The same-origin rule and the gateway's
normal bearer-token or Tailscale WhoIs authorization apply. If the session has no
retained transcript, the route returns the gateway's normal not-found or
unavailable refusal rather than an empty archive.

The `POST /api/runs/<run_id>/terminal-history` form route remains for legacy
compatibility clients. Its body is `application/x-www-form-urlencoded`, no
larger than 8 KiB, and may contain only an optional `token` field. When
present, the gateway copies that token into a cloned `Authorization: Bearer`
check; it never accepts the token in the URL. The original `Origin` and normal
member authorization still apply. The response streams directly with the same
raw-export headers and finite archive boundary as `GET`; errors remain JSON.
It does not build a Blob or buffer the archive in the browser.

### `POST /api/v1/<method>`

The path segment after `/api/v1/` is the JSON-RPC method name, dots
included: `POST /api/v1/run.list`. The request body is the method's
`params` object (an empty body means no params) and must be declared
`Content-Type: application/json`; any other content type answers `415`
before the body is read. A request carrying an `Origin` header that is not
the gateway's own host answers `403` before anything else, on every route
(the cross-site rule in [security.md](security.md#the-dashboard-gateways)).
Success is `200` with the method's result object as the whole body;
failure is a non-2xx status with the JSON-RPC error object wrapped:

```json
{"error":{"code":-32001,"message":"run.kill: permission denied"}}
```

Status mapping (the code is the authority; the status is a convenience):

| JSON-RPC code | HTTP |
| --- | --- |
| `-32700` parse, `-32600` invalid request, `-32602` invalid params | 400 |
| local bearer token missing or expired | 401 |
| `-32001` denied, including a tagged WhoIs node, and a foreign `Origin` header | 403 |
| `-32004` unavailable, including an unavailable WhoIs identity lookup | 503 |
| `-32005` upgrade required: the server's release is newer than this CLI | 426 |
| `-32600` invalid request: body not `application/json` | 415 |
| `-32000` not found | 404 |
| `-32002` invalid state, `-32003` conflict | 409 |
| `-32603` internal | 500 |

Param and result shapes are the ones in `internal/protocol` (`wire.go` and
the per-feature files), unchanged by this transport, and every call passes
the same capability and member-authorization checks regardless of transport.

`run.get` adds `pull_requests`: each pull request the session opened, newest
first, as the server last recorded it (`repo`, `repository`, `number`, `url`,
`state`, `title`, `head_branch`, `base_branch`, `draft`, `merged_at`,
`checked_at`), without asking GitHub. `title` and the branches are absent
until the server has read them. `run.pr.status` and `run.pr.feedback`
refresh that record, and a pull request watch records what changed. A pull
request the agent opened with `gh` is recorded once the server finds it by
the session line in its description, with its branches read once from
GitHub, after a report of the agent or on a `run.close_check`
([coordination.md](coordination.md#native-git-and-pull-requests)).

`account_member_id` on a session snapshot is the account the session uses.
Launches and login changes use only the caller's own logins. A headless
Claude session whose output reports a usage limit
publishes `run.usage_limit` `{message}` with the agent's message.

`run.launch` takes optional `limits` `{cpus, memory_bytes, pids}` for this
session alone. A field above the server's session limit
(`server.run_limits`, `effective`) is lowered to it unless a super admin
launches; a lower or unset field is kept. The result says what the session
was given in `limits`, and, when a field was lowered, what was asked in
`limits_asked`. A launch that waits for room keeps the limits it was
given when it was accepted, whatever the server's limits are when it
starts; its unset fields follow the server's limits then. The
`idempotency_key` covers `limits` as sent. A server that does this lists
the `launch-limits` feature in `server.info`; an older one gives a launch
the limits it asks for.

`run.launch` takes an optional `wait`. Without it a launch the server has
no memory or disk for is refused with `-32004` and the refusal text, as
before. With `"wait": true` the server keeps it: the result has no `run`
and a `waiting` object, `{id, workspace_id, harness, task, state, refusal,
attempts, passed, idempotency_key, created_at, expires_at, ended_at}`, and
the server starts it when there is room
([A launch that waits for room](failure-handling.md#a-launch-that-waits-for-room)).
`id` is the session ID reserved for it; no session has that ID until
`state` is `started`. `task` is the first 200 bytes of the task. The same request with the same `idempotency_key`
returns the same `waiting` object while it waits and its session once it
started. Without `wait`, that key answers `-32004` with the refusal and that
the launch waits, so a caller that did not ask to wait never gets a result
without a `run`. For 7 days after it ended `cancelled` the key answers
`-32003`, and after `expired` or `refused` `-32004`, each with why, and
launches nothing. `wait` is not part of what the key fingerprints. A server that does
not know `wait` refuses it as an unknown param, so send it only when
`server.info` lists the `launch-wait` feature.

`launch.waiting.list` (no params, or `{"id":"<id>"}` for one, kept 7 days
after it ended)
returns `{"waiting":[...]}`: the caller's launches that wait, and those that
ended in the last 24 hours `expired`, `refused`, or `cancelled` by someone
else. `launch.waiting.cancel`
`{"id":"<id>"}` ends one `cancelled` and returns it; one that has started
answers `-32002` and names the session to stop. Both act on the caller's own
launches; a super admin may name anyone's by `id`.

`run.launch` and `template.launch` refuse a param they do
not know with `-32602` `unknown param "<name>"; this server does not support
it`, so a client never launches without an option it asked for. Other
methods ignore unknown params.

Session snapshots carry `status_changed_at` (RFC 3339): when the session entered its
current `status`, or its current `reason` while it is `needs-attention`. A
same-status rewrite of the reason, such as a cleanup note added to a
finished session's reason, leaves it alone. It is absent on a session whose status last
changed before the server recorded it; a client then estimates from
`finished_at`, `started_at` or `created_at`.

A session with a request of a person open (a permission request, a question,
a form or an extension's dialog; not a Background session's question, which
nobody can answer)
carries `needs_you_since` (RFC 3339): when the oldest of them opened. A request that
opens during a running turn does not move `status_changed_at`, and a quiet
turn parked while it waits moves it later, so show a request's age from
`needs_you_since`. `attention.list` gives a request item the opening of the
request it shows as `since`; with several open that can be later than
`needs_you_since`. It is absent while the session is paused. A session that needs a person with no request open (a question the agent reported, a terminal that waits for an answer) has none either: age that need from `status_changed_at`. A request keeps its time through a server restart; an Enhanced session's loses it, and counts from when the session reports the request again, only if the server stops again before the session has reported its open requests back, or the session takes more than two minutes to report them once it has begun. The field follows the requests the record lists, not `state`: a session shown `disconnected` carries it for as long as its request is still listed. `run.status` events do
not carry the field: a client that follows events takes the time of the
event that brought `state` to `needs-you`, and reads the session again on
`run.input` when it needs the age of the request that is left.

A live session (`running` or `needs-attention`) carries `state`: `working`,
`waiting-agents`, `waiting-ci`, `waiting-tools`, `waiting`, `answered`,
`needs-you`, `finished`, `failed` or `disconnected`
([session activity](failure-handling.md#session-activity)); it is absent on any
other status. Rows and events written before `waiting` existed carry `idle`,
which means `waiting`. A live session also carries `cause`, what chose its
`state`, as in the `run.status` event
([session activity](failure-handling.md#session-activity)); it is absent on any other
status and from older servers. A [stalled](failure-handling.md#stalled)
session carries `stalled`, the name of the rule that holds, as does its
`run.status` event. `status_seq` is always present, starts at 1 and
increases on every published change of status, reason, state,
`outcome_unseen`, `finish_unopened` or `review`. Every session carries `review`
(`""`, `ready`, `later` or `accepted`) and, once it has changed,
`review_changed_at` (RFC 3339) ([review](failure-handling.md#review)).
Every `run.status` payload carries the session's `state`, `status_seq`,
`review` and `review_changed_at` after it; ignore one whose `status_seq` is not
greater than the one you hold. A `run.status` event stored before the server
had `status_seq` carries `0` and no `state`: label it by its status alone.

`run.launch` and `template.save` take an optional `model`;
it is passed to the agent as is, and empty keeps the
agent's default ([harnesses.md](harnesses.md#choose-a-model)). A model with
whitespace or control characters, a leading `-`, or more than 128 bytes is
`-32602` with
`model "x y" must be a single argument: no whitespace or control characters, not starting with "-", at most 128 bytes`.
Session snapshots and templates carry the `model` they launch with, omitted when
empty. When the agent of an Enhanced session refuses its model, the snapshot's
`refused_model` names it, `model` becomes the one the session reports running,
empty for the agent's default, `model_error` says why, and a `run.model` event
with that `model` follows; choosing a model later clears both.

They take an optional `effort` in the same places: one of the agent's
`effort_levels` from `agent.list`, empty for the agent's default
([harnesses.md](harnesses.md#choose-an-effort)). An effort with whitespace or
control characters, a leading `-`, or more than 32 bytes is `-32602` with
`effort "x y" must be a single argument: no whitespace or control characters, not starting with "-", at most 32 bytes`;
a level the agent does not list, or an effort for an agent with no effort flag
outside an Enhanced session, is refused with the scheduler's error. Session
snapshots and templates carry `effort`, omitted when empty; a composer change
publishes `run.effort` with `{"effort": "<level>"}`.

`run.launch` takes an optional `permission`: `root`, `default` or `isolated`
([permission tiers](security.md#permission-tiers)); empty is `default`.
Another value is `-32602` with
`run.launch: permission "x" is not root, default or isolated`. `server.info`
lists the `permission` feature when `run.launch` takes it; an older server
drops it and runs the agent as root. Session snapshots carry `permission`, and
`launch.defaults.set` saves the `permission` the launch form preselects.
`template.save` takes `permission` on a server that lists `template-permission`.
Empty keeps the saved template's, `default` clears it. `template.list` omits it
when it is `default`. A server that lists `web-request-triggers` serves
`trigger.list`, `trigger.save`, `trigger.delete` and `trigger.requests` for
[web requests](web-requests.md).

#### Saved launch choices

1. Read `launch.defaults.get` with View access. Even admins get only their
   own choices. `revision` is 0 when nothing is saved. Check `source` for
   who saved the choices.
2. Replace unavailable agents or modes listed in `invalid`. Check `unknown`
   for missing logins, unavailable lists, custom models or possible aliases.
   The server keeps these choices until you replace them.
3. With Launch access, send `launch.defaults.set` with the revision you read
   and either the full `defaults` or `clear: true`. The `agents` map accepts
   up to 32 entries. Agent names allow up to 64 bytes and no control characters.
4. On `-32003`, review the current settings in the error data before retrying
   with the new revision. Pass your choices explicitly to `run.launch`.

#### Always allow

Auto-allow makes the server answer an Enhanced session's unambiguous ACP tool
request with `allow_once` without a person. `server.info` lists
`permission-prompt-defaults` for new Enhanced sessions that default to
automatic tool approvals. The launcher's setting decides. Older sessions retain
their recorded behavior. A client checks the feature before relying on the
new launch default. `auto-allow` remains the feature for the set and answer
calls below; a server without it drops `always` and asks, and refuses a
`run.launch` carrying `permission_prompts` or `client` with `-32602`.

| Call | Effect |
| --- | --- |
| `run.input.respond` or `run.input.answer` with `"always":"session"` | Answers the request, then turns auto-allow on for the session and the sessions under it |
| The same with `"always":"member"` | Answers, then turns the caller's own setting on: every session they launched and own, and every one they launch later. When something else still decides for that session (its own `off`, a parent's, or another member's choice), also turns the session itself on, as `"always":"session"` does: it covers the sessions under it and replaces their own choices, and turning the setting off later does not turn it off |
| `run.auto_allow.set` `{"run_id":"...","state":"on"\|"off"\|"inherit","was":"on"\|"off"\|"inherit"}`; Steer | Sets the session's own choice, or with `inherit`, which only the session's owner may send, removes it so the session follows its parent or its owner's setting. Returns `{"run": Run}` |
| `member.permission_prompts.set` `{"state":"ask"\|"allow","was":"ask"\|"allow","client":"dashboard"}`; Launch | Sets the caller's own setting. An unset member gets `allow` without `set_at`. Older servers deleted the row on Ask. After upgrade, those members get the new default until they choose Ask again. The server now stores Ask. The change affects future ACP cards of running sessions, not their native flags. Returns `{"state","set_at","sessions"}`; `sessions` counts the caller's running Enhanced sessions turning it on covers |
| `run.launch` with `"permission_prompts":"allow"\|"ask"` | Records the choice on the new session in Standard, Enhanced or Background. Ask leaves eligible ACP tool requests for a person. Native launch settings stay unchanged. Omitted, a new session uses the saved launch choice, then the launcher's setting. |
| `run.launch` with `"remember_permission_prompts":true` and `"client":"dashboard"` | Saves the chosen `permission_prompts` for the caller's future launches after a successful start. Omitting `permission_prompts` here resets the launch choice and uses the member setting immediately. |
| `run.launch` with `"expected_permission_prompts":"ask"\|"allow"\|"auto"` | Without `permission_prompts`, checks the displayed choice at admission, including after waiting for room. A reset checks the underlying member setting. `auto` means the implicit default. A mismatch refuses the launch with a conflict (`permission_prompts_changed`). |

Send `remember_permission_prompts` or `expected_permission_prompts`
only when `server.info` lists
`remember-permission-prompts`. The dashboard requests a save only for a deliberate
pick. A refusal, a replay or a launch still waiting for room saves nothing.
The server orders choices by when it received each request, even for
launches that waited. Each saved Ask
or Always allow applies as a session choice on independent launches,
including templates. The Assistant and connectors without `control`
apply a saved Ask. For a saved Always allow they follow the member
setting, so a saved choice grants them no new authority. Neither can
save a launch choice.

- `always` goes only with the `allow_once` option of a pending agent
  permission request to use a tool. With a sudo request, a question, a link
  request, a plan or other mode change (`tool_kind` `switch_mode`), a request
  whose `tool_kind` is empty or not one ACP names, or any other option it is `-32602` and nothing is
  answered. When another answer
  won (`already_answered`), `always` changes nothing.
- Both set methods take `was`: the session's own choice (`inherit` for none),
  or the caller's setting, as the caller last read it. When it is no longer
  that, the call is `-32003` and changes nothing, so a call a gateway sends
  again after a lost reply cannot undo what someone chose in between.
- Turning it on needs what answering needs: Steer, and nobody else in control
  of the session (`-32003`, `control_held`). `"state":"off"` needs only Steer.
- The member setting is written only by a dashboard: a dashboard passes
  `"client":"dashboard"` in these calls, and a call without it, a connector's
  or the assistant's is `-32001`. `always: "member"` is also `-32001` on a
  session the caller did not launch or no longer owns. `cfd gui` and
  the CLI share one connection kind, so the server takes `client` as the
  client states it and records it.
- The assistant may set none of this. A connector may answer with
  `"always":"session"` and launch with `permission_prompts: allow`, each
  needing its `control` scope; it cannot call `run.auto_allow.set` or
  `member.permission_prompts.set`.
- `"state":"on"` and `always` need a running Enhanced session (`-32002`
  otherwise). A launch accepts `permission_prompts` in every mode. A live
  `run.auto_allow.set` changes only future ACP cards, not native flags or
  requests already waiting. Standard has no Cloudfield tool approval layer.
  Background over ACP uses a unique `allow_once` or refuses by default.
  With `ask` eligible requests wait in **Needs you** for a person. Non-ACP
  Background has no Cloudfield tool approval layer.
- A session's own tools cannot reach any of these methods, and `child.start`
  refuses `permission_prompts` and `remember_permission_prompts`. A subsession inherits the parent's choice
  at launch
  ([Modes](harnesses.md#modes-and-what-the-session-container-does)).

Which choice covers a session is resolved when a request arrives: the
nearest choice from the session up its attached parents, else the setting of
the member who launched and owns it and every session above it.
`run.auto_allow.set` with `on` or `off` removes the choices of the sessions
under it, except the `off` that ended a choice there because its member may
no longer steer it (below); `inherit` removes only the session's own. A handoff sets the session to
`off`, and the subsessions it leaves with the old owner too. A merge sets
every session of the absorbed member with no choice of its own to `off`, so
the survivor's setting covers none of them unchosen. Closing a
session removes an `on` choice, so a reopened one asks unless a parent's
choice or its owner's setting covers it; an `off` stays. The request is answered only while the member who made the choice may
still steer the session and nobody else holds its control; otherwise it waits
as before, and so does one decided while its choice or that right changed.
Another member holding control only makes requests wait. A member who may no
longer steer the session (a lower role, a revoked grant, a new workspace
owner, `steer_others`, protection, removal or a merge) loses the choice
there for good, in any mode and on closed sessions too: at the next request,
at the next read of the session while it runs, before the call that took the
right returns, even if the caller's connection closes first
(`cloudfield-server member role` included), right after a turn-on
for every session it covers, and when the server starts. A choice that did
not decide for a session while its member could not steer it there, because
a choice of the session's own decided, is judged when it becomes the
deciding one (closing the session or `inherit` removes that own choice),
not before. The server sets the
session's own `off` and notes "Always allow was turned off: <member> may no
longer steer this session" on its timeline; when `cloudfield-server member role`
or a merge ended it, at the session's next request, read (in any status),
turn-on, or server sweep. The right coming back does
not turn it on again; only `run.auto_allow.set` with `was: "off"` or an
answer with `always`, from someone who may answer the session's requests,
does; `"always":"member"` on that session's card turns the session itself on
too. A right taken and given back by editing the database
directly is not seen: a host operator with shell access is outside this rule.
After a server restart reattaches a session, its agent sends again what it
has no answer to: a request waits when its id is one the session's history
holds from its last turn, or from any earlier request a person answered or
was shown. Approving a plan or another change of mode always waits.

A session snapshot carries `auto_allow` while a choice covers it and its
member may still steer the session:
`{from, set_by, set_at, source, client}`, with `from` `session`, `parent` or
`member`, `source` `card`, `launch` or `settings`, and `client` `dashboard`,
`cli` or `connector`. `auto_allow_off` is `session` or `parent` while that
session's own `off` keeps this one asking. `auto_allow_lost_by` is the
member whose choice ended because they may no longer steer the session,
while that `off` is the session's own. Only turning the session on removes
it: an `off` sent on it changes nothing, and `inherit` is `-32002`.
`prompt_policy` records the launch-time Cloudfield answer choice, independent
of live changes and native launch settings. A session from before the upgrade
omits it. When the agent refuses its bypass mode or switches away from it, the implicit default
stops and `auto_allow` is absent until that mode returns or someone explicitly
turns Always allow on. An active implicit default appears as
`auto_allow.from: "member"` with `source: "default"`.
Custom command definitions receive no new implicit automatic answers.
`launched_by` is the member who
launched it, empty on a
session from before launchers were recorded, which no member setting covers.
`launch.defaults.get` returns the caller's live setting as `permission_prompts`.
Implicit `allow` has no `set_at`. The optional `launch_permission_prompts`
is the saved New session choice, `ask` or `allow`. Changing the live setting
or choosing Always allow in all my sessions clears the launch choice.
`launch.defaults.set` leaves both alone.
Each change is a `note` on the session's timeline, written after the change
is saved, so a call that returns a note error still took effect. So is each
automatic answer, which is not given when its note cannot be written, with
the request's title as the agent sent it, or `Permission requested` when it
sent none. A handoff's own timeline entry stands for the `off` it sets, and
a change on a session for the choices it removes below it. An answer with
`always`, a launch with `permission_prompts` or `remember_permission_prompts`
(including a reset), and the two set methods are in
the audit history. The answered request item in the
session's history carries `auto: {by, from}`.

With the `allow-for-now` feature, `member.allow_for_now` with `{}` reads
the caller's [timer](enhanced-sessions.md#allow-tools-for-a-limited-time).
The result has `active`, `denied` (server policy), `revision`, server time
`now`, the number of eligible open `sessions` and their `pending` request
count. An active timer adds `hours`, `set_by`, `set_at`, `expires_at` and
`client`. Times are RFC 3339. Covered session snapshots carry the last
four fields in `allow_for_now`. The ordinary `auto_allow` fields describe
the underlying choice.

For each change pass the latest `revision` as `was`. The dashboard also
sends `"client":"dashboard"`. These calls return the same result as a
read. Read again after a conflict or lost response.

| Method | Change |
| --- | --- |
| `member.allow_for_now` | `"state":"on"` requires Launch and `"confirm":true`. Set `hours` to 1, 8 (default) or 24. An active timer cannot be extended. `"state":"off"` ends it early. A connector needs a current `control` grant even to read and must specify 1 or 8 hours to start the timer. |
| `server.allow_for_now` | Super admin only, unavailable to connectors. Send `"confirm":true` and `"denied":true` to end and block all timers, or `"denied":false` to permit new timers. |

`run.launch` takes an optional `extra_workspace_ids`:
other workspaces checked out at `/repos/<name>` in the session. An empty id, the primary workspace or a repeated
id is `-32602`. `server.info` lists the `multi-repo` feature when `run.launch`
takes them; an older server drops
the field.

`run.launch` takes an optional `linear_issue_url`, the Linear issue the
session works on, `https://linear.app/<workspace>/issue/<TEAM>-<number>[/<slug>]`.
Without it the first such link in `task` is used. Any other value is `-32602`
with `linear issue URL "<value>" must have the form https://linear.app/<workspace>/issue/<TEAM>-<number>[/<slug>]`.
Session snapshots carry `linear_issue` (`ENG-123`) and `linear_issue_url`
(`https://linear.app/<workspace>/issue/ENG-123`), both omitted when the session
has no link. The link is fixed at launch. A subsession gets the first Linear
issue link in its own task, else its parent's link.

With `branch-start` in `server.info`, `workspace.branches` takes
`{"workspace_id":"...","query":"release","page":1}`. `query` and `page` are
optional. It returns `branches` (each `name` and `workspace: true` for a
workspace copy beside a mirror), open GitHub `pull_requests`, `next_page`
when there is more and `error` for a failed lookup. Search `#42` for one PR.

On `run.launch`, `from_branch` chooses the primary checkout's starting point.
`from_workspace: true` reads it from the workspace instead of the mirror.
Pass `continue_branch: true` to keep that name instead of creating a new
branch. `pull_request` is a positive PR number on the workspace's adopted
GitHub source. It continues the PR's head and takes no branch options.
Pass `pull_request_repository` (`owner/repo`) with a PR you selected from
`workspace.branches`. If the source changes, select the PR again. With only
the number, the server looks it up on the current source.
These selections are for direct dashboard and CLI launches, not the Assistant
or connectors. A queued launch keeps the selected commit. Omit `cached_base`.

Read `working_branch` on a session or repository for the checkout name
(`HEAD` if detached). When absent it matches `branch`, the workspace backup.
A switch can send `run.diff` with `working_branch` without changing files.
`base_commit` is the starting commit. `base_branch` is the review target.
`start_pr`, when present, gives `number`, `title`, `repository`, `base_branch`,
`head_repository` and `head_branch` as they were at launch.

`run.launch` takes an optional `branch`, the name of the session's branch in
its workspace's repository. The server trims the space around it and uses it
as given, case included, with no prefix or session id added; an extra
repository's branch keeps its automatic name. The name is final: the agent
cannot rename it and the end of the first turn does not. A name that is not
a branch name to `git check-ref-format`, starts with `-` or `refs/`, is longer
than 200 bytes, is `main`, `master`, `HEAD`, the base branch or the mirrored
base, or that an existing branch holds or nests with (`x` beside `x/y`) is
`-32602`, such as
`cannot name the branch "fix/login": a branch of that name already exists. Choose another name.`,
while a name that is not a branch name reads `invalid branch name "<name>": <why>`, and
the launch starts nothing. A name holding any of
``$ ` ; | & < > ( ) ' " ! # { }`` is refused the same way. Each such refusal
carries error data `{"reason":"invalid_branch_name","field":"branch"}`.
Empty or blank lets the server name the branch.

Servers before this release also sent `container_retained_until`,
`cleanup_pending` and `cleanup_error`, and `run.retention` events, for the
sandbox a closed session kept. This server sends none; the event log keeps
the old events. Against such a server the dashboard still reads them to
offer **Resume** of a kept sandbox through `run.relaunch`.

A `run.sleep` event with `reread: true` reports a newer measure of the
sandbox's size, or where a launch is: each step it reaches, then the sandbox
`awake` once the session runs, or gone after a launch that failed.
`workspace.timeline` returns it only to a `types` filter that names
`run.sleep`.

On a server whose `server.info` lists the `sandbox` feature, session
snapshots and `run.sleep` events carry `sandbox`: `state` (`awake`,
`asleep`, `none`, `starting`, `ending` while the session's end saves its
work and removes its sandbox, or `releasing` while an open session's
release does that and leaves the session open), `step` while a start runs (`Saving earlier
work`, `Starting sandbox`, `Checking out the branch`, `Running setup` or
`Reopening the conversation`; a launch, `starting` while its session is
`provisioning`, goes through `Checking out the branch`, `Starting sandbox`,
`Running setup` with a [setup script](environments.md#setup-script), and
`Starting the agent`) or an end or release runs (`Saving work`,
`Removing the sandbox`, or, for an end that waits to go on, `Waiting for memory to save
work` and `Waiting to save earlier work`;
[How a session ends](failure-handling.md#how-a-session-ends)), `error`, why
the last start failed or was refused, which no start but a person's resume
clears, or, while an end or release waits after a failed boot or sandbox removal, that
failure, with `retry_at`, when the end tries again (RFC 3339),
`released_at`, when an open session lost
its sandbox, `ended_before`, the status a resume reopened the session
from, until a start succeeds, and `disk`, the sandbox's size at the server's last measure,
absent while it starts or has none: `bytes`, `limit_bytes` (absent with no
limit), `allowance_bytes`, the size a VM sandbox started at over the limit and may
keep, `bound_bytes`, the size at which a VM's writes fail, the limit or
`allowance_bytes` plus 64 MiB (both absent with no limit and while the sandbox's writes do not fail: in a container, or a VM whose guest holds no limit), `parts` (`root`, `data`, `cache`, `state`, `checkouts`, `memory` and
`base`, each absent when zero; `bytes` leaves out `memory` and `base`) and `measured_at` (RFC 3339)
([Disk limit per session](failure-handling.md#disk-limit-per-session)). A session this server holds no record of,
such as an ended one whose end is done, reads `none`.

A snapshot carries `publish_refusals` while Cloudfield has not published one
of the session's branches, for an ended session and for an open one whose
sandbox is `none` or `ending`, apart from `reason`: one entry per
repository with `branch`, `outcome` (`refused`, `branch-moved`,
`branch-deleted`, `commit-failed`, `publish-failed` or `checkout-kept`),
`head`, `size` (a lower bound unless `whole`), `bound`, `command`, which
raises the bound enough, for a refusal, `error`, git's error of a failed
commit or publish or the server's for a kept checkout, `note`, the words
of [Teams](teams.md), `retry`, true when `run.republish` tries it;
when false, `retry_reason` says why, as for a VM's failed commit and a
kept checkout, and `kept`, true while the server keeps the session's
checkout and the session has no sandbox, which is when Resume and
`run.discard` apply ([A kept checkout](failure-handling.md#a-kept-checkout)).
A `workspace.timeline` note
starting `Cloudfield did not publish branch `, `Cloudfield published branch `,
`Cloudfield no longer tries to publish branch `,
`Cloudfield could not commit the session's changes `,
`Cloudfield could not publish commit `,
`Cloudfield keeps this session's checkout ` or
`Cloudfield removed the checkout it kept ` marks a change to it.

`run.republish` accepts `{"run_id":"..."}` and tries every such branch of
the session with `retry` again now, as the server's hourly try does, then answers
`{"publish_refusals":[...]}` with what is still unpublished, `[]` once
none is left: each was published, or the session's checkout or workspace
repository it would be published from is gone; the session's timeline
notes which. It uses the `Kill` capability, as `run.close`
does, and only a person calls it: a connector and the assistant are
refused with `-32001`, and a session's agent cannot reach it. A session
with a sandbox, or one starting or ending, is refused with `-32002` (`it has
a sandbox, or one is starting or ending`), and so is one on another
machine. The try waits for another try of the
same session, never of another one, and runs for at most 5 minutes,
whether or not the caller waits; past that the call fails and the hourly
try goes on.

#### Independent execution and input state

`run.get` and `run.list` always include `pending_inputs`, an array of
`{"id":"request-1","session_id":"session-a","kind":"question"}` objects.
An empty set is `[]`, never `null`. Execution remains in `status`: a
`running` session can have pending input while another session continues
working, and a `needs-attention` session need not have any. The dashboard's
**Needs you** state is derived from both and is not a new execution status
or answer transport.

A live or provisioning Enhanced session's `run.get` and `run.list` entries carry
`liveness`, read from the agent when asked, not pushed:
`{"phase":"streaming","last_progress_at":"...","connected_at":"...","transport":"open"}`.
`phase` is `setup` (provisioning), `awaiting-first-event`, `streaming`,
`tool-running`, `awaiting-input` or `between-turns`. `last_progress_at` is the agent's last
message, thought, tool call, plan, subagent, compaction or request since
`connected_at`, and is absent until there is one. `transport` is `open`,
`closed` (the session ended or failed to open) or `unknown` (no session
yet). Other sessions omit `liveness`.

Native reporters send `run.report` through their session-scoped coordination
socket, not the member's gateway control endpoint. The socket supplies the session
identity. The report accepts the existing `state` (`working` or `waiting`),
optional `turn_end`, `tasks` and `reason`, and optional `input_updates`:

```json
{
  "state": "working",
  "input_updates": [
    {"operation":"open","session_id":"session-a","kind":"question","id":"request-1"}
  ]
}
```

`waiting` reports that the turn ended, not an unresolved question. `state` can be
omitted only when `input_updates` is nonempty; an input-only report preserves
execution, including when the last request closes.

`reason` is display text: the session's state comes from the report's other
fields, never from its reason. `turn_end` on a `waiting` report is `done`
(the turn ended), `failed` (the agent could not finish it) or `cancelled`;
any other value is refused with `-32602`. `tasks` on a `working` report is
how many background tasks the agent waits for; with either, the session
shows Cloudfield's own reason. Reporters send these values; any other
reason on a `waiting` report is free text, which Cloudfield always shows as
`agent: <reason>`, even when it already starts with `agent: `, and which
decides nothing, except that a `usage_limit` report whose reason is Claude
Code's usage-limit message shows that message as it is. Any other reason on
a `working` report is not shown. A session keeps the
reporter it started with, and reporters older than `turn_end` and `tasks`
send these exact reasons instead, which mean what the values mean:

| `state` | `reason` | Means |
| --- | --- | --- |
| `waiting` | `agent idle` | `turn_end: done` |
| `waiting` | `agent failed` | `turn_end: failed` |
| `waiting` | `turn cancelled` | `turn_end: cancelled` |
| `working` | `working in background: 1 task` | `tasks: 1` |
| `working` | `working in background: <N> tasks`, N of 2 or more | `tasks: N` |

An optional `session_id`
names the agent's own top-level session; a Standard session stores the latest one
as `harness_session_id` so [a mode switch](enhanced-sessions.md#switching-a-running-agent)
can resume it. One that is not 1-128 characters of letters, digits, `.`,
`_`, `:` and `-` is ignored and the rest of the report applies. An optional
`last_message` on a `waiting` report is the agent's last message of the turn,
which only a subsession's reporter sends. An optional `session_end: true`
marks a `waiting` report sent as the agent's session ends, which is not a turn
end ([coordination.md](coordination.md#lifecycle-status-is-separate)).

| Operation | Fields | Meaning |
| --- | --- | --- |
| `open` | `session_id`, `kind`, `id` | Add this exact unresolved request. |
| `close` | `session_id`, `kind`, `id` | Remove only this identity; the same ID in another session or kind is unaffected. |
| `clear` | `session_id` | Remove one session's requests when the adapter has evidence that the session terminated. |
| `replace` | `requests` | Replace the adapter's complete pending set; `[]` clears it. Each entry has `session_id`, `kind`, `id`. |

Kinds are `question`, `permission`, `form`, and `extension_ui`. IDs and session
IDs must be valid UTF-8, nonblank, control-free strings of 1 to 256 bytes. There
are at most 128 updates per report, 128 requests per replacement, and 128
pending requests per session. Unknown operations/kinds, missing identities, and
conflicting operation fields are rejected rather than normalized or truncated.
`open`/`close` do not accept nonempty `requests`; `clear` accepts no request
identity or request list; `replace` accepts no top-level request identity.
Input updates carry only correlation metadata, never prompts, answers, paths, or
transcripts.

A Default session's `sudo` command waiting for a person
([security.md](security.md#sudo-in-a-default-session)) is in the same pending set,
first: `{id, session_id: "cloudfield-sudo", kind: "permission", title}`, where
`id` starts with `sudo-` and `title` is `Run as root in <directory>: <command>`. It is never
saved; a server restart ends the shim's wait. A report cannot open, close or
replace one: the session ID and a `title` are refused.

Repeated opens, closes, and unchanged replacements are idempotent. Only an
update clears outstanding input: a `waiting` state, silence, prose, and idle
execution do not. Claude Code's reporter sends `replace` with `[]` when its
main agent's turn ends with no background task it waits for: a dialog blocks
the turn it opens in, so none is open then.
The pending set is persisted independently from the last execution report and
survives server restart for still-live sessions. A terminated session's set is
hidden and never saved. A resume that thaws the same frozen Standard
agent brings its requests back, sudo requests included, with the same ids. A
resume that starts the agent again from a closed VM's disks or in a new
sandbox, a server restart while the session is closed, and a manual login
switch that starts a new agent all discard it; stale saved snapshots cannot restore a
previous lifetime's requests. Persistence errors are returned to the reporter rather than
announcing input state that was not saved.

Each actual change publishes a durable `run.input` event with payload
`{"pending_inputs":[...]}`; closing the last request publishes
`{"pending_inputs":[]}`, and so does every session's end, even with nothing
open or after a server restart forgot its requests. This is a complete
replacement snapshot, independent of `run.status`, and uses the existing event
envelope and replay sequence on `/ws/events`. Otherwise an unchanged set emits
no event unless a previous publication failed: retrying the report or recovering the live session publishes the current
set, including an empty set after the last close. Clients must preserve
events received after a snapshot request began when merging that response,
so an older `run.get`/`run.list` response cannot resurrect closed input.

Only the session owner signed in directly can use the
[parked checkout](failure-handling.md#a-parked-checkout) methods. Other
callers get `-32001`. A server without `parked-checkouts` returns `-32601`.

- `run.parks` accepts `{"run_id":"..."}`. Its `parked` array lists the
  saved images while the session has no sandbox. Each entry gives the
  `checkout`, `manifest`, raw image `size` in bytes, `sha256`, capture time
  `at`, `reason` and `readable` flag. An extra checkout also has a `repo`
  name. If a release is waiting for a save to finish, `incomplete` reports
  the last failure in `reason`, the next attempt in `retry_at` when
  scheduled, and `retrying: true` during an attempt.
- `run.parks.discard` accepts
  `{"run_id":"...","parked":[{"checkout":"...","manifest":"..."}]}`.
  Send the entire set shown to the owner. The server returns `{}` after
  discarding that set. A changed set returns `-32003`. An active sandbox
  returns `-32002`, and so does a checkout of the session still on the
  server, as after a start that restored a disk and then failed. Each
  error leaves the images in place.
- `run.parks.retry` accepts `{"run_id":"..."}` and returns `{}` when the
  retry starts. It returns `-32002` if there is no unfinished save.

`POST /api/runs/<run_id>/parks/<checkout>/<manifest>` takes a form body of
`token=<bearer>` and answers the image as
`Content-Disposition: attachment; filename="parked-checkout-<checkout>.raw"`
with its exact `Content-Length`. The server rebuilds the image and checks
it against its digest before the first byte. A stream that ends short
aborts the response.

`run.discard` accepts `{"run_id":"..."}` and returns `{}`, with the `Kill`
permission. It deletes every checkout the server keeps for the session,
whatever it holds, and notes on the session's timeline what was in them that
the branches lack ([A kept checkout](failure-handling.md#a-kept-checkout)).
The assistant calls it as `cloudfield_discard_checkout`, at the confirmed tier
([mcp-bridge.md](mcp-bridge.md)), and no connector can. A session with a
sandbox, or one starting or ending, is refused with `-32002` (`it has a sandbox, or one is starting or ending`), as
are a session with no kept checkout (`session <id> has no kept checkout to
discard`) and one on another machine. `server.info` lists the `discard`
feature on a server that has it.

`run.release` accepts `{"run_id":"..."}` and returns `{}`, with the same
`Kill` permission as `run.kill`. For an open session it starts the release
of its sandbox now, or joins the one under way, and waits for it up to 20
seconds; the session stays open
([Free a sandbox now](failure-handling.md#free-a-sandbox-now)). It is
refused with `-32002` while the session ends or its sandbox starts, and
while something holds the sandbox, with `a sandbox is not released during
<what holds it>`. For a finished session whose sandbox an end has not
removed yet, it starts that end now, or joins the one under way, and waits
the same way. A session with no sandbox has nothing to release. The
dashboard's **Free sandbox…** and `cfd free` call it. `server.info` lists the
`release` feature on a server that frees an open session's sandbox.

`run.delete` uses the same `Kill` capability as `run.kill` and accepts the
same `{"run_id":"..."}` params. For a live session it stops the container and
waits for supervision to publish the final branch before removing the
checkout, transcripts and run-owned database records. For an old session it
removes the checkout and transcripts directly. The session's timeline remains as
audit history.

`workspace.delete` is admin-only and accepts `{"workspace_id":"..."}`,
returning `{"ok":true}`. It permanently removes an inactive workspace and its
server-side data, repository and mirror keys. It preserves member accounts,
homes, local clones and upstream repositories. Revoke remote deploy keys
separately. Active sessions, pending runtime work, configured schedules block deletion; the
error names the blocker. In-flight control or Git operations return `-32003`
instead of waiting behind them. Cleanup errors leave the workspace available
for retry but do not restore already removed data. Success publishes
`workspace.deleted` with the workspace ID in the event envelope and `{}` as
the payload, and a `member.access` notice with action `revoked` to the owner
and each granted member, whose streams may no longer carry `workspace.deleted`.

`run.list` answers `{"runs":[...],"history":[...]}`. With no params `runs`
holds the current sessions the caller reaches, oldest first: every open one,
every `completed` one whose review is `ready` or `later` (a subsession's
excepted, which its parent reads), and every finished one whose end is not
done yet. After them come the 100
finished, unarchived sessions that changed status last, across every
workspace, newest first. A row's `task` is at most the first 512 bytes of
the task, and `task_bytes` is then its whole length; `run.get` returns the
whole task. `history` has one entry per workspace with finished sessions:
`{"workspace_id":"...","next_before":"...","finished":412,"finished_mine":80,"archived":1023,"archived_mine":310,"failed":37,"failed_mine":9,"archived_failed":51,"archived_failed_mine":12,"owners":[{"member_id":"...","finished":80,"archived":310,"failed":9,"archived_failed":12}]}`.
The counts are of every finished session the params keep: `finished` and
`archived` count the rows of each list, `failed` and `archived_failed` the
sessions of each that ended `failed` or `interrupted`, subsessions included
even when `top_level` leaves them out of the rows. `owners` splits them by
the member who owns each session, one entry per member who owns any,
sorted by `member_id`; the `_mine` counts are the caller's entry, kept for
clients that predate `owners`. `next_before` names the last session on the
page, absent when that workspace has nothing past it; pass it back
unchanged as `before` with `workspace_id` for the workspace's next page. An
answer that pages always has `history`, `[]` when no session has finished.

A session is listed under another when it is that session's subsession, not
detached, both are archived or both are not, and the caller reaches the
other. A row with finished
sessions listed under it, at any depth, carries
`"subsessions":{"finished":296,"failed":6}`: how many there are, and how
many of them ended `failed` or `interrupted`.

| Param | Effect |
| --- | --- |
| `workspace_id`, `member_id` | Only that workspace's sessions, only that member's |
| `active_only` | Only open sessions, and no `history` |
| `archived` | A page of the archived sessions, and no current ones |
| `query` | Only sessions holding every word in their title, task, current or backup branch, starting PR (`owner/repo#42`), ID, agent or workspace name |
| `any` | With `query`, a search: the 100 sessions holding the most of its words, at least one, best first, and no `history` |
| `before` | The workspace's next page of finished sessions, and no current ones |
| `ids` | Exactly these sessions, at most 100, whatever their status, and no `history` |
| `top_level` | The rows of a list that draws subsessions under their parent, in its order. The page and the `finished` and `archived` counts leave out the finished sessions listed under another: each is counted on that session's row and read with `parents`. The sessions that ended `failed` or `interrupted` come first, the last to change status first among them and among the rest; `archived` rows come the last archived first |
| `parents` | These sessions, at most 100, and one page, across them, of the finished sessions listed under them: the ones that ended `failed` or `interrupted` first, the newest first among them and among the rest. A parent with more left has `next_before` in its `subsessions`; pass it as `before` with that parent alone |
| `ancestors` | Also every session an answered one is listed under, at any depth |

`run.overlaps` answers, for each session that shares changed files with
another, `{"run_id":"...","file_count":12,"with":[{"run_id":"...","member_id":"...","files":["a.go","b.go","c.go"],"file_count":9}]}`:
per peer the first three shared paths and their count, and the distinct files
the session shares in all. `{"run_id":"...","peer_run_id":"..."}` answers that
one pair with every shared path. A `run.overlap` event carries the same
summary without `member_id`; one stored by an older server, which listed
every path, is read as the summary, and the server rewrites it as the
summary ([The database file](failure-handling.md#the-database-file)). A
reader who cannot reach one of the peers gets the event without that peer
and without the session's `file_count`, which covered that peer's files.

`run.archive` also uses the `Kill` capability and accepts
`{"run_id":"...","archived":true}`. It hides a finished session from the board
and keeps its data, restorable any time: only a `completed` session or one in a
final disposition (`merged`, `abandoned`, `failed`, or `interrupted`) can be
archived, and archiving any other status returns `-32002` naming the session's
real status. A `completed` session is also refused with `-32002`, naming what it
holds, while its result awaits review or `run.close_check` would warn of live
subsessions or sessions waiting on it. Archiving does not close a pull request.
Archiving an already-archived session is a no-op that leaves its timestamp
unchanged; calling it with `"archived":false` restores the session. The response
is a `RunResult` with `run.archived_at` set while archived and absent otherwise.
Archiving does not schedule deletion; the obsolete `deletes_at` field is no
longer emitted. Both calls publish `run.archived` with `archived_at` (null on
restore) and a matching timeline note. Explicit Delete remains separate.

`member.rename` accepts `{"display_name":"..."}` (and `member_id`, super admin
only, to rename someone else) and returns `{"member":Member}`. The name is
trimmed and must be 1 to 64 characters with no control characters; a bad
name is `-32602` with the reason. Each rename publishes `member.changed`
(`{"member_id":"...","display_name":"...","color":"#rrggbb","color_dark":"#rrggbb","color_chosen":false}`)
in every workspace.

A `Member` carries `color` (readable on both themes: the light theme's, the
terminal's and the one to show where a client knows no other), `color_dark`
(a brighter one for the dark theme) and `color_chosen` (`true` when the member
picked the color; both fields then hold it). An older server sends neither of
the last two and shows `color` on both themes. `member.color` accepts `{"color":"#rrggbb"}`, the
member's choice for both themes, or `{"automatic":true}`, which has the server
draw the member's colors again, and `member_id`, super admin only, for someone
else. It returns `{"member":Member}`. A color with `automatic` is `-32602`.
Every member whose colors changed gets a `member.changed` under the workspace
id `server`, which reaches each member who sees them: the member the call
named, with the caller as actor, and each one whose drawn color was too close
to the chosen one and was drawn again, with no actor. `server.info` lists
`automatic-color` in `features` when the server takes `automatic`.

A `Member` carries `picture`, the version of their GitHub picture (the first
12 hex digits of its sha256), and a `Workspace` carries `icon`, the version
of its GitHub owner's picture; each is absent without one, and from an older
server. `GET /api/v1/member/{id}/picture` serves the member's picture to a
caller who sees the member, and `GET /api/v1/workspace/{id}/icon` the
workspace's icon to a caller who reaches the workspace; to anyone else either
is `404`, as for one that does not exist. Both take the bearer token as every
`/api/v1` call does and answer the bytes GitHub sent, as `image/png`,
`image/jpeg`, `image/gif` or `image/webp`, with `ETag` (the full sha256 in
quotes; a matching `If-None-Match` gets `304`), `Cache-Control: private`,
`X-Content-Type-Options: nosniff` and `Content-Security-Policy: sandbox`.
Over JSON, `member.picture` (`{"member_id":"..."}`) and `workspace.icon`
(`{"workspace_id":"..."}`) return `{"content_type":"...","bytes":"<base64>","sha256":"..."}`.
`member.picture.refresh` accepts `{"member_id":"..."}`, empty for the caller
and super admin only for someone else, asks GitHub for the picture at once,
at most once a minute per member, and returns `{"member":Member}`; GitHub's
failure, or a refresh within the minute, is `-32004` with its reason. A
picture that changed publishes `member.changed`, with `picture`, under the
workspace id `server`. An icon that changed publishes `workspace.icon.changed`,
`{"icon":"..."}` with `icon` absent for none, under the workspace's id.
After `workspace.origin`, `workspace.import` or `workspace.mirror.configure`
names a GitHub owner, the server asks GitHub about the owner before it sets
the icon, even when it already has the owner's picture, so the new icon
arrives as `workspace.icon.changed`, not in their answer. One that names no
GitHub owner clears the icon before it answers.
`server.info` lists `member-pictures` in `features` when the server fetches
pictures.

`run.seen` accepts `{"run_id":"..."}` and returns a `RunResult`. It records
that the caller opened the session, which clears up to two flags on it:

- `run.outcome_unseen` is set by an agent's success or failure outcome (see
  [coordination.md](coordination.md)), including when an interactive session
  stays open at `needs-attention`. Only a call from the session's current owner
  clears it; a call from anyone else, admins included, leaves it set.
- `run.finish_unopened` is set by that same outcome, and by any change into a
  terminal status (`completed`, `failed`, `interrupted`, `merged` or
  `abandoned`) that no member asked for: an exit, a failure, a server
  restart, or a parent session closing its subsessions. A member's own
  `run.close` or `run.kill` leave it clear whatever it was before: that member has dealt with the session.
  That includes a close or kill of a session that had already finished. When the
  call relabels the session, its `run.status` event carries the cleared flag;
  when it changes nothing else, the server publishes `run.finish_opened`.
  `run.release` removes a sandbox without dismissing the session and leaves the
  flag as it was. A `run.seen` call from any member who may view the session
  clears it, including a blocked start notice. Sessions that finished before the server had this flag never carry
  it.

One call publishes at most one event, with an empty payload:
`run.outcome_seen` and a timeline note when it cleared `outcome_unseen`, which
also tells clients that `finish_unopened` is clear; otherwise
`run.finish_opened` when it cleared `finish_unopened`. A call that clears
neither returns the session and publishes nothing. Every `run.status` payload
carries both flags as the session's flags after that event. A same-status
re-label such as a cleanup note keeps them. `outcome_unseen` is `true` when
a reported outcome becomes reviewable until the owner opens it, `false` after
work resumes, Close or another status change. `finish_unopened` is `true`
from the finish until a member opens or closes the session, `false` after work
resumes.

`run.review` accepts `{"run_id":"...","action":"complete"}`,
`"action":"later"` or `"action":"not-yet"` and returns a `RunResult`. It needs the kill permission,
as `run.close` does. `complete` closes a live session as `run.close` does but
records `completed`, or only records the acceptance on a `completed` session,
and sets `review` to `accepted`; it is idempotent once accepted, and refused
with `-32002` for other terminal statuses. `later` without a `ready` or `later`
review is `-32002` too, and so is `not-yet`, which a live session also
needs. `later` sets `review` to `later` and leaves the session where it is;
`not-yet` clears `review`, so the session awaits no review until its agent
reports success again.
Each change publishes `run.review` with
`{"review":"...","review_changed_at":"...","status_seq":N}`; apply it only
when `status_seq` is above the one you hold.

`run.close_check` takes `{"run_ids":["...", ...],"outcome":"merged"}`, 1 to 50
sessions, and returns `{"runs":[{"run_id":"...","warnings":[...],"merged_pull_request":true,"idle_since":"..."}]}`, each
distinct id once, in order: what closing each session would affect.
`merged_pull_request` is true when the session's work is merged, so a caller
can close it as merged. The server reads that from its own repository: the
session's base branch holds the last commit, or merging that commit into one
of the branch's commits since the fork changes nothing, which is how a squash,
a rebase or a merge queue lands it. It needs no pull request record, so it
holds for a pull request the agent opened with `gh`. When the session's own
base branch does not hold the commit, the server asks the same of the
branches its recorded merged pull requests merged into and of the base
branch of each session above it, so a subsession squash-merged into `main`
counts although its parent's branch never holds it. One commit of such a
branch must hold both everything the session's last commit adds to the
branch and what the session changed since it started. Work that put a file
its parent had changed back to how it was where the two branches parted is
never counted, since nothing on the branch can show it. Merged work also
still warns when the parent changed its own lines again before the branch
took them. The session's own branch, and those its pull requests were opened
from, are not asked. Branches that do not hold the commit are fetched from
the workspace's mirror first, at most every 30 seconds for a workspace and
waiting 3 seconds; a workspace with no mirror knows only what members
pushed. One session's read of the repository takes at most 2 seconds over
all its branches and one call's reads 8 seconds; a read cut short, or
one that fails, answers not merged, and the next call goes on from where it
stopped. A read cut short or failed leaves `"unconfirmed":true` on the
`unmerged_work` warning, which then says to check again. A subsession has no
`unmerged_work` of its own when the last commit of the session it was started
under holds its work, by the same rule, and that session's own work is
merged or warned of, or `outcome` is `completed`. Finding that takes at most 2 more seconds, within the
call's 8. The server checks 8 sessions at a time. Git before 2.38 on the server cannot read a squash. A merged pull request recorded for the session's own
repository after its last commit counts too. `idle_since` is when a person
last used the session ([Idle release](failure-handling.md#idle-release)),
or, for a session no server has recorded that for, when its status, reason
or activity last changed. `outcome`
is optional: `merged`, `abandoned` or `completed` (Mark complete); `merged`
skips `unmerged_work`. It reads like `run.get`, so any approved
member may call it; a session that does not exist answers with its own
`error` and leaves the others unaffected. Each warning has a `kind`, a `detail`
sentence and, where it applies, `url`, `count` and `run_ids`. `other_sessions`
counts the sessions of the warning you cannot reach, which `run_ids` leaves
out. A subsession that
closes with the session adds its own `pull_request`, `unmerged_work`,
`unpublished` and `awaited` warnings, with `subsession` naming it; their `detail` does not repeat the subsession:

| `kind` | When |
| --- | --- |
| `protected` | The session is protected (`cfd protect`). |
| `pull_request` | A pull request recorded for it was neither merged nor closed when Cloudfield last checked it; `url` links it and `observed_at` is when that was. The check first reads such pull requests of the session and of the subsessions that close with it again from GitHub, with the GitHub login of each session's home, longest untried first, at most 20 for one call and waiting 3 seconds in all. A session's pull request is read at most once every 30 seconds, by all checks together and whether or not the read succeeds, and one login makes at most 40 of these reads at once and 10 more each minute. One the check did not read, or could not, still warns with its old `observed_at`. The check does not wait for the search for pull requests the agent opened with `gh`: it starts one, at most once a minute and otherwise when that minute ends, and a later check reads what it records. |
| `unmerged_work` | Its branch has commits past its base, `merged_pull_request` is false and no open pull request is recorded for its own repository. `unconfirmed` is true when a repository read or base branch fetch failed or ran out of time. |
| `unpublished` | A branch of a subsession Cloudfield has not published, or a checkout it kept for one, whose work may be in no commit; `detail` has git's error. Only `run.review_finished` lists the session's own. |
| `messages` | Mail from other sessions that asks it something (not a reply) and it has not acknowledged, without what an inbox read returned before it reported the success awaiting review, unless that is a question it never answered; or any mail in the last 30 minutes from a session other than its parent and subsessions; `count`, and the senders in `run_ids`. While its reported success stands, the reports and notices of its attached subsessions that have ended do not count: they do not wake a finished session, so they wait unread for its next turn. |
| `awaited` | Live sessions wait on `run:<session-id>:finished` or `:reported`; `run_ids`. Closing wakes them with its outcome. |
| `subsessions` | Attached subsessions not yet merged, abandoned, failed, interrupted or accepted, which close with it; `run_ids`. One that has ended is listed only for a warning of its own: `ended_run_ids` names those, and `count` is the open ones. |

Closing stays allowed: `run.close` and `run.review` do not read the check.
The dashboard, `cfd close` and the connector's close tools show the
warnings and ask first ([failure-handling.md](failure-handling.md#before-a-close)).
`run.close` takes `{"run_id":"...","outcome":"merged"}` (or `abandoned`)
and ignores the `"acknowledged"` an older client sends. A close, like
`run.kill`, records the session's end, which goes on on the server whatever
the caller does, waits for it up to 20 seconds, inside the gateway's
60-second call limit and the connector's 40-second tool limit, and answers
with the session as it stands then: its final status, or the `sandbox`
state `ending` with the step
([How a session ends](failure-handling.md#how-a-session-ends)). A close or
kill of an open session that is ending is refused with `-32002` `the session
is ending: Cloudfield is saving its work and removing its sandbox`.

`run.review_finished` is [Mark all complete](failure-handling.md#mark-all-complete).
`{"workspace_id":"..."}`, or `{}` for every workspace you reach, checks:
it returns `{"runs":[{"run_id":"...","workspace_id":"...","title":"...","status_seq":N,"warnings":[...],"acknowledge":["messages#1"]}],"others":N}`,
one row for each of your own sessions in Finished: review and, in `others`,
the count of other members' sessions in the group; `"ready_only":true`
excludes deferred reviews and sessions showing a request instead. `warnings` are
`run.close_check`'s for `completed`, without the session's own
`pull_request` and `unmerged_work`, plus kind `unpublished` for each branch
Cloudfield has not published or kept a checkout for; a check that fails is
the row's `error`. The check fetches no base branch, and its reads of the
repository take at most 3 seconds in all; those of a `close` call take at
most 8. It reads the
subsessions' open pull requests again from GitHub, within the limits of
`run.close_check`; `close` does not. When a pull request merged is no proof
here: a subsession's commits count as merged only when the repository shows it. `acknowledge` has one entry for each warning: its kind,
then `/` and the subsession it is about, then `:unconfirmed` when the warning
is, then `#` and its count, if any. Pull request warnings append `/` and the
pull request URL, which identifies the repository and number.
`{"close":[{"run_id":"...","status_seq":N,"acknowledge":["messages#1"]}, ...]}`,
up to 200 sessions, each with the `status_seq` and, to close it despite its
warnings, the `acknowledge` its check returned, closes them as `run.review`
`complete` does. Each is checked again first; one that is not yours, no
longer in Finished: review, paused, changed since `status_seq`, or has a
warning not in `acknowledge`, such as a second message, is not closed and
its row carries the `error`, with only `run_id` when it is no longer yours;
a closed one has `"closed":true`. A close does not wait for the session's
end, which goes on and records the acceptance; `"ending":true` marks one
still ending. A connector without the control scope closes only sessions
whose reported success awaits review, not those put off for later, as for
`run.review`. The Cloudfield Assistant is refused (`-32001`); it marks
sessions complete one at a time.

The `push.*` methods manage Web Push for the caller's own browsers
([networking.md](networking.md#notifications)). `push.status` accepts an
optional `{"endpoint":"..."}` and returns
`{"public_key":"...","subscribed":false}`: the server's VAPID key as the
unpadded base64url point a browser subscribes with, and whether the caller
has a subscription with that endpoint. `push.subscribe` takes a browser
`PushSubscription` as its `toJSON` gives it,
`{"endpoint":"https://...","keys":{"p256dh":"...","auth":"..."}}`. Anything
but an `https` endpoint with valid keys is `-32602`, and a seventeenth device
for one member is `-32002`. `push.unsubscribe` and `push.test` take
`{"endpoint":"..."}`; an endpoint that is not the caller's is `-32000`.
`push.test` sends one notification before it answers, and when the push
service does not take it the error is `-32004` carrying that service's
answer. `push.active` takes no params and records that the caller is using a
dashboard, which holds their notifications until they have left it alone for
a minute. Every method but `push.status` returns `{}`.

`run.resume` and `run.relaunch` are one proxied control-channel method:

```sh
cfd resume <session-id>
```

The equivalent gateway call is `POST /api/v1/run.resume` with
`{"run_id":"run_..."}` and a `RunResult` response. Optional
`login` names one of your own logins an ended session reopens on,
as on `run.launch`; `detach: true` resumes on its own a subsession whose
parent has ended, which is refused without it. On an open session it
un-pauses, wakes or starts a Standard session's agent, and starts the build
of a sandbox it has none of without waiting for it; a login there is
`-32002`, naming `run.subscription.switch`.

On an ended session it applies a launch's checks
([Resuming an ended session](failure-handling.md#resuming-an-ended-session))
and reopens the same session row, which turns `needs-attention`. The call
answers at once and a new sandbox is built on the session's branch; its
`sandbox` block and `run.sleep` events report the build. In the response
`finished_at` is null and `started_at` is the resume. A session whose end
runs is `-32002` `session <id> is still ending; try again`, while one whose
end waits is taken over: the resume saves its sandbox's work first. An
ended Background session reopens as a Standard one of the same agent
(`mode` `tui`, `acp` false), and a `run.mode` event says so; a server whose
`server.info` lacks the `resume-background` feature refuses it with
`-32002`. A row removed by `run.delete` returns not found. An older
server, without the `sandbox` feature, reopens only a session that kept its
sandbox, and only through `run.relaunch`.

On a server with `max_awake_sessions` set
([Awake sessions](environments.md#awake-sessions)), the resume of a paused
or an ended session that finds none free is `-32004` with
`"resume_waits": true` in the error's `data`: the server kept it and makes
the call again when one is free. While it waits the session's snapshot
carries `resume_waiting: true`, and a `run.resume.waiting` event with
`{"waiting": true}` or `{"waiting": false}` says when the wait begins and
ends. The error's `data` also carries the refusal alone as `waiting`.
`run.pause` of the session stops the wait and answers `{}`. With
`"stop_waiting": true` it only stops the wait: it pauses nothing, and
answers `{}` when no resume waits. A server restart ends every wait.

`run.wake` and `run.inject` never reopen an ended session: they answer
`-32002` `<method>: session <id> has ended; resume it first with run.resume
(cloudfield resume <id>)` and store nothing. A call that acts in the
sandbox of an open session with none, such as `run.option.set`, starts the
build and answers `-32002` `<method>: the session's sandbox is starting; try
again when it is up`, or says that the session is paused or that its last
start failed, with the error, and starts nothing then. Git and pull request
reads start nothing: with no sandbox, `run.pr.status` and `run.pr.feedback`
answer from the recorded pull requests, and `run.git.status` answers the
recorded branch and last published commit with the reason in `error`.

`run.room.take_back` takes `{"message_id":"..."}` and withdraws the
caller's own message while the session holds it with a `cause`, returning
`{"message": ...}` as `cancelled`. Another member's message, or one the
agent already took, is `-32003` with the reason. The gateway does not replay
it.

### `GET /api/v1/capabilities`

```json
{"gateway":"local","methods":["*","run.repos","files.ops","files.search"],"ws":["events","attach","acp","assistant","terminal","dev/browser","dev/preview"],
 "local":["daemon.install","daemon.status","edge.claim","edge.join","edge.link","edge.login",
          "edge.login.cancel","edge.logout","edge.servers","edge.status","forward.site","forward.start",
          "forward.status","forward.stop","forward.watch","git.identity","link.apply","link.repo",
          "link.reset","link.status","link.switch","pull","pull.switch","repo.fast-forward",
          "repo.push","sync.start","sync.status","sync.stop",
          "update.apply","update.auto","update.check","update.restart","update.status","update.unsent",
          "workspace.selection"],
 "version":"v1.2.3","commit":"abc1234"}
```

The server gateway answers the same shape with no `local` field because it
cannot run verbs on the browser's machine:

```json
{"gateway":"server","methods":["*","run.repos","files.ops","files.search"],"ws":["events","attach","acp","assistant","terminal","dev/browser"],
 "version":"v1.2.3","commit":"abc1234"}
```

`methods` starts with `"*"` because both transports dispatch every
control-channel method. `run.repos` and `files.ops` are not methods. `run.repos`
marks a gateway whose sessions carry `repos` (`cfd session --repo`), which the
SPA checks before showing a repo picker. `files.ops` marks a server that serves
`files.download`, `files.rename` and `files.remove` and takes `overwrite` on
`files.upload` (the `file-ops` feature in `server.info`). `files.search` marks
a server that serves `files.find` and `files.search` (the `file-search`
feature). Each is listed only when `server.info` lists its feature. `ws` lists the WebSocket surfaces served; `local` is the sorted
`/local/v1` verb list, absent where there are none. A client probes this
descriptor rather than hard-coding its transport. The SPA gates local linking,
folder picking, Git operations and updates independently of shared server
onboarding. Git identity, remote repository import, agents, GitHub connection,
Files and member configuration work through either gateway when their methods
are available.

`version` and `commit` are the build serving the gateway, which is the only
way the SPA can learn what CLI it is running against - `server.info` answers
for the server. Both are absent on a gateway that predates them.

### Control-channel methods this gateway calls

The two `GET` endpoints above are backed by control-channel methods, as are
the file reads and the member and workspace writes below. `cfd gui`
proxies these methods over SSH; the server gateway dispatches them in-process.
Both transports therefore expose the same API shape and authorization checks.

### Enhanced-session methods

These act on the agent of a session with `acp: true`: an
[enhanced session](enhanced-sessions.md), or a
[background session over ACP](enhanced-sessions.md#background-sessions). The first
three need **Steer** and the session's control lease (`control_session_id` and
`control_generation`, from `/ws/acp` or a terminal attach); without them the
call is refused with `-32602`, and with a lease another session holds with
`-32003`.

| Method | Request body | Success result |
| --- | --- | --- |
| `run.input.answer` | `{run_id, request_id, option_id, values, control_session_id, control_generation}`; `values` is the form answer object for `accept` on a form question, omitted otherwise | `{}`; a request already answered or cancelled is `-32003` with `data.reason` `already_answered` |
| `run.acp.cancel` | `{run_id, control_session_id, control_generation}` | `{}`; pending requests are answered `cancelled` |
| `run.acp.set_option` | `{run_id, option_id, value, control_session_id, control_generation}`; `value` is a value id string or a boolean | `{}`; the agent's new option list arrives as a `config_options` item. A model selection also updates the session's `model`, so a reopened session keeps it |
| `run.acp.history` | `{run_id, before_seq, limit}` (View); `before_seq` 0 reads from the newest, `limit` at most 1000 | `{frames: [...], oldest_seq, truncated_before?}`, oldest first, cut like stream frames; metadata and items are one atomic retained page. A session with `acp: false` gets the log it recorded as an Enhanced or ACP Background session before; with none, `before_seq` 0 is refused with `-32602` and `session <run_id> does not run its agent over ACP` |
| `run.acp.item` | `{run_id, seq}` (View) | `{item: {...}}`, whole, from a session with `acp: false` too; expired IDs return unavailable with an explicit retained-history expiry message, missing IDs return not-found |
| `run.mode.switch` | `{run_id, mode, control_session_id, control_generation}`; `mode` is `tui` (Standard) or `acp` (Enhanced); the lease may be omitted while nobody holds the session's control | `{run: {...}}` once the switch is done; see [Switching a running agent](enhanced-sessions.md#switching-a-running-agent) |
| `run.subscription.list` | `{run_id}` | `{subscriptions: [{account_member_id, login, label, refusal}]}` for the session owner’s own logins; `refusal` holds the reason a login cannot take the session, and a session no login can take fails with that error |
| `run.subscription.switch` | `{run_id, account_member_id, login, control_session_id, control_generation}`; empty `login` selects the account's default, and the lease may be omitted while nobody holds control | `{run: {...}}` once the session owner has moved the session to the selected login |
| `run.conversation` | `{run_id, action}`; `action` is `retry` or `new`; **Steer**, no lease; refused to every connector | `{opened}` once a conversation is open: `restored`, or `new` when another was started, as `retry` also does for an Enhanced session that records none. On an Enhanced session, `retry` asks the agent to restore the conversation the session records; `new` forgets it, writes its id to the timeline and starts another with a brief ([A conversation not restored](enhanced-sessions.md#a-conversation-not-restored)). On a Standard session whose agent is not running, both wake a sleeping session, then start the agent in place of the shell its terminal runs: `retry` on the recorded conversation, as `run.resume` does, and `new` on a new one, with the earlier id written to the timeline. Refused with the reason while an Enhanced session with a conversation open is asleep (a `new` that replaces a refused one wakes it first), while the session is paused, ended, switching or moving, has its conversation open (unless `new` replaces one [the provider keeps refusing](enhanced-sessions.md#a-conversation-the-provider-keeps-refusing), between turns) or its agent running, or while a program other than a shell runs in a Standard session's terminal; an agent that refuses again answers with its own error. While another member holds control of a Standard session whose agent is not running, it and `run.resume` answer `-32003` with `data: {"reason":"control_held","member_id":"..."}` and the controller's name, since the start ends the shell in its terminal. `new` on an Enhanced session whose provider keeps refusing it answers the same while another member holds control |
| `run.interrupt` | `{run_id}`; **Steer**, no lease | `{}`; a session with no turn running answers the same |
| `run.option.set` | `{run_id, model, effort}`, at least one of `model` and `effort`; **Steer**, no lease | `{model, effort}` as the agent reports them afterwards; each is recorded as by `run.acp.set_option` |
| `run.unwind` | `{run_id, seq, undo, restore_files, control_session_id, control_generation}`; `seq` is the item of the message to go back to before, or with `undo` (optional) of the newest `unwind` item; `restore_files` (optional) also puts the files back as they were at that message, for which its turn must hold a `files` item; **Steer**; the lease may be omitted while nobody holds the session's control | `{run: {...}}` once the agent has its conversation open; see [Unwind to an earlier message](enhanced-sessions.md#unwind-to-an-earlier-message). `-32002` with the reason when it cannot, `-32003` without the held lease |
| `run.side.ask` | `{run_id, question, selection?, idempotency_key}`, `question` and `selection` together at most 8 KiB; **Steer**, no lease | `{side_question: {...}}` at once, `pending`; see [Side questions](#side-questions) |
| `run.side.list` | `{run_id}` (View) | `{side_questions: [...]}`, the session's newest 100, oldest first |

Use the option IDs and values from the session's `config_options` snapshot,
including selectors synthesized from an agent's separate `models` or `modes`.
The host routes those selectors to `session/set_model` or `session/set_mode`;
native config selectors use `session/set_config_option` and take precedence.
Model and mode notifications received during an option change remain
authoritative if that request later returns an older option snapshot.
A mode-only notification preserves that mode without discarding accepted model,
effort or other option changes returned by the request.

A session whose Enhanced agent is not running answers `-32004` with the reason.
`run.mode.switch` also takes a Standard session, needs **Steer**, and while
anyone holds the session's control needs that lease (`-32003` otherwise). It
answers `-32002` with the real error as the message and a `data.reason` the
dashboard can act on: `not_switchable` for an agent whose `agent.list` entry
has `switchable: false`, `session_not_reported` for a Standard session whose
agent has not reported its session yet (it does on its first turn), and
`adapter_not_installed` for a switch to Enhanced while the agent's ACP
server is not installed. Any other session it cannot switch now answers
`-32002` with the reason and no `data`. A session snapshot carries `switching` (`tui` or
`acp`) while a switch is in flight; a `run.mode` event
`{mode, previous, switching, reason}` with the same `switching` opens each
switch, and one without `switching` closes it.
`run.interrupt` stops the agent's current turn for a caller with no stream,
such as `cfd interrupt`. It is admitted as
[`run.input.respond`](#methods-for-an-external-assistant) is: with nobody in
control, or the caller in control from another tab or terminal, it acts;
while another member holds control it answers `-32003` with
`data: {"reason":"control_held","member_id":"..."}` and the controller's name
in the message. An enhanced session is cancelled as by `run.acp.cancel`. A
Standard Codex session takes `turn/interrupt` through its app-server, and the
call answers once Codex has stopped the turn. One that is paused, or whose VM
the server froze for memory, answers `-32002`, and one whose app-server is
not connected answers `-32004`. A session of either kind that fell asleep
idle has no turn and answers `{}`.
One the server saved to disk for memory while it worked, or while its VM was
frozen
([Recover from memory pressure](failure-handling.md#recover-from-memory-pressure)),
keeps any turn for the wake, so it answers `-32002` and names
`cloudfield resume <session-id>`, which wakes it. A Standard session that is
not `running` or `needs-attention` answers `-32002` with its status. Any
other Standard session answers `-32002`: its agent stops only on its own key,
so the message names `cloudfield attach <session-id>` and no key is typed into
the terminal. A connector is refused it (`-32001`), and the gateway does not
replay it. Every call not refused above records a `note` entry on the
workspace timeline, `sent an interrupt`, with the caller as the event's
`actor_id`.
`run.option.set` changes an enhanced session's model, effort or both for a
caller with no stream and so no option IDs, such as `cfd session set`.
It is admitted as `run.interrupt` is. `model` is a value of the agent's model
option, native or synthesized from its `models`, and `effort` a value of its
`thought_level` option. The result is the session's model and effort as the
agent reports them afterwards, which can differ from the values sent when the
agent takes one under another name; an effort the agent does not report is
omitted. The model is set first and stays changed if the effort then fails;
the message says which one failed, with the agent's error when it refused the
value, and ends with `; the session is now set to model <model>`. A session
whose agent has no option for one answers `-32602`
`scheduler: the session's agent offers no such option: effort`. One that is
paused, or whose VM the server froze for memory, answers `-32002` without
asking its agent, as it does to `run.acp.set_option`. A Standard
session answers `-32002`: its model and effort change only inside the agent's
own terminal, so the message names `cloudfield attach <session-id>`, and
`cloudfield session switch <session-id> --mode enhanced` when
`run.mode.switch` can move the session's agent. A Background
session with `acp: false` answers `-32602`. A connector is refused it
(`-32001`), and the gateway does not replay it. Every call that set one
records a `note` entry on the workspace timeline,
`set model <model>, effort <level>` with the values the agent reports and
only the ones it set, with the caller as the event's `actor_id`.
`run.inject` takes `steer: true` to add a message to the agent's running
turn, and `control_session_id`/`control_generation` to deliver it at once
rather than after the room's moderation delay; its result's `outcome` is
`sent`, `queued` or `injected` for an enhanced session. A Standard session
whose agent is not running (`conversation_error` on the run) answers
`queued` too: the message wakes nothing and is delivered once the agent runs
([When the agent exits](terminal.md#when-the-agent-exits)). A `queued` message
carries `agent_delivery: "queued"` until the agent takes it (`"taken"`, then
`"delivered"` once the agent accepts it), or turns `not_sent` with
`failure.code` `agent_refused`,
`agent_disconnected` (the agent's connection closed while it still waited, or
a restarted server could not reattach to the agent), or, when it was held while the agent started and the server then
could not hand it over, `session_unavailable`, `prompt_not_sent` or
`unsupported_image`. It turns `uncertain` with `agent_disconnected` and the
error when the connection closed after its prompt started a turn and before
the agent accepted it. Each change publishes `workspace.room_message`
([enhanced-sessions.md](enhanced-sessions.md#permissions-and-input)).
Repeating `run.inject` with an `idempotency_key` the member already posted
under to that session returns the stored message and wakes nothing.
Repeating it with `steer: true`
takes it off the agent's queue and adds it to the running turn. The result is
the message: `agent_delivery: "delivered"` with `outcome` `injected` when the
agent took it; still `"queued"` with `outcome` `sent` or `queued` when the turn
ended as the steer arrived, and the message starts or waits for the next turn;
unchanged with no `outcome` when the agent no longer held it queued; or
`uncertain` with `failure.code` `write_uncertain` and the error when the steer
failed. A member without **Steer** on the session is denied (`-32001`) by the
route's guard before the repeat is looked at, as for any `run.inject`. A
repeat that sends nothing because its text or attachments differ from the
stored message, the member does not control the session, the
session is paused, still waking or starting, the agent waits for an answer to
its request, or the agent does not support steering returns the message as
stored, still queued, with the reason in `not_delivered`. A message that
protecting the session cancelled comes back as stored, cancelled, with no
`not_delivered`. A server from before this returns the message unchanged,
without `not_delivered`.
`run.room.decide` with `{"message_id":"...","decision":"deliver"}` and the
caller's `control_session_id` and `control_generation` does the same for any
member's queued message, with the same `outcome` and `not_delivered`. A server
from before this answers `-32602`. Its other decisions, `approve` and `deny`,
settle a message held for the member in control.
`run.room.list` and the `run.inject` result give a message queued behind a
running turn `behind_turn_steerable` when its agent can take it into the turn
this way, and `behind_turn_since`, the turn's start, once it has waited there
ten minutes. They give a message queued for the agent of an Enhanced session
with no conversation open `awaits_conversation`: no turn runs, and it reaches
the agent once `run.conversation` opens one. On a server with the `sandbox`
feature a message the session holds carries `cause`: `sandbox` while it has
no sandbox up, `agent_not_running` while a Standard session's agent is not
running, or `conversation_not_open`. Such a message is held again after a
server restart, or wakes its session and is delivered when it was waiting for
[that wake](#mention-a-teammate). It is `not_sent` once the session ends.
A message the server could not hand to the agent at all is `not_sent` with
`failure.message` the real error and `failure.code`: `session_unavailable`
(no running agent, or a mode switch in flight), `prompt_not_sent` (such as a
sleeping session that failed to wake, a Standard session with a request its
agent reported still in `pending_inputs`, or a caller that left or whose
deadline passed before the write began), `unsupported_image`,
`session_protected`, `steer_denied` or `access_revoked` (the sender lost
**Steer** or membership before delivery), or `control_changed` (the session's
control lease changed before delivery). Protecting a session cancels every
message of another member that the agent has not taken yet, wherever it
waits: each reads `cancelled`, with `failure.code` `session_protected`, as
soon as protection is on; a message the agent already took reads `sent`.
Messages already waiting from someone who may steer the protected session, an
admin or its owner with the collaborator role, stay waiting; one whose sender
can no longer steer it when the agent takes it is `not_sent` with
`session_protected`. A message whose write to the agent a server exit
interrupted reads `uncertain` after the restart, with `failure.code`
`write_uncertain`: the agent may not have it.
A message is `uncertain` when the write to the agent began and the server
cannot say that the agent has it: an Enhanced agent that did not answer a
message added to its running turn within the server's limit (15 seconds from
the start of the delivery, which include reading attachments), or whose
connection closed while the server waited for it; a terminal write that
failed part-way; or a server that stopped after it claimed the message.
Nothing settles an `uncertain` message later, so a failure the server sees
before the write does not leave one: it is stored `not_sent` with the error.
A sleeping session that cannot be woken fails a `run.inject` that delivers
at once, with the error and no stored message, unless the message
[mentions a teammate](#mention-a-teammate); a message delivered after
its delay is stored `not_sent` for it, as above.
`sent` is the server's handover: for an Enhanced agent that says nothing for
1.5 seconds after a prompt that starts a turn it is recorded without the
agent's word. The server records the handover as `agent_delivery:
"taken"` right before its write to the agent, and `"delivered"` once the
Enhanced agent accepts the prompt, starting a turn with it or adding it to the
running one, or once the message is typed into a Standard session's terminal;
an agent that then refuses the message turns it `not_sent`. A message the
agent held behind its turn, or that waited for
the agent to start, and whose agent then disconnected is `uncertain` with
`agent_disconnected` if its prompt had started a turn, and `not_sent` if not. A caller that leaves once the write
to an Enhanced agent has begun does not cut it short; the write ends on the
server's own limit.

`run.capture.feedback` `{"run_id":"...","evidence_packet_id":"...","artifact_id":"...","pins":[{"x":12,"y":40,"note":"..."}],"note":"...","idempotency_key":"..."}` posts a person's notes on a capture retained in that session's packet as one `run.inject` message from them, result and refusals included ([Send notes on a capture](terminal.md#send-notes-on-a-capture)). It needs **Steer** on the session and the server option `assistant-actions`; with the option off it answers `-32001` `run.capture.feedback: notes on a capture need the server option assistant-actions, which is off`, and `server.info` lists the feature `assistant-actions` only while the option is on. Pins are capture pixels from the top left, at most 20, each note 1 to 500 bytes, and `note` at most 2,000 bytes; at least one pin or `note` is required (`-32602`, the limit named, such as `run.capture.feedback: pin 2 is at 1280,0, outside the 1280x800 capture`). A capture not retained in that session's packet, including one whose packet expired, answers `-32000` `run.capture.feedback: capture <id> is not retained in this session`, and an ended session `-32002`. The Assistant's tool socket and connectors are refused (`-32001`).

`run.inject` also accepts `attachments`, an ordered array of at most eight
references returned by `terminal.image` or `terminal.file`. Text may be empty
only when something is attached. References remain separate in the persisted
room message. Enhanced delivery resolves validated image bytes into ACP image
blocks; their short `cloudfield://room/<message_id>/<index>` URIs identify
authorized previews, not public download URLs. Image bytes are not copied into
the session item log. Each other file becomes a `resource_link` block whose
`name` is the absolute path in the sandbox and whose `uri` is that path as a
`file://` URL. The block includes `size` and a `mimeType` sniffed from the
first 512 bytes. The agent reads the file itself,
and the session item log keeps that URI. An image attached for an agent
without `prompt_images` refuses the message as **Not sent**; other files need
no capability.

`run.room.resolve` lets a comment's author, the run's owner, or an admin
complete or delete it: `{"message_id":"...","outcome":"done"|"deleted"}`.
Only a `comment` message can be resolved; a `question` answers `-32602`.
A done comment stays listed by `run.room.list` for history. A deleted one is
left out of `run.room.list`, and a download of its attachments answers
`-32000` "room image not found". Retrying with the same outcome replays
the saved result; a different outcome than the one already recorded is
`-32003`. Each resolution publishes `workspace.room_message` with
`resolution` set, so a client already holding the message can tell a
completed or deleted comment apart from one whose state did not otherwise
change. The event's `actor_id` is the member who resolved the comment; the
payload's `actor_id` stays its author. Activity reads "Alice completed a
note" or "Alice deleted a note".

`run.room.list` with `idempotency_key` returns the one message stored under the caller
for that session under that key, or an empty list: the key is looked up
under the caller alone, so a key another member used answers like one nobody
did. The answer has `by_key: true`. `before` and `limit` are checked as always
and then not used. A comment
that was deleted answers without its text, mentions and attachments.

#### Mention a teammate

A message posted with `run.room.post` or `run.inject` can mention teammates.
Each one is told at once, whether or not the message has reached the agent, by
a [notification](networking.md#notifications) on their devices, and finds it in
`attention.list`. `mentions` says which part of `body`, for `run.inject` of
`message`, names which member:

```json
{"workspace_id":"ws_...","run_id":"run_...","kind":"comment",
 "body":"Ada Lovelace, is this the right table?",
 "mentions":[{"member_id":"mem_...","start":0,"length":12}],
 "idempotency_key":"..."}
```

`start` and `length` count UTF-16 code units, as JavaScript string indexes do.
`body` holds the name without an `@`, which the dashboard draws in front of
it. Every result that returns the message returns its `mentions`, in the order
of `body`.

A `run.inject` with mentions to a sleeping session is stored before the session
wakes, and delivered after. Until then it reads `sent` with
`agent_delivery: "queued"` and `cause: "sandbox"`, or `queued` when it is held
for the member in control. If the server stops meanwhile, its next start wakes
the session and delivers the message. If the session does not wake, the result
is the stored message, `not_sent` with the wake's error. When its author's next
message has the same text and mentions, under a new `idempotency_key`, it takes
over the mentions, seen or not, and the one not sent has none.

| Method | Params | Result |
| --- | --- | --- |
| `run.room.mentionable` | `{"workspace_id":"...","run_id":"..."}`; View | `{"member_ids":["mem_..."]}`: everyone but the caller who can open the session. That needs access to every workspace the session has a repository of |
| `run.room.mention_seen` | `{"message_ids":["..."]}`, 1 to 100 of them; a person only | `{}`. Marks the caller's own mentions in these messages as seen. An id with no unseen mention of the caller's is ignored |

A new message is refused with `-32602`, and not stored, when it has more than
20 mentions, or when one of them is empty, lies outside `body`, overlaps
another, splits a character, or names the sender or a member who cannot open
the session (`invalid mentions: one of the people mentioned can no longer open
this session`). The text a mention covers must be the member's `display_name`
as it is now, else `invalid mentions: one of the people mentioned was renamed;
pick them again`. Repeating a stored post under its `idempotency_key` returns the
stored message without these checks. Only a person's own client may mention:
`mentions` from the Assistant or a connector is `-32001`.

`attention.list` returns the caller's unseen mentions in `mentions`, oldest
first and apart from `items`. It holds the newest 100, and older ones as those
are seen. Each is `{message_id, first_message_id, kind, run_id, workspace_id,
title, harness, from, body, mentions, since, ended}`. `title` and `harness` are
the session's, `from` is the author's member id, and `ended` says that the
session has ended. `first_message_id` is there only when the message took the
mention over from one that was not sent, and is that first message's id: a
client that notified the member of it need not do so again. The Assistant and
connectors get no `mentions`. A mention is listed
until the member marks it seen, the note is completed or deleted, or the author
takes the message back. A message that was denied, was not delivered, or was
cancelled by protecting the session keeps its mentions. While the session is
archived, or the member cannot open it, its mentions are left out. Deleting the
session deletes them.

#### Side questions

`run.side.ask` asks a side question about a Standard or Enhanced session.
Neither the question nor the answer enters the agent's conversation. The
server includes earlier answers about that conversation from the newest 20
answered questions. For a native answer a sleeping session wakes, and a
second CLI runs in its sandbox. Standard uses the launch model and effort
or the CLI defaults, not changes made later inside the terminal.

Pass text selected in Chat as `selection`, separate from the words the person
typed in `question`. The returned `question` quotes the selection first.
An agent that cannot read the session's text sees the [carried session
notice](security.md#carried-sessions) in place of the selection, including in
earlier questions. The Assistant cannot supply `selection`.

- Claude Code: `claude-agent-acp --cli -p --resume <session> --no-session-persistence --input-format stream-json --output-format stream-json --verbose --settings '{"disableAllHooks":true}' --strict-mcp-config`
  uses the [Enhanced CLI selection](harnesses.md#enhanced-adapters), including
  the adapter's copy when `claude` is missing or older. It runs no hook and
  starts no MCP server.
  A Standard Claude Code session uses `claude` directly.
- oh-my-pi and pi run in RPC mode without tools or session persistence.
- For any other agent, including custom and overridden CLIs, the caller must
  explicitly set `use_assistant: true` with the asker's consent on this
  question and have **Launch** as well
  as **Steer**. A separate tool-free CLI in a clean Assistant sandbox answers
  with the asker's Claude Code sign-in. Neither the
  session's account nor the Assistant's existing conversation is used.

Except for native Claude Code, the question includes recent text: in Enhanced,
up to 32 KiB from the newest 256 main Chat messages since the last reset or
switch from Standard; in Standard, the task, up to ten recent sent messages
and the latest report, each cut to 2,000 characters. It also includes up to
32 KiB of recent complete side exchanges. It never includes terminal captures.

Enhanced oh-my-pi and pi questions also include reported activity. To share
this with the asker's Assistant, disclose it and set `include_activity: true`
alongside `use_assistant: true` for that question. Without it the Assistant
gets Chat text and side exchanges only. Activity includes the latest plan,
background tasks, the latest report and up to 20 recent tool calls, including
subagent calls, with status, exit code, paths and excerpts of command output
and diffs. These can contain sensitive data. `include_activity` is not valid
for Standard sessions or native answers.

The call returns at once with the question `pending`. A `run.side_question`
event `{id, state}` is published when it is stored and again when it is
`answered` or `failed`; it never carries the text, so read `run.side.list`
again. A side question is
`{id, run_id, asker_member_id, question, answer, state, error, created_at, answered_at}`,
times in RFC 3339. `error` is the real error of a `failed` one, such as the
CLI's own message cut to 8192 characters, the tail of its stderr when it
exited without an answer, `no answer within 2m0s`,
`the answer is longer than 131072 bytes` for an answer over 128 KiB, or
`the server restarted before the answer arrived` for one a restart cut off.
The event stays out of the workspace timeline. Side questions are not counted
in [cost reports](insights.md#cost) or [workspace budgets](teams.md#budgets):
the server does not read the second CLI's usage.

A session answers one side question at a time: another while one is
pending answers `-32003` `A side question is still being answered.` A
session without a supported agent, or a request that selects the wrong
answering agent, gets `-32002`. The member who asked, repeating the same
`idempotency_key`, gets the stored question and asks nothing; the same key
from a different member on that session answers `-32003`
`run.side.ask: this idempotency key is in use on this session; send a new key`.
`agent.list` carries `side_questions`
for native Enhanced answers, `standard_side_questions` for native Standard
answers and `assistant_side_questions` for answers requiring consent. A
connector is refused both methods
(`-32001`), and the gateway does not replay `run.side.ask`.

### Methods for an external assistant

These serve a client with no dashboard and no stream, such as the
[connector](connectors.md); the CLI and dashboard may call them too.

| Method | Params | Result |
| --- | --- | --- |
| `attention.list` | `{"workspace_id":"..."}` (optional; omitted lists every workspace). View | `{"items":[AttentionItem]}`, oldest `since` first, for requests and blockers. Optional questions and recent defaults are separate arrays, `optional` and `defaulted`. A person's own read also has `mentions`, their unseen [mentions](#mention-a-teammate). |
| `run.input.respond` | `{"run_id":"...","request_id":"...","option_id":"...","values":{...}}`; Steer | `{"status":"answered"}`, or `{"status":"already_answered"}` when an earlier answer won |
| `question.answer` | `{"question_id":"q-...","option_id":"..."}` or `{"question_id":"q-...","text":"..."}`; Steer, and the recipient | `{"state":"answered"}`, or `{"state":"answered_late"}` after the question's default was taken ([Ask the owner](coordination.md#ask-the-owner-and-keep-working)) |
| `question.dismiss` | `{"question_id":"q-..."}`; Steer, and the recipient; only for a session that ended | `{"state":"dismissed"}` |
| `question.pictures.request` | `{"question_id":"q-...","version":2,"idempotency_key":"..."}`; Steer, and the recipient; never a connector or the Assistant | `{"state":"requested"}`, or `{"state":"already_requested"}` when another request for that version came first ([Ask for new pictures](coordination.md#ask-for-new-pictures)) |
| `question.history` | `{"workspace_id":"...","before":"...","limit":50}`, each optional: `workspace_id` narrows to one workspace, `before` is the previous page's `next`, `limit` is 1 to 100 (50 when omitted). View | `{"items":[QuestionHistoryItem],"next":"..."}`: the closed questions of the caller's own sessions, the last closed first ([Where a person sees a question](coordination.md#where-a-person-sees-a-question)). `next` is set while older ones remain; a page may hold fewer than `limit` with it set |
| `run.report.get` | `{"run_id":"...","report_id":"..."}` (View); `report_id` is a success, failure or blocked report's `report_id` from the session's `workspace.timeline` entry | `{"report":{"id":"...","run_id":"...","outcome":"...","summary":"...","next_action":"...","body":"...","created_at":"..."}}`; `body` is absent for a report sent without one. A report of another session answers `-32000` exactly as an id that does not exist |

An `AttentionItem` is `{kind, run_id, workspace_id, title,
harness, reason, since}` plus what answering it needs. Each pending request
and room decision has its own item. A status item carries `status_seq` so a
client can distinguish two occurrences even in the same second. A held
start also supplies `status_changed_at` to identify the attempt while
`since` still gives the first hold. A
[stalled](failure-handling.md#stalled) session's item is a `needs-input` one
that also carries `stalled`, the rule's name (`owed-wake`,
`ready-not-queued` or `message-behind-turn`); its reason starts `Stalled: `
and its `since` is when the server found the rule to hold. `kind` is one of
`permission`, `question`, `queued-message`, `room-question`,
`conversation`, `disconnected`, `machine-gone`,
`blocked`, `needs-input`, `failed`, `checkout-refused`, `assistant_card`
or `ask`. Reviews, interruptions and kept checkouts are session records,
not requests. `run.resume` takes a kept checkout up; `run.discard` deletes it.
`machine-gone` is an open session of the caller's whose
[joined machine](machines.md) a person removed; `run.start_elsewhere` starts it
again, and it is listed before anything else the session asked for.
`checkout-refused` is an open session of the caller's whose diff a refused
object of its checkout stopped. Its reason is `Diff not current: <error>`,
and its time is when the refusal began. A `failed` item takes precedence. `ask` is an
open question a session asked the caller, one item per question beside the
session's own item, listed only in a workspace with the questions setting
on. It carries `question: {id, text, source, options, pick, reason,
default, deadline, urgency, in_person, state, ended, to_parent, answers}`.
`answers` is true when `question.answer` takes an answer now: while the
session is live, or after it ended when the answer goes to its live parent
(`to_parent`); otherwise `question.dismiss` closes it. Questions that cannot
be answered and nonblocking questions with defaults are in `optional`, not
`items`. Questions that took
their default while nobody answered are not in `items` but in the result's
`defaulted` array, as `ask` items with `state` `defaulted`, from the last
24 hours or since `defaulted_since`. The server ignores `shown` and
`shown_run_id`. The Assistant keeps the question versions shown by
`cloudfield_needs_attention` and by `cloudfield_get_session` for the named session.
A session whose
model provider keeps refusing is `needs-input` with the reason
`The model provider refused <n> turns in a row`. `conversation` is an
Enhanced session whose agent did not restore its conversation (reason
`Conversation not restored: <the agent's error>`), listed to its owner and
answered with `run.conversation`. `permission` and
`question` carry `request: {id, kind, title, options, schema}`; an enhanced
session's `options` are `{id, label, kind}`, `kind` being `allow_once`,
`allow_always`, `reject_once` or `reject_always` for a permission, and a
Standard session's request has none: it is answered in the terminal. A sudo
request, in either mode, offers `allow-once` (`allow_once`) and `deny-once`
(`reject_once`), and is listed only to the session's owner and admins. A link
request is a `question` whose `request` also carries `url`: open that page,
then accept or decline.
`room-question` and `queued-message` carry
`message: {id, body, from, via}`: a room
question to answer with a `run.room.post` reply, and a steer request to
decide with `run.room.decide`. `via` is the room message's: `agent mail`
marks a held [typed wake](harnesses.md#typed-wake), which the server writes
as the session's owner and no client can post. A `room-question` whose text cannot be read
says `A teammate asked a question` and has no `message`. An item with no
known `since` sorts last.

`run.input.respond` is `run.input.answer` without a control lease. It
answers under the session's control admission, so nobody can take control
between its check and the answer. With nobody in control, or the caller in
control from another tab, it answers. While another member holds control,
including during their reconnect window, it answers `-32003` with
`data: {"reason":"control_held","member_id":"..."}` and the controller's
name in the message: the request is theirs, and taking control from them is
the dashboard's **Request control**, which they can deny. An unknown request is
`-32000`.

A sudo request is answered whoever holds control. `allow-once` needs the
session's owner or an admin, `-32001` otherwise; `deny-once` needs only Steer.
One already decided, withdrawn or timed out is `-32000`, so the gateway does
not replay `run.input.respond`. From the moment a close or a stop begins, a
decision is `-32001` `session <id> is closing, so its sudo request cannot be
answered`, with `closed` or `being stopped` in place of `closing`. The
request stays open, within its 10 minutes, for a resume that thaws the
same agent.

`question.answer` and `question.dismiss` admit only the question's recipient:
the member in control of the session while one is (`control_held` for anyone
else), else its current owner. A `needs-input` question's answer is then
posted as `run.inject` posts a prompt.
An answer that lost to another answer, the default, supersession or dismissal
is `-32003`, so the gateway replays neither `question.answer` nor
`question.dismiss`.

A `QuestionHistoryItem` is `{run_id, workspace_id, title, harness,
asked_at, closed_at, question}`, `question` as an `ask` item's, with its
closed `state`, plus how it closed: `answer_option`, the option answered or
taken as the default, or `answer_text`, an answer in words; `answered_by`,
the member who answered or dismissed it, absent for a default, a
supersession or a dismissal by archiving; `answered_through`, the connector
that answered (`<client> connector <id>`) or the grant an Assistant's answer
passed under (`Assistant under grant <id> v<n>`), absent for the Cloudfield
app and CLI and for an Assistant answer a person approved on its card.

`run.launch` and `template.launch` take an optional `idempotency_key`
(at most 256 bytes). A retry by the same member with the same key and
params returns the session the first launch started, with `"replayed":
true`, and launches nothing; one with other params is `-32003` (an
omitted `permission` and `"default"` are the same), and one
whose session was deleted is `-32000`. One key names one launch across both
methods. The key is reserved before the launch and records the session as
soon as its row exists, so a launch that fails after that replays as the
session it left. A retry while the first launch is still provisioning
returns that session at once instead of waiting for it. A retry of a key
whose launch failed before creating a session launches again; so does one
after the server stopped in the instant between creating the session and
recording it. When recording the session fails, the launch answers the store
error naming the session it started: a retry with that key would launch
again, so look the session up instead. A [member merge](teams.md#link-or-merge-sign-ins)
gives the survivor the absorbed member's keys: the survivor's retry with
the same params replays the absorbed member's session, and other params
are `-32003`. Under a key both members used, the survivor's own launch
keeps it. A launch still between reserving its key and recording its
session when the merge lands fails: it is refused because the member was
merged, or it answers the recording error above. Either way the
reservation moves with no session, and the survivor's retry launches
again.

`run.pr.status` and `run.pr.feedback` default an omitted `expected` to the
checkout's branch and head, and an omitted `target` to the pull request the
dashboard proposes: the branch's upstream (else `origin`, when the workspace
sets an origin) as the head, into the session's base branch on the workspace's
GitHub source, or on the head repository without one. A checkout with no GitHub
push remote answers `error` saying to pass `target`, and one on a detached HEAD
answers `error` saying to pass both. `run.pr.status` returns the `expected` and
`target` it used, to pass to `run.pr.create`. Once a finished session's sandbox is
gone, both report the pull request the session last recorded (`number`, `url`,
`state`). `run.pr.feedback` then reads the pull request, its checks and its
reviews from GitHub in one read, with the GitHub login of the session's home, as
`gh` in the session did, so `head_oid`, `state` and `merged_at` match the checks;
it has no comments, `mergeable` or `merge_state_status`, and sets
`comments_unavailable: true` so empty comment lists do not read as none,
within the same `limit` and byte budget; `truncated` is also set when a review
body was cut at 2000 characters, and `error` says why when that read fails.
When only the reviews fail, it keeps the checks, sets
`reviews_unavailable: true` and says why in `error`.

A server without subsessions answers their methods with `-32004` and
`data: {"reason":"children_unavailable"}`.

`template.list` gives each template a `version`, which changes whenever its
task, agent, mode, model, effort, permission or parameter defaults do. `template.launch` with
`expected_version` fails with `-32003` `templates: template changed: <name>
was saved again and is now version <new>, not <old>` instead of launching a
template changed since it was read. A retry with the launch's `idempotency_key` replays its
session whatever `expected_version` it names. With `replay_only: true` it launches
nothing: it returns the key's session, or fails with `-32000` when the key started
none.

`server.info` carries `dashboard_url`, the tailnet dashboard's base URL
without a trailing slash, only while that dashboard serves. Links use the
dashboard's query state: `<dashboard_url>/?run=<run_id>` opens a session. The edge serves no
dashboard, so there is no link without `web-port`.

Check `server.info.features` for `machine-management` before offering changes
to joined machines. Members can still read `host.list` without that feature.

The dashboard also calls these methods through the same route:

| Method | Params | Result |
| --- | --- | --- |
| `run.patch` | `RunPatchParams` (`{"run_id":"...","from":"...","to":"...","repo":"..."}`; `from` and `to` optional, `to` only with `from`; `repo` is a workspace ID from the session's `repos`, empty for the primary repo) | `RunPatchResult` - the same JSON shape the patch `GET` answers |
| `coord.messages.list` | `{"workspace_id":"...","run_id":"...","correlation_id":"...","before":"...","limit":50}` (only `workspace_id` required; `run_id` matches either side) | `{"messages":[{"id":"...","workspace_id":"...","from_run_id":"...","to_run_id":"...","kind":"message"\|"question"\|"reply"\|"report","correlation_id":"...","body":"...","created_at":"...","delivered_at":"...","acked_at":"...","outcome":"...","summary":"...","next_action":"..."}],"next_before":"..."}` newest first; report fields only on `report` rows. See [coordination.md](coordination.md#seeing-agent-messages) |
| `server.disk` | none | `ServerDiskResult` - the same JSON shape the disk `GET` answers |
| `server.capacity` | none | `ServerCapacityResult`; any member. What the server measures before it starts or wakes a session: `cpu_count`, its logical CPUs, `memory_total_bytes`, `memory_available_bytes`, `memory_floor_bytes` (what it keeps available) and `start_memory_bytes` (the least a launch needs above that); `server_stall` against `server_stall_limit` (launches refused) and `host_stall` against `host_stall_limit` (VMs saved), each absent where it is not measured (no pressure accounting, or a server in the root cgroup); `disks` (`name`, `total_bytes`, `free_bytes`, `reserve_bytes`: what a launch leaves free, `save_band_bytes` of it for saving session VM memory, `booked_bytes`: what is booked by the server's writes under way, each at its full size until it ends, which a launch needs free as well) and `start_disk_bytes`, or `disk_unchecked` when the disk check is off; `vms` (`awake`, `frozen`, `paused`, `saved`, `stopped`, and `closed`: of closed sessions, still in memory); `last_launch_refusal` and `last_wake_refusal` within 14 days (`at`, `op`, `cause`, `text`, and `run_id` for a super admin); `day` and `fortnight`, the [capacity counters](failure-handling.md#what-the-server-did-for-want-of-memory-or-disk) summed over the whole hours of the last 24 hours and 14 days (`kind`, `op`, `cause`, `count`, the byte sums, `waited_seconds`, `max_waited_seconds`, `last_at`), and `awake_vm_seconds_day` and `awake_vm_seconds_fortnight`, the time session VMs were awake or frozen over the same hours, summed over the VMs, each absent when zero. `memory_error`, `stall_error` and `disk_error` say why a measurement is missing; for a caller who is not a super admin they, and the `text` of a refusal with cause `unknown`, are a fixed sentence, since the server's error can name a path of the host |
| `host.list` | none | `{"hosts":[Host]}`; any member. Every [joined machine](security.md#joined-machines) not removed, oldest first: `id`, `name`, `fingerprint` (SHA256 of its key), `mode` (`joined`, `named`, `on` or `off`), `sessions` (how many have their VM there), `session_cap` (0 is no limit), `environments` (the number of saved environments this machine should have), `environments_copied` (how many it has), `takes_none` (why one that is turned on takes no new session now), `release` and `protocol` from its last hello, `link` (`connected`, `unreachable` or `never`; the server holds it in memory) with `link_since`, `session_link_down` (true when heartbeats arrive but the session connection is down), `round_trip_ms`, `needs_update`, `second_connection_at`, `refusal` and `refusal_at` (why the server last refused a connection made with its key, until the next accepted one), `report` (memory, disk, CPU and VM counts under the names of `MachineReport` in `internal/hostproto/hostpb/host.proto`; absent when older than the grace period) with `report_at`, `joined_at`, and `home_allowed`, true by default and false when the caller keeps their sessions off this machine. `server_name` is what to call the server itself beside its hosts, and `machines_off` why no session runs on any of them and what turns that on. A super admin also gets `workspaces`, the ids of the workspaces it is allowed; for anyone else `report.vm_host_error` is a fixed sentence. A server with no host answers `{"hosts":[]}` |
| `host.set` | `{"host_id":"...","name":"...","mode":"named"\|"on"\|"off","session_cap":n}`, each but `host_id` optional; super admin only | the `Host`, as `host.list` shows it. A mode never goes back to `joined` |
| `host.join_code` | `{"address":"server.example:2222"}`, optional; super admin only | `{"code":"...","address":"...","expires_at":"..."}`. The code a new machine joins with, shown only here; it replaces any earlier one. Without `address` the server answers its own name and SSH port |
| `host.remove` | `{"host_id":"..."}` with optional booleans `force` and `powered_off`. Super admin only. | `{}`. The server saves the sessions, revokes the host key and closes its connections. A refusal returns `-32002` with `data.reason`. For `unsaved_sessions`, retry with `force: true` only to accept loss of the listed work. For `machine_running`, power off the machine and ensure its old VMs will never resume before also setting `powered_off: true`. |
| `run.start_elsewhere` | `{"run_id":"..."}` | `RunResult`. Starts a session whose machine was removed again on the server itself, from its last save |
| `host.workspace.set` | `{"host_id":"...","workspace_id":"...","allowed":bool}`, all required; super admin only | the `Host` |
| `host.member.set` | `{"host_id":"...","allowed":bool}`, both required; any member, for their own home | the `Host` |
| `server.update_status` | `{"refresh":bool}` (optional) | `ServerUpdateStatusResult`; any member. Besides the update state it carries `channel` (`stable`, `beta` or `nightly`), `channel_pending` while a new server has not chosen and follows beta, `server_build`, and `latest_build` and `latest_channel` of the newest release on the channel; `channel_wait` is true while the running build is above it, so the server stays on its build until the channel reaches it. `auto_update` is when the server applies a release by itself: `off`, `idle` or `available`; `prompt` is the release an `off` server asks its super admins to apply, and `auto_update_note` is `off` or `dropped` on a server that updated itself before the setting existed, until a super admin chooses. `pending.by_server` marks an update the server scheduled itself and `pending.rule` the setting it applies under, `last.rule` the one the previous update applied under, `waiting.starting` how many sessions have not finished launching, `waiting.retry_at` the earliest the server tries again after it took an attempt back, and `declined` (`{"version","build","hotfix"}`) is the build it no longer schedules by itself. `channel_pointers` maps `nightly`, `beta` and `stable` to `{"version","build","hotfix","published_at"}`, each only for a pointer the last check fetched and verified, so a channel whose pointer stopped moving shows its age; it is display only. Builds and hotfixes are absent for build 0 |
| `server.auto_update_set` | `{"auto_update":"off"\|"idle"\|"available"}`; super admin only | `{"auto_update":"off","previous":"idle","retired":"v0.9.0-nightly.14"}`. `retired` is the update the server had scheduled itself, cleared because the setting is now `off`; it is not declined, so the next check prompts for it. The call clears `auto_update_note`, and the server takes the release its last check found under the new setting at once, unless scheduling that release is failing, which keeps to its backoff |
| `server.release_channel_set` | `{"channel":"stable"\|"beta"\|"nightly","dry_run":bool}`; super admin only | `{"channel":"beta","previous":"nightly","saved":bool,"running":{"version","channel","build","hotfix"},"target":{...},"target_error":"...","wait":bool,"retired":"v0.9.0-nightly.14","kept":"v0.9.0-nightly.14","kept_error":"..."}` - what the confirmation states: the running release, the newest on `channel` by its signed pointer (`target`, or `target_error` when it cannot be read) and whether the server would wait on its build. `retired` is the pending update the new channel does not take, which saving retires as failed. `kept` is a pending update the change left in place because its manifest could not be fetched to check it, with the fetch error in `kept_error`; the server still refuses it at its idle moment if the channel does not take it. `dry_run` saves nothing; otherwise the channel is saved and checked at once. It never installs anything. |
| `system.resource_map` | `{}` | `ResourceMapResult` reports cores, memory bytes and disk bytes for session VMs. Read it only with the `resource-map` feature. Check `unavailable` before using totals. [Resource map](insights.md#resource-map) explains which details you can see. |
| `system.stats` | `{"since_ms":1761100000000}` (optional; Unix milliseconds, 0 or absent returns the whole window) | `SystemStatsResult` - `{"interval_ms":5000,"retention_ms":3600000,"host":{"cpu_cores","memory_total_bytes","swap_total_bytes","uptime_seconds"},"host_error":"","samples":[{"t_ms","cpu_user","cpu_system","cpu_iowait","cpu_steal","memory_used_bytes","memory_available_bytes","memory_free_bytes","swap_used_bytes","load1","load5","load15","net_rx_bps","net_tx_bps","disk_read_bps","disk_write_bps","pressure_cpu","pressure_memory","pressure_io"}],"containers_at_ms":0,"containers_error":"","containers":[{"owner_kind":"run"\|"browser"\|"member","owner_id","member_id","workspace_id","title","status","cpu_cores","cpu_limit_cores","cpu_throttled_percent","memory_bytes","host_memory_bytes","memory_limit_bytes","pids","pids_limit","net_rx_bps","net_tx_bps","disk_read_bps","disk_write_bps"}],"others":{"containers","cpu_cores","memory_bytes"}}`. The host is sampled every 5 s from server start and kept for an hour; CPU fields are percent of all cores over the interval, and the `pressure_*` fields (PSI `some avg10`) are absent without `/proc/pressure`. Host sampling reads `/proc` and `/sys`, so on a non-Linux server `host_error` says so. Containers are sampled only while a `system.stats` call arrived in the last 60 s; a call while idle starts sampling without waiting for it and the next sample follows 1 s later. `containers` is empty and `containers_at_ms` 0 when the latest snapshot is older than two intervals, and `containers_error` carries the Docker error when sampling failed. A session's browser sidecar is its own entry with `owner_kind` `browser`, the session's id and its own limits. `cpu_cores` and the rate fields are absent until a container has two samples; `cpu_limit_cores` is absent when unlimited. `memory_bytes` is the use `memory_limit_bytes` caps; for a VM that is the use inside the VM, and `host_memory_bytes` is what the VM holds of the host's memory, absent for a Docker container or when the VM's cgroup could not be read. A member sees only their own containers; `others` sums the rest, counting `host_memory_bytes` where present, and any container with no session or member owner, and is absent when empty |
| `run.size.request` | `{"run_id":"...","size":"mem-32","reason":"The build needs more memory."}` | `RunSizeSetResult`. Requires the `session-sizes` feature and a person who can steer the session. An accepted request still needs [restart consent](failure-handling.md#needs-you). |
| `run.held` | `RunIDParams` (`{"run_id":"..."}`) | `RunHeld` - `{"lines":["..."],"window_seconds":60,"periods":600,"throttled_periods":120,"limit_cpus":2,"cpu_waited_percent":38.2}`; refused exactly as `run.get` for a session the caller cannot reach. What held the session's VM back for CPU over about the last minute, read from its unit's cgroup every 10 s: `periods` and `throttled_periods` from `cpu.stat`, `limit_cpus` from `cpu.max` (absent without a limit), and `cpu_waited_percent`, the share of the window `cpu.pressure` counts as `some`, absent without pressure. `lines` are the sentences to show, empty when nothing held it back ([A session held back for CPU or memory](failure-handling.md#a-session-held-back-for-cpu-or-memory)). Until the server has 30 s of readings, while the session is paused or its VM asleep, from the first reading after the VM was frozen or stopped (at most 10 s later), and when the last reading is over 30 s old, there is no CPU line or figure, and never for a Docker session. A VM started again begins a new window. For memory, also while the VM is asleep: `frozen_since` while the memory brake keeps the VM frozen, or `frozen_before_restart` for one a server before this one froze; `memory_saved_at` while it sleeps saved to disk for memory; `last_frozen` and `last_memory_save` (`from`, `to`) for the last brake freeze and save for memory that ended within the last hour. Times are RFC 3339 |
| `server.run_limits` | optional `cpus`, `memory_bytes`, `pids` (`0` clears one); setting any is admin only | `{"limits":{...},"default":{...},"effective":{...}}` - what an admin set, what an unset field gets (the flag or automatic value), and what a session with no override of its own gets. New containers only. `run.launch` takes `limits` `{cpus,memory_bytes,pids}` to override them for one session |
| `server.live_session_limit` | optional `max_live_sessions_per_member` (`0` is no limit); super admin only, to read or set | `{"max_live_sessions_per_member":8,"most_live":5}` - the most live sessions, subsessions included, a member may have when they start or resume one (a handoff is not checked), and how many the member with the most owns now; an open session with no sandbox does not count. A launch or the resume of an ended session past it is refused with `-32002` and `<member> has 8 live sessions, the limit; close one or ask a super admin`, with `data` `{"holding":[{"run_id":"...","title":"..."}]}`, the member's sessions that hold a sandbox and the caller may kill, least recently used first, the title falling back to the task; the start of a sandbox for an open session fails as a start, with that message as its sandbox error ([environments.md](environments.md#live-sessions-per-member)) |
| `server.awake_settings` | none to read, or `settings` with all eight fields to replace them; super admin only, on a server with the [`awake-settings` option](server-admin.md#server-options) (without it `-32002` and the command that turns it on) | `{"settings":{"max_awake_sessions":2,"max_waiting_starts":0,"start_wait_seconds":0,"cpu_floor":0.5,"host_cpu_reserve":2,"session_slice_weight":0,"max_spares":0,"start_brakes":false},"effective":{...},"awake":1,"cores":16}` - the settings for [awake sessions](environments.md#awake-sessions). `effective` is `settings` under the [operator file](server-admin.md#operator-managed-servers), where the server has one, with the default in place of each `0` that has one; `start_limits` (`{"minute":6,"hour":30,"day":120}`) are what `start_brakes` allows under the settings in force, on or off; `"managed":true` says the operator owns the settings, and a set is then refused with `-32001` `set by your operator`; `awake` the sessions awake now and `cores` the server's physical cores (with `"cores_are_threads":true` its logical CPUs, where the cores could not be counted). A negative number, a `start_wait_seconds` above 9223372036 or with a fraction, a CPU figure above `cores` or a `session_slice_weight` outside 1 to 10000 is `-32602`. Settings that are saved and that the server could not put in force answer `-32603` with the reason |
| `server.awake` | none; needs the `awake-settings` option as above | `{"awake":2,"limit":2,"holding":[{"run_id":"...","title":"...","owner":"Ada","working":true,"may_pause":true}],"others":[{"owner":"Grace","count":1}]}` - the sessions awake now: in `holding` those the caller may read, the one awake longest first, with `working` (a turn, a request or an operation keeps it awake) and `may_pause` (the caller may pause it with `run.pause`); in `others` the rest, counted by owner. `limit` is `0` with no limit |
| `server.sysbox.status` | none; admin only | `{"state":"on"\|"off"\|"unsupported"\|"installing"\|"failed","reason":"...","log":"..."}` - whether Docker lists `sysbox-runc`. `reason` explains `off`, `unsupported` and `failed`; `off` with a reason naming `sudo cloudfield-server sysbox install` means the server is not root. `log` is the last 8 KiB of installer output |
| `server.sysbox.install` | none; admin only | the same status. Starts the installer in the background, one at a time; a call while one runs returns `installing`. Poll `server.sysbox.status` until `on`, `unsupported` or `failed`. The server then uses Sysbox for new containers at once. Never retried after a transport failure. While it runs, `server.update` answers `-32003` |
| `account.usage` | `{"account_member_id":"<member-id>","refresh":false}` (`account_member_id` must identify the caller or be empty) | `{"account_member_id":"<member-id>","providers":[{"provider":"claude"\|"codex","status":"ok"\|"stale"\|"unauthenticated"\|"unsupported"\|"unavailable"\|"error","windows":[{"id":"...","label":"...","model":"Opus","used_percent":12.5,"resets_at":"2026-09-18T13:00:00Z"}],"plan":"...","updated_at":"2026-09-18T11:59:00Z","checked_at":"2026-09-18T12:00:00Z","retry_at":"...","error":"..."},...]}`; `model` names the model a window [limits on its own](agents.md#when-a-plan-limits-one-model) and is omitted for any other window |
| `insights.get` | `{"workspace_id":"","scope":"mine"\|"everyone","from":"<RFC3339>","to":"<RFC3339>","time_zone":"America/Los_Angeles"}` | `{"generated_at":"...","from":"...","to":"...","time_zone":"...","bucket":"day"\|"week","totals":Totals,"previous":Totals,"series":[{"start":"2026-10-09","launched":3,"completed":2,"merged":1,"failed":0,"interrupted":0,"abandoned":0}],"heatmap":[{"date":"2026-04-20","runs":2}],"by_workspace":[{"workspace_id":"...","name":"...","launched":4,"finished":3,"failed":1}],"by_agent":[{"harness":"claude","model":"","launched":4,"finished":3,"failed":1}],"durations":{"runs_measured":9,"median_run_seconds":1260,"p90_run_seconds":4100,"state_runs_measured":6,"median_working_seconds":900,"median_waiting_seconds":240,"median_response_seconds":75},"cost":{"metered_runs":3,"unmetered_runs":6,"cost_usd":4.12,"input_tokens":120000,"output_tokens":9000,"total_tokens":129000,"by_agent":[{"harness":"claude","metered_runs":3,"unmetered_runs":0,"cost_usd":4.12,"input_tokens":120000,"output_tokens":9000,"total_tokens":129000}]},"pull_requests":{"opened":2,"merged":1},"success":{"runs":{"succeeded":4,"finished":9}},"outcomes":{"runs":Outcome,"series":[{"start":"2026-10-09","runs":Outcome}],"members":[{"member_id":"...","display_name":"...","color":"#e6194b","runs":Outcome,"series":[{"start":"2026-10-09","runs":Outcome}]}]},"recent":[{"run_id":"...","title":"...","workspace_id":"...","status":"completed","reason":"","harness":"claude","model":"","created_at":"...","finished_at":"...","duration_seconds":1200,"pr_url":"","pr_state":""}],"needs_you":2,"coverage":{"state_times_since":"...","pull_requests_since":""}}`; `Outcome` is `{"done","failed","abandoned"}`; `outcomes.members` is filled only for `scope` `everyone`. `Totals` is `{"launched","completed","merged","failed","interrupted","abandoned","killed","active","finished"}`. What each number counts is in [insights.md](insights.md) |
| `agent.list` | `{"account_member_id":"<member-id>"}` (must identify the caller or be empty) | `{"agents":[{"name":"claude","display_name":"Claude Code","glyph":"claude","source":"shipped"\|"member","installed":true,"executable":"claude","enhanced":"native"\|"adapter"\|"none","enhanced_installed":false,"switchable":true,"unwindable":true,"side_questions":true,"login_found":true,"login_problem":"","login_blocks_launch":false,"default_mode":"tui"\|"acp","enhanced_default":false,"login_command":"claude auth login","console_login_command":"claude auth login --console","login_kind":"interactive","install_script":"...","enhanced_install_script":"..."}]}` - the caller's own shipped and member-defined agents; `installed` reads the caller's `~/.local/bin`. `glyph` is the shipped name, or `custom` for a member-defined agent. `enhanced_installed`, `login_found` and `enhanced_default` are described in [harnesses.md](harnesses.md#enhanced-adapters); `default_mode` is `acp` when `enhanced_installed` is true, else `tui`, the mode a `run.launch` without `mode` starts in; `executable` is the command the agent sessions, which a member's agent may name differently from the agent; `login_found` is absent for an agent that declares no login path. `login_problem` is why the login cannot sign the agent in, empty when the server knows of none, and `login_blocks_launch` whether `run.launch` on the account refuses over it ([harnesses.md](harnesses.md#when-a-login-is-signed-out)). `login_command` is the vendor's sign-in command `cfd agent login` types, `login_kind` is `device` when it prints a URL and code and needs nothing typed back, else `interactive`; both are absent for a member-defined agent. `sign_in_sandbox` is true on your own account when the server signs the agent's default login in in a sandbox of its own, which `agent.login.add` with `replace` set to `default` starts, and `sign_in_refused` is why it signs the agent in nowhere; both are absent unless the server runs [scoped sessions](scoped-sessions.md). For shipped Codex on your own account in person, `api_key_login` is true when the server supports `agent.login.api_key`. For the same caller, `saved_login_kind` is `API key` or `ChatGPT sign-in` when recognized, otherwise absent. It describes the saved login, which `CODEX_API_KEY` overrides in Background `codex exec`. `console_login_command` is the sign-in for an Anthropic Console account instead of a subscription, which `cfd agent login --console` types; only Claude Code has one ([agents.md](agents.md#claude-subscription-or-anthropic-console)). `side_questions` is present and true for an agent that answers [side questions](#side-questions). `switchable` says whether `run.mode.switch` can move a running session of that agent between Standard and Enhanced, and `unwindable` whether `run.unwind` can take its Enhanced sessions back to an earlier message. |
| `agent.login.check` | `{"agent":"codex"}` or `{"agent":"claude"}` | `{}` if no session uses your default login for that agent, otherwise `-32003`. For Codex this includes ended sessions whose sandbox is not yet removed. This check reserves nothing. |
| `agent.login.list` | `{"agent":"codex"}` requires `logins` and `codex-logins` in `server.info.features`. `{"agent":"claude","workspace_id":"<workspace-id>"}` also asks what signs Claude Code in there whatever the login. | `paid_by` answers `workspace_id`: a workspace or server variable or `~/.claude/settings.json`, or `""` for none. Check `added_refused` before sign-in. Each named login in `logins` has `automatic:false`. Use its ID in `account.usage.login` or as `login` in a new `run.launch` with `harness:"codex"`. |
| `agent.login.use_at_limit` | `{"agent":"claude","login_id":"default","use_at_limit":false}` | `{}`. Only the owner can set this on a Claude subscription login. Use the ID and optional `use_at_limit` from `agent.login.list`. See [Usage credits](agents.md#usage-credits). |
| `agent.login.add` | For Codex use `{"agent":"codex","name":"work"}` or replace `name` with `replace` set to a named login ID. `replace` set to `default`, with no `name`, signs the default login in where `agent.list` gives `sign_in_sandbox`. | Open the sign-in terminal with the returned login ID in `agent_login`. Use `agent.login.result` or `agent.login.cancel` for that sign-in. |
| `agent.login.remove` | `{"agent":"codex","login_id":"<login-id>"}` | Removes the caller's named login and its files when unused. |
| `agent.login.api_key` | For the default login use `{"agent":"codex","api_key":"…"}`, optional `"replace":true` for an existing login. Through `cloudfield gui` include `gateway_link` from the dialog's initial `link.status` (`link_key`). | For [named Codex logins](agents.md#named-codex-logins), require `codex-logins` before sending a key. Add `name` to create or `login_id` and `replace:true` to replace. These return the login record. The default returns `{}` when Codex saved the key, without testing vendor acceptance. Only the member in person may save it. For the default, an existing login without confirmation or a Codex session using the default path (an ended one until its sandbox is removed) returns `-32003`. The gateway refuses a changed link and never replays this call. See [Codex](harnesses.md#codex). |
| `agent.models` | `{"name":"claude","account_member_id":"<member-id>","refresh":true}` (`account_member_id` and `refresh` optional) | `{"models":[{"id":"opus","name":"Opus 5.5","description":"..."}],"default_label":"Opus 5.5 · ...","source":"agent"\|"cache"\|"none","fetched_at":"<RFC3339>","error":"..."}` - the models the agent's installed CLI offers on the account's login, cached for an hour and until Cloudfield updates the agent; `refresh` discovers again. `error` is the last failed discovery's error, also when `models` holds the last list that worked (`fetched_at` says when); a failure is retried after a minute. `cache` is Codex's own `~/.codex/models_cache.json`; `none` lists nothing. See [harnesses.md](harnesses.md#choose-a-model) |
| `agent.install` | `{"name":"claude","enhanced":true}` (`enhanced` optional) | `{"log_tail":"...","installed":true,"enhanced_installed":true,"error":"the install command exited 1"}` - runs a shipped agent's install command, and its adapter's with `enhanced`, in the caller's environment terminal, starting it if needed; `error` is set when the command failed. Needs the launch capability. Answers within 10 minutes; one install per member at a time, a second answers `-32003`. It goes on when the caller disconnects. The command has no input and no terminal to ask on; `log_tail` is the end of what it printed, as plain text |
| `agent.install.output` | `{"offset":1024,"started_at":"<RFC3339>"}` (omit both at first, then the last answer's) | `{"name":"claude","command":"...","phase":"waiting"\|"starting"\|"installing","running":true,"started_at":"<RFC3339>","ended_at":"<RFC3339>","elapsed_ms":42000,"error":"the install command exited 1","start":1024,"output":"...","offset":2048,"received":123456789,"more":true}` - the caller's own running install, or their last one since the server started; empty `name` when there is none. `waiting` is for an agent update that was already running, `starting` for the environment terminal. `output` is raw terminal output of an 80-column terminal, control sequences included, from byte `start`; `start` is not the `offset` asked for when that output is no longer kept (the last 256 KiB always are) or another install began, so draw it on an empty screen. `more` means read again now. `received` counts the bytes the environment terminal received since the command started, and is absent when unknown. Needs the launch capability |
| `agent.remove` | `{"name":"claude"}` | `{"removed":["~/.local/bin/claude","~/.local/bin/claude-agent-acp"]}` - removes an agent from the caller's own environment so new sessions cannot start it. A shipped name (it wins over a member's definition of the same name; `custom` is not removable) deletes its `~/.local/bin` links, the Enhanced adapter's too; `removed` lists those that existed, and none existing answers `-32602` `agent "claude" is not installed in your environment: ~/.local/bin/claude does not exist`. Any other name deletes the caller's definition and answers `{}`, or `-32602` `you have no agent "x"; cloudfield agent list shows yours`. `-32004` `persistent homes are not enabled` without member homes. Needs the launch capability; refused with `-32003` while an install or a harness update runs in the home. Package files, logins and settings stay. Not replayed on a transport failure |
| `files.tree` | `{"workspace_id":"...","run_id":"...","path":"src"}` (`run_id` optional; an empty, omitted or `"."` path is the root) | `{"entries":[{"name":"main.go","kind":"file","size":1234},...]}` |
| `files.read` | `{"workspace_id":"...","run_id":"...","path":"README.md"}` (`run_id` optional) | `{"content":"...","truncated":false,"binary":false,"size":1234,"revision":"<sha256>","writable":true}` |
| `files.write` | `{"workspace_id":"...","run_id":"...","path":"README.md","content":"...","revision":"<sha256>"}` (`run_id` optional; an empty `revision` creates a new file) | the same `FileRead` shape as `files.read`, for the saved bytes |
| `files.upload` | `{"workspace_id":"...","run_id":"...","path":"assets/logo.png","content_base64":"...","overwrite":false}` (`overwrite` optional) | empty result |
| `files.download` | `{"workspace_id":"...","run_id":"...","path":"assets/logo.png"}` (`run_id` optional) | `{"content_base64":"...","size":1234}` |
| `files.rename` | `{"workspace_id":"...","run_id":"...","from":"assets","to":"img/assets"}` | empty result |
| `files.remove` | `{"workspace_id":"...","run_id":"...","path":"img/assets"}` | empty result |
| `files.find` | `{"workspace_id":"...","run_id":"..."}` (`run_id` optional) | `{"paths":["README.md","src/main.go",...],"truncated":false}` |
| `files.search` | `{"workspace_id":"...","run_id":"...","query":"TODO","regex":false,"case_sensitive":false}` (`run_id`, `regex` and `case_sensitive` optional) | `{"matches":[{"path":"src/main.go","line":12,"text":"// TODO: retry","match_start":3,"match_end":7},...],"truncated":false}` |
| `files.diff` | `{"run_id":"...","path":"README.md"}` | `{"patch":"...","truncated":false}` |
| `config.roots` | `{}` | `{"roots":[{"harness":"claude","display_name":"Claude Code","path":"~/.claude","runtime_ignores":["projects/","shell-snapshots/","statsig/","todos/","file-history/","history.jsonl","daemon/","transcripts/",...],"credential_names":[".credentials.json",...]}]}` |
| `config.tree` | `{"harness":"claude","path":"."}` (`path` may be omitted, empty, or `"."` for the root) | `{"entries":[{"name":"settings.json","kind":"file","size":1234},...]}` |
| `config.read` | `{"harness":"claude","path":"settings.json"}` | `{"content":"...","truncated":false,"binary":false,"size":1234,"revision":"<sha256>","writable":true}` |
| `config.stat` | `{"harness":"claude","paths":["settings.json","CLAUDE.md"]}` (at most 2,000 paths) | `{"entries":[{"path":"settings.json","size":1234,"revision":"<sha256>"}]}`: one entry per path that exists, with the path as it was sent; an absent path, and one the credential and runtime policy hides, has none. `revision` is empty for a file over 64 MiB, which is not read. `"blocked":true` replaces `size` and `revision` for a path `config.import` would refuse: a directory, a symlink, a hard link, or a path through one |
| `config.write` | `{"harness":"claude","path":"settings.json","content":"...","revision":"<sha256>"}` (`revision` is empty only for a new file) | the same `FileRead` shape as `config.read`, for the saved bytes |
| `config.import` | `{"harness":"claude","files":[{"path":"settings.json","content_base64":"...","mode":420}],"overwrite":false}` (`overwrite` optional) | complete: `{"harness":"claude","files":1,"bytes":12,"excluded":[{"path":"notes.md","reason":"secret","detail":"..."}],"replaced":["settings.json"]}`, `replaced` absent when nothing was replaced; an incomplete write after at least one file is committed adds `"error":"...failed relative path...: ..."` and `"imported_paths":["settings.json"]` |
| `home.tree` | `{"path":".claude"}` (`path` may be omitted, empty, or `"."` for the home itself) | `{"entries":[{"name":".credentials.json","kind":"file","size":412,"locked":true},{"name":"skills","kind":"dir","size":4096,"locked":false}]}` |
| `home.read` | `{"path":".claude/settings.json"}` | the same `FileRead` shape as `config.read` |
| `home.write` | `{"path":".claude/settings.json","content":"...","revision":"<sha256>"}` (`revision` is empty only for a new file) | the same `FileRead` shape, for the saved bytes |
| `home.mkdir` | `{"path":"notes/drafts"}` | empty result |
| `home.rename` | `{"from":"notes/todo.md","to":"notes/done.md"}` | empty result |
| `home.remove` | `{"path":"notes"}` | empty result |
| `home.upload` | `{"path":"notes/logo.png","content_base64":"...","overwrite":false}` | empty result |
| `home.download` | `{"path":"notes/logo.png"}` | `{"content_base64":"...","size":1234}` |
| `terminal.status` | none | `TerminalStatusResult` - whether the member environment is running, its `image`, optional `saved_image`, start time, and active tabs |
| `terminal.stop` | none | empty result; stops the member environment and its tabs |
| `terminal.exec` | `{"command":"claude --version"}` | `{"exit_code":0,"stdout":"...","stderr":"..."}` - runs the command through a login shell in the caller's member environment, starting it if needed; a non-zero exit code is a result, not an error. Any approved member may call it. Answers within 10 minutes: a command still running then is killed and the call answers `-32603`, as it does for output past 1 MiB. See [terminal.md](terminal.md#run-one-command) |
| `terminal.image` | `TerminalImageParams` (`{"run_id":"<run-id>","content":"<base64-original-image-bytes>"}`; `run_id` optional) | `TerminalUploadResult` (`{"path":"/home/<account>/.cloudfield/terminal-images/image-<random>.png"}`) - absolute path in the target container |
| `terminal.file` | `TerminalFileParams` (`{"run_id":"<run-id>","name":"notes.md","content":"<base64-file-bytes>"}`; `run_id` optional) | `TerminalUploadResult` (`{"path":"/home/<account>/.cloudfield/terminal-files/<random>/notes.md"}`) - absolute path in the target container |
| `env.save` | none | `EnvSaveResult` (`{"image":"cloudfield/member-<id>:<unix-seconds>"}`) - commits the running environment terminal and, once its file owners pass the [check](environments.md#saved-image-checks), makes it the member's image. Answers within 11 minutes |
| `env.reset` | none | empty result; stops the environment, forgets and removes the saved and previous images |
| `env.draft` | `{"overwrite":false}` | `{"draft":"#!/bin/sh\n...","written":true}` - runs read-only detection in the caller's environment, starting it if needed, and writes the [recipe](environments.md#recipe) to `~/.cloudfield/environment.sh` unless one exists and `overwrite` is false; `written` says whether it did. Needs the Launch capability. Answers within 11 minutes |
| `assistant.status` | none | `AssistantStatus` - `state` (`setup`, `idle`, `installing`, `starting`, `running`, `failed`), `agent`, each agent's readiness and reason, `error`, the conversation's `queue` (waiting and running entries, then the latest 50 that ended), `asked_again` (each of the conversation's cards asked again for, by id, with when), the open `confirmations` (each with `state` `pending`, `approved` or `running`, the turn's `origin` `{door, client, connector_id}`, and `other_member` and `other_owner`, the owner's name, when the session belongs to another member, `private` when the card saves, forgets or sends a saved preference, so a notification shows only what kind of action it is, and `rule` when the card may become an [approval rule](assistant.md#approval-rules): `{"key":{...},"wording":"Always approve ...","suggested":true}`, `suggested` after three cards of that kind approved by hand in a row), `auto_approve`, `suggest_auto_approve`, `share_view` and `sign_in_recorded`, true once a sign-in for the assistant began for any agent. `installing` means a start is installing the agent in the assistant's container |
| `assistant.start` | `{"agent":"claude"}` (optional) | `AssistantStatus` - starts the caller's assistant, an Enhanced session of their agent in the caller's assistant container, resuming the stored session. `agent` defaults to the stored agent, which is never replaced unasked: when it is not ready the call fails with `<Agent> is not ready: <reason>; sign in again or start with another agent` (`-32004`). With no stored agent it picks the first ready of `claude`, `codex`. Naming a different agent begins a new conversation |
| `assistant.prompt` | `{"text":"...","idempotency_key":"...","view_context":{...},"door":"phone","ask_again":"<card id>"}` (`view_context`, `door` and `ask_again` optional) | `{"entry":AssistantQueueEntry}`; needs the Launch capability. The prompt joins the caller's queue, and a key the conversation already holds returns its entry instead. With nothing running or queued it is sent at once, starting the assistant when needed, and a failure to send is the error; otherwise `entry.state` is `queued` and it runs when the turns before it end. A sixth waiting prompt answers `-32002` `assistant: 5 prompts are already queued; wait or remove one`. `ask_again` names the caller's daily card that expired or can no longer run that the prompt asks again for: the prompt is queued and the card marked in one step, and `assistant.status` then lists it under `asked_again` with the time. Only the caller's own dashboard sends it; from a connector or the Assistant's tool socket it is refused with `-32001`. Another card answers `-32002` (`assistant: card <id> is <state>, so it cannot be asked again: ...`) or `-32000` `assistant: card <id> is no longer kept; ask the Assistant in your own words` when the server does not keep it for the caller, a card of an earlier conversation than the caller's `-32002` `assistant.prompt: card <id> is not asked again: it is from an earlier conversation; ask the Assistant in your own words`, and a card already asked `-32003` `assistant.prompt: card <id> was already asked again at <time>`, with that time in `data.asked_again_at`. A prompt that is not taken, or that is removed or fails before the agent had it, leaves the card unmarked. `door` is `phone` or `desktop` when the Cloudfield app runs in that shell; anything else is `dashboard`, and it only labels the entry. An entry is `{id, state, text, origin: {door, client, connector_id}, error, message_id, created_at}`, `state` one of `queued`, `running`, `done`, `failed`, `interrupted` (a turn a restart lost, never rerun) and `removed`. `view_context` is `{"version":1,"captured_at":"...","route":{"name":"run","run_id":"...","view":"changes"},"open_file":{"kind":"workspace","path":"..."},"recent":[],"attachments":[{"kind":"check","run_id":"...","pr":42,"repository":"owner/name","check":"lint"}]}`. `route` is optional: a prompt whose page the member removed has none. Each attachment names what the message is about: `kind` (`workspace`, `run`, `pr`, `check`, `failure`) and any of `workspace_id`, `run_id`, `pr`, `repository`, `check` (at most 128 bytes, no control or format characters), `failure` and `seq`. Malformed ids, paths and fields are dropped, as is an attachment of unknown kind or naming no id; `recent` is cut to 8 pages and `attachments` to 6; the oldest pages, then `open_file`, then the last attachments go until it fits 4096 bytes, and an unknown `version` is dropped. It reaches the agent as a `cloudfield://view-context` resource. With `share_view` off only `attachments` reach it, since the member picked them for this message. Otherwise its page part, never the attachments, becomes the caller's held view context, with `source` `prompt`; a prompt without `route` leaves the held view alone, as does a retry of a key already accepted |
| `assistant.view` | `{"view_context":{...}}` | empty result; replaces the caller's held view context, which the assistant reads with `cloudfield_view_context` along with its `source` (`prompt` or `navigation`) and `age_seconds`, unless `share_view` is off. An update whose `captured_at` is before the held view's is dropped while that view is under 10 seconds old, so a late update never replaces the view a prompt just carried; after that the last one received wins, whatever the device's clock. One without `route` forgets the held view: the member removed the page from their draft. Kept in memory only |
| `assistant.cancel` | none | empty result; cancels the turn in flight; the next queued prompt then runs |
| `assistant.queue.remove` | `{"entry_id":"..."}` | empty result; removes one of the caller's queued prompts before it runs, or dismisses one that failed or was interrupted. One running or done is `not found`. The assistant's tool socket and connectors cannot call it |
| `assistant.answer` | `{"request_id":"...","option_id":"...","values":{}}` | empty result; answers one of the harness's permission prompts or questions |
| `assistant.confirm` | `{"confirmation_id":"...","approve":true}`, or `{"confirmation_id":"...","approve":true,"always":true}` | `{}`; decides a pending card. Its tool call gets the answer while it waits; otherwise the server runs an approved call itself. A card expires after 10 minutes, or 24 hours from a connector turn. A decided or expired card, or one a new conversation withdrew, is `not found`. `always` also saves the rule the card offers, built by the server from the card it stored, and returns it as `{"rule":AssistantRule}`; a card that offers none answers `-32002`. The assistant's own calls and connectors cannot use `always` (`-32001`) |
| `assistant.rules` | none | `{"rules":[AssistantRule]}` - the caller's [approval rules](assistant.md#approval-rules), oldest first: `{"id":"rule-...","method":"run.launch","wording":"Always approve ...","summary":"<the card it came from>","created_at":"...","last_used_at":"...","uses":3,"inactive":"<reason>"}`; `inactive` is set when the rule's workspace is gone. Refused to connectors and to the assistant's own calls (`-32001`), except that with `assistant-actions` on the tool socket serves the assistant each rule's `id` and `wording` |
| `assistant.rules.revoke` | `{"id":"rule-..."}` | empty result; deletes the caller's rule, which applies to the next card. `-32000` when the caller has no such rule. Refused to connectors and to the assistant's own calls, except from a card you approve while `assistant-actions` is on |
| `assistant.reset` | none, or `{"unreadable_only":true}` | `AssistantStatus` - stops the session, discards the conversation and deletes the agent's state in the assistant's home. With `unreadable_only` it does so only while the conversation cannot be read; otherwise it changes nothing and the status carries `"kept":true` |
| `assistant.settings` | `{"auto_approve":true,"share_view":false}`, `{"suggestion":"later"}`, `{"suggestion":"never"}`, `{"model":"sonnet","model_agent":"claude"}` or `{"use_assistant":false}` (each optional; omitted reads) | `AssistantSettings` (`{"auto_approve":true,"suggest_auto_approve":false,"suggestion_off":false,"share_view":false,"approval_chosen":true,"model":"sonnet","model_agent":"claude","use_assistant":true}`) - the caller's own assistant settings. `approval_chosen` is set once the caller set `auto_approve` or answered the suggestion, and the dashboard then stops asking how the assistant should act. With `auto_approve` on, the assistant's confirmed tools run without a card, except on another member's session. `suggestion` answers the [suggestion](assistant.md#auto-approval) to turn it on; `suggestion_off` means it will not show again. `share_view` (default on) lets prompts and `assistant.view` carry the caller's view context; off forgets the one held. `model` is the model the assistant uses while its agent is `model_agent` ([Model](assistant.md#model)); it must be one `agent.models` lists for that agent, else the call fails with invalid params (`assistant: unknown model: claude does not offer "gpt-9"; it offers opus, sonnet`), and `""` clears both without that check, which leaves the agent's default. `use_assistant` false turns the caller's assistant off ([Turn it off](assistant.md#turn-it-off)): the call destroys its sandbox, its ready sandbox and an agent install's, stops its adapter and withdraws its pending cards, keeping its home, and runs to the end even if the request goes away; and `assistant.start` and `assistant.prompt` then fail with invalid state (`the assistant is off: turn on Settings → Assistant → Use the Assistant to use it`); true starts nothing. `assistant.status` carries the same `use_assistant`. The assistant's tool socket does not serve this method |
| `assistant.account` | `{"agent":"claude"}` | `AssistantAccount` (`{"agent":"claude","state":"other","environment":"account <uuid>, organization <uuid>","email":"..."}`) - compares the account recorded for the assistant's sign-in with the caller's environment login. `state` is `unrecorded` (no start has recorded it yet), `same`, `other`, `expired` (the environment's Claude token is past its expiry) or `error` with `error`. It reads the login read-only and never refreshes it; see [Same account as your sessions](assistant.md#same-account-as-your-sessions). The assistant's tool socket does not serve this method |
| `assistant.history` | `{"before_seq":0,"limit":1000}` | like `run.acp.history`. A `notice` item may carry an `action` record, below |
| `assistant.item` | `{"seq":12}` | like `run.acp.item` |
| `workspace.origin` | `WorkspaceOriginParams` (`{"workspace_id":"...","origin":"https://github.com/acme/app.git"}`; `origin` empty clears it) | `WorkspaceOriginResult` - the workspace with its new `origin`, the upstream every new session checkout's `origin` remote points at |
| `workspace.environment.get` | `WorkspaceEnvironmentGetParams` (`{"workspace_id":"..."}`) | Any member. `WorkspaceEnvironmentResult` (`{"workspace_id":"...","setup_script":"npm ci\n","variables":[{"name":"API_URL","value":"https://api.example.test"},{"name":"NPM_TOKEN","secret":true}]}`), variables sorted by name; a secret never carries `value`. A variable whose name Cloudfield sets inside sessions carries `note`: `"Cloudfield sets this name itself; it is not passed into sessions"` |
| `workspace.environment.set` | `WorkspaceEnvironmentSetParams` (`{"workspace_id":"...","setup_script":"npm ci\n","set":[{"name":"NPM_TOKEN","value":"...","secret":true}],"unset":["OLD_NAME"]}`; every field but `workspace_id` optional). The workspace's owner or a super admin only. `set` adds or replaces, `unset` removes, a present `setup_script` replaces the script and `""` clears it; whatever is not named is kept. The script and each value are limited to 64 KiB. A `set` entry under such a name is refused with `-32602` and `<NAME>: ` before the note; `unset` removes one | `WorkspaceEnvironmentResult` after the change, with `warning` when the change is saved and its timeline note was not recorded. A `run.launch` or `template.launch` the setup script fails answers with error data `{"setup_output":"..."}`: the end of what the script printed, secret values masked |
| `workspace.mirror.status` | `WorkspaceMirrorParams` (`{"workspace_id":"..."}`) | Read-only for admitted members. `WorkspaceMirrorResult` reports whether mirroring is enabled, source, branch, status, observed and accepted commits, check times, public key, and safe warning/error fields; no private key or server path |
| `workspace.mirror.configure` | `WorkspaceMirrorConfigureParams` (`{"workspace_id":"...","source_url":"https://github.com/acme/app.git","branch":"main","auth":"public"\|"deploy-key"\|"github","known_hosts":"...","github_account_id":42}`; last two fields optional and mode-specific) | `WorkspaceMirrorResult`; deploy-key configuration includes only the public key and safe installation warning; GitHub mode binds the authenticated admin and verified numeric account |
| `workspace.mirror.refresh` | `WorkspaceMirrorParams` (`{"workspace_id":"..."}`) | `WorkspaceMirrorResult` after fetching the configured source branch |
| `workspace.mirror.adopt` | `WorkspaceMirrorAdoptParams` (`{"workspace_id":"...","generation":7,"expected_commit":"<full-reviewed-sha>"}`; all fields required) | `WorkspaceMirrorResult` after explicitly accepting exactly the reviewed retained candidate |
| `workspace.mirror.disable` | `WorkspaceMirrorParams` (`{"workspace_id":"..."}`) | `WorkspaceMirrorResult` with `enabled:false`; the workspace becomes local-only |
| `workspace.mirror.warm` | `WorkspaceMirrorParams` (`{"workspace_id":"..."}`) | `{}`. For any member who may launch in the workspace. Fetches the configured source branch unless a fetch succeeded in the last 5 seconds or a launch in progress took the last fetch as its base, and does nothing in a workspace without a mirror, so a launch in the next seconds starts without fetching. The fetch goes on when the caller disconnects and gives up after 10 seconds ([failure-handling.md](failure-handling.md#launch-and-mirror-failures)) |
| `github.connect` | none | `GitHubConnectResult` (`{"login":"...","signing_key":"ssh-ed25519 ...","fingerprint":"SHA256:..."}`) - finishes the GitHub connection for the calling member |
| `github.probe` | none | `GitHubProbeResult` (`{"status":"ok","version":"2.100.0","minimum":"2.81.0","detail":"gh version 2.100.0 (2026-09-03)\nhttps://github.com/cli/cli/releases/tag/v2.100.0","image":"ghcr.io/cloudfield-ai/cloudfield-standard:<tag>"}`) - the gh in the calling member's environment terminal |
| `github.oauth.start` | `{}` | `GitHubOAuthResult`; collaborators and admins, starts or returns the calling member's active authorization attempt |
| `github.oauth.status` | `{"session_id":"..."}` (optional) | `GitHubOAuthResult`; collaborators and admins, inspects only the caller's connection or attempt |
| `github.oauth.cancel` | `{"session_id":"..."}` (required) | `GitHubOAuthResult`; collaborators and admins, cancels only that member's exact current attempt |
| `github.repositories.list` | `{"page":1}` (optional) | `GitHubRepositoryListResult`; admin-only, repositories readable by the calling member's native GitHub account |

Mirror adoption pins both the configuration `generation` and the candidate's
full `observed_commit` as `expected_commit` (SHA-1 or SHA-256, not a revision
expression or abbreviated hash). Generation-only clients must migrate: missing
or malformed `expected_commit` returns invalid params (`-32602`). If a refresh
changes the candidate, even within the same generation, adoption returns conflict
(`-32003`) without moving the accepted/base refs or discarding the current candidate.
Keep the workspace, read fresh status, and explicitly review that candidate before
submitting its generation and commit again. Never fetch a new SHA automatically
while submitting or replay a failed adoption with a substituted SHA.

### Team memory methods

These read and curate a workspace's [team memory](memory.md). Every one
takes `workspace_id`. Reads need view; `memory.add`, `memory.pin`,
`memory.unpin` and `memory.rm` need push (the collaborator or admin role),
re-checked on every call. A `MemoryItem` is
`{"id":"note-...","workspace_id":"...","kind":"gotcha","scope":"workspace"|"member","source":"agent"|"member"|"report"|"answer","source_ref":"...","title":"...","body":"...","files":["..."],"author_id":"...","author_name":"...","run_id":"...","harness":"codex","commit":"...","pr_number":312,"pr_state":"merged","pr_url":"...","superseded_by":"...","invalid_at":"...","pinned_by":"...","pinned_by_name":"...","pinned_at":"...","created_at":"...","updated_at":"..."}`,
empty fields omitted.

| Method | Params | Result |
| --- | --- | --- |
| `memory.search` | `{"workspace_id":"...","words":"lease reattach","kind":"gotcha","source":"agent"\|"member"\|"report"\|"answer","file":"web/bun.lock","all":false,"replaced":false,"pinned":false,"limit":10}` (all but `workspace_id` optional; without `words` the newest come first; `source` keeps notes from that source; `all` includes replaced notes and `replaced` keeps only them; `pinned` keeps pinned notes; `limit` is 1 to 100, default 10) | `{"items":[MemoryItem]}`, best first |
| `memory.show` | `{"workspace_id":"...","id":"note-..."}` | `{"item":MemoryItem,"chain":[MemoryItem]}`; `chain` holds the notes it replaced and was replaced by, in replacement order ([memory.md](memory.md#what-a-note-holds)) |
| `memory.brief` | `{"workspace_id":"...","member_id":"..."}` (`member_id` optional, default the caller) | `{"text":"<team-memory workspace=..."}`: the brief a new session of that member gets now, `""` when there is nothing to brief |
| `memory.add` | `{"workspace_id":"...","kind":"decision"\|"convention"\|"gotcha"\|"preference","text":"...","files":["..."],"supersedes":"note-...","scope":"workspace"\|"member","pin":false}` (only `workspace_id`, `kind` and `text` required) | `{"item":MemoryItem,"duplicate":false,"similar":[MemoryItem],"warnings":["..."]}`; with `duplicate` the item is the live note that already holds the text; up to 3 `similar` live notes; `warnings`, omitted when empty, names what failed after the note was stored |
| `memory.pin` | `{"workspace_id":"...","id":"note-...","scope":"workspace"\|"member"}` (`scope` optional, default the note's own) | `{"item":MemoryItem,"warnings":["..."]}`; `warnings`, omitted when empty, names what failed after the change was stored |
| `memory.unpin` | `{"workspace_id":"...","id":"note-..."}` | `{"item":MemoryItem,"warnings":["..."]}`; `warnings`, omitted when empty, names what failed after the change was stored |
| `memory.rm` | `{"workspace_id":"...","id":"note-..."}` or `{"workspace_id":"...","run_id":"run-..."}` | `{"ids":["note-..."],"warnings":["..."]}`, the notes deleted, sorted; `warnings`, omitted when empty, names what failed after they were deleted |

For chronological pages, send `memory.search` with `"cursor":""` and no
`words` or `file`. Pass each `next_cursor` back as `cursor` with the same
filters until it is `""`. Each call checks access again and reads notes
older than the last one on the previous page, breaking ties by ID. It does
not hold a snapshot across requests. Without `cursor`, or on an older server,
`next_cursor` is absent.

The member's `memory.brief` also returns `context` with `pins` (each
`id`, `scope` and `title`). Only pins that fit in `text` appear. Empty
arrays are omitted. Recent tasks are available on request inside the
session with `cloudfield-internal memory brief`, not in the launch preview.

A refusal for the role, a secret or a brief tag is `-32001`; a pin past
its budget and pinning or replacing a replaced note are `-32003`; a bad
kind, source, scope, size or limit is `-32602`; an unknown note is `-32000`. The exact
messages are in [memory.md](memory.md#limits). Each write
publishes a `memory.change` event,
`{"action":"add"|"rewrite"|"supersede"|"pin"|"unpin"|"rm","note_id":"...","actor_id":"..."}`,
which `/ws/events` streams with `"types":["memory.change"]`. A captured
outcome note publishes `add`, or `rewrite` when a later report rewrites
it ([memory.md](memory.md#what-is-captured-automatically)).

### Preference methods

These read and change the caller's own [preferences](assistant.md#preferences).
A connector is refused all of them (`-32001`). A `Preference` is
`{"id":"pref-...","workspace_id":"...","text":"...","enabled":true,"source":"settings"|"assistant","source_ref":"...","created_at":"...","updated_at":"...","last_used_at":"..."}`.

| Method | Params | Result |
| --- | --- | --- |
| `preference.list` | `{"workspace_id":"...","query":"...","include_disabled":false}` (each optional) | `{"preferences":[Preference],"enabled":true}` |
| `preference.add` | `{"text":"...","workspace_id":"...","expected_member_id":"mem-..."}` (only `text` required) | `{"preference":Preference}` |
| `preference.update` | `{"id":"pref-...","text":"...","workspace_id":"...","clear_workspace":false,"enabled":true,"expected_member_id":"mem-...","expected_updated_at":"..."}` (only `id` required) | `{"preference":Preference,"previous":Preference}` |
| `preference.delete` | `{"id":"pref-...","expected_member_id":"mem-...","expected_updated_at":"..."}` (only `id` required) | `{"deleted":Preference}` |

A write whose `expected_member_id` is not the caller fails with `-32001`
`signed in as a different member`. An update or delete whose
`expected_updated_at` is not the preference's `updated_at` fails with
`-32003` `preference <id> changed since you saw it, ...`. Adding text the
caller already keeps for the same `workspace_id`, or for none, fails with
`-32003` `already remembered as preference <id>`. None of these writes
anything.

### Export and import methods

`member.export` builds the caller's [portable export](privacy.md#portable-export)
in memory and returns it; `member.import` adds a file's preferences and
notes as the caller's own. Any member may call them for their own data; a
connector is refused (`-32001`). `agent_files` and `agent_memory` read or
write [agent files](privacy.md#portable-export) in the caller's own home
and need the right to launch sessions (`-32001` without it). The `recipe`
section, the caller's `~/.cloudfield/environment.sh`, needs the same right; a
caller without it gets no `recipe` in `sections`, and one who named it in
`only` gets it in `left_out` with the reason. The result's `recipe` is
absent when the file holds none. An export with no `only` holds the
recipe only when it sends `"recipe":true`, saying the client shows it;
`only` can name it either way. On an import that sends `"recipe":true`,
saying the client shows recipes, the recipe is the item
`recipe`, with `path`, `size` and `sha256` as a file item's; the write
writes it only when `recipe_sha256` names that `sha256`, so a client that
never showed the recipe cannot install one. Without `"recipe":true` the
recipe is listed in `left_alone`, unread whatever it holds, and has no
item. A recipe is read without
creating a home that does not exist yet. A file or
recipe item's `replaces_sha256` is the content an `overwrite` replaces,
part of the plan.
Every call the server dispatches to the
method is audited; for an import whose `content_base64` decodes, the
target is the file's SHA-256, also when the import refused it. A call
refused before dispatch is not audited: the version gate (`-32005`), a
member still pending, never admitted, or the gateway's busy 503 below.

`member.signins.export` builds the caller's [sign-ins file](privacy.md#sign-ins),
encrypted with `passphrase`, of at least 15 characters (`-32602` with
fewer). It needs the right to launch sessions and refuses a connector, an
app relaying for the member and the assistant (`-32001`). Before it returns
a file it notifies the member on their devices and in Slack. When the
devices cannot be looked up it returns an error and no file; when Slack
refuses, it returns the file with Slack's error in `slack_error`. A dry
run returns `inventory`, a digest of what it lists; an export whose
sign-ins no longer match the `inventory` it sends is refused (`-32003`).
While
the server encrypts another sign-ins file, the call waits for it. It
writes its security entry in the audit history before it returns the file,
with the file's SHA-256 as the target and, from the CLI, the client's
release tag as `client` when it gives one of at most 40 bytes, and returns no file when that write fails. `passphrase` is never recorded.

`member.signins.import` adds each Claude Code sign-in of such a file as one
of the caller's added logins, the file's default one named `imported`,
and writes nothing in the home ([Import sign-ins](privacy.md#import-sign-ins)),
under the same rights and refusals as the export. A file over 1 MiB, not at
scrypt work factor 18, that the passphrase does not open, or that names
anything outside the sign-ins file's lists, or holds more than 64 sign-ins, fails with `-32602` and adds
nothing. A dry run returns each sign-in's `outcome`, `add` or `skip` with
a `reason`, `sign_in_again`, the agents whose sign-ins are left out to be
signed in again here (Codex and GitHub are always `skip`; a Linear key is
`add`, to be saved as the caller's Linear key, or `skip` when the caller
has one, which is kept; a Claude Code
sign-in under a name or of an
account an earlier one in the file takes, or whose account has a field over
256 bytes or with a control character, is `skip` too), and the `plan`, a digest of the file's SHA-256 and
each outcome; a write sends that `plan` and is refused (`-32003`) when any
of it changed. As the write starts, before anything is added, it notifies
the member as the export does and writes its security entry with the
file's SHA-256 as the target; both mark the import starting. When the
device lookup or that entry fails nothing is added, and when Slack refuses
the notice the write goes on and returns `slack_error`. It then checks
again, under the lock a role change and a removal take, that the member
may launch sessions, and adds nothing when not: a member made a viewer
gets `-32001`, audited after the security entry, and a member removed or
merged into another gets `-32000`. A login that then fails has `outcome`
`failed` and the error as `reason`, as does a Linear key that fails to
save; a Linear key the caller saved before the write's plan check changes
the plan, so the write is refused (`-32003`), and one saved after it
is kept and the file's is `skip`. A dry run and a refused call are audited
with the same target, not as security entries. The call waits while the
server encrypts or opens another sign-ins file.

| Method | Params | Result |
| --- | --- | --- |
| `member.export` | `{"only":["preferences","notes","recipe"],"agent_files":true,"agent_memory":false,"recipe":true,"dry_run":false}` (each optional; no `only` means every section, the recipe only with `recipe`) | `{"content_base64":"...","size":1233,"sha256":"...","sections":["preferences","notes","recipe","files"],"preferences":2,"notes":1,"note_workspaces":1,"scan":{"scanner":"gitleaks","version":"8.30.1"},"files":[{"label":"claude:CLAUDE.md","size":22}],"recipe":{"label":"~/.cloudfield/environment.sh","size":1204},"left_out":[{"item":"...","reason":"..."}],"never_included":["..."]}`; with `dry_run` no `content_base64` or `sha256` |
| `member.signins.export` | `{"passphrase":"...","inventory":"...","dry_run":false}` (`passphrase` and the dry run's `inventory` required without `dry_run`) | `{"content_base64":"...","size":1640,"sha256":"...","inventory":"...","sign_ins":[{"agent":"claude","login":"default","kind":"subscription","account":"max, ada@example.com","moves":true,"dropped":2}],"left_out":[{"item":"copilot","reason":"..."}],"never_included":["..."],"slack_error":"..."}` (`slack_error` only when Slack refused the notice); with `dry_run` no `content_base64`, `size` or `sha256` |
| `member.signins.import` | `{"content_base64":"...","passphrase":"...","dry_run":true}` (`content_base64` and `passphrase` required); a write sets no `dry_run` and sends the preview's `"plan"` | `{"sha256":"...","plan":"...","exported_at":"2026-12-03T10:00:00Z","format":1,"sign_ins":[{"agent":"claude","login":"work","kind":"subscription","account":"team, ada@example.com","moves":true,"outcome":"add"},{"agent":"codex","login":"default","kind":"API key","outcome":"skip","reason":"sign in again here: run cloudfield agent login codex --with-api-key"}],"sign_in_again":["codex"],"slack_error":"..."}` (`sign_in_again` only when not empty, `slack_error` only when Slack refused the notice of a write) |
| `member.import` | `{"content_base64":"...","only":["notes"],"workspaces":{"api":"backend"},"leave_out":["scratch"],"agent_files":true,"overwrite":true,"recipe":true,"dry_run":true}` (`content_base64` required; a `workspaces` value is a name or an id; `leave_out` is a set of workspace names exactly as the file has them, in any order, whose items are left out whatever they would match); a write sets no `dry_run` and sends the preview's `"plan"`, the same `leave_out` names and, when the preview showed a recipe it would write, that item's `sha256` as `"recipe_sha256"`; a write without a matching `recipe_sha256` leaves the recipe out | `{"sha256":"...","plan":"...","exported_at":"2026-12-03T10:00:00Z","version":1,"items":[{"item":"note 1","text":"...","workspace":"backend","workspace_id":"ws-...","kind":"convention","scope":"member","files":["web/package.json"],"pinned_for_me":true,"outcome":"add"},{"item":"note 2","text":"...","workspace":"scratch","kind":"gotcha","scope":"workspace","outcome":"leave","reason":"you chose to leave out workspace \"scratch\""},{"item":"file 1","path":".claude/CLAUDE.md","size":22,"sha256":"...","replaces_sha256":"...","outcome":"add"}],"left_alone":["settings"]}`; a section whose name the secret scanner flags is not in `left_alone` but counted in `left_alone_flagged`, omitted when zero; `outcome` is `add`, `skip` or `leave` with a `reason`; after a write an added preference or note carries its new `id`; an item the secret scanner flags holds only `item`, `outcome` and `reason`; with `dry_run` nothing is written |

An unknown section, or a file over 4 MiB, fails with `-32602`; on export
the message names the largest section to leave out with `--only`. Import
also fails with `-32602`, writing nothing, for a file that is not format
`cloudfield-export` version 1, is not valid UTF-8, holds more items than
an export can, escapes half of a UTF-16 surrogate pair, or holds, in a
section it reads, a key that section does not have, a key twice, or a key
not in lowercase as `cfd export` writes it, or a file entry off the
allow list, repeated, or not matching its `sha256`; its message never
quotes the file. Every top-level key must be unique: a file that repeats
one, read or not, is refused whole. The size, UTF-8 and surrogate checks
also cover the whole file; the item count and key checks inside a
section cover only the sections it reads. A
`leave_out` entry that is empty,
repeated, also a key of `workspaces`, or not the workspace of any item in
the sections imported fails with `-32602`, naming the entry by position.
The plan covers the `leave_out` list, so a write sending another list
fails with `-32003`. A write without a `plan` fails with
`-32602`, and one whose `plan` differs from what the server would now do
fails with `-32003`, writing nothing; past that check each item is written
on its own and reported with its outcome. The gateway admits a
`member.import` body of up to 6.3 MiB, room for a 4 MiB file in base64,
and counts it against the two import slots `config.import` uses, with the
same body and response time limits (see the HTTP proxy limits below).
It admits a `member.signins.import` body of up to 2.3 MiB, room for a
1 MiB sign-ins file in base64 with its passphrase and plan, and counts it
against the same two import slots and limits. `cfd gui` never
resends `member.signins.export` or `member.signins.import` after a lost
connection: a resent import would answer that the plan changed after
adding the logins, and a resent export would make a second file, audit
entry and notice.

`run.saved_branches` takes `{"run_id":"..."}` and an optional `repo` for
an extra repository. The session owner gets `branches`, each with `branch`
and `commit`. `run.restore_branch` takes the same session and repository,
the exact `branch` and `commit` pair, and `name` for a new workspace branch.
It requires the owner's steering and push access. It returns the new
`branch` and `commit`, never overwrites a branch or pushes upstream.
If the connection drops before the reply, check `workspace.branches` for
that name before retrying. The gateway does not replay the restore.

### Session branch and pull request methods

These run native `git` and `gh` in a live session's sandbox, as the session's
account, like the other `run.git.*` and `run.pr.*` methods. `run.git.log`
needs view; `run.pr.merge` needs push and steering, re-checked before every
command. A session whose sandbox is gone fails with `-32002`
(`scheduler: the session has no live environment: the session is completed and its
sandbox is gone`). A failed `git`
or `gh` command is not an RPC error: the result carries `error` and the
command's `output` (`exit_code`, `stdout`, `stderr`, `truncated`) verbatim.

| Method | Params | Result |
| --- | --- | --- |
| `run.git.log` | `{"run_id":"...","limit":50}` (`limit` optional, 1 to 200, default 50) | `{"branch":"cloudfield/run-...","base_ref":"origin/main","base":"<sha>","head":"<sha>","merge_base":"<sha>","ahead":2,"behind":3,"commits":[Commit],"upstream":[Commit],"conflicts":[{"path":"go.mod"}],"conflicts_error":"...","truncated":false,"output":{...},"error":"..."}` |
| `run.pr.merge` | `{"run_id":"...","method":"squash"\|"merge"\|"rebase","expected_head":"<sha>","repository":"owner/name","number":128,"expected_login":"octocat","expected_base":"main"}` (`repository` and `number` optional, together; `expected_login` and `expected_base` optional) | `{"identity":"octocat","pull_request":RunPullRequest,"merged":true,"account_member_id":"...","output":{...},"error":"..."}` |

`run.git.log` compares the checkout's `HEAD` with its upstream base: the
checkout's `origin/<base branch>` (`base_ref`), or the commit the session forked
from when that ref is missing (`base_ref` empty). The server does not fetch;
`behind` counts what the checkout last fetched. `commits` is
`merge_base..head` and `upstream` is `merge_base..base`, newest first, each
at most `limit`; `truncated` is set when `ahead` or `behind` exceeds it. A
`Commit` is
`{"sha":"...","short":"1a2b3c4","subject":"...","author":"...","authored_at":"2026-10-20T01:02:03+00:00","parents":["..."]}`.
`conflicts` lists the paths `git merge-tree --write-tree --name-only` of
`head` and `base` reports as conflicting, empty when they merge cleanly;
an `upstream` commit that touches one of them lists those in `paths`;
the index and worktree are untouched. When the prediction fails, for
example with Git older than 2.38 in the session's image or an upstream with no
common history, `conflicts_error` carries Git's error, `conflicts` is empty
and means unknown, and the rest of the answer stands.

`run.pr.merge` runs `gh pr merge <number> --repo github.com/<repository>
--<method> --match-head-commit <expected_head>`, so GitHub refuses the
merge when the pull request's head is no longer the `head_oid` the member
reviewed. The host is explicit, as in every other read, so a `GH_HOST` in
the session's environment cannot send the merge elsewhere. With `expected_base`
it first reads the pull request and refuses, without merging, when it now
targets another base branch: a retarget leaves the head unchanged.
Without `repository` and `number` it merges the pull request recorded for the
session (`run.get` `pull_requests`) that was opened last, and fails with
`-32602` when there is none.
It first reads the GitHub login `gh` uses (`identity`) and, like
`run.pr.create`, refuses when it differs from `expected_login`.
Afterwards the server reads the pull request from GitHub, also when the
merge failed, and records its state and `merged_at`.
`merged` is true only when GitHub reports it merged: a merge queue or
auto-merge that accepted it leaves it `open`. GitHub's refusal, such as a
failing required check, is in `error` and `output.stderr` as `gh` printed
it.

`run.pr.feedback` also returns GitHub's own verdict on the merge, read from
`repos/<repository>/pulls/<number>`: `mergeable` is `MERGEABLE`,
`CONFLICTING` or `UNKNOWN` (GitHub has not computed it yet), and
`merge_state_status` is its `mergeable_state` upper-cased, such as `CLEAN`,
`BEHIND`, `DIRTY`, `BLOCKED`, `UNSTABLE` or `UNKNOWN`. Both are absent when
no pull request was found or that read failed, and `UNKNOWN` when the pull
request's head moved between that read and the one the checks used.

### Personal GitHub connection and administrator import

On either gateway, collaborators and admins can authorize the GitHub CLI
(`gh`) in their own Environment. Signing in to Cloudfield with GitHub does
not authorize `gh`. For first access, approve the device code on GitHub.
No local clone or loopback OAuth callback is needed. The signed-in member
owns the attempt; the browser cannot select a different member. Viewers
cannot start, inspect or cancel attempts. Listing repositories for import,
creating workspaces and changing mirrors still require admin access.

Check `server.info.features` for `github-personal-oauth` before offering
this flow to collaborators. Older servers may support it only for admins.
Servers with scoped sessions omit it and refuse device authorization because
their Environment hides the personal GitHub login and SSH keys.

Through `cloudfield gui`, include `gateway_link` in all three `github.oauth.*`
calls. Use the `link_key` from `link.status` when setup opened. If the link
changes, the gateway refuses the request. Reopen setup on the intended server.

`GitHubOAuthResult` has required `state` and optional `session_id`, `user_code`,
`verification_url`, `expires_at` (timestamp), `login`, `connection` and `error`.
`connection`, when present, is the existing `GitHubConnectResult` with `login`,
`signing_key` and `fingerprint`. No token or secret device code is returned.

| State | Meaning |
| --- | --- |
| `disconnected` | No usable current native connection was found; status does not start an Environment to discover one |
| `starting` | Preparing the Environment and native authorization |
| `pending` | Waiting for approval; show the one-time `user_code` and `https://github.com/login/device` |
| `finishing` | Completing native credential/signing setup after approval |
| `connected` | Native connection available; a successful start has also completed signing setup |
| `expired` | The bounded authorization attempt expired; explicitly start again |
| `failed` | Authorization, inspection or setup failed; display `error` |
| `cancelled` | The attempt was stopped; explicitly start again if desired |

Start ensures the member's Environment exists and runs native `gh` without a
visible terminal. Only one active attempt exists per member; repeated starts
return it. `starting` can last over an hour while a new server builds the
Environment's image. Approval then has 15 minutes, and `expires_at` is absent
until the Environment runs. Cancel, expiry, Environment stop
and scheduler shutdown stop the authorization process. Cancel is not logout.
An explicit stale or another member's `session_id` is rejected, not applied to
the latest attempt. Omit `session_id` on a fresh visit to inspect the current
connection/attempt. Status never initiates login, writes Git config, registers
keys or starts an Environment; completed success is rechecked against native
login rather than trusted forever. Poll only active states and do not replay
start/cancel after a lost response: inspect status first.

Missing signing permission or a known failed setup remains non-connected.
Status does not retry setup; an explicit start retries completion or requests
authorization again.

Repository listing returns
`{account:{id:number,login:string},repositories:[{id:number,full_name:string,name:string,private:boolean,default_branch:string,clone_url:string,can_push:boolean}],next_page?:number}`.
Omitted or zero `page` means 1; negative pages are invalid. Pages contain at most
100 repositories, including readable collaborator and organization repositories,
not just owned repositories. Request `next_page` while present. `can_push:false`
does not prevent importing a private source. An empty list is not an
authentication failure; a repository without a default branch needs an initial
commit before import.

`workspace.import` remains the creation API:
`{name,environment,source_url,base_branch,origin,auth,known_hosts?,github_account_id?}`.
`auth` is `public`, `deploy-key` or `github`. For GitHub, use credential-free
`https://github.com/owner/repo.git`; `base_branch` may be empty to use the
verified default branch. Send the selected list's numeric `account.id` as
`github_account_id` (optional on the wire; zero means unspecified). A supplied
positive ID must match the verified account; it is not a login name or credential
owner. The server re-reads repository access/identity, derives the member/account
binding, ensures the Environment and completes native GitHub setup before
creation. It requires read access, not repository-admin or push permission.
`origin` is explicitly chosen or empty: the source never implicitly becomes a
publish destination. `known_hosts` belongs to SSH deploy-key configuration, not
GitHub mode; `github_account_id` is rejected for other authentication modes.

The result is `{workspace,created,mirror,error?}`. Once created, downstream
configuration/fetch failures return `created:true` and the workspace ID; keep it
and repair/refresh its source, never repeat creation. Fetch observes a candidate;
only `workspace.mirror.adopt` with the reviewed `generation` and full
`observed_commit` supplied as `expected_commit` accepts it.
A lost import response is uncertain: inspect Workspaces before retrying.
GitHub mirror status exposes non-secret `github_member_id` and `github_user_id`
alongside `auth`, source, branch, generation and observed/accepted revisions.
Refresh resolves the bound member's credential and verifies the numeric account
again; revoked/missing/changed credentials fail without discarding the accepted
base. Explicit `workspace.mirror.configure` with `auth:"github"` deliberately
rebinds to the current admin's verified account (and can check
`github_account_id`); it cannot select another member's credential.


### Files and member configuration

`files.tree` and `files.read` address a workspace's base branch when
`run_id` is omitted, or a live session checkout when it is present. A session
checkout's tree lists tracked, untracked and ignored files, but not a folder
that is ignored as a whole, such as `node_modules/`. Complete
valid UTF-8 text without NUL bytes is returned with an exact SHA-256
`revision` and may be writable. Binary content is read-only with an empty
revision. File reads, diffs, and editor writes carry complete content up to 64
MiB. Binary or oversized content is read-only; an oversized response sets
`truncated:true` and omits its `revision`. The `truncated` field remains in
the wire shape for compatibility.
`files.diff` shows only the requested file, even when it replaced a folder.

`files.write` without `run_id` requires **Push** and creates a one-file commit
on the workspace base branch; it does not push upstream, and it is refused
(`denied`) when a source mirror owns that base. With `run_id`, it
requires **Steer** and changes that session's uncommitted checkout. Existing file
modes are preserved and new files use `0644`. Session-checkout saves recheck the
revision immediately before atomic rename under Cloudfield's root lock. Base
commits compare-and-swap the branch head. Cloudfield's locks do not serialize
arbitrary live-agent filesystem writers. `content` is text without NUL bytes.

`files.upload` writes one file of any bytes, up to the same 64 MiB, to a
session's checkout, the dashboard's **Upload files…**. It requires `run_id` and
**Steer**, like a session-checkout `files.write`. Without `overwrite`, a path
the checkout already has answers `-32003` `files.upload: file already exists.
Choose another name or set overwrite to true to replace it.` With
`overwrite:true` the replacement keeps the file’s mode. A change during
replacement answers `-32003` `files.upload: file changed during upload.
Check the file and try again.` A file over 64 MiB is not replaced
(`-32602`).

`files.download` returns one file's bytes as base64, with the
same **View** access and addressing as `files.read`: a session checkout with
`run_id`, the workspace base branch without it. Both methods return `-32000`
for a missing file in a session checkout. Other read failures in an existing
checkout can return `-32004` `file could not be read. Try again; if it
keeps failing, check the session is running.` A file over 64 MiB answers `-32602`
`files.download: <path> is <size> bytes, over the 64 MiB limit.` followed by
`For a live session, use cloudfield ssh <session-id> cat <path>.` or
`Read the file from the base branch in your Git clone.`
For a VM session whose VM is not running, such as one asleep, it reads the
last snapshot the server recorded, as `files.read` does, and wakes nothing:
a text file there has had the line-ending and `working-tree-encoding` rules
of `.gitattributes` applied, so it can differ from the file in the checkout;
a binary file is exact.

`files.rename` and `files.remove` change a session's checkout only: they
require `run_id` and **Steer**, like a session-checkout `files.write`, and hold
a sleeping VM session awake the same way. `files.rename` moves a file, a
symlink (the link itself) or a folder with everything in it, and makes missing
parents of `to`. It never replaces: an existing `to` answers `-32003`
`files.rename: the destination already exists`, and moving a folder into
itself or a name the filesystem refuses as too long is `-32602`. `files.remove` deletes a file, a symlink (not its target)
or a folder with everything in it. A missing `from` or `path` answers `-32000`
`<method>: the file or folder does not exist`. A checkout that is gone
answers `-32004` `<method>: this session's checkout was removed; pull the
branch to edit its files`, and any other failure `-32004` with the error
itself. Neither follows a symlink in a path, and no path may name `.git`. A
session whose VM runs a guest older than the server answers `-32004` with the
reason and the remedy: close the session and relaunch it.

`files.find` and `files.search` take the same **View** access and addressing
as `files.tree`, for a quick open and a find in files. `files.find` returns
the slash-separated path of every file the tree shows, sorted: for a session
checkout its tracked, untracked and ignored files, without a folder ignored as
a whole, a symlink, a file reached through a symlinked folder or a deleted
file; for the base branch every file of the branch. A path over 4,096 bytes is
left out. Past 50,000 paths or 8 MiB of them it returns the first that fit and
`truncated:true`.

`files.search` reads the files `files.find` returns: a session checkout as it
is on disk, untracked and modified files included, and the base branch as
committed. It returns each matching line with its path, its 1-based `line`, and
`text`: the line without its line ending, cut to at most 400 bytes around the
line's first match, with bytes that are not UTF-8 shown as U+FFFD.
`text[match_start:match_end]`, counted in UTF-8 bytes, is that match. `query` is
a fixed string, or with `regex:true` a regular expression in
[RE2 syntax](https://github.com/google/re2/wiki/Syntax): `\d`, `\w` and `\b`
work, backreferences and lookaround do not. It matches regardless of case,
Unicode letters included, unless `case_sensitive:true`. Search skips symlinks, files over
8 MiB, files beginning with `%PDF-` and files with a NUL byte in the first
8,000 bytes. A line is searched in its first 1 MiB; a long or complex query
searches less of it, down to its first 16 KiB, so that no line takes more than
a fraction of a second. Results are sorted by path, then line. At most 1,000
lines come back; more matching lines, or more files than `files.find` returns,
set `truncated:true`. A query that is empty, over 1,000 bytes, or holds a
newline or NUL byte answers `-32602` `invalid search query: ...`, as does a
regular expression RE2 refuses, with its message, such as
``invalid search query: error parsing regexp: invalid escape sequence: `\1` ``,
and one that compiles to over 1,000 RE2 instructions, such as one of large
repeat counts: `invalid search query: this pattern is too complex`. The server,
and each VM, reads files for at most 4 searches at once; a search that runs
past 10 seconds, its wait for a turn included, answers `-32004`
`files.search: the search took longer than 10 s; narrow the query`.

For a VM session whose VM is not running, both answer from the last snapshot
the server recorded, as `files.read` does, and wake nothing. A session whose VM
runs a guest older than the server answers `-32004` with the reason and the
remedy: close the session and relaunch it. A session checkout or recorded
snapshot that is gone answers `-32004` `<method>: this session's checkout was
removed; pull the branch to see its files`, a workspace without a repository
`<method>: workspace has no repository yet`, and any other failure `-32004`
with the error itself, which names a file from its checkout or the server's
data folders, never by its full path on the server.

`config.roots`, `config.tree`, `config.read`, `config.stat`, `config.write`,
and `config.import` always address the authenticated member's own persistent
home.
They require **Launch**; an administrator cannot select another member with an
extra request field. `config.write` has the same explicit-save and revision
rules as `files.write`. `config.import` writes a batch of files into one
agent's directory in that home; `cfd config push` calls it over the SSH
control channel ([Upload agent configuration](environment-home.md#upload-and-edit-configuration)).
All sessions the member launches and the environment terminal mount one shared
read-write persistent HOME by default. A file edit, configuration upload, or
manual CLI profile operation is therefore visible to active and future sessions,
although a tool may need to reload its configuration.
Configuration saves and imports bind inherited permissions to the observed
destination inode and mode. After staging, they recheck that identity and mode
immediately before atomic rename; an absent destination must still be absent,
and editor saves also recheck the content revision. A detected change returns
`config: conflict` without replacing that destination. Staged bytes remain
private until the destination permissions have been validated.
These checks are optimistic, not a filesystem compare-and-swap: Cloudfield's
root lock coordinates its own operations, not arbitrary processes in the shared
HOME, which can still write between the final check and rename.

`home.tree`, `home.read`, `home.write`, `home.mkdir`, `home.rename`,
`home.remove`, `home.upload`, `home.download`, and `home.locks` address
any path in that same home, not one agent's directory. The dashboard's
**Files** view calls all but `home.locks` for its **Home** tree. They
require **Launch** and take no member
selector. Paths are slash-separated and relative to the home; an absolute
path, a `..` or empty segment, a backslash, or a NUL byte is refused.

| Method | Does |
| --- | --- |
| `home.tree` | Lists the immediate children of a directory, sorted by name, with nothing left out: dotfiles, agent runtime folders, and credential files are listed. `kind` is `dir`, `file`, or `link` for a symlink; sockets, FIFOs, and devices are omitted. `locked` marks a credential file. |
| `home.read` | Reads one file with the rules and result of `config.read`. |
| `home.write` | Saves complete UTF-8 text with the revision rules of `config.write`. An empty `revision` creates the file as `0644`, with any missing parent directories, and refuses an existing one. |
| `home.mkdir` | Creates one directory, `0700`. Its parent must exist and the name must be free. |
| `home.rename` | Renames or moves a file, directory, or symlink. It never replaces: an existing `to` is refused, and so is moving a directory into itself. A credential file, and `.ssh`, `.config`, or `.config/gh`, is refused. |
| `home.remove` | Deletes a file or symlink, or a directory with everything in it. The home itself is refused. |
| `home.upload` | Writes one file of arbitrary bytes up to 64 MiB, creating missing parent directories. An existing file is replaced only with `"overwrite":true` and keeps its mode; a new file is `0644`. |
| `home.download` | Returns one regular file up to 64 MiB as base64. |
| `home.locks` | Lists the `flock` and `fcntl` locks on one regular file, a credential file too, and who holds them; `cfd home locks <path>` prints them ([environment-home.md](environment-home.md#who-holds-a-lock-on-a-home-file)). A file on another mount than the home, such as one an operator bound under it, or on Btrfs or overlayfs, is refused with `-32001`. `kind` is `flock` or `fcntl`, `mode` `read` or `write`; `start` and `end` are the byte range, `end` `-1` to the end of the file, which a `flock` always covers. `holder` is `session`, with its `run_id`, or `terminal`, the caller's Environment terminal. A session is named only when it is related to the caller: the caller owns it, it mounts the caller's home, or it runs on the caller's account; any other session's lock is listed in `unknown`. A session the caller owns has its `title`; one another member owns, after a handoff, has only that member's `member_name`. `state` is a closed session's final status, even while its sandbox still runs; otherwise `saving` to disk while frozen, `frozen` by the memory brake ([failure-handling.md](failure-handling.md#recover-from-memory-pressure)), `asleep`, `paused`, or the session's status; the terminal's is `running`. `unknown` lists the locks whose holder the server could not name, with kind, mode and range only: a process outside every session, such as another member's Environment terminal; a `flock` whose taker has exited; an OFD lock (`F_OFD_SETLK`) that no session VM's file service holds, which is every OFD lock a container session holds; or a lock the server could not read within its limits. `locks` and `unknown` both empty means no lock was seen: the kernel does not print `/proc/locks` as one snapshot, so a lock held throughout can be missed, and asking again can find it. The server reads `/proc/locks`, places each lock by the cgroup of the process that holds it, names it only when that process's own `/proc/<pid>/fdinfo` shows it, and asks no VM. Naming needs cgroup v2: on cgroup v1 every session's lock is unknown. A lock appears as unknown if its holder cannot be matched to a [session cgroup](server-admin.md#keep-the-server-reachable-under-load) or the caller’s terminal. The lookup needs a host kernel of Linux 5.14 or newer ([server-admin.md](server-admin.md#server-prerequisites)): on an older one, whose fdinfo names no inode, it answers `-32001` with `home.locks needs a host kernel of Linux 5.14 or newer; this host runs Linux <release>`, the release read from `/proc/sys/kernel/osrelease`, or with `...; this host's kernel release could not be read` when that file cannot be read. Any other failure to read the host's locks, such as a `/proc/locks` of more than 200,000 lines (it lists every lock on the host), answers `-32603` with `could not read the host's locks; the server log has the cause`. Locks a FUSE file system keeps in its own daemon instead of the kernel never appear: on such a homes directory the answer stays empty. A session VM's own locks, and those of an Environment terminal on a server whose sessions run in VMs, which is a VM too, hold only inside the VM and are not listed until VMs take host locks ([#1493](https://github.com/cloudfield-ai/cloudfield/issues/1493)). A file is known by its filesystem's device and inode number, as `/proc/locks` names it. That is not unique on Btrfs, which only servers with session VMs rule out ([server-admin.md](server-admin.md#hosts-for-vm-sessions)), nor on an overlay of several file systems without `xino`, hence the refusal there: `.claude/history.db is on Btrfs: locks cannot be told apart on this file system`. A member's lookups run one at a time. Answers `-32004` while the server is still taking up the sessions it ran before a restart. For `{"path":".claude/history.db"}` the result looks like `{"locks":[{"kind":"fcntl","mode":"write","start":0,"end":9,"holder":"session","run_id":"run-abc123","title":"Fix the login","state":"running"}],"unknown":[{"kind":"fcntl","mode":"read","start":124,"end":124}]}`. |

A credential file is listed and never served; `member.signins.export`
([privacy.md](privacy.md#sign-ins)) returns named fields of some of them,
encrypted to the member's passphrase. `home.read`, `home.download`,
and `home.write` refuse it with `-32001` and a message such as
`.claude/.credentials.json is a credential file; read it in the Environment terminal`.
A path is a credential file when any of its components is one of the
`credential_names` of a shipped agent, matched case-insensitively, or ends in
`.pem` or is `.env` or `.env.*`; when it is under `.ssh/` and does not end
in `.pub`; or when it is
`.config/gh/hosts.yml`, `.git-credentials`, or `.netrc`. `home.rename`
refuses a credential file, and a folder holding one of those fixed paths,
with the same code, since a renamed copy would be readable. `home.remove`
and `home.upload` work on a credential file, except a path a session mounts
a login over: each agent's login paths, its `CredentialPaths` and those of the server-wide definitions
(`--agent-definitions`), such as `.claude/.credentials.json` or
`.codex/auth.json`; `.claude/.claude.json`,
`.claude/.config.json`, and `.config/anthropic`. Replacing or deleting one
by rename or unlink detaches the mounts over it, so a running session goes on
with whatever the home then holds there; that holds in a shell too, the
Environment terminal included, wherever the path is not mounted. `home.write`, `home.upload` over an
existing one, `home.rename`, and `home.remove` of one, or of a folder holding
one such as `.claude`, are refused with `-32001` and a message such as
`.claude/.credentials.json is a login that sessions use; Files cannot replace it, as that would move a running session onto another login. Stop the sessions that use it, then replace it in the Environment terminal`.
On Docker Engine 26.0 or newer the terminal mounts
`.claude/.credentials.json`, `.gemini/oauth_creds.json`,
`.claude/.claude.json` and a non-empty `.claude/.config.json` over
themselves, so deleting or renaming one there fails with "Device or resource
busy". A delete or rename of one of those, or a delete of a folder holding
one, ends after `onto another login` instead: for Claude Code's with `To
change that login, run cloudfield agent login claude`
([agents.md](agents.md)), and for Gemini's with no step, since `cfd
agent login gemini` starts Gemini, which offers a sign-in only when it has no
login.
`home.read` of one returns `writable` false. `config.write` refuses
`.claude/.config.json` with the same message after `config: `, and
`cfd config push` leaves it out as an ignored file. The lock keeps credential bytes
out of the browser and is not a boundary against the member, whose terminal
reads the same home
([security.md](security.md#agent-configuration-and-files)).

No `home.*` method follows a symlink. A symlink is listed, renamed, and
removed as itself; a read, write, upload, or download of one, or of anything
under a symlinked directory, is refused, as is a regular file with more than
one hard link. New files and directories are owned like the home. The
credential, runtime-ignore, and secret-scanner exclusions of `config.import`
do not apply: they decide what `cfd config push` uploads, not what a
member may see or change in their own home. One lock per member serializes
`home.*` and `config.*` calls and profile materialization, so a Files save
and a `cfd config push` of the same file cannot both pass their revision
check; like configuration saves, they are not atomic against other processes
writing the home.

`home.*` error messages carry no method prefix:

| Code | When | Example message |
| --- | --- | --- |
| `-32001` | A credential file, a symlink or hard link, or an invalid path | `notes cannot be moved into itself` |
| `-32000` | The path, or the parent a new entry needs, does not exist | `notes/gone was not found` |
| `-32003` | The name is taken, or the file changed since `revision` was read | `notes/logo.png already exists` |
| `-32602` | A file over 64 MiB, or text to save that is binary or not UTF-8 | `big.bin is over the 64 MiB limit` |
| `-32004` | The operating system refused | `permission denied` |

`home.write` shares the HTTP body limit of `config.write`, and `home.upload`
that of `config.import`, both below; `home.upload` does not use import
admission.

`config.roots` returns each agent's `runtime_ignores` and
`credential_names`. `runtime_ignores` contains case-sensitive patterns
anchored at the agent's directory; one matches a path and everything below
it, `*` matches any run of characters within one name, and trailing slashes
are ignored for matching. These lists are per agent, so a runtime file
ignored for Claude is not implicitly ignored for OMP or a member-defined
custom agent. Known credential names wherever they occur in a path, and every
basename that is `.env` or starts with `.env.` or ends in `.pem`, remain
filtered by the destination-independent credential policy.
`cfd config push` applies both lists before reading a file and runs the
secret scanner locally, so flagged bytes are not sent; the server applies
the same policy and scanner again.

`config.stat` gives `cfd config push` the size and revision of the
server's copy of each file it is about to send, without reading the content
back. The CLI sends only files that are absent there, or, with
`--overwrite`, that differ. `config.import` enforces the same rule on its
own: a file whose destination already holds the same bytes is excluded with
reason `identical`, and one whose destination holds different bytes is
excluded with reason `differs` unless the request sets `overwrite`. A client
that predates `overwrite` therefore cannot replace a file.

Each `config.import` request permits at most 2,000 files and 64 MiB decoded,
with a 64 MiB per-file ceiling matching configuration editing. These bounds
limit a request, not a directory: `cfd config push` sends batches of at
most 2,000 files and a target of 20 MiB decoded, and a larger file alone.
Paths are slash-separated and relative to the agent's directory. `mode`
carries permission bits for a new file, and `0` means `0644`; a replaced
file keeps its existing remote mode. Empty and binary regular files are
preserved. The server rejects unsafe paths, symlink components, hardlinks,
and non-regular destinations.

The result's `files` and `bytes` count
written files only, and `replaced` names the ones that took the place of
different bytes; `excluded` reports server-side credential, ignore, secret,
identical, and differs exclusions. Explicit CLI profile `push`, `status`, and
`rollback` remain separate manual operations; neither `config.import` nor
**Files** edits create CLI snapshot history. The persistent HOME does not
depend on snapshots. Snapshot pins record optional launch provenance, not
isolated writable session copies. Manual push and rollback overlay snapshot files
into the same HOME without deleting files absent from the snapshot; rollback
is not an exact-tree restore. There is no directory watcher, automatic
configuration synchronization, or automatic import retry.

If an import fails after writing one or more files, the response is still a
`config.import` result rather than a JSON-RPC failure. Its `files` and `bytes`
are the exact committed counts, `imported_paths` lists the exact canonical
paths that remain in the member's shared HOME, and `error` names the failed
relative path and the underlying error. This is an incomplete import, not a
successful one: `cfd config push` prints those paths as `created` or
`replaced`, sends no further batch, and exits with the error. The optional `error` and `imported_paths`
fields are absent from complete results and from failures before any file is
committed.

If the SSH/RPC call fails without such a result, the outcome is unknown: the
request may have copied some files before the response was lost.
`cfd config push` prints that request's paths as `unconfirmed`, sends no
further batch, and exits with the error; `config.tree` shows what the home
holds. Earlier confirmed batches remain reported. Cancellation can prevent
the response from being delivered; the protocol does not claim a stronger
delivery guarantee.

The generic HTTP proxy caps ordinary `/api/v1` JSON bodies at 1 MiB,
`files.write` and `config.write` at 385 MiB to allow worst-case JSON escaping,
and `config.import`, `home.upload`, `files.upload` and `terminal.file` at 96 MiB. The 64 MiB file and
per-request import limits remain authoritative after JSON decoding. The SSH control-channel line cap is
96 MiB, allowing base64 import requests without unbounded framing.
The HTTP gateway admits at most two imports (`config.import` and
`member.import` together) at once, before reading their
bodies, and retains admission through backend processing and the response.
Excess requests receive HTTP 503 without being read: `configuration import
capacity is busy; retry later` for `config.import`, `member import capacity
is busy; retry later` for `member.import`. A refusal here reaches no server
and is not audited. An import body must make progress within 30 seconds and
finish within 15 minutes; expired reads return HTTP 408. While a
connection carries an admitted import, each write the server makes to its
socket must complete within 30 seconds: the reply, a result or an error (a
failed body read included), the `100 Continue`, a TLS key update
acknowledgement, and over HTTP/2 the frames of the connection's other
requests, including a write already pending when the import is admitted. A
write past that fails and the connection closes, over HTTP/2 with its
other requests. The reply is written in 16 KiB pieces, about one
TLS record each, so on every protocol a reader must take about 16 KiB every
30 seconds; a reply that fits in the socket buffers frees the slot as soon
as it is buffered. Over HTTP/2 each piece must be written within 30
seconds, waiting for the client's flow-control credit included, or its
stream is reset. No reply piece starts after 15 minutes; a reply cut there
ends short of its `Content-Length`. The body and the reply each have their
own 15 minutes and neither limits the server's processing of the import,
so an import has no end-to-end time limit. With no import in flight, the
connection's writes have no deadline.
These are transfer protections, not limits on a directory.
SSH frames exceeding 64 KiB require a separate server admission: two globally
and one per member, retained through the response. Small control requests
remain available. Partial-frame reads have a 30-second idle timeout and a
15-minute total timeout. Expanded frames retain that total timeout through
dispatch and response; complete small requests do not. Expiry closes the
offending SSH connection, including its other channels. Idle channels between
requests do not start these timers.

### `GET /api/v1/run/<run_id>/patch`

Not an RPC method, because patch text is a read of a working tree rather
than a control-channel call. `run.diff` events carry per-file stats and the
tree each snapshot wrote, never patch text, and no patch text is stored
anywhere in the server, so the diff timeline reads the text here and uses
those events to know when to ask again and which snapshot to ask from.

`repo=<workspace_id>` selects one of a multi-repo session's repos (the session's
`repos`, from `cfd session --repo`); without it the primary repo is rendered.

With no query params the server renders the session checkout's whole diff against
the session's effective base, covering committed work, uncommitted edits and
untracked files alike - the same set of changes a `run.diff` snapshot counts.
The effective base is the newest upstream commit the session's `HEAD` contains:
the merge base of `HEAD` and the checkout's `refs/remotes/origin/<base
branch>`, which `git fetch` or `git pull` inside the session updates. A session that
merges or rebases onto newer upstream work is therefore charged only for its
own changes, as in a GitHub pull request. The base never moves behind the
fork point (the `cloudfield.base` commit its identity record pins): when the
tracking ref is missing, unreadable, or not a descendant of the fork point,
or the checkout predates the recorded base branch, the fork point is the base.
If Git cannot read a commit while finding the merge base, the diff reports
Git’s error. A shallow checkout can still fall back to the fork point.
A session can still launch or wake. The watcher reports the diff as
not current and retries until it can read the base.
The server reads the tracking ref as plain data and never runs Git against the
checkout's own repository. Rendering leaves the checkout alone: the
worktree is staged into a scratch index with its own scratch object directory,
so nothing under the checkout's `.git` - not even the loose objects staging
hashes - is ever written, and the scratch files are deleted once the patch is
rendered.

Every server read of a checkout - stats, patch, snapshot, evidence, and the
staging behind a `cloudfield:` or `wip:` commit - uses the server's own Git
configuration and the `.gitattributes` of the fork point, never the copies in
the worktree. A file the fork point declares `eol=crlf` is therefore compared
after the same line-ending conversion that checked it out. A linked worktree
(`git worktree add`) inside the checkout is another checkout of the
repository, not a change: its directory is left out of all of them and of
`files.tree`, `files.find` and `files.search`, whatever the checkout's ignore
rules say.

No git process the server runs on a checkout runs a program that the
checkout or a repository inside it configures. The stats compare a tracked
repository inside the checkout by the commit it has checked out, not by
changes inside it, and leave out one `.gitmodules` marks `ignore = all`,
as git's diff does. Staging refuses an index that holds a gitlink at a path
that is not in canonical form, or at stage 0 and in conflict at once.

A `run.diff` stat set lists every changed path, each with a `status` of
`added`, `deleted` or `modified`, but reads at most 128 MiB of
untracked content to count lines. Past that the event carries
`truncated:true`: the files left unread count zero and the totals are a
floor.

`from` alone renders everything that changed since a recorded snapshot: the
diff from that snapshot's `tree`, off a `run.diff` event, to the session's current
state. With a checkout the worktree is staged exactly as for the whole diff,
so edits made after the snapshot count, committed or not, and the base is the
`from` tree. After checkout cleanup the diff runs from `from` to the last
recorded snapshot and carries `recorded:true`. `fork_tree`, on every render
without `from`, is the tree of the fork-point commit; passing it as `from`
renders the session's current state against where it started, including upstream
work merged since.

`from` and `to` together render one interval: the diff between the two trees,
which is what the session changed in that interval. `to` without `from` is an
invalid-params error. An id has to be a full object id, has to be recorded in
that session's own snapshot store and no other, and has to name a tree: a commit
id would otherwise peel to its tree and render a diff the timeline never
offered. The fork-point tree counts as recorded.

Snapshot sidecars preserve captured trees until explicit session deletion, even
after checkout cleanup. Consecutive unchanged trees do not add duplicate refs.
Range reads and evidence imports share the snapshot lock with explicit
deletion. Published interval refs change atomically, and in-flight pins protect
delivered endpoints across ref or event-publication failures.
Watch snapshots and cumulative-diff staging bound at 128 MiB the content the
workspace repository does not already hold (evidence keeps its 64 MiB bound,
counted the same way), and leave out, unread, any untracked file over 128 MiB
([What stays after a session ends](failure-handling.md#what-stays-after-a-session-ends)).
These limits do not evict history.
A watch snapshot has 30 seconds on the server's disk. In a VM it has 4
minutes, which include waiting for the server to record it, and the VM
computes no file stats: the server computes them from the tree. The
server's record of a VM's snapshot has no limit of its own: the copy of its
objects ends after 2 minutes without a byte, and every other step has 30
seconds: the setup with the wait for the workspace repository's
maintenance, index-pack once the pack has arrived, each check of the
received objects, the ancestry check, the file list, the publish, each ref
update and each answer to the VM's question of which content the server
already holds. Before these limits, one 30-second limit bounded the whole
record, and on an Azure D4s_v4 40,000 changed files and a 100 MiB file were
recorded, 80,000 were recorded in one of two runs, and 120,000 were staged
in the VM but never recorded. A record that fails marks the diff not
current (below). The 4 minutes are a margin of
about twice the estimated 115 seconds of one attempt at 120,000 files (85
seconds of staging and the 30 the server's record then had), not a measured fit; a polling
watch can spend up to 30 more seconds reporting HEAD before the attempt.
A cumulative response after checkout cleanup is the last recorded snapshot,
not a live filesystem read, and carries `recorded:true`. It is measured
against the tree of the effective base that snapshot's stats used, which the
snapshot store records in the same ref transaction that publishes the
snapshot, so the pair never splits. Stopping a session's watcher, as session
completion does, takes one last snapshot first, so the final `run.diff` and
the recorded diff include changes made in the seconds before the stop.
Changes not yet recorded are also recorded before the `git.branch` of a HEAD
move the watch sees, once per HEAD, before a branch publish the server starts
itself, such as for a new subsession, and before a message's
`workspace.timeline` event; the last two wait at most 2 seconds for that
snapshot. In a VM a watch that took a snapshot less than 5 seconds earlier
records none of these first, nor does a polling watch before a HEAD move, nor
a guest helper from before `SnapshotNow` before
a publish or message.

Each `run.diff` carries `base`, the effective base commit its stats are
measured against. A fetch that moves `origin/<base branch>` schedules a
snapshot, and a moved base publishes new stats even when the worktree is
unchanged, including after a watch restart. `parent_tree` is unchanged: the
first snapshot's parent is the fork-point tree. It also carries `head`, the
commit the checkout had checked out, and `head_subject`, that commit's subject
line cut to 200 bytes. A `head` that differs from the previous snapshot's means
a commit landed between the two. The subject is read by the server from its
own object store, never by running Git in the checkout.

`left_out` lists, largest first, at most three of the files the snapshot
left out of `tree` because each is untracked and alone over 128 MiB, each as
`{"path": "<path>", "size": <bytes>}`. It is absent once none is left out,
and a change in it publishes even when the tree has not changed; a
`left-out` file in the session's snapshot store carries the last list
across a server restart. A
container session's `files` still lists such a file; a VM session's, which
the server computes from the tree, does not. In a VM session the paths are
the session's claim: the server keeps at most three entries whose path is
at most 4,096 bytes and whose size is not negative, and drops the rest.

`run.diff` may include `history_gap:true` and a bounded, path-free
`snapshot_error` when an interval could not be recorded. The next successful
interval also advertises a gap if it spans missed work. Clients must not show
an ordinary complete interval for these events. The current cumulative diff
remains independently usable within its staging bounds.
Gap publication retries preserve that distinction and may deliver metadata
at least once; they never replay an agent action or tool invocation.
Staging refusal returns unavailable with
`run.patch: current diff input exceeds 128 MiB or available disk headroom`;
`files.diff` uses the same explanation with its own method name. It does not
claim the checkout was removed, and it never returns a partial complete diff.
Both leave out the files a snapshot leaves out, which the session's
`run.diff` names in `left_out`.

When the server cannot read a session's stats at all, its watch publishes a
`run.diff` with `not_current: {"since": "<RFC 3339 time>", "error": "<the
real error>"}` and no `files`, `tree` or `parent_tree`: the previous snapshot
no longer shows the checkout. It publishes once when snapshots start failing
and again only when the error text changes, keeping `since`, and retries on
the watch's timer. A snapshot that fails only because the session's objects
are still being checked publishes nothing for the first minute
([failure-handling.md](failure-handling.md#what-stays-after-a-session-ends)).
The next snapshot that succeeds publishes the stats without
`not_current`, even when the tree has not changed; a `not-current` file in the
session's snapshot store carries that across a server restart. Only the
server sets the field. For a session in a VM it does so when the VM reports
a snapshot without a tree, when the server cannot record one, and when the
changed files of a recorded tree are too many to list within 16 MiB of
`git diff --raw --numstat` output. The server still records and
acknowledges such a tree; only its list is not current, until a tree whose
files are listed is acknowledged, and the same tree sent again publishes
nothing. `since` is the server's time of the first such failure, kept until
a tree whose files are listed is acknowledged, and `error`
is one of the server's own sentences, such as `120000 files changed: too
many to list.` with the count from the server's own git; the failure itself
goes only to the server log, quoted with `%q`. The `not-current` file is
written before the state is published and removed before a current list
is, and a server that starts over one publishes it again. A VM's snapshot
without a tree may carry `not_current.error`, its own error; the server
takes only that text from it and publishes it as `not_current.reported`:
valid UTF-8 with control and format characters (invisible, direction and
joiner characters among them) removed, each run of white space one space,
at most 1 KiB. The
dashboard shows it as plain text after "Reported by the session:", the CLI
quotes it, and the server log quotes it with `%q`; nothing on the server
acts on it. `not_current.refused` is true when a refusal of the session's
objects stopped the diff, such as a check past its 2-hour ceiling or a
cut-short loose object. It is never true while a check runs or waits to run
again. A VM's snapshot sets it the same way. While a refusal stops the diff
of any of an open session's repositories, the session's snapshot carries
`checkout_refused` with its `error` and `reported`. Its `since` is the time
the refusal began, which the server keeps across a restart and the
session's sleep. The owner's Needs you lists the session as kind
`checkout-refused` since that time
([failure-handling.md](failure-handling.md#what-stays-after-a-session-ends)).
An older VM that sends no error has its `snapshot_error` shown
there instead. Memory notes, session context and file overlaps read the
newest `run.diff` without `not_current`, so a VM session keeps its last
verified file list while its diff is not current.

```json
{"run_id":"run_01H...","base":"9f2c1e...","patch":"diff --git a/main.go b/main.go\n...","truncated":false,"fork_tree":"4b825d..."}
```

- Visibility is `run.get`'s, applied by calling it: a member who could not
  read the session over the control channel gets that method's refusal here,
  unchanged.
- `base` is what the patch is measured from: the effective base commit on a
  live cumulative render, its tree when `recorded` is true, the `from` tree on
  any render that names one.
- `fork_tree` is the fork-point commit's tree, present on renders without
  `from`.
- `left_out`, on renders without `to`, is the `left_out` of the newest
  recorded `run.diff` without `not_current` of the checkout `repo` names:
  the untracked files that snapshot, and so this patch, left out. It is
  absent when that `run.diff` names none. A failure to read it is a `500`
  with `-32603` and
  `run.patch: read what the latest snapshot left out:` followed by the
  store's error.
- `patch` contains the complete rendered diff up to 64 MiB. An oversized
  response sets `truncated:true` and ends at a whole line. The dashboard
  renders the response inline; it does not serve repositories.
- `503` with `-32004` when the server has no git engine wired, when the session
  has no checkout to diff (`run.patch: this session has no checkout to diff`),
  when a requested tree has expired from retained snapshot history (possibly
  before checkout cleanup), or when rendering ran past the engine's 30s
  ceiling (`run.patch: rendering the diff took longer than 30s: ...`) - the
  same bound a diff snapshot's git work gets on the server's disk, because
  staging re-hashes every untracked file, and every tracked one once each
  time the checkout's git index changes, and a worktree holding a large
  un-ignored tree would
  otherwise be unbounded. Any other failure returns `run.patch:` followed by
  the engine's error, including the Git command and its output.

### `GET /api/v1/disk`

Usage of the filesystem holding the server's data directory and storage
attribution, shown in **Insights > System**:

```json
{"used_bytes":21474836480,"total_bytes":107374182400,"free_bytes":85899345920,
 "worktree_bytes":3221225472,"transcript_bytes":104857600,"database_bytes":52428800,
 "repo_bytes":8589934592,"home_bytes":1073741824,"evidence_bytes":20971520,
 "scratch_bytes":0,"cache_bytes":1073741824,"other_bytes":1048576,"snapshot_bytes":104857600}
```

`used_bytes` and `total_bytes` describe the whole filesystem - the gauge
answers "is the disk filling up", which is not a question about Cloudfield's own
footprint. `free_bytes` is what an unprivileged writer can still claim, which
is the number the scheduler's free-space floor is checked against, and is
smaller than `total - used` wherever the filesystem reserves blocks.

The categories describe Cloudfield's footprint: worktrees, transcripts, the
SQLite database (including persisted events), bare workspace repositories,
member homes, managed package/build caches, evidence, and other data-directory contents.
`snapshot_bytes` is a subset of `worktree_bytes`, never an additional total.
With `session-runtime vm`, `vm_bytes` holds the VMs' disks under `vm/` and
their memory files, and `vm_state_bytes`, the memory files of sleeping VMs
and of woken ones, which run from theirs, is a subset of it; both are
omitted on a server without VM disks. A VM's sparse disks count the blocks
they hold, and the disks VMs share count once.
The categories are not a promise that their bytes can be reclaimed.

Directory accounting does not follow symlinks. It indexes file identities on
Linux, macOS and Windows to count hardlinks once across categories without
comparing every file with the rest of the scan. Shared Git objects are charged
to repositories before checkouts. Unreadable
data produces `warnings`; affected measurements are partial, not evidence
of an empty directory. Measurement lives in `internal/disk`, shared with
the scheduler's filesystem floor.

Optional `docker` accounting describes the whole daemon, including
non-Cloudfield workloads: `images_bytes`, `containers_bytes`, `volumes_bytes`,
`build_cache_bytes` and `reclaimable_bytes`. Shared image layers count once;
build-cache bytes exclude image-shared records, and bind-backed homes are not
counted again as Docker volumes. Docker's unused classification does not mean
Cloudfield can safely delete a saved environment image.

Optional `used_bytes`, `total_bytes`, `free_bytes` and `shared_filesystem`
require a verified local daemon whose measured storage roots share a
filesystem. Classic layer directories and containerd content/snapshotter
roots are checked separately; different filesystems have no single aggregate.
Until Docker's first pull creates containerd's
`io.containerd.content.v1.content` directory, the directory that will hold it
is measured instead.
Filesystem used totals must not be added together. An omitted measurement is
unknown, not zero.
`docker.error` retains diagnostic causes with private paths and credentials
redacted, without discarding available data-directory measurements. This
endpoint never prunes Docker resources.

`containers` lists what each Cloudfield container holds in its own writable
layer: files written outside its mounted home, checkout and cache, such as
`/tmp`. They are deleted with the container, live outside the data directory,
and are not part of any total above. Each item has `owner_kind` (`run`, or
`member` for that member's environment), `owner_id` and `bytes`, largest
first. Admins receive every container; other members receive their own sessions
and environment. Docker walks each layer to answer, so the server measures in
the background at most every five minutes: `containers_measured_at` (ISO 8601)
is absent until the first measurement completes, and `containers_error` carries
a failed measurement while the previous sizes stay.

`sessions` lists, largest first, each open session's sandbox at the
server's last measure, with `run_id`, `bytes` and `limit_bytes` (absent with
no limit), and each session with no sandbox whose checkout the server
still keeps, with `kept` and the checkout's size from the last walk. Admins
receive every session, other members their own. The rows overlap the
totals above and must not be added to them.

Admins additionally receive an optional `entries` array, bounded to the
largest 50 measured owners; `truncated` indicates clipping. Each entry has
`kind`, `owner_kind` (`run`, `member`, `workspace` or `server`), optional
`owner_id`, `bytes` and `reason`, with optional `retained_until` (ISO
8601), `pool` and `error`. Cache pools are `runs` or
`terminal`, owned by the immutable launcher.
Their deadline is an age target: byte pressure may reclaim eligible inactive
caches earlier. Entries attribute the category
totals; they must not be added to them. Retention reasons use live lifecycle
ownership when present and durable state otherwise. Transcripts follow
evidence-protected checkout cleanup; expiration alone never proves safe
reclamation.
Unknown reclaimability is omitted. Inventory does not expose private
filenames or credentials; non-admin members receive aggregate accounting
without owner details.

Headroom (`used_bytes`, `total_bytes`, `free_bytes`) is read on every call.
The categories, `entries`, `warnings` and `docker` come from the last
finished walk of the data directory. The walk reads one session's `/tmp`
and checkouts, or an environment's `/tmp`, no deeper than 256 folders and
up to 2,000,000 files and folders; past either it reads no more of them
and adds a warning
([Disk limit per session](failure-handling.md#disk-limit-per-session)).
A call that finds that walk more than
5 minutes old starts the next walk in the background and still answers from
the old one; one walk runs at a time. On a server of containers the disk
limit reads the container sizes and its own walk of the sessions' `/tmp`
and checkouts this way every 5 minutes, whether or not anyone calls; that
walk never waits on this one. Until the first walk after a server
start finishes, a call waits up to 5 seconds for it, then answers `503` with
`-32004`: `server.disk: disk usage is still being measured: the server's
first scan of its data directory has not finished`.

`protocol.ServerInfoResult` is shared with the CLI and frozen, and the number
is of no use to a terminal client, so it is read here instead of being added
to `server.info`. Any member may read the aggregate deployment capacity.
Owner details are admin-only. `503` with `-32004` when the
server was not told where the data directory is, the platform has no
`statfs` (the server ships for linux; the read refuses rather than reporting
zero anywhere else), or the first walk is still running.




`terminal.image` accepts the original image bytes as strict base64 in
`content`; the server decodes and validates the bytes again. Only PNG, JPEG,
GIF, and WebP are accepted, and the decoded image must be non-empty and at
most 8 MiB. Invalid base64, an empty value, an unsupported or invalid image,
and an image over the decoded limit remain `-32602` invalid-params errors with
the validation message (for example, `image content is required`, `image
content is not valid base64: ...`, `image exceeds the 8 MiB limit`, or
`unsupported or invalid image format`).
An HTTP body over the 12 MiB image cap is still rejected before dispatch as a
`400` parse error; it is not passed to the control channel.

Omit `run_id` to target the authenticated caller's live environment terminal;
that terminal must already be running. Supplying `run_id` targets that session's
live supervised container and requires the caller's `Steer` capability. The
server stores the generated file in the persistent member home that container
mounts (the session launcher's) and returns its
absolute path as mounted at `$HOME` there.
The path and filename are server-generated; callers cannot choose a host path
or ask this method to read an arbitrary path.

`terminal.file` takes the same `run_id` and authorization for any file: strict
base64 `content` of at most 64 MiB decoded, empty allowed, and the original
`name`. The server writes it as `.cloudfield/terminal-files/<random>/<name>` in
the same home, with `/`, `\` and unprintable characters in `name` replaced by
`_`, leading dots and spaces dropped, a name over 128 bytes cut keeping its
extension, and an empty name stored as `file`. Invalid base64 and an oversized
file are `-32602` with `file content is not valid base64: ...` or `file
exceeds the 64 MiB limit`.

- `run.patch` returns the complete rendered diff up to 64 MiB. An oversized
  response sets `truncated:true` and ends at a whole line.
  `from` and `to` select a starting snapshot or one interval here exactly as
  they do on the `GET`.
- The read methods answer `-32004` (unavailable) when the read cannot be
  served: `run.patch` when diff rendering is not enabled (no git engine
  wired), when the session has no checkout left to diff, or when a requested tree
  is gone (`run.patch: retained snapshot history has expired or is unavailable`),
  `server.disk` when the server was not told where the data directory is,
  the filesystem holding it could not be read, or its first walk of the data
  directory is still running, and `files.tree`,
  `files.read`, or `files.diff` when their checkout or repository is
  unavailable. All three files methods also answer `-32602` for a rejected
  path. The underlying errors name server-side paths,
  so they are not echoed to the client.
- `github.probe` is what a caller asks before it prints the login command.
  `status` is `ok`, `missing` (nothing named gh on `PATH`, exit 127),
  `broken` (gh is there and exited non-zero, including the 126 of a file
  that will not run) or `outdated` (older than `minimum`, the
  oldest release whose `gh auth status --json` the login check can read).
  `image` is the image that container is running and `saved_image` the
  member's own saved one; `version` is the release gh printed and `detail`
  what gh, or the container that could not run it, printed - prefixed with
  `gh --version exited <code>` when the status is `broken`, and the output
  after it when there was any. A gh that
  cannot do the login also carries `remedy`, the command the member runs,
  and `admin_remedy`, what a server admin has to run first when the
  server's own standard image is the one without a usable gh:

  ```json
  {"status":"missing","minimum":"2.81.0","detail":"OCI runtime exec failed: exec failed: unable to start container process: exec: \"gh\": executable file not found in $PATH","image":"ghcr.io/cloudfield-ai/cloudfield-standard:<tag>","remedy":"cloudfield terminal stop","admin_remedy":"cloudfield server update"}
  ```

  `status`, `minimum` and `image` are always there; `version`, `detail`,
  `saved_image`, `path`, `remedy` and `admin_remedy` are omitted when
  empty.
  `path` is present only when the gh that answered is a file inside the
  caller's own environment home, which comes first on `PATH` and outlives
  every image - so when it is set, no image remedy is sent with it.
  `admin_remedy` appears only when the standard image is the one at fault,
  which is never a member who has saved an environment, so it and
  `saved_image` never appear together.
- Like `github.connect`, `github.probe` runs `gh --version` in the
  container the member already has. It answers `-32002` (invalid state)
  when the terminal is not running, and for a container that goes away
  under it, rather than opening one: opening a container, or even resolving
  an image, can pull, and this gateway drops a control round-trip that
  takes more than sixty seconds. The exec itself failing answers `-32603`.
  The probe takes no terminal lock and gives up after twenty seconds, well
  inside that.
- `github.connect` is member-scoped and takes no parameters: it acts on
  the calling member's own environment terminal. It runs `gh` inside that
  container, so it answers `-32002` (invalid state) when the terminal is
  not running, when that container has no gh, has one that will not run,
  or has one older than `minimum` above, and when gh is not logged in to
  `github.com` there. The gh refusals come before the login is asked about
  at all, and carry the same way out the probe reports, though as one
  sentence rather than the separate `remedy` and `admin_remedy` fields;
  the login refusal ends with gh's own reason for the account, such as
  `HTTP 401: Bad credentials`, so the dashboard and the CLI can show what
  gh said rather than a summary. `signing_key` is the public key line and
  `fingerprint` its `SHA256:` fingerprint; the private key never leaves
  the server. After a manual `gh auth login`, call `github.connect` to
  finish setup. The browser authorization flow completes it automatically. See
  [environment-home.md](environment-home.md#connect-github).

## `/local/v1` verbs

`POST /local/v1/<verb>` with one JSON object as the body (an empty body is
an empty params object). Failures answer the same error envelope and
status mapping as the proxied API; an unknown verb answers `404` with
`-32601`. These verbs run with the user's own filesystem and git
authority.

| Verb | Request | Response |
| --- | --- | --- |
| `link.apply` | `{"addr":"host[:port]","name":"..."}` (`name` optional) | `{"addr":"host:2222","user":"cloudfield","member":{"id":"...","display_name":"...","role":"..."}}`; a link by address, which signs in by tailnet login and offers no key. It only links again a server this computer links at that address already: a new address is refused with `cli: a link by address signs in by a tailnet login, which admits nobody new: sign in with GitHub, ...` |
| `link.status` | `{}` | `{"linked":bool,"server_configured":bool,"addr":"...","user":"...","repo":"...","edge_url":"...","server_id":"...","links":[{"name":"...","addr":"...","repo":"...","edge_url":"..."}],"active":"..."}` (`edge_url` and `server_id` are present only on an edge link, and a profile's `edge_url` only on a profile linked through an edge; `links` is present whenever a named profile is saved, `active` only when the gateway runs on one; a profile's `addr` is its server id when it is an edge link with no address; a profile's `repo` is omitted when it records no clone of its own and inherits the top-level one; `server_configured` reports a configured server even when no repository is linked) |
| `edge.login` | `{"edge":"https://...","label":"..."}` (both optional) | `{"state":"pending","edge":"https://edge.cloudfield.ai","signin_origin":"https://auth.cloudfield.ai","user_code":"...","verification_uri":"https://auth.cloudfield.ai/device"}` |
| `edge.status` | `{}` | `{"edges":[{"edge":"https://...","signin_origin":"https://...","account":{"id":"acct_...","provider":"github","subject":"...","login":"...","email":"...","name":"..."},"device":{"id":"...","label":"...","key":"ssh-ed25519 ..."},"error":"..."}],"login":{"state":"pending"\|"signed_in"\|"failed","edge":"...","signin_origin":"...","user_code":"...","verification_uri":"...","account":{...},"error":"..."}}` (`login` only once `edge.login` ran in this process; an entry's `error` replaces its `signin_origin`, `account` and `device` when its stored sign-in cannot be read) |
| `edge.servers` | `{"edge":"https://..."}` (optional) | `{"edge":"https://...","servers":[{"id":"...","name":"...","online":bool,"role":"admin","access_policy":"account"\|"approved-devices","kind":"self-hosted"\|"hosted","invited":true}],"identity_stale":true}`; `access_policy` is `approved-devices` only for a server older than this release; `invited` only on a server the account joins by signing in and has not joined; `identity_stale` only when signing in again would list another server ([edge.md](edge.md#signing-in-and-linking)) |
| `edge.link` | `{"server_id":"...","edge":"https://...","addr":"host[:port]","name":"..."}` (all but `server_id` optional) | `{"server_id":"...","edge":"https://...","addr":"...","user":"cloudfield","member":{...}}`, plus `"remote_error"` when the link is saved but the clone's `cloudfield` remote could not be moved |
| `edge.claim` | `{"code":"<claim code>","edge":"https://...","addr":"host[:port]","name":"..."}` (all but `code` optional) | as `edge.link` |
| `edge.join` | `{"link":"<join link>","addr":"host[:port]","name":"..."}` (`addr` and `name` optional) | as `edge.link` |
| `edge.login.cancel` | `{"edge":"https://..."}` (optional) | `{"edge":"https://..."}` |
| `edge.logout` | `{"edge":"https://..."}` (optional) | `{"edge":"https://..."}` |
| `link.switch` | `{"name":"..."}` (empty selects the default link) | `{"active":"<name>"}` after relinking the gateway in place; the dashboard reloads. It stops the gateway's forwards and syncs first and saves the choice as `gui_server` in `config.json`, which a later `cfd gui` without `--server` starts on. Naming the active link changes nothing. An unknown name is `-32602`: `no server named "<name>"` |
| `link.reset` | `{}` | `{"deleted":"<config dir>"}` after relinking the gateway to nothing, stopping its forwards and syncs, and deleting the Cloudfield config directory: `config.json`, the edge device key and tokens, and the workspace selection. The linked clone stays, and the edge keeps the device signed in until it is revoked there or `cfd logout` ran first. The next `link.status` reports `server_configured:false`; the dashboard clears its saved settings and reloads into onboarding |
| `link.repo` | `{"repo":"/path/to/clone","workspace_id":"..."}` (`workspace_id` optional) | `{"repo":"...","remote":"cloudfield","url":"...","origin":"..."}` (`origin` is the workspace checkout `Origin` afterwards, omitted when it has none) |
| `git.identity` | `{}` | `{"name":"Ada Lovelace","email":"ada@example.com"}` - this machine's `git config user.name` and `user.email`; either is empty when unset |
| `pull` | `{"run_id":"..."}` | `{"branch":"...","ref":"...","output":"...","current":bool,"dirty":bool}` |
| `pull.switch` | `{"run_id":"..."}` | `{"branch":"..."}` |
| `repo.push` | `{"workspace_id":"..."}` (optional) | `{"branch":"...","remote":"cloudfield","state":"pushed"\|"up-to-date"\|"behind"\|"diverged","local_commit":"...","workspace_commit":"...","ahead":0,"behind":0,"output":"..."}` |
| `repo.fast-forward` | `{"workspace_id":"..."}` (optional) | `{"branch":"...","commit":"...","current":bool,"dirty":bool,"output":"..."}` |
| `sync.start` | `{"run_id":"...","force":bool}` | `{"run_id":"...","state":"running"}` |
| `sync.stop` | `{"run_id":"..."}` | `{"run_id":"...","state":"stopped"}` |
| `sync.status` | `{}` | `{"sessions":[{"run_id":"...","state":"...","conflict":"..."\|null}]}` |
| `daemon.install` | `{"server":"host:port","repo":"..."}` (`repo` defaults to the linked one) | `{"unit_path":"...","note":"..."}` |
| `daemon.status` | `{}` | `{"installed":bool,"unit_path":"..."}` |
| `forward.watch` | `{"run_id":"<run-id>"}` | Start discovering websites for a running session. |
| `forward.site` | `{"target":"run:<run-id>","port":5173}` | Start or reuse a website forward. Use the returned `local_port` and `scheme` to open it. With `"keep_stopped":true`, refuse a port whose forwarding was turned off instead of turning it on again. |
| `forward.start` | `{"target":"run:<run-id>|terminal","port":1455}` | `{"target":"run:<run-id>|terminal","port":1455,"local_port":1455,"state":"active"}`; idempotent for the same target and port |
| `forward.stop` | `{"target":"run:<run-id>|terminal","port":1455}` | `{"target":"run:<run-id>|terminal","port":1455,"state":"stopped"}` |
| `forward.status` | `{}` | `{"forwards":[{"target":"run:<run-id>|terminal","port":1455,"local_port":1455,"conns":1}]}` sorted by target, then port |
| `update.check` | `{"refresh":bool}` (optional; `true` skips the cached release lookup) | `{"cli":{...},"cli_build":412,"cli_error":"...","server_version":"v1.2.9","server_build":412,"server_behind":bool,"server_error":"...","client_update_required":bool,"min_client_version":"v1.2.9","min_client_build":412,"supervised":bool,"shell_build_error":"...","cli_path":"/usr/local/bin/cloudfield","install_method":"direct"\|"admin-prompt"\|"manual","update_command":"cfd update"\|"cloudfield update","target_version":"v1.3.0","target_build":420,"server_first":bool,"can_self_update":bool,"auto_apply":bool,"auto_blocked":"...","installing":bool,"installed":"v1.3.0","held_update":{"version":"v1.3.0","tab":"...","rebuilding":bool},"updated_to":"v1.3.0"}` (`target_version` empty when there is no release to move to or `server_first` is true; `cli_error` only when the release lookup failed; `server_error` only when the server did not answer; `shell_build_error` only when the last in-app desktop rebuild failed; `cli_path`, `install_method` and `update_command` absent when the binary could not be probed; `update_command` is `cfd update` when the first `cfd` on `PATH` runs this binary, otherwise `cloudfield update`) |
| `update.apply` | `{"auto":bool,"hold":"<tab id>"}` (both optional) | `{"updated":["/usr/local/bin/cloudfield"],"version":"v1.3.0","restarting":bool,"rebuilding":bool,"note":"...","restart_command":"...","held_by":"<tab id>"}` (`restart_command` only when `cloudfield-server` was replaced too; `held_by` only when the restart waits for another tab) |
| `update.status` | `{}` | `{"phase":"packaging","lines_tail":["..."],"error":"..."}` - the desktop-app rebuild `update.apply` started (`error` only when `phase` is `error`) |
| `update.restart` | `{"auto":bool,"tab":"<tab id>"}` (both optional) | `{"restarting":bool}`; ends the hold `update.apply` was given. With `auto` it answers false for a tab that does not hold the restart, in the first 5 seconds, and while another tab has unsent work |
| `update.unsent` | `{"tab":"<tab id>","unsent":bool,"seq":1}` | `{"renew_ms":2000}`; keeps automatic restarts waiting for that tab, for 90 seconds unless it is sent again, which a page does every `renew_ms`. An `unsent: false` with a lower `seq` than the tab's last report is ignored |
| `update.auto` | `{}` reads; `{"enabled":bool}` saves | `{"enabled":bool,"forced_off_by":"CLOUDFIELD_NO_AUTO_UPDATE"}` (`forced_off_by` only when a variable turns automatic updates off) |
| `workspace.selection` | `{}` reads; `{"workspace_id":"..."}` saves; an empty ID clears | `{"workspace_id":"..."}` |

`link.apply` saves the link and swaps the gateway connection in place, so
subsequent API and WebSocket requests use the new server without a restart. An
address this computer already links, whose server no longer signs the
connection in by its tailnet login, refuses it with `cli: ssh handshake with
<host>:2222: ssh: handshake failed: ssh: unable to authenticate, attempted
methods [none], no supported methods remain`, then `a link by address signs in
with your tailnet login alone; to sign in with GitHub instead, run cfd login,
then cfd servers`; sign in with `edge.login` and link it with `edge.link`,
`edge.join` or `edge.claim` instead.

The `edge.*` verbs let the sign-in screen, and Settings › Remote
access, reach a server through an [edge](edge.md) without a terminal. Each does what the command beside it
does, with the same files in the config directory:

| Verb | Command |
| --- | --- |
| `edge.login` | `cfd login` |
| `edge.servers` | `cfd servers` |
| `edge.link` | `cfd link <server id>` |
| `edge.claim` | `cfd link --claim <code>` |
| `edge.join` | `cfd link <join link>`, one attempt |
| `edge.login.cancel` | Ctrl-C while `cfd login` waits |
| `edge.logout` | `cfd logout` |

- `edge` names the edge by its relay origin. Without it a verb uses the one
  edge this machine is signed in to, else the project's edge at the address
  this machine already uses, else `https://edge.cloudfield.ai`. An
  address that is not `https://host[:port]`, or `http://` on loopback,
  answers `-32602`.
- `edge.login` answers once the edge has registered the sign-in. The person
  opens `verification_uri` and confirms `user_code`; the gateway polls the
  edge in the background and `edge.status` reports `pending`, then
  `signed_in` or `failed` with the client's own error. `label` names the
  device on the edge's Devices page and defaults to the host name. A second
  `edge.login` replaces one still pending. The device code the gateway polls
  with and the device token it receives are never in an answer; the token
  goes only to `edge-tokens.json`, mode `0600`.
- `edge.login.cancel` stops the gateway polling the sign-in `edge.login`
  started on that edge and forgets it, so `edge.status` no longer reports
  it and confirming its code later signs nothing in. The sign-in screen's
  **Cancel** calls it.
- `edge.link` and `edge.claim` save the link and swap the gateway connection
  in place, as `link.apply` does; under `cfd gui --server <name>` a link
  to the same server (same address or server id) is saved into that named
  profile, and a link to another server is added as a new named link, called
  `name`, else the server id or address (suffixed `-2`, `-3` when taken), and
  becomes `gui_server`. No existing link changes. When a direct link gains its server ID,
  the gateway moves its clones’ Git remotes to the new host. Linking a
  different server leaves those remotes in place. If a remote update fails,
  the link still succeeds and `remote_error` gives the reason. `server_id` must be a server id, and the
  server's SSH host key is checked against it before anything is sent.
  `edge.claim` checks the host key against the id in the code before it
  sends the code, inside SSH. `addr` is an SSH address tried before the
  edge; a claim never uses it.
- `edge.join` takes an invitation's link, `https://<edge host>/join/<server
  id>/<invitation id>#<secret>` or `cloudfield://join?edge=...&server=...&invitation=...#<secret>`.
  The edge comes from the link, and a malformed one answers `-32602`. It
  checks the host key against the server id in the link before it sends
  the secret, inside SSH, then saves the link as `edge.link` does. A server
  older than this release that still approves each device refuses the
  joining device with `-32002`, `data.refusal.kind` `device-pending` and the
  server's text, and nothing is recorded. `edge.claim` takes the claim code; the
  dashboard turns a pasted or handed claim link into one.
- `edge.logout` revokes the device token at the edge and forgets it, and
  drops a pending `edge.login` for that edge.
- With `{"notices":true}`, an `edge.status` entry carries `retiring` when
  its edge address says it is retiring, or refuses as retired:
  `{"state":"retiring"|"retired","replacement":"https://...","date":"YYYY-MM-DD"}`.
  It is the address's own, unauthenticated word, validated as a canonical
  origin and a real date. The gateway asks every signed-in edge's
  `GET /v1/edge` at once, with no token, waits 2 seconds at most in all, and
  keeps nothing between calls; an edge that does not answer in time, or names
  itself, has no `retiring`. The sign-in in `login` is read before the
  entries, so a sign-in that ends meanwhile still shows as `pending`.
- `edge.logout` at an address that answers `410` naming a replacement deletes
  the token, though the edge did not revoke it. A refusal from such an
  address carries `data.retired: {"replacement":"https://..."}` beside
  `data.refusal`, whose `refusal` is the edge's text.
- Errors carry the client's own message. Not signed in, or an edge refusal
  with a `4xx` status such as a revoked token or a claimed server, answers
  `-32002`. An edge that cannot be reached or answers `5xx` answers
  `-32004`. `edge.link`, `edge.claim` and `edge.join` answer `-32002` for
  any failure of the SSH connection, with the server's refusal text, such
  as a wrong claim code; an invitation that
  names another account is `data.refusal.kind` `join-wrong`. A refusal on the
  edge path, by the server, the edge, or this machine holding no sign-in,
  also carries `data: {"refusal": {"kind": "not-member", ...}}` with
  the kind and fields of `Refused` in `internal/edge/proto/refused.go`; so
  does the `-32004` `server unreachable: ...` answer of `/api/v1/*` and of
  the `/ws/events` subscribe refusal when the gateway's connection to the
  server fails that way. The dashboard reads `kind`, never the message.

The member's devices and edge invitations are control-channel methods, so
the dashboard calls them through `POST /api/v1/<method>` like any other:

- `member.device.list`.
- `member.device.revoke` (`{"device_id":"..."}`).
- `member.invitation.create` and `member.identity.link`, which answer
  `{"invitation":{...},"link":"https://<edge host>/join/<server id>/<invitation id>#<secret>","server_id":"..."}`:
  the link is the only copy of the join secret. `member.identity.link`
  links to the caller's own member or, from a super admin, to the member
  `member_id` names.
- `member.invitation.list`, `member.invitation.revoke`
  (`{"invitation_id":"..."}`), `member.identity.list`
  (`{"member_id":"..."}`), `member.identity.remove`
  (`{"member_id":"...","provider":"github","subject":"..."}`) and
  `server.owner.transfer` (`{"member_id":"..."}`).
- `member.reviewer.link` (`{"member_id":"...","login":"..."}`), admins only,
  binds the edge's [reviewer account](edge.md#reviewer-account) to a member
  who is no admin while `edge-reviewer` is on, and answers the identity
  `{"provider":"reviewer","subject":"<login>","login":"<login>","created_at":"..."}`.
- `member.merge.start` answers `{"code":"XXXX-XXXX-XXXX-XXXX","expires_at":"..."}`,
  shown once. `member.merge.preview` (`{"code":"..."}`), from the other
  sign-in, answers the plan: `minted` and `proposer`, each with `id`,
  `display_name`, `role`, `tailnet_login`, `identities` (`provider`,
  `login`), `devices` (`id`, `label`, `status`), `runs`, `schedules` and
  `settings`; the merged `role`, with
  `role_with_keep_admin` and `keep_admin_required` when one side is an
  admin; `sign_ins`; `choices`, one per `keep_settings_of` with the
  `discarded` settings; and `plan_digest`. It carries no email address,
  device key or agent definition. `member.merge.propose`
  (`{"code":"...","keep_settings_of":"<member id>","plan_digest":"...","discard_ack":true,"keep_admin":bool}`)
  answers the proposal: `id`, `minted_id`, `proposer_id`,
  `keep_settings_of`, `plan_digest`, `expires_at` and `plan`.
  `member.merge.pending` answers `{"proposals":[...]}`, the open ones the
  caller made or is asked to accept, each with its plan recomputed and a
  `refusal` when accepting it would now be refused: a minter's Needs you
  item. `member.merge.accept`
  (`{"proposal_id":"...","plan_digest":"...","keep_admin":bool}`), from the
  minter, answers `{"merge":{...},"member":{...}}` and then closes the
  absorbed member's connections, the caller's included once it has the
  answer; a new connection is the survivor. `member.merge.cancel`
  (`{"proposal_id":"..."}`, or `{}` for all) answers `{"cancelled":n}`.
  `member.list` also carries `merged_into`, which maps each absorbed
  member's id, still named in history, to the member it is now.
  `member.merge.list` answers `{"merges":[...]}`, each with `archive_path`:
  the caller's as survivor, every one for an admin. A refused step answers
  `-32002` with the reason, such as `the members changed since the
  preview; preview again`, and a connector authorized by signing in at the
  edge `-32001`.
- `server.edge`, for any member:
  `{"edge_url":"https://...","server_id":"...","access_policy":"account","owner":{"provider":"github","login":"..."},"connected":bool,"claimed":bool}`;
  `edge_url` is empty with the edge off, `owner` is `null` without one, and
  `claimed` is whether the edge last reported the server claimed.
- `server.edge.claimcode`, for a super admin on a device or a tailnet
  connection: `{"code":"...","expires_at":"..."}`, a claim
  code bound to the caller's own member, for the dashboard to pass straight
  to `edge.claim`.

A device registered, revoked or moved by a merge is published as the
`member.device` event, `{"device_id":"...","status":"...","member_id":"..."}`,
and a merge as `member.merged`, `{"merge_id":"...","survivor_id":"...","absorbed_id":"..."}`,
under the workspace id `server`, which names no workspace, so a server without
workspaces still reports it. `member_id` is the member the device signs in
as. Either event reaches only a member who sees every member it names
(`member.list`), and a device event without `member_id`, such as one for a
device deleted with its GitHub account, only super admins. The shapes are in
`internal/protocol/identity.go` and `internal/protocol/edge.go`, and
[edge.md](edge.md) describes what each does. A workspace grant, revoke or
owner change is also published under `server` as `member.access`,
`{"workspace_id":"...","member_id":"...","action":"granted|revoked|owner"}`,
to the member it changed alone, so a member who just lost the workspace still
receives it.

`workspace.selection` stores only the last selected workspace ID in
`workspace-selection/<hash>.json` beside the CLI's `config.json`. The hash
keys the linked server address and authenticated member ID from `server.info`;
different members and servers keep separate selections. Writes replace the
file atomically with mode `0600`. The gateway token and same-origin checks
apply. The dashboard reads the preference at startup and saves changes in
order, so an ephemeral gateway port does not reset the selection. A deleted
selection falls back to a remaining workspace, or clears when none remain.
An unreadable preference produces a dashboard error toast but does not prevent
the server snapshot from loading.

- `link.repo` honors a `workspace_id` naming the workspace the remote URL
  must carry. Onboarding and workspace repository settings always send the
  selected ID, as do `repo.push` and `repo.fast-forward`; they never rely on
  single-workspace inference. Without it, the API still resolves like
  `cfd link <server-id> --repo <path>`: a single workspace
  resolves implicitly; none or several answers `-32002` (invalid state). Use
  `--workspace <name-or-id>` from the CLI.
- The gateway keeps one current repository per server profile. Linking another
  workspace replaces that current clone, not a hidden per-workspace mapping.
  The UI checks `link.status` before mutations; the gateway verifies that the
  current clone's `cloudfield` remote targets the supplied workspace.
  Linking under `cfd gui --server <name>` saves the repository in that named
  profile without overwriting defaults or siblings. If its saved server
  identity changed or disappeared, restart the GUI before linking.
  Creation and linking responses belong to the initiating form, connection and
  authenticated identity. Closing that form or changing context invalidates
  late UI updates without replaying the mutation. After linking, the dashboard
  reads authoritative `link.status` before showing the connected clone.
- `workspace.mirror.status` requires read access; admitted collaborators and
  viewers can inspect the existing public result without changing a mirror.
  `configure`, `refresh`, `adopt`, and `disable` remain admin-only. `warm`
  is for any member who may launch in the workspace.
  `configure` receives the verified source URL, branch, auth mode, and (for
  generic SSH) the `known_hosts` file contents; the server generates and stores
  any deploy key.
  Results expose source, branch, status, observed/accepted commits, check
  times, and the public key only. **Workspace settings → Repository** calls
  these same methods. **Connect and fetch** configures the source and fetches
  its branch. **Use this commit** accepts the reviewed commit and generation.
  If refresh fails before observing a commit, `status` retains the last observed
  and accepted commits alongside the new status and `last_error`. Sources with no
  observation keep empty commit fields. Retention does not make the source
  fresh or permit an ordinary launch after failure. Reconfiguration clears
  the commit fields; disabling removes mirror metadata.
- A mirrored workspace's base branch is server-owned. `repo.push` and
  `repo.fast-forward` retain their normal local-only behavior, but a direct
  base write against a mirrored policy is rejected; refresh or explicitly
  adopt the mirror candidate instead.
- The repository verbs and the CLI's `pull`, `link --repo` and
  `workspace import` use the clone's `cloudfield` remote. Its SSH push URL
  must name a workspace on the linked server's address or, for an edge link,
  on `<server-id>.edge.cloudfield.invalid`. The SSH user is ignored.
  `link.repo` adds the remote if missing or updates it for this server.
  An explicit link can also repoint a previous server's standard edge URL
  if it is the remote's only URL and there is no separate push URL.
  If an unrelated upstream uses the name, the link fails and explains how
  to rename that remote. The `remote` field in `link.repo` and `repo.push`
  names the remote used. `cfd edge` moves it when it still points to the
  old address.
- `repo.push` seeds the workspace. It first asks the `cloudfield` remote for
  its copy of `<base>` with `git ls-remote --heads`, where `<base>` is that
  workspace's base branch. Only when the remote answers a tip does it fetch
  that branch into `refs/remotes/cloudfield/<base>` and compare the two; on a
  fresh workspace no fetch runs at all. `state` reports one of four
  findings:
  - `pushed` - the workspace had no such branch, or the local branch was
    ahead. The push ran.
  - `up-to-date` - both tips are the same commit. Nothing was pushed.
  - `behind` - the workspace is ahead of the clone. Nothing was pushed;
    `repo.fast-forward` catches the clone up.
  - `diverged` - both moved on. Nothing was pushed, nothing forced.
- Another member can advance the workspace branch in the window between the
  compare and the push, and git then rejects the push as a non-fast-forward.
  `repo.push` compares once more and answers `behind` or `diverged` from
  that second compare; `output` carries git's rejection and the second
  compare's fetch. When the second compare does not explain the rejection -
  it answers `missing`, `same`, or `ahead` - the push failure stands as
  `-32603`, because nothing landed and no `state` may suggest otherwise.
- `local_commit` and `workspace_commit` are the two branch tips as full
  40-hex commit ids, `workspace_commit` the empty string when the workspace
  has no such branch yet. `ahead` and `behind` count the local branch's
  commits relative to the workspace branch, measured before any push. Both
  are 0 unless the workspace already carried the branch and the two tips
  differ, so `pushed` on a fresh workspace and `up-to-date` always report 0
  and 0. `output` is everything git printed: the fetch when one ran, plus
  the push when one ran.
- The push itself is one
  `git push --no-follow-tags -u cloudfield refs/heads/<base>:refs/heads/<base>`
  in the linked repository. The same sole-workspace rule as `link.repo`
  applies when `workspace_id` is omitted; unlike `link.repo`, a
  `workspace_id` no workspace carries is refused. The refspec is fully
  qualified so the push carries that one branch and nothing else: no force,
  no second ref, and no tags even where `push.followTags` is set.
- `repo.push` refuses with `-32002` (invalid state), naming the next step,
  when the repository has no commits, has no local branch named `<base>`
  (the message names the branch that is checked out instead), has no
  `cloudfield` remote for this server, or has that remote
  pointing at a different workspace than the one asked for - the branch
  would come from one workspace and the objects would land in another. A
  failed `ls-remote`, fetch or push answers `-32603` carrying git's own
  output: an unreachable server or a key git could not use fails the
  compare before any push, and a push the server rejected for branch
  protection fails after it. The one push failure that is not an error is
  the non-fast-forward rejection above.
- `repo.fast-forward` resolves the `behind` state: it compares exactly as
  `repo.push` does, then advances the local branch to the workspace's tip.
  Fast-forward only - it writes no merge commit and never rewrites commits
  already on the local branch. `commit` is the local branch tip afterwards,
  as a full 40-hex commit id.
- The branch keeps whatever tracking remote it already had. A member's
  `<base>` usually tracks their own remote, and a catch-up that repointed it at
  the workspace would redirect their next `git pull`; only session branches
  `pull` creates track `cloudfield`.
- Another branch checked out does not stop it: exactly as `pull` does, it
  updates the branch ref and leaves the working tree alone. When `<base>` is
  the checked-out branch, git fast-forwards it in place and refuses when
  that would overwrite an uncommitted change, in git's own words
  (`Your local changes to the following files would be overwritten by
  merge`). `current` reports whether the checkout is on that branch and
  `dirty` reports uncommitted changes afterwards.
- A `<base>` checked out in one of the repository's linked worktrees is
  refused instead, with `-32002`: git will not move a branch from outside
  the worktree holding it, and no other worktree is ever written to. The
  message names that worktree and the
  `git -C <worktree> merge --ff-only cloudfield/<base>` that catches it up
  there. `pull` refuses a session branch held by another worktree the same way.
- `repo.fast-forward` refuses with `-32002` (invalid state) on the same
  local preconditions as `repo.push`, and in every state but `behind`,
  naming what to do instead: the workspace has no branch named `<base>` yet
  and it is pushed instead; `<base>` already matches the workspace and there
  is nothing to fast-forward; `<base>` is ahead of the workspace and it is
  pushed instead; or both sides moved on, so no fast-forward is possible and
  the member rebases onto `cloudfield/<base>` or merges it, then pushes.
  A local branch move git itself refused, most often that uncommitted
  change, answers `-32002` too, carrying git's message, because the member
  fixes it in their own repository. Only a failed fetch - an unreachable
  server, a key git could not use - answers `-32603`.
- Every git command that dials a remote is bounded at ten minutes and runs
  with `GIT_TERMINAL_PROMPT=0`, so git cannot block on its own credential
  prompt. The bound covers the compare and the push separately, so a
  `repo.push` that compares and then pushes can take twenty minutes;
  `repo.fast-forward` bounds its compare at ten and finishes locally. The
  bound does not reach `ssh`: a passphrase-protected key with no agent still
  waits on ssh's own prompt until the ten minutes are up. Load the key into an
  agent before pushing or fast-forwarding from the dashboard.
- `pull` fetches the session branch, fast-forwards it when it is checked out, and
  otherwise creates or updates the local branch without switching branches.
  `current` reports whether the checkout is on that branch and `dirty` reports
  uncommitted changes after the operation. `pull.switch` refuses a dirty
  checkout and switches to the pulled branch when it is clean.
- `pull` answers `-32002` (invalid state) for a branch move the member
  fixes in their own repository, the session branch held by another worktree
  above being the one such state, and `-32603` for anything else git ran
  and lost. Both carry git's own words.
- A gateway started with `CLOUDFIELD_PACKAGED` set, as the Android app does with
  `Android app`, is part of an app that installs its own updates and has no git
  checkout or service manager. It leaves out `daemon.install`,
  `daemon.status`, `git.identity`, `link.repo`, `pull`,
  `pull.switch`, `repo.fast-forward`, `repo.push`, `sync.start`,
  `sync.status` and `sync.stop` from `local`, and all `forward.*` verbs
  too: a forward listens on `127.0.0.1`,
  which every app on a phone can reach. `update.check` still reports the
  newest release, with `packaged` set, `can_self_update` false and no
  `asset`, so the dashboard can say an update exists, and `cfd update
  --check --json` prints the same check for the app's own banner.
  `update.apply` refuses from the configuration, before any lookup, and
  `cfd update` without `--check` refuses likewise, both with `this
  cloudfield is part of the Android app, which installs its updates; update
  the Android app instead`: the APK is the update unit, and the sidecar never replaces
  its own binary.
- On Android the CLI reads `CLOUDFIELD_RESOLV_CONF`, a resolv.conf path, only when
  `/etc/resolv.conf` is absent; the app writes the phone's DNS servers there.
- `pull`, `pull.switch`, `repo.push`, `repo.fast-forward`, `sync.start`, and
  `sync.stop` refuse with `-32002` when no repo is linked.
- A sync session's states are `starting` (the overlay is dialing the session
  worktree), `running`, `stopped`, `conflict` (with the conflict text in
  `conflict`), and `error`. A conflict is also reported to the server as a
  `sync.conflict` call so both affected members see the event;
  `sync.stop` dismisses a standing conflict.
- `update.check` answers the release check `cfd update --check --json`
  prints, under `cli`, beside the linked server's version. Its fields are
  `version`, `commit`, `latest`, `update_available`, `asset`, `release_url`,
  `dev`, `disabled`, `can_self_update`, `packaged` and `checked_at`. `latest` is the newest release on the
  channel the default linked server follows, which the gateway reads from
  `server.update_status` at most every 10 minutes. The gateway resolves the latest
  release at most once an hour and serves the cached answer in between, so
  a page load never costs a request to GitHub. `refresh: true` skips the
  cache and dials, and the answer it resolves replaces the cached one; the
  dashboard sets it on the read behind the Update button, which names the
  release about to be installed, and on every **Check for updates…**. A refresh that cannot reach GitHub reports
  `cli_error`, `check for releases: <the lookup's own message>`, rather
  than the cached answer, and it leaves any cached success in place. The
  verb still answers 200, with `cli` holding only this build's own fields,
  so the server half shows during a GitHub outage.
  `client_update_required` is true when the server's `min_client_version`
  is newer than this CLI, which means the server refuses it with `-32005`:
  by `min_client_build` when the server and this CLI both carry a build,
  else by version. `cli_build`, `server_build`, `min_client_build` and
  `target_build`, with their `*_hotfix`, are the signed build numbers of
  those releases, absent for build 0 and for a target whose build this CLI
  does not know.
  It is false when the server does not answer, or when either version is
  not a release. A failed lookup is cached for five minutes, so an
  offline machine is not re-dialed every time a page loads or a window
  comes back. Lookups are numbered, so one that started earlier never
  replaces the cached answer of one that started later: two straddling a
  release would otherwise leave the superseded tag cached for the hour.
  Those two are the verb's only errors, plus `-32602` for a `refresh` that
  is not a boolean. `server_behind` compares the linked server's version
  with that same latest release; `supervised` reports
  whether this gateway was started by the desktop shell
  (`cfd gui --json`), which is what decides whether `update.apply` may
  restart it. `shell_build_error`
  is present only when the last in-app desktop rebuild failed, and carries
  that build's own error. `target_version` is the release this CLI should
  move to, so the dashboard can name it before the click: the linked
  server's release (`server_version` without a `git describe` tail) when it
  is a release tag newer than this CLI, otherwise `latest` when that is
  newer, otherwise empty. It is empty too for a dev build and with
  `CLOUDFIELD_NO_UPDATE_CHECK` set. `can_self_update` is true when
  `update.apply` can install it here; it is false for a dev build and with `CLOUDFIELD_PACKAGED` set, where `target_version` is still
  reported so the client can link its release page. `server_first` is true
  when the linked server runs a release older than the target, this member
  is an admin, and `server.update_status` reports the server `capable` of
  updating itself: `target_version` is then empty and `update.apply`
  refuses with `-32002` and `update the server first: cloudfield server
  update`, the rule `cfd update` applies.
- `auto_apply` is true when a dashboard may call `update.apply` with `auto`,
  without a click: the server answers and refuses this client,
  `install_method` is `direct`, the CLI may update itself, and this release was not tried
  automatically before. `auto_blocked` is the reason where this computer
  stops it, such as a CLI directory others can write, or says that this
  release was already tried, when that try failed. `installing` is true while
  any gateway on this computer runs the automatic update, and `installed`
  names the release one left on disk for this CLI's next start. An `auto` install takes
  only the server's release, on the CLI's own channel, and starts the
  download before it replaces the CLI. The gateway first records the release
  as tried in `auto-update.json`, beside `config.json`, so a failed one waits
  for **Update now**, and a second gateway on the computer does not repeat it.
- Every `update.apply` reads the CLI on disk first, under the lock `cfd
  update` takes. When another process already installed one as new, that one
  stays and `version` names it. A newer-looking CLI whose release cannot be
  read is not replaced: the call fails with that error. One that does not
  start is replaced.
- `held_update` is an installed update whose restart waits for `tab`, the
  `hold` of the `update.apply` that installed it. `rebuilding` is false once
  only the restart is left. A reloaded page finds its update there; another
  tab offers the restart but never does it by itself. `updated_to` is this
  CLI's own version, in the first answer after an `update.apply` with `hold`
  installed it, unless the desktop app failed to build.
- `update.auto` reads and saves `auto_update` in `config.json`, the setting
  `cfd update --auto` saves; **Settings > This computer** shows it as
  **Update automatically**. `CLOUDFIELD_NO_AUTO_UPDATE` and
  `CLOUDFIELD_NO_UPDATE_CHECK` turn it off whatever was saved. A packaged
  gateway has no such verb. Saving needs a linked server.
- `cli_path` is the binary `update.apply` would replace, symlinks resolved,
  and `install_method` how: `direct` when its directory is writable by this
  user, so the swap just happens; `admin-prompt` when it is not and the
  administrator dialog can install there, so the click opens it; `manual`
  when the gateway cannot replace it from here, and the banner shows the
  command instead. `admin-prompt` needs all four of: the directory is not
  writable by this user; the directory and every directory above it up to
  `/` is owned by root, is not a symlink, has no group or other write bit,
  and carries no access control list (`ls -ld` shows one as a trailing `+`
  in the mode column); this is macOS; and there is a GUI session
  (`/bin/launchctl managername` answers `Aqua`). Anything else is `manual`:
  Linux, Windows, a gateway started over SSH, or a directory that is not
  root's alone, such as one user's Homebrew `/usr/local/bin` (Intel) used
  from another account, or a root-owned bin directory under a user's home
  (`sudo` installed into `~/.local/bin`). The root-only rule is what the
  privileged command relies on: root stages a temp file in that directory
  by name and renames it over the binary by path, so any account that can
  write the directory, or swap a directory above it for a symlink, could
  redirect root's copy, `chmod` and rename between its steps. `sudo cloudfield
  update` has no such gap: it stages with `O_EXCL` and renames its own
  inode, which a fixed shell command cannot. The gateway probes on every
  call by creating and removing one temp file in that directory,
  then the ownership and session checks, the same test `update.apply`
  runs, so the promise and the behavior cannot drift and a reinstall or a
  `chown` shows on the next check; only the release lookup is cached. Both
  fields are absent when the probe itself fails; the click then reports
  that error.
- A `server.info` call that fails costs the server half only: the answer
  still carries `cli`, with an empty `server_version`, `server_behind`
  false, and the backend's own message in `server_error`. The CLI half is
  about a binary on this machine and has nothing to do with the SSH hop, so
  a server outage must not take the CLI update prompt down with it.
- `update.apply` takes the one-install-at-a-time slot before anything else,
  so a second click pays for no lookup, then resolves the latest release
  fresh - never from the cached answer, so a click installs what is newest
  at that moment rather than what was newest when the banner was drawn -
  and asks the linked server for its version. It installs `target_version`
  as `update.check` defines it: a server ahead of this CLI decides the
  release, so the client matches its server, as `cfd update --version
  <server release>` would, even when GitHub's latest is older (it skips
  prereleases and can lag a publish). A failed lookup is the call's error
  unless the server named the target; no cached tag stands in for it. It
  then runs the swap `cfd update` runs, on the `cloudfield` binary this gateway
  is served from - and `cloudfield-server` beside it on a Linux server host, in
  which case `restart_command` carries the `sudo systemctl restart
  cloudfield-server` the command prints,
  because the running server keeps the old code
  until its unit restarts. On a supervised gateway it answers
  `restarting: true`; started from a terminal it answers
  `restarting: false` and a note telling the user to rerun `cloudfield gui`. It
  never updates a *remote* server: the dashboard has no authority there,
  and the server banner names the commands to run on that host instead. A
  second `update.apply` for a release this gateway process already
  installed does not download or prompt again: the binary is already on
  disk, so the answer picks up after the swap. Both that guard and the
  desktop-app rebuild key on the tag this call resolved, so a newer release
  that shipped in between is installed and rebuilt rather than skipped.
  When this release's rebuild already finished in this process, no second
  rebuild starts: it answers `rebuilding: false` with the note `the desktop
  app was rebuilt; restart it to use the new version`, and a supervised
  gateway does not exit again. One build runs at a time, so a newer release
  arriving while an older one is still building has no build of its own
  yet: that answers `rebuilding: false` with the note `a rebuild of an
  earlier release is still running; rerun the update once it finishes`.
- This process never gains privileges. Where the binary's directory is
  writable (`install_method: "direct"`) the release is downloaded, verified
  against `checksums.txt`, staged beside the binary and renamed over it,
  exactly as the command does. On macOS with a directory this account
  cannot write (`admin-prompt`) the route is longer, and its one privileged
  step runs outside this process:

  1. It downloads and verifies the release as the user into a private
     staging directory, `<user cache>/cloudfield/update`
     (`~/Library/Caches/cloudfield/update`), created `0700` and refused when
     something else is there - a symlink, another user's directory -
     because root will read from it.
  2. It runs `/usr/bin/osascript -e 'do shell script "<command>" with
     prompt "<text>" with administrator privileges'`, which shows macOS's
     standard administrator dialog: titled `osascript`, Cloudfield's text
     beneath it (`Cloudfield wants to replace /usr/local/bin/cloudfield with Cloudfield
     v1.3.0. macOS shows this request as osascript, the tool Cloudfield asks
     through. Cloudfield never sees your password.`), and the system's own
     last line, "Touch ID or enter your password to allow this." The
     password or Touch ID match goes to macOS's authorization service;
     nothing is stored, piped, or logged by Cloudfield. Root runs one fixed
     `sh` command made of
     system tools - a `0600` temp file in the destination directory, a
     copy, a SHA-256 check against the digest baked into the command text,
     `chmod 0755`, `mv -f` - with the environment
     `PATH=/usr/bin:/bin:/usr/sbin:/sbin`, `LANG=C`, `HOME`, and `/` as its
     working directory.
  3. It re-checks the installed file as the user - a regular file, mode
     `0755`, root-owned, hashing to the release digest - before rebuilding
     the desktop app or exiting.

  The digest is checked three times: on the download by the user, on the
  root-owned copy by root, on the installed file by the user. Linux and
  Windows are unchanged in kind; the only Linux-visible change is that the
  banner shows `sudo` and `update_command` before the click instead of a button
  that fails. On Windows the banner shows `update_command` with "run it from an
  elevated terminal (Run as administrator), or reinstall"; there is no sudo.
- The call waits on the request context only: there is no dialog timeout,
  because a native authorization dialog has none, and a request that closed
  under the user would leave the dialog on screen with the password
  authorizing nothing. Closing the tab or the app cancels the request; a
  dialog already on screen may stay until dismissed, and the password then
  authorizes nothing. One install runs at a time per gateway.
- The binary swap is synchronous; the desktop-app rebuild that follows it
  is not. When an app is installed for this account, `update.apply` spawns
  `<the new cloudfield> gui build --json` in the background, answers
  `rebuilding: true`, and the dashboard polls `update.status` for progress.
  The new binary runs the build because the Electron shell sources ship
  inside it - the process answering this call is the one being replaced. A
  machine with no app installed answers `rebuilding: false` and builds
  nothing. One build runs at a time: a second `update.apply` while one is
  still going answers `rebuilding: true` with the note `a rebuild of the
  desktop app is already running`, and starts nothing - and, critically,
  does not exit a supervised gateway, which would drop the shell back into
  the old app mid-swap. The build child belongs to the gateway: closing the
  gateway kills it rather than leaving it downloading Node and swapping the
  app directory on its own.
- `update.status` reports that rebuild: `phase` is `idle` before any
  rebuild has run in this process, then the `gui build --json` phases
  (`downloading` for the prebuilt app; `unpacking`, `fetching
  node`, `installing dependencies`, `packaging` for a build from source;
  then `installing`), then `done` or `error`. `lines_tail` carries the last 20
  lines of the build's own output, and `error` the build's own message. A
  gateway that comes up after a rebuild answers `idle`: the build belonged
  to the process that exited.
- A supervised gateway exits only once the rebuild ends: **75** on success,
  so the shell relaunches onto the new app, and **0** on failure, so the
  shell respawns the sidecar on the new CLI. On Windows the rebuild only
  *stages* the app (`cfd gui build --json --stage` downloads or builds it
  into `<user cache>/cloudfield/desktop-build/staged-app` and installs nothing),
  because the app directory cannot be renamed while the shell runs and the
  gateway dies with the shell. The gateway then starts the updated CLI as a
  detached helper, `cfd gui build --staged --after-exit <shell pid>,<gateway pid>`
  (`DETACHED_PROCESS`, no `powershell.exe` or `cmd.exe`, working directory
the temp directory so it never holds the app directory open), and exits
**76**.
  The helper waits for both processes by handle, for at most a minute; ends
  the `cloudfield-daemon` Scheduled Task if it is running (`schtasks /End` does not
  trigger the task's restart-on-failure); swaps the app in with the same
  rename-and-roll-back install as `cfd gui build`; starts the task again
  with `schtasks /Run`; and starts the app. If a step fails, the helper leaves the old app in place, starts it,
  and writes the error to `last-error.txt`, so the next dashboard shows it as
  `shell_build_error`. If the helper itself cannot start, the gateway
  records that and exits **0**, leaving the old app running. A failed build is also written
  to `<user cache>/cloudfield/desktop-build/last-error.txt`, which the next
  gateway's `update.check` returns as `shell_build_error` so the dashboard
  can show what went wrong; the next successful `cfd gui build` removes
  it. After `update.apply` with `hold`, a supervised gateway does its last
  step, the Windows helper included, only when `update.restart` is called;
  called during the rebuild, the restart follows the build. A build that
  fails, or cannot start, ends the hold with no restart, and `update.status`
  keeps its error. An `auto` call that finds another tab's hold changes
  nothing and names that tab in `held_by`. A later
  `update.apply` with no `hold` ends an earlier one. If you quit the
  Windows app while its restart is held, the staged app is not installed,
  and the next start says the desktop app is out of date. An *unsupervised* gateway never exits: it rebuilds the app and the
  note tells the user to restart it.
- `update.apply` errors, each carrying the underlying message verbatim:
  - `-32001` (denied, 403): the user cancelled the dialog, or macOS refused
    the password and gave up. `nothing was changed: administrator access was
    not granted: ... execution error: User canceled. (-128)` - the tail is
    osascript's own line, where `...` is its position prefix, which varies;
    the gateway reads only the trailing number. The banner shows it muted
    as *Update cancelled, nothing was changed.* and the button comes back.
  - `-32002` (invalid state, 409): a directory this account cannot write
    and no dialog to install through - Linux, or a macOS gateway with no
    GUI session (started over SSH), which `update.check` already reported
    as `manual`: the same refusal the command prints, ending in ``re-run as
    `sudo cfd update` ``, before anything is downloaded. If osascript
    still reports no session at launch time, ``no GUI session to show the
    macOS authorization dialog in: ... (-1713); run `sudo cloudfield update` in
    a terminal on this Mac``. Both messages use the command reported by
    `update.check` after `sudo`. Also a dev build, `CLOUDFIELD_NO_UPDATE_CHECK`
    set, Windows, and nothing to install: `already on <latest>, the newest
    release` when neither the server nor the latest release is ahead of
    this build (downloading it over itself would report success for work
    that changed nothing, and restart the app for nothing), or `no signed
    release is published yet; this cloudfield stays on <version>` when no
    release has a signed manifest and the server names none.
  - `-32003` (conflict, 409): `a release lookup or install is already
    running in this gateway` - a second click from another tab while the dialog is up.
  - `-32004` (unavailable, 503): everything else, carrying the real
    message after an `install <tag>: ` prefix - a download or checksum
    error, osascript failing to start, root's checksum check failing
    (`install v1.3.0: replace /usr/local/bin/cloudfield: osascript: ...
    execution error: copied binary does not match the release checksum
    (65)`, with the same `...` position prefix as above), or
    the post-install check failing (`install v1.3.0: installed
    /usr/local/bin/cloudfield does not match the release checksum; do not run
    it`). A release lookup that fails answers the same code with the
    transport's own error after `check for releases: `.

## WebSockets

Cross-origin WebSocket handshakes are rejected; the SPA is served from the
same origin as the API. On `cfd gui`, each handshake carries the
per-process token as `Authorization: Bearer` or `?token=` - browsers cannot set
headers on a WebSocket handshake. A missing or stale local token is refused
with `401` before the upgrade, so it never becomes a socket; the dashboard's
capabilities probe catches that case ahead of the stream. The server gateway
carries no token: WhoIs identifies the request's source address instead.

Both transports reconnect on a jittered backoff that caps at 30 seconds, and
reopen immediately - backoff reset - when the browser fires
`visibilitychange` (visible) or `online`. A phone freezes a background tab's
timers, so without those two events a tab returning from the pocket would sit
out the rest of a 30-second wait. The events stream also treats a watchdog tick
more than 15 seconds late, a `pageshow`, and a settled `navigator.connection`
`change` as those two events.
A foreground return leaves a socket that is
still there alone; `online` replaces it whatever state it reached, because a
network switch leaves even an acknowledged socket half open, with the browser
still reporting it as connected and no close ever arriving on the client side.
If an attach is still inside its bootstrap boundary when `online` fires, the
client cancels that parser and drain with an explicit cancellation signal,
clears the partial operations, and drops the socket while keeping the terminal
hidden. The replacement attach starts a fresh hidden bootstrap; the incomplete
prefix is never revealed. For a dashboard session attach the replacement is a
compact current-screen snapshot captured without scanning the retained raw
archive. If the replacement is finally refused, the client settles the
bootstrap gate before showing the server's error. An attach the gateway
refused, one parked on a `session ended` close, and a session still waiting for
its PTY are not reopened by either event.

Every live socket - `events`, `attach`, `acp`, and `terminal` - is pinged by the
server every **30 seconds** and closed when the pong does not arrive within
**60**. The server's own HTTPS dashboard sends these pings from the server,
and a starved server reads the pong late; `cfd gui` pings from your
machine. A client that
changed networks or went to sleep leaves a half-open connection that reads as
live on both ends; the ping is what releases the PTY client it was holding,
whose geometry may be clamping every other viewer. The SPA reconnects on its
normal path.

### `GET /ws/events`

Same subscription semantics as the shared event-stream subsystem, so a client
that lost its socket resumes without gaps.

1. Client sends one **text** frame: a `SubscribeRequest`. The header must
   arrive within 10 seconds or the socket is closed; frames sent after it
   are discarded, so an application-level keepalive does not tear the
   stream down.

   ```json
   {"workspace_id":"","run_id":"","types":[],"replay":true,"after_seq":412}
   ```

2. Server answers one **text** frame: `{"ok":true}`, or
   `{"ok":false,"code":-32004,"error":"..."}` followed by a close.
3. Server then streams one **text** frame per event, each a `protocol.Event`:

   ```json
   {"id":"evt_01H...","seq":413,"time":"2026-08-14T10:00:00.123456Z",
    "workspace_id":"ws_...","run_id":"run_...","actor_id":"mem_...",
    "type":"run.status","payload":{...}}
   ```

Reconnect contract: track the highest `seq` you have seen and resubscribe
with `"replay":true,"after_seq":<last seq>`. When the event stream ends for any
reason - a dropped connection, a server restart, or a per-client buffer
overflow - the socket closes with code **1012** (service restart), reason
`event stream ended; resubscribe with after_seq`. That close is the signal to
resubscribe from your last `seq`, not an error to surface; the replay recovers
anything dropped.

### Assistant notices

When a member's [assistant](assistant.md#notifications) launches or messages a
session, the server publishes `assistant.notice` as the session finishes or needs the
member. The envelope carries the session's `workspace_id` and `run_id`, and the
member as `actor_id`. It is private: the server sends it, on the stream and in
`workspace.timeline`, only to the member in `member_id`.

```json
{"type":"assistant.notice","payload":{"member_id":"mem_...","run_id":"run_...",
 "kind":"needs_input","title":"Session \"Fix flaky login test\" needs your input",
 "body":"Question: Which database should the test use?"}}
```

`kind` is `finished`, `needs_input` or `needs_attention`. A notice about no
session, such as the one of a sign-ins export or import, has no `run_id` and
`kind` `needs_attention`.
The event is published once per announced state.

### Mention events

`room.mention` tells a member that their unseen
[mentions](#mention-a-teammate) changed: one was made or seen, or its message
was completed, deleted or taken back. It is private to the member in
`member_id` and names no session or message, so read `attention.list` again.

```json
{"type":"room.mention","payload":{"member_id":"mem_..."}}
```

### Branch and pull request events

These tell a client what to re-read; none carries the full state.

- `git.branch`: a session branch moved in the workspace repository, by a
  publish from the session's checkout or a push. `previous` is the tip before
  (empty for a new branch); `forced` is true when `previous` is not an
  ancestor of `commit`, so the branch was rebased, reset or amended, and
  false when Git could not tell.
  Re-read `run.git.log`.

  ```json
  {"type":"git.branch","run_id":"run_...","payload":{"workspace_id":"ws_...",
   "branch":"cloudfield/fix-login-redirect","commit":"<sha>","previous":"<sha>","forced":false}}
  ```

- `git.branch.renamed`: the session's branch took another name, the one its
  agent gave or the server's at the end of the first turn
  ([Name the session branch](coordination.md#name-the-session-branch)).
  Re-read the session.

  ```json
  {"type":"git.branch.renamed","run_id":"run_...","payload":{"from":"cloudfield/add-a-health-check",
   "to":"cloudfield/fix-login-redirect"}}
  ```

- `run.pr`: a pull request recorded for the session was opened through
  `run.pr.create` or found as one its agent opened with `gh`, or a
  `run.pr.status`, `run.pr.feedback`, `run.pr.merge`, pull request watch or
  that search found its state, `merged_at`, title, draft state or branches
  changed. A watch's reused read older than the record counts only for a
  merge.
  A read that changes nothing, and a pull
  request the session has no record of, publish nothing. `merged_at` is present
  once GitHub reports the merge. Re-read `run.pr.feedback`.

  ```json
  {"type":"run.pr","run_id":"run_...","payload":{"run_id":"run_...","number":128,
   "url":"https://github.com/owner/name/pull/128","state":"merged",
   "merged_at":"2026-10-20T01:02:03Z"}}
  ```

### `GET /ws/attach/<run_id>`

PTY attach. Output is binary; JSON text frames carry the header, input,
resize, control, geometry, and acknowledgements.

1. Client sends one **text** header frame (the session comes from the path). The
   header must arrive within 10 seconds or the socket closes. A dashboard session
   terminal sends the interactive header:

   ```json
   {
     "write":true,"screen":true,"interactive":true,
     "cols":120,"rows":40,"control_session_id":"tab-7"
   }
   ```
   `screen:true` requests a compact current-screen bootstrap: viewport,
   cursor, terminal modes, colours, alternate buffer, and at most 200
   scrollback rows, not the raw transcript. A live session serializes this
   state in memory at the same output boundary returned by the ack; opening the
   terminal does not scan durable history. Screen dimensions and the server's
   snapshot store are capped at 4,096 rows, 4,096 columns, and 1,048,576 cells.
   The dashboard's xterm independently requests up to 5,000 live-scrollback
   rows and reduces that count as needed to keep its normal and alternate
   buffers within 1,000,000 cells. A finished session whose compact checkpoint is
   temporarily unavailable falls back to at most 1 MiB of recent output while
   checkpoint repair proceeds separately. It never falls through to a complete
   archive replay. `screen:true` is the dashboard session default.
   `screen:false` deliberately selects the retained raw transcript stream for
   compatibility clients such as the CLI; the dashboard does not request it.
   `interactive:true` opts into same-stream acknowledged control frames and is
   the dashboard session default. Shell and CLI attachments do not gain this
   browser control protocol merely by using the attach endpoint.

   An already-mounted dashboard surface deliberately reopening while its
   parsed screen remains valid may send its settled `cursor` and the nonempty
   `resume_id` from the same PTY incarnation:

   ```json
   {
     "write":true,"screen":true,"interactive":true,
     "resume":true,"cursor":4120,"resume_id":"pty-incarnation-7",
     "cols":120,"rows":40,"control_session_id":"tab-7",
     "control_generation":8
   }
   ```

   A valid same-incarnation resume sends only bytes still present in the
   bounded in-memory replay ring and keeps the parsed screen; it never reads
   the transcript to reconstruct a gap. If the cursor, ring, geometry, or
   incarnation cannot serve that gap, the ack says `"resumed":false` and the
   server sends a compact current-screen bootstrap instead. The dashboard
   replaces that hidden surface; it does not replay the retained raw archive.
   A finished session with `screen:true` likewise supplies bounded current/recent
   state read-only. Non-dashboard compatibility consumers may request the
   complete raw archive through `GET` or the legacy form `POST` at
   `/api/runs/<run_id>/terminal-history` instead.

   `follow` remains available for a viewer that must render the session at its
   acknowledged size without imposing local geometry. `cols` and `rows` do
   not override a live or recorded screen's geometry.

   Geometry `follow` is independent of viewport follow-bottom state. Live
   xterm follows output at the bottom; upward reading in the dashboard session
   pane switches to a static, virtualized surface with its own row/pixel
   anchor. Compact bootstrap and live geometry changes do not overwrite that
   saved presentation. For xterm's own structural replay or column reflow,
   viewport restoration remains conditional on a current operation, no newer
   user scroll and the same normal/alternate buffer. On a phone the live pane
   pans horizontally across the acknowledged grid, while the history surface
   owns scrolling during reading; neither adds a competing vertical scroller.
   Ordinary alternate-screen gestures remain application input; `Shift+PageUp`
   is the dashboard's explicit archive gesture, not a protocol operation.

2. Server answers one **text** ack:

   ```json
   {
     "ok":true,"framed":true,"cols":120,"rows":40,
     "replay":4096,"cursor":4120,"resume_id":"pty-incarnation-7",
     "resumed":false,"has_control":true,"control_generation":8
   }
   ```

   A refusal is `{"ok":false,"code":-32001,"error":"..."}` followed by a
   close. `replay` is the exact number of binary bootstrap bytes before live
   output; with `screen:true` those bytes are the bounded compact snapshot,
   while `screen:false` uses the retained raw replay. A binary frame may straddle
   that boundary. The ack's geometry is the captured screen's size, not an
   echo of the header. Successful live attaches return a nonempty
   `resume_id`; finished transcript-only snapshots have no live incarnation.
   The dashboard keeps the surface hidden while it parses framed records and
   serializes xterm writes. User input and terminal-generated replies stay
   muted through the final replay write callback. That callback opens input;
   the surface remains hidden for two paint turns and until structural viewport
   restoration settles, and is revealed only afterward.

   The backend's ordered terminal stream uses binary records on the SSH
   subsystem: an `o` byte and four-byte big-endian payload length precede each
   output record, a `g` byte plus two four-byte dimensions carry geometry, and
   a `c` byte plus a four-byte length carries one JSON control record. At the
   webgate boundary those records are decoded and stripped: output payloads are
   sent to the browser as binary WebSocket messages, while geometry and control
   records become JSON text messages. The server-hosted gateway performs the same
   translation without the SSH hop, so the browser never receives `o`/`g`/`c`
   record headers.
   Replay counts exclude the backend record headers. The browser never allocates
   a transcript-sized buffer from `replay`; it processes frame-sized records in
   wire order and follows the visibility, input, and viewport ordering above.
   Client frames are capped at 64 KiB; the SPA splits larger input in ordered frames.

   A write attach requires **steer** permission and otherwise refuses with
   `-32001`; an unknown session is `-32000`. A `queued`, `provisioning`, or
   `running` session without a session is `-32004` rather than a held socket.
   A finished session remains readable through its snapshot or raw replay,
   depending on `screen`.

3. Server then streams terminal output as **binary** frames. For framed
   dashboard output, live bytes begin after the ack-declared bootstrap
   boundary. Raw clients consume the same boundary without dashboard parsing.

4. Client sends **text** frames:

   ```json
   {"type":"input","data":"ls -la\r","control_generation":8}
   {"type":"resize","cols":132,"rows":50}
   {"type":"control","request_id":17,"write":true}
   {"type":"control","request_id":18,"write":false,"control_generation":8}
   {"type":"takeover","request_id":19,"action":"start",
    "takeover_id":"3c108774-c2e6-40e0-af51-2825ca226135"}
   {"type":"takeover","request_id":20,"action":"confirm",
    "takeover_id":"3c108774-c2e6-40e0-af51-2825ca226135"}
   ```

   `control` changes the lease on this same WebSocket; it does not reconnect
   or replay. An occupied primary terminal uses the timed `takeover` exchange
   below, not an immediate forced acquisition. Interactive `takeover:true`
   is accepted only for reconnect replacement of the exact authenticated
   member, session, and nonzero `control_generation`; it cannot displace
   another session. Raw legacy attaches keep their existing explicit takeover
   behavior. Include the current `control_generation` for release and input.
   Read-only input is ignored and stale input never reaches the PTY.

   Takeover actions share the attach's increasing `request_id` sequence with
   ordinary control requests. `start` supplies a fresh UUID `takeover_id` and
   snapshots the occupied holder. The server refuses unoccupied or already-owned
   targets, concurrent requests, and requesters without current Steer authority.
   Disconnected holders and interactive holders still awaiting their control
   acknowledgement are also refused.
   Three seconds after `start`, the exact requesting attachment sends
   `confirm` with the same ID. Early or foreign confirms are refused. Nothing
   is granted without confirmation, even if the hold deadline has passed.
   The dashboard sends `cancel` from **Cancel** or Escape in either phase, and
   when the requester leaves the session.

   Confirmation starts a seven-second server-timed review. The targeted holder
   sends `accept` or `deny` with the same takeover ID and its exact
   `control_generation`. Only that authenticated attachment can decide;
   knowing another session's ID is insufficient. Acceptance or expiry grants
   only after the server atomically rechecks the captured holder generation
   and live connection, current requester authority, and terminal readiness. A raw CLI holder cannot answer the dashboard dialog;
   the same deadline still applies. Either participant disconnecting, holder
   replacement/release, or lost session/member authority cancels the request.
   Reconnecting the same generation does not revive an old request.

   Both interactive participants receive prompt `type:"takeover"` snapshots:

   ```json
   {
     "type":"takeover","request_id":20,"ok":true,
     "takeover":{
       "id":"3c108774-c2e6-40e0-af51-2825ca226135",
       "requester_member_id":"member-2","requester_session_id":"tab-8",
       "holder_session_id":"tab-7","holder_generation":8,
       "phase":"review","hold_started_at":"2026-10-03T12:00:00Z",
       "hold_deadline":"2026-10-03T12:00:03Z",
       "decision_deadline":"2026-10-03T12:00:10Z",
       "server_now":"2026-10-03T12:00:03Z"
     }
   }
   ```

   Phases are `holding`, `review`, `cancelled`, `denied`, and `granted`.
   `decision_deadline` appears only once review begins; times are UTC RFC3339
   with optional fractional seconds. `server_now` is refreshed for each
   snapshot so clients can derive remaining time without matching wall clocks.
   Unsolicited snapshots omit `request_id`. Refusals include `ok:false`, `code`,
   and `error`; an invalidated request also carries its terminal snapshot.
   A successful takeover queues the ordinary unsolicited `type:"control"`
   acknowledgement with `ok:true` and `has_control:true` before `granted`.
   The server reserves queue capacity for that acknowledgement before changing
   ownership. A full requester control queue cancels the request and leaves
   the holder in control. Once queued, a later transport failure does not
   retroactively cancel the grant.
   Takeover progress itself never grants input authority.

5. The server answers each requested control change on the same ordered
   stream:

   ```json
   {
     "type":"control","request_id":17,"ok":true,
     "has_control":true,"control_session_id":"tab-7",
     "control_generation":9
   }
   ```

   A refusal keeps the same `type` and `request_id` and adds `code` and
   `error`; it also reports the authoritative `has_control`,
   `control_session_id`, and `control_generation`. A lease revocation that
   was not requested is an unsolicited `type:"control"` frame with no
   `request_id`; the displaced client remains a read-only observer.
   `revocation_reason` identifies `takeover` by another controller,
   `permission` loss (including protection), or generic `revoked` invalidation.
   The browser applies it only to its exact controller and generation;
   only `takeover` triggers the red control-border exit animation. Input is
   disabled immediately, without waiting for that animation. The browser changes
   its input state from acknowledged metadata, not the requested `write` bit.

6. Server sends one **text** geometry frame whenever the runtime accepts a
   changed shared PTY size:

   ```json
   {"type":"geometry","cols":132,"rows":43}
   ```

   The geometry frame is ordered before output drawn at that size. The PTY is
   the per-dimension minimum over attaches that impose geometry; a follower
   is excluded. A dashboard phone follows the acknowledged size, pans an
   oversized grid horizontally, and does not reflow the agent's screen.

7. The server re-checks authorization periodically. On an interactive attach,
   losing **steer** sends an unsolicited `type:"control"` notification on the
   same WebSocket, with `ok:false`, `has_control:false`,
   `revocation_reason:"permission"`, the authoritative `control_session_id`,
   and the exact `control_generation` that was revoked.
   The socket stays open as a read-only mirror; the dashboard disables input
   without replaying or reconnecting. A raw legacy (non-interactive) attach
   keeps the named close behavior: **1008**, reason `steer permission
   withdrawn`. Membership withdrawal closes every attach with **1008**, reason
   `membership withdrawn`, and stops reconnecting. A terminal ending
   closes with **1000**, reason `session ended`; other failures use **1011**.

Closing the socket detaches; the session is unaffected. Changing away from a
dashboard session route closes that socket and unmounts its xterm, removing
Watching presence, control transport, and geometry participation. The browser
does not keep a fixed cache of recently visited terminal routes. A deliberate
reopen of the same mounted surface may use a bounded same-incarnation gap;
returning to an unmounted route starts from a compact snapshot.

CLI attachments do not request framing or `interactive`; they retain their raw
terminal stream and consume the ack-declared replay byte count before treating
following bytes as live. A CLI `screen:false` attach receives the retained raw
history, while a dashboard `screen:true` attach receives compact current-screen
state and never the archive. A writable CLI attach still discards input that
arrives before its announced replay has been written; it does not defer those
keystrokes.

#### Session shell tabs

`GET /ws/attach/<run_id>?shell=<tab>` opens a writable shell tab inside the
session sandbox instead of attaching to the agent process. A shell tab always
requires **steer** permission and ignores the `write` value in the header;
there is no read-only shell mode. Tab names must match
`^[a-z0-9-]{1,32}$`, and at most four shells started by people can run in a
session at once; the agent's shells are counted apart.
The shell starts in `/workspace`. When it exits, the socket closes normally
with **1000** and the tab name is free to reopen with a fresh shell.
Closing the socket only detaches: the shell keeps running, still counts
toward that limit, and reconnecting the same tab name reattaches to
it. Every shell ends with the session's sandbox. When a Standard session's
agent exits, its own terminal runs a login shell
([When the agent exits](terminal.md#when-the-agent-exits)). A session shell can only be opened while the
container is live; finished sessions expose their recorded terminal output but do
not create new shell tabs.

### `GET /ws/acp/<run_id>`

The session item log of a session with `acp: true` ([enhanced-sessions.md](enhanced-sessions.md)):
the items already logged after the client's cursor, then each new one as the
agent sends it. Any other session is refused with `-32602` and `session <run_id>
does not run its agent over ACP`. Every frame is JSON text.

1. Client sends one header frame. `write` asks for the session's control lease
   with the same fields a terminal attach uses (`takeover`,
   `release_control`); without it the socket only reads.

   ```json
   {"after_seq":412,"write":true,"control_session_id":"tab-1",
    "control_generation":0,"takeover":false,"release_control":false}
   ```

2. Server answers one ack frame. `seq` is the high-water mark the client
   holds once the `replay` frames that follow are applied; `live` says
   whether a session is running; `starting`, set with `live` false, says
   the launched session's agent has not started yet, so a `run.inject`
   sent now is held and delivered once it has; `state` is its snapshot (turn in flight,
   queued prompts, pending requests with their options, mode, config
   options, commands, the agent's `auth` status and `auth_methods`,
   `prompt_images`: whether the agent accepts ACP image content, and
   `steering`: whether `run.inject` with `steer: true` can join a running
   turn, `usage`: the agent's last reported context window use,
   `{"used":53000,"size":200000}`, absent until it reports one, and
   `plan`: the entries of the main agent's latest `plan` item since the
   last `reset`, absent when there is none). A refusal carries `code` and
   `error` and closes 1008.

   The replay is at most 200 items. When `after_seq` is 0, past the end of
   the log, or more than 200 items behind, the server sends the newest 200
   and sets `oldest_seq` to the first seq sent: start the timeline there
   and page older items with `run.acp.history` (`before_seq` set to
   `oldest_seq`). Otherwise it sends exactly the items after `after_seq`
   and omits `oldest_seq`.

   If a nonzero cursor predates the retained window, the server sends an
   explicit reset frame after the ack, before replay. The ack's
   `truncated_before:true` identifies expired history independently of the
   200-item replay limit. Preserve that flag and authoritative pending
   requests through a same-epoch reset; a new epoch fences old state.
   History-page `oldest_seq` is the first retained public item (0 if empty),
   whereas ack `oldest_seq` is the first replayed item.

   ```json
   {"ok":true,"seq":431,"replay":19,"epoch":0,"live":true,
    "state":{"turn_in_flight":true,"queued":0,"pending":[],"mode":"auto","prompt_images":true},
    "has_control":true,"control_session_id":"tab-1","control_generation":7}
   ```

3. Server streams one frame per item, `{"seq":432,"item":{...}}`. An item
   over 32 KiB is cut to its identity fields with `"truncated":true`;
   `run.acp.item` returns it whole. A cursor past the end of the log (the
   log was replaced) is answered with `{"reset":true,"epoch":1}` first:
   drop what you hold and apply the replay that follows. Items are the
   `acphost.Item` kinds `message`, `thought`, `tool_call`, `plan`, `request`,
   `mode_change`, `config_options`, `commands`, `usage`, `auth_status`,
   `session_info`, `notice`, `turn_start`, `turn_end`, `background`,
   `reset`, `unwind` and `files`; skip kinds you do not know. A `files` item
   records the checkout's files as its turn's message found them, for
   `restore_files` of `run.unwind`. An `unwind` item takes the
   items from seq `unwind.from` up to itself, with `unwind.messages` messages
   among them, out of the agent's conversation; one with `unwind.undo` puts
   back what the `unwind` item at `unwind.from` took. `turn_start`, `turn_end` and
   `background` carry the fields for autonomous turns and Claude's
   background tasks, and the ack `state` carries `background` and `tasks`;
   [`internal/acphost/items.go`](../internal/acphost/items.go) defines them.
   In the assistant's log a `notice` can carry `action`
   (`protocol.AssistantAction`), one record of an action the assistant took
   or asked to take:

   ```json
   {"id":"...","method":"run.launch","summary":"Launch claude (acp) in api: \"Fix the flaky login test\"",
    "target":{"workspace_id":"..."},"outcome":"succeeded","approval":"card","confirmation_id":"...",
    "result":{"workspace_id":"...","run_id":"run-..."},
    "created_at":"...","decided_at":"...","finished_at":"..."}
   ```

   `outcome` is `approved` or `auto_approved`, written before the call
   runs, then `succeeded` or `failed` under the same `id`; or `declined`,
   `expired`, `withdrawn`, or `failed` when the approval could not be read
   or counted, alone. The latest record of an `id` replaces the earlier
   ones. `approval` is `card`, `auto`, `rule` with the rule's `rule_id`,
   or absent for a pause or resume.
   `target` has the `workspace_id` and `run_id` the call named, none for
   `env.save`, the `watch_id` of a watch change or delete, and under
   `watch` the `watch.create` target; `other_owner` names the session's owner when it is another
   member's; `error` is the failure's exact text; `result` holds the
   `run_id` and `workspace_id` of a launched session.
4. Lease frames are the attach's: the client sends
   `{"type":"control","request_id":1,"write":true}` to take control or
   `{"type":"control","request_id":2,"control_generation":7}` to release it,
   and `{"type":"takeover",...}` frames for the timed handoff; the server
   answers with `control` and `takeover` frames, and sends a `control` frame
   with `revocation_reason` when another session takes the lease. The socket
   stays open as a viewer.

   A successful timed takeover sends the requester an unsolicited `control`
   frame with `ok:true`, `has_control:true`, its session id and the new
   generation before the `takeover` frame with phase `granted`. Use that
   acknowledgement to enable input; do not acquire the already-held lease
   again. The same acknowledgement is sent whether the holder accepts or
   the seven-second review expires.

The socket closes **1012** `session stream ended; resubscribe with
after_seq` when the session ends or restarts, when the session has no agent
conversation and one starts, or when the client falls 1024 items behind: reconnect with
your last `seq`. It closes **1008** when membership is withdrawn. Losing
Steer only drops the lease, as on an interactive attach: the server sends a
`control` frame with `revocation_reason:"permission"` and the socket stays
open as a viewer. A session accepts at most 32 of these sockets at once; the next is refused with
`-32003`.

### `GET /ws/terminal?tab=<tab>`

The member environment terminal uses the same binary-output and JSON-control
framing as session attaches. The `tab` query is `main` or a client-selected name
matching `^[a-z0-9-]{1,32}$`.

With `assistant_login=claude` or `assistant_login=codex` the stream is that
agent's sign-in, run in the caller's assistant container
([assistant.md](assistant.md#first-use)), and `tab` is ignored. The server
installs the adapter first if needed, so the ack can take a minute. The stream
ends when the sign-in exits; there is no replay of an earlier sign-in.

1. Client sends one text header with `cols` and `rows`, and `follow` where
   it means the same as it does for an attach. The gateway ensures the
   member's environment and the requested shell.
2. The gateway answers
   `{"ok":true,"tab":"main","cols":120,"rows":40,"replay":4096}` with
   the session's live geometry or a JSON error followed by a close. For a
   framed dashboard terminal, the replay is a compact current-screen snapshot
   with bounded scrollback, not the shell's full recorded output. Each
   reconnect requests a fresh snapshot; environment-terminal attaches do not
   use the session attach's cursor-delta resume protocol.
   `replay` is the exact number of binary output bytes that follow the ack
   before live output. A binary frame may straddle that boundary, so the client
   splits it by the count. That declaration must be a finite, nonnegative safe
   integer; an invalid value becomes a final visible refusal rather than an
   allocation. The dashboard starts parsing frame-sized replay operations as
   they arrive, serially through public xterm write callbacks while the
   terminal surface stays hidden with CSS visibility. It does not retain replay
   until the full boundary or allocate a browser-sized buffer from the declared
   length. Only the slice containing the exact final replay byte is tagged
   `replay-end`; live output and geometry queue behind xterm backpressure.
   Terminal-generated replies and user input stay muted through the final
   replay callback, then input opens. The surface remains hidden for two paint
   turns and structural viewport restoration before reveal. At most six tabs
   may be active.
3. Output is binary. Input and resize are text frames, and the server's
   `geometry` frame arrives here the same way it does on an attach:

   ```json
   {"type":"input","data":"ls -la\r"}
   {"type":"resize","cols":132,"rows":50}
   ```

Closing the socket detaches without stopping the shell. A normal shell exit
closes with **1000**. Membership loss closes with **1008**. `terminal.status`
reports the running container's `image`, its `saved_image` when set, start
time, and active tabs; `terminal.stop` stops the container and deletes its tab
sessions while preserving the member home. `terminal.exec` runs one command
in the same container without a tab
([terminal.md](terminal.md#run-one-command)).
