# E1: the stores an export could draw from

Research for the "export my memories and my environment" design, 2026-12-03. Every claim cites `file:line` in this repository at commit `6f177c29b`. Paths are relative to the repository root. "Not verified" marks what the code did not settle. No live database or data directory was read. The one measurement is of the session owner's own home, counts and sizes only (`/tmp/export-brief/scripts/E1/measure.py`).

## 0. Where the liaison's reading is wrong or another reading is more natural

1. **"Memories related to your account" reads most literally as assistant preferences.** Two things are called Memory. The navigation entry `Memory` is team memory, keywords "Team memory notes brief pins" (`web/src/lib/surfaces.ts:43`, title at `web/src/routes/memory/index.tsx:275`). **Settings → Memory** is in group `You`, purpose "Private preferences the assistant uses." (`web/src/routes/settings/registry.ts:34`), under a section scoped "Your account" (`web/src/routes/settings/memory.tsx:187`). Team memory is per workspace and never private (`docs/memory.md:92-95`, `docs/privacy.md:522-523`).
2. **A "member note" (`--me`) is not private and not a separate store.** It is a row of the shared `memory` table with `scope = 'member'` (`internal/store/migrate.go:1852`); scope only selects whose briefs carry a pin (`internal/store/memory.go:30-37`).
3. **Nothing lists "the notes I wrote" today.** `MemoryQuery` has no author field (`internal/store/memory.go:407-418`), `memory.search` takes none (`internal/protocol/memory.go:123-133`) and returns at most 100 notes with no cursor (`internal/protocol/memory.go:46`, `internal/memory/memory.go:373-376`). The export needs a new store read.
4. **Cloudfield classes Claude Code's per-project memory as runtime, not configuration.** `projects/` is in the `claude` ignores (`internal/profile/scan.go:20-24`), so `~/.claude/projects/<slug>/memory/*.md` is left out of `config push`, `ls` and `cat`. The docs promise that team memory and the assistant never read or import an agent's own memory (`docs/memory.md:132-134`, `docs/assistant.md:663-664`). Exporting it is a new decision.
5. **`cloudfield config` is a deny list, not an allow list** (`cmd/aether/config.go:199-202`, `internal/memberhome/config.go:305-314`). On one measured home it keeps 849 files / 8.3 MiB under `~/.claude`, 7.5 MiB of it `plugins/`; hand-written configuration is 11 files / 26 KiB (section 4).
6. **A saved environment has no digest, size, base or save time recorded**, only a local tag, and is never pushed (section 6). "Reference by digest" has nothing to point at on another server.
7. **The documented whole-server move does not carry Docker-saved environments.** The backup list names saved environments only for `session-runtime vm` (`docs/install.md:1365-1374`); Docker ones "live only in the server's Docker", and a missing one fails every session of that member until `cloudfield env reset` (`docs/environments.md:216-225`). The move keeps every memory in this report and loses the environment.
8. **The workspace setup script, variables and egress list are per workspace and admin-owned** (`docs/environments.md:613-622`, `internal/sshd/environment.go:20-21`): a workspace export's, not a member's.

## 1. Team memory

**Where and what.** Table `memory` in `<data-dir>/aether.db` (`internal/store/migrate.go:1847-1869`), with FTS5 index `memory_fts` (`:1877-1888`). Columns: `id`, `workspace_id` (cascade on workspace delete), `kind`, `scope`, `source`, `source_ref`, `title`, `body`, `files`, `author_member_id` (no foreign key), `run_id`, `harness`, `commit_sha`, `hash`, `superseded_by`, `invalid_at`, `pinned_by`, `pinned_at`, `created_at`, `updated_at`.

**Limits.** Body 1024 bytes, 20 cited files of 512 bytes each, title 120 bytes (`internal/protocol/memory.go:39-51`, `internal/store/memory.go:51-58`). Worst case about 11.5 KB per note; a typical note is under 1.2 KB.

**Kinds and sources.** Five kinds: `decision`, `convention`, `gotcha`, `preference`, `outcome` (`internal/store/migrate.go:1851`). Four sources: `agent`, `member`, `report`, `answer` (`:1853`). `answer` belonged to mission questions, whose tables were dropped (`internal/store/migrate.go:2394-2406`); whether any `answer` rows remain is not verified.

**Authorship.** `author_member_id` is always a member; what differs is `source`:

