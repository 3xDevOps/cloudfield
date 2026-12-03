# Sign in an agent from inside the app: design

Lead: run-e69kgkqe0c. Evidence: /tmp/login-work/gap.md (code map, file:line), /tmp/login-work/prior-art.md.

## What exists (since #1143) and stays

- `agent.login.add` reserves a login id; `/ws/terminal?agent_login=<id>` runs `claude auth login` in a
  container of its own (BeginLoginSignIn / StartLoginSignIn); `agent.login.result` waits for the outcome.
- `SignInTerminal` (web/src/components/assistant/sign-in.tsx): live xterm, reattach after a drop, link
  allow-list (vendor hosts only), "open link" button, paste field.
- The result panel with kind, plan, email, organisation, place in the order, Automatic and Use for shares.

## What is wrong or missing

1. The flow is a page-replacing panel reachable only from the Claude Code row; nothing else can open it.
2. Default login: **Log in** only shows instructions and a wrong command table; the CLI types the server's
   `login_command` into the member's environment terminal, the app does not.
3. A signed-out added login is invisible (no problem field on the login) and can only be removed and re-added
   by hand, which loses its id, place and switches, and is refused while a session holds it.
4. A running sign-in is known to the page from memory or by matching the server's English refusal text.
5. Cancel is Ctrl-C typed into the terminal; nothing proves the agent exits on it.
6. Nothing on the server stops the assistant; no test per table; no audit entry; no leak test.

## Decisions

### Server (no new sign-in mechanism; all in the existing sign-in path)

S1. `agent.login.list` also returns `sign_in`: the caller's running sign-in (`login_id`, `name`, `replaces`,
    `ends_at`) or nothing. Replaces the in-memory copy and the refusal-text regex; a reload or another
    device (the phone) can return to it.
S2. `AgentLogin.problem`: the signed-out reason of an added login, the same text a launch refusal uses
    (`addedLoginProblem`).
S3. `agent.login.cancel {agent, login_id}`: the server ends the sign-in: container, transcript, login
    directory and reservation removed. The dialog's Cancel calls it; Ctrl-C keeps working.
S4. `agent.login.add` takes optional `replace: <added login id>`: the same sign-in in a fresh directory; on
    success the server swaps it in under the same id, name, place and switches; on failure or cancel the old
    login is untouched. The duplicate-account check skips the login being replaced. This is "Sign in again"
    for an added login. (The literal remove-and-add cannot run while a session holds the login.)
S5. Default login: unchanged mechanism. The app does what the CLI does: opens the member's environment
    terminal and types the server's `login_command`. Open question for the security read: that terminal's
    transcript is kept, so whatever the agent echoes is kept, as it is for the CLI today.
S6. In person only, enforced on the server for all `agent.login.add|result|cancel` and the sign-in terminal:
    connector scope table, session coordination table, assistant (`memberOnly`). One test per table.
S7. Audit: `agent.login.added`, `.replaced`, `.renamed`, `.removed` with member, agent, login id, name and
    kind. Never email, organisation, output or input.
S8. Leak test: a sign-in driven with a sentinel string pasted into its terminal, then the server log, every
    error returned, the store, the audit and the data directory are searched for it after it ends and after
    it is cancelled.

### App

A1. One dialog, `SignInDialog`, a store dialog any surface opens with `{agent, mode: first | add | again,
    login?}`. Full-height sheet at phone width. Steps: Name (add only) -> Sign in -> Done.
A2. Name: the server's rule checked as typed (1 to 32 lowercase letters, digits and `-`, starts with a letter
    or digit, not `default`, not `lgn-…`, not a name you have), shown under the field before it is broken.
A3. Sign in: the real terminal, always visible. Above it two controls that do not read the agent's words:
    **Open sign-in page** (+ copy link), fed by the terminal's own link detection, vendor hosts only; and
    **Paste code**, a field that types into the terminal. The word-matched "one-time code" reader goes: the
    code stays readable and selectable in the terminal.
A4. Done: what was added (kind, plan, account, organisation, place), the two switches live, **Done**.
A5. Leaving: closing the dialog or losing the connection leaves the sign-in running; every entry point then
    shows "Sign-in for <name> is still running" with **Return** and **Cancel sign-in** (from S1). Cancel
    asks the server (S3) and leaves nothing.
