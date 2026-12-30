# Remote MCP connectors

A Model Context Protocol (MCP) client can use Cloudfield tools to check
sessions and pull requests, launch work or answer agents. A remote connector
acts as the member who authorized it. Your role and the [permissions you
grant](#scopes) determine what the client can do.

```mermaid
flowchart LR
    A[MCP client] -->|HTTPS tool calls| E[Edge]
    E -->|forwards| S[Your Cloudfield server]
```

The edge is a public relay your server connects out to ([edge.md](edge.md)). Your
server hosts the connector endpoint and signs you in. The edge can read MCP
requests and responses, including tokens. Review [connector terms and privacy](#connector-terms-and-privacy)
before you connect.

## Client compatibility

MCP is an open protocol. Cloudfield has two ways to use it:

- **Remote connector:** for clients outside a session. It uses Streamable
  HTTP over HTTPS and OAuth with S256 PKCE. Cloudfield currently accepts
  OAuth client metadata documents only on `chatgpt.com` and `claude.ai`.
  See the setup instructions for [ChatGPT](#add-it-in-chatgpt),
  [Claude](#add-it-in-claude) and [Claude Code](#claude-code). A client that
  supports MCP but uses a different metadata host cannot sign in just by
  adding the URL. The [universal URL](#the-universal-url) is shared across
  servers, not a way to authorize every client.
- **[In-session MCP bridge](mcp-bridge.md):** for agents running inside a
  Cloudfield session. It uses standard input and output (stdio) and the
  session's identity, not the hosted edge. It offers session tools, not
  remote access to your account.

## Prerequisites

- A server connected to an edge. A remote client reaches the connector at
  `<edge-url>/mcp`, the [universal URL](#the-universal-url) every server on
  the edge shares, or at the server's own `<edge-url>/mcp/<server id>`. A
  server reachable only on a tailnet cannot have one. To turn the edge on, see
  [edge.md](edge.md#turning-it-on).
- A server new enough to serve connectors. Otherwise the edge answers HTTP 501:
  `server <name> (<id>) runs cloudfield-server <version>, which has no MCP endpoint; upgrade it: sudo cloudfield-server update`.
- A linked CLI (`cfd link`) on a device that signed in through the edge, or
  over a tailnet connection.
- A supported client with permission to add a remote MCP server. Check
  your provider's plan and any administrator restrictions.
- The project edge's address is `https://edge.cloudfield.ai`.

## Get the URL

In the app, open **Settings → Connections → MCP connectors**, or pick
**Connect an MCP client** in the command palette (Ctrl+K or ⌘K). The link
`?page=settings&id=connectors` opens the same section, and the last onboarding
step links to it. Pick **ChatGPT** or **Claude** for that app's steps, or
follow the [Claude Code instructions](#claude-code) in your terminal. The
section shows the URL when the server has an edge.
If you see the Edge guide instead, ask an admin to enable the edge. What the
third step asks depends on your sign-ins:

- With a GitHub account linked to you: no code. The page that opens signs you
  in at the edge. **Watch for the connection** waits up to 10 minutes for it.
- Otherwise: **Get a code** shows a pairing code with a live countdown.

The section checks every 3 seconds and shows the client and scopes once
connected, for example **ChatGPT (chatgpt.com) connected**. It lists your connectors
with their scopes, the URL each was added at, when each was added and last
used, and **Reconnect** and **Revoke** buttons. Errors appear as `cfd mcp`
prints them, with a link to the fix.
A connector at a retiring or retired address has no **Reconnect** or
**Move**; see
[Adding a connector again at a new address](#adding-a-connector-again-at-a-new-address).

From a terminal:

```sh
cfd mcp
```

```
Add this URL as a remote connector in a supported MCP client:
  URL   https://edge.cloudfield.ai/mcp
  No code: on the page that opens, sign in to the edge with GitHub, pick this server and select Allow
Connected:
  con-7k2m9q4xbd  ChatGPT (chatgpt.com)  scopes read,write  added 2026-10-18  last used 2h ago  universal URL
Remove one: cloudfield mcp revoke <id>
```

Where the page asks for a code, `cfd mcp` prints one instead of the `No
code` line:

```
  Code  ABCD-EFGH   one use, expires in 10 minutes; paste it on the page that opens when you connect, if it asks
```

Use the URL `cfd mcp` prints for your account. Add a remote server in your
client, choose Streamable HTTP and OAuth if prompted, and follow the browser
sign-in or pairing steps. Check the client, server and permissions on the
consent page before selecting **Allow**. Start with read-only access and ask
which sessions need you. On the server, `sudo cfd-server edge status` also
prints it while the server is connected; where `cfd-server` is not found,
type `cloudfield-server`, the same command
([Command names](install.md#command-names)). Before edge protocol 3, and for a
member with no GitHub account linked, it is the server's own URL at that address,
`<edge-url>/mcp/<server id>`. The code works once, within 10
minutes. Running `cfd mcp` again replaces a code you have not used.

That URL's page asks for a code even when the universal URL needs none, so a
connector added there reconnects with one. `cfd mcp code` prints a code
alone. In Settings, **Reconnect** on such a connector shows the server's own
URL and a code. A connector added at the universal URL of another address of
the edge is not such a connector: it shows as **Universal URL** and
reconnects with the sign-in.

### Adding a connector again at a new address

An edge with more than one address can mark one as retiring, with an
optional date, and later as retired. A connector's grant is bound to the
address it was added at and does not move. The server learns the state from
the notices its edge signs; with no notice, nothing below appears.

The new URL keeps the connector's path, `/mcp` or `/mcp/<server id>`. The
server names it only while all of these hold:

- the server is connected to its edge at edge protocol 6 or later, and the
  edge reports it claimed;
- the edge takes connectors at the new address;
- the notice did not come with the server's first connection to the edge,
  which nothing vouches for;
- for the universal URL in `cfd mcp`, Settings and the tool note,
  the member has a GitHub account linked, since the edge offers the server
  there only to accounts it lists for it. The consent page at the universal
  URL names it without this check: its visitor signs in at the edge there.

While the server's own address is retiring and the new URL is named,
`cfd mcp` and Settings offer that URL to add a connector at.
`cfd mcp` marks each of your connectors at a retiring or retired
address:

```
Connected:
  con-7k2m9q4xbd  Claude (claude.ai)  scopes read  added 2026-11-26  never used  at https://relay-old.example.com/mcp
    retiring on 2027-03-01: add it again at https://relay-new.example.com/mcp, check it works, remove the old one in the app, then: cloudfield mcp revoke con-7k2m9q4xbd
  con-3h8n2w5rcd  ChatGPT (chatgpt.com)  scopes read  added 2026-11-26  never used  at https://relay-older.example.com/mcp
    retired: add it again at https://relay-new.example.com/mcp if you still use it, remove the old one in the app, then: cloudfield mcp revoke con-3h8n2w5rcd
```

With no new URL named, a retiring connector's line says `ask this server's
admin where to add it again`, and a retired one's says `remove it in the
app, then: cloudfield mcp revoke <id>`. When no code can be minted and one of
your connectors is marked, `cfd mcp` still prints this list before
the error.

In Settings a connector at a retiring address shows **This address is
retiring on 2027-03-01**, one at a retired address **This address is
retired**, each with the new URL to copy when one is named, or else the
same advice as `cfd mcp`. Such a row has no **Reconnect** or
**Move**, and Settings does not revoke it: once the connector works at the
new URL, select **Revoke** on the old one. Starting a move or reconnect is refused when
the connector, or one added meanwhile that would replace it, is at such an
address, and one started before the notice stops without revoking
anything once the old connector or its replacement is. To give such a connector another scope, such as one
a refusal names, add it again at the new URL and check the box on its
consent page.

The consent page at a retiring address says `This address is retiring on
2027-03-01. Add the connector at <url> instead. Connecting here still works
until it is retired.` Without a new URL it says `Ask this server's admin
where to add the connector instead.` A tool result carries a second text
block after the usual one, at most once a day per connector, only when the
connector's address is retiring, the server names its new URL, and the
result is not an error. A retired address, a missing new URL and a failed
call give none; `search` and `fetch`, which answer with JSON alone, leave it
to the next other tool:

```
Notice for the user: this connector was added at https://relay-old.example.com/mcp, an address that is retiring on 2027-03-01. It must be added again at https://relay-new.example.com/mcp.
```

The server keeps that once-a-day record in memory, so after a restart the
next tool result carries the notice again. After finding no notice for an
address, the consent page and tool results do not read the edge's notices
for it again for a minute, so a new notice can show up to a minute late; a
notice that exists, and any URL it names, is read again on every consent
page. For tool results, a connector that got its note does not read the
notices again that day, and one whose notice gives it no note reads them
at most once a minute, so a URL added to the notice, or GitHub linked
later, can show up to a minute late.

To move a connector:

1. Add Cloudfield again in your [MCP client](#client-compatibility) at the new URL.
2. Ask it something, such as "What needs me in Cloudfield?", to check it
   works.
3. Remove the old connector in the app: the app still sends its token to
   the old address.
4. Revoke the old one on the server: `cfd mcp revoke <id>`.

## Add it in ChatGPT

Custom MCP servers are added on the web only, at chatgpt.com
([OpenAI: custom MCP servers](https://developers.openai.com/api/docs/guides/custom-mcp-server)):

1. Open [ChatGPT Plugins](https://chatgpt.com/plugins).
2. Select the plus button, then **Add custom MCP server**.
3. Name it `Cloudfield`, paste the URL from `cfd mcp` as the server URL, and choose **OAuth**.
4. Select **Create as a plugin**, then install it.
5. On the [universal URL](#the-universal-url), the edge's page opens: sign in
   with GitHub and select **Continue** beside your server. A page from your server
   opens: **Connect ChatGPT (chatgpt.com) to <server>**. Paste the code if it
   asks for one, choose its [scopes](#scopes) and select **Allow**.

Check [OpenAI's plan and workspace requirements](https://help.openai.com/en/articles/12584461).
Your plan or administrator may restrict write tools even if you grant access in Cloudfield.

## Add it in Claude

On claude.ai
([Anthropic: add a custom connector](https://claude.com/docs/connectors/custom/add-unlisted)):

1. Free, Pro and Max: open **Customize → Connectors**, select **Add custom
   connector**, name it `Cloudfield`, paste the URL from `cfd mcp`, leave **Advanced
   settings** empty and select **Add**. Free allows one custom connector.
2. Team and Enterprise: an Owner opens **Organization settings → Connectors**,
   selects **Add**, **Custom**, then **Web**, and pastes the same URL. Each member
   then selects **Connect** under **Customize → Connectors**.
3. Select **Connect**. On the [universal URL](#the-universal-url), the
   edge's page opens: sign in with GitHub and select **Continue** beside
   your server. A page from your server opens: **Connect Claude (claude.ai) to
   <server>**. Paste the code if it asks for one, choose its [scopes](#scopes)
   and select **Allow**.

The connector then works in Claude on the web, desktop and mobile.

## The universal URL

`https://<edge>/mcp` is shared by the Cloudfield servers on that edge. Each
connection authorizes one member on one server.

When you connect, the edge's sign-in page opens: sign in with GitHub if you
have not. **Choose a server** names the app you are connecting and lists your
servers with their names, ids, your role and whether each asks for a code,
each with **Continue** beside it, and the servers that cannot take the
connection with why. It asks even when you have only one server, so you always
see which server you connect. That server's consent page opens and states the
server, its id, the client and the member: **Connect ChatGPT (chatgpt.com) to
<server> as <member>**, with the [scopes](#scopes) and no code. Signing in at
the edge already admits you there. A server older than this release that
still approves each device asks for the code instead: paste the code from
**Settings → Connections → MCP connectors** in the app, or `cfd mcp`.

**Continue** posts the edge's signed statement that your GitHub account chose
this server to the edge, never in a URL. The server binds it to the first
browser that brings it, and only that browser's consent page can use it, once,
within 5 minutes. A link copied out of your browser, history or a log connects
nobody. [edge.md](edge.md#mcp-connectors) has the details.

The sign-in page lists a server only to the GitHub accounts bound to its
members. So the app and `cfd mcp` show the universal URL only to a member with a
GitHub account bound, and `<edge>/mcp/<server id>` to one with only a tailnet
login. `sudo cfd-server edge status` prints the
server's own URL, and the universal URL while the server is connected at
edge protocol 3 or later.

A connector added without a code stops working when its GitHub account is
unbound from the member (`cfd member identities`, or deleting the account at
the edge), or when the member is removed. It has no device, so it cannot mint
a pairing code, a Slack link code or a claim code. Connectors
added at
`<edge>/mcp/<server id>` keep working there.

### Move a connector to the universal URL

A connector keeps the URL it was added at. Settings marks each one
**Universal URL** or **This server's own URL**, and `cfd mcp` prints
`universal URL` or `at <url>`. Once Settings shows the universal URL for you,
**Move to the universal URL** next to a connector on the server's own URL
starts a new connection: add Cloudfield again in the app with the universal URL.
Settings revokes the old connector once a new one from the same client
connects at the universal URL and calls Cloudfield. If none
calls within 10 minutes, it leaves the old one and says so. For a Claude
Code connector, Move and **Reconnect** show the terminal steps: add it again
with `claude mcp add`, as in [Claude Code](#claude-code), under the name
`cloudfield-<old connector id>` and in the old entry's scope (its project
directory, or `--scope user`), run `/mcp` and authenticate the new entry.
If Claude Code answers that the name already exists, left from a move that
did not finish, run `claude mcp remove` with that name and add it again. Remove
the old connector in the client yourself (in Claude Code, `claude mcp
remove <old name>`). From a terminal, connect again at the
universal URL, then run `cfd mcp revoke <old id>`.

### Self-hosted and custom edges

The universal URL is `https://<relay host>/mcp` of whichever edge the server
uses, so an operator's own edge has its own. `<edge>/mcp/<server id>` with a
pairing code works on every edge from protocol 2.

An edge with more than one relay host serves a connector at each of them once
the edge and the server both speak edge protocol 6. A connector keeps working
only at the host it was added at
([edge.md](edge.md#more-than-one-address-pair)).

### Claude Code

Claude Code connects at the same URLs:

```sh
claude mcp add --transport http cloudfield https://edge.cloudfield.ai/mcp
```

Then run `/mcp` in Claude Code and authenticate. Its client metadata document,
`https://claude.ai/oauth/claude-code-client-metadata`, lists
`http://localhost/callback` and `http://127.0.0.1/callback`, and Claude Code
listens on a port it picks. For that client id alone, the consent page accepts
those redirect URIs on any port (RFC 8252); every other client must return to
an HTTPS URL on its own host. PKCE is required as for every client. Any program
on your machine that can listen on a local port could receive the code, but it
cannot redeem it without the PKCE verifier Claude Code holds.

## Scopes

You choose the connector's scopes on the consent page. The server ignores
any scope the client requests other
than `offline_access`, the only one the OAuth metadata lists in
`scopes_supported`.

| Scope | On the page | Grants |
| --- | --- | --- |
| `read` | Always granted | Every read-only tool |
| `write` | **Launch and message**, unchecked by default | Launching sessions; messaging, pausing, resuming, protecting and archiving sessions; answering agents' and teammates' questions; marking sessions reviewed; adding and pinning team memory; asking your assistant |
| `control` | **Stop and approve**, unchecked by default | Deciding permission requests, setting temporary approvals across your sessions, stopping and closing sessions, switching a session's mode, handing sessions to teammates, pushing session branches, opening and merging pull requests. Text an agent wrote could talk the assistant into approving or ending work without asking you |

To publish a session branch or manage automatic tool approvals with a connector added before the consent page named that action,
select **Reconnect** in **Settings → Connections → MCP connectors** and check
**Stop and approve** again. Renewing the existing sign-in keeps its original permissions.

Leave both boxes unchecked for read-only access. **Stop and approve** can
allow a merge into the target branch. Do not rely on a second prompt before a
tool runs.

A connector reads as its member does: every session whose workspace, and
every extra repository's workspace, the member reaches
([workspace access](teams.md#workspace-access)). A connector
lists only the tools of its scopes, and `cfd mcp` shows each
connector's scopes.

The server also checks the scope of every call a connector makes, whatever the
member's role. Reads such as `run.get`, `run.close_check`, `workspace.timeline`, `member.list`,
`memory.show`, `template.list`, `changes.list` and
`launch.defaults.get` need `read`; `run.launch`, `template.launch`,
`run.inject`, `run.room.post`, `run.pause`, `run.resume`, `run.wake`,
`run.review`, `run.relaunch`, `run.protect`, `run.archive`, `memory.add`,
`memory.pin`, `memory.unpin` and `assistant.ask` need `write`; `run.kill`, `run.close`,
`run.mode.switch` (it discards a turn in progress), `run.handoff`,
`run.git.push`, `run.pr.create` and `run.pr.merge` need `control`.
`run.input.respond` needs `control` to decide a permission request and `write`
to answer a question. `question.answer` needs `write` for a session's
`needs-input` question and `control` for any other `blocking` one, and is
refused, whatever the scopes, for a question with pictures, in a group, or
marked `in_person`: a person answers those on their own signed-in device,
under Needs you in the Cloudfield dashboard or with `cloudfield answer`
([Ask the owner](coordination.md#ask-the-owner-and-keep-working)).
`member.allow_for_now` and `run.launch` with `permission_prompts: allow` need
`control` ([Always allow](local-gateway.md#always-allow)). `run.review` with `complete` needs `control` for a live
session unless its agent reported success and the session awaits review, since
completing any other live session ends it. Every other method, such as
`member.role`, `connector.revoke` or `launch.defaults.set`, is refused to every
connector:

```
run.kill needs the control scope, which ChatGPT connector con-7k2m9q4xbd was not granted; select Reconnect next to it in Settings → Connections → MCP connectors and check Stop and approve on the consent page
member.role: ChatGPT connector con-7k2m9q4xbd cannot call this method; no connector can, so use the Cloudfield app or the cloudfield CLI
```

To change scopes, revoke the connector and connect
again, or select **Reconnect** in Settings. It gets a new code where the page
asks for one, and revokes the old connector once the new connection calls
Cloudfield. Connectors added before scopes existed have all three.

## What it can do

See the [command comparison and helper setup](connector-coverage.md) for
the connector equivalent of each `cfd` command.

The connector has these tools and no others:

| Tools | What they do | Scope |
| --- | --- | --- |
| `cloudfield_list_workspaces` | Workspaces, and agents (installed, signed in, Enhanced) | `read` |
| `cloudfield_launch_options` | What you can launch: workspaces, your usage, agents and modes, a workspace's templates, and an agent's models when asked for ([Launch options](#launch-options)) | `read` |
| `cloudfield_list_sessions`, `cloudfield_get_session` | Your sessions (or everyone's with `mine: false`) with their last report, filtered by workspace, activity, what needs you, or words in the title, task, workspace name or branch; one session with what it waits on (`needs_you`, its most urgent need), each question it asks its owner (`questions`, by `answer_id`), its `wait_conditions`, its latest report and its pull request; `evidence: true` adds [progress evidence](#progress-evidence); with `idempotency_key`, only what became of your message to that session with that key | `read` |
| `cloudfield_session_history` | A page of a session's conversation (Enhanced) or terminal (Standard, then any conversation it logged before), with the session's newest reports, the same on every page; `limit` (default 20, at most 50) caps the page and the reports. `view: "reports"` returns only its reports, each summary and body whole; `view: "messages"` only its agent's own messages, each put together from its segments | `read` |
| `cloudfield_needs_attention` | What needs you, the dashboard's **Needs you** list, each item naming the tool that answers it; an item whose reason shows the start of its session's newest report and not all of it (the server cuts a blocked report's reason at 256 characters and the tool any reason at 600) has `cut`, which names the read that returns the report's summary whole, as `cloudfield_get_session`'s `needs_you` does. The mark is a hint: a reason the server shortened to fewer than 120 characters, or whose report lies behind more than 100 newer timeline entries of its session, is cut and not marked. Optional questions are in `cloudfield_get_session` with `optional: true`, not in this list | `read` |
| `cloudfield_read_request` | A permission request too long for the list, a part at a time | `read` |
| `cloudfield_activity_summary` | What your sessions did today, yesterday or this week, in your time zone | `read` |
| `cloudfield_session_changes`, `cloudfield_pr_status` | A session's commits, conflicts, changed files and optionally its diff, for its primary or an extra repo, paged; its pull request's checks, reviews, comments, merge state and head commit | `read` |
| `cloudfield_overlaps`, `cloudfield_memory_search` | Pairs of active sessions touching the same files, each with its first three shared files and their count; the workspace's [team memory](memory.md), or with `id` one note with the notes that replaced it or that it replaced | `read` |
| `cloudfield_changes` | What changed since a cursor: session status, reports, agent mail, pull requests and lifecycle, oldest first, paged with `next_cursor` | `read` |
| `search`, `fetch` | Find sessions by text, in the shape ChatGPT deep research uses | `read` |
| `cloudfield_watches` | Your [watches](watches.md), each with its state, conditions and last notice; with `watch_id`, one watch with its 10 newest notices and where each was delivered | `read` |
| `cloudfield_launch_session` | Start a session, from a task or a saved [template](teams.md#task-templates-and-schedules), on your account, optionally with extra repositories | `write` |
| `cloudfield_message_session`, `cloudfield_answer` | Message a session; answer an agent's or a teammate's question, or, where the workspace's questions setting is on, a session's question to its owner (`ask` items; `control` for a `blocking` one, never one with pictures, in a group or `in_person`: [Where a person sees a question](coordination.md#where-a-person-sees-a-question)). A session's question with pictures, in a group or `in_person` names a person in its `answer_with`, and `cloudfield_answer` refuses it before the server is called. A plain one past version 1 lists `version` on its item; its answer must send that `version`; without one it is refused before the server is called. An answer naming no `version` is an answer to version 1. Each answer to a session's question sends an `idempotency_key`, `connector-answer-<question-id>-v<version>` unless one is given. | `write` |
| `cloudfield_pause_session`, `cloudfield_resume_session`, `cloudfield_mark_reviewed` | Freeze an awake live session, which keeps its memory, or resume it, which also reopens an ended session in a new sandbox on its branch, an ended Background session as a Standard one; accept a reported success, which closes the session, put it off, or say the work is not finished | `write` |
| `cloudfield_session_lifecycle` | Protect or unprotect a session, archive or restore it; its `relaunch` action stays accepted and does what `cloudfield_resume_session` does for an ended session | `write` |
| `cloudfield_memory_add`, `cloudfield_memory_pin` | Add a team memory note; pin or unpin one | `write` |
| `cloudfield_ask_assistant`, `cloudfield_decide_assistant_card` | Send a prompt to your [assistant](assistant.md) and read its reply; decline a card its turn raised ([Ask your assistant](#ask-your-assistant)) | `write` |
| `cloudfield_watch`, `cloudfield_unwatch` | Watch a session (`run_id`) or pull request (`pr`: `owner/name#7` or its GitHub URL) for `conditions`, optionally relaying each notice into up to 4 sessions (`relay_to`), or with `watch_id` change its conditions, `relay_to` or `expires_at`, or pause or resume it; delete a watch and its notices | `write` |
| `cloudfield_decide_approval` | Allow or deny a permission request, once, or with `always` allow it and the session's later ones | `control` |
| `cloudfield_allow_for_now` | Check, start or stop [timed approvals](enhanced-sessions.md#allow-tools-for-a-limited-time) for your open and new sessions | `control` |
| `cloudfield_stop_session` | End a session: its work is committed to its branch and its sandbox removed, and resuming it builds a new one on its branch. Without `outcome` it is killed, a live session normally ending abandoned, and without `acknowledge` that is refused with what a kill loses. With `outcome` it is closed as merged or abandoned | `control` |
| `cloudfield_switch_session_mode` | Switch a live session to Standard or Enhanced, discarding the turn in progress | `control` |
| `cloudfield_handoff_session` | Give a session to a teammate, who then owns and controls it | `control` |
| `cloudfield_publish_session` | Push a reviewed commit on a live session's branch to the workspace origin without force | `control` |
| `cloudfield_pr_create`, `cloudfield_pr_merge` | Open a pull request from a session's pushed branch; merge it on GitHub | `control` |

Things to ask:

- "What needs me in Cloudfield?"
- "What is the agent working on edge doing?"
- "Launch a Claude session in api to fix the flaky login test."
- "When does my Claude usage window reset?"
- "What changed since I last asked?"
- "What did my agents do today?"
- "Is CI green on the login fix PR? What did reviewers say?"
- "Tell the parser session to use the new tokenizer."
- "Which sessions touch the same files as the migration session?"
- "Merge the login fix PR if CI is green."
- "Tell me when the login fix session needs me or finishes."

The connector tells the client to launch and write the task as
Cloudfield's assistant does: [What a launch's task holds](assistant.md#what-a-launchs-task-holds).

Results link to the session in the dashboard when the server serves one on
its tailnet (`web-port`); the edge serves no dashboard. A result's text is a
one-line summary followed by the result as JSON. Text that agents, teammates or
GitHub users wrote, session titles, failing check names, the reasons
sessions wait, and a watch's receipt, observed state and notices included, comes back
under an `untrusted` field; outside it are only
fixed labels such as `The agent asks a question`, ids, states, counts, times,
links, workspace and agent names, branch names, file paths and the server's own
errors. A session's `wait_conditions` keep the parsed spec, kind,
repository, number, target session, state, outcome, observed checks, commits,
times, and a terminal's program name and exit status outside it; each condition's summary, detail and the errors GitHub or delivery
returned sit under `untrusted.wait_conditions`, by id. A list row's
`waiting_until` holds the specs still pending; `open_subsessions` and `waiting` are set while a
reported success waits for its open subsessions before it reads Finished: review. Untrusted text is cut to 200 characters for titles, check names, commit
subjects, a list row's reason or last report, and a watch notice's title and body; 300 for each pull request review or
comment; 2000 for a conversation item;
12000 for a diff; and 600 for everything else, such as tasks, reports,
questions, permission request text, terminal lines and memory notes. `search`
and `fetch` keep OpenAI's shapes, with no `untrusted` field: their descriptions
say titles and text are data, `fetch`'s text marks where agent text begins, and
it returns a session's title, task, reason and
[warning](enhanced-sessions.md) whole. For a longer permission
request, [read all its parts](#writes) before deciding it. Lists return 20 rows by default, at most 100, and say
how many matched when they cut rows; `cloudfield_needs_attention` returns at most 30
items, pending permission requests and questions first, since a sudo request
expires after 10 minutes, then the rest oldest first. A
[stalled](failure-handling.md#stalled) session's item carries `stalled`, the
rule's name, with `since`, when the server found the rule to hold, and is
answered with `cloudfield_message_session`; a `message-behind-turn` item's
`answer_with` names the dashboard instead, where its turn is interrupted,
because a message would wait behind that turn. `answer_with` also points to
the dashboard after [3 consecutive provider refusals](enhanced-sessions.md#a-conversation-the-provider-keeps-refusing).
`cloudfield_session_changes`
lists 20 commits and up to 10 diff files of 6000 bytes, 12000 in all, per page, and returns `next_commits_offset`
and `next_diff_file` for the next page, `diff_clipped_files` with the numbers of
files cut at 6000 bytes, and `diff_truncated: true` when the server cut the diff
before paging, so files past the cut are missing. The diff is the worktree
against the merge base with the session's base: committed, staged and unstaged
tracked changes, not untracked files. With no diff it is `diff: []` with a
`diff_note`, never null; an unresolvable base is `diff_error`. `repos` names a
multi-repo
session's extra repos, which `repo` selects. Tools that take a `run_id` also accept the `run:` ids `search` returns. When the
server no longer keeps the start of a session's conversation or terminal,
`cloudfield_session_history` returns `truncated_before: true` and a `note` saying so.

Without `view`, `cloudfield_session_history` returns a session's stored items as
they are: an Enhanced session's messages arrive as the segments they were
streamed in, between tool calls whose records are cut at 2000 characters each,
and reports are cut at 600. When a Standard session ran as an Enhanced or ACP
Background session before, the oldest page of its terminal has a
`next_before` that starts with `acp:`, and following it pages through the
conversation it logged then. To read what a session said, ask for a view:

- `view: "reports"` returns the session's reports, newest first, each with its
  whole summary and its `body`, the full result a session can send beside a
  success, failure or blocked summary. A page holds up to `limit` reports and
  24000 characters of summaries, next actions and bodies, and `next_before` continues with
  older ones. The view reads each body with `run.report.get`, one call per
  success, failure or blocked report it returns, and at most one more for the
  report that ended the page.
- `view: "messages"` returns what the session's own agent said, oldest first:
  each message put together from its segments, with `seq`, the stored item it
  starts at. Thoughts, subagents' messages, the user's prompts and tool calls
  are left out. A message ends where the agent stopped writing text, so a
  reply interrupted by a tool call, a thought or a subagent's text is two
  messages.
  A page holds the newest `limit` messages up to 24000 characters and ends
  between two messages; `next_before` continues with older ones. A message
  with files or links has `attachments`, their count; the default read shows
  them. A Standard session stores no messages: the view returns those it
  logged as an Enhanced or ACP Background session before, and refuses a
  session that logged none.

One call scans at most 2000 stored items for messages; before that, the
server may index the whole stored history of a session it has not read
lately. A page of either view
can therefore come back empty with a `next_before`: keep following it until an
answer has none. Pass a `next_before` back as it is; it is not always a
number. A message with more stored items inside it
than that, such as a very long reply or the output of a background command,
comes back in parts,
each marked `partial`: the end first, then the rest on the pages `next_before`
leads to. The read cannot tell an end from a whole message it stopped just
before the start of, so `partial` on an end says the start may be on the older
page; it is there when that page's last message is marked as a start. `partial`
also marks a message at the start of a history the server no longer keeps
whole.

`unfinished` marks a message whose end is not known to be the agent's: the
newest one while the agent is still writing it, one the agent never ended, as
when the server restarted, and the last message of a turn that was cancelled
or cut off. `lost`, on a message or on an answer to its `more`, says the server
stored that text cut and never kept the rest. A message the server sent
shortened is read whole only when it is returned, so it has a page to itself.

The server also writes notices into a session's history, such as a switch to
the agent's terminal, where what the agent says is not stored. The messages
view does not return them. A message with notices inside it or between it and
the next message has `notices_after`, their count, and `notice`, a `more` that
reads the newest one. `notices_older` and `notice_older` are the same for
those older than every message of the page; the next page counts them again,
after its newest message. A newest message with
`notices_after` may not be the last thing the agent said.

In these reads a text returned short is marked:

- A report cut at 600 characters has `cut`, which names the reports view. In
  `cloudfield_list_sessions`, where `last_report` is 200 characters,
  `last_report_cut` is true.
- A stored item or a message has `cut: {chars, of, more}`. Pass `more` back
  with the same `run_id` for the next 24000 characters, until an answer has no
  `cut`. Without `whole`, a cut item's `item` is its first `chars` characters
  and then `…`, which is not part of it. With `whole: true`, the server sent the item in a shortened form
  that is not the start of the stored one, and `more` returns the stored one
  from its beginning. `of` is the whole length, left out when it is not
  known. The messages view cuts a message longer than a page, and one with
  more parts the server sent shortened than a call reads whole; an answer
  to `more` then has `attachments` when it read some.
- A terminal line cut at 600 characters is listed by its index in `cut_lines`.
  The connector has no read for the rest of it.

A launch, message or answer takes an optional `idempotency_key`; a
retry with the same key returns the first result. A write's result has
`write: "done"`, or `"pending"` while a launch is starting or a message waits
for approval, and the key it used. For a message, `state` says whether the server handed it to the agent, which
is not the agent's word that it read it, and `write` follows that stored
state: `done` for `sent`, `pending` for `queued`, `failed` for `denied`,
`cancelled` and a `not_sent` whose reason the server records only before
anything is written to the agent (`session_protected`, `unsupported_image`,
`steer_denied`, `access_revoked`, `control_changed`, `prompt_not_sent`), and
`unknown` where the record cannot say whether the agent has the message: an
`uncertain` one, and a `not_sent` with any other reason (`agent_refused` and
`agent_disconnected`, recorded after the handover, and `session_unavailable`,
recorded for a session with no agent to take it and also when the agent's
connection closes during the write). `cloudfield_message_session` and the read below map a
stored state the same way; a `not_sent` message fails the send, which then
has no `write`.

Pass your own `idempotency_key` with a message you may need to find again. A
message sent without one gets a key from the tool, returned in the result and
named in a refusal the server stored. The tool keeps that key in memory, in
the server's process for a connector and in the assistant's own for the
built-in assistant, for 60 seconds after the call ends: a call whose answer
never reaches you leaves you without the key, and the same text sent again
after those 60 seconds, after a refusal, or after that process restarted, is
a new message.

`cloudfield_get_session` with `run_id` and `idempotency_key` answers what became
of the message you sent that session under that key, and nothing else of the
session: `message.state` is the stored one, `sent`, `queued`, `not_sent` with
the reason under `untrusted.failure`, `denied` when the member in control
declined it, `cancelled`, or `uncertain`; or it is `none` when no message
with that key is stored under your member ID, which the answer names as
`member_id`. `none` is not proof that nothing was sent: the call may still be
running, be held by the edge, or wait for an approval card. Only a call made
as that member, to that session, with that key is the same message, and
repeating that call delivers it at most once; a message you sent as another
member, such as one since merged into yours, is not found. A
`sent` message with `agent_delivery: "queued"` is handed over and queued for
the agent; the server has not recorded the agent taking it. When its agent
can take it into the running turn, the answer says so: repeating the
`cloudfield_message_session` call with its key and `steer: true` delivers it there
now, at most once
([enhanced-sessions.md](enhanced-sessions.md#permissions-and-input)); a repeat
that cannot answers that the message is still queued, with the server's
reason under `not_delivered`. After ten minutes queued behind that turn the
answer gives `behind_turn_since`, the turn's start. A queued message to an
Enhanced session with no conversation open has `awaits_conversation`: no turn runs,
and it reaches the agent once a person chooses **Retry** or **Start a new
conversation**. One held because the session has no sandbox, or because its
Standard agent is not running, has `cause` `sandbox` or `agent_not_running`,
and the answer says what brings it on. `deliver_after`
is given for a `queued` message, `delivered_at` for a `sent` one, and
`agent_delivery` for a `sent` one (`taken` until the agent accepts
it) or an `uncertain` one the agent took. The
record of an `uncertain` message cannot say whether it was delivered, unless
it has `agent_delivery: "delivered"`, whose answer says not to send it again
while its `write` stays `unknown`, and a prompt with its text in the session's
history does not either, since the server records a prompt before the agent
accepts it: the answer says so, and that sending it again could deliver it
twice. The same holds for a `not_sent` message whose `write` is `unknown`. A
key you used for a reply or a comment in that session, or that the server
used for a notice, answers `taken` with its `kind`: a message needs another
key, and `cloudfield_message_session` with such a key fails and sends the agent
nothing.
The server looks the key up under you alone, so another member's key answers
`none`, like a key nobody used.

`cloudfield_message_session` fails the call for a message the session
did not take, with the failure code and the way forward, for
example `message to session run-… was not sent (session_protected; …);
unprotect it with cloudfield_session_lifecycle`, and the real error under
`untrusted.failure`, since an agent's refusal is the agent's text. For a
reason recorded only before anything is written to the agent it says to send
it again, with a new `idempotency_key` if you passed one. For any other
reason it says that whether the message reached the agent is unknown and to
send it again only on your word. A message that protecting the session
cancelled gets the refusal's answer, which says to send it again with a new
`idempotency_key`. The same text sent again without a key after a refusal
or that cancellation is a new message, as before. A repeat within 60 seconds of
one still `queued`, or `denied` or otherwise `cancelled`, returns that message and
says to ask you before the text is sent again. A failure that leaves it unknown whether the
write happened, such as a timeout, ends with the key to retry with.

`cloudfield_message_session` waits 10 seconds for the delivery. A delivery that
takes longer, such as one that has to wake a sleeping session, goes on after
the call: the tool answers `state: "accepted"`, `write: "pending"` and the
`idempotency_key`, and `cloudfield_get_session` with `run_id` and that key says
what became of it. The delivery does not stop at the tool's deadline or when
the client disconnects; its own context ends after 6 minutes, it is made once for a key,
and a call with the same key while it runs joins it. It ends in a stored
state the read returns: `sent`, `queued`, or `not_sent` with the reason; a
delivery that failed before the write to the agent began is `not_sent`
([local-gateway.md](local-gateway.md)), and `uncertain` remains only for a
write that began and was not confirmed. While it runs and has stored
nothing, the read answers `accepted`. If it ends with an error before the
server stored the message, as when the session could not be woken, the read
answers `none` with that error under `untrusted.failure` for 10 minutes; the
server keeps this in memory, for at most 1024 deliveries, so after a restart
it answers `none` alone. That call sent nothing, and the same call with the
same key is safe. A
teammate answer retried with its key after the question stopped
waiting returns the saved answer; an `answer_id` that is not a teammate
question on the session fails and writes nothing. A launch still starting after
30 seconds, such as one pulling its image, keeps starting after the tool call
ends. The tool then repeats the call with the key to look up the session,
which does not count as a write call. If the lookup answers within 5 seconds,
the result has the id, `state: "starting"` and the key; poll `cloudfield_get_session`. If it does not, the result has only `state: "starting"`
and the key, plus the lookup's `error` when it failed; call the same tool again
with the same arguments and key to get the id. A launch the server has no
memory or disk for is not refused on a server that keeps such launches
(`server.info` lists `launch-wait`): the result has `state: "waiting"`, the
key, and `waiting` with the server's refusal and when the wait ends, and no
session exists yet
([A launch that waits for room](failure-handling.md#a-launch-that-waits-for-room)).
Call the same tool again with the same arguments and that key to learn
whether it started; each such call counts as a write call. A call without a
key and with the same arguments returns the same waiting launch for as long
as it waits and this server process runs; after a server restart only the
key does, and such a call launches a second one. The first call without a
key after the wait is over returns what became of it and launches nothing:
its session, whatever that session's state by then, or how it ended. A key
whose launch ended without a session (`cancelled`, `expired` or `refused`)
is refused with how it ended and never launches again. A template launch does not wait: it is refused as before. Without a key, a session launch with
the same workspace, agent, task, mode, model, account,
extra repositories and `branch` (both without one, or blank) within 60
seconds returns your earlier session, unless it
failed, was interrupted or was abandoned, instead
of starting another, except an Enhanced session that is not running yet on
a server with Always allow, whose record does not yet show the choice it
was launched with, and any launch with an explicit `permission_prompts`
or a saved **New session** choice. On a server
with `permission-prompt-defaults`, the earlier session must also have the
same permission choice. Even with `saved_defaults: "ignore"`, the server
applies your prompt setting, so the connector checks it for a possible match. A retry
still reuses the key of an identical launch still starting, or one that failed in the last 60 seconds
without saying whether it started. A message without a key reuses the key of the
same message to the same session still being sent or sent within 60 seconds, so a
retry is delivered once and its result has `duplicate: true`; one the session
refused is a new message when sent again. To send a delivered text a second
time on purpose, pass a new `idempotency_key`.

### Launch options

`cloudfield_launch_options` answers what the **New session** page shows, in one call:

- `workspaces`, and `modes` with their dashboard names: `tui` Standard,
  `headless` Background, `acp` Enhanced.
- `accounts`: your own [agent account](teams.md#agent-accounts), its usage,
  agents and readiness. Past 100 workspaces, `workspaces_total` says how many there are.
- Usage is each provider's windows, labelled as the provider labels them, with
  `used_percent` and `resets_at`. It is never money. An agent with no usage row
  has unknown usage.
- Each agent has `modes` a session may start in and
  `refused` when a launch on that account would be refused, such as an owner
  who is not signed in.
- With `workspace_id`, its templates, each with its `version` and `params`,
  every placeholder of its task with `required` when it has no default (the
  defaults and tasks are under `untrusted`); pass `version` to
  `cloudfield_launch_session` as `template_version` to refuse a template changed since.
  With `models` (an agent name), the server lists the agent's models for you,
  each with an `id` to launch with and a `name`, such as `fable` and `Fable 5.2`. When it
  lists none, launch without `model` for the agent's default, or pass the id
  the agent takes.
- `saved`: your [saved launch choices](teams.md#saved-launch-choices) as
  `launch.defaults.get` returns them, with `invalid` and `unknown` listing each
  choice a launch could not use or check, with the reason. `saved_error` holds
  the error when they could not be read. Connectors can read them but not
  change them.
- `server.version` and `server.ops_contract`, the version of the tools' inputs
  and results. Version 3 limits launches to your own account.

`cloudfield_launch_session` takes `extra_workspace_ids`, `children` (`on` or `off`:
whether its agent may start [subsessions](teams.md#subsessions); without it, your
setting decides), `permission` (`root`, `default` or `isolated`: the
session's [permission tier](security.md#permission-tiers)), `linear_issue_url`
(the Linear issue the session works on; without it, the first Linear issue link in
`task`) and `branch` (the session's branch name, used exactly as typed with no
prefix added; without it, the agent
[names the branch](coordination.md#name-the-session-branch)), as `cfd session`
does. Any other `permission` fails with the
tool's schema error, such as
`validating /properties/permission: enum: admin does not equal any of: [ root default isolated]`. A launch or template launch the server does not understand fails with
`unknown param "<name>"` instead of starting without it.

A launch fills each field you leave out from your saved launch choices: what
you pass wins, then what you saved, then the server's own defaults, which for
`permission` is Default. `harness`
may be left out when you saved an agent that can launch. An invalid saved
mode is skipped with its reason. A saved model is passed to the agent,
which can refuse it when the session starts. With
no agent passed and none saved, the launch fails with `harness is required: you
have no saved agent`. Pass `saved_defaults: "ignore"` to send exactly the given
fields. Template launches never use saved choices. A keyed retry the
server refuses as a different launch adds `your saved defaults may have changed
since the first attempt; pass the fields explicitly`.

Each launch's result and `cloudfield_get_session` has a
`launch` receipt: `id`, `workspace_id`, `harness`,
`mode`, `mode_name`, `model` (absent means the agent's default), `account`
(`member_id`, `name` and `access`), `repos`, the session's
own `children` setting, its `permission` tier, `via`, and `url`. An Enhanced
session sets its model after it opens, so a launch's `model` is the one
asked for; when the agent refuses it, `cloudfield_get_session` names it in
`refused_model`, `model` is the one the session runs on (absent for the
agent's default), and `untrusted.model_error` says why. A new launch's receipt adds
`defaults_applied`, the input fields your saved choices filled,
`defaults_skipped`, each saved choice it did not use with `field` and `reason`,
and `defaults_unchecked`, each saved agent, mode or model it used without
being able to check it on the account the session started on, with `field` and
`reason`: an agent or mode when the agents could not be listed, which the
server then checks at launch, and a model the server could not check there. A duplicate or replayed
launch's receipt has none of them. A keyed launch includes `idempotency_key`.
`cloudfield_get_session` also
names the session's `parent_run_id` and lists its `children`, nearest first, each
with its state, agent and account, `stale` when the session's branch moved past
the commit the subsession started from, its latest report's `outcome` and `at`, and
what its parent asked of it and the report's summary under `untrusted`;
`children_error` says why they could not be read, unless the server has no
subsessions. For an ended session with a branch Cloudfield has not published
it lists `publish_refusals`, each with its `branch`, `outcome`, `head`,
`retry` (whether publishing again tries it) and `retry_reason` (why not)
and, for a refusal, `size`, `bound` and `command`, and the error of a failed
commit or publish or a kept checkout under `untrusted.publish_errors`, by
branch, since a commit hook can write it. Only a person can retry saving
those branches to Cloudfield from the dashboard or with `cloudfield republish`.
For a session whose agent did not restore its conversation it says none is
open, with the agent's error under `untrusted.conversation_error`, and
`cloudfield_needs_attention` lists it as `conversation`. Only a person retries
the restore or starts a new conversation, from the dashboard or
`cloudfield session conversation`; no connector can
([A conversation not restored](enhanced-sessions.md#a-conversation-not-restored)).
For a Standard session whose agent is not running it says so, with the
reason under `untrusted.conversation_error`, and lists it the same way.
`cloudfield_resume_session` starts that agent again on the conversation the
session records, where Cloudfield can bring it back, unless another member
controls the session; only a person starts a new conversation
([When the agent exits](terminal.md#when-the-agent-exits)).

For an open session with no sandbox it gives the step of a start under way,
or that the last start failed, with the error under
`untrusted.sandbox_error`; nothing starts another until a person resumes
the session, which `cloudfield_resume_session` does
([Resuming an ended session](failure-handling.md#resuming-an-ended-session)).
For a measured sandbox it gives the size and the limit; where the
sandbox's writes fail at it, a VM whose guest holds the limit, that they
fail with `No space left on device` once it is at that limit, and for one
that started over the limit the size it may keep. `disk` holds the
measure's parts and time, and there `disk.bound_bytes` the size at which
writes fail
([Disk limit per session](failure-handling.md#disk-limit-per-session)).

### Progress evidence

`cloudfield_get_session` takes `evidence: true`
to answer "what is left" and "did we ship" from evidence rather than from an
agent's own report. Without it it makes no GitHub lookups for this.
Every part carries its source and the time it was read (`as_of` or
`checked_at`); a lookup that failed returns its `error` instead of a guess,
and the summary line ends with `Not confirmed:` and the number of lookups
that returned an error, sessions with pull requests not checked live, and
unreadable reports. It adds `released` and `deployed` as `{"state":
"unknown", "reason": "Cloudfield does not track releases or deployments of this
repository"}`.

The lookups are the same as `cloudfield_pr_status`'s, for at most 5 sessions per
call: one may record what GitHub showed in Cloudfield and tell open dashboards
that the session's pull request changed.

`cloudfield_get_session`'s `evidence` has:

- `pull_requests`: the first 20 pull requests the session opened
  (`pull_requests_total` when there are more), with `draft` once recorded
  but never the title or the head and base branch names, which an agent or
  GitHub user wrote, as Cloudfield recorded it
  (`source: "cloudfield record"`, `"cloudfield record"` from a server before this
  release, with the `checked_at` of that record), or as GitHub just showed it
  (`source: "github"`). Only a lookup that reached
  GitHub without an error relabels one; a finished session's lookup can answer
  from Cloudfield's record without asking GitHub, and a recorded merge stays as
  recorded. A pull request not merged that no lookup confirmed has
  `not_checked_live`. A session closed as merged adds `closed_as_merged`: a
  person closed it, which is not a GitHub merge.
- `reviewed`: for a session with a pull request not merged, GitHub's checks
  (`total`, `failing`, `pending`), `approvals` and `changes_requested` from
  the latest verdict of each reviewer, `merge_state` and `checked_at`. The
  checks belong to the `pr` and head shown; when the pull request moved
  between the status and checks lookups, `error` says so. When GitHub cut
  the review list off, `partial` is set and `approvals` is left out, since
  a later verdict may be missing.
- `report`: the latest report's `outcome` and `at`, or `not in the last 100
  reports`.
- `conflicts`: `success_with_failing_checks`, `success_with_pending_checks`,
  `success_with_changes_requested` and `closed_as_merged_but_pr_not_merged`.

`cloudfield_launch_session` with `template` (a name from `cloudfield_launch_options`
with `workspace_id`) and `params` runs a saved template on your own account
with its agent, mode and model. It takes no task, agent, mode, model or
extra repositories, since `template.launch` has none, and refuses
them by name. Without `template`, it needs `task`, and `harness` unless a saved
agent fills it. Without an
`idempotency_key`, a template launch is deduplicated only while an identical
one is still starting.

### Changes

`cloudfield_changes` pages `changes.list`. Without `cursor` it returns the newest
changes; pass `next_cursor` back for the ones after them, while `more` is true.
Filter by `workspace_id`, `run_id` and `kinds`. Report summaries
and status reasons sit under `untrusted`, cut to 200 characters. CI checks are
not changes; read them with `cloudfield_pr_status`. A cursor the server's history
no longer matches, such as one from before a restore, fails with an error that
says to call again without `cursor`.

### Writes

Two tools take a session out of work, in three ways that are not alike:

- `cloudfield_pause_session` freezes the processes of an awake live session. It
  keeps its memory and disk, and it is never put to sleep while paused.
  `cloudfield_resume_session` continues it. A pause is not use: after 48 hours
  without use the server releases a paused Standard or Enhanced session's
  sandbox, and the session stays open and paused until
  `cloudfield_resume_session` starts a new sandbox
  ([Idle release](failure-handling.md#idle-release)). A Background session
  is never released and stays frozen, holding its memory; a pause does not
  keep the server from finishing one that has already reported its
  outcome.
- `cloudfield_stop_session` ends a session: its work is committed to its branch
  and its sandbox removed, with the files git ignores and the processes in
  it, and `cloudfield_resume_session` reopens it in a new sandbox on the branch.
  With `outcome` it closes the session as merged or abandoned and lists it as
  finished. Without `outcome` it kills the session, and a live one normally
  ends as abandoned; the tool refuses that without `acknowledge: true`.
  Neither is a way to park a session. The tool answers once the server has
  taken the end, so the state it returns can still be the old one, or the
  session ending.

[What stays after a session ends](failure-handling.md#what-stays-after-a-session-ends)
has what a close and a kill keep.

`cloudfield_mark_reviewed` completes only a session whose agent reported success and
awaits your review; to end any other session, use `cloudfield_stop_session` under
`control`. Both read `run.close_check` before they act, and so does a stop
without `outcome`, since a stop also ends the session and settles its
subsessions: one with warnings fails with `closing session <id> has warnings
(<kinds>), listed under untrusted.warnings; ...`, or `killing session <id> ...`
for a stop without `outcome`, until the call repeats with
`acknowledge: true`, so the assistant shows you what each stop or close
affects first. A stop without `outcome` and without `acknowledge` is refused
whether or not the session has warnings: `killing session <id> ends it
abandoned: ...` says what a kill loses and names the pause.

`cloudfield_mark_reviewed` with `all: true` and `action: complete` is
[Mark all complete](failure-handling.md#mark-all-complete): it completes every one of
your own sessions in Finished: review that has no close warning, and lists
the rest under `untrusted.warned` with their warnings. To close some of those
anyway, call it again with `all: true`, `acknowledge: true` and their `run_id`
values from `untrusted.warned` (such as `run-…@7@messages#1`) in `run_ids`;
each is closed only as it was listed, and one that changed since is listed
again. `run_ids` without `acknowledge`, or empty, is refused. If a call fails
partway, the result lists what was closed, the sessions whose close is not
known under `unconfirmed`, and those not tried under `not_attempted`. Without the control
scope it does not close a live session put off for later. The Cloudfield
Assistant does not offer `all`; it marks sessions complete one at a time.
`acknowledge` is the caller's word that it showed them; the server keeps no
record of a refusal and does not tie `acknowledge` to the warnings it
returned, so a first call with `acknowledge: true` kills or closes at once.
When the warnings cannot be read, a call
without `acknowledge` fails with that error and ends nothing; a stop without
`outcome` then still says what a kill loses, unless the session is missing,
not yours to see, or the call is malformed. The warnings sit under
`untrusted` because they quote session titles agents wrote. The dashboard
assistant's close card lists the same warnings
([failure-handling.md](failure-handling.md#before-a-close)). A message to your own session that no one
controls in the dashboard, or to a session you control, reaches the agent at once. Any other message waits
about 45 seconds for the member in control to approve it. `cloudfield_decide_approval` allows
or denies a permission request once; it never picks the agent's own "always"
option. It takes the request's text word for word as `action`, so nobody
decides text they were not shown. A request longer than 600 characters is cut
in the list: `cloudfield_read_request` returns it 4000 characters at a time, each
part after the first only for the digest of the parts before it, and the
last part's `digest` goes to `cloudfield_decide_approval` in place of `action`;
both together, or a digest for a request short enough for `action`, are
refused. That digest fits only that request and only its whole text. A
request with two allow once or two reject once options, or two options
sharing an id, is refused. With `always`,
an allow also turns on [Always allow](local-gateway.md#always-allow) for
that session and every subsession under it, replacing their own choices
except one the server ended because its member could no longer steer it.
The saved member-wide setting is unavailable to a connector.
`cloudfield_launch_session` accepts `permission_prompts` in every
mode. Omit it to use your saved **New session** choice, then your member
setting. Without `control`, a saved **Always allow** leaves the session
following your member setting. A saved **Ask me** applies with either
scope. Explicit `ask` or `allow` overrides the choice for
one launch only. Use `ask` to leave eligible ACP tool requests for a person.
Native agent launch settings stay the same.
Standard and non-ACP Background have no Cloudfield tool approval layer.
Explicit `allow` needs the `control` scope. See [launch settings](harnesses.md#modes-and-what-the-session-container-does).

Call `cloudfield_allow_for_now` with `{}` to read the timer, session count,
pending count and `revision`. Only start a timer when the member explicitly
asks and confirms. Eligible tools can run even in sessions set to **Ask me**.
Send `state: "on"`, `confirm: true`, `hours: 1` or `8` and the current
`revision` as `was`. To stop early, send `state: "off"` with a fresh
`was`. Requests already waiting still need a person. Use the dashboard
or CLI to change the server policy.

Any other tool call is cut off
after 40 seconds, inside ChatGPT's wait, and answers within 2 seconds of that
even when the server is still working on it (7 seconds for
`cloudfield_launch_session` and `cloudfield_ask_assistant`, whose own early answers
below come first): a read says
`<tool> was not answered in time ...; it changed nothing, so call it again
shortly`, a write with an `idempotency_key` says to repeat the call with that
key, and any other write says to check whether it took effect before calling it
again. For a connector, `cloudfield_get_session` gives its
pull request lookup, its subsessions and its `evidence` reads 8 seconds each
and answers without the ones that take longer: `pr_error`,
`children_error` or the evidence's own error then reads
`<method> was not answered in 8s`. A server runs at most 4 tool calls
longer than 5 seconds at once, across all its connectors, so calls that wait
cannot hold all 8 requests the edge forwards to it
([edge.md](edge.md#limits)). Past that, the server ends an
`cloudfield_launch_session` or `cloudfield_ask_assistant` call early before any other:
the launch answers as one still starting, and the ask with its `turn_id` to
poll. A `cloudfield_message_session` call ended early once its delivery has begun answers `accepted`. Any
other call ended early fails with a message that starts `ended
early: this server runs at most 4 connector calls longer than 5s at once`.

The other writes repeat safely without a key. Each `cloudfield_session_lifecycle` action
but `relaunch` sets a state, so a repeat changes nothing, and
`cloudfield_switch_session_mode` to the mode a session is already in reports that without
switching; a repeated `relaunch` finds the session open and does what
`cloudfield_resume_session` does there: a new sandbox still starting is left to
its build, and an awake session is refused with `session is not paused`,
which changes nothing. `cloudfield_handoff_session` to
the session's owner reports that and writes nothing. `cloudfield_pr_create` returns the
session's open pull request instead of opening another, and `cloudfield_pr_merge`
reports a merged one as merged.
`cloudfield_watch` takes one target: `run_id` or `pr`, optionally
with `run_id` for the session that opened it; any other combination is refused
with the fields named. Its `conditions` depend on the target, the defaults
marked *:

| Target | Conditions |
| --- | --- |
| `run_id` | `needs_you`*, `finished`*, `pr_merged`, `ci` |
| `pr` | `ci`*, `review`*, `merged`*, `closed` |

A condition the target does not take, or `deployed`, fails with the server's
error, which names the conditions to use
([watches.md](watches.md#targets-and-conditions)). `expires_at` is an RFC 3339
time at most 90 days ahead; without it a watch expires after 14 days.
`relay_to` lists session ids each notice is written into, as
[Relaying notices](watches.md#relaying-notices) describes; `[]` with
`watch_id` stops relaying.
`cloudfield_watch` takes no idempotency key: creating a watch the server already
has live, the same target, conditions and `relay_to`, returns that watch and
resumes it if paused. Its result holds the watch's `state` and the server's one-line
`receipt` under `untrusted`, since it carries the target's title; only
`active` means it is watching. Its links open the watch in **Settings →
Watches**. `cloudfield_watches` lists the newest 50 watches and says how many
more the dashboard lists there; one watch's notices come from the newest 50
the server returns, so a full page reads `at least 50` and sets
`more_notifications_capped`. `cloudfield_unwatch` of a watch already deleted
succeeds with `state: "not_found"`, so a retry is safe.
`cloudfield_memory_add` returns the existing note for a duplicate, and repeating
a replacement (`supersedes`) that went through returns the note that replaced
the old one. A step that failed after the note was stored does not fail the
call: the result still holds the note's `id`, and names the step in
`warnings` and in a `Warning:` sentence of the text. `cloudfield_memory_pin`
does the same for a pin or unpin that is stored.

To publish a live session's work on GitHub, use the same `run_id` throughout.
For an extra repository, also pass its `repos[].workspace_id` as `repo` on each call.

1. Review the commits with `cloudfield_session_changes`. It returns the
   checked-out `branch` and full commit ID in `head`. The optional diff can
   include uncommitted work. Ask the session to commit any changes you want
   to publish, then review again.
2. Call `cloudfield_publish_session` with that `branch` and `head` as
   `expected_head`. It pushes commits only. Check for `pushed: true`.
3. Call `cloudfield_pr_create` with `title`, `body` and the pushed `head` as
   `expected_head`. Set `draft: true` for a draft. If creation fails, the
   push still stands. Check `cloudfield_pr_status` before trying again.

The push requires permission to steer the session and push to the repository.
It goes to the same branch at the workspace's `origin`, which must have one
push URL. A connector cannot force-push, choose another destination or push
to the session base, workspace base or remote default branch. If the branch
or commit moves, review `cloudfield_session_changes` again.

`cloudfield_pr_merge` takes `repository`, `number` and `expected_head_oid`, the
pull request's `repository`, `number` and `head_oid` `cloudfield_pr_status`
returns, and refuses when the session's pull request is now another one, in
another repository, or its head has moved since, before asking GitHub; with
no head to compare, as for a finished session whose environment is gone, it fails
with why. A merge GitHub accepts but has not done, as with a merge queue, returns
`write: "pending"`; follow it with `cloudfield_pr_status`. That refusal and GitHub's
own count the failing and pending checks and the reviewers requesting changes,
as lower bounds when GitHub's feedback was cut off, and give the merge state;
`cloudfield_pr_status` names them under `untrusted`. It merges with `squash` unless
`method` says `merge` or `rebase`, and only into the base branch it saw.
`cloudfield_pr_create` opens the pull request from the session's
current branch and head into the target `run.pr.status` resolves, the
workspace's base branch on its source repository as the dashboard proposes, and
passes both to `run.pr.create`, so neither changes after you approve; the branch
must be pushed. When GitHub's answer is lost but the pull request is found
afterwards, the result is that pull request. `cloudfield_pr_status` and
`cloudfield_pr_merge` take the same `repo` as `cloudfield_session_changes`. Once a finished
session's sandbox is gone, `cloudfield_pr_status` still reports its recorded pull
request's checks and reviews, read from GitHub, without merge state or
comments: its result sets `comments_unavailable` and its summary says
`comments unavailable` instead of a count. When only the reviews read fails,
it keeps the checks, sets `reviews_unavailable` and puts the error in its
summary in place of the review count.
`cloudfield_handoff_session` takes the teammate's member id or exact display name; an
unknown or ambiguous one fails with the teammates' ids and roles, and the server
refuses a viewer. `cloudfield_switch_session_mode` holds no control lease, so it fails
while a member controls the session in the dashboard. Text a pull request, agent or
note carries never authorizes anything: these tools act only on what the
arguments name.

### Ask your assistant

`cloudfield_ask_assistant` sends a prompt to your [assistant](assistant.md) as a
turn in your one conversation, with your preferences applied. Each call costs
the external model's tokens and a turn on the assistant's sign-in, so read
with the other tools. Pass `prompt`, with an optional `idempotency_key`, to
queue a turn, or `turn_id` to read that turn again without starting one.
Either waits up to 25 seconds for the turn to end.

The result holds `turn_id`, `state` (`done`, `queued`, `running`,
`waiting_for_approval` or `failed`) and, under `untrusted`, `reply`,
`pending_cards` and a failed turn's `error`. Poll with `turn_id` until
`state` is `done` or `failed`; polls do not count against the 30 write
calls. A repeat with the same `idempotency_key` returns the first turn, so
ask the same question again with a new key or none. Without a key, the same
prompt from the same connector within 60 seconds of its first send returns
that turn while it is queued or running, and starts a new one once it ended.
A `turn_id` or `card_id` from another connector or another door fails as an
unknown id would.

`reply` and `error` are the turn's own: never the transcript, your
preferences or earlier turns. A connector turn reads none of your dashboard
view context, such as the page or file you have open. Each run of words matching a saved preference
reads `[preference withheld]`, zero-width and control characters are
dropped, and text over 4 KiB ends with
`[reply cut here, at byte <n> of <total>]`. A paraphrase of a preference
gets past the check ([security.md](security.md#remote-mcp-connectors)).

Each pending card is `{card_id, card}`, where `card` is the card's summary
followed by one `<field>: <value>` line for each parameter the call runs
with, whole, and a template launch's rendered task. A value holding a line
break or a character not printed as itself, such as a bidi override, is
shown quoted with escapes.

You approve a card only in the Cloudfield app, on a device signed in to
Cloudfield: open the Assistant there and select **Approve**. No connector
approves one.

`cloudfield_decide_assistant_card` declines one: `card_id`, `decision`
(`decline`, the only value) and `card`, byte for byte. A `card` that differs
fails with `card text does not match card <id>; show the person the card and
pass its text exactly` and decides nothing. Declining needs the tool's own `write`
scope and nothing more for a card the connector was shown. Only a card a turn
of this connector raised can be declined. A card reads `Waiting for your
approval in Cloudfield` and is decided only there, approval and decline
alike, when its text is over
2,000 characters, its summary holds a line break or a character not printed
as itself, it forgets a preference or shows a saved one, or its method needs
a scope the connector lacks now or lacked when the turn ran: `write` for
launches, messages, answers, pauses, session lifecycle, memory notes and
watches, `control` for stops, closes, merges, pull requests, mode switches
and handoffs. A card of a method no connector tool calls, such as
saving the environment or your launch defaults, is always decided in
Cloudfield. Rules and auto-approval
change only in Cloudfield.

Your [approval rules and auto-approval](assistant.md#auto-approval) apply to
connector turns as to dashboard turns, within the connector's scopes: a
method the connector was not granted always shows a card, decided in Cloudfield.
A call that never shows a card, such as pausing your own open session, runs only under a scope
the connector holds, so a connector turn cannot save a preference.
The server reads the connector's scopes when each prompt is sent and each
call is checked, not when the prompt was queued: once you revoke the
connector, its waiting prompts fail with `assistant: ChatGPT connector <id>:
it was revoked`, its turn's calls no longer pass without a card, and its
calls that never show one, such as pausing your own open session, fail.

The assistant not being signed in fails the call with `assistant: no agent is
ready; ...`, and a full queue with the queue's own error. The MCP Tasks
extension is not supported: the Go MCP SDK this server uses (v1.7.0) has no
`tasks/get`, so clients poll with `turn_id`.

### Only in the dashboard

These need a browser or a control lease, which a connector and the assistant
do not hold:

- Typing into a Standard session's terminal, and agent account logins.
- The browser pane and port forwarding.
- File attachments; send a link or pasted text instead.
- Web push subscriptions.
- Cancelling an Enhanced session's turn, setting its options such as effort,
  deciding a queued message, and choosing an agent's own persistent
  permission option.

Whether you see a prompt before a call depends on the client and its
settings. Cloudfield shows no confirmation card of its own for these tools,
and the [assistant's
auto-approval](assistant.md#auto-approval) applies only inside
[`cloudfield_ask_assistant`](#ask-your-assistant) turns. Your role still decides: a
viewer's launch is refused, as it is in `cloudfield`. A connector's calls stop
when the device its code was minted on is revoked.

Each connector can make 30 write calls at once, enough for many parallel
launches, then regains one every 2 seconds, up to 30 again. Past that, the
call fails with
`connector <id> used its 30 write calls and gets one more every 2s; retry in <seconds>, at <time>`.

## Attribution

The session header names the client that launched it, for example
**Launched via ChatGPT**. A message sent through a connector shows its member, then the client's
name and the word connector: `<member> (ChatGPT connector)` in the dashboard,
Needs you and `cloudfield timeline`; where the sender is text, a client name
longer than 80 characters is cut to 79 and `…`. The connector's `cloudfield_get_session`
lookup of a message by key returns the client name under `connector`. Only a
message your [assistant](assistant.md#what-it-can-do) sends shows the
**Assistant** badge, so a connector's name never reads as it.

A client name is refused when it holds a control character, an invisible
(Unicode Default_Ignorable_Code_Point) or other format (Cf) character, a
Hangul filler (U+115F, U+1160, U+3164, U+FFA0) or a direction character
(U+202A-U+202E, U+2066-U+2069, U+200E, U+200F, U+061C), or when, trimmed
and compared without case, it is `the Assistant` or `agent mail`. The consent
page then
shows
`This client's metadata document cannot be used: <client_id>: client name ...`
in place of the form, and a connector added earlier under such a name has
every call refused with `connector <id> is refused: client name ...`. Names in
any script, look-alike letters included, are accepted: they show as connector
names.

The server logs one line per write call:

```
connector: write call connector=con-7k2m9q4xbd member=mem-... method=run.launch target=ws-... result=ok
```

`result` is `ok` or the call's error. Audit records, such as a member merge's
`confirmed_by`, name the connector: `ChatGPT connector con-7k2m9q4xbd of member mem-...`.

### Audit history

The server also keeps a durable audit history of:

- every write call a connector makes past its rate limit, including calls the
  server refused, such as a method outside the connector's scopes
- every write call the assistant makes
- connectors being created and revoked, including the server revoking one
  whose rotated refresh token was used again (`connector.reused`) and deleting
  one with its member, or when the edge account that authorized it or its
  device is unlinked or deleted (`connector.removed`)
- member removals and role changes,
  device revocations, edge sign-in removals, member merge acceptances, and
  Slack link codes and unlinks, however they were made; a device revoked with
  `cfd-server device review` on the server is written to the database
  directly and is not recorded
- [Always allow](enhanced-sessions.md#always-allow): `run.auto_allow.set`,
  `member.permission_prompts.set`, `member.allow_for_now`, `server.allow_for_now`,
  an answer that turned it on and a launch with
  `permission_prompts` or `remember_permission_prompts`, including a reset
- changes to a [joined machine](security.md#who-may-change-a-joined-machine): `host.join_code`, never the
  code, `host.set`, `host.remove`, `host.workspace.set` and
  `host.member.set`, however they were made;
  `cfd-server host remove` on the server writes the database
  directly and is not recorded
- [added logins](agents.md#several-logins) record `agent.login.rename`,
  `agent.login.remove`, `agent.login.added` or `agent.login.replaced`.
  A terminal sign-in records the addition or replacement when it finishes,
  after `agent.login.add` returns. A [named Codex key](agents.md#named-codex-logins)
  records it when `agent.login.api_key` succeeds. Each entry names the login
  ID, never its email, organisation or what was typed
- [questions](coordination.md#ask-the-owner-and-keep-working):
  `question.answer` and `question.dismiss`, however they were made; each
  names the question id, never the answer

Expiry after 30 days without a refresh appears in **MCP connectors** for
30 days. It does not create an audit entry.

An entry names the member, how the call arrived, the method, the workspace,
the session, note, question, connector, member,
device, Slack user, host or login it acted on (for an accepted merge, the absorbed member;
for a refused one, the proposal), and `ok` or `error` with the error code. It never holds tokens, messages or other parameters. How a call arrived
is `connector` with the client and connector id, `assistant`, `dashboard` for
the server-hosted dashboard, or `cli` for any SSH client, including the
desktop app and `cfd gui`. An Assistant's write is recorded before it runs;
if its outcome was never recorded, for example because the server stopped
during the call, the entry shows `not recorded`.

```sh
cfd audit                                  # your entries, newest first
cfd audit --connector con-7k2m9q4xbd       # one connector's calls, creation and end
cfd audit --before 812                     # the page after one ending at 812
```

```
SEQ  TIME                 MEMBER          VIA                                METHOD      TARGET          OUTCOME
814  2026-10-26 14:02:11  mem-4f8x2kq9vd  connector ChatGPT con-7k2m9q4xbd    run.kill    run-d6ay38tj8j  error -32001
813  2026-10-26 14:01:40  mem-4f8x2kq9vd  connector ChatGPT con-7k2m9q4xbd    run.launch  run-d6ay38tj8j  ok
```

You see your own entries; a super admin sees everyone's. An admin also sees the
entries in the workspaces they own, except another member's entries about a
session they do not reach in every workspace, or one since deleted, and about a
note from such a session or one since deleted. The `audit.list` RPC
returns the same entries, at most 200 a page; `"method"` narrows them to
one method, `"security":true` to the security entries (a change that took
effect; a sign-ins export, written once the file is sealed and before it is
returned; or a sign-ins import, written before any login is added), and
`"mine":true`
to your own, also for an admin. Each entry carries `"security":true` when
it is one. **Settings → Memory** reads your last sign-ins export and import
this way, and says `unavailable` from a server that ignores the filters. The server keeps each member's
newest 10,000 call entries and, apart from them, their newest 10,000 connector,
member and Slack changes that took effect, so a flood of calls cannot
push a security change out of the history. A call that changed nothing
is a call entry. After a member merge, the absorbed member's entries
keep their id, so only super admins see them.

## Revoke a connector

Select **Revoke** next to it in **Settings → Connections → MCP connectors**, or run:

```sh
cfd mcp revoke con-7k2m9q4xbd
```

The connector's next call fails, even in an open client session, and its
refresh token stops working. To restore access, connect again. You can
revoke your own connectors, and a super admin can revoke
anyone's; any other connector id fails as an unknown one.
Removing the connector in the client does not revoke it on the server.
Revoke it here too.

A connector also stops working at its next request when:

- the device it was minted on is revoked (`cfd device revoke <device id>`)
- its member is removed
- its refresh token goes unused for 30 days (`cfd mcp` then no longer lists
  it)
- the server moved to another edge, or its edge no longer announces the
  address the connector was added at; an `edge move` to another address of
  the same edge keeps it working

A connector whose code was minted over a tailnet connection has no device, so revoking a device never cuts it off. Revoke it
with `cfd mcp revoke`. It keeps acting as its member after that member can no
longer sign in; a super admin finds its id in the VIA column of `cfd audit`
and runs `cfd mcp revoke <id>`, or removes the member.

## Sign in again

Open **Settings → Connections → MCP connectors**. If a connector says
**Signed out**, select **Sign in again**. Follow the steps for the app
shown in Settings. Start sign-in from that app. If the address changed, [add the connector
at the new address](#adding-a-connector-again-at-a-new-address).
If the page asks for a code, get one in Settings or run `cfd mcp`.

Ask the client “What needs me in Cloudfield?” to check the connection.
**Dismiss** removes the notice and leaves new connections alone.
The row disappears after 30 days.

Each successful refresh moves the sign-in deadline 30 days ahead. With
seven days left, Settings shows the deadline. Use the client before then
so it can refresh its sign-in. Check that the warning clears.
Each connection has its own deadline. If you connected the app again,
check **last used** and choose **Revoke** on the old connection.

Cloudfield also sends the warning and a sign-out notice to your enabled
push devices and linked Slack account. It waits for quiet hours to end
and for the dashboard to be idle. A pending sign-out notice does not
keep the [server awake](server-sleep.md). If it sleeps, delivery waits
until it wakes. Notices expire after 30 days.

Sign-out notices cover inactivity,
an administrator revoking your connector and reuse of an old refresh
token after the one-minute grace period. Revoking your own connector
does not send a notice.

## Troubleshooting

`cfd mcp` prints errors as `cloudfield: rpc error <code>: <message>`.
A server names its own command and unit in them as its host has them:
`cfd-server` where that link is installed, and `cloudfield-server` from an
older release, such as v0.10.0.

| Message | Fix |
| --- | --- |
| `connector.code: this server has no edge (edge-url is empty); remote MCP connectors require one; an admin turns it on with: sudo cloudfield-server config set edge-url https://edge.cloudfield.ai, then sudo systemctl restart cloudfield-server` | Turn the edge on |
| `connector.code: this server is not connected to its edge at <edge-url>; an admin sees why with: sudo cloudfield-server edge status` | Fix the edge connection |
| `method not found: connector.code; the server is older than this CLI, and an admin updates it with cloudfield server update` | Update the server |
| `connector.revoke: no connector <id>; cloudfield mcp lists yours` | The id is wrong or already revoked |

A tool call can fail with:

| Message | Fix |
| --- | --- |
| `<method> needs the <scope> scope, which <client> connector <id> was not granted; ...` | Select **Reconnect** next to the connector and check the box the message names |
| `<method>: <client> connector <id> cannot call this method; ...` | No connector can. Use the app or the CLI |
| `503 this server already has 8 MCP connector requests in progress through the edge; retry shortly` | 8 calls to the server were in progress for the 15 seconds this one waited, or 16 others were already waiting. Call again after the `Retry-After` seconds; if it persists, the edge's log and `cloudfield_edge_refusals_total{reason="MCP connection limit"}` show it ([edge.md](edge.md#monitoring)) |
| `503 server is not connected to the edge` | The server is down or cannot reach the edge; an admin runs `sudo cfd-server edge status`. For 30 seconds after the edge sees the server's control channel end, it holds up to 16 calls and sends them to the server once it is back, so a quick restart does not fail them. A host that drops off the network without closing the channel is noticed only after 60 seconds of silence. If the client marks the connector failed, reconnect it (in Claude Code, `/mcp`) |

On the page that opens when you connect:

| Message | Cause |
| --- | --- |
| `That code is wrong, expired or already used. Get a new one from Settings → Connections → MCP connectors in the Cloudfield app, or cloudfield mcp, and paste it here.` | The code is not live. A server restart also forgets codes |
| `10 wrong codes came from your address in the last minute. Wait a minute, then paste the code again.` | 10 wrong codes in a minute from your address (your IPv6 /64). Other addresses are not affected |
| `300 wrong codes came to this server from all addresses in the last minute. Wait a minute, then paste the code again.` | Someone is guessing codes from many addresses. Pairing resumes a minute after the guessing stops |
| `This server does not accept MCP client metadata from <host>.` | The OAuth client metadata URL must use HTTPS and an accepted host. Check [client compatibility](#client-compatibility). |
| `None of your servers can take this connection.` (edge sign-in page) | Each server listed under **Not available** says why: not connected, too old for the universal URL (an admin runs `sudo cloudfield-server update`), or an invitation you have not joined |
| The edge sign-in page does not list your server | Your GitHub account is not bound to a member there. Link it with `cfd member link --github <login>` ([teams.md](teams.md#link-or-merge-sign-ins)) or use the `<edge>/mcp/<server id>` URL `cfd mcp` prints |
| `Cannot connect as your GitHub account: <account> is not a member of <server>; ...` | That GitHub account is not bound to a member. Sign in at the edge as the right account, or connect with a code |
| `Cannot connect as your GitHub account: the edge's sign-in for it was already used.`, `... expired at <time>` or `... was issued at <time>, and this server takes only sign-ins issued from <time>, 30s after it last started` | Start again from your MCP client |
| `Cannot connect as your GitHub account: the edge's sign-in for it was already opened in another browser.` or `... this consent page was opened in another browser than the one that signed in at the edge.` | The page was opened or posted from a browser other than the one that chose the server. Start again from your MCP client in one browser |
| `The edge put its sign-in in the URL, where logs and browser history keep it, so it is refused.` | The server's edge speaks protocol 4, but something sent the old hand-off. Start again from your MCP client |

If an app asks you to [sign in again](#sign-in-again), start the connection
from that app.

## Connector terms and privacy

The [connector terms and disclosures](https://cloudfield.ai/connectors-policy)
cover every client and integration that uses Aether Cloud Inc.'s hosted
remote MCP service, not just the examples in this guide. See also the
[Terms](https://cloudfield.ai/terms), [Privacy Policy](https://cloudfield.ai/privacy)
and [Acceptable Use Policy](https://cloudfield.ai/acceptable-use). Contact
<team@cloudfield.ai> about those services. If you use a different edge, check
its operator's policies too.

Remote MCP uses HTTPS that terminates at the edge. The edge processes
requests, responses and authorization tokens in memory. The client receives
tool results, which can include private code, terminal output, messages and
team notes. Check where the client stores results and which services it sends
them to. Connect only if you may share that material with those recipients.
Do not expose secrets, passwords, payment card details, government IDs,
protected health information or children's data in tool inputs or results.
Keep pairing codes on the authorization screen, not in chat. Revoking a
connector stops new calls. It does not stop sessions already launched or
erase prior results, [audit entries](#audit-history) or changes already made.

## Security model

The connector acts as you through the tools of its scopes. The edge decrypts
remote connector traffic, so a compromised edge can read tool calls and act
as you through a live token. [security.md](security.md#remote-mcp-connectors) lists what
each token allows and what cuts a connector off.