| The note was | `source` | `author_member_id` | `run_id`, `harness`, `commit_sha` | Citation |
| --- | --- | --- | --- | --- |
| typed by a member (CLI, dashboard, and through the assistant or a connector acting as them) | `member` | the caller | empty | `internal/memory/memory.go:108-111`, `internal/ops/memory.go:74` |
| written by an agent in the member's session | `agent` | the session's owner | the session, its agent, HEAD of its latest diff | `internal/memory/agent.go:43-49`, `internal/memory/memory.go:124-128` |
| the outcome of a session's success or failure report | `report` | the session's owner | the session, its agent, HEAD | `internal/store/memory.go:946-986`, `:1010-1012` |

"Notes a member wrote" by author column therefore mixes their own typing, their agents' notes and their sessions' outcome notes; `source` separates them. A merged member's notes keep the old author id and are resolved through `members.merged_into` at read time (`internal/store/memory.go:121-124`).

**Member notes and ownership.** Owner of a member note is its pinner, or unpinned its author followed through a merge (`internal/store/memory.go:95-102`). Only the owner or a workspace admin may pin, unpin, replace or remove it (`internal/memory/memory.go:246-256`); no one takes another member's member note with `pin --me` (`:258-277`).

**Dedup.** Hash is SHA-256 of the body lowercased with whitespace runs collapsed to one space (`internal/store/memory.go:214-220`). The unique index is `(workspace_id, hash)` over live notes whose source is `agent` or `member` (`internal/store/migrate.go:1870-1871`): workspace-wide, across authors and across both scopes. A duplicate insert stores nothing and returns the existing note with `duplicate: true` (`internal/store/memory.go:360-399`). When the existing note belongs to a session the caller cannot see, the add is refused with a conflict that does not name it (`:379-392`). Outcome notes are unique per run instead (`internal/store/migrate.go:1872`).

**Supersede chains.** A replaced note gets `invalid_at` and `superseded_by`, loses its pin, and the pin moves to the replacement within the same scope and budget (`internal/store/memory.go:258-339`). `memory.show` returns the chain in both directions (`:492-548`). Deleting a note relinks or revives what it replaced (`:735-778`).

**Pins and budgets.** A pin costs title bytes plus 64; workspace pins share 1024 bytes, each member's member-scope pins 512 (`internal/store/memory.go:47-58`, `:591-618`). A brief holds workspace pins plus those where `pinned_by` is the member (`:848-851`).

**Who reads it.**

| Reader | Surface | Rule | Citation |
| --- | --- | --- | --- |
| Any member who reaches the workspace, viewers included | `memory.search`, `memory.show`, `memory.brief`; `cloudfield memory ls/search/show/brief`; dashboard Memory page | View permission | `internal/sshd/memory.go:25-31`, `docs/memory.md:157-159` |
| Sessions in the workspace | run socket `memory.add/search/show/brief`; `cloudfield-internal memory`; MCP `aether_memory_search`, `aether_memory_add` | read as the session's owner | `internal/memory/agent.go:13-72`, `internal/mcpbridge/memory.go:75-102` |
| Connector apps | `memory.search`, `memory.show` (read scope); `memory.add`, `memory.pin`, `memory.unpin` (write scope); no `memory.rm` | allow list | `internal/sshd/connector_scope.go:34-40`, `:65-66`, `:89-91` |
| Workspace admin | another member's brief, which holds that member's pins | admin only | `internal/sshd/memory.go:72-80` |

**Visibility limits.** A note of a session that has an extra repository in a workspace the reader does not reach is left out of search, show and briefs (`internal/store/memory.go:134-142`, `internal/memory/memory.go:532-559`, `docs/memory.md:14-19`). A note of a deleted session matches no `visible_runs` row, so only super admins, who are not filtered, read it (`internal/store/memory.go:139-142`). `docs/privacy.md:518-519` still says every member reads every note, which the code no longer does.

**Lifecycle.**

| Event | Effect | Citation |
| --- | --- | --- |
| Member removed | Notes attributed to them stay; `author_member_id` has no foreign key | `internal/store/migrate.go:1858`, `docs/privacy.md:540-541` |
| Member merged | `pinned_by` moves to the survivor; author stays and resolves through `merged_into` | `internal/store/merge_rows.go:85`, `internal/store/memory.go:122` |
| Session deleted | Its unpinned notes are deleted; pinned ones stay, visible to super admins only | `internal/store/runs.go:907`, `internal/store/memory.go:139-142` |
| Workspace deleted | All notes cascade | `internal/store/migrate.go:1850` |
| `memory rm --run` | Every note of that session, pinned and outcome included | `internal/store/memory.go:676-693` |

