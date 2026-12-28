# Privacy policy
If you use Cloudfield, find who holds your data and what remains after you remove it.

| Your task | Check before you act |
| --- | --- |
| [Delete an edge account](#deleting-your-data) | Transfer any servers you own first. Deletion leaves server membership and work intact. In your browser, check for `The account is deleted.` Ask each administrator to confirm unlinking after the server reconnects. |
| [Remove phone data](#what-the-app-stores-on-the-phone) | Check [push subscriptions](#push-notifications), device access and downloads separately. |
| [Remove server data](#remote-development-data) | Check history, captures, [conversations](#agents-conversation-files), [usage records](#optional-team-usage-records), recovery copies and backups with your server operator. |
| [Remove shared notes](#team-memory) | Check pinned notes separately from [Assistant preferences](#assistant-preferences) and [memory and rules](#assistant-memory-and-rules). |
| [Move your data](#portable-export) | Read [sign-in transfer limits](#sign-ins) and [import effects](#import-sign-ins) before you move credentials. |

Guide last updated: December 26, 2026.

This guide covers the Cloudfield Android app (`ai.cloudfield.android`), the dashboard, self-hosted servers and edge connections.

## Who publishes it

Aether Cloud Inc. publishes Cloudfield and runs the public edge at
`auth.cloudfield.ai` and `edge.cloudfield.ai`. An [edge](#what-an-edge-stores)
handles sign-in and relays connections to your server. See our
[Privacy Policy](https://cloudfield.ai/privacy), [Terms](https://cloudfield.ai/terms)
and [Acceptable Use Policy](https://cloudfield.ai/acceptable-use).
For privacy questions, access or deletion requests about our services,
contact <team@cloudfield.ai>. Other edges have their own operators and policies.

Your organization or server operator controls server data, access and backup
retention. Ask them about [server records and deletion](#deleting-your-data).

- [Your server](#remote-development-data) stores transcripts, recordings and
  [team notes](#team-memory). A session is one run of an agent on a task.
  Members with **View** can still read its history after you close it.
  Administrators with disk access can read credentials and other server files.
- Agent and [Assistant](#the-assistant) providers may receive prompts, code,
  attachments, notes and tool output. Optional integrations send data to
  their services under each service's policies.
- An invitation can send your GitHub username or email, role and invitation
  expiry to the edge before you sign in. SSH encrypts session traffic.
  The edge reads remote MCP requests, results and tokens in plaintext.
  See the [connector terms and disclosures](https://cloudfield.ai/connectors-policy).

**To delete your public edge account**, use a browser. You don't need the
app. Signing out or uninstalling leaves the account in place. Deleting it
leaves servers you own registered without an owner. Other members keep access.

1. Check [what deletion removes and what stays](#deleting-your-data).
   If you own a server, arrange another way to administer it and
   [transfer ownership](edge.md#ownership-and-deleting-an-account) first.
2. Open the [Account page](https://auth.cloudfield.ai/account). Sign in with
   GitHub. Sign in again if more than five minutes have passed.
3. Type the confirmation shown and choose **Delete this account**. Check for
   `The account is deleted.` Ask each server administrator to confirm removal.

If you can't sign in, contact <team@cloudfield.ai>. Signing in after deletion
creates a new account.

## What the app stores on the phone

The Android app keeps these records in private storage.

| Record | Contents |
| --- | --- |
| Connection | Your mode, the server name you enter in Tailscale mode and the local gateway port in Edge mode |
| Update checks in both modes | Last result, errors, check times and dismissed notices. The bundled CLI uses the active network's DNS servers in `update-resolv.conf` |
| Cloudfield Edge mode | Under `.config/cloudfield/` in private files, `config.json` lists linked servers, `edge-device-key` holds the phone's SSH private key and `edge-tokens.json` holds its device token, device and account details, sign-in address and last regional relay failure time. The key and token files use mode `0600`. The CLI also keeps `edge.lock` |
| Edge DNS | The app uses `ACCESS_NETWORK_STATE` to read DNS servers and rewrites `resolv.conf` in private files when the network changes |
| [Push registration](#push-notifications) when enabled | Distributor address for this phone, Web Push public key and authentication secret, registration status, server and last error. The UnifiedPush connector keeps the private key in its database, encrypted with AES-GCM using an Android Keystore key |

Android asks for `POST_NOTIFICATIONS` when you enable notifications.
The connector adds `WAKE_LOCK` to finish handling messages while the phone sleeps.

**Dashboard storage.** The app's embedded browser (WebView) caches dashboard
files. Edge mode disables the HTTP cache and service worker network loads.
`localStorage` stays on. Each dashboard address, including its port, has
separate `cloudfield.ui` preferences.

- Appearance includes theme, text size, sidebar width and collapse state,
  panel positions, sizes and saved layouts, open and folded Details sections,
  Assistant and side panels, Environment terminal height, terminal font size
  and fit, line wrapping in Changes and the editor, and single-key shortcuts.
- Navigation includes your last workspace (a repository and its settings),
  whether the sidebar shows only your sessions, other owner filters, board
  views, file tabs and the last view by ID for your last 200 sessions.
- The dashboard remembers launch settings including each agent's last mode,
  update notices dismissed by version and setup progress.

**Shared devices.** Use separate browser profiles. Members sharing a profile
and dashboard address can see each other's saved state until the first live
load replaces it. After `cfd gui` stops, another user or program listening at
its old address can read saved snapshots and drafts if you reopen that address.

| Where you open the dashboard | What persists |
| --- | --- |
| Android Edge mode, `cfd gui --port` with a fixed port, or an older local gateway that can't report how it chose its port | Another program could later serve scripts on that port. Drafts stay in memory. The dashboard saves no snapshot or terminal history and deletes existing copies once it learns the gateway's capabilities |
| Browser on other gateways | Reopening the same address in the same profile restores the draft collapsed. Each `cfd gui` start without `--port` gets a new address. Earlier addresses keep their copies until you clear site data. Private browsing usually clears drafts when the private session ends |
| Desktop app | Its window loads only its own gateway, at a new address each launch. At startup it clears all its `localStorage` and terminal history, including previous snapshots and drafts |

**New session drafts.** Changes save immediately. Drafts don't sync across
browsers, devices or the desktop app. Where saved to disk, the
`localStorage` key is `cloudfield.launch-draft.v1:<encoded identity>`.
The identity combines dashboard origin, server hostname and signed-in member.
The draft includes task, repositories, branch or pull request, machine,
linked issue, follow-up question, agent, login, mode, model, effort,
permission, subsession choice and resource limits.

- **Cancel**, **Delete draft** and a successful launch remove the draft.
  Clicking outside the desktop form removes it unless it has task text or
  images or you're dictating or launching. Escape keeps even a blank draft.
- **X** or closing the phone sheet keeps a draft with attached images.
  Otherwise a task goes into the closed list with its closing time under
  `cloudfield.launch-drafts.closed.v1:<encoded identity>`. It stays until
  you choose **Restore** or **Discard** in **New session**, or a launch
  already in progress succeeds.
- If storage fails, keep the page open. The form shows the error and keeps
  the draft in memory. After `Could not read saved launch draft: <error>`,
  choose **Start a new draft** only when ready to replace the unreadable one.

**Saved dashboard.** Until live data arrives, *Saved state from ...*
shows the last snapshot from `localStorage` under
`cloudfield.snapshot.v1:<origin>`. The dashboard saves these details.

- server version, tailnet hostname, your member record and the member list
  without Git names or emails, and gateway capabilities
- workspace names, IDs and base branches without Git origin URLs
- all loaded sessions as received, including tasks (first 512 bytes for
  list entries), titles, branches, status, pending question IDs and wait
  conditions, plus counts of further finished sessions per workspace and
  under each session.

It excludes the last tool used, tokens, keys, environment variables,
transcripts, files, terminal output and disk usage. The dashboard saves
after loading, ten seconds after the last change and when the page hides.
It skips snapshots over 1,000,000 UTF-16 code units. It deletes the snapshot
before switching servers, on a server or member change or on access refusal.
That includes rejected tokens, refused or removed members and revoked devices. After refusal, saving
resumes only after a successful load.

**Terminal history.** Where snapshots can persist, IndexedDB stores loaded
session terminal output and scroll position in `cloudfield-terminal-history`
so reopening shows them immediately.

**To remove local data**, first save any drafts you need. In a browser,
**Clear site data** deletes preferences, drafts, snapshots and terminal
history for that address. Clear each dashboard address you used.

On Android, clearing storage or uninstalling deletes app-private data,
including preferences and the device key. Files outside the app and
copies on your server or other services remain, including app logins in
the remote browser. The app opts out of Google cloud backup and device
transfer with `allowBackup=false` and `data_extraction_rules.xml`.

1. Turn off [notifications](#push-notifications) on the phone.
2. Clear app storage or uninstall. Remove downloads separately.
3. If keeping the account, revoke the phone on the edge's **Devices** page
   and [on your server](edge.md#revoking-access). To reconnect in Edge mode,
   sign in as a new device.

## What leaves the phone

**Your server** keeps terminal input, agent messages, images you paste
into a terminal, contents of files you edit in the dashboard, approvals
and session controls in [session records on disk](server-recovery.md#what-lives-in-the-data-directory).
See [team roles](teams.md#roles) and [dashboard access](security.md#the-dashboard-gateways).
The app rejects plain `http://` server addresses and mixed content.
Only the phone's local gateway at `127.0.0.1` can use cleartext.

| Mode | Connection and identity |
| --- | --- |
| Tailscale | HTTPS goes to the server you or your team run at the name you entered. Your server asks its own `tailscaled` which tailnet login owns the phone. Tailscale supplies your identity. You need no edge account |
| Cloudfield Edge | The dashboard contacts the local gateway. The bundled CLI contacts the [edge](edge.md) for sign-in, server lists and SSH relay to the linked server. It presents the phone's sign-in token to the edge. Your device key and edge account identify you. SSH encrypts the dashboard stream from phone to server. GitHub sign-in opens in your phone's browser under GitHub's policy |

[Tailscale mode](networking.md#the-dashboard) requires a server-hosted
dashboard, `tailnet-sign-in` enabled and membership under your existing
tailnet login from before GitHub sign-in. Sharing a tailnet alone gives
no access. New members use Edge mode. The server keeps the
[login](networking.md#who-is-let-in) until it or the member is removed.

A [regional relay](edge.md#regional-relays) sees phone and server network
addresses, connection ID, timing and byte counts. It gets a short-lived
pass. The relay never receives the device token.

**Sharing text or links.** Android's **Share** action puts up
to 8,000 characters including any subject in the **New session** URL.
In Tailscale mode your server receives it **before launch**. Server or
proxy logs of full URLs can keep the text. In Edge mode the URL opens
on the phone's gateway. The dashboard removes the text from the address
and lets you review it. Sharing alone never starts an agent.

- **Teammates** see your online status and open workspace. The dashboard
  reports both every 15 seconds. Opening a session terminal adds you to
  **Watching**. Other [server members](teams.md) see both kinds of presence.
  Neither becomes history.
- **Updates** in both modes contact GitHub when the app comes forward and
  a check is due (about hourly), or when you tap **Check for updates**.
  The Edge gateway can also check while the dashboard is open and normally
  reuses results for an hour. GitHub and its download hosts can see your IP
  and release requests, including signed files. Updates open Google Play
  or your browser.
- **DNS** on stock Android uses plain port 53 for CLI update checks in both
  modes and Edge gateway connections. This bypasses Android Private DNS
  (DNS-over-TLS). The network and DNS servers can see hostnames.
- **Connect GitHub** during administrator setup or in Settings opens the
  external browser for GitHub CLI device approval. GitHub receives browser
  requests under its policy. The [token](#optional-github-repository-access)
  stays in your server home, outside the dashboard and Android app.
- **External links** open under your browser's policy. The Android shell
  has no ads or built-in analytics. WebView Safe Browsing is off.
  [Push](#push-notifications) uses your push service or distributor.
  [Dictation](#dictation) sends microphone audio to your server.

## Other optional services

Disconnecting a service leaves data already sent under that service's
policies. [Slack](#slack), [GitHub](#optional-github-repository-access)
and other providers may keep their own records.

- [Linear](linear.md) receives issue requests from your server using your
  personal API key. Issue details in a task can reach teammates and your
  agent provider. To remove the saved key, open **Settings → Connections →
  Linear**, choose **Disconnect** and check that **Personal API key** returns.
- Before connecting a [remote MCP client](connectors.md), check its data
  settings and [scopes](connectors.md#scopes). Even read-only results can
  include code, messages, paths and terminal output. Tool arguments reach
  your server through the edge. The client can process results locally or
  share them with its operator or other services. Revocation leaves prior
  results and server audit records intact. To revoke access, find the ID
  with `cfd mcp`, run `cfd mcp revoke <connector-id>` and check for
  `revoked connector` with that ID.
- The [in-session bridge](mcp-bridge.md) bypasses the edge. The agent can
  still send tool results to its model provider.

## Optional GitHub repository access

**This connection only fetches source. The token can grant broad
repository access.** Your own agents can already use your native login.
Authorized workspace members and sessions share imported code without
receiving your token.

Connecting uses GitHub's `gh` CLI in your Environment, your personal tools
and home on the server. Your server authenticates to GitHub to verify the
account, list accessible repositories (including private collaborator and
organization repositories), look up the one you choose and fetch the
selected branch over HTTPS. GitHub's policy applies. This adds no
Cloudfield authorization broker or analytics service. Edge sign-in and
agent provider accounts are separate.

Your server stores the token in `homes/<member>/.config/gh/hosts.yml`
and reads it for API calls and fetches. It uses the token in server
memory and the fetch process's temporary environment. A source mirror
records only the authorizing member and numeric GitHub account ID with
its source metadata. Cloudfield never
puts the token in workspace database records, on-disk Git configuration,
URLs or command arguments, or sends it to the dashboard, edge or other
members. Only an encrypted [sign-ins export](#sign-ins) you request can
return it.

**Removing GitHub access.** Disabling or deleting a mirror leaves the
native login and GitHub authorization in place. Signing
out, token expiry or revocation, member removal or switching accounts stops
refreshes with that binding. The accepted revision stays. Imported code
remains until you delete the relevant workspace or session data.

Follow [GitHub credentials and signing keys](security.md#github-credentials-and-signing-keys)
to revoke authorization at GitHub and remove the native login.

## Member pictures and workspace icons

Your server alone requests [dashboard pictures](teams.md#attribution)
from GitHub. GitHub sees the server IP and accounts requested. Requests
carry no cookies or credentials. The server follows no redirects.

- For members who sign in with GitHub, the server requests
  `https://avatars.githubusercontent.com/u/<id>?s=96&v=4` with the numeric
  GitHub user ID after sign-in on a new device, on refresh by the member
  or a super admin (once a minute at most), and daily. The last ETag lets
  GitHub skip unchanged images.
- For a workspace with a `github.com` origin or, failing that, mirror source,
  the server requests the owner's ID from `https://api.github.com/users/<owner>`
  and their picture as above when the repository is set and daily.

The database keeps the GitHub ID, image, type, SHA-256, ETag, arrival time,
last GitHub response time and last failure. For members it also stores hues
for their colors. Members see pictures for people they can see and icons
for workspaces they can access. Deleting a member or merging them into
another deletes their picture. The server deletes an owner's picture
within an hour of their last workspace repository disappearing.

**Server operators can stop these requests.** Existing pictures and member
colors stay. Repository changes stop updating icons and the server stops
deleting owners' pictures.

1. Set `CLOUDFIELD_NO_GITHUB_PICTURES=1` in
   `/etc/cloudfield/cloudfield-server.env`.
2. Run `sudo systemctl restart cloudfield-server`. Reopen **Profile** and
   check that **Refresh from GitHub** is gone. The server omits
   `member-pictures` from `server.info`.

To resume requests, remove the setting and restart again.

The server checks image contents and accepts PNG, JPEG, GIF or WebP up to
1 MiB and 4096 × 4096 pixels. It pauses requests after `429`, `5xx`,
`403` with `X-RateLimit-Remaining: 0`, or an incomplete response within
five seconds. It honors `Retry-After` or `X-RateLimit-Reset` up to one day.
Otherwise the delay doubles from one minute to an hour.

## Push notifications

Push is off by default. Enabling it registers this device with a push
service. Your lock screen may show notification text.

1. On your device, open **Settings → Notifications** in the browser
   dashboard, home-screen app or Android app. Android needs a UnifiedPush
   distributor such as ntfy.
2. Turn on **Notify this device when a session needs me**.
3. Choose **Send test notification**. The same push request, without a
   session, should show `Notifications work on this device.`

If blocked, allow notifications in Android's **App info → Notifications**
or the browser's site settings and reload the dashboard. For
`This device has no push subscription. Turn notifications off and on again.`,
toggle the switch and repeat the test. See
[notification setup](networking.md#notifications).

**To stop push**, make sure your server is reachable. Otherwise it can
keep sending until the distributor reports the address gone. Turn the
switch off on the same device. Your server deletes the registration
when you turn it off, when the service reports the address gone or when your member
record is removed. Android also asks the distributor to unregister.

**Who gets the registration.** A browser registers with its vendor's push
service (Google for Chrome, Mozilla for Firefox, Apple for Safari,
Microsoft for Edge). It gives your server the issued address and two keys.
On Android the distributor's server issues the address. The app generates
keys, keeps the private key on the phone and sends the address, public
key and authentication secret to your server. Your server stores the three
values with your member ID.

**When messages go out.** Your server sends one HTTPS request to each
subscribed address when your session needs you or someone mentions you.
For sessions your [assistant](assistant.md#notifications) launched or
messaged, you also hear when they finish or when another member's session
needs you. Another request clears a need that ended or a mention you saw.
No subscriptions means no pushes.

While you use a dashboard in a browser, desktop app or Android app, it
reports activity at most once every 20 seconds. Your server keeps only
the latest time in memory to hold notifications while you're there.
Other members can't see it.

**What the push service sees.** Browser services relay messages under
their own policies. On Android the distributor and its server receive
the same data and relay it to the app. Neither can read the notification.
ntfy's policy covers retention at ntfy.sh.

- The device's push address, your server's IP, send time and encrypted
  size (up to 4096 bytes).
- A notification your server encrypts for that browser or app alone
  (RFC 8291). Session alerts contain the title or first task line, one line
  explaining the need and the session ID. Mentions include the author's
  name, session title and message opening (240 characters for title and
  excerpt together), plus session and message IDs. A [digest or burst
  summary](watches.md#notification-levels) includes up to five lines with
  workspace names. Other alerts can include assistant card IDs and
  summaries, budget warnings or a request ID and answer options.
- A signed token (RFC 8292) with the public half of a dedicated server
  key, service address, expiry and fixed contact
  `https://github.com/3xDevOps/cloudfield`. It names neither you nor your server.
- A 24-hour lifetime and high urgency, normal for success and clearing
  a need. A topic hashes the session ID, message ID for mentions or
  member ID for digests. A newer notification can replace an undelivered
  one on that topic.

The server database keeps announced mention and assistant card IDs until
each ends so it can withdraw notifications without repeating them after
restart. Pending digest text stays until sent. Declining an assistant card
in the app or dashboard sends its ID and your decision to the server.

## Slack

Slack stays off until an administrator runs `sudo cfd-server slack setup`
(use `sudo cloudfield-server slack setup` if `cfd-server` is unavailable)
and a member [links an account](slack.md).

For each linked member, Slack receives session titles and IDs, why a
session needs them (possibly quoting the agent), pending requests and
options, and the dashboard address. Link confirmation includes the member's
Cloudfield display name and server hostname. Replies and button presses
reach your server through Slack. Your server keeps tokens in mode `0600`
files under `<data-dir>/slack`.

Unlinking or removing the bot leaves existing messages under the Slack
workspace's retention settings. **To stop messages to you**, run
`cfd slack unlink`, then `cfd slack` and check for `Your link  none`.

## What an edge stores

An [edge](edge.md) handles GitHub sign-in and lets a computer running
`cloudfield` reach your server over SSH without opening a server port.
Android uses it only in Edge mode. The operator processes sign-in and
connection metadata. For Aether Cloud Inc., the same disclosures cover
`auth.cloudfield.ai` and `edge.cloudfield.ai`.

SSH encrypts the relayed stream between device and server.
[Remote MCP](edge.md#mcp-connectors) ends TLS at the edge. To relay traffic,
the edge decrypts requests, responses and tokens in memory. Its journal
logs internal relay failures and requests refused before relay, including
the path and, outside trusted proxies, the client address. A reverse proxy
may also log client address, path, query, status and user agent, depending
on operator settings.

**Your first successful GitHub sign-in creates an account.** The edge uses
an OAuth token to fetch your profile and email list (`user:email`) and find
your verified primary address. The account stores only the fields in its row below.
It keeps neither token nor list. Your server gets identity and connection
details to check access. [Repository access](#optional-github-repository-access)
is separate.

**Revoking a device leaves your account active.** Run `cfd logout` on that
device. Check for `signed out of` and the edge hostname. The local device
key and links stay. If you see `Device <id> may still be signed in`,
revoke the device on the edge's **Devices** page. For account removal, see
[Deleting your data](#deleting-your-data).

| Sign-in data | Purpose | Retention |
| --- | --- | --- |
| Account ID, GitHub user ID and login, display name, verified primary email if available, creation and latest GitHub sign-in times | Sign you in and match invitations | Until you delete it on **Account** or the operator runs `cloudfield-edge accounts delete <account>` |
| Device label (hostname unless chosen), public key, token hash, sign-in and last-use times | Let that device connect | Until revocation with `cfd logout` or **Devices**, or account deletion |
| Browser session and account IDs, cookie token hash, sign-in and expiry times | Keep you signed in | Expires after 30 idle days. New browser sign-ins clear expired rows. Sign-out removes that session. Account deletion removes all |
| Temporary browser cookie with return path and, on the Cloudfield form, a record of clicking sign-in with the current agreement notice | Complete GitHub sign-in and match agreement to account | Cleared on callback or expires in ten minutes |
| Cloudfield-operated edge only, account ID, accepted terms and acceptable use policy version, acceptance time | Record agreement and show new versions | Replaced on new acceptance, removed on account deletion |
| Device request label, public key, initial IP, code hashes, status, request, expiry and poll times, account ID if approved | Confirm and complete sign-in | Removed on token collection or polling a refusal. Expires after ten minutes. Next device sign-in clears expired requests |

| Server and operating data | Purpose | Retention |
| --- | --- | --- |
| Claimed server ID, hostname, kind, claim time, access policy and owner | Route connections and list your servers | Until its owner removes the server or the operator removes or blocks it. Account deletion clears ownership |
| [Signed order receipts](edge.md#order-receipts) only, server, installation and statement IDs, provisioning file digest, issue and expiry times, owner account link | Confirm installation and prevent reuse | IDs, digest and times stay indefinitely after expiry. Removing the server, changing owner, blocking either party or deleting the account clears the link |
| Each server ID the edge allowed you to reach and your GitHub user ID | Notify servers that may hold your identity on deletion | Until account deletion or server removal or blocking |
| Pending deletion's server ID, GitHub user ID and request time | Request unlinking, including on reconnection | Until the server confirms removal or is removed or blocked |
| Per-server directory of members and invitations, with GitHub ID, login, email and role where supplied, invitation expiry and whether sign-in alone allows joining | Check access and list invitations to servers | Replaced on directory update. Account deletion removes matching member entries. Login or email invitations can remain, even after expiry, until replacement |
| Monthly bytes relayed across users | Enforce the operator's bandwidth budget | Indefinitely, without per-person counts |
| Blocked server ID and block time | Refuse the server | Until the operator unblocks it |
| Blocked GitHub user ID and block time | Refuse sign-ins and claims | Until the operator unblocks it, even after account deletion |
| Edge log with server IDs, errors and IPs of refused connections and failed TLS handshakes | Operate and defend the edge | Operator's retention period |

The operator records the next four items only during address retirement,
including while it keeps an address marked retired. Each address here
is an edge address (`https://<host>`). Device IPs are separate.

| Address data | Purpose | Retention |
| --- | --- | --- |
| Sign-in address for each pending sign-in, device and browser session. Pending device requests also record the paired relay address. For earlier device or browser sign-ins, the next address used. For earlier device requests, the completion address. Later observations are marked | Count and eventually end devices and sign-ins on a retiring address | Lifetime of the sign-in or device |
| Each claimed server's latest connection or claim, relay address, time and reported `cloudfield-server` build | List remaining servers with `cloudfield-edge retiring` | Replaced on connection, removed with server |
| Time of last forwarded MCP connector request per claimed server and relay address, updated at most hourly whether accepted or refused | Count connectors still using that address | Until server removal |
| Each address pair, last startup with it, current recording period's start and last stop | Report on retired pairs | Indefinitely |

**Account deletion leaves existing backups and logs unchanged.**
Each `edge.db` backup contains the database records above at copy time.
This includes manual copies made with `cloudfield-edge backup <file>` and automatic copies in `backups/`. Logs stay separate. Copies can
remain until deleted or expired under operator policy. See [public edge retention](https://cloudfield.ai/privacy#retention).

Rate limits count requests only in memory, by IP for IPv4 and by /64,
/56 and /48 for IPv6. While connected, the edge sees your IP, destination
server, timing and byte count.
Your server logs the client address when it refuses a relayed grant
(`edge: refused relayed connection ... client=<address>`). Accepted
connections log only at debug level, which the server doesn't emit.

## Remote-development data

Anyone with **View** can read session history in the dashboard. To answer
or message the agent you need `steer` permission and the session's control
lease. Secrets an agent or tool prints can enter the transcript.

Your server logs [Enhanced sessions](enhanced-sessions.md) and Background
sessions using the Agent Client Protocol (ACP) in
`<data-dir>/transcripts/<run_id>.items.jsonl`. It records member prompts,
agent messages and thoughts, tool inputs, command output, diffs, permission
requests and answers. The agent also gets run instructions (the role card
with the context pack or team memory brief). The transcript omits those
instructions.

Standard sessions keep terminal recordings. Logs and recordings survive archiving and checkout cleanup until
you [delete the session](#agents-conversation-files), including by deleting
its workspace.

**Chat files.** Selecting or pasting files uploads them to the session's
persistent member home before you send. Sending a Browser annotation
uploads a picture of each marked element there. Its note names the file
and includes the page's markup and visible text for that element.
Enhanced prompts send image bytes to the agent and its configured model
provider. Other files reach the agent by path. It can read and forward them.

Room records and the session log keep small references and paths instead
of file contents. Members with **View** can fetch images attached to
retained session messages. Removing a draft thumbnail or deleting a session
leaves the [uploaded file](security.md#terminal-image-uploads) in the home.

**Messages between agents** stay in workspace history until either session
is deleted. Every workspace member who can see both sessions can read the
message bodies, as on **Activity**. Never ask agents to exchange credentials.

**Live browser access.** A session's browser can expose test-account
cookies, tokens, personal data, URLs and secrets printed by apps or
terminals. Reading, streaming or capturing it live requires both `steer`
and access to the backing account. Humans and the session agent have
separate control identities for each shared surface. Taking control of a
shared app does not isolate other session processes or credentials from it.

The browser companion runs on your server, separate from Android's
WebView. Browser and app-terminal input, observations, frames and capture
requests pass through the server. Pages send normal browser requests from
the session's network namespace to apps and third parties under their own
policies. This traffic is independent of the Android shell, which has no
analytics or third-party reporting.

A [desktop preview of a forwarded site](local-gateway.md#forwarding-a-port)
runs on your computer. The agent and members allowed to steer can still
inspect, capture and control the shared page.

The companion mounts neither member home nor source checkout. Its temporary
profile stays outside source control. Private sockets and lifecycle journals
stay in `<data-dir>/scheduler/browser/`, outside the checkout and visible
coordination files. [Resetting the browser](security.md#remote-development-and-browser-isolation)
clears pages and session state. Saved PNGs stay. Losing the browser process
doesn't silently restore a signed-in session.

The browser companion keeps no automatic archive of live frames or full
traffic recording. It keeps up to 100 console warnings and errors and
100 failed requests or error responses per page. URLs and logs can reveal secrets.

**To keep a reviewed screenshot**, save it before a success or failure
report, deletion or cleanup. Anyone with **View** can read retained
captures even after development stops, until expiry or session deletion.
Cloudfield can't reliably redact pixels, text or notes. Never capture
credentials or publish app logins, cookies, tokens or customer data.

1. Open **More → Captures…** in the session. A terminal also offers
   **Captures…** under **Terminal tools**.
2. Expand **Select transient captures to retain** and select only reviewed
   images. Optional **Verification notes** allow 4096 UTF-8 bytes.
3. Choose **Retain selected captures**. Check the returned packet ID and
   open the retained images. If unsure, inspect the packet before retrying
   with the same selection and notes.

An agent with the advertised capability runs
`cloudfield-internal artifact retain --params-file FILE` with JSON fields
`artifact_ids`, `idempotency_key` and optional `verification_notes`. It
can pass the returned `packet_id` as `--evidence-ref` when it reports.

Retention copies only selected PNGs into an evidence packet. It does
not verify the app, report an outcome or publish to a pull request.
A live frame or handle alone won't last. Missing, truncated or expired
captures can't prove success. Downloads, exports and publications make
separate copies under the destination's access and retention rules.

| Capture | Storage and removal |
| --- | --- |
| Transient | Explicit PNGs and metadata in `<data-dir>/coord/<run-id>/captures/`. The session sees `/run/cloudfield/captures/<random-id>.png` read-only. They last until explicit deletion or cleanup of the coordination mount after the session ends and its sandbox is removed |
| Retained | Separate copies across all packets last until [expiry or session deletion](#deleting-your-data). Deleting transient files frees no retained space |

Each set has separate per-session limits of **64 captures**, **128 MiB**
total PNG data and **8 MiB per PNG**. At either aggregate transient limit
the server keeps old images and returns
`session capture limit reached; delete captures before taking another`.
Retain what you need first. An authorized agent can delete a transient
image with `cloudfield-internal artifact delete --params-file FILE`
using its `artifact_id`, then retry the capture.

Both copies identify source, session, terminal or page, revision, capture
time, dimensions and URL where applicable. Git HEAD and uncommitted changes
describe only what was observed then. Missing fields mean **unknown**.
The packet's later Git revision neither changes nor proves the earlier state.

### Optional team usage records

[Team usage recording](server-admin.md#read-team-usage) starts off. If an
administrator enables `usage-metrics`, the server records each change into
or out of the awake state with session and member IDs, UTC time, previous
and new states and reason. It also records daily disk readings and team
totals.

The local reporting socket returns only team totals. Anyone with database
or backup access can read individual records, including IDs and times.
[Session deletion leaves them in place](#deleting-your-data).

### Agents' conversation files

**Deleting a session** requires `kill` permission. It stops the session
and removes its checkout, transcript, captures and session records.
A published branch stays in the workspace repository. Agent CLIs also
save conversations in the member home beyond the life of the sandbox.

| Agent | Conversation directories |
| --- | --- |
| Claude Code | `~/.claude/projects`, `~/.claude/file-history` |
| Codex | `~/.codex/sessions`, `~/.codex/archived_sessions` |
| pi | `~/.pi/agent/sessions` |
| oh-my-pi | `~/.omp/agent/sessions`, `~/.omp/agent/blobs` |

For these four agents, deletion covers the recorded conversation and those
left by [unwinds](enhanced-sessions.md#unwind-to-an-earlier-message).
Cloudfield checks the filesystem birth time. Only files and directories
matching the agent's conversation UUID and created since the session
began qualify.

- A conversation recorded by another session stays. You can reopen
  conversations from the agent's resume list. Earlier conversations,
  including ones you resumed, stay. Without birth times all files stay.
- Shared files stay, including Claude Code prompt history in
  `~/.claude/history.jsonl` and, on Docker, Codex SQLite databases in
  `~/.codex` with copies of each conversation.
- On VMs, Codex and [other agent databases](harnesses.md#agents-in-session-vms)
  use the [session disk](security.md#the-agent-container). Deletion removes
  that disk. With both `carry-git-work` and `durable-commits` enabled,
  [recovery copies](#deleting-your-data) can survive.
- [Isolated sessions](security.md#permission-tiers) use a disposable home
  copy. Deleting one removes nothing from the member home.

A [member merge](teams.md#link-or-merge-sign-ins) copies the directories
above into the surviving home without following symlinks or replacing files.
Copies made after session creation count as newer, even for older
conversations. A failed merge removes the copies.
Originals move with the absorbed home to
`<data-dir>/merged/<merge id>/home`.

1. Save work you need outside the checkout. Run
   `cloudfield delete <session-id>` with the session's ID.
2. Check for `deleted <session-id>` and review the directories above for
   remaining files. For OpenCode, GitHub Copilot CLI, Gemini CLI, Cursor CLI,
   Antigravity CLI and custom agents, remove conversation files from the
   home yourself. Session deletion leaves them there.

If you see `the files of session <id>'s last save could not be put on its branch, and are lost with it`,
repeating deletion can lose that work. Stop and check the session timeline.
If it names a [separate commit](machines.md#start-a-session-again-on-the-main-machine),
save it outside the session before retrying.

**[Claude Code cleanup](harnesses.md#claude-code).** Claude Code deletes
conversations older than `cleanupPeriodDays` (normally 30 days).
Cloudfield sets 3650 days in
`/etc/claude-code/managed-settings.d/cloudfield.json` for every container
and VM it starts with a member home. This overrides `~/.claude/settings.json`
and the image's `/etc/claude-code/managed-settings.json`. A team can set
its own period in a file sorting after `cloudfield.json` in
`/etc/claude-code/managed-settings.d`. Plan for the home to grow with
every conversation kept until session deletion.

## The assistant

When you use the [assistant](assistant.md), your prompts and the files
the agent reads go to its vendor under the account you signed in with.
At each start the server sends the sign-in's refresh token to the
vendor to check the account. An API key has no refresh token. For
Claude Code the server also sends the new access token to the vendor's
profile service.

The server and assistant container use these files under
`<data-dir>/assistant/<member>/`. Other members and sessions have no
dashboard access to them. Anyone who can read the data directory,
including the server administrator, can read them.

| Location | Contents |
| --- | --- |
| `items.jsonl` | Panel transcript with prompts, replies, tool calls, results and action cards |
| `home/` | Agent sign-in (`.claude/.credentials.json` or `.codex/auth.json`) and conversation files (`.claude/projects/`, `.codex/sessions/`, `.codex/archived_sessions/`) |
| `signin/` | Claude account and organization IDs, ChatGPT account ID or SHA-256 hash of a Codex API key |
| `install/` | Agent adapters and their versions in `<agent>.installed` |
| `instructions/`, `tools/` | Server instructions and the tool socket, respectively |

Each start clears temporary agent history, to-do lists, file history,
shell snapshots and debug logs. **New conversation** deletes the panel
transcript and everything in `home/` except the sign-in, even for a
temporary chat. Removing a member deletes their assistant directory.


The sign-in terminal shows the sign-in URL and, for Codex, a one-time
code. The server records it in
`<data-dir>/transcripts/assistant-login-<member>-<agent>.cast`. It deletes
the recording when sign-in exits or, if the dashboard was detached then,
at the next start or sign-in.

## Team memory

[Team memory](memory.md) holds short notes for each workspace. **Treat
even a note you pin for yourself as shared.** Everyone with
[workspace access](teams.md#workspace-access), including viewers, can
read notes, and sessions there can search them. Search runs locally.
Pinned titles and search results can reach the agent's model provider.
A [remote MCP connector](connectors.md) with read access can retrieve
notes you can read.

Team memory never reads checkout files, transcripts, terminal recordings,
messages between sessions, session-room chat or agents' own memory files
such as those under `~/.claude` or `~/.codex`.

**What gets recorded**

- Members use `cfd memory add` and agents use `cloudfield-internal memory add`.
  A note holds up to 1,024 bytes of text, its kind (decision, convention,
  gotcha, preference or outcome), up to 20 cited paths, the member credited,
  source session, agent and commit, and who pinned it and when.
- On success or failure the server records the report summary and next
  action with up to 20 files and the HEAD commit from the latest snapshot.
  Isolated and [carried sessions](security.md#carried-sessions) contribute
  no outcome. Neither do sessions whose owner is missing, pending or a viewer.
  With knowledge on, a new [session outcome](knowledge.md#session-outcomes)
  goes only to the knowledge store. Otherwise it becomes an outcome note.
  Later reports update the same record even if the switch changes, clear
  the note's pin and retain earlier text until removal or session deletion.
- Keep secrets out of notes and reports. Gitleaks detects only secrets
  covered by its rules. A match rejects a typed or agent-written note
  with the rule, line and column. For an outcome, the server drops the
  file list and records `(withheld: gitleaks rule <rule> at <line:col>)`
  in place of the text.

The server stores notes in `<data-dir>/cloudfield.db` in `memory` and
its search index `memory_fts`. The [knowledge store](knowledge.md) keeps
a copy under the same ID in `knowledge_items`, `knowledge_versions` and
`knowledge_fts`. Text edits add versions. After each start the server
records each cited file's Git blob at the note's commit, or none for a
missing file or commit.

The knowledge store keeps every version of a rule, its author, session,
agent, approver, who withdrew it and why. Rejection, withdrawal,
replacement and deletion of the proposing session leave this history
intact. Deleting the workspace removes it.

**Who sees a note**

A session's notes require access to its extra repositories' workspaces
too. Only super admins can read a deleted session's notes directly.
Launch briefs and context packs use the knowledge copies for pins and
counts. A copy requires access to every workspace the session reached
when the note was written. This still permits access to a pinned copy
after session deletion. If the session was already gone when the server
made the copy, only super admins can read it.

Each new session's brief includes the first line of pinned notes.
Personal pins appear only in that member's briefs. With knowledge on,
a context pack replaces the brief. Only an admin can read
another member's brief. Only the owner or an admin may change a member
note. A merge transfers ownership and personal pins to the remaining member.

**What a session receives**

With knowledge on, the server records each [context pack](knowledge.md#the-context-pack)
prepared at launch or when an Enhanced session reopens. A pack includes
full rules and titles of pinned notes, proposals, decisions and recent
sessions. The server never reuses a stored pack for delivery.

- `knowledge_deliveries`, `knowledge_packs` and `knowledge_delivery_items`
  keep the full text and the form sent to the agent, delivery method,
  intended member, item versions and sessions named and why. For delivery
  with the first message they record whether it succeeded and why it
  didn't. `knowledge_resolves` keeps the last build error per session.
- Anyone who can view the session can see what the newest pack named in
  [Context](knowledge.md#the-context-section), limited to items and
  sessions they can read. Only the intended member sees personal rules,
  pins and decisions there. Others with workspace access can still find
  them in search.
- The intended member can read the stored text even after handoff. If
  the pack names no member, the session owner has that right only if
  the session never changed hands. Workspace admins can read packs that
  contain no other member's personal items. All readers need access to
  everything named. A merge transfers the intended member's records
  to the remaining member.
- A live session keeps its latest pack in its coordination directory,
  at `/run/cloudfield/context.md`, and, for Claude Code, Codex, Pi and
  omp, at `/run/cloudfield/instruction-arg`. Copilot and opencode also
  keep it in their instructions file. For Gemini, Cursor, Antigravity
  and custom commands the pack travels with the task in the launch
  command, outside the saved task. [How a session gets it](knowledge.md#how-a-session-gets-it)
  describes each route.

**Remove a note**

Collaborators and admins can remove notes they may change. Removal clears
the note, its knowledge copy and versions, affected pack text and unsent
messages. It cannot recall what an agent already received.

1. Find the workspace ID with `cfd workspace list`. Find the note with
   `cfd memory ls --workspace <id> --all`. Replaced notes stay hidden
   without `--all`.
2. Run `cfd memory rm --workspace <id> <note-id>`. To remove all notes
   and the outcome from a session, use
   `cfd memory rm --workspace <id> --run <session>` instead. If a member
   note prevents removal, ask its owner or an admin.
3. Check for `removed <note-id>` for each note. To erase a receiving session's
   transcripts and recordings, delete that session with
   `cfd delete <session-id>`. This deletes the session itself.

[What removal reaches](knowledge.md#what-removing-a-note-reaches) depends
on where the text went.

- Removing or purging a note or rule version deletes all packs containing
  it but keeps the list of what each named. Deleting a session deletes
  its packs and other packs naming it. These actions and switching
  knowledge off clear affected live file copies. Other records last
  until session or workspace deletion. Switch-off and handoff keep stored
  packs. While the switch is off, **Context** shows only the switch.
  The same access rules apply when you turn it back on.
- Removal, switch-off and handoff leave delivered text in agent context,
  launch commands and recordings until session deletion. This includes
  Enhanced Claude Code system prompts and saved VM memory. Standard
  terminal recordings can show a pack sent with the task or printed by
  the agent. Everyone with **View** on the session can read them.
- Notes never expire. Removing a member keeps their notes. Deleting a
  session removes its unpinned notes, copies, separate session outcome
  and earlier reports behind a pinned outcome. Pins survive until
  removal. Deleting the workspace clears all notes.
- Until workspace deletion, `knowledge_purges` records deleted note and
  session IDs, workspace, workspaces reached, reason and time, without
  text. Explicit removal also records who removed it and a SHA-256 hash
  of the lowercased text with whitespace collapsed. This lets import
  skip removed notes and can confirm a guess about a short note.
- A database backup can retain deleted notes. Restoring that backup can bring them back.

## Assistant preferences

Your server keeps preferences in `<data-dir>/cloudfield.db` in
`member_preferences`. Each row holds the text, workspace, on/off state,
source (assistant or Settings), quoted message ID and creation, change
and last-read times. Only you can read, change or delete them through
Cloudfield. Teammates, admins, sessions and connected apps cannot.
Operators who can open the database can read them.

**Undo** keeps the IDs and versions of the last 200 changes you undid
in browser `localStorage` under `cloudfield.preferences.undone.<member>`
so cards still say **Undone** after reload. It stores no preference text
there and sends none of this list to the server.

Forgetting deletes the row. SQLite overwrites its text with
`secure_delete`. The server checkpoints and truncates the write-ahead
log. Active readers can delay this step, which retries in the background
after a successful forget.

Before committing a deletion or text edit, the server appends the ID,
without text, to `<data-dir>/preference-tombstones`. Edits include the
old row's last change time. The server also records whether an edit
committed. The file grows with every change and never compacts.
With that file intact, every startup removes deleted
preferences and rows no newer than those replaced by committed edits,
even after a database restore. If a forget fails to commit after writing
its ID, the next start still deletes it.

Forgetting leaves these copies in place.

- The pre-update database until the new release starts and the operator's
  backups under their own retention rules.
- Tasks already launched with that text and copies made by agents or
  connected apps.
- The [assistant transcript and session files](#the-assistant) until
  **New conversation**, including temporary chats. Sign-in survives.
- [Portable exports](#portable-export) until you delete the files yourself.

Removing a member deletes preferences in the same transaction and records
each deletion before commit. A merge transfers all preferences, even
above 200. Forget enough to get below 200 before saving another.

## Assistant memory and rules

With [`assistant-memory`](assistant-memory.md) on, the server keeps your
entries and rules in `<data-dir>/cloudfield.db`. Teammates and admins
cannot list or read them through Cloudfield. Anyone with database access
can read them.

| Table | What stays |
| --- | --- |
| `assistant_memory` | Body, folder, name, scope, readers, state, author, source, reason, expiry and use count, with full-text search on name and body |
| `assistant_memory_versions` | Earlier bodies for up to a year and the current version while the entry exists |
| `assistant_memory_purges` | Forgotten entry ID, kind, rule ID, reason, version count, device and time, without entry text |
| `member_rules` | Words, reason, scope, end, kind, state and how often the rule applied |
| `member_rule_events` | Time and device for saves, edits, switches, undos, lapses, holds and releases, without rule text |
| `present_requests` | Proposed words and the assistant's reason pending **Save rule**. **Dismiss** clears both and records dismissal |

The server writes rules and an index of active entries to
`<data-dir>/assistant/<member>/instructions/MEMORY.md` and includes
them in `CLAUDE.md` and `AGENTS.md` there. [Memory instructions](assistant-memory.md#memorymd)
describe when it omits them.

Only you can make direct changes. Use the app or CLI on a signed-in
device. Other callers see `memory is changed only by you in the Cloudfield app or CLI on a signed-in device`
or `rules are changed only by you in the Cloudfield app or CLI on a signed-in device`.

Connectors such as ChatGPT get `memory is private: only you can read or change it, in the Cloudfield app`.
A turn from a connector cannot use memory tools. Once the assistant
reads an entry, connector replies for that conversation say only
`This conversation has read your memory, so the reply is shown only in Cloudfield.`
Otherwise rule text in replies becomes `[memory withheld]`. Decide cards
raised by rules or in conversations that read memory only in Cloudfield.
A rule's push says `<method> waits for you because of one of your rules`,
without the words.

**Forget an entry**

Forgetting is permanent. It clears the words and reasons from **all**
your pending rule requests. An enforced restriction survives removal of
its words until you lift it.

1. In **Settings → Memory**, open your entry and choose **Forget**.
2. Check **What goes** and **What stays**. Choose **Forget for good**
   to confirm.
3. Check the entry is gone and review remaining restrictions in
   **Settings → Rules**.

The server deletes the entry, earlier and later entries linked by edits,
their versions and search rows, and the original preference in one
transaction. SQLite overwrites deleted text. Before commit the server
adds entry IDs without text to the [same deletion file](#assistant-preferences)
and deletes those entries again at startup, including after a database
restore. Forgetting rule text clears it from `member_rules`, the request
that saved it and `MEMORY.md`.

The conversation and `items.jsonl` remain until **New conversation**.
Started sessions, copies made by agents or connected apps and earlier
backups keep their text. The server reapplies recorded deletions when
it starts after a restore.

Member removal records entry IDs before commit and deletes the member's
entries, versions, rules, events and requests. A merge transfers them
and the purge records to the remaining member. A duplicate name in the
same folder gets a suffix from the incoming entry's ID.

## Portable export

You can move your preferences, team notes and environment recipe between
servers. **The JSON file is readable.** Give others only what they may
read. Forgetting a preference or removing a note won't update the file.
Delete your copies yourself.

Only you can export or import your data. Teammates, admins, the assistant,
connected apps and session tools cannot do it for you. A session with
your CLI login can act as you. [Keep CLI logins out of homes your sessions mount](security.md#always-allow).

**Save a copy**

1. Run `cfd export --dry-run`. Review the sections, sizes and omissions.
   This writes no file. To limit the export, add `--only` with a
   comma-separated list of `preferences`, `notes` and `recipe`, for
   example `cfd export --only notes --dry-run`.
2. Run `cfd export` with the same options except `--dry-run`. Check the
   filename and SHA-256. The CLI creates `cloudfield-export-<YYYY-MM-DD>.json`
   in the current directory with mode `0600` where supported. It never
   replaces an existing file. Choose another path with `--out FILE`.
3. Check `left_out` for missing items and reasons before sharing.

Only the administrator has the full data directory. The server builds
your export in memory and keeps no copy there or in your home. It omits
transcripts, sessions, messages, tokens, signing keys, workspace secrets
and logins. [Sign-ins](#sign-ins) require a separate encrypted file.
Only the recipe and requested agent files come from your home.

| Section | What goes into the JSON |
| --- | --- |
| Preferences | Text, on/off state and workspace name, empty for all workspaces. Preferences for workspaces you can no longer reach stay out. |
| Notes | Active and proposed items whose current text you typed, including under a merged account, in workspaces you still reach. Each includes workspace name, kind, text, cited paths, scope and whether you pinned it for yourself. Pinning someone else's note doesn't export it. No IDs, member names, source sessions or commits accompany the notes. |
| Recipe | Lines and SHA-256 of [`~/.cloudfield/environment.sh`](environments.md#recipe), if present. Check for `1 script, N bytes` or `none`. Run `cfd env draft` to create one. |

The file also lists format and version, export time, server version,
scan results and exclusions. The [knowledge store](knowledge.md) supplies
notes. Rules become `convention`, decisions `decision`, facts and lessons
`gotcha`. Version 1 leaves out directives, scopes beyond workspace or
member, knowledge items scoped to someone else and text over 1,024
bytes, with reasons. Gitleaks scans preference text, notes with cited
paths, recipes and agent files, ignoring `gitleaks:allow`. Matches appear
under `left_out` with rule, line and column, without the flagged content.

Recipes and agent files require persistent homes and permission to
launch sessions, as **Files** does. Otherwise the default export omits
the recipe section and `--only recipe` reports why.

**Include agent files**

These files can change what agents do on their next run. Agent memory
can quote repositories, teammates and their notes, even from workspaces
you can no longer reach. With `--agent-memory`, the file drops the
guarantee that it excludes other people's notes.

Add the appropriate flag to both export and import. Check each path and
size in the dry run. The JSON stores the agent, relative path, SHA-256
and lines of each accepted file. Only these paths qualify.

| Flag | Files |
| --- | --- |
| `--agent-files` | `~/.claude/CLAUDE.md`, `~/.claude/rules/*.md`, `~/.claude/commands/*.md`, `~/.claude/agents/*.md`, `~/.claude/skills/<name>/*.md` |
| `--agent-files` | `~/.codex/AGENTS.md`, `~/.codex/AGENTS.override.md` |
| `--agent-memory` | `~/.claude/projects/<project>/memory/*.md` |

Each path component under the agent directory must be 1–255 bytes.
It cannot start with a dot or contain backslashes, control or format
characters, Unicode line or paragraph separators or the replacement
character. No settings, MCP, hook, workflow, login or
transcript file qualifies. Cloudfield never follows symlinks. It leaves
out non-text files and files over 256 KiB, including recipes. Exclusions
identify files by path where safe, without contents.

A recipe may contain tabs and newlines. Other controls, including
carriage returns, terminal escapes and bidirectional controls, could hide
or reorder commands. Export and import omit that recipe and report the
location, such as `control character at 2:17` or
`bidirectional control at 1:11`, without quoting it.

For Claude Code subagents, commands and `SKILL.md`, Cloudfield checks the
opening YAML block between `---` lines. It omits files declaring any
of these keys, even on import with `--overwrite`. Reports name the key
without its value.

| Key | What it can do |
| --- | --- |
| `hooks` | Run shell commands |
| `mcpServers` | Start MCP servers |
| `permissionMode` | Skip permission prompts |
| `allowed-tools` | Allow tools without asking |
| `initialPrompt` | Send a prompt as you when a subagent starts a session |

Checks ignore case, hyphens and underscores. A carriage return ends a
line even without a newline. The block must close. Except for blank
lines and comments, use plain keys at column zero and indent values or
use list items under a key. Unreadable blocks are left out. Codex
`AGENTS.md` has no such frontmatter.

**Import a readable file**

The file's preferences and notes become yours. Everyone with access to
the destination workspace can read imported notes. Import never deletes,
pins or runs anything. **Read the script and agent files in the JSON
first.** Someone else's agent may have written the memory. Your own
sessions can change your recipe. When you run it, it runs as you with
passwordless `sudo`.

- [Claude Code](https://code.claude.com/docs/en/memory) normally loads
  `CLAUDE.md` and rules without `paths` in every session. With auto
  memory on, each project session loads the first 200 lines or 25 KB of
  `MEMORY.md`, whichever comes first. Other memory loads as needed.
  Sessions receive [skill descriptions](https://code.claude.com/docs/en/skills).
  Claude can invoke relevant skills and delegate to
  [subagents](https://code.claude.com/docs/en/sub-agents) by description
  on its own. Invoking a skill loads its full text. Skills and commands
  can then run shell commands.
- [Codex](https://learn.chatgpt.com/docs/agent-configuration/agents-md)
  reads the first nonempty file of `AGENTS.override.md` and `AGENTS.md`
  at the start of each run.

1. Run `cfd import FILE --dry-run`. Review each destination, value,
   size and action. Apply `--only` as on export. Include `recipe` if you
   use `--only` and want the script. Repeat the agent flags for files
   you want. Without them those files appear as left out.
2. Match workspace names. For missing or ambiguous matches run
   `cfd workspace list` and repeat the preview with `--workspace OLD=NEW`
   for each mapping. Use a name or an ID for `NEW`. Use
   `--leave-out NAME` for every source workspace to skip. Use the exact
   name in the file. This excludes all its items regardless of mappings.
   A name with no selected items fails. An unmatched item gets the same
   reason whether the workspace exists or is inaccessible. Global
   preferences need no match.
3. Run `cfd import FILE` with the same options except `--dry-run`.
   Check the preview and confirm. `--yes` skips confirmation and is
   required without a terminal. Check for `added`, `skipped` or `left out` and
   check which files the command wrote.

If the plan changes before confirmation, nothing is written. Run the
import again to see the new preview. After that check, a duplicate,
lost access or another failure can affect one item without undoing
earlier writes. Review the result before retrying.

**How to read the preview**

Each CLI item occupies one line. Text, cited paths, agent file paths and
source and destination workspace names appear in double quotes, for
example `"Use tabs" in "api"` and `convention: "Use bun" files "web/package.json"`.
Recognized note kinds and `(scope member)` appear unquoted. Other kinds
are quoted. ID mappings show the ID beside the destination name. Notes
show trimmed text and preferences show the form the server would save.

Backslash appears as `\\`, a quote as `\"`. Invisible characters and
spaces other than ASCII space appear as escapes. These include controls
like `\u000a`, `\u00a0`, format characters like `\u202e`, variation
selectors like `\ufe0f` even after emoji, other default-ignorable
characters, U+2028, U+2029 and U+2800. Distinct values have distinct
encodings. Combining accents and letters from different scripts can
still look alike. Server reasons appear unquoted with file values in
Go's quoted form and invisible characters escaped.

**What the server accepts**

- Preferences retain their on/off state. The same text in the same
  scope is skipped. Limits are 200 preferences of 500 characters each.
- Notes need push access, as for `cfd memory add`. Each gets a new ID
  and time and keeps its scope. For a former personal pin the result
  gives `cfd memory pin --workspace <id> --me <note-id>`. The limit is
  1,024 bytes. Items over limits show the store's reason.
- Matching ignores case and spacing for notes and knowledge items.
  Existing text is skipped, as are visible matches for removed notes or
  any version of replaced or withdrawn items. Look for
  `removed by <member> on <date>`, `superseded on <date> by <member>`
  or `invalidated on <date> (<reason>)`. Replacement uses the replacement
  date. Names reflect merges and appear only if recorded and visible.
  Otherwise only the date identifies the change.
- Files go to your home with its owner. New agent files get mode
  `0644`, new recipes `0755` as with `cfd env draft`. Check for
  `would write` or `would replace`, the path and byte count. A recipe
  shows `not run`. The confirming client must send the SHA-256 of the
  recipe it previewed or the server omits it. Review the saved script
  again before running `bash ~/.cloudfield/environment.sh` in
  `cfd terminal` and saving the environment with `cfd env save`.
- Identical files are skipped. Different files stay unless you use
  `cfd import FILE --overwrite`. This keeps the mode and refuses binary
  or invalid UTF-8 targets. Stop editing first. The server checks the
  previous content just before writing. A simultaneous save after that
  check can be lost.
- Gitleaks scans again before other item checks, including displayed
  workspace names, kinds and scopes and a second pass on preference
  text without invisible characters. A match shows the item's position,
  such as `note 2`, and reason without its text. Unknown sections are
  left alone and named in quotes or shown as
  `a section whose name the secret scanner flags`.
- The server refuses the entire file without quoting it for invalid
  format or version, invalid UTF-8, an unpaired escaped UTF-16 surrogate,
  duplicate top-level keys, repeated or unexpected fields in recognized
  items (including IDs), repeated agent files, disallowed paths such as
  `..`, settings or credentials, or a recipe or agent file whose lines
  fail its SHA-256 check. Limits are 4 MiB, 53,773 preferences, 27,413
  notes and 22,795 files.

**Dashboard and audit history**

Under **Settings → Memory → Export and import**, **Export…** previews
preferences, notes and the optional recipe with size, absence or reason
for omission. **Download** verifies SHA-256 in the browser. Changes to
total size, sections, counts, recipe size or exclusions stop the download
and show a new preview. Edits that leave all those unchanged are saved
as they stand at download.

**Import…** previews each item and lets you map missing or ambiguous
workspaces. It uses the CLI quoting and escapes, preserves stored order
for right-to-left letters and shows IDs for duplicate names. A recipe
shows destination and size, or only the reason for a secret match.
**Import** writes the previewed items without running the recipe or
replacing a different one. If the plan changes, select **Preview again**.
Check each result for skips or refusals.

You and super admins can check `cfd audit`. Exports record the file's
SHA-256 as target. Dry runs and refusals have no target. Every import the
server dispatches, even previews and refusals, records the SHA-256 when
the file bytes decode. Neither records the contents.

### Sign-ins

Use `cfd export --logins` to take sign-ins to another server. You get
the same readable JSON export plus a separate encrypted file. **Anyone
with the encrypted file and passphrase can act as you.** Cloudfield
cannot verify who owns a subscription. Account details come from the
agent's cache or the file. Check [what import accepts](#import-sign-ins)
before moving a login.

- **Moves** work on one server at a time. Claude Code and Codex replace
  refresh tokens. Refreshing on the source can invalidate the file.
  Using both servers can sign either out. Don't rely on the file as a
  backup.
- **Copies** include API keys, the GitHub token and Linear key. Revoking
  one at the provider ends every copy. Signing in again leaves copied
  keys valid.

Only you can export or import your sign-ins through the CLI or dashboard.
You need permission to launch sessions. Viewers, other members, admins
acting as themselves, the assistant and connected apps cannot do this
for you. No session tool offers it.

Anything the server recognizes as you can choose its own passphrase and
export credentials, including your Linear key and added Claude Code
subscription logins. It can also import its own login and run your
sessions on its account. These callers can act as you.

- Sessions with your CLI login in a mounted home.
- Any program on a tailnet device recognized as yours, including
  background programs and other OS users' programs. [Tag shared machines](networking.md#what-an-attacker-can-and-cannot-do)
  or keep your sign-in device to yourself.
- Devices admitted as you [through an edge](edge.md#access-policy)
  that accepts your GitHub sign-in alone.

**Export your sign-ins**

1. While connected to the source, run `cfd export --logins --dry-run`.
   Check each account, what moves, what stays out and why. Export
   requires a server with member homes. A dry run writes nothing.
2. Run `cfd export --logins` with standard input and standard error
   attached to a terminal. At the passphrase prompt press Enter for
   ten random words generated as in `age`. Save them separately.
   The terminal shows them once. Alternatively type a passphrase twice.
   The 15-character minimum alone won't prevent guessing from a stolen file.
3. Check both files and their reported SHA-256 values. The second file,
   `cloudfield-logins-<YYYY-MM-DD>.age`, sits beside the JSON, including
   with `--out FILE`. It gets mode `0600` on Linux and macOS. On Windows
   it inherits folder permissions. Use a folder only you can read.

The list and dry run allow redirection. Redirecting standard input or
standard error at the prompt, or failure to display a generated
passphrase, stops export before writing. The two filenames must differ
even ignoring case. Move existing files aside first.

The CLI writes JSON first. If the encrypted export fails, keep track of
that readable copy. For `your sign-ins changed since the list; run the export again`,
review a fresh list. Changes to kind, included field names or account
details trigger this check. A token refresh alone or an account swap
with identical details can go undetected. A SHA-256 mismatch prevents
saving the damaged download.

**What the encrypted file holds**

| Sign-in and source | Included data | Effect |
| --- | --- | --- |
| Claude Code subscription in `~/.claude/.credentials.json` | `claudeAiOauth` fields `accessToken`, `refreshToken`, `expiresAt`, `refreshTokenExpiresAt`, `scopes`, `subscriptionType`, `rateLimitTier`, `clientId`, plus plan, cached email and organization | Moves |
| Added Claude Code subscription in the active [login directory](#agent-logins) | Same fields from `credentials.json`, login name, plan from `subscriptionType`, email and organization from `identity.json` | Moves |
| Default Codex login in `~/.codex/auth.json` | `auth_mode` (`chatgpt` or `apikey`) when present and either `OPENAI_API_KEY` or `tokens` (`id_token`, `access_token`, `refresh_token`, `account_id`) with `last_refresh` | ChatGPT moves, API key copies |
| GitHub in `~/.config/gh/hosts.yml` | Only `github.com`'s `oauth_token`, `user` and `git_protocol`, using the active user's token if needed | Copy |
| Linear in `<data-dir>/linear/<member-id>.key` | API key | Copy |

The export counts and drops other fields, including gateway URLs, MCP
tokens, plugin secrets and other GitHub hosts. Individual values must be
strings, numbers, booleans or null, except `scopes`, a string list.
Other shapes count as dropped. Unreadable or malformed files are listed.
Empty files and logins without a usable key or token contribute no sign-in.

Codex exports only the selected login. Explicit `auth_mode` wins.
Otherwise selection checks a personal access token, Bedrock keys,
`OPENAI_API_KEY`, then ChatGPT, in that order. Unused fields count as
dropped. Personal access tokens, Bedrock and other unsupported modes
require a new sign-in.

[Named Codex logins](agents.md#named-codex-logins), Claude Code Console,
assistant sign-ins and agents outside the table stay out. Sign in again
where supported. Agents added with `cfd agent add --login` are listed
without reading their files. Workspace secrets, server keys and your
commit signing key stay out. `cfd github connect` creates a new signing
key on the destination.

Your passphrase travels over your authenticated connection to the
server. The operator could see it. The server encrypts in memory without
writing the export to your home or the data directory, or storing,
logging or returning the passphrase. Encrypting needs about 256 MiB.
The server encrypts or opens one file at a time. Other requests wait.

The file uses ASCII-armored [age v1](https://github.com/C2SP/C2SP/blob/main/age.md)
with scrypt work factor 18 (`filippo.io/age` v1.4.0). Outside Cloudfield,
`age -d cloudfield-logins-<YYYY-MM-DD>.age` prints **readable credentials**.
The JSON has `format` (1), `exported_at` and `sign_ins`. Each sign-in
has `agent` (`claude`, `codex`, `github` or `linear`), `slot` (`default`
or the added login's name), `account` and `fields`.

**Check notices and recover access**

Before returning an export or adding any sign-in, the server attempts
to notify each device with notifications enabled and your linked Slack
account, even in quiet hours. “Your sign-ins were exported” or “Your
sign-ins were imported” includes UTC time, caller and recovery steps.

- With the assistant on and a saved conversation, the same notice
  appears in its panel until dismissed (`assistant.notice` without
  `run_id`). **Open Agents** leads to login removal. Without a device
  or Slack link, neither channel can alert you. Ending or replacing a
  [Slack link](slack.md#link-your-slack-account) first sends the linked
  user a final message explaining how, from where and that notices stop.
- Device lookup or security audit failure blocks file return or import.
  Push delivery can fail with only a server log entry. Slack and panel
  failures don't block either action. The CLI reports
  `slack notice failed: <error>` or
  `assistant panel notice failed: <error>`. The dashboard shows both.
- Check `cfd audit` even if you got no notice. After notification, the
  server writes a security entry with the encrypted file's SHA-256,
  route (`cli` or `dashboard`) and no contents. A client-reported
  release appears only for valid release tags up to 40 bytes. Local
  builds don't qualify. Desktop and `cfd gui` count as clients.
- Export dry runs and refusals have ordinary entries without targets.
  Import previews and early refusals have ordinary entries with the
  file hash when decodable. A changed list stops export before the
  notice and security entry. A busy `cfd gui` import slot can stop a
  request before the server sees it, leaving no entry.
- **Settings → Memory** shows the latest security entries under
  **Last sign-ins export** and **Last sign-ins import** with time and
  caller. Opening the page, closing either dialog or choosing **Refresh**
  reloads them. They can't identify an uncertain attempt conclusively
  or prove that a file was saved or a login added.

For a lost device or unexpected notice, run `cfd device revoke <id>`
and [revoke it on the edge](edge.md#revoking-access). After a possible
export, rotate the Linear key in Linear, revoke exposed API keys and the
GitHub token at their providers and sign out of the agents. After an
unexpected import, remove unfamiliar logins, sign the agents in again
and reconnect Linear and GitHub.

**Use the dashboard**

Use HTTPS or localhost. In an insecure context the dashboard won't
request a passphrase. Through `cfd gui` each dialog is tied to the
server reached when it opened. A gateway unable to identify the server
gets no passphrase. If you relink in a terminal, it sends neither file
nor passphrase. Reopen the dialog. The passphrase stays in dialog state
until close, outside URLs, browser storage and logs.

1. In **Settings → Memory → Export…**, select **Sign-ins** (off by
   default). Review the list. Type the passphrase twice or select
   **Make one for me**. The browser shows ten generated words until
   the dialog closes. **Copy** keeps them out of notifications.
2. Choose **Download both files** to start the JSON download and
   prepare the encrypted file. With no selected readable data, choose
   **Make the sign-ins file** for that file alone.
3. Choose **Save the sign-ins file**. Browsers may block two downloads
   from one click. Check your downloads and save again if needed before
   selecting **Done**. The browser checks each SHA-256 before saving.

During and after preparation, only **Done** dismisses the dialog.
Escape, the close button and outside clicks don't. The browser asks
before close or reload. Navigating elsewhere, including Back, still
closes it and discards unsaved data.

If the second export fails, read the server error and retry with
**Make the sign-ins file**. Changed sign-ins trigger a new list.
**List again** retries a failed list. A refusal after encryption says
no file was returned. If you navigated away, lost the connection or
`cfd gui` stopped waiting, the server may have produced the file, sent
a notice and recorded it. Refresh **Last sign-ins export** after the
server answers and export again for a new file.

#### Import sign-ins

Use **only a file you made**. The server can add Claude Code subscriptions
as [added logins](agents.md#several-logins) outside your home and save a
missing Linear key. It needs no existing home. It never replaces your
default login. The plan, email and organization are claims in the file.

1. While connected to the destination, run
   `cfd import --logins cloudfield-logins-<YYYY-MM-DD>.age` with the
   actual filename. Enter the passphrase at the terminal. Standard input
   and standard error must both be terminals.
2. Check the export date, format, SHA-256, each proposed action and
   which logins move. Confirm only those you recognize. `--dry-run`
   stops after preview. `--yes` skips confirmation. `--overwrite`,
   section, workspace and agent file options don't apply.
3. Check the results and `cfd agent logins`. Stop using logins listed
   under `moved here` at the source. Check **Settings → Connections →
   Linear** for key acceptance. Follow `sign in again here` for skipped
   providers, subject to [server restrictions](#agent-logins).

In the dashboard, **Settings → Memory → Import…** accepts the `.age`
file. Enter the passphrase, choose **Preview**, review each row and
choose **Import**. **Cancel** stops a preview. A confirmed import waits
for an answer and the browser asks before closing or reloading.
Navigation still closes the dialog. If you leave or get no answer,
check **Settings → Agents**, Linear and **Refresh** beside **Last
sign-ins import** before retrying. For busy import slots, preview again.

**What gets added**

- **Claude Code** checks the credentials for a subscription, records the
  supplied identity and appends each login last. The default becomes
  `imported`. Added logins keep their names. The audit records
  `agent.login.added` with the ID. If the operator controls added logins,
  the preview can say `added logins set by your operator`.
- An existing name or matching email and organization ID blocks the
  addition. The first accepted row in the file reserves both. For
  `you have a login named "imported"`, rename an added login with
  `cfd agent logins rename <login> <new-name>` and retry. You cannot
  rename the default. For `your login "work" is the account the file says this one is`,
  use that login. If the plan, email or organization field exceeds 256
  bytes or contains a control character, the server skips the login
  without displaying that value.
- **Codex and GitHub** stay out. Where supported, run
  `cfd agent login codex` for ChatGPT,
  `cfd agent login codex --with-api-key` for an
  [API key](harnesses.md#codex) or `cfd github connect` for GitHub.
- Cloudfield saves your [**Linear** API key](linear.md#save-your-api-key)
  without asking Linear first. If you see
  `you have a Linear key saved here, which is kept`, the server skips
  the file's key. To use it,
  disconnect Linear in **Settings → Connections → Linear** and import
  again. Saving a key after preview changes the plan. Saving it after
  the plan check skips just that row.

To try an imported login first, list every login once in
[priority order](agents.md#manage-logins), for example
`cfd agent logins order imported default work`. It must be eligible.
A workspace or server variable or `~/.claude/settings.json` that signs
Claude Code in selects the [default login](agents.md#which-login-a-session-starts-on).
To [switch the default account](agents.md#switch-the-default-logins-account),
sign in again with `cfd agent login claude`.

**If import fails**

- For `the passphrase is wrong or the file is damaged`, check both.
  The server accepts at most 1 MiB at scrypt work factor 18. Over 64
  sign-ins, remove only unneeded logins on the source with
  `cfd agent logins remove <login>`, then export again. This deletes the
  [login's files](#agent-logins) on that server.
- Unknown agents, slots or fields, wrong field types, missing keys or
  tokens, duplicate sign-ins, repeated JSON keys at any depth and
  trailing data reject the whole file. Errors identify fields without
  values. The server rebuilds credentials from allowed fields alone.
- Confirmation checks the preview's file hash and action for each row.
  Error `-32003` means `what this server would do changed since the preview, so nothing was imported; run the import again to see the new preview`.
- The notice and security entry mark the start. The server then checks
  launch permission again while blocking role changes and removals.
  Losing permission adds nothing and records the refusal separately.
  After that, each row can fail independently. The CLI lists additions,
  moves and required sign-ins. On failure it reports counts failed,
  added and skipped. Earlier additions remain.

## Agent logins

Anyone who can read the server data directory, including its operator,
can read stored logins. Backups contain them too. The only call that
returns eligible credentials is your encrypted [sign-ins export](#sign-ins).
The database records login names, order, switches and which login each
session used.

VM recovery copies may include login files next to agent databases,
such as GitHub Copilot CLI's `.copilot/config.json`. Signing out or
removing a login leaves earlier copies intact. Protect
[backups and the recovery key](#deleting-your-data) like credentials.

**Where a default sign-in runs**

The default login lives in your home. Check which sign-ins the server
offers on **Agents** or with `cfd agent list`.

- For a normal terminal sign-in, **Agents** or `cfd agent login <name>`
  opens a new Environment terminal tab named `login-<agent>-<6 characters>`.
  The server records every tab in
  `<data-dir>/transcripts/terminal-<member-id>-<tab>.cast` and related
  files beside it. When a `login-` tab exits or stops, the server deletes
  these files and drops the last screen from memory, even for tabs you
  named yourself. Deletion failures leave files and log a warning.
  Recordings left by an abrupt shutdown stay until you
  delete them. The server doesn't search for them.
- With [scoped sessions](scoped-sessions.md#what-a-scoped-session-sees-of-the-home),
  the Environment terminal holds no agent logins. The dashboard shows
  the CLI command or **See why**. For built-in Claude Code and Codex,
  `cfd agent login claude` and `cfd agent login codex` use a separate
  sandbox with the program and a temporary home. Other default terminal
  sign-ins, default Claude Code Console and default Codex
  `--with-api-key` are refused. For Console on a server that signs in
  locally, use `cfd agent login claude --as <name> --console`.
- If the server runs **sign-ins on workers**, it requires scoped sessions
  and accepts only the default Claude Code subscription sign-in. The
  worker runs it in a dedicated VM with a temporary home served by the
  server. The worker can see credentials created there. The server
  records the team, member, attempt and VM identifiers and times until
  cleanup. New and repeat interactive sign-ins for added logins are
  refused. Existing added logins can still work. Import checks whether
  the server permits the added login separately.

After the scoped sandbox is gone, the server copies the saved login
and, for Claude Code, account keys from `~/.claude.json` to your home.
It refuses symlinks and multiply linked files. If the agent saved nothing,
the old login stays intact. If the old file changed, check it and sign in again.
The server clears the temporary home. Unconfirmed worker cleanup can
block the next sign-in until removal succeeds.

**Added login files**

A [named Codex login](agents.md#named-codex-logins) lives in
`<data-dir>/logins/<member-id>/codex/<login-id>/`. Its `.codex/` holds
`auth.json`, settings and conversations. Beside it, `identity.json` records
the method and SHA-256 digest of the ChatGPT account ID or API key.
The server checks that digest before launch.

[`cfd agent login claude --as <name>`](agents.md#several-logins) creates
`<data-dir>/logins/<member-id>/claude/<login-id>/`.

| File | Contents |
| --- | --- |
| `credentials.json` | Subscription tokens, empty for Console |
| `anthropic/` | Console profile and token |
| `identity.json` | Reported kind, plan, email and organization. The server drops fields over 256 bytes or containing a control character. It does not verify the remaining claims. |

Signing in again keeps the previous `anthropic/` in
`<login-id>.replaced/` until no session uses that login. With
`session-runtime vm`, the new files go instead to a sibling
`<login-id>.gen-<sign-in-id>/`. The file `<login-id>.current` holds
the sign-in ID. The old directory stays until sessions release the login.

A sandbox sign-in records its terminal. An added Claude Code sign-in
also keeps a scratch copy of the configuration during sign-in. Cleanup
removes the sandbox, scratch data and transcript. If the sandbox or
transcript can't be removed, the server adds nothing. It can leave the
login directory and recording for cleanup at restart. Check the server
log for warnings and the sign-in error, such as
`its container could not be removed, so nothing was added; the server removes it at its next start: <error>`
or `its terminal transcript could not be removed, so nothing was added; the server removes it at its next start: <error>`.

**Who uses the files**

The server reads login files to check usage on request, including from
the CLI and **Agents**, and to check kind and sign-in status during
launch, moves and sandbox setup. It reads `identity.json` for listings,
duplicate account checks, ordering and per-use billing labels. Only your
listing shows email and organization. Everyone who sees a session sees
the login name. A [session using it](security.md#several-logins) can
identify the account.

For Claude Code subscriptions the server reuses usage data under 60
seconds old unless a window reset or a fresh read is needed. Otherwise
it sends the access token to `https://api.anthropic.com/api/oauth/usage`
at most once per 10 seconds per login. After failure it marks the last
available result stale and waits at least 60 seconds to retry. It never
reads Console usage. Sessions send the token with each request to
Anthropic or to `ANTHROPIC_BASE_URL` if a workspace or server variable
sets it. Otherwise that variable is empty.

**Remove or merge logins**

Removal deletes the files and database row. Neither removal nor a
merge signs you out at Anthropic or OpenAI. Backups keep their copies.

1. Check `cfd agent logins` for Claude Code or `cfd agent logins codex`
   for Codex. End use of the login first.
2. Run `cfd agent logins remove <login>` for Claude Code or
   `cfd agent logins remove <login> --agent codex` for Codex. Confirm
   the named login.
3. Check the same list again. If removal failed, resolve the reported
   problem and retry. A partial cleanup keeps the row for retry.

Removing a member deletes their logins. A [member merge](teams.md#link-or-merge-sign-ins)
is irreversible. It transfers added Claude Code and named Codex logins
after the remaining member's own logins, preserving automatic settings.
Duplicate names get the first free suffix starting at `-2`, shortened
to fit 32 characters. The other home and signing key are archived under
`<data-dir>/merged/<merge-id>/` as `home` and `signing-key`. They still
contain credentials. The server copies agent conversations without
overwriting existing ones and removes the former member's assistant
directory and Linear key. Check cleanup errors and protect or delete
the archive when no longer needed.

A failed login file move or deletion doesn't undo a merge or member
removal. The server logs a warning and retries at startup. **A Claude
Code login renewed on a VM server is an exception.** Its row transfers
but its files stay under the former member. Launches fail. Remove that
login from the remaining account to clear the old files and add it again
where supported. If you remove the remaining member instead, startup
cleanup deletes those files.

## Dictation

With [dictation](dictation.md) installed, recording streams speech to
your server with workspace, repository and session names as spelling
hints. Transcription runs there. Audio (up to 120 seconds) and partial
text stay in server memory only. The server discards them when you stop
or cancel, after 30 seconds of browser inactivity or when the server stops.

The server never writes audio to disk, logs, audit entries or errors.
The speech engine logs to `/dev/null` with Docker logging disabled.
The server keeps no transcript. Your browser inserts the returned text
where you were typing. Like typed text, it can become a saved draft,
go to a provider or stay in a session.

## Permissions

| Android permission | What the app uses it for |
| --- | --- |
| `INTERNET` | Reach your server, the edge and services such as GitHub |
| `ACCESS_NETWORK_STATE` | Read active network DNS servers for update checks in both modes and for the Edge gateway |
| `RECORD_AUDIO` | Microphone access for [dictation](#dictation) |
| `POST_NOTIFICATIONS`, `WAKE_LOCK` | [Push notifications](#push-notifications) |

The app asks when the dashboard requests the microphone unless you
already granted access. It grants capture only to that dashboard origin
and saves no audio. Revoke microphone access in Android's app settings.

## Deleting your data

**Delete your Cloudfield edge account**

You can delete your account in a browser without installing the app.
If you own a server, arrange another way to administer it and
[transfer ownership](edge.md#ownership-and-deleting-an-account) first
with `cfd member transfer <member-id>`. Choose an admin with a linked
GitHub account. Without a transfer the server stays registered without
an owner. Other members keep access.

Deletion removes your active edge account, registered devices, browser
sessions, agreement record and matching member directory entries. Server
memberships, roles, workspace data, other sign-ins and provider accounts
remain. Invitations can last until the next directory refresh. Pending
requests, blocks, logs and backups follow [separate retention rules](#what-an-edge-stores).

1. Open the [public edge Account page](https://auth.cloudfield.ai/account).
   On Android the app icon's shortcut menu opens **Connection**, which
   links there too. For another edge, run `cfd logout --delete-account`
   to find its Account page.
2. Sign in with GitHub in that browser. Sign in again if more than five
   minutes have passed. Type the confirmation shown and choose
   **Delete this account**. If you used the CLI, run `cfd logout` to
   remove its local token.
3. Ask each server administrator to confirm removal. The edge asks
   every server you owned, joined or reached to unlink that GitHub
   identity and revoke its devices and connectors. Offline servers must
   reconnect. You can't relink that account to a server until it
   confirms removal.

Signing in to the edge again creates a new account. If you can't sign
in, contact <team@cloudfield.ai> for the public edge or your edge operator.

**Clear a phone**

1. Turn off notifications. If keeping your account, revoke the phone on
   the edge's **Devices** page and [on your server](edge.md#revoking-access).
2. Clear app storage or uninstall. Check for downloads and delete them
   separately.

**Remove server data**

Administrators control the data directory and can delete a session,
member home or [the whole directory](server-recovery.md#uninstalling). Session
deletion can leave copies in member homes, Git repositories, downloads
and third-party services.

1. To remove membership and the environment, ask a super admin to
   reassign your workspaces and resolve [dependencies](teams.md#remove-access)
   including sessions, schedules and agent profiles.
2. Have the super admin run `cfd member remove <id>`.
3. Ask the operator to check for failed home or login cleanup, backups,
   exports, [audit history](connectors.md#audit-history) and
   [team notes](#team-memory).

**What can remain**

- With `carry-git-work` and `durable-commits` enabled, deleting a
  session drops its VM recovery records. Blocks must be over 30 days
  old and unused in two scans at least 24 hours apart before removal.
  Other sessions can share blocks. Backups have their own copies.
  Anyone with both `artifacts/` and `artifact.key` from the data
  directory or a backup can read the copies.
- [Team usage records](#optional-team-usage-records), including session
  and member IDs and timestamps, stay indefinitely. Session or member
  deletion and disabling `usage-metrics` leave them intact. Cloudfield
  can't delete individual records. Database backups retain them until
  deletion by the administrator or expiry.
- Deleting a session removes its evidence packets. At the default
  30-day expiry, packet content becomes unavailable. Cleanup removes
  retained files and Git references. The server keeps expired metadata
  for another 30 days before it can delete it.
- Git objects held only by that evidence remain until background
  `git gc` in the workspace repository. It starts 30 seconds after the
  last removal there and waits up to 2½ minutes for active pushes before
  proceeding. A push still running may fail with `unpacker error` or
  `missing necessary objects` and is retried. New pushes wait for the
  running cleanup. Allow 30 seconds plus five minutes including waits.
  Failure or timeout logs `gitengine: evidence prune failed`. The server
  retries at the next hourly evidence sweep or startup.

## Children

The app is not directed at children and has no age-specific content or
features.

## Licence and open source notices

The app and dashboard are licensed under GPL-3.0. [Open source notices](notices.md)
list their libraries and licences. The app's first screen links to the
notices and licence text.

## Changes

The [history of this guide](https://github.com/3xDevOps/cloudfield/commits/main/docs/privacy.md)
is public. See the [Privacy Policy](https://cloudfield.ai/privacy) for
updates about services operated by Aether Cloud Inc.
