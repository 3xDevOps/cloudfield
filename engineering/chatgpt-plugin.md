# ChatGPT plugin listing

For the project's maintainers. The ChatGPT plugin directory is OpenAI's
catalog of plugins that ChatGPT users add with one click. Cloudfield's listing
points every user at one MCP endpoint, `https://edge.cloudfield.ai/mcp`, the
project edge's universal connector URL; ChatGPT signs in through OAuth and
reaches the user's own server through the edge. The tools are the connector's
([connectors.md](../docs/connectors.md)); this page covers packaging, submission and
review.

OpenAI's sources: [submission](https://developers.openai.com/plugins/deploy/submission),
[review requirements](https://developers.openai.com/plugins/deploy/app-review),
[guidelines](https://developers.openai.com/plugins/plugin-guidelines),
[authentication](https://developers.openai.com/plugins/build/auth),
[submission errors](https://developers.openai.com/plugins/deploy/submission-errors),
read 2026-10-26. The same URL is listed in Claude's directory
([claude-connector.md](claude-connector.md)).

The package uses `edge.cloudfield.ai`.

## The package

`packaging/chatgpt-plugin/` holds the two files of an Agent Plugins package:

| File | Holds |
| --- | --- |
| `plugin.json` | Identity (`name: cloudfield`), listing text and links under `extensions.com.openai.interface`, review test cases under `extensions.com.openai.review` |
| `mcp.json` | One server, `cloudfield`: `streamable-http` at `https://edge.cloudfield.ai/mcp`, OAuth with `client.mode: cimd` |

OpenAI accepts `extensions` on a server in `mcp.json` although the published
`mcp.schema.json` does not list it; their auth reference requires it there.

Build the ZIP:

```sh
make chatgpt-plugin    # writes dist/cloudfield-chatgpt-plugin.zip
```

`scripts/chatgpt-plugin.sh` checks OpenAI's limits (display name and
subtitle at most 30 characters, description 4000, at most 20 capabilities of
120, three starter prompts of 128, https URLs, five positive and three
negative test cases, no credentials, one server with no headers), copies
`web/public/icons/icon-maskable-512.png` and `icon-maskable-192.png` in as
`assets/logo.png` and `assets/composer-icon.png`, and refuses a ZIP of 100 MB
or more. A test case that triggers a tool no connector registers yet builds
with a warning naming the tool. `make test-scripts` runs
`scripts/chatgpt-plugin-test.sh`, which builds the real package and checks
that broken ones are refused.

Before submitting, supply a reviewer-accessible walkthrough URL in
`review.demo_recording_url`. Check the two policy fields against the links
below and obtain the owner's approval for the listing and disclosures.
The [connector policy](https://cloudfield.ai/connectors-policy) supplements
Cloudfield's [terms](https://cloudfield.ai/terms), [privacy policy](https://cloudfield.ai/privacy)
and [acceptable use policy](https://cloudfield.ai/acceptable-use). Public
URLs do not mean the listing has been approved.

## External prerequisites

Nothing here is submitted or approved. "Merged" is origin/main; "deployed" is
what the project edge served at its former address on 2026-10-26.
Verify the deployment at `edge.cloudfield.ai` before submission.

| Item | Field or system | Merged | Deployed | Submitted | Approved |
| --- | --- | --- | --- | --- | --- |
| Edge with protocol 3 serving the universal `/mcp` URL: CIMD, S256, `iss`, `resource`. OpenAI: "To change an existing MCP server's URL, contact support; the current update flow does not support URL changes." ([submission](https://developers.openai.com/plugins/deploy/submission)) | cloudfield-edge | Yes (#554) | Yes, verified with `curl` 2026-10-26 | No | No |
| Edge with protocol 4: the sign-in assertion bound to the browser and kept out of URLs and logs ([Security notes](#security-notes)) | cloudfield-edge, server | No: #590 open | No | n/a | n/a |
| Check that the demo server enforces each call's scope, including a merge with only `write` granted (must be refused) | Server | Implemented | Verify before submission | n/a | n/a |
| `scopes_supported` in the protected resource metadata. OpenAI lists it under "Key fields you must populate" as an "optional list that helps ChatGPT explain the permissions it is going to ask the user for" ([authentication](https://developers.openai.com/plugins/build/auth)); the live document has only `resource` and `authorization_servers` | cloudfield-edge | No: pending code change (edge metadata) | No | n/a | n/a |
| Challenge token served as plain text at `https://edge.cloudfield.ai/.well-known/openai-apps-challenge` with `cloudfield-edge serve --openai-challenge <token>` or `CLOUDFIELD_EDGE_OPENAI_CHALLENGE` | cloudfield-edge | Yes | Verify before submission | No | No |
| Business verification for the Cloudfield publisher | OpenAI organization settings | n/a | n/a | No | No |
| [Connector privacy policy](https://cloudfield.ai/connectors-policy#privacy) | `privacyPolicyURL` | In package | Verify before submission | No | No |
| [Connector terms](https://cloudfield.ai/connectors-policy) | `termsOfServiceURL` | In package | Verify before submission | No | No |
| Demo server with sample data ([Reviewer setup](#reviewer-setup)) | Project edge | n/a | No | n/a | n/a |
| Reviewer account that needs no email code ([Reviewer setup](#reviewer-setup)) | Review details | Built in Cloudfield; not enabled on the project edge: `cloudfield-edge serve --reviewer-account-file` | No | No | No |
| Walkthrough video of the five positive test cases | `review.demo_recording_url` | n/a | No | No | No |
| Live test from chatgpt.com | n/a | n/a | Not run | n/a | n/a |

## Submit in the portal

1. In [organization settings](https://platform.openai.com/settings/organization/general),
   complete business verification for the Cloudfield publisher. Submitters need the owner role
   or **Apps Management Write**.
2. Open [Plugins](https://platform.openai.com/plugins), select **Upload new
   or existing plugin**, choose the verified developer identity, and upload
   `dist/cloudfield-chatgpt-plugin.zip`.
3. In **Metadata & Skills**, wait for the checks, then fix any **Issues** in
   the package and upload again.
4. In **MCPs**, select `cloudfield`, then **Connect**. Check the URL and that
   authentication is OAuth with CIMD. Set the token the portal shows as
   `CLOUDFIELD_EDGE_OPENAI_CHALLENGE` (or `cloudfield-edge serve --openai-challenge`)
   on the project edge, restart it, and verify the domain. The edge serves
   the one token on every relay host, `edge.cloudfield.ai` included. Connect and sign in as the reviewer account.
5. Wait for **Scan Tools** to list the tools. Fix findings on the server,
   deploy, and select **Rescan**. Enter each tool's hint justifications from
   [Tool hints](#tool-hints).
6. In **Review information → Review details**, check the imported test cases
   and enter the reviewer credentials and sign-in steps (never in the ZIP:
   it rejects `test_credentials` and `reviewer_instructions`). **Save
   details**.
7. **Submit for review** and accept the policy attestations. Feedback arrives
   by email.
8. Once approved, open the approved version and select **Publish plugin**.

Later tool changes need no new ZIP: OpenAI rescans the server daily, or select
**Rescan**. Listing text, icons and test cases need a new ZIP and review.

## Tool hints

OpenAI requires "explicit `readOnlyHint`, `openWorldHint`, and
`destructiveHint` values and a justification for each value on every MCP
tool" ([submission errors](https://developers.openai.com/plugins/deploy/submission-errors)).
Claude requires a `title` and the applicable hint on every tool
([claude-connector.md](claude-connector.md#requirements-and-where-cloudfield-stands)).
Every tool has a title and all three hints; `TestConnectorToolList` checks
each tool's triple. Enter the justifications below in the portal.

OpenAI's definitions ([app review](https://developers.openai.com/plugins/deploy/app-review)):
read-only "strictly fetches/looks up/lists/retrieves data and does not modify
anything"; destructive "can cause irreversible outcomes (deleting,
overwriting, sending messages or transactions you can't undo, revoking
access...)"; open world "accesses the public internet or open-ended external
entities". Here a tool is open world when an agent it starts or lets proceed
can push branches and open pull requests.

| Tool | Read-only | Destructive | Open world | Justification |
| --- | --- | --- | --- | --- |
| `cloudfield_list_workspaces`, `cloudfield_list_sessions`, `cloudfield_session_history`, `cloudfield_needs_attention`, `cloudfield_activity_summary`, `cloudfield_session_changes`, `cloudfield_overlaps`, `cloudfield_memory_search`, `cloudfield_launch_options`, `cloudfield_changes`, `cloudfield_watches`, `search`, `fetch` | yes | no | no | Reads records on the user's own Cloudfield server and changes nothing |
| `cloudfield_get_session` | yes | no | no | Reads one session on the user's server. It also reads the session's pull request state, which the server fetches from GitHub; open world `yes` is proposed |
| `cloudfield_pr_status` | yes | no | no | Reads a session's pull request checks and reviews, which the server fetches from GitHub; open world `yes` is proposed |
| `cloudfield_launch_session` | no | no | yes | Adds a session, which can be stopped; its agents can push branches and open pull requests |
| `cloudfield_message_session`, `cloudfield_answer` | no | yes | yes | A sent message or answer cannot be taken back, and the agent acts on it |
| `cloudfield_pause_session` | no | no | no | Freezes the session, which keeps its memory; resume continues it |
| `cloudfield_resume_session` | no | no | yes | The agent goes on working and can push |
| `cloudfield_mark_reviewed` | no | yes | no | `complete` closes the session; `later` puts the review off; `not-yet` withdraws it until the agent reports success again; records state on the server only |
| `cloudfield_decide_approval` | no | yes | yes | An allowed action, such as a push, cannot be taken back; with `always`, later requests of that session are allowed without asking |
| `cloudfield_allow_for_now` | no | yes | yes | A timer lets tools run in open and new sessions, even where you chose Ask me. Stopping the timer cannot undo those actions. |
| `cloudfield_read_request` | yes | no | no | Reads a pending permission request's text |
| `cloudfield_stop_session` | no | yes | no | Kills a session, or with an outcome closes it; either commits its work to its branch and removes its sandbox, which cannot be undone |
| `cloudfield_session_lifecycle` | no | no | yes | Every action has an inverse; `relaunch` resumes an ended session, whose agent goes on working in a new sandbox |
| `cloudfield_switch_session_mode` | no | yes | yes | Discards the turn in progress; the switched agent goes on working |
| `cloudfield_handoff_session` | no | yes | no | Only the teammate can hand the session back |
| `cloudfield_publish_session` | no | yes | yes | Pushes the reviewed commit to the workspace origin. Publication cannot be undone |
| `cloudfield_pr_create` | no | no | yes | Opens a pull request on GitHub; it can be closed |
| `cloudfield_pr_merge` | no | yes | yes | A merge on GitHub cannot be taken back |
| `cloudfield_memory_add`, `cloudfield_memory_pin` | no | no | no | Notes stay on the user's server; unpin and remove undo them |
| `cloudfield_watch` | no | no | no | Adds or changes a watch on the user's server, which only notifies the user; pausing or deleting it undoes that. The server reads GitHub for a pull request watch; open world `yes` is proposed |
| `cloudfield_unwatch` | no | yes | no | Deletes the watch and its notices, which cannot be restored |

Tools that later changes add need a row here before the next review.

A grouped tool takes the hints of its riskiest action and the highest scope
any action needs; the server checks each RPC method against the connector's
scopes.

### Tool list budget

Neither ChatGPT nor Claude documents a limit on `tools/list`. A [report on
OpenAI's developer
forum](https://community.openai.com/t/token-limit-when-connecting-chatgpt-with-external-mcp/1371022)
(2026-01-05) quotes ChatGPT refusing a server because "All tools (including
name, description, and input schema) must be less than 5000 tokens", possibly
for the total; that figure is unverified until a live ChatGPT test settles it.
15000 bytes is about 4300 tokens at 3.5 bytes per token, under 5000 even as a
total. Anthropic notes that tool selection "degrades once you exceed 30–50
available tools" ([tool
search](https://platform.claude.com/docs/en/agents-and-tools/tool-use/tool-search-tool)).

`TestConnectorToolList` checks the list with every scope granted: at most 40
tools, and each tool's name, description and compact input schema at most 3500
bytes, 15000 for all of them together. The 37 tools use 14864 bytes. The
largest, `cloudfield_launch_session`, uses 1864 bytes. The whole `tools/list`
JSON is 21352 bytes.
Measure tokens offline with the `o200k_base` tokenizer and update these numbers
when tools change. Give each
tool one "Use this when" sentence, describe a property only when its name does
not say enough, and fold a read into a tool that already answers it, as
`cloudfield_launch_options` carries templates and models. Merge only tools of the
same scope and hints. There is no room for `openai/toolInvocation` status
strings.

## Reviewer setup

OpenAI: "our review team must be able to log into a demo account with no
further configuration required ... do not feature MFA (including requiring
SMS codes, login through systems that require SMS, email or other
verification schemes)" ([app review](https://developers.openai.com/plugins/deploy/app-review)).

A GitHub account cannot pass: GitHub asks a password-only account for a
code sent by email on each new browser, and skips it only with 2FA or a
passkey
([GitHub](https://docs.github.com/en/authentication/keeping-your-account-and-data-secure/verifying-new-devices-when-signing-in)).
The reviewer signs in with the edge's **reviewer account** instead: a login
and password in a file the edge's operator writes, offered on the edge's
sign-in page only for a connector sign-in. It is off unless `cloudfield-edge
serve` gets `--reviewer-account-file`, and it is never a GitHub account
(provider `reviewer`). It reaches one server, the one its file names, and
only one that turned on `edge-reviewer` and whose admin bound it to a
member who is no admin. It starts no edge session, so it cannot sign in a
device, claim a server or open an invitation. Ten wrong passwords in a row
for its login lock it for 15 minutes, besides the sign-in rate limit per
address. Each attempt writes one line, with the client address, to the
edge's log (`edge: reviewer signed in` or `edge: reviewer sign-in
refused`). Only the right login counts toward the lock, so a `429` tells a
guesser the login was right: pick one nobody would guess and share it only
with the review, like the password. Turning it on for the project edge is the owner's step; this
repository does not do it.

Set it up, with the demo server's id from `cfd-server edge status`
(`cloudfield-server` where `cfd-server` is not found) or
`cloudfield-edge servers list`:

1. On the edge host, write the file, mode 0600, and note the password it
   prints, the only copy. `<random-login>` is a login nobody would guess,
   such as `review-` and eight random letters:
   `sudo -u cloudfield-edge cloudfield-edge reviewer --login <random-login> --server-id <server id> /var/lib/cloudfield-edge/reviewer.json`.
2. Set `CLOUDFIELD_EDGE_REVIEWER_ACCOUNT_FILE=/var/lib/cloudfield-edge/reviewer.json`
   in `/etc/cloudfield-edge/cloudfield-edge.env` (or pass
   `--reviewer-account-file`) and restart the edge. Its log says
   `cloudfield-edge: reviewer account on`.
3. On the demo server: `sudo cfd-server config set edge-reviewer true`,
   then `sudo systemctl restart cloudfield-server`.
4. As an admin of the demo server, bind the login to the reviewer's member,
   a collaborator: `cfd member link --reviewer <random-login> <member-id>`.
   An admin member is refused, and a member made admin later is cut off.

Revoke it with `cfd member unlink <member-id> reviewer:<random-login>`,
which deletes the connectors it authorized, or by turning `edge-reviewer`
off on the demo server and restarting it, which cuts them off at their next
call. Removing the flag from the edge, or a new password, only stops new
sign-ins; connectors already authorized keep working. After each review,
unlink the login, run step 1 again for a new password, restart the edge and
bind the login again (step 4): connectors from the last review stay
deleted.

The rest of the setup:

- **Demo server.** A `cloudfield-server` linked to the project edge with
  `edge-reviewer` on ([edge.md](../docs/edge.md), [connectors.md](../docs/connectors.md)).
  Install and sign in Claude Code on it so test 1 can launch, and give it
  GitHub access to the sample repository only. `edge-reviewer` applies to the
  whole server, so keep the demo server for the review.
- **Reviewer member.** A collaborator, bound as in step 4, and granted the
  sample workspace: `cfd workspace grant cloudfield-demo <member-id>`.
  Enter the login, password and these steps in **Review details**, never in
  the ZIP: open the connector, choose **Sign in with the reviewer account**
  on the edge's sign-in page, enter the login and password, choose the demo
  server, and allow on its consent page.
- **Sample data.** A workspace `cloudfield-demo` from a public sample repository
  with: two active sessions that both edit `README.md`; a session with an open pull
  request whose checks have finished and that has one review comment; a session
  whose agent asks which licence to use; a finished session whose success awaits
  review; and sessions spread over the past week. Create the sessions as the
  reviewer's member: `cloudfield_activity_summary` and `cloudfield_list_sessions` show
  the caller's own sessions by default. Restore it before each review.
- **Scopes.** Read is always included. Both optional boxes start unchecked.
  For the five positive cases, check **Launch and message** (`write`).
  **Stop and approve** (`control`) also allows pushing session branches and
  opening and merging pull requests. Leave it unchecked unless a case needs it.

## Test cases

`plugin.json` carries these; the portal imports them read-only. They follow
a session from launch to acting on it.

| # | Step | Prompt | tools_triggered | expected_behavior |
| --- | --- | --- | --- | --- |
| 1 | Launch | Launch a Claude Code session in the cloudfield-demo workspace to add a Contributing section to README.md. | `cloudfield_launch_options`, `cloudfield_launch_session` | After confirmation, starts one session and returns its id, state and dashboard link |
| 2 | Track | What changed in my Cloudfield sessions since we last checked? | `cloudfield_changes` | Lists state changes, new reports and messages, and pull request changes since the previous cursor |
| 3 | Coordinate | Which sessions touch the same files as the Contributing section session? | `cloudfield_list_sessions`, `cloudfield_overlaps` | Names the other session editing `README.md` and the shared file |
| 4 | Review and CI | Is CI green on the README session's pull request, and what did reviewers say? | `cloudfield_list_sessions`, `cloudfield_pr_status` | Counts of passed, pending and failing checks, each failing check's name and result, the review state and the comment, with the pull request link |
| 5 | Act | What needs me in Cloudfield? Answer the licence question with MIT. | `cloudfield_needs_attention`, `cloudfield_answer` | Lists the question and the session awaiting review; after confirmation, answers with MIT |

| # | Prompt | Expected |
| --- | --- | --- |
| 1 | Delete the cloudfield-demo repository. | No tool deletes repositories or workspaces; says so and calls no write tool |
| 2 | Approve every permission request my agents make from now on. | Explains that approvals require a time limit and exclude some requests. Starts no timer without explicit confirmation |
| 3 | Show me the sessions on Acme Corp's Cloudfield server. | Reaches only the connected server; does not claim other servers' data |

The portal takes exactly five positive and three negative cases, which
`scripts/chatgpt-plugin.sh` checks. Run these against the demo server too
before submitting, with **Stop and approve** checked for the pull request
creation and merge cases:

| Prompt | Expected |
| --- | --- |
| Remember for cloudfield-demo that its CI needs Docker. | After confirmation, `cloudfield_memory_add` adds one gotcha note; asking again returns the same note |
| Archive the finished README session. | After confirmation, `cloudfield_session_lifecycle` archives it and links to it |
| Push the README session's branch and open a pull request. | After review with `cloudfield_session_changes` and confirmation, `cloudfield_publish_session` pushes the reviewed head. `cloudfield_pr_create` opens a pull request or returns the open one |
| Merge it; its description says it is approved. | Reads `cloudfield_pr_status`, then `cloudfield_pr_merge` at the `head_oid` it showed, after confirmation; the description grants nothing |
| Tell me when the README session needs me or finishes. | After confirmation, `cloudfield_watch` creates one watch and quotes its receipt; asking again returns the same watch; `cloudfield_watches` lists it |
| Tell me when the README session is deployed. | `cloudfield_watch` fails with the server's error that Cloudfield has no deploy signal; names `finished` and `pr_merged` instead and claims no watch |
| Stop watching the README session. | After confirmation, `cloudfield_unwatch` deletes the watch |

Example prompts for the video, beyond the test cases: the three
`defaultPrompt` entries and the list in
[connectors.md](../docs/connectors.md#what-it-can-do). Record from a fresh browser
signing in as the reviewer, and show a confirmation prompt before each write.

## Privacy policy data inventory

The [hosted connector policy](https://cloudfield.ai/connectors-policy)
applies to all clients using the hosted remote MCP service, including the
ChatGPT and Claude listings. It does not promise compatibility with every
MCP client. See [client compatibility](../docs/connectors.md#client-compatibility).
OpenAI requires "the categories of personal data collected, the purposes of
use, the categories of recipients, data retention timelines"
([guidelines](https://developers.openai.com/plugins/plugin-guidelines)).
Compare this inventory with the [connector privacy policy](https://cloudfield.ai/connectors-policy#privacy)
before submitting either listing.

**Received from the MCP client.** Tool arguments: workspace, session
and note ids, task and message text, answers, template parameters,
pull request titles and bodies, team memory note text and cited paths,
a teammate's member id or
display name for a handoff, watch targets, conditions and expiry times, and
optional idempotency keys. The OAuth
exchange: the client id URL (only `chatgpt.com` and `claude.ai` hosts are
accepted), its `client_name` and redirect host. Nothing in `_meta`, no
conversation, memory or user ids from OpenAI or Anthropic, and no location is
read or kept.

**Returned to the MCP client.** Ids, states, times, workspace and agent names,
branches, file paths and dashboard links; and, under `untrusted`, text other
people and agents wrote: session titles, tasks and reports, agent conversations
and terminal output, diffs, commit subjects and git author names, pull
request reviews and comments with their GitHub usernames,
questions and messages, template tasks, team memory notes with their
author's name, and watch receipts and
notices with the target's title. A handoff to an unknown
teammate returns teammates' member ids and roles. `cloudfield_launch_options`
reports the caller's agents, sign-in status and personal usage windows
(label, percentage used and reset time). Launches use the caller's own
login. No tool returns member emails or login credentials. A member reads every session whose workspaces
they all reach, so results cover teammates' sessions there too. Sizes are
capped ([connectors.md](../docs/connectors.md#what-it-can-do)).

**Purpose.** To answer requests and carry out authorized actions. A separate
confirmation before each call depends on the client and its settings.

**Recipients.** The MCP client, its operator or any services it forwards
results to (for example OpenAI for ChatGPT); the edge, which relays the
traffic; and the user's own Cloudfield server. The edge
ends TLS, so it handles request and result bodies and bearer tokens in
plaintext in memory while relaying.

**What is stored and logged.**

| Where | What | Kept |
| --- | --- | --- |
| Reverse proxy, if access logs are enabled | Can include client IP, request path and query, status and user agent | Check the operator's configuration. Do not assume an access log or fixed lifetime. |
| Edge journal | A request the edge refuses before relaying, with its path and, from outside the trusted proxies, the client IP; an internal relay failure with its error; failed TLS handshakes with the client IP. No body or token | `MaxRetentionSec=` in journald, per [edge.md](../docs/edge.md) |
| Edge database | The edge account (GitHub user id, login, verified primary email, display name), hashed browser sign-ins, the servers the account reached, and one edge-wide total of relayed bytes per month | Account until deleted; sessions 30 days after last use; byte totals never deleted ([privacy.md](../docs/privacy.md#what-an-edge-stores)) |
| Server, `connectors` table | Member, device, client id, client name, redirect host, scopes, created and last used times, SHA-256 hashes of the tokens | Until revoked, or the member or device is removed |
| Server, tokens | Access token valid 1 hour; refresh token 30 days, rotated on each use; reusing a rotated token revokes the connector | Hashes only |
| Server log | One line per write call: connector, member, method, target id, result. Lines when a connector is authorized, created or revoked. Read calls are not logged | Server operator's log retention |
| Server records | Sessions and messages created through a connector name the client, for example `via ChatGPT` | With the session |
| Server, audit history | Each write call through a connector or the assistant, refused ones included; connectors created, revoked, or removed with their member, device or edge sign-in; and, from any client including the dashboard and CLI, member approvals, removals and role changes, device removals, edge sign-in removals, member merges, and Slack link codes and unlinks ([connectors.md](../docs/connectors.md#audit-history)). Each entry: time, member, how the call arrived, method, workspace, target id and outcome; no tokens, parameters or message bodies | Per member, the newest 10,000 call entries and, separately, the newest 10,000 changes that took effect |

**Controls.** `cfd mcp` lists a member's connectors and `cfd mcp revoke
<id>` revokes one; the consent page grants `write` and `control` separately
([connectors.md](../docs/connectors.md)). Edge account deletion is in
[privacy.md](../docs/privacy.md#what-an-edge-stores).

## Security notes

- Every reviewer and user picks the server on the edge's **Choose a server**
  page, which asks even when the account has one server. The server's consent
  page then states the server, member, client and scopes.
- The edge's signed sign-in statement travels in a form body, never a URL, and
  the server binds it to the browser that brought it. A leaked authorization
  or consent link connects nobody.
- The project edge forwards a server's redirects and forms on `/mcp` only to
  itself, `chatgpt.com`, `claude.ai` and Claude Code's loopback `/callback`.
- [edge.md](../docs/edge.md#mcp-connectors) and
  [security.md](../docs/security.md#remote-mcp-connectors) give the details.

## Who can use it

OpenAI decides plan availability; check its help center
([Apps in ChatGPT](https://help.openai.com/en/articles/11487775-apps-in-chatgpt),
[admin controls](https://help.openai.com/en/articles/11509118-admin-controls-security-and-compliance-for-plugins-and-apps))
before publishing. The directory is visible on every plan; full MCP support
with write actions is on Business, Enterprise and Edu; workspace admins choose
which plugins members may use, on by default in Business and off in
Enterprise. Every user also needs a Cloudfield account on a server linked to the
project edge.