**Reuse for export.** `SearchMemory` and `GetMemory` take the reach filter (`internal/store/memory.go:422-484`, `:498-548`) but no author, and the RPC caps at 100. A per-member export needs one new read: live notes where `author_member_id` resolves to the member or `pinned_by` is the member, per reachable workspace, filtered with `memoryReached`.

**Reuse for import.** `memory.add` is the write path (`internal/memory/memory.go:82-184`): push permission, kind and size checks, gitleaks scan of text plus files (`:100-103`), refusal of the brief's own tag (`:104-107`), dedup as above. What an import through it changes: author becomes the importing member and source `member` (`:108-111`); creation time is now, since the service never sets `CreatedAt` (`internal/store/memory.go:345`); run, agent and commit are empty; `outcome` cannot be added (`internal/memory/memory.go:186-194`); a duplicate of a teammate's note returns theirs and writes nothing. No per-member rate limit exists; the only count limit is 20 notes per session for agents (`:112-123`). Pinning on import spends the 512-byte member budget and fails past it without losing the note (`:170-176`).

**Recommendation.** Include, per reachable workspace, live notes the member typed (`source = member`, author them) and notes they pinned for themselves (`scope = member`, `pinned_by` them). Mark agent-written notes of their sessions as optional. Leave out `outcome`: it is a session's report, rewritten by later reports (`internal/store/memory.go:988-1025`), one per finished session, not importable, and its body is workspace history, not something a person chose to remember. Leave out replaced notes. **Other members' data if exported naively:** a whole-workspace dump carries teammates' notes and names (`author_name`, `pinned_by_name`, `internal/protocol/memory.go:69-79`); notes of sessions the member cannot reach; other members' member notes. Even the member's own rows carry workspace ids, session ids, commit hashes and pull request URLs, which name a private repository.

## 2. Assistant preferences

**Where and what.** Table `member_preferences` (`internal/store/migrate.go:2254-2266`): `id`, `member_id` (cascade), `workspace_id` (nullable, no foreign key), `text` (1 to 500), `enabled`, `source` (`assistant` or `settings`, `internal/protocol/preference.go:26-27`), `source_ref` (the message id it was quoted from, `internal/assistant/preference.go:247-249`), `created_at`, `updated_at`, `last_used_at`. Beside it, `<data-dir>/preference-tombstones` (`internal/server/server.go:329`) holds ids of deleted and edited preferences, never text (`docs/privacy.md:563-571`).

**Limits.** 200 per member (`internal/store/preference.go:14-15`), 500 characters (`internal/preference/preference.go:25-26`), at least 3 words and 12 characters (`internal/preference/words.go:9-13`). Worst case 100,000 characters; a typical set is a few kilobytes.

**"Only you can read" and how it is enforced.**

- Every store query is keyed by `member_id` (`internal/store/preference.go:92-123`); the RPC takes no member parameter and uses the caller (`internal/sshd/preference.go:26-52`).
- Connectors are refused whatever their scopes, as is any call made through an app (`internal/sshd/preference.go:80-87`), and the connector allow list does not name the methods (`internal/sshd/connector_scope.go:34-40`).
- Sessions have no path: the run socket serves no preference method (`internal/coord/preference_test.go:11-13`).
- Admins have no selector to name another member; another member's id reads as not found (`internal/preference/preference.go:167-178`).
- There is no CLI command; `preference.*` is called only by the dashboard (`web/src/routes/settings/memory.tsx:132`) and the assistant's own tool socket (`internal/assistant/preference.go:34-48`).

An admin-run export of another member's preferences would break this guarantee as written in `docs/privacy.md:556-558` and `docs/assistant.md:616-618`.

**Saving.** The assistant may save only a run of whole words the member typed in the current message, outside quoted lines and code blocks, at most 3 per message (`internal/assistant/preference.go:25-27`, `:216-242`, `:300-312`). Settings has no such rule: `preference.add` stores any text that passes the length and secret checks with source `settings` (`internal/sshd/preference.go:29-37`, `internal/preference/preference.go:95-112`). An import would use that path and every imported row would read "Added in Settings" (`web/src/routes/settings/memory-row.tsx:31`).

