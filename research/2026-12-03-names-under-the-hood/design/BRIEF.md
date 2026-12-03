# Brief for the migration designers

This is the brief each designer worked from. It is kept as evidence of what
they were asked.

## What the owner decided

Cloudfield was named Aether until November 2026.
`docs/plans/2026-11-15-cloudfield-rename.md` renamed what a person reads or
types and left names "only programs read" as `aether` (its sections "What
stays aether" and "Decisions (2026-11-16)"). On 2026-12-03 the owner read
"the name stays aether" on a pull request and said: "it's a full name change.
Aether is no longer used anywhere. We are now Cloudfield." Shown three
options he chose B: also rename the old names a person still bumps into while
operating or using Cloudfield, each with a migration that keeps the old name
working, and leave alone the ones nobody ever sees, where a rename only adds
risk.

The plan turns B into something he can approve name by name. Nothing is
built now.

## Classes

- **a**: a person meets it: types it, or sees it in a terminal, a file
  manager, a process list, a settings page, a URL, an error, a tool list,
  the release page. "A person" includes an operator on the server host, a
  member on a laptop or phone, and someone reading over an agent's shoulder
  in a session. An agent typing a name that is shown in the transcript
  counts.
- **b**: only programs read it and no person sees it in normal operation or
  use. Give the one thing a person would have to do to ever see it (open
  browser developer tools, run `strings` on a binary, capture packets...).
- **c**: it cannot change without becoming a different thing: an app
  store's application id, a published listing's identity, a URL scheme
  other apps registered, a signing context that old signatures were made
  under.

One name can have two facets (the file name of a release asset is seen on
the release page, and is fetched by compiled-in name by old updaters). Class
it by whether a person meets it; the readers decide the migration and risk.

## What you owe for every record in your files

Account for EVERY record in the inventory files you own (area file, its
`.gaps.json`, and what `coverage.json`, `installed-system.json` and
`release-history.json` say about the same names). Nothing may be dropped
silently: a record ends as class a with a migration, or class b/c with its
one line, or "leftover text" (prose or a printed command that still says
aether: list file:line; it is fixed by the ordinary copy sweep, costs no
migration, and you only count the lines).

The collectors were Sonnet and made mistakes (their second pass lists some).
Before you rely on a claim, open the code and check it. Verify every
file:line you write. Never make anything up: a path, name, reader or
behaviour comes from the code, a run, or a source you name; otherwise write
"not known" and say how it would be found out.

### For every class (a) name: the migration

Written as numbered steps a builder could follow, covering all of:

1. How old and new are both accepted; which one is written; when the old
   one stops being written; when (if ever) it stops being read.
2. What an update does on a server with live sessions and other people
   working on it (what is restarted, what keeps running under the old name,
   what a session started before the update sees).
3. What a downgrade to the release before does (see release facts below),
   and what the update trial's automatic rollback does.
4. What a half-finished migration looks like (power loss or failure between
   steps) and how it is finished or undone.
5. What a person must do by hand, if anything, with the exact command.
6. What breaks for a setup that hard-coded the old name (shell aliases,
   systemd drop-ins and overrides, backup scripts, monitoring, a registered
   connector), and whether the alias covers it.
7. How it is tested: an upgrade test from the current release's real data
   directory, and the restart acceptance suite. Find the existing suites and
   name them (look for `AETHER_UPGRADE_FROM`, `AETHER_RESTART_FULL`,
   `make test-edge-upgrade`, `scripts/update-smoke*`, `internal/serverupdate`
   tests, `docs/testing.md`) and say what must be added.
8. Cost in pull requests (a number, with one line per pull request) and
   risk, plainly: **low** (an alias), **medium** (a move with a fallback),
   **high** (data moves, or other people's installed software must follow).
9. Which names must move together with it.
10. Which release step it belongs to: can ship first and alone; needs
    "accept both" in one release and "switch" in a later one; must wait for
    a stable release; must wait for the hosted edge.
11. One release-note line.

Where a rename is possible but the honest advice is "alias it and stop
there" or "not worth it", say that and why. The owner asked for no old name
a person meets, so advice to leave a class (a) name needs a real reason
(what concretely breaks, for whom, with no fix reachable), not caution.
State the alternative you rejected and its cost, so he can overrule you.

Mark each point where the choice is the owner's (not an engineering call)
as an **owner decision**, with the options and your pick.

### For every class (b) and (c) name

One line on why it stays, and what a person would have to do to ever see it,
so the owner can check the claim "nobody sees this".

## Release facts (from `inventory/release-history.json`; verify what you rely on)

- Stable is `v0.10.0` (2026-11-29, database schema 120). Previous stable
  `v0.9.0` (schema 114). First stable `v0.8.7`. Newest prerelease
  `v0.11.0-nightly.5`. Channels: nightly, beta, stable
  (`docs/plans/2026-11-15-release-channels.md`).
- By default an updater jumps to the newest release of its channel;
  `--version <tag>` can force a step. There is no minimum-version floor in
  `internal/selfupdate` or `internal/serverupdate`. The only downgrade
  barrier is the database schema (`internal/serverupdate/preflight.go`).
- The server's update trial starts the new binary and, if it fails its
  checks, restores `aether.db.pre-update` and the previous binaries; the OLD
  binary then runs `systemctl restart aether-server`
  (`internal/serverupdate/trial.go`, `host.go`).
- The updater writes companion binaries at `filepath.Join(dir, name)` by
  compiled-in name and does not resolve symlinks for them; that is why the
  real files are `aether` and `aether-server` and the `cloudfield` names are
  links today.
- Already on main: `internal/envname` reads `CLOUDFIELD_X` before
  `AETHER_X`; `cloudfield`, `cloudfield-server`, `cloudfield-internal` links;
  `cloudfield-server.service` link; `cloudfield/run-` branch prefix; the
  desktop app's `RetireLegacyDesktop` (a finished migration to copy from);
  `cloudfield://` is registered by the apps.
- A session can live for days. Its container or micro VM, its environment
  variables, its mounts and the files in the member's home were made by the
  server version that launched it and survive server updates. A member home
  is shared by containers made by different server versions.
- Go module path is already `github.com/3xDevOps/cloudfield`.

## Output

Write two files under `research/2026-12-03-names-under-the-hood/design/`:

- `<group>.md`: the detail, one `##` section per name or family that moves
  together, in the order above. Plain words, no fluff, real commands.
- `<group>.json`: an array, one row per name or family, for the first-page
  table:
  `{"name", "members": [...], "class": "a|b|c|leftover-text",
  "where_met": "one line", "advice": "rename|alias and stop|leave|fix copy",
  "advice_reason": "one line", "risk": "low|medium|high|none",
  "cost_prs": <number>, "moves_with": [...], "release_step": "1|2|3|later|never",
  "release_step_reason": "...", "release_note": "one line",
  "owner_decision": "empty or the question with options and your pick",
  "stays_reason": "for b/c: one line", "how_to_see_it": "for b/c: one line",
  "source_records": ["inventory file: record name", ...]}`
  where release_step 1 = can ship first and alone, 2 = needs step 1 released
  first (accept both, then switch), 3 = needs step 2 in a stable release
  first, later = waits for something outside (say what).
  Validate with `python3 -I -m json.tool`.

Return at most 12 lines: the two paths, counts by class, the names you
advise NOT renaming although class a (with the reason in six words each),
the owner decisions, and anything not known.

## Rules (the owner's liaison's words; they hold for you; pass them on word for word if you start anything)

- Never touch the live server this session runs on (no restart, deploy, systemd, data directory, other people's sessions or homes).
- No tags, releases, promotions, workflow dispatches or deployment approvals. No repository settings, rulesets, environments, runner groups or CI secrets. No Cloudflare or DNS change.
- Do not handle credentials: no agent login, token, signing key or secret is copied, printed, moved, or put in a repository, a pull request, a log, a report or a message.
- Commit with the identity already configured. No AI tool as author or co-author, no "Generated with" line. The pull request description says "This PR was made with the help of Claude Code." Follow CLAUDE.md and CONTRIBUTING.md.
- Never make anything up. A path, name, reader or behaviour comes from the code, a run, or a source you name; otherwise say you do not know.
- Shell: put multi-step work in script files and run the file; no chained `rm`. A permission prompt stalls you until I look.
- I am the owner's liaison. Report when the draft is up and at once when blocked.

Also for this job:

- Design only. Edit no file outside
  `research/2026-12-03-names-under-the-hood/design/` (scratch under
  `/tmp/nuh/<group>/`). No commit, push, pull request, issue or message to
  another session. You do not report with `aether_report`; your final
  message returns to the coordinator.
- The repository is public. No team memory, no person's name, real host,
  IP address, id or variable value in your files.
- Shell: one short command per call. Anything with several steps, a loop, a
  heredoc, `kill`, `rm` or a key generation goes into a script file under
  `/tmp/nuh/<group>/` written with the Write tool, then run the file. A
  chained command stalls on a permission prompt a person must answer.
  Never `pkill -f`.
- Other agents share this checkout: no `git checkout/switch/stash/reset` in
  `/workspace`. Read older code with `git show <tag>:<path>` (tags are
  fetched).
- You may run small experiments in `/tmp` (for example `git remote rename`
  in a scratch repository). Do not start a server or Docker.
