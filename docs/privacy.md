# Privacy policy

Guide last updated: December 26, 2026.

This guide describes the Cloudfield Android app (`ai.cloudfield.android` or
`ai.cloudfield.android`), the dashboard, self-hosted servers and edge connections.

## Who publishes it

Aether Cloud Inc. publishes Cloudfield and operates the public edge at
`auth.cloudfield.ai` and `edge.cloudfield.ai`. For those services, see our
[Privacy Policy](https://cloudfield.ai/privacy), [Terms](https://cloudfield.ai/terms)
and [Acceptable Use Policy](https://cloudfield.ai/acceptable-use). Contact
<team@cloudfield.ai> for privacy questions, access or deletion requests about
our services.

**Delete your Cloudfield edge account:** open the [Account page](https://auth.cloudfield.ai/account)
in a browser, even without the app. See [what deletion removes and what stays](#deleting-your-data)
before you confirm. Signing out or uninstalling does not delete the account.

Your organization or the person operating your server controls the data on
that server, who has access and how long backups are kept. Contact them
about [server records and deletion](#deleting-your-data). A separately
operated edge has its own operator and policies.

- [Your server](#remote-development-data) stores transcripts, recordings and
  [team notes](#team-memory). Members with view access can read session
  history after you close a session. Administrators with disk access can
  also read credentials and other server files.
- Agent and [Assistant](#the-assistant) providers can receive prompts, code,
  attachments, notes and tool output. Optional integrations send data to
  their respective services under those services' own policies.
- An [edge](#what-an-edge-stores) handles sign-in and relays traffic. An
  invitation can send your GitHub username or email, role and invitation
  expiry there before you sign in. SSH protects session contents in transit;
  the edge processes remote MCP requests, results and tokens in plaintext.
  See the [connector terms and disclosures](https://cloudfield.ai/connectors-policy).

## What the app stores on the phone

- **Which mode you chose and, in Tailscale mode, the server name you type on
  the first screen**, in the app's private storage.
- **Update checks in both modes.** The app saves the last result, any
  error, check times and dismissed notices. It writes the active network's
  DNS server addresses to `update-resolv.conf` in its private files for
  checks made by the bundled CLI.
- **In Cloudfield Edge mode, the CLI's state**, under the app's private files
  directory in `.config/cloudfield/`: `config.json` (the servers you linked),
  `edge-device-key` (this phone's SSH private key, mode `0600`),
  `edge-tokens.json` (the edge's sign-in token for this device and when a
  regional relay last failed, mode `0600`) and `edge.lock`. Beside them,
  `resolv.conf` holds the DNS servers of the phone's current network, which
  the app reads (permission `ACCESS_NETWORK_STATE`) and rewrites when the
  network changes.
- **With notifications on, the push registration**, in the app's private
  storage: the distributor's address for this phone, the two Web Push keys,
  and the last error registering. The UnifiedPush connector library keeps
  the private key in its own database, encrypted (AES-GCM) with a key held
  in the Android Keystore. Showing notifications needs the
  `POST_NOTIFICATIONS` permission, which Android asks for when you turn them
  on; the connector adds `WAKE_LOCK`, to finish handling a message while the
  phone sleeps.
- **The WebView's ordinary cache** of the dashboard's files (none in Edge
  mode, which turns it off), and the
  dashboard's own local record of how you use it. That record holds how the
  dashboard looks (theme, text size, sidebar width and whether it is
  collapsed, whether a session's Details panel is open and which of its
  sections are folded, where a session's panels sit and their sizes, the
  panel layouts you saved, the embedded Environment terminal's height,
  terminal font size, line wrapping in Changes, whether single-key shortcuts are on); where you were (the
  workspace you last opened, whether the sidebar lists only your own sessions,
  and the view you last chose for each of your last 200 sessions, by session id);
  the mode you last launched each agent in; which update notices you
  dismissed, by version; and the onboarding wizard's progress. The dashboard writes these
  preferences in origin-local `cloudfield.ui` storage: they are separate for each
  server origin, including its port. Clearing app storage removes them.
- **The unfinished New session form**, in `localStorage` under
  `cloudfield.launch-draft.v1:<encoded identity>`. The identity includes the
  dashboard origin, server hostname and signed-in member. It holds the task,
  repository choices, agent, login, mode, model,
  effort, permission, subsession choice and resource limits. Changes save
  immediately. Cancel, Delete draft, a successful launch or clicking outside
  the desktop form with a blank task deletes the draft. Outside clicks with
  task text, active dictation or a launch in progress keep it, as does Escape.
  X, or closing the phone sheet, keeps it the same way when images are
  attached, and otherwise adds a form with a task to the list under
  `cloudfield.launch-drafts.closed.v1:<encoded identity>`, with the time it
  closed; each stays until Restore or Discard on a New session form, or until
  the launch it was closed during succeeds.
  On a local gateway that did not pick its port for this launch, the
  dashboard keeps drafts in memory only, because another program could later
  serve script from that loopback port. That is the Android app's gateway
  (Cloudfield Edge mode), `cfd gui --port`, and a gateway too old to say how
  it picked its port. Elsewhere,
  reopening the same dashboard address in the same browser profile restores
  it collapsed. It is not
  synchronized to another browser, device or the desktop app. Clearing site
  data deletes it; private browsing usually deletes it when the private
  session ends. Storage errors are shown; the form still keeps its in-memory
  draft while the page remains open. If a saved draft cannot be read, the form
  waits for the user to start a fresh draft before replacing it.
- **The last snapshot the dashboard loaded**, in `localStorage` under
  `cloudfield.snapshot.v1:<origin>`, so the next launch paints at once, marked
  *Saved state from ...*, until the live state arrives. It holds:
  - the server info: version, your member (without git name or email) and
    the tailnet host name;
  - the workspace list (name, base branch, id; not the git origin URL);
  - every session the dashboard held, as the server sent it: task text
    (the first 512 bytes of one the list sent), title, branch, status,
    pending question ids and wait conditions, but not the last tool the
    agent used;
  - how many finished sessions the server counted past those, per workspace
    and under each session;
  - the member list without git names and emails;
  - the gateway's capability list.

  It holds no token, key, environment variable, transcript, file or terminal
  output, and no disk usage. It is rewritten after a load, ten seconds after
  the last change and when the page is hidden, deleted when the dashboard
  sees a different member or server, or any refusal of access (a rejected
  token, a refused or removed member, a revoked device, or one an older
  server holds for approval); after a refusal nothing is saved again until a
  load succeeds. Switching servers deletes it before the page reloads. It is
  skipped above 1 MB. Where drafts stay in memory, the dashboard never saves
  it and deletes any copy. `localStorage` itself stays on in the Android app's WebView;
  the app turns off only its HTTP cache and service workers' network loads.
  Each `cfd gui` start without `--port` is a new address, so this copy and
  the drafts above saved under earlier addresses stay in the browser until
  its site data is cleared. On a shared computer, another user or program
  that listens on an address `cfd gui` used after it stops can read this copy
  and those drafts if the browser opens that address again. The desktop app's
  window loads only its own gateway's address. Its gateway also gets a new address
  each launch, so the app deletes all its `localStorage` when it starts: it
  keeps this copy and the drafts only until its next start. It is keyed by
  origin, so two members who share one browser profile and one
  dashboard address see each other's saved state until the first live load
  replaces it; sign in with separate browser profiles. In a browser,
  *Clear site data* deletes it.
- **Terminal history the dashboard loaded**, in IndexedDB under
  `cloudfield-terminal-history`: a session terminal's output and scroll position,
  so a reopened terminal shows it at once. It is kept wherever the snapshot
  above is. Where drafts stay in memory, the dashboard writes none, and deletes
  any as soon as it reads the gateway's capabilities. The desktop app deletes it at
  each start, with its `localStorage`. In a browser, *Clear site data* deletes
  it.

In Tailscale mode the phone's Tailscale login identifies it to your server
([networking.md](networking.md#the-dashboard)). In Edge mode the phone stores
the private device key and presents its sign-in token to the edge. An app
login in the remote development browser is separate server-side state.
Clearing app storage or uninstalling removes app-private data, including the
device key. Sign in again as a new device. The app opts out of Google's
cloud backup and device-to-device transfer (`allowBackup=false` and
`data_extraction_rules.xml`); these settings do not cover files you saved
outside the app or copies held by your server or other services.

## What leaves the phone

- **To your server.** In Tailscale mode dashboard requests to your server go
  over HTTPS to the server whose name you typed, which you or your team run;
  in Edge mode the dashboard talks to the gateway on the phone
  (`127.0.0.1`), which reaches the server over SSH through the edge (next
  items).
  That includes what you type into a terminal, the messages you send an
  agent, an image you pick from the phone to paste into a terminal, the
  contents of files you edit in the dashboard, approvals, and the session controls
  you use. The server keeps them as part of each session's record, on its own disk
  ([install.md](install.md#what-lives-in-the-data-directory)); who on your
  team can see them is in [teams.md](teams.md#roles) and
  [security.md](security.md#the-dashboard-gateways). The app refuses a plain
  `http://` address, permits cleartext only for `127.0.0.1` (the Edge mode
  gateway), and refuses mixed content.
- **Text and links shared from another app.** Android's Share action puts
  up to 8,000 characters, including the subject if supplied, in the URL
  that opens the New session form. In Tailscale mode that request goes to
  your server **before you launch**, so a server or proxy that logs the
  full URL can retain the text. In Edge mode the URL opens on the phone's
  local gateway. The dashboard removes the text from the address and lets
  you review the draft. Sharing alone does not launch an agent.
- **In Edge mode, to the edge and through it.** The bundled CLI contacts the
  edge to sign in, list your servers and relay the SSH connection to the one
  you linked. [What an edge stores](#what-an-edge-stores) lists the data it
  holds. SSH encrypts the dashboard stream between the phone and your server.
  GitHub sign-in happens in the phone's browser, under GitHub's own policy.
  A [regional relay](edge.md#regional-relays), if used, sees the phone's
  and server's network addresses, connection ID, timing and byte counts.
  It receives a short-lived pass, not the device token.
- **In both modes, to GitHub for updates.** The app checks when it comes
  to the front if a check is due (about hourly) and when you tap **Check
  for updates**. In Edge mode the local gateway can also check while the
  dashboard is open. It normally reuses an answer for an hour. GitHub and
  its release download hosts can see the phone's IP address and requests
  for release information, including signed release files. The app opens
  Google Play or your browser to get the update.
- **DNS lookups.** For update checks in both modes and gateway connections
  in Edge mode, the bundled CLI uses plain DNS on port 53 on stock Android.
  This bypasses Android Private DNS (DNS-over-TLS). The network and its DNS
  servers can see the hostnames the CLI looks up.
- **In Tailscale mode, your identity reaches the server through Tailscale, not
  through the app.** The server asks its own tailscaled which tailnet login
  owns the connecting device. This sign-in does not require an edge account.
  In Edge mode the phone's device key and your edge account identify
  you instead ([edge.md](edge.md)).
- **Tailscale mode serves only members who joined by tailnet login.** The app
  needs the server-hosted dashboard, `tailnet-sign-in` enabled and a member
  with your existing tailnet login from before GitHub sign-in
  ([networking.md](networking.md#who-is-let-in)). Being on the same tailnet
  is not enough. New members use Edge mode. Your server keeps
  a member's tailnet login until the login or the member is removed.
- **Your teammates see when you are online and what you have open.** The
  dashboard tells the server every 15 seconds that you are there and which
  workspace you have open, and an open session terminal adds you to that session's
  **Watching** list; the other members of that server see both
  ([teams.md](teams.md)). It is not kept as history.
- **Optional GitHub authorization opens GitHub in your external browser.**
  If an administrator chooses **Connect GitHub** during onboarding or in
  Settings, that browser visits GitHub to approve the native GitHub CLI's
  device authorization. GitHub receives the browser's requests under its own
  policy; the resulting token is kept in the member home on your server,
  not in the dashboard or Android shell.
- **Other connections.** The Android shell has no advertising or built-in
  analytics. WebView Safe Browsing is off. External links open in the phone's
  browser, under that browser's policy. Enabling [push notifications](#push-notifications)
  involves your push service or distributor. [Dictation](#dictation) sends
  microphone audio to your server.

## Other optional services

- If you connect [Linear](linear.md), your server uses your personal API
  key to request issues from Linear. Issue details included in a task can
  reach your teammates and agent provider.
- [Remote MCP connectors](connectors.md) send tool arguments to your
  server through the edge and return results to the client. The client may
  process them locally or share them with its operator or other services.
  Even read-only results can contain source code, messages, file paths and
  terminal output. Check [scopes](connectors.md#scopes) and the client's
  data settings before connecting. Revocation does not erase prior results
  or server audit records. The separate [in-session bridge](mcp-bridge.md)
  does not send requests through the edge, but the agent can pass tool
  results to its model provider.
- [Slack](#slack), [GitHub](#optional-github-repository-access) and other
  providers may keep their own records. Disconnecting them does not delete
  data already sent.

## Optional GitHub repository access

Connecting GitHub uses the native `gh` CLI in your member Environment on
your own server. Your server contacts GitHub to verify the account, list
repositories the account can access (including private collaborator and
organization repositories), look up a selected repository, and fetch its
selected source branch over HTTPS. GitHub receives these authenticated
requests under its own policy. There is no new Cloudfield-operated authorization
broker or analytics service, and this connection is separate from signing
in to an edge and from an agent's model-provider account.

The native token is stored in
`homes/<member>/.config/gh/hosts.yml` on your server. The server reads it for
GitHub API requests and source fetches. A source mirror stores only the
authorizing member and numeric GitHub account binding with its source
metadata, not a copy of the token. Cloudfield does not send that token to the
dashboard, the edge, or other members, or put it in workspace database
records, on-disk Git configuration, URLs, or command arguments. It is used
in server memory and the fetch child's temporary environment. No call returns
it but a sign-ins export you make, encrypted ([Sign-ins](#sign-ins)).

This is fetch-only source access, **not a read-only token scope**: native gh
permissions can include broad repository access. Your own agents already
have access to your native login in your member home. Imported code is
deliberately shared with the workspace's authorized members and sessions; the
token is not. Repository data remains on your server until the relevant
workspace/session data is deleted; removing upstream access does not erase
already imported code.

Logout, token expiry or revocation, member removal, or an account switch
prevents further refresh with that binding without moving the accepted
source revision. Disabling or deleting a source mirror does not delete the
native login or revoke authorization at GitHub. To remove the native login
and revoke GitHub authorization, see
[GitHub credentials and signing keys](security.md#github-credentials-and-signing-keys).

## Member pictures and workspace icons

Your server, never a browser, asks GitHub for the pictures the dashboard
shows ([teams.md](teams.md#attribution)):

- **A member's picture.** For each member who signs in with GitHub, the
  server asks `https://avatars.githubusercontent.com/u/<id>?s=96&v=4`, where
  `<id>` is the member's numeric GitHub user id: after the member signs in on
  a new device, when they or a super admin refresh it (at most once a minute),
  and again once a day with the ETag GitHub last sent, so an unchanged picture
  is not sent again.
- **A workspace's icon.** For each workspace whose origin, or else whose
  mirror's source, is a `github.com` repository, the server asks
  `https://api.github.com/users/<owner>` for the owner's numeric id, then that
  account's picture as above: when the workspace's repository is set, and
  once a day.

These requests carry no credential and no cookie, and the server follows no
redirect. GitHub sees your server's IP address and which accounts it looks
up. When GitHub answers `429`, `5xx` or `403` with
`X-RateLimit-Remaining: 0`, or not in full within 5 seconds, the server asks
nothing until GitHub's `Retry-After` or `X-RateLimit-Reset`, or for a minute
doubling up to an hour. It keeps only a PNG, JPEG, GIF or WebP picture of at
most 1 MiB and 4096x4096 pixels, by its content. To stop these requests, set
`CLOUDFIELD_NO_GITHUB_PICTURES=1` in `/etc/cloudfield/cloudfield-server.env` and
restart the server. It then leaves `member-pictures` out of `server.info`,
no longer changes a workspace's icon when its repository changes, and no
longer deletes owners' pictures. The pictures it already has stay in its
database, and members' colors stay drawn from them.

The server's database keeps, for each member, their GitHub id, the picture
GitHub sent with its type, sha256 and ETag, the hues the member's colors are
drawn from, when it arrived and when GitHub last answered, and the last
failure; for each repository owner the same without the hues. Every member
sees the pictures of the members they see, as they see names, and the icon of
each workspace they reach. A member's picture is deleted with the member, or
when a merge absorbs them; an owner's within an hour after no workspace's
repository is theirs.

## Push notifications

Off until you turn on **Notify this device when a session needs me** in the
dashboard's Settings, in a browser, in the dashboard added to a home screen,
or in the Android app ([networking.md](networking.md#notifications)).

Turning it on makes that browser register with its vendor's push service -
Google's for Chrome, Mozilla's for Firefox, Apple's for Safari, Microsoft's
for Edge - and hand your server what the service issued: an address for that
browser and two keys. Your server stores those three values with your member
ID. It removes them when you turn the switch off on that device, when the
push service reports the address gone, and when your member record is
removed.

When one of your sessions starts needing you, or a session your
[assistant](assistant.md#notifications) launched or messaged finishes, or
needs you and is another member's, or a message mentions you, your server
sends one HTTPS request per subscribed browser to that browser's address, and
one more to each of those browsers when the session stops needing you or you
have seen the message. Nothing is sent for a member with no subscribed
browser. The push service receives:

- **The address**, which is its own identifier for your browser, and your
  server's IP address.
- **The notification, encrypted** on your server so that only that browser
  can read it (RFC 8291): the session's title or the first line of its task, one
  line saying why it needs you, and the session's ID. For a mention it holds
  the author's name, the session's title, the start of the message (at most
  240 characters with the title), and the IDs of the session and the message. A
  [digest or a burst's summary](watches.md#notification-levels) holds up to 5
  such lines, each with its workspace's name. The push service sees its
  size, at most 4096 bytes, and when it was sent.
- **A signed token** (RFC 8292): the public half of a key your server
  generated for this purpose, the push service's own address, an expiry, and
  the fixed contact `https://github.com/3xDevOps/cloudfield`. It names neither
  your server nor you.
- **Delivery settings**: a 24-hour time to live, high urgency (normal for a
  reported success and for the message that clears a need), and a topic,
  which is a hash of the session's ID (of the message's for a mention, of
  your member ID for a digest), so that a newer notification for a session
  replaces an undelivered older one.

The push service relays the message to your browser under its own policy.

Your server's database keeps the ID of each mention and assistant card it told
you of until it ends, so that a restart does not repeat it and can still
withdraw it. What waits for a digest is stored with its text until the digest
is sent.

In the Android app, turning it on registers the app with the UnifiedPush
distributor app you installed, such as ntfy. The distributor's server issues
the address; the app generates the two keys, keeps the private one on the
phone, and sends the address, public key and authentication secret to your
server. The distributor and its server receive what a
push service does, listed above, and relay it to the app; they cannot read
the notification. ntfy's policy covers what ntfy.sh keeps. Turning it off
asks your server to remove the values and the distributor to drop the
registration. If the server is unreachable, it can keep sending until the
distributor reports the address gone. Notification text can be visible on
the lock screen, depending on your settings. The app sends a declined assistant card's ID and the decision
to your server, as the dashboard does.
**Send test notification** sends the same request with the text
`Notifications work on this device.` and no session.

While you use a dashboard, in any browser, the desktop app or the Android
app, it tells your server so at most every 20 seconds. Your server keeps the
time of the latest such report in memory, to hold your notifications while
you are there. It is not stored, and no other member sees it.

## Slack

Off until an admin runs `sudo cfd-server slack setup`
([slack.md](slack.md); `cloudfield-server` where `cfd-server` is not found)
and a member links a Slack account. For each linked
member the server sends Slack the titles of the sessions that need them, the
need lines (which can quote an agent's reason), the text and options of
pending requests, session IDs and the dashboard's address, and, in the
link confirmation, the member's Cloudfield display name and the server's host
name. Replies and button presses pass through Slack to the server.

Slack keeps the messages under the workspace's retention settings. Unlinking
or removing the bot does not delete messages already sent. The tokens stay in
0600 files under `<data-dir>/slack` on the server.

## What an edge stores

An **edge** is the GitHub sign-in service members use, and the relay that lets
a computer running `cloudfield` reach a server over SSH with no open port
([edge.md](edge.md)). The Android app uses it only in Edge mode. Whoever runs
an edge (Aether Cloud Inc. for `auth.cloudfield.ai` and `edge.cloudfield.ai`)
processes sign-in and connection metadata. SSH encrypts the relayed stream
between your device and server. Remote MCP is different: TLS ends at the edge,
which decrypts each request, response and token in memory to relay it
([edge.md](edge.md#mcp-connectors)). Its journal logs requests it refuses before relaying,
with the path and, from outside its trusted proxies, the client address, and
internal relay failures. Depending on the operator's configuration, a reverse
proxy may also log the client address, request path and query, status and user agent.

The same disclosures apply to the project's older addresses,
`auth.cloudfield.ai` and `edge.cloudfield.ai`.

The first successful GitHub sign-in creates an edge account. The edge uses
an OAuth token to request your GitHub profile and email address list
(`user:email`). It checks which address is primary and verified. The edge
account record keeps only the fields below, not the GitHub token or the
full list. Your server receives identity and connection details to check
access. [Connecting a repository](#optional-github-repository-access) is
separate.

| What | Why | Kept |
| --- | --- | --- |
| Your edge account: its assigned id, GitHub user id and login, display name and verified primary email if available, creation and latest GitHub sign-in times | To sign you in and to match invitations | Until you delete it on the edge's Account page, or its operator deletes it with `cloudfield-edge accounts delete` |
| Each signed-in device: its label (the machine's host name unless you chose one), its public key, a hash of its token, when it signed in and was last used | To let that device connect | Until you revoke it with `cfd logout` or the edge's Devices page |
| Browser sign-ins: session and account ids, cookie token hash, sign-in and expiry times | To keep you signed in at the edge | Expires after 30 days of inactivity. A new browser sign-in clears expired records. Signing out removes that session; deleting the account removes all its sessions |
| A temporary sign-in cookie in your browser, including the return path and, on the Cloudfield sign-in form, a record that you clicked the sign-in button with the current agreement notice | To complete GitHub sign-in and associate the agreement with the correct account | Cleared at callback or expires after 10 minutes |
| On the Cloudfield-operated edge, the account id, version of the terms and acceptable use policy you agreed to, and time of acceptance | To record your agreement and show a new version when needed | Replaced when you accept a new version; removed when the account is deleted |
| A device sign-in request: device label, public key, starting IP address, code hashes, status, request, expiry and polling times, and account id if approved | To confirm and complete the sign-in | Removed when the device collects its token or polls a refusal. Requests expire after 10 minutes; the next device sign-in clears expired records |
| Each server you claim: its id, host name, kind, claim time, access policy and owner | To route connections and show you your servers | Until the owner removes it, or the edge's operator removes or blocks it. Deleting your account removes you as its owner |
| Only for [signed order receipts](edge.md#order-receipts): server, installation and statement ids, provisioning file digest, issue and expiry times and owner account link | To confirm installation and prevent reuse | The ids, digest and times remain indefinitely, even after expiry. Removing the server, changing its owner, blocking either party or deleting the account clears the account link |
| Each server the edge let your account connect to: its id and your GitHub user id | To tell servers that may hold your identity when you delete your account | Until account deletion or server removal or blocking |
| A pending deletion: the server id, GitHub user id and request time | To ask the server to unlink your identity, including when it reconnects | Until the server confirms removal or is removed or blocked |
| Each server's directory: GitHub user id, login, email and role where supplied for members and invitations, invitation expiry and whether signing in is enough to join | To check access and list servers an account is invited to | Replaced when the server sends a new directory. Account deletion removes matching member entries, not invitations by login or email. An expired invitation can remain listed in the database until replacement |
| Bytes relayed per month, not per person | To enforce the operator's bandwidth budget | Indefinitely |
| A server id the operator blocked, and when | To refuse that server | Until the operator unblocks it |
| An account the operator blocked: its GitHub user id, and when | To refuse its sign-ins and claims | Until the operator unblocks it, also after the account is deleted |
| The edge's log: server ids, error messages, and the IP addresses of refused connections and failed TLS handshakes | To operate and defend the edge | For the retention period its operator sets |
| Only while its operator retires one of its addresses: which of the edge's own sign-in addresses (`https://<host>`: the edge's own address, not the device's IP address) each pending sign-in, signed-in device and browser sign-in was made at; for a device or browser sign-in made earlier, the address it was next used at, and for a device sign-in started earlier, the address it completed at, marked as such | To count, and later end, the devices and sign-ins left on an address the operator retires | As long as the sign-in or device |
| Only while its operator retires one of its addresses: each claimed server's last connection or claim, which of the edge's relay addresses it was made to, when, and the `cloudfield-server` build it reported | To list the servers still on that address (`cloudfield-edge retiring`) | Replaced at each connection; removed with the server |
| Only while its operator retires one of its addresses: for each claimed server and each of the edge's relay addresses it got MCP connector requests through, when the last one the edge sent on to the server came, recorded at most once an hour, whether or not the server accepted it | To count the connectors still on that address | Until the server is removed |
| Only while its operator retires one of its addresses: each pair of the edge's own addresses, when it last started with it, and when its current recording period began and last stopped | To report on a pair after it is taken out of service | Indefinitely |

A backup of `edge.db` (`cloudfield-edge backup`, and the copy the edge takes
before each schema upgrade in `backups/`) holds all of the above except the
log, as it was when the copy was made. Deleting an account does not rewrite
existing backups or logs. Copies can remain until deleted or expired under
the operator's retention policy.

Rate limits count requests per IP address, or per /64 for IPv6, in memory
only; nothing is written. While you are connected, the edge also sees your
IP address, which server you reach, when, and how many bytes flow. Your
server logs the client address of a relayed connection whose grant it
refuses (`edge: refused relayed connection ... client=<address>`). It logs
accepted connections only at debug level, which the server does not emit.

Revoking devices leaves the account in place. See [Deleting your data](#deleting-your-data)
for account deletion and [our Privacy Policy](https://cloudfield.ai/privacy#retention)
for the public edge's backup and log retention.

## Remote-development data

An [enhanced session](enhanced-sessions.md), and a background session over ACP, records its agent session on your server
in `<data-dir>/transcripts/<run_id>.items.jsonl`: the prompts members send, the
agent's messages and thoughts, tool call inputs, command output and diffs,
permission requests and their answers. The run instructions that go with a
prompt (the role card with the context pack or the team memory brief) reach
the agent but are not part of the transcript. Whatever the agent or a tool prints,
a secret included, can land there. Anyone with **View** on the session can read
it through the dashboard; answering or messaging the agent needs the `steer`
permission and the session's control lease. The log and terminal recordings persist
until the session is explicitly deleted, including through workspace
deletion. Checkout cleanup and archiving do not remove them. Standard sessions
keep their terminal recording; older servers may already have trimmed history.

Files selected or pasted into chat are uploaded to the session's persistent member
home before sending. So is the picture of each page element annotated in a
session's Browser, when its note is sent; the note's text names that file and
carries the element's markup and visible text as the page had them. Sending an Enhanced prompt passes image bytes to the agent
and its configured model provider; any other file reaches the agent as its
path, which the agent can read and pass on. Room records and the session item
log retain small attachment references and file paths, not copies of the bytes. Members with
**View** can fetch images attached to that session's retained messages. Removing a
draft thumbnail or deleting a session does not remove the member-home file; see
[image retention](security.md#terminal-image-uploads).

The session's browser companion runs on your server, not in the phone's WebView.
Browser input, app-terminal input, observations, frames, and explicit capture
requests travel through your Cloudfield server. A page opened there makes its
own network requests from the session's network namespace; those app endpoints
and any third parties the page contacts receive the usual browser requests
under their own policies. This is separate from the Android shell's lack of
analytics or third-party reporting.

A [desktop preview of a forwarded site](local-gateway.md#forwarding-a-port)
runs on your computer instead. The agent and members allowed to steer the
session can still inspect, capture and control the shared page.

The app browser can contain test-account cookies, tokens, personal data, page
URLs, or secrets printed by an app or terminal. Reading the live session,
streaming it, or taking a transient capture requires the `steer` permission
and access to the backing account, not merely permission to view a session.
Deliberately retained copies instead use capture access and
expiry. Members who can view the session can read retained captures.
Review what you retain for that audience. Human members and the session
agent have distinct
per-surface control identities; taking over a shared app surface does not
isolate that session's other processes or credentials from it.

The companion has no member-home or source-checkout mount. Its browser
context/profile is transient companion state, outside source control.
Resetting the browser context removes its pages and session state; a lost
browser process does not silently restore an authenticated session. Private
control sockets and lifecycle journals live below
`<data-dir>/scheduler/browser/`, not in the checkout or the session's visible
coordination files. See
[security.md](security.md#remote-development-and-browser-isolation).

Captures are explicit PNG files, not continuous recording. Each session can keep
at most **64 captures**, **128 MiB of PNG bytes in total**, and **8 MiB per
image**. Reaching either aggregate limit refuses a new capture with
`session capture limit reached; delete captures before taking another`; it does
not silently evict old captures. Files and their metadata are stored below
`<data-dir>/coord/<run-id>/captures/`, exposed read-only to the session as
`/run/cloudfield/captures/<random-id>.png`. Metadata identifies the session,
terminal or page, session/revision, capture time, dimensions, and page URL
where applicable. Optional Git HEAD and dirty-state fields describe only what
was actually observed at capture time; absent fields mean **unknown**, not a
clean checkout or the packet's later retained revision.

These captures remain transient session-owned files until explicit deletion or
cleanup of that session's coordination mount, which goes once the
session's end has removed its sandbox. The live browser's
frame stream is not automatically archived. Browser diagnostics are bounded
observations, not a full traffic recording: the companion retains up to 100
console warning/error entries and 100 failed/error-response request entries
per page.
URLs and logged messages can still reveal sensitive information.

To preserve a reviewed capture before cleanup, open **Captures…** from the
session's **More** menu or a terminal's **Terminal tools**, select it under
**Select transient captures to retain**, optionally enter verification notes,
and choose **Retain selected captures**. An agent with the advertised capability uses
`cloudfield-internal artifact retain` with selected `artifact_ids`, optional
`verification_notes`, and an `idempotency_key`. This copies only the selected
PNGs into the existing retained packet storage and returns a
`packet_id`; it does not verify the application or report an outcome.
Agents can pass that packet ID to the existing report `--evidence-ref`.
Retain before a success/failure report, capture deletion, or other cleanup
can remove the transient originals. A capture handle or live frame alone is
not a durable record.

Retained copies remain readable after development processes stop, subject
to capture access and expiry. Each session's retained copies are separately
bounded to **64 captures**, **128 MiB total**, and **8 MiB per PNG** across
packets; deleting transient captures does not reclaim retained-copy space.
Verification notes are bounded to **4096 UTF-8 bytes**. Original source,
capture time, session, geometry, URL and any observed Git boundary travel
with the copy. The packet's later retained Git revision does not rewrite or
attest to an earlier screenshot's Git boundary. Missing, truncated and
expired captures are not a successful verification result.

Resetting the browser does not delete already-written PNGs. Retaining an
image does not itself publish it to a pull request. Do not capture
credentials or publish app logins, cookies, tokens, or customer data; Cloudfield
cannot reliably redact secrets an app renders in pixels or text, or those
you include in verification notes. A member who explicitly downloads,
exports or publishes a capture creates a separate copy under that
destination's access and retention rules.

Messages one agent sends another stay on your server as workspace history
until the sending or receiving session is deleted. Every member of the workspace
can read their bodies, the same audience the **Activity** page has. Do not
ask agents to pass credentials to each other.

### Optional team usage records

[Team usage recording](install.md#read-team-usage) is off by default.
When an administrator enables `usage-metrics`, your server records each
time a session becomes awake or stops being awake. Each record contains
the session ID, member ID, UTC timestamp, previous and new states, and
the reason for the change. The server also records daily disk readings
and team totals.

The local reporting socket returns only team totals. Anyone who can read
the server database or a backup of it can read the individual records,
including the IDs and timestamps. These records
[remain after session deletion](#deleting-your-data).

### Agents' conversation files

An agent's CLI keeps its conversations in your member home, where they
outlive the session's sandbox:

| Agent | Conversations |
| --- | --- |
| Claude Code | `~/.claude/projects`, `~/.claude/file-history` |
| Codex | `~/.codex/sessions`, `~/.codex/archived_sessions` |
| pi | `~/.pi/agent/sessions` |
| oh-my-pi | `~/.omp/agent/sessions`, `~/.omp/agent/blobs` |

Deleting a session (`cloudfield delete <session-id>`) deletes the files of
the conversation it recorded, and of those its
[unwinds](enhanced-sessions.md#unwind-to-an-earlier-message) left, for these
four agents, unless another session records the same conversation: a person can open any of their conversations
from the agent's own resume list. It deletes only files and folders named by
an id of the form the agent gives conversations, a UUID, and made after the
session was created, by their birth time. A conversation begun before the
session, such as one it resumed, stays, as does everything on a file system
that records no birth time. A member merge makes new copies, so a
conversation it copied into the surviving home after the session was created
counts as made after it. Files every conversation shares keep what
they hold: Claude Code's prompt history, `~/.claude/history.jsonl`, and, on
Docker, Codex's SQLite databases in `~/.codex`, which hold a copy of each
conversation. OpenCode, GitHub Copilot CLI, Gemini CLI, Cursor CLI,
Antigravity CLI and custom agents keep their conversation files when a
session is deleted; remove them from the home yourself. An
[Isolated](security.md#permission-tiers) session's agent wrote a throwaway
copy of the home, so deleting it removes nothing from the home.

On the VM runtime, Codex's databases, like the other agent databases
[harnesses.md](harnesses.md#agents-in-session-vms) lists, are on the
[session's own disk](security.md#the-agent-container). Deleting the session
removes that disk. With both `carry-git-work` and `durable-commits` enabled,
[recovery copies](#deleting-your-data) can outlast the disk.

A member merge ([teams.md](teams.md#link-or-merge-sign-ins)) copies the
absorbed member's directories in the table into the surviving home and
replaces no file there. A merge that fails removes the copies. The originals
move with the absorbed home to `<data-dir>/merged/<merge id>/home`.

Claude Code deletes conversations older than its `cleanupPeriodDays`, 30
days unless set. Every container and VM Cloudfield starts with a member home
sets it to 3650 in `/etc/claude-code/managed-settings.d/cloudfield.json`
([harnesses.md](harnesses.md#claude-code)). That value wins over the period
you set in `~/.claude/settings.json` and over one in an image's own
`/etc/claude-code/managed-settings.json`; a team that wants its own period
sets it in a file of `/etc/claude-code/managed-settings.d` whose name sorts
after `cloudfield.json`. Inside Cloudfield, Claude Code's cleanup therefore
no longer bounds a member home: Claude Code conversations stay until their
session is deleted, and the home grows with every conversation kept. A
sandbox made before the upgrade to v0.11.0 still deletes conversations
older than 30 days from the home, until it is made again.

## The assistant

Your [assistant](assistant.md) keeps its conversation on your server under
`<data-dir>/assistant/<member>/`:

- `items.jsonl` is the transcript the panel shows: your prompts, the agent's
  replies, its tool calls and their results, and the action cards.
- `home/` is the agent's home: the sign-in you made for the assistant
  (`.claude/.credentials.json` or `.codex/auth.json`) and the conversation's
  session files (`.claude/projects/` or `.codex/sessions/`). History, todos,
  file history, shell snapshots and debug logs exist only while a session
  runs; each start deletes them.
- `signin/` records the account of the sign-in you made: the Claude account
  and organization ids, the ChatGPT account id, or a SHA-256 hash of a Codex
  API key.

On every assistant start the server sends the sign-in's refresh token to the
vendor's sign-in service and the new access token to its profile endpoint
(Claude Code), to learn which account the sign-in belongs to.
- `install/` holds each agent's installed adapter, and `install/<agent>.installed`
  its version.
- `instructions/` holds the instructions the server gives it, and `tools/` its
  tool socket.

The server and assistant container use these files. Other sessions and
members do not get access through the dashboard. Anyone with access to
the server's data directory, such as its administrator, can read them. Your
prompts and the files the agent reads go to the agent's vendor under the
account you signed the assistant in to.

**New conversation** deletes `items.jsonl` and everything in `home/` but the
sign-in. The output of a sign-in terminal, which shows the sign-in URL and,
for Codex, a one-time code, is recorded like any terminal in
`<data-dir>/transcripts/assistant-login-<member>-<agent>.cast` and deleted
when the sign-in exits; if the dashboard was not attached then, at the next
start or sign-in. Removing a member deletes the whole directory. Assistant state
from before the assistant had its own container is in your home;
[assistant.md](assistant.md#earlier-assistant-state-in-your-home) says how to
delete it.

## Team memory

Team memory is a store of short notes per workspace, kept in
`<data-dir>/cloudfield.db` (tables `memory` and its full-text index
`memory_fts`). The server also keeps a copy of every note
with the same id in the knowledge store (`knowledge_items`, `knowledge_versions` and the
index `knowledge_fts`). Removing the note removes its copy and every
version of it; a change to the note's text adds a version and keeps the
earlier text. After each start the server also records, for each cited
file, the git blob it had at the note's commit, or none where the commit
or file is missing. A note holds its text, its kind (decision, convention,
gotcha, preference or outcome), up to 20 file paths it cites, the member it
is attributed to, the session, agent and commit it came from, and who pinned
it and when. Notes reach the store two ways:

- An agent writes one with `cloudfield-internal memory add`, or a member with
  `cfd memory add`: at most 1024 bytes of text.
- When a session's agent reports success or failure, the server writes one
  outcome note for that session: the report's summary and next action, with the
  files and HEAD commit of the session's latest snapshot. A later report
  rewrites it and clears its pin. `knowledge_versions` keeps
  each earlier report's text until the note is removed or its session is
  deleted. Isolated sessions and sessions owned by viewers write no outcome note.

The knowledge store also holds rules ([knowledge.md](knowledge.md)):
each version's text, who wrote it, from
which session and agent, who approved it, and who withdrew it and why.
Withdrawing, rejecting or superseding a rule keeps every version of its
text. A rule stays when the session that proposed it is deleted, and is
deleted only with its workspace.

In a workspace whose knowledge switch is on, the server keeps every
[context pack](knowledge.md#the-context-pack) a session's launch, or an
Enhanced session's later open, gives it (`knowledge_deliveries`,
`knowledge_packs` and `knowledge_delivery_items`): the pack's full text
whole and as the agent's route carries it, which quotes rules
in full and pinned notes, proposals, decision notes and recent sessions
by title; each item version and session it names and why; the route;
the member it was resolved for; and, for a pack that goes with the
first message, whether it was given and why not. It also keeps, per session, the last error of a pack
that could not be built (`knowledge_resolves`). A pack is a record and is
never given again. Deleting a session deletes its packs and the packs of
other sessions that name it; removing or purging a note or rule version
deletes every pack holding it, keeping the list of what the pack named.
A live session also holds its last pack in its coordination directory,
in `/run/cloudfield/context.md`, in `/run/cloudfield/instruction-arg` for
Claude Code, Codex, Pi and omp, and, for Copilot and opencode, in its
instructions file. Removing or purging a note or rule version, deleting
a session, or turning the workspace's knowledge switch off clears those
copies in every live session concerned
([how a session gets it](knowledge.md#how-a-session-gets-it)).
The rest goes with the session or its workspace. A member who may view
the session reads what its newest pack named, each item and session only
if they may read it, in its
[Context section](knowledge.md#the-context-section). A member's own
rules, pins and decisions are listed there only for the member the pack
was resolved for; they stay searchable by everyone who reaches the
workspace, as team memory is. `knowledge_packs` records are readable by the member they
were made for, and by a workspace admin only when the pack holds none of
another member's own items. The member it was resolved for reads its
text also after the session changed hands; a pack recorded without its member goes
to the session's owner only if the session was never handed off. Either
reads it only when they may read everything it named.

Removing a note clears it from the note store, affected context packs and
unsent messages, not from every copy. A handoff, a switch-off or a removed note
does not make a running agent forget what it received: what was given
to a session stays with that session, in its agent's context, its launch
command and its recordings, until the session is deleted with
`cfd delete <session-id>`. A pack's record stays after a switch-off or a
handoff, readable as above. What an agent was given, such as an
Enhanced Claude Code session's system prompt or a session VM's saved
memory, is the agent's own state, like its conversation. For an agent
whose instructions ride the task (Gemini, Cursor, Antigravity or a
custom command), the pack is part of the command that starts the agent
and is not stored in the session's task. A Standard
session's terminal recording, which every member with View on the
session reads, can show a pack that rode the task or that the agent's
interface printed. Transcripts and terminal recordings of sessions that
already received a note keep it until the session is deleted with
`cfd delete <session-id>`
([what removing a note reaches](knowledge.md#what-removing-a-note-reaches)).

Every member who reaches the workspace, viewers included, can read its
notes, and every session in the workspace can search them
([workspace access](teams.md#workspace-access)). A note of a session with an
extra repository in a workspace the member does not reach is left out, and
the notes of a deleted session reach only super admins
([team memory](memory.md)). The team memory brief reads its pinned notes
and note counts from the knowledge copies, with the same session-reach
rule as before, and so does the context pack in a workspace whose
knowledge switch is on. The store answers for a copy only to a reader who reaches every
workspace the note's session reached when it was written, so the copy of
a deleted session's pinned note stays readable to those members; the copy of a
note whose session was already gone when the copy was made reaches only
super admins. The first line of each pinned
note also goes into the brief each new session in the workspace receives at
launch; a note a member pinned for themselves goes only into their own sessions'
briefs. That limits whose briefs carry the note, not who reads it: team
memory is never private. Only the note's owner or an admin may change a
member note, and only an admin may read another member's brief.

Team memory never reads transcripts, terminal recordings, messages between
sessions, session-room chat, the files in a checkout, or an agent's own memory
files such as those under `~/.claude` or `~/.codex`. Search runs locally.
Pinned titles and search results can reach the agent's model provider.
A [remote MCP connector](connectors.md) with read access can
also retrieve notes you can read.

Notes are scanned with gitleaks. A note an agent or member writes is refused
when gitleaks finds a secret, with the rule and the line:col it matched. A
report with a secret is still recorded, with its text replaced by
`(withheld: gitleaks rule <rule> at <line:col>)`. gitleaks only finds the
secrets it has rules for, so keep credentials out of reports.

Notes do not expire. A collaborator or admin deletes one with
`cfd memory rm <id>`, or every note attributed to a session with `cfd memory rm --run <session>`. Deleting a session deletes its unpinned notes and their copies, and the
earlier reports of its outcome note when that note is pinned. For each
deleted note, `knowledge_purges` keeps the note's id, the deleted session's
id, the workspace, the workspaces the note reached, the reason and the
time, never its text, until the workspace is deleted. Removing a note
keeps the same, with the note's own session, the member who removed it,
and a SHA-256 of its lowercased, whitespace-collapsed text, so an import
can skip a note a member removed; the hash can confirm a guess of a short note's text. Pinned notes stay
until removed. Deleting the workspace deletes all of its notes. A replaced note stays, hidden from
search unless asked for with `--all`, until it is removed. Removing a member
keeps the notes attributed to them.

Before a release migrates the schema, `cfd-server update` and **Update
now** copy the database to `<data-dir>/server-update/cloudfield.db.pre-update` and delete
that copy once the new release has started. A note deleted while the copy
exists is still in it, and a rollback restores it.

## Assistant preferences

Preferences you ask the assistant to remember are kept in
`<data-dir>/cloudfield.db` (table `member_preferences`): the text, the
workspace it applies to, whether it is on, where it came from (the assistant
or Settings) with the id of the message it was quoted from, and when it was
created, changed and last read.

Only you can read, change or delete your preferences. Teammates and admins
cannot through Cloudfield, nor can your sessions or connected apps. Server
operators with access to the database file can read it.

Forgetting a preference deletes its row. SQLite overwrites the deleted text
(`secure_delete`) and the server checkpoints and truncates the write-ahead
log; while another connection is reading, the forget still succeeds and the
server retries the checkpoint in the background. The server also appends
the preference's id, never its text, to `<data-dir>/preference-tombstones`
before the delete commits, and does the same for an edit of its text,
recording when the replaced row was last changed. When the server starts it
deletes again every preference recorded as deleted, and every row no newer
than one a committed edit replaced, so restoring an older database does not
bring it back. If a forget's database commit fails after its tombstone was
written, the next server start still deletes the preference. The file gains
one short line per forget or edit and is never compacted. Forgetting does
not remove:

- the `cloudfield.db.pre-update` copy an update keeps until the new release
  starts;
- backups an operator made of the data directory;
- sessions already launched with the text in their task;
- the assistant transcript (`<data-dir>/assistant/<member>/items.jsonl`)
  and the agent's session files in `home/` until you start a **New
  conversation**, which deletes both but the sign-in, as it does for a
  temporary conversation;
- copies a connected app or an agent made elsewhere;
- files you wrote with `cfd export` ([Portable export](#portable-export)).

The dashboard keeps, in the browser's `localStorage` under
`cloudfield.preferences.undone.<member>`, the ids and versions of the last 200
changes whose **Undo** you used, so a card still reads **Undone** after a
reload. It holds no preference text and is not sent to the server.

Removing a member deletes their preferences in the same transaction and
records each as deleted in the same file before it commits. Merging two members moves all of them to the member that
remains, even past the 200 limit; new saves are then refused until enough
are forgotten.

## Assistant memory and rules

With the server option `assistant-memory` on
([Assistant memory and rules](assistant-memory.md)), the server keeps each
member's memory and rules in `<data-dir>/cloudfield.db`:

- `assistant_memory`: each entry's body, folder and name, scope, who can
  read it, state, who wrote it and from where, why, until when and how
  often it was used, with a full-text search index of its name and body.
- `assistant_memory_versions`: each earlier version's body. Versions older
  than a year are deleted, except each entry's current one.
- `assistant_memory_purges`: one row per forgotten entry with its id, kind,
  how many versions it had, the device and the time; never its text.
- `member_rules`: each rule's words, why, scope, end, kind, state and how
  often it applied; `member_rule_events`: when each was saved, edited,
  switched off or on, undone, lapsed, held or lifted, and from which
  device, without words.
- `present_requests`: each rule the Assistant asked you to save, with its
  words and the Assistant's reason while it waits for **Save rule**.
  **Dismiss** clears both and keeps the request as dismissed.

`MEMORY.md` in `<data-dir>/assistant/<member>/instructions/` holds your
rules and an index of your entries, written from these tables.

Your entries and rules are yours alone. Teammates and admins cannot read
or list them through Cloudfield; anyone with access to the database file
can. Only you change them, in the Cloudfield app or CLI on a signed-in
device; any other caller gets
`memory is changed only by you in the Cloudfield app or CLI on a signed-in device`
or `rules are changed only by you in the Cloudfield app or CLI on a signed-in device`.
Connectors such as ChatGPT get
`memory is private: only you can read or change it, in the Cloudfield app`,
and a turn a connector sent cannot use the memory tools. Once the
Assistant has read an entry in a conversation, a connector's reply from it
reads only `This conversation has read your memory, so the reply is shown
only in Cloudfield.`; otherwise a rule's words in a connector's reply read
`[memory withheld]`. A card a rule raised, or in a conversation that read
memory, is decided only in Cloudfield. Its push reads `<method> waits for
you because of one of your rules`, without the words.

**Forget** deletes the entry, every earlier or later version linked to it
by edits, their versions and search rows, and the preference it came
from, in one transaction. SQLite overwrites the deleted text
(`secure_delete`). The server appends the entries' ids, never their text,
to `<data-dir>/preference-tombstones` before the delete commits, and at
every start deletes again each entry recorded there, so restoring an older
copy of the database does not bring it back. Forgetting a rule's words
clears them from `member_rules`, from the request that saved it and from
`MEMORY.md`; an enforced rule keeps its restriction without words until
you lift it. Forgetting does not remove:

- the current conversation, until **New conversation**, and the
  transcript where it was said (`items.jsonl`, [The assistant](#the-assistant));
- sessions already started with the text;
- copies a connected app or agent made;
- server backups taken earlier, until a restore and the next start.

Every Forget also clears the words and reason of each of your rule
requests waiting for **Save rule** on the server at the time of the Forget.

Removing a member deletes their entries, versions, rules, rule events and
rule requests with the member row, and records their entry ids in the same
tombstone file before it commits. Merging two members moves all of them to
the member that remains; an entry whose folder and name the survivor
already uses is renamed with a suffix from its id.

## Portable export

`cfd export` writes a portable file of your preferences, the
team-memory notes you typed and your environment recipe:
`cloudfield-export-<YYYY-MM-DD>.json` in the
current directory, or the file `--out` names, with mode 0600. It never
replaces an existing file. It is not a full copy of your data: it holds no
transcripts, sessions, messages or logins, and no file from your home but
the recipe and the agent files you ask for. Your sign-ins go only to a
second, encrypted file, and only with `--logins` ([Sign-ins](#sign-ins)).
A full copy
is the server administrator's, who owns the data directory.

The file is JSON. It holds each preference's text, whether it is on, and the
name of the workspace it applies to (empty for all), and each live note you
wrote yourself in a workspace you still reach: the workspace's name, the
note's kind, text, cited files and scope, and whether you pinned it for
yourself. It holds no ids, member names, sessions or commits, and never a
note another member wrote, even one you pinned. Notes are read from the
knowledge store ([knowledge.md](knowledge.md)): a rule is written as a
`convention`, knowledge and a lesson as a `gotcha`. An item of yours the
file cannot hold, a directive, a scope other than workspace or member, a
member scope naming another member, or text over 1024 bytes, is left out and listed under `left_out` with why. A
preference for a workspace you no longer reach is left out. Every text is scanned with gitleaks first, ignoring any
`gitleaks:allow` marker in it;
an item it flags is left out and listed under `left_out` with the rule and
line:col it matched, never its text. `--only` with a comma-separated list
of `preferences`, `notes` and `recipe` narrows the file; give a teammate
only what they may read. `--dry-run` prints what the file would hold and
writes nothing.

When `~/.cloudfield/environment.sh`, your [environment
recipe](environments.md#recipe), exists, the file holds it as its SHA-256
and its lines, and the output reads `environment recipe   1 script, N
bytes`; without one it reads `environment recipe   none: no
~/.cloudfield/environment.sh; cloudfield env draft writes one`. The recipe is
read by the rules agent files follow below: a symlink is never followed,
and a recipe over 256 KiB, not text, holding a control character other
than tab or a Unicode bidirectional control, or one the secret scanner
flags is left out and listed under `left_out`. A carriage return, a
terminal escape or a reordering can hide a line from whoever reads the
recipe, so the reason names it by line and column, as in `control
character at 2:17` or `bidirectional control at 1:11`, and never quotes
it. Without the right to launch
sessions, or on a server without persistent homes, the default export has
no recipe section, and `--only recipe` lists the recipe under `left_out`
with the reason.

`--agent-files` and `--agent-memory` add files from your agents'
directories in your home, from this allow list and nothing else:

| Flag | Agent | Files |
| --- | --- | --- |
| `--agent-files` | Claude Code | `~/.claude/CLAUDE.md`, `~/.claude/rules/*.md`, `~/.claude/commands/*.md`, `~/.claude/agents/*.md`, `~/.claude/skills/<name>/*.md` |
| `--agent-files` | Codex | `~/.codex/AGENTS.md`, `~/.codex/AGENTS.override.md` |
| `--agent-memory` | Claude Code | `~/.claude/projects/<project>/memory/*.md` |

No name may start with a dot. No settings, MCP, hook, workflow, login or
transcript file is on the list, and no other agent has files on it yet.
A subagent, command or skill (`SKILL.md`) file can carry those settings in
its YAML frontmatter, the block between `---` lines that starts on its
first line: `hooks` runs shell commands, `mcpServers` starts MCP servers,
`permissionMode` can skip permission prompts, `allowed-tools` lets tools
run without asking, and `initialPrompt` sends a prompt as you when the
subagent starts a session
([sub-agents](https://code.claude.com/docs/en/sub-agents),
[skills](https://code.claude.com/docs/en/skills)). Such a file is left out
and listed under `left_out` with the key, never its value, and so is one
whose frontmatter does not end or has a line that is not a plain key at
column 0 or a value under one (indented, or a `- ` list item). A carriage
return ends a line, with or without a newline after it. Keys are matched
ignoring case, `-` and `_`. Codex's `AGENTS.md` has no frontmatter.
A symlink is never followed, and a file over 256 KiB or not text is not
taken; each is listed under `left_out`. A file the secret scanner flags is
left out by its path, never its content. The file stores each as the
agent, its path inside the agent's directory, its SHA-256 and its lines;
the dry run lists each file and its size. Agent memory is what Claude Code
wrote down in your sessions: it can quote repositories, teammates and
their notes, from workspaces you no longer reach too, so a file holding it
no longer lists "notes other members wrote" as never included. Both flags
need the right to launch sessions, as **Files** does.

The server builds the file in memory and does not keep it: nothing of it
is written to the data directory or your home. Only you can export your data: teammates, admins,
the assistant and connected apps cannot. A session cannot either, unless
its agent finds a `cloudfield` CLI login in your home: the server cannot
tell that call from one you made, so keep CLI logins out of the homes your
sessions mount ([security.md](security.md#always-allow)). Each export is
recorded in the audit history (`cfd audit`), which you and super
admins read, with the file's SHA-256 as its target and none of its content. A dry run
and a refused export are recorded too, with no target.

Once written, the file is outside Cloudfield: forgetting a preference or
removing a note later does not reach it. Delete it yourself.

The dashboard has the same two actions under **Settings → Memory → Export
and import**. **Export…** shows what the file would hold before **Download**,
which checks the file's SHA-256 in the browser before saving it.
**Import…** shows the preview item by item, lets you map each workspace name
that matches none, or several, of yours, and writes only on **Import**, and only
what the preview showed: if the server would now do something else, it
writes nothing and offers **Preview again**. Once the write starts, an item
can still be skipped or refused on its own; the result lists each. The
dashboard writes each value from the file as `cfd import` does
below, quoted and with the same escapes, so no two items look alike,
keeps right-to-left letters in their stored order, and shows the id
beside a workspace name that two workspaces you reach share. Export has a
box for the recipe beside preferences and notes, and its row shows what
the file would hold: its size, none, or left out with the reason. Import
shows a file's recipe by where it is written and its size, writes it only
on **Import**, and never runs it; beside **Import** it says it writes
`~/.cloudfield/environment.sh`, not run. A recipe the secret scanner flags
shows only its reason, without path or size. Import never replaces a
different recipe already there: that row reads left out, and when the one
there is text, `cfd import FILE --overwrite` replaces it. If what
the file holds changed between the dry run shown and **Download** (its
size, sections, counts, the recipe's size or what is left out), export saves
nothing and shows what it holds now. An edit that changes none of these
is saved as it is at **Download**.

`cfd import FILE` adds a file's preferences and notes as yours, and writes its recipe. It
first prints every item and what would happen to it, then asks before it
writes; `--yes` imports without asking (required without a terminal) and
`--dry-run` stops after the preview. `--only` narrows it as on export.
`--leave-out NAME` (repeatable) leaves out every item the file has in
workspace `NAME`, spelled exactly as in the file, whatever it would match
on this server; a name no imported item has is refused. The
write is checked against the preview: if what the server would do changed
in between, such as a note removed or a workspace renamed, it is refused,
nothing is written, and the command asks you to run it again. Past that
check each item is written on its own, so a duplicate or lost access that
arrives during the write leaves that item skipped or left out after others
were added; the result lists each item as added, skipped or left out.
Each item is one line. Each text, cited file, agent file path and
workspace name, from the file or the one it would go to, is shown in
double quotes, so no text can pass for another part of the line: a
preference reads `"Use tabs" in "api"`, a note `would add to "backend"`
then `convention: "Use bun" files "web/package.json" "web/bun.lock"`, with
`(scope member)` after the kind when it is `member`, and an agent file
`would write` then `"~/.claude/CLAUDE.md" (22 bytes)`. A kind `cfd memory add` takes and `(scope
member)` come from fixed sets and are shown bare; any other kind is
quoted. When `--workspace OLD=<id>` picked the workspace by id, the id
follows its name, `would add to "dup" (<id>)` or `"Use tabs" in "dup"
(<id>)`, since two workspaces may share a name. A note shows the text it
would store, without leading or trailing whitespace; a preference shows
its stored form. Inside the quotes each text has exactly one written
form, so two different texts never print the same: a backslash is
written `\\`, a quote `\"`, and every character other than a visible one
or the ASCII space is written as an escape such as `\u000a`. Escaped
characters include control characters, spaces other than ASCII's such as
`\u00a0`, format characters such as the bidi override `\u202e`, variation
selectors (`\ufe0f`, even after an emoji), other default-ignorables,
U+2028, U+2029 and U+2800. Letters drawn alike still look alike: a letter
with a combining accent beside the precomposed letter, or another
script's lookalike letter. Why an item is skipped or left out is the
server's text, not quoted; each value from the file in it is in Go's
quoted form, such as `"a\\b"`, and its invisible characters are escaped
as above.

- A preference is saved as yours, on or off as in the file; one you
  already keep for the same workspace is skipped.
- A note is added as a note you typed, now, with a new id and its scope,
  and never pinned: one you had pinned for yourself is listed with the
  `cfd memory pin --workspace <id> --me` command that pins it
  again. Everyone in its
  workspace can read it. A note whose text is already in the workspace,
  as a note or as a knowledge item, ignoring case and spacing, is
  skipped. So is one whose text matches, among what you can see in that
  workspace, a removed note (`removed by <member> on <date>`), or any
  version of a replaced item (`superseded on <date> by <member>`) or a
  withdrawn one (`invalidated on <date> (<reason>)`). The member is named,
  as the member a merge made them, only when it was recorded and you can
  see them; otherwise the label ends at the date. A replaced note is dated
  by when it was replaced. Adding one needs the right to push
  there, as `cfd memory add` does.
- A workspace is matched by name among the workspaces you reach.
  `--workspace OLD=NEW` (repeatable) puts what the file has in `OLD` into
  `NEW`, a name or, when two workspaces you reach share a name, an id from
  `cfd workspace list`. An item with no single match is left out;
  the reason reads the same whether or not such a workspace exists. A
  preference for all workspaces needs no match.
- An agent file is written only when you pass its flag again,
  `--agent-files` or `--agent-memory`; without it the file is listed as
  left out. An entry names only the agent and a path the allow list above
  matches; any other, such as `settings.json`, a path with `..` or a login
  file, refuses the whole file. A subagent, command or skill whose
  frontmatter the export would have left out is left out here too, even
  with `--overwrite`. Each goes to that path in your own home,
  never through a symlink; a new file gets mode 0644 and the home's owner.
  The preview lists where, the size, and `would write` or `would replace`.
  The same content already there is skipped; different content is left
  out unless `--overwrite`, and so is a file already there that is not
  valid UTF-8. `--overwrite` replaces a file only if it still holds what
  the preview showed when checked just before the write; an edit saved
  after that check, in the same instant as the write, is lost. By default
  Claude Code loads `CLAUDE.md` and every rule without `paths` frontmatter into
  every session, and the first 200 lines or 25KB of `MEMORY.md` into
  every session for its project while auto memory is on; it reads other
  memory files only when it needs them
  ([Claude Code: memory](https://code.claude.com/docs/en/memory)). Codex
  loads the first non-empty of `AGENTS.override.md` and `AGENTS.md` at the
  start of every run
  ([Codex: AGENTS.md](https://learn.chatgpt.com/docs/agent-configuration/agents-md)).
  Every Claude Code session holds each skill's description, and by
  default Claude can invoke a skill on its own when it is relevant; the
  skill's full content loads when invoked, and a skill or command can run
  shell commands then
  ([Claude Code: skills](https://code.claude.com/docs/en/skills)). Claude
  delegates to a subagent in `agents/` on its own, from its `description`
  ([Claude Code: subagents](https://code.claude.com/docs/en/sub-agents)). Import
  runs nothing, but agent memory can be another person's agent's notes:
  read the files in the export file before you import.
- The recipe needs no flag; `--only` without `recipe` leaves it out. The
  preview reads `recipe   would write ~/.cloudfield/environment.sh (N bytes);
  not run`. It is written as `cfd env draft` writes one, mode 0755
  and owned like your home, never through a symlink, and by the agent-file
  rules above: the same script already there is skipped, a different one
  is left out unless `--overwrite`, which keeps its mode. Nothing runs it:
  the result reads `wrote ~/.cloudfield/environment.sh; read it, then run it
  in cloudfield terminal and cloudfield env save`. A recipe is a script
  that runs as you with passwordless `sudo` once you run it, so read one
  someone gave you first; your own sessions can write it too
  ([environments.md](environments.md#recipe)). A file whose recipe lines
  do not match its SHA-256 is refused whole, and so is a file that holds
  any top-level key twice. A client that did not show the recipe in its
  preview cannot have it written: the write names the recipe it showed
  by its SHA-256, and without that the recipe is left out. A recipe
  holding a control character other than tab or a bidirectional
  control is left out, as on export.
- Every text is scanned with gitleaks again, with the workspace name,
  kind and scope the reply would show, and a preference's text once more
  with invisible characters removed, before any other check; an item it
  flags is left out and
  named by its place in the file (`note 2`), never its text. The limits
  of `preference add` and `memory add` hold (200 preferences of 500
  characters; a note of 1024 bytes), and each item over one is left out
  with the store's own reason.
- A file over 4 MiB, not valid UTF-8 or escaping half of a UTF-16
  surrogate pair, of another format or version, with
  more items than an export of that size can hold (53,773 preferences,
  27,413 notes or 22,795 files), or with a key a preference, note, file or
  the recipe does not have, such as an id, is refused whole and nothing is
  written;
  the message never quotes the file. A section this server does not know
  is listed as left alone, by its name in quotes, or as `a section whose
  name the secret scanner flags`, unquoted and without the name. Import
  never deletes or pins anything, replaces an agent file or the recipe only with
  `--overwrite`, and never runs anything from the file.

Only you can import, into your own preferences, notes and home; the same callers
that cannot export cannot import. Each import the server dispatches,
preview and refused file included, is in the audit history with none of
its content, and with the file's SHA-256 when the file's bytes decode.

### Sign-ins

`cfd export --logins` also writes your sign-ins to a second file,
`cloudfield-logins-<YYYY-MM-DD>.age` beside the export file, encrypted
with a passphrase. On Linux and macOS it gets mode 0600; on Windows it takes
its folder's permissions, so keep it in a folder only you can read. The export file is the same, byte for byte, as
without `--logins`. Before it asks for the passphrase, the CLI lists each
sign-in the file would hold, what it leaves out and why, and the
consequences below; with `--dry-run` it stops there and writes nothing.

| Sign-in | Read from | In the file | Kind |
| --- | --- | --- | --- |
| Claude Code subscription login in your home | `~/.claude/.credentials.json` | `claudeAiOauth`: `accessToken`, `refreshToken`, `expiresAt`, `refreshTokenExpiresAt`, `scopes`, `subscriptionType`, `rateLimitTier`, `clientId`; the plan, email and organisation Claude Code cached | Moves |
| Each added Claude Code subscription login | `<data-dir>/logins/<member-id>/claude/<login-id>/credentials.json` | The same fields, the login's name, the plan from those fields' `subscriptionType`, and the email and organisation in its `identity.json` | Moves |
| Default Codex login | `~/.codex/auth.json` | The login Codex uses, never both: `OPENAI_API_KEY`, or `tokens` (`id_token`, `access_token`, `refresh_token`, `account_id`) and `last_refresh`; with `auth_mode` (`chatgpt` or `apikey`) | A ChatGPT sign-in moves; an API key is a copy |
| GitHub | `~/.config/gh/hosts.yml` | The `github.com` entry's `oauth_token`, `user` and `git_protocol` | Copy |
| Linear | `<data-dir>/linear/<member-id>.key` | The key | Copy |

Every other field of those files is left out and counted, never copied:
Claude Code also reads a gateway URL, MCP tokens and plugin secrets from its
file, and `hosts.yml` can hold other hosts. A named field is carried only as
a string, number, boolean or null (`scopes` as a list of strings); one
holding anything else is left out and counted the same way. Codex's login
is the one Codex itself picks from the whole file: `auth_mode` when set,
else the first present of a personal access token, Bedrock keys and
`OPENAI_API_KEY`, else the ChatGPT sign-in. Only that login's fields are
carried; the other's are left out and counted. A personal access token,
Bedrock or any other mode is left out whole, to sign in again, and a login
with no key or token is skipped. A file that does not parse is
left out and listed. An empty login file holds no sign-in and is skipped.

The export skips [named Codex logins](agents.md#named-codex-logins).
Sign in again on the other server.
It also skips Claude Code Console sign-ins, your assistant's sign-in and
logins for agents outside the table. The export lists agents you added
with `cfd agent add --login` without reading their files. Your commit
signing key is left out too: `cfd github connect` makes a new one
there. Never included: workspace secrets
and the server's keys.

A login that moves works on one server at a time. Claude Code and Codex
replace the refresh token at each refresh, so the same login alive on two
servers signs one of them out, and Cloudfield cannot say which. The file is
a handover, not a backup: once a session here refreshes the login, the copy
in the file no longer works. An API key, a GitHub token and a Linear key
are copies; ending one at the vendor ends every copy. Cloudfield cannot
verify the owner of a subscription login from the file. The account shown
is what Claude Code cached.

Press Enter at the passphrase prompt and the CLI makes one, ten random words
as the `age` tool makes them, and shows it once on the terminal. A
passphrase you type is asked twice and needs at least 15 characters, a floor
that does not stop guessing on a stolen file. The CLI reads it only from a
terminal and shows a made one only on one: with stdin or stderr redirected,
`--logins` refuses at the prompt, and a failed write of the passphrase stops
the export before anything is written. `--dry-run`, and the list printed
before the prompt, work with output redirected. `--out` cannot be the
sign-ins file's own name, compared without case. When, between the list
and the passphrase, a sign-in's kind, the fields it carries or the account
details the list shows change (a refreshed token does not count), the
server refuses with `your sign-ins changed since the list; run the export
again`. A login swapped for another whose details are the same is not
caught.
It travels to the server in the request, over your own
authenticated connection; the server encrypts the file in memory, writes
nothing to the data directory or your home, and does not store, log or
return the passphrase. The server's operator could still see it. Encrypting
takes about 256 MiB, so the server encrypts one sign-ins file at a time;
another export waits its turn.

The file is [age](https://github.com/C2SP/C2SP/blob/main/age.md) v1 with a
passphrase (scrypt at work factor 18), ASCII-armored, written by
`filippo.io/age` v1.4.0, so
`age -d cloudfield-logins-<YYYY-MM-DD>.age` opens it without Cloudfield. It
decrypts to JSON: `format` (1), `exported_at`, and `sign_ins`, each with
`agent` (`claude`, `codex`, `github` or `linear`), `slot` (`default`, or
an added login's name), `account` and `fields`. `cfd import --logins`
adds its Claude Code logins on another server ([Import sign-ins](#import-sign-ins)).

Only you export your sign-ins, from the `cloudfield` CLI or the dashboard, and only with the
right to launch sessions; viewers, teammates, admins, the assistant and
connected apps cannot, and no session tool offers it. The server cannot
tell you from anything it takes for you, and that can export with a
passphrase it picks and so gain what it cannot read today, your Linear key
and every added Claude Code login:

- A session that holds your `cloudfield` CLI login, which it finds in your
  home. Keep CLI logins out of the homes your sessions mount
  ([security.md](security.md#always-allow)).
- Any program on a tailnet device the server knows as yours, including
  another OS user's or a background program on a shared machine
  ([networking.md](networking.md#what-an-attacker-can-and-cannot-do)). Tag a
  machine you share, or do not share the device you sign in from.
- A device admitted as you through an edge, where signing in with your
  GitHub account is enough ([edge.md](edge.md#access-policy)).

To recover from a lost device, revoke it (`cfd device revoke <id>`,
and on the edge too: [edge.md](edge.md#revoking-access)), then rotate your
Linear key in Linear and the API keys and GitHub token an export carries.

Before the file is returned, the server tells you on every device you turned
notifications on for, and in Slack when you linked it, regardless of quiet
hours: "Your sign-ins were exported", the time, whether the call came
through a `cloudfield` client or the server's dashboard, and what to do if
it was not you: revoke the API keys and GitHub token at their providers and
sign out of the agents, since signing in again does not end a copied key.
When you have an assistant conversation, the dashboard's assistant panel
shows the same text as a toast that stays until closed, with an
**Open Agents** button where each login has Remove
(`assistant.notice` with no `run_id`; an import is told the same way).
It is tried only when you have an assistant conversation and the assistant
on, and never holds
the file back: when it cannot be published, `cfd export --logins` and
`cfd import --logins` print `assistant panel notice failed: <error>`, and the
dashboard shows it where it shows a Slack failure.
The client's release is named only when it is a release tag such as
`v1.2.3`, not a local build's, since the client itself reports it.
When the server cannot look up your devices in its own store, no file is
returned. When Slack refuses the notice, the file is still returned and
`cfd export --logins` prints `slack notice failed: <error>` after it.
Delivery to a device is attempted, not guaranteed: a push provider that
rejects it is only logged on the server. The audit entry is the record you
can count on: it is written before the file is returned, and when it cannot
be written no file is returned. With no device turned on and no Slack link,
nobody is told. Whatever ends or replaces your Slack link first sends the
linked Slack user a last message saying so, how, from where, and that these
notices no longer arrive there
([slack.md](slack.md#link-your-slack-account)). `cfd audit`, your own
audit history, is where you can always look. Each sign-ins
export is in the audit history as a security entry with the encrypted file's
SHA-256 as its target, how it came (`cli` or `dashboard`) and, from the CLI,
the release the client gives when that is a release tag of at most 40
bytes, and none of its content; a dry run and a refused
export are recorded with no target. **Settings → Memory** shows the
newest such entry of an export and of an import as one line each:
`Last sign-ins export: <time>, from a Cloudfield client at release <tag>`,
or `from the dashboard this server hosts`. The dashboard of `cfd
gui` and the desktop app is a `cloudfield` client here. It reads the lines
when **Settings → Memory** opens, when an export or import dialog there
closes, and on **Refresh** beside them; they are evidence of what the
server recorded, not of what a given attempt did.

In the dashboard, **Settings → Memory → Export…** has a **Sign-ins** box,
off by default. Ticking it lists what the second file would hold, as
`--logins` does, and asks for a passphrase: type one twice, or select
**Make one for me**, which makes ten words in the browser and shows them
until the dialog closes; its **Copy** never puts them in a notification.
**Download both files** starts the readable export's download, then has
the server make `cloudfield-logins-<YYYY-MM-DD>.age`, and **Save the
sign-ins file** starts its download; a browser can refuse a second
download from one click, so it has its own button, and saves again from
the copy the dialog keeps until it closes. Each file's SHA-256 is checked
first. With no readable section ticked, or nothing in them, **Make the
sign-ins file** makes the sign-ins file alone. While the server makes the
file, and once it is made, only **Done** closes the dialog: not Escape,
the close button or a click outside it, and the browser asks before the
page is closed or reloaded. Moving elsewhere in the dashboard meanwhile,
Back included, closes the dialog and drops a file not yet saved. Whether
that export went ahead, and so whether a notice was sent and an audit
entry written, is then unknown: select **Refresh** beside the **Last
sign-ins export** line once the server has answered, and export again
for a new file.
When the sign-ins file fails after the
readable one, the dialog says so in the server's words and **Make the
sign-ins file** asks for that file alone; when your sign-ins changed
since the list, it lists them again first, and **List again** retries a
list that failed; that refusal comes before any notice or audit entry. When no answer arrives, because the connection to the
server failed or `cfd gui` stopped waiting, it says the server may
have made the file and points to the **Last sign-ins export** line, whose
time and caller are evidence, not proof that this attempt made it. A
refusal after the server made the file, such as a failed audit write,
says no file was returned. A file that arrives with the wrong SHA-256 is
not saved. **Import…** takes
the `.age` file too: it asks for the passphrase, shows the server's
preview row by row, and adds only on **Import**. **Cancel** stops a
preview; an import, once confirmed, stays until it answers, and the
browser asks before the page is closed or reloaded. Moving elsewhere in
the dashboard meanwhile closes the dialog without its result, and what
the import did is then unknown: check **Settings → Agents**, and select
**Refresh** beside the **Last sign-ins import** line. When no answer arrives, the outcome is reported as unknown, to
check under **Settings → Agents** before importing again; a refusal,
such as busy import slots, can be retried or previewed again. On a page that
is not a secure context, plain HTTP other than localhost, the dashboard
asks for no passphrase. Through `cfd gui`, each dialog is bound to the server the gateway
reached when it opened: after a relink saved in a terminal, the gateway
sends neither the file nor the passphrase and the dialog says to open it
again, and a gateway that cannot name the server it reaches gets no
passphrase. The passphrase stays in the dialog's own state,
out of the address, browser storage and logs, and is gone when the dialog
closes.

#### Import sign-ins

`cfd import --logins cloudfield-logins-<YYYY-MM-DD>.age` adds each
Claude Code sign-in of a file `cfd export --logins` made as an added
login on this server ([agents.md](agents.md#several-logins)). It writes
the imported sign-in outside your home. It asks for the file's
passphrase on the terminal, under the same rule as the export (stdin and
stderr must both be terminals), and prints what it would do before it
asks:

```console
$ cfd import --logins cloudfield-logins-2026-12-03.age
Passphrase (input hidden): 
from: exported 2026-12-03, format 1, sha256 <sha256 of the file>
claude   imported   subscription; the file says max, ada@example.com  would add as login "imported"; MOVES
claude   work       subscription; the file says team, ada@example.com, Work Org  would add as login "work"; MOVES
codex    default    API key  would skip: sign in again here: run cloudfield agent login codex --with-api-key
github   octo-test  gh token  would skip: sign in again here: run cloudfield github connect
linear   default    API key  would save as your Linear key
sign in again here: codex, github
Import only a file you made: a sign-in from someone else runs your sessions on their account.
Import 3 sign-ins? [y/N]: 
```

`--dry-run` stops after the preview and `--yes` skips the question;
`--overwrite` does not apply. A plan, email and organisation are what the file
says; nothing proves whose account a subscription login is.

The server reads a file of at most 1 MiB, encrypted at scrypt work factor
18 and no other, and opens one file at a time, sharing that turn with
exports. A wrong passphrase and a damaged file give the same error,
`the passphrase is wrong or the file is damaged`. A file that names an
agent, slot or field outside the table above, holds a field of another
type, a sign-in with no key or token, one sign-in twice, or more than 64
sign-ins (remove logins you no longer use on the server it came from with `cfd agent logins remove <login>`, then export again), is refused whole
before anything is added; the error names the field, never a value. So
is a file in which one JSON object names a member twice, at any depth, or
that holds anything after its sign-ins. Each login file is built from the
named fields alone, encoded anew.

What happens to each sign-in:

- **Claude Code**, the file's default login included, is only ever added,
  as a sign-in adds one: its kind is read from its bytes and must be a
  subscription, it records the account the file says, it goes last in
  the order, and the audit history records `agent.login.added`
  with its id. The file's default login is added as `imported`; an added
  login keeps its name. A login you have with that name keeps it out
  (`you have a login named "imported": ...`): rename an added login of
  yours with `cfd agent logins rename` and import again (the
  default login cannot be renamed). A login you have of the email and
  organisation the file gives it keeps it out too (`your login "work" is
  the account the file says this one is: ...`): that account is already
  here, so use the login you have. Within the file, the first sign-in
  takes a name and an account, and a later one under that name or of that
  account previews as a skip. A login whose plan, email or organisation in
  the file is over 256 bytes or holds a control character is skipped too,
  without showing it. No home is needed.
- **Codex and GitHub** are left out, to be signed in again here: a Codex
  ChatGPT sign-in with `cfd agent login codex`, a Codex API key with
  `cfd agent login codex --with-api-key`
  ([harnesses.md](harnesses.md#codex)), and GitHub with
  `cfd github connect`.
- **Linear**: the file's key is saved as your Linear key
  ([linear.md](linear.md#save-your-api-key)) when you have none here,
  without asking Linear first; **Settings**, **Connections**, **Linear**
  shows whether Linear accepts it. A key you have here is kept and the
  file's skipped (`you have a Linear key saved here, which is kept; to use
  the file's instead, disconnect Linear in Settings, Connections, Linear
  and import again`). A key you save between the preview and the start of
  the import changes the plan, so the import is refused with `-32003` and
  adds nothing; preview again. A key saved after the import's plan check
  is kept, and the file's row is then skipped while the logins are added.

An added login is never your default login, the one in your home. To have
it tried first, put it first in your order, naming every login once, as in
`cfd agent logins order imported default work`
([agents.md](agents.md#manage-logins)); a launch then starts on it when it
can serve that launch, while a workspace or server variable, or
`~/.claude/settings.json`, that signs Claude Code in starts it on the
default login
([Which login a session starts on](agents.md#which-login-a-session-starts-on)).
To move the default login
itself to that account, sign it in again with `cfd agent login
claude` ([agents.md](agents.md#switch-the-default-logins-account)).

The import does what its preview showed: the confirming call carries the
preview's plan, which holds the file's SHA-256 and what would be done with
each sign-in. When that has changed meanwhile it adds nothing and says
`what this server would do changed since the preview, so nothing was
imported; run the import again to see the new preview`. When the import
starts, before adding anything, the server tells you on your devices and
in Slack, as it does of an export: "Your sign-ins were imported", the
time, how the call came, and what to do if it was not you; then it writes
the security entry. Both mark the import starting, not finished. When it
cannot look up your devices, or cannot write the audit entry, nothing is
imported; when Slack refuses the notice the import goes on and
`cfd import --logins` prints `slack notice failed: <error>`. Then,
under the lock a role change and a removal take, the server checks again
that you may launch sessions; when you no longer may it adds nothing, and
that refusal is in the audit history too, after the security entry. Then
each login is added or fails alone, and a failure undoes none before it.
`cfd import --logins` prints each, then the logins it added
(`added as logins: imported (claude), work (claude)`), those that move
(`moved here: ...`, stop using them on the old server), and the agents to
sign in again (`sign in again here: codex, github`), and fails naming how
many failed, were added and were skipped.

Only you import your sign-ins, as only you export them, from the
`cloudfield` CLI or the dashboard, with the right to launch sessions; viewers, the assistant and connected apps cannot, and no
session tool offers it. Whatever the server takes for you, as listed above,
can also import a login of its own as one of your added logins, which can
then run your sessions on its account. Each
import is in the audit history with the file's SHA-256 as its target and
none of its content. A confirmed import is a security entry, written after
its notice and before any login is added, so it does not prove a login
was added: a member made a viewer meanwhile is then refused with nothing
added. A preview, or an import the server refused before its notice, is
a plain entry. An import `cfd gui` refused because its import
slots were busy never reached the server and has no entry.

## Agent logins

A VM session's recovery copies can include login files stored beside the
agent's databases, such as GitHub Copilot CLI's `.copilot/config.json`.
Signing out or removing the login does not erase earlier copies. Treat
[backups and the recovery key](#deleting-your-data) as credentials.

A [named Codex login](agents.md#named-codex-logins) lives under
`<data-dir>/logins/<member-id>/codex/<login-id>/`. Its `.codex/`
directory holds `auth.json`, settings and conversation history.
`identity.json` outside that directory records the method and a SHA-256
digest of the ChatGPT account ID or API key. The server uses the digest
to check the login before launch. Removing the login deletes this directory.

A Claude Code login added with `cfd agent login claude --as <name>`
([agents.md](agents.md#several-logins)) is kept on your server, in
`<data-dir>/logins/<member-id>/claude/<login-id>/`:

| File | Holds |
| --- | --- |
| `credentials.json` | A subscription login's sign-in, with its tokens; empty for a Console login |
| `anthropic/` | A Console login's Anthropic profile, with its token |
| `identity.json` | The kind, plan, email and organisation Claude Code recorded at sign-in, as the sign-in's container left them: Cloudfield drops a field over 256 bytes or with a control character, and checks nothing else |

Signing a login in again moves its old `anthropic/` beside it, into
`<login-id>.replaced/`, until no session is on the login
([security.md](security.md#several-logins)). On a server that runs sessions
as VMs (`session-runtime vm`), it moves the new sign-in, with these files,
to `<login-id>.gen-<sign-in-id>/` beside the login, and `<login-id>.current`
holds the sign-in id that names it; the old directory stays until no session
is on the login.

While the sign-in runs, its scratch copy of Claude Code's configuration is
kept there and the server records its terminal in a transcript; both are
removed once its container is. When the container cannot be removed, the
sign-in ends with `its container could not be removed, so nothing was added;
the server removes it at its next start: <error>`, and the login's directory
and the transcript stay until then. A transcript that cannot be removed
stays, with a warning in the server's log. The database keeps each login's
name, place in the order and switches, and which login each session ran on. Whoever can
read the data directory, such as the server's operator, can read the logins,
and backups of the data directory hold them. No call returns a login's
content, except a sign-ins export you make, encrypted
([Sign-ins](#sign-ins)).

The server reads a login's files:

- to check subscription usage, for example when you request usage on the
  CLI or the **Agents** page;
- to learn its kind and whether it holds a sign-in: when a launch or a move
  considers it, and when a session's container is built on it;
- `identity.json`: when it lists the login to you, checks that a new sign-in
  is another account, places a new login in your order, and labels a session
  billed per use.

A usage read reuses the last answer while it is under 60 seconds old and no
usage window in it has reset, unless a fresh read is needed. Otherwise it
sends the login's access token to Anthropic's usage endpoint,
`https://api.anthropic.com/api/oauth/usage`, at most once every 10 seconds per
login. After a failed request it serves the last answer, marked stale, until
it may try again, at least 60 seconds later. A Console login's usage is never
read. A session on the login sends its token with each request to Anthropic, or to `ANTHROPIC_BASE_URL` when a
workspace or server variable sets it; with none set, the session runs with
`ANTHROPIC_BASE_URL` empty. Only your own listing of your logins shows their
email and organisation; the login's name reaches everyone who sees a session
on it, and a session on the login can learn whose it is
([security.md](security.md#several-logins)). `cfd agent logins remove
<login>` deletes its files and its row, removing a member deletes theirs, and
merging a member moves theirs to the survivor
([teams.md](teams.md#link-or-merge-sign-ins)), except a login signed in
again on a server that runs sessions as VMs, whose files stay with the
absorbed member until the survivor removes it; if the survivor is removed
instead, the next server start deletes them. When a member removal or a
merge fails to delete or move the files, it still succeeds: the server logs a
warning, and the next server start deletes or moves them.
None of these signs the login out at Anthropic.

A default login's sign-in, from the **Agents** page or
`cfd agent login <name>`, runs in a new tab of your Environment
terminal named `login-<agent>-<6 characters>`. The server records every
terminal tab in `<data-dir>/transcripts/terminal-<member-id>-<tab>.cast` and
files beside it with the same name. For a tab whose name starts with
`login-`, including one you named that way yourself, it deletes them, and
drops the tab's last screen from memory, when the tab's process exits or the
tab is stopped. A recording that cannot be deleted stays, with a warning in
the server's log. Recordings of sign-in tabs that ended on a server without
this behaviour, or while the server stopped without shutting down (killed or
without power), stay until you delete them; the server does not look for them.

## Dictation

With [dictation](dictation.md) installed, the dashboard streams speech to
your server while you record. It sends workspace, repository and session
names as spelling hints. Transcription runs on that server. A dictation's audio,
at most 120 s, and the text so far live only in the server's memory for the
length of the dictation, and are dropped when you stop or cancel, 30 s after
the browser stops sending, and when the server stops. The server does not
write audio to disk, log it, or put it in audit entries or error messages, and
the speech-to-text engine runs on the server with its log file set to
`/dev/null` and no Docker logs. The server does not keep the transcript
either; it returns to your browser, which puts it in the box you were typing
in. The text can then be saved as a draft, sent to a provider or retained
in a session like text you typed.

## Permissions

`INTERNET` lets the app reach your server, the edge and services such as GitHub.
`ACCESS_NETWORK_STATE` lets the app read the active network's DNS servers for
update checks in both modes and for the Edge gateway. `RECORD_AUDIO` lets
the dashboard use the microphone for [dictation](#dictation). The app asks
when the dashboard requests the microphone and permission isn't already
granted. It grants audio capture only to that dashboard's origin. You can
revoke microphone access in Android's app settings. The app does not save
the audio. For `POST_NOTIFICATIONS` and `WAKE_LOCK`, see
[push notifications](#push-notifications).

## Deleting your data

**Cloudfield edge account.** If you own a server, arrange another way to
administer it and [transfer ownership](edge.md#ownership-and-deleting-an-account)
first. Otherwise it stays registered without an owner. Other members keep access.

1. Open the [public edge Account page](https://auth.cloudfield.ai/account)
   in a browser. No app installation is needed. On Android you can also
   follow the deletion link on the **Connection** screen, available from
   the app icon’s shortcut menu. For another edge use its
   Account page; `cfd logout --delete-account` prints the address.
2. Sign in with GitHub in that browser, again if more than five minutes
   have passed. Type the confirmation shown and choose **Delete this account**.
   If you cannot sign in, contact <team@cloudfield.ai> for the public edge
   or the operator of your edge.

This removes your active edge account, registered devices, browser sessions,
agreement record and matching member directory entries. The edge asks
servers you owned, belonged to or reached to unlink that GitHub identity and
revoke its devices and connectors. An offline server must reconnect. Until
it confirms removal, you cannot link that account to it again. Ask each
administrator to confirm. Signing in to the edge again creates a new account.

This does not delete server memberships, roles, workspace data, other
sign-ins or provider accounts. Invitations can remain until a directory
refresh. Pending requests, blocks, logs and backups have [separate retention
rules](#what-an-edge-stores).

- On the phone: turn off notifications, then clear app storage or uninstall.
  If keeping the edge account, revoke the phone on the edge's Devices page
  and [on your server](edge.md#revoking-access). Remove downloads separately.
- On the server: the server's administrator owns the data directory and can
  delete a session, a member home, or the whole directory
  ([install.md](install.md#uninstalling)). A super admin can use
  `cfd member remove` to remove your membership and environment. They must
  first reassign workspaces you own and resolve [other dependencies](teams.md#remove-access)
  such as sessions, schedules and agent profiles. Ask the operator to check
  for failed home or login cleanup, backups, exported files and remaining
  records such as [audit history](connectors.md#audit-history) and
  [team notes](#team-memory). Deleting a session does not erase all copies
  in member homes, Git repositories, downloads or third-party services.
- VM recovery copies: with `carry-git-work` and `durable-commits` enabled,
  deleting a session drops its recovery records. The server removes a
  block only when it is over 30 days old and two scans at least 24 hours
  apart find it unused. Other sessions can still use shared blocks.
  Backups keep their own copies. Anyone with both `artifacts/` and
  `artifact.key` from the data directory or a backup can read those copies.
- The server keeps [team usage records](#optional-team-usage-records)
  indefinitely, including session IDs, member IDs and timestamps. Deleting
  a session, removing a member or turning off `usage-metrics` leaves those
  records in place. Cloudfield has no way to delete an individual usage
  record. Database backups retain their copies until the administrator
  deletes them or they expire.
- Evidence: deleting a session, or the packet's 30-day expiry, removes its
  evidence packets at once. The Git objects they retained stay in the
  workspace repository until one background `git gc` runs there, 30 seconds
  after the last such removal in that workspace. The gc waits up to 2.5
  minutes for the pushes into that workspace in flight, then runs anyway:
  a push still in flight may then fail with git's `unpacker error` or
  `missing necessary objects`, and is pushed again. A push that starts
  while the gc runs waits for it. So the objects are gone within 30
  seconds plus 5 minutes of the last removal, unless the gc fails or runs
  past 5 minutes, its waits included: then it logs `gitengine: evidence
  prune failed` and is retried at the next hourly evidence sweep or server
  start.

## Children

The app is not directed at children and has no age-specific content or
features.

## Licence and open source notices

The app and the dashboard are under the GPL-3.0, and the libraries they use
are listed with their licences in [notices.md](notices.md). The app's first
screen links to both that page and the licence text.

## Changes

The [history of this guide](https://github.com/3xDevOps/cloudfield/commits/main/docs/privacy.md)
is public. See the [Privacy Policy](https://cloudfield.ai/privacy) for
updates about services operated by Aether Cloud Inc.