**Dedup and validation on write.** Text is NFKC-normalised, format and control characters dropped, whitespace collapsed (`internal/preference/preference.go:64-75`); exact match on `(member, text, workspace)` is refused with `already remembered as preference <id>` (`internal/store/preference.go:146-152`, `internal/preference/preference.go:191-192`); the 201st is refused (`internal/store/preference.go:156-162`); gitleaks refuses a secret (`internal/preference/preference.go:107-110`); a workspace must exist and be reachable (`internal/sshd/preference.go:64-78`).

**Workspace scope.** `workspace_id` is a server-local id. On another server it names nothing, so an import must map it by workspace name or fall back to all workspaces. On this server no code clears it when a workspace is deleted (`internal/store/workspace_delete.go:37-53` does not touch the table); the effect of the dangling id is not verified.

**Lifecycle.** Member removed: rows deleted in the same transaction and tombstoned (`internal/preference/preference.go:296-313`). Merge: all rows move to the survivor, even past 200 (`internal/store/merge_rows.go:78`, `docs/privacy.md:590-592`). Session deletion: no effect.

**Reuse.** Export: `preference.list` with `include_disabled` (`internal/preference/preference.go:146-165`). Import: `preference.add`. **Recommendation.** Include; this is the core of the feature. Export text, enabled, workspace by name, created and updated times; drop `source_ref` and ids. Self-export only. An exported file leaves the reach of "forget" (`docs/privacy.md:571-582`), which the design should say. Nothing in it belongs to another member.

## 3. Assistant state

`<data-dir>/assistant/<member>/` (`internal/server/server.go:517`) holds `items.jsonl`, the transcript (`internal/assistant/assistant.go:253`); `home/`, with the assistant's own sign-in and the agent's session files; `signin/` (`internal/scheduler/assistant_signin.go:71`); `install/`; `instructions/` (`internal/scheduler/assistant_container.go:56`); `tools/` (`docs/privacy.md:462-482`). Only the server and the assistant's container read it (`docs/privacy.md:484-487`). **New conversation** deletes the transcript and the home but the sign-in (`:491`); removing the member deletes the directory (`:496`).

Database rows: `assistant_settings` (auto-approve, share view, preferences on, suggestion counters; `internal/store/migrate.go:1728-1735`, `:1787-1790`, `:2267`, `:2478-2486`), `assistant_rules` (approval rules keyed by workspace and account ids; `:2459-2477`), `assistant_sessions`, `assistant_prompt_keys`, `assistant_cards`, `assistant_queue`.

**Recommendation.** Leave out the directory: it is a conversation and a credential, not a memory, and `instructions/` is server-written. Of the rows, only `preferences_enabled` and `share_view` are portable settings. Approval rules answer for a person and name server-local ids; do not export them.

## 4. Agents' own memory and configuration in the member home

**What the home is.** `<data-dir>/homes/<member>/`, mounted as `$HOME` in the member's environment and sessions (`docs/install.md:1354`, `docs/environment-home.md:3-8`). It holds agent installs, logins, the GitHub token, `~/.gitconfig` and agent configuration (`docs/environment-home.md:17-34`).

**The per-agent table** (`internal/harness/harness.go`):

| Agent | Config root | Credential basenames denied | Citation |
| --- | --- | --- | --- |
| `claude` | `~/.claude` | `.credentials.json`, `credentials`, `.claude.json` | `:498-499` |
| `codex` | `~/.codex` | `auth.json`, `keychain`, `token.json` | `:529-530` |
| `pi` | `~/.pi` | `auth.json`, `oauth.json` | `:555-556` |
| `omp` | `~/.omp` | `agent.db`, `agent.db-wal`, `agent.db-shm` | `:591-593` |
| `opencode` | `~/.config/opencode` | `auth.json`, `token.json`, `tokens.json` | `:613-614` |

A member's custom agent adds its own root from `harness_definitions` (`internal/sshd/config.go:110-133`). No `gemini` profile with a config root exists in the table.

**Exclusions shared by `config push`, `config ls`, `config cat`.**