A6. Entry points:
    - Agents: **Sign in** (primary) on an installed agent with no login; **Sign in again** beside the
      verbatim error on a signed-out agent or login, never in the overflow; **Add login** under Claude
      Code's logins.
    - Launch dialog: the Login field shows for Claude Code on your own account even with one login; its last
      entry is **Add a login…**, which opens the dialog and returns with the new login picked.
    - Signed-out alert, launch refusal, session failure: **Sign in again** opens the dialog in place.
A7. Every agent whose `agent.list` row carries a `login_command` gets Sign in for its default login; added
    logins stay Claude Code only.

### Taken from prior art

Orca: link box with Open and Copy above the terminal, vendor-host allow-list, "Sign in again" on the row that
needs it, account identity (plan, email, organisation) on the row. T3 Code: the flow is server state a client
subscribes to. Avoided: flows bound to one device (T3 Code, Orca), success detected by matching the agent's
words (Zed), "run this command in a terminal" for Claude (T3 Code, opencode, Vibe Kanban), copy-link hidden
in an overflow menu (Orca).

## Rules adopted from the security read of the design (/tmp/login-work/security-design.md), binding

- S4 replace: look `replace` up through `addedLogin` (caller's own only). The sign-in keeps its OWN new login
  id; the replaced id is read only at the swap, so a cancel or failure cannot delete the live login. The swap
  renames each file into the existing login directory (never swaps the directory, never writes into the
  existing files). Required: same kind and same account (`SameAccount` when email and organisation are
  recorded), else refused with words that say to add it as a new login. A login with no recorded email or
  organisation: same-kind replace accepted, and Use for shares turned off through the path `share off` uses.
  The swap writes no row field. One lock orders the swap with remove and with mount-building.
- S3 cancel: reuse the end-of-sign-in path for one id; it waits for the end and returns what could not be
  removed; never claims "nothing left" unproven.
- S5 default login: a fresh terminal tab running `<login_command>; exit` as the CLI's `deviceLogin` does, so a
  paste after the agent exits never reaches a shell or `~/.bash_history`. The paste field shows only for
  flows that ask for a pasted OAuth code, never for keys. The kept transcript (output only) is accepted as for
  the CLI.
- S6: the assistant's in-process client can open terminal STREAMS, and the member-only marker is set only on
  method calls: gate streams too, with its own wording. Dispatch has two callers (control.go, local.go).
  Tests per table also cover `agent.login.list` and `add` with `replace`.
- S7 audit: target is the login id (`login_id` added to the ids the audit reads); the added/replaced outcome
  is recorded when it happens, after the call returned. Never email, organisation, input or output.
- S8 leak test sinks: transcript files and in-memory snapshot, the login directory and its temporary one, the
  member's home, the store and its WAL, audit rows, the server log at debug level, the `cloudfield gui` log,
  every RPC error and terminal refusal text; in the e2e spec, localStorage, sessionStorage and IndexedDB.
- A3: the pasted code stays in component state, cleared after sending; never in a store.

## Liaison's decisions on acceptance (2026-12-03), binding

- Design and mocks accepted; five pull requests in this order. A change to the look by the owner lands in 3-4.
- S4: yes. The different-account refusal names both accounts as the row shows them.
- Codex code reader: remove the word matching. A copy control stays only if the code can be found by its
  shape next to the device link in output captured from a real not-signed-in Codex run, that capture being the
  test's fixture; no such capture exists (no real account may be used), so remove it unless the owner supplies
  one. A person on the phone must be able to select and copy from the terminal: shown at phone width in the
  end-to-end spec.
- Signed-out alert opens the dialog in place; the band stays hidden on Agents.
- Default login's row: gets the same Sign in / Sign in again control; its line says what the login is, not
  which command makes it.
- The countdown comes from the server's `ends_at` and says what happens at zero (the sign-in is stopped and
  nothing is added).
