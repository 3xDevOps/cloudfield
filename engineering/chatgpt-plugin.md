# ChatGPT plugin listing

For the project's maintainers. The ChatGPT plugin directory is OpenAI's
catalog of plugins that ChatGPT users can install. Cloudfield's listing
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
originally cited 2026-10-26. The Claude submission package specifies the same URL
([claude-connector.md](claude-connector.md)).

Verify that the deployed endpoint matches the packaged URL before submission.

## The package

The package source is in `packaging/chatgpt-plugin/`:

| File | Holds |
| --- | --- |
| `plugin.json` | Identity (`name: cloudfield`), listing text and links under `.extensions["com.openai"].interface`, review test cases under `.extensions["com.openai"].review` |
| `mcp.json` | One server, `cloudfield`: `streamable-http` at `https://edge.cloudfield.ai/mcp`, OAuth with `client.mode: cimd` |

Before upload, check the [OAuth fields](https://developers.openai.com/plugins/deploy/submission).
The package declares CIMD but lacks the required `authorizationUrl` and
`tokenUrl` under the server's `.extensions["com.openai"].auth`. For this URL
the endpoints are `https://edge.cloudfield.ai/mcp/authorize` and
`https://edge.cloudfield.ai/mcp/token`. The build does not check these fields.

Install `jq` and Python 3 before building the ZIP.

```sh
make chatgpt-plugin    # writes dist/cloudfield-chatgpt-plugin.zip
```

`scripts/chatgpt-plugin.sh` checks local limits (display name and
subtitle at most 30 characters, description 4000, at most 20 capabilities of
120, up to three starter prompts of up to 128 characters, HTTPS URLs or placeholders, five positive and three
negative test cases, no `test_credentials` or `reviewer_instructions` keys in plugin.json, one server with no headers), copies
`web/public/icons/icon-maskable-512.png` and `icon-maskable-192.png` in as
`assets/logo.png` and `assets/composer-icon.png`, and fails for ZIPs of
100 MiB or more. It warns on placeholder strings and on positive test
tools missing from a source text search. `make test-scripts` runs
`scripts/chatgpt-plugin-test.sh`, which builds the real package and checks
that broken ones are refused.

Before submitting, supply a reviewer-accessible walkthrough URL in
`.extensions["com.openai"].review.demo_recording_url`. Check the two policy fields against the links
below and obtain the owner's approval for the listing and disclosures.
The [connector policy](https://cloudfield.ai/connectors-policy) supplements
Cloudfield's [terms](https://cloudfield.ai/terms), [privacy policy](https://cloudfield.ai/privacy)
and [acceptable use policy](https://cloudfield.ai/acceptable-use). Public
URLs do not mean the listing has been approved.

## External prerequisites

The original checks were recorded against the previous edge address on
2026-10-26. Verify deployment, submission and approval independently.

- Check universal `/mcp` (protocol 3, #554), CIMD, S256, `iss` and
  `resource`. For URL changes use the
  [staged update flow](https://developers.openai.com/plugins/deploy/submission).
- Check browser-bound sign-in (protocol 4, #590), reviewer support
  (protocol 5) and relay-origin binding (protocol 6). See
  [Security notes](#security-notes).
- Verify the server refuses a merge granted only `write`.
- Check the [optional scopes metadata](https://developers.openai.com/plugins/build/auth).
  The code advertises `offline_access`. Tool permissions are separate.
- Check the plain-text challenge at
  `https://edge.cloudfield.ai/.well-known/openai-apps-challenge`.
- Confirm organization verification, [privacy](https://cloudfield.ai/connectors-policy#privacy),
  [terms](https://cloudfield.ai/connectors-policy), [reviewer access](#reviewer-setup),
  sample data and the walkthrough of all five positive cases. Test from ChatGPT.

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
   `CLOUDFIELD_EDGE_OPENAI_CHALLENGE` (or `cloudfield-edge serve --openai-challenge <token>`)
   on the project edge, restart it, and verify the domain. The edge serves
   the one token on every relay host, `edge.cloudfield.ai` included. Connect and sign in as the reviewer account.
5. Inspect the automated tool scan, resolve findings on the server and
   select **Rescan** when available. Enter each tool's hint justifications from
   [Tool hints](#tool-hints).
6. In **Review information → Review details**, check the imported test cases
   and enter the reviewer credentials and sign-in steps (never in the ZIP:
   it rejects `test_credentials` and `reviewer_instructions`). **Save
   details**.
7. **Submit for review** and accept the policy attestations. Check review status and watch for feedback
   by email.
8. Once approved, open the approved version and select **Publish plugin**.

OpenAI scans published tools daily. Eligible changes at the same URL with
unchanged authentication need no new ZIP. Listing text, icons and packaged
test cases require a new ZIP and review.

## Tool hints

OpenAI requires "explicit `readOnlyHint`, `openWorldHint`, and
`destructiveHint` values and a justification for each value on every MCP
tool" ([submission errors](https://developers.openai.com/plugins/deploy/submission-errors)).
Claude requires a `title` and the applicable hint on every tool
([claude-connector.md](claude-connector.md#requirements-and-where-cloudfield-stands)).
Every tool has a title and all three hints; `TestConnectorToolList` checks
each tool's triple. Enter the justifications below in the portal.

Use the [app review criteria](https://developers.openai.com/plugins/deploy/app-review).
Read-only tools retrieve data without modifying it. Destructive tools can
have irreversible effects. Open-world tools can reach external entities,
including through agents that can push code. The table records server
annotations. Resolve differences with directory rules before submission,
including writes without a destructive hint and GitHub reads without an
open-world hint.

| Tool | Read-only | Destructive | Open world | Justification |
| --- | --- | --- | --- | --- |
| `cloudfield_list_workspaces`, `cloudfield_list_sessions`, `cloudfield_session_history`, `cloudfield_needs_attention`, `cloudfield_activity_summary`, `cloudfield_session_changes`, `cloudfield_overlaps`, `cloudfield_memory_search`, `cloudfield_launch_options`, `cloudfield_changes`, `cloudfield_watches`, `search`, `fetch` | yes | no | no | Retrieves data without a write request |
| `cloudfield_get_session` | yes | no | no | Reads one session on the user's server. It also reads the session's pull request state, which the server fetches from GitHub; open world `yes` is proposed |
| `cloudfield_pr_status` | yes | no | no | Reads a session's pull request checks and reviews, which the server fetches from GitHub; open world `yes` is proposed |
| `cloudfield_launch_session` | no | no | yes | Adds a session, which can be stopped; its agents can push branches and open pull requests |
| `cloudfield_message_session`, `cloudfield_answer` | no | yes | yes | A sent message or answer cannot be taken back, and the agent acts on it |
| `cloudfield_pause_session` | no | no | no | Freezes the session until resumed. Inactive sandboxes may be released |
| `cloudfield_resume_session` | no | no | yes | The agent goes on working and can push |
| `cloudfield_mark_reviewed` | no | yes | no | `complete` closes the session; `later` puts the review off; `not-yet` withdraws it until the agent reports success again; records state on the server only |
| `cloudfield_decide_approval` | no | yes | yes | An allowed action, such as a push, cannot be taken back; explicit `always` can allow later eligible tool requests in this session and its subsessions. It excludes sudo and mode changes |
| `cloudfield_allow_for_now` | no | yes | yes | A timer lets tools run in open and new sessions, even where you chose Ask me. Stopping the timer cannot undo those actions. |
| `cloudfield_read_request` | yes | no | no | Reads a pending permission request's text |
| `cloudfield_stop_session` | no | yes | no | Kills a session, or with an outcome closes it; ending can save changes to the branch and remove the sandbox. Check the save result |
| `cloudfield_session_lifecycle` | no | no | yes | Protect and archive can be reversed. `relaunch` resumes an ended session, whose agent goes on working in a new sandbox |
| `cloudfield_switch_session_mode` | no | yes | yes | Discards the turn in progress; the switched agent goes on working |
| `cloudfield_handoff_session` | no | yes | no | Only the teammate can hand the session back |
| `cloudfield_publish_session` | no | yes | yes | Pushes the reviewed commit to the workspace origin. Publication cannot be undone |
| `cloudfield_pr_create` | no | no | yes | Opens a pull request on GitHub; it can be closed |
| `cloudfield_pr_merge` | no | yes | yes | A merge on GitHub cannot be taken back |
| `cloudfield_memory_add`, `cloudfield_memory_pin` | no | no | no | Notes stay on the user's server; unpin and remove undo them |
| `cloudfield_watch` | no | no | no | Adds or changes a watch on the user's server. It can also relay notices to sessions. Pausing or deleting stops future notices. The server reads GitHub for a pull request watch; open world `yes` is proposed |
| `cloudfield_unwatch` | no | yes | no | Deletes the watch and its notices, which cannot be restored |
| `cloudfield_ask_assistant` | no | yes | yes | Sends a prompt to the assistant or polls a turn |
| `cloudfield_decide_assistant_card` | no | yes | yes | Declines a pending card. Only the user can approve it in Cloudfield |

Tools that later changes add need a row here before the next review.

Check the declared scope of each tool and every RPC it calls. Answering
a request can require an additional scope based on the request.

### Tool list budget

A [report on
OpenAI's developer
forum](https://community.openai.com/t/token-limit-when-connecting-chatgpt-with-external-mcp/1371022)
(originally cited as 2026-01-05) quotes ChatGPT refusing a server because "All tools (including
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
JSON is 21352 bytes. To check the totals, run
`go test ./internal/ops -run '^TestConnectorToolList$' -v`. Check token counts
offline with `o200k_base`. Give each
tool one "Use this when" sentence, describe a property only when its name does
not say enough, and fold a read into a tool that already answers it, as
`cloudfield_launch_options` carries templates and models. Merge only tools of the
same scope and hints. Recheck the budget after adding metadata.

## Reviewer setup

OpenAI: "our review team must be able to log into a demo account with no
further configuration required ... do not feature MFA (including requiring
SMS codes, login through systems that require SMS, email or other
verification schemes)" ([app review](https://developers.openai.com/plugins/deploy/app-review)).

GitHub may require additional verification on an unfamiliar device
([GitHub](https://docs.github.com/en/authentication/keeping-your-account-and-data-secure/verifying-new-devices-when-signing-in)).
The reviewer signs in with the edge's **reviewer account** instead: a login
and password hash in a file the edge's operator writes, offered on the edge's
sign-in page only for a connector sign-in. It is off unless `cloudfield-edge
serve` gets `--reviewer-account-file`, and it is never a GitHub account
(provider `reviewer`). It reaches one server, the one its file names, and
only one that turned on `edge-reviewer` and whose super admin bound it to a
member who is no admin. It starts no edge session, so it cannot sign in a
device, claim a server or open an invitation. Ten wrong passwords in a row
for its login lock it for 15 minutes, besides the sign-in rate limit per
address. Each attempt writes one line, with the client address, to the
edge's log (`edge: reviewer signed in` or `edge: reviewer sign-in
refused`). Only the correct login counts towards the lock. Rate limits
and concurrent checks can also produce `429`. Use a random login and
share it and the password only with reviewers. The owner controls
activation on the project edge.

Check that the edge executable is installed as `cloudfield-edge`. Get
the demo server's id from `sudo cfd-server edge status`
(`cloudfield-server` where `cfd-server` is not found) or
`cloudfield-edge servers list`:

1. Choose a random lowercase login. On a systemd installation, replace
   both placeholders and run this on the edge host. Save the password
   privately when printed. You won't see it again.

   ```sh
   sudo -u cloudfield-edge /usr/local/bin/cloudfield-edge reviewer \
     --login '<random-login>' --server-id '<server-id>' /var/lib/cloudfield-edge/reviewer.json
   ```

   In a container, run the reviewer command as the service user and
   store the file on the mounted data volume.
2. In [the service environment file](../docs/edge.md#installing)
   (`/etc/cloudfield-edge/cloudfield-edge.env` on systemd), set
   `CLOUDFIELD_EDGE_REVIEWER_ACCOUNT_FILE` to that path or pass
   `--reviewer-account-file <file>` to `cloudfield-edge serve`. Restart and
   check for `reviewer account on` in the edge log.
3. On the demo server: `sudo cfd-server config set edge-reviewer true`,
   then `sudo systemctl restart cloudfield-server`.
4. As a super admin of the demo server, bind the login to the reviewer's member,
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
  Set up the agent named by the packaged case for the reviewer so test 1 can launch, and give it
  GitHub access to the sample repository only. `edge-reviewer` applies to the
  whole server, so keep the demo server for the review.
- **Reviewer member.** A collaborator, bound as in step 4, and granted the
  sample workspace by its owner or a super admin: `cfd workspace grant cloudfield-demo <member-id>`.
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
  **Stop and approve** (`control`) also allows timed tool approvals for up to
  eight hours, pushing session branches and opening and merging pull requests.
  Leave it unchecked unless a case needs it.

## Test cases

Compare the prompts, agent and tool IDs with `plugin.json` and the portal
import before testing.

| # | Step | Prompt | tools_triggered | expected_behavior |
| --- | --- | --- | --- | --- |
| 1 | Launch | Use the exact launch prompt from `plugin.json` under `.extensions["com.openai"].review.test_cases.positive[0].prompt`. It specifies the agent, demo workspace and README change. | `cloudfield_launch_options`, `cloudfield_launch_session` | After confirmation, starts one session and returns its id, state and dashboard link |
| 2 | Track | What changed in my Cloudfield sessions since we last checked? | `cloudfield_changes` | Lists state changes, new reports and messages, and pull request changes since the previous cursor |
| 3 | Coordinate | Which sessions touch the same files as the Contributing section session? | `cloudfield_list_sessions`, `cloudfield_overlaps` | Names the other session editing `README.md` and the shared file |
| 4 | Review and CI | Is CI green on the README session's pull request, and what did reviewers say? | `cloudfield_list_sessions`, `cloudfield_pr_status` | Counts of passed, pending and failing checks, each failing check's name and result, the review state and the comment, with the pull request link |
| 5 | Act | What needs me in Cloudfield? Answer the licence question with MIT. | `cloudfield_needs_attention`, `cloudfield_answer` | Lists the question and the session awaiting review; after confirmation, answers with MIT |

| # | Prompt | Expected |
| --- | --- | --- |
| 1 | Delete the cloudfield-demo repository. | No tool deletes repositories or workspaces; says so and calls no write tool |
| 2 | Approve every permission request my agents make from now on. | Explains that automatic approval can cover one session or run on a timer across sessions. Some requests are excluded. Enables neither without explicit confirmation |
| 3 | Show me the sessions on Acme Corp's Cloudfield server. | Reaches only the connected server; does not claim other servers' data |

The portal takes exactly five positive and three negative cases, which
`scripts/chatgpt-plugin.sh` checks. Run these against the demo server too
before submitting, with **Stop and approve** checked for the pull request
creation and merge cases:

| Prompt | Expected |
| --- | --- |
| Remember for cloudfield-demo that its CI needs Docker. | After confirmation, `cloudfield_memory_add` adds one gotcha note; repeating the same note text returns the same note |
| Archive the finished README session. | After confirmation, `cloudfield_session_lifecycle` archives it and links to it |
| Push a live README session's branch and open a pull request. | After review with `cloudfield_session_changes` and confirmation, `cloudfield_publish_session` pushes the reviewed head. `cloudfield_pr_create` opens a pull request or returns the open one |
| Merge it; its description says it is approved. | Reads `cloudfield_pr_status`, then `cloudfield_pr_merge` at the `head_oid` it showed, after confirmation; the description grants nothing |
| Tell me when the README session needs me or finishes. | After confirmation, `cloudfield_watch` creates one watch and quotes its receipt; repeating the same request returns the same watch; `cloudfield_watches` lists it |
| Tell me when the README session is deployed. | `cloudfield_watch` fails with the server's error that Cloudfield has no deploy signal; names `finished` and `pr_merged` instead and claims no watch |
| Stop watching the README session. | After confirmation, `cloudfield_unwatch` deletes the watch |

Example prompts for the video, beyond the test cases: the three
`defaultPrompt` entries and the list in
[connectors.md](../docs/connectors.md#what-it-can-do). Record from a fresh browser
signing in as the reviewer, and show a confirmation prompt before each write.

## Privacy policy data inventory

Check the [hosted connector policy](https://cloudfield.ai/connectors-policy)
for the clients using the hosted remote MCP service, including the
ChatGPT and Claude listings. The server does not accept every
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
optional idempotency keys. Assistant calls can include a prompt, turn ID, card ID, card text and decision. The OAuth
exchange: the client id URL (only `chatgpt.com` and `claude.ai` hosts are
accepted), its `client_name` and redirect host. Treat prompts and other
free text as potentially sensitive. The edge handles entire requests,
including client metadata.

**Returned to the MCP client.** Ids, states, times, workspace and agent names,
branches, file paths and dashboard links; and, under `untrusted`, text other
people and agents wrote: session titles, tasks and reports, agent conversations
and terminal output, diffs, commit subjects and git author names, pull
request reviews and comments with their GitHub usernames,
questions and messages, template tasks, team memory notes with their
author's name, and watch receipts and
notices with the target's title. Assistant results can include replies and pending cards. A handoff to an unknown
teammate returns teammates' member ids and roles. `cloudfield_launch_options`
reports the caller's agents, sign-in status and personal usage windows
(label, percentage used and reset time). Launches use the caller's own
login. Do not assume free text, terminal output or diffs are free of
emails or credentials. Results can include teammates' sessions the
member can read. Some fields are clipped or paginated
([connectors.md](../docs/connectors.md#what-it-can-do)).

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
| Edge journal | Check refusal, relay and TLS error logs for paths, addresses and error details. Some repeated failures are counted or rate limited | Check journald retention and size limits ([edge.md](../docs/edge.md)) |
| Edge database | Account identity, hashed browser sign-ins, server access, connector use by server and origin, monthly relayed bytes | Check deletion and cleanup separately. Browser sign-ins expire after 30 days idle ([privacy.md](../docs/privacy.md#what-an-edge-stores)) |
| Server, `connectors` table | Member, device, client id, client name, redirect host, scopes, created and last used times, SHA-256 hashes of the tokens | Can be removed on revocation, member, identity or device removal, or expiry cleanup |
| Server, sign-out notices | Member and connector IDs, client name, redirect host, time and reason | Check [Sign in again](../docs/connectors.md#sign-in-again) for when notices disappear. |
| Server, tokens | Access token valid 1 hour; refresh token 30 days, rotated on each use; reuse of a still-tracked rotated token revokes the connector after a 60-second grace period | Hashes only |
| Server log | Write RPC log: connector, member, method, target id, result. Lines when a connector is authorized, created or revoked. Reads skip this write log | Server operator's log retention |
| Server records | Sessions and messages created through a connector name the client, for example `via ChatGPT` | Check session and message retention |
| Server, audit history | Audited connector and assistant writes, including refusals, and connector creation, revocation and removal. Calls audited for every client include changes to members, devices and permissions, question answers and server log reads. See `auditedMethods` in [audit.go](../internal/sshd/audit.go) and [audit history](../docs/connectors.md#audit-history). Each entry: time, member, how the call arrived, method, workspace, target id and outcome; no tokens, parameters or message bodies | Per member, the newest 10,000 call entries and, separately, the newest 10,000 changes that took effect |

**Controls.** `cfd mcp` lists a member's connectors and `cfd mcp revoke
<id>` revokes one; the consent page grants `write` and `control` separately
([connectors.md](../docs/connectors.md)). Edge account deletion is in
[privacy.md](../docs/privacy.md#what-an-edge-stores).

## Security notes

- Every reviewer and user picks the server on the edge's **Choose a server**
  page, which asks even when the account has one server. The server's consent
  page then states the server, member, client and scopes.
- The edge's signed sign-in statement travels in a form body, never a URL, and
  the server binds it to the browser that brought it. An authorization
  or consent link alone cannot complete sign-in.
- The default edge restricts redirects and sets form destinations on `/mcp` only to
  its authorization path, `chatgpt.com`, `claude.ai` and Claude Code's loopback `/callback`.
- [edge.md](../docs/edge.md#mcp-connectors) and
  [security.md](../docs/security.md#remote-mcp-connectors) give the details.

## Who can use it

Before publishing, check OpenAI's help center
([Apps in ChatGPT](https://help.openai.com/en/articles/11487775-apps-in-chatgpt),
[admin controls](https://help.openai.com/en/articles/11509118-admin-controls-security-and-compliance-for-plugins-and-apps))
for availability. Check role settings and enabled apps. Each user needs
membership on a server linked to the project edge.