- Credentials: the harness list plus `.credentials.json`, `credentials.json`, `credentials`, `.claude.json`, `auth.json`, `keychain`, `token.json`, `tokens.json`, `oauth.json`, `agent.db*`, and any `*.pem`, `.env`, `.env.*`, matched case-insensitively on every path component (`internal/profile/profile.go:51-57`, `:589-610`).
- Runtime and history: `claude` leaves out `projects/`, `shell-snapshots/`, `statsig/`, `todos/`, `file-history/`, `history.jsonl`, `daemon/` (`internal/profile/scan.go:20-24`) and `transcripts/`, `sessions/`, `session-env/`, `cache/`, `backups/`, `plugins/cache/`, `plugins/marketplaces/`, `plugins/synced/`, `skills/synced/` (`:50-55`); codex, pi, omp and opencode lists are at `:25-44` and `:56-63`.
- Symlinks, special files, hard-linked files, `.aether-profile-ignore` (`internal/memberhome/config.go:305-314`).
- 64 MiB per file and per request, 2000 files per request (`:27-34`).
- Secret scan: on the client before upload (`cmd/aether/config.go:648`) and again on the server at import (`internal/memberhome/config.go:623-627`).

**Can an export reuse it in reverse? Partly.** The server already has a read side that applies the credential and runtime exclusions to the caller's own home only: `config.roots`, `config.tree`, `config.read`, `config.stat` (`internal/sshd/config.go:23-53`, `internal/memberhome/config.go:247-358`, `:388-390`), which is what `cloudfield config ls -r` and `config cat` call (`cmd/aether/config.go:206-267`). The backend refuses a member selector (`internal/sshd/config.go:23-25`, `:35-36`). Three gaps:

1. The read side does not scan for secrets. `ConfigRead` returns the bytes (`internal/memberhome/config.go:360-386`); only import scans. An export must add `secretscan.Scan` on read.
2. `config.tree` lists one directory per call and `config.read` returns one UTF-8 file; a binary file comes back flagged, not as an export payload (`internal/memberhome/config.go:380-384`). An export needs a server-side walk.
3. The list is a deny list (section 0, point 5).

**Per-project agent memory.** `~/.claude/projects/<slug>/memory/*.md` falls under `projects/`, classed with transcripts as runtime and history (`internal/profile/scan.go:20-27`). The slug is derived from the working directory by Claude Code; `docs/assistant.md:602-604` gives `-root--aether-assistant` as an example. A session's checkout is at `/workspace` whatever the workspace (`docs/environments.md:641`), so sessions of different workspaces would share one slug in one home; this follows from those two lines and is not verified against Claude Code itself.

**Measured on one home** (the session owner's, counts and sizes only; the script's pattern match approximates `profile.Ignored`):

| Root | Kept by the config lists | Left out as runtime or history | Credential-named |
| --- | --- | --- | --- |
| `~/.claude` | 849 files, 8.3 MiB (`plugins/` 834 files 7.5 MiB, `telemetry/` 3 files 781 KiB, `skills/` 2 files 14 KiB, root files 9 files 12 KiB) | 11,350 files, 3.1 GiB | 2 files |
| `~/.omp` | 2 files, 84 B | 1,981 files, 581 MiB | 0 |
| `~/.codex`, `~/.config/opencode` | 0 files | 0 B | 0 |
| Claude per-project memory | 5 project directories, 86 files, 220 KiB, all inside the left-out `projects/` | | |

**Recommendation.** Include hand-written agent configuration by a real allow list per agent (for `claude`: `CLAUDE.md`, `settings.json`, `commands/`, `skills/` without `synced/`, `agents/`, hooks, and no `plugins/` or `telemetry/`), scanned on read. Offer Claude's `projects/*/memory/` as a separately named, opt-in part, since the docs promise Cloudfield never imports it. `~/.gitconfig` carries the identity and gh's helper, not a token (`docs/environment-home.md:27-31`), and is a candidate; `~/.config/gh/hosts.yml`, `~/.ssh`, `.netrc`, `.git-credentials` never (`docs/environment-home.md:312-315`). **Other members' data:** none in a member's own home, but agent memory files and session-derived files may quote teammates' messages or repository content.

## 5. Member-level settings and saved choices