- Nothing a person pastes (the code, the link's query) reaches a log, a transcript, an audit entry or the
  assistant; the leak test covers the Paste code field as well as the terminal. "Open sign-in page" opens
  vendor hosts only from the allow-list in code, never a link the terminal merely printed.
- Use for shares default: build on today's (subscription on, Console off). The Done step shows the switch as
  the server set it and names the teammates it serves, and must read well with either default: the liaison is
  asking the owner whether every new login should start unshared (then a small server change in pull request
  2 plus docs/agents.md and teams.md). Never an app-only variant.

- Use for shares, settled (2026-12-03, later note): exactly as docs/agents.md: subscription on, Console off.
  The Done step shows which it did, and for a Console login why (billed per use).
- Console paths to prove with the stand-in agent, at desktop and phone width (owed in pull requests 3 and 5,
  and on the owner's try list: he will try a real Console sign-in and his spare subscription):
  (a) a Console sign-in that creates no API key ends on Done as kind console, billed per use, Use for shares
  off; (b) a sign-in that saved a Console API key ends on a result step showing the server's real refusal
  text in the dialog (not only in the terminal) and saying nothing was added; (c) a sign-in that saved
  nothing does the same with its own text.

## The owner's decision on the share default (2026-12-03, replaces every earlier line on it), binding

His words: "give them the option as they add it. leave share selected by default and if they unselect then in
future adds leave as unselected."

- S9. `agent.login.add` takes optional `shared` (bool). The server keeps it with the reserved sign-in and
  creates the login with it: no interval in which the login is shared against the choice. A Console login is
  still added unshared whatever was chosen (today's per-use rule); the Done step says why, switch right there.
- S10. The remembered choice lives with the member on the server (phone and desktop agree): an `add` that
  carries `shared` saves it; `agent.login.list` returns it (`share_new`, default true). A Console outcome does
  not change it. Stored data: covered by the security pass.
- CLI `--as` sends no `shared` and keeps today's behaviour and last line, unless following the remembered
  choice is a few lines; then do it and document it.
- A8. Name step: a **Use for shares** control beside the name, preset from `share_new`, with one line saying
  whom it serves (the teammates `account.list` names). When the account is shared with nobody: shown disabled
  with the reason ("Your account is not shared with anyone") rather than hidden, so the person learns the
  switch exists; its value is still sent and remembered. The Done step still shows both switches live.
- docs/agents.md and teams.md change with it.

## Pull requests, in merge order (revised: 2 is new)

1. server: S1, S2, S3, S6, S7, S8.
2. server: S9, S10 (share choice at add, remembered).
3. server: S4 (replace in place).
4. dashboard: SignInDialog on Agents (A1-A5, A7, A8, Agents part of A6) + e2e spec.
5. dashboard: launch dialog entry and Sign in again entries (rest of A6) + e2e.
6. docs + verify-cloudfield feature file and stand-in agent.

## Superseded numbering (kept for reference)

1. server: S1, S2, S3, S6, S7, S8.
2. server: S4 (replace in place).
3. dashboard: SignInDialog on Agents (A1-A5, A7, Agents part of A6) + e2e spec.
4. dashboard: launch dialog entry and Sign in again entries (rest of A6) + e2e.
5. docs (agents.md leads with the app) + verify-cloudfield feature file and stand-in agent.

## Peers
- Export (run-e9wa8we28x, handing to an Opus lead; issue 'Export: status and handoff'): sign-ins export not started; relies on the login files' on-disk format staying as it is (tell them if it changes). Overlap: internal/sshd/audit.go, where #1535 and #1569 add a few lines near the member.export case. Their next lead names functions before touching agent_logins files.
- Dashboard bug batch (run-92s1rqd9y4): #1487 closed as not planned. The signed-out alert sits in the page flow (app-shell.tsx, after StaleBanner), so mounting or dismissing it resizes an open terminal (187x51 -> 187x49). Pull request 4 changes that alert: its layout is ours; do not make the resize worse, and the sign-in dialog's terminal must not be resized by the band.

## Mocks
Branch assets/in-app-sign-in-design. Frames 01-06 at commit 8fb244dd1da5c677e7197717a96936a2ddaff25e; Name step with the share control (07 on, 08 off, 09 shared with nobody, disabled) at 0240180f6f210c26b0905ae89e70b48ade623d8d. Harness: /tmp/login-work/mocks (throwaway). SwitchRow needs a real disabled/reason prop for 09.
- QUEUE HOLD (liaison, 2026-12-03 ~20:25Z): merge queue blocked by the smoke image build (OpenCode 2.x, images/smoke/Dockerfile); run-etrggysevg fixes it. Queue or re-queue nothing until the liaison says; do not open a fix. Pull request CI unaffected.