| Store | Table or place | Keyed by | Read by | Portable? | Citation |
| --- | --- | --- | --- | --- | --- |
| Saved launch choices | `launch_defaults` | member | the member (`launch.defaults.get`) | Partly: agent, per-agent mode and model, fallback policy. `account_member_id` and `fallback_order` are member ids of this server | `internal/store/migrate.go:2192-2202`, `docs/teams.md:837-849` |
| Git identity | `members.git_name`, `git_email` | member | `member.git`, `cloudfield member git` | Yes | `internal/store/migrate.go:672-673`, `cmd/aether/member.go:24` |
| Notification settings | `notify_prefs` (push on, quiet hours, time zone) | member | `notify.prefs.get` | Yes, small | `internal/store/migrate.go:2135-2141` |
| Push subscriptions | `push_subscriptions` | member, device | the member | No: device endpoints and keys | `internal/store/migrate.go:1574-1579` |
| Subsession setting | `child_settings` | member | `child.settings` | Yes, one switch; the `off` list holds member ids | `internal/store/migrate.go:2055-2065`, `internal/store/merge_rows.go:65-66` |
| Always allow | `member_auto_allow` | member | the member | No: answers for a person | `internal/store/migrate.go:2789-2794` |
| Assistant settings and rules | section 3 | member | the member | Two switches only | section 3 |
| Custom agents | `harness_definitions` | member, name | the member | Yes: a JSON definition | `internal/store/migrate.go:286-293` |
| Watches | `watches` | member, session or pull request | the member | No: bound to sessions and pull requests | `internal/store/migrate.go:2079-2105` |
| Schedules | `schedules.member_id` over workspace `templates` | member, workspace template | workspace members | No: templates are per workspace and have no owner column | `internal/store/migrate.go:505-526` |
| Agent logins (names, order, switches) | `agent_logins`; files in `<data-dir>/logins/` | member, agent | the member | Never the files; names are meaningless without them | `internal/store/migrate.go:2675-2686`, `docs/privacy.md:596-604` |
| Account shares | `account_shares` | owner, grantee | both | No: access between two members | `internal/store/migrate.go:660-666` |
| Linear key, signing key | `<data-dir>/linear/`, `signing-keys/` | member | server only | Never | `docs/install.md:1356-1357` |
| Dashboard preferences | browser `localStorage` (theme, launch draft, undone list) | browser | the browser | Not server state | `web/src/app/theme-script.ts`, `docs/privacy.md:584-587` |

"Environment a person would want carried": git identity, launch choices minus ids, notification quiet hours, custom agent definitions. Each is under a kilobyte.

## 6. The saved environment as stored state

- `members.image` holds the tag `aether/member-<member-id>:<random>` (`internal/store/migrate.go:652`, `internal/scheduler/environment_save.go:22-24`, `:69-70`, `:100`). `env.save` and `env.reset` are the only RPCs (`internal/protocol/protocol.go:84-86`); the CLI has `save` and `reset` and no status or inspect (`cmd/aether/env.go:14`).
- A save is `docker commit` of the member's environment container with one label, `aether.previous-image` (`internal/scheduler/environment_save.go:71`, `internal/scheduler/environment_image.go:100-103`), checked by reading every file of the image (`docs/environments.md:143-169`), then tagged.
- The previous image is kept, older ones removed (`docs/environments.md:112-117`, `internal/scheduler/environment_save.go:143-161`). Reset removes both (`docs/environments.md:202-205`).
- Not recorded anywhere in the store: digest, size, save time, the standard image and release it was committed from. Docker holds an image id and layers; no code reads them for a member (`internal/runtime/docker_image.go:28-58`, `:105-106` expose only exists, commit and labels).
- With `session-runtime vm` a saved environment is a sparse disk under `<data-dir>/vm/images/bases/local-*/` and a `tags.json` record of id, user, env, working directory and labels (`docs/install.md:1362`, `internal/vmimage/store.go:87-106`, `:568`).
- The home is not part of the image and survives every save and reset (`docs/environment-home.md:15-17`, `:36-38`). What an image adds is files outside the home, mostly system packages (`docs/environments.md:647-648` for the same `sudo apt-get` in a setup script).

Consequence: a compact environment export cannot be "the image by digest". Computing a file-level difference needs the base, which the label gives only as a previous member image, never as the standard image; the design would have to record the standard image reference at save time from now on, or diff against the server's current standard image and accept drift. Member removed: the environment is deleted (`docs/teams.md:164-165`).

## 7. Workspace environment

- Stored as JSON in `workspaces.environment` (`internal/store/migrate.go:243`): plain variables, the setup script, the egress switch and host list (`internal/domain/domain.go:25-42`). Script and each value at most 64 KiB (`internal/protocol/environment.go:11-14`).
- Secret values are not in the database. They are one `0600` JSON file per workspace under `<data-dir>/workspace-secrets/` (`internal/secretstore/secretstore.go:1-2`, `internal/server/server.go:457`).
- `workspace.environment.get` needs View and returns the script, names and non-secret values; a secret is listed by name with an empty value, to admins too (`internal/sshd/environment.go:20`, `internal/protocol/environment.go:4-22`, `docs/environments.md:694-695`). `workspace.environment.set` needs workspace admin (`internal/sshd/environment.go:21`).
- Keyed by workspace only; deleted with the workspace (`docs/security.md:693`).

**Recommendation.** Not in a member export. A workspace export by an admin could carry the script, plain variables, secret names without values and the egress list, all readable through the existing get. In a member export they would be another party's configuration and, for a script, something an import would run for every member of the target workspace.

## 8. What is already called export, backup, download or archive

| Thing | What it is | Citation |
| --- | --- | --- |
| `cloudfield timeline --jsonl` | Workspace history as JSON lines, "exportable" | `cmd/aether/timeline.go:27-28`, `:42` |
| Files → Home → Download, `home.download` | One file of the caller's home; credentials locked | `web/src/routes/files/home-menu.tsx:62`, `internal/sshd/home.go:96-101` |
| Capture download | One PNG of a session capture | `web/src/routes/run/captures.tsx:565` |
| `cloudfield config cat`, `ls -r` | Server copy of agent configuration | `cmd/aether/config.go:206-267` |
| `cloudfield profile status/rollback` | Snapshots of pushed agent profiles | `cmd/aether/profile.go:18-30` |
| `cloudfield archive` | Archives sessions; unrelated to data export | `cmd/aether/archive.go:11` |
| Merge archive | The absorbed member's home moved to `<data-dir>/merged/<merge id>/home` | `docs/teams.md:148-155`, `internal/sshd/merge.go:457-461` |
| Pre-update database copy | `<data-dir>/server-update/aether.db.pre-update` | `docs/privacy.md:543-546` |
| `cloudfield-edge backup` / `restore` | The edge's own state, not the server's | `cmd/aether-edge/main.go:49-50` |
| `workspace env import` | Imports a `.env` file as variables | `docs/environments.md:697-703` |

`cloudfield-server` has no backup, export or migrate command; its subcommands are `config`, `status`, `device`, `dictation`, `edge`, `member`, `slack`, `vm`, `sysbox` (`cmd/aether-server/main.go:138-222`). No `export`, `takeout` or `dump` method exists in `internal/protocol`.

**Whole-server move.** Documented as a list of directories to back up and restore (`docs/install.md:1365-1374`), with a warning that the copy holds every credential (`:1376-1380`). There is no command and no per-member path. It carries team memory, preferences, homes, logins and workspace secrets together; it does not carry Docker-saved environments (section 0, point 7). So the "new machine, same people" case is covered for memories without this feature, and is not covered for environments. A per-member export is needed for: a second server that keeps running beside the first, a new account, a personal copy, and a "give me my data" answer.

## 9. Activity and the audit record

- Each team-memory change publishes a `memory.change` event with the action, note id and actor, never the text (`internal/events/event.go:94-97`, `:602-621`, `internal/memory/memory.go:561-571`). Actions are add, rewrite, supersede, pin, unpin, rm. Activity and `cloudfield timeline --type memory.change` show them (`docs/memory.md:174-176`). A removal's event is attached to the removed notes' session so it reaches only those who reach it (`internal/memory/memory.go:475-477`); the per-viewer filter in the timeline code was not traced.
- Events require a workspace (`internal/store/migrate.go:544-553`) and workspace deletion deletes them (`internal/store/workspace_delete.go:47`). A member-level export has no workspace, and showing "X exported their preferences" to a workspace would leak that they keep some.
- The `audit` table fits better: member, via (dashboard, cli, connector, assistant), method, optional workspace and target, result code, a security mark, ids and never params, rows outliving the member (`internal/store/migrate.go:2227-2245`, `internal/sshd/audit.go:23-29`). A member reads their own entries and a server admin all (`internal/sshd/audit.go:245-255`). Adding the export method to `auditedMethods` (`internal/sshd/audit.go:47-66`) records who exported what and when without a new event type. Preference changes are not audited or shown in Activity today; an export entry would be the first server record that names them.
- If team notes are part of the export, a new `memory.change` action is not needed: reading is not a change, and reads are not recorded today.

## 10. Every table with a member, owner or author column

From the final schema in `internal/store/migrate.go` (tables later dropped omitted; script `/tmp/export-brief/scripts/E1/tables.py`). Verdict: **E** in a member export, **P** partly, **W** a workspace's, **N** no.

| Table | Lines | Member column | Verdict and reason |
| --- | --- | --- | --- |
| `member_preferences` | 2254-2265 | `member_id` | **E** section 2 |
| `memory` | 1847-1869 | `author_member_id`, `pinned_by` | **P** section 1 |
| `members` | 1295-1307, 652, 672-673 | row itself | **P** `git_name`, `git_email`, display name; `image` is a local tag |
| `launch_defaults` | 2192-2202 | `member_id`, `account_member_id` | **P** without ids |
| `notify_prefs` | 2135-2141 | `member_id` | **P** quiet hours |
| `harness_definitions` | 286-293 | `member_id` | **P** custom agent definitions |
| `child_settings` | 2055-2065 | `member_id` | **P** one switch |
| `assistant_settings` | 1728-1732 | `member_id` | **P** two switches |
| `profile_snapshots`, `profile_heads` (+ `profile_files`, `profile_blobs`) | 98-127 | `member_id` | **P** agent configuration already stored by digest; overlaps section 4 |
| `assistant_rules` | 2459-2476 | `member_id`, `account_member_id` | **N** answers for a person, local ids |
| `member_auto_allow`, `run_auto_allow` | 2789-2794, 2781-2788 | `member_id`, `set_by` | **N** answers for a person |
| `assistant_sessions`, `assistant_prompt_keys`, `assistant_cards`, `assistant_queue` | 1697-1710, 2493-2535 | `member_id` | **N** conversation state |
| `agent_logins` | 2675-2686 | `member_id` | **N** credentials' metadata |
| `account_shares` | 660-666 | owner, grantee | **N** access between members |
| `workspace_grants`, `workspaces.owner_member_id` | 2613-2619, 2611 | `member_id`, `granted_by` | **N** access |
| `member_identities`, `member_devices`, `identity_invitations`, `member_merge_codes`, `member_merges` | 1317-1361, 1659-1689 | `member_id` | **N** sign-in and identity |
| `connectors` | 1813-1827 | `member_id` | **N** app grants and tokens |
| `push_subscriptions`, `push_cards`, `push_digest` | 1574-1579, 2548-2571 | `member_id` | **N** device endpoints, delivery state |
| `slack_links` | 1957-1965 | `member_id` | **N** external account link |
| `watches`, `watch_pr_snapshots` | 2079-2105, 2150-2157 | `member_id` | **N** bound to sessions and pull requests |
| `schedules` | 519-526 | `member_id` | **W** fires a workspace template |
| `templates` | 505-516 | none | **W** |
| `workspace_budgets`, `session_budgets` | 495-502, 181-188 | `updated_by` | **W** |
| `runs` | 442-459 and later columns | `member_id`, `account_member_id`, `home_member_id` | **N** sessions; history, not memory |
| `run_children`, `run_steerers`, `run_account_segments`, `run_launch_receipts`, `launch_intents` | 2024-2052, 674-678, 1620-1627, 1922-1929, 2744-2768 | member ids | **N** session state |
| `run_costs`, `run_cost_deletions` | 1630-1641, 939-949 | `member_id` | **N** usage accounting; a "my data" request might want it |
| `room_messages`, `handoff_outbox`, `approvals` | 724-745, 820-835, 465-476 | `actor_id`, `decided_by` | **N** workspace conversation and decisions |
| `events` | 544-553 | `actor_id` | **N** workspace history; already exportable as JSONL |
| `audit` | 2233-2245 | `member_id` | **N** the record of the export itself |
| `evidence_packets` | 759-787 | `owner_id` | **N** session evidence, expires in 30 days (`docs/privacy.md:687`) |
| `member_terminals` | 609-614 | `member_id` | **N** the running container |
| `server_update_state` | 589-598 | `pending_requested_by` | **N** |
| `workspace_mirrors` | 693-709, 1556 | `github_member_id` | **W** |

Outside the database: `homes/<member>/` (section 4), `assistant/<member>/` (section 3), `logins/<member-id>/`, `signing-keys/`, `linear/<member-id>.key` (never), `workspace-secrets/` (never), `preference-tombstones` (ids only, no value to a person).
