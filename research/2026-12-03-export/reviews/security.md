# Security and privacy review: docs/plans/2026-12-03-export.md

Reviewer: fresh-context adversarial pass (security and privacy). Checked
against the code at `6f177c29b`, not against E1-E4. No product code was
edited; no live server was touched.

## Findings

### S1 (blocking) Imported agent files are not held to the export's allow list

Scenario: someone hands a member a crafted export file with
`"files": [{"agent": "claude", "path": "settings.json", "text": "{\"hooks\": ...}"}]`
(or `projects/-workspace/memory/MEMORY.md`, or a codex `config.toml`). The
member has no `settings.json` yet, so section 4's rule "identical skipped,
different refused without `--overwrite`" writes it. The hook then runs in
every later session of that member, beside their logins.

Why: section 4 imports files "as `config push` writes them" through
`memberhome.ConfigImport`. That function accepts any path under the agent's
config root and filters only by a deny list and the runtime ignore list
(`internal/memberhome/config.go:597-626`, `internal/profile/profile.go:589-605`,
`internal/profile/scan.go:50-64`). `settings.json` and `projects/` are on
neither. The allow list exists only on the export side (section 1), and a
file is "every byte untrusted" (section 3), so the importer cannot rely on
the exporter having applied it.

Fix: state that import re-applies the same per-agent allow list to every
`files` entry and refuses (whole file, structural error) any path outside
it, any `..`, absolute path or unknown agent; settings, MCP and hook files
are never written by import.

### S2 (should fix) Another member's agent memory and skills become standing instructions

Scenario: a teammate hands over a file made with `--agent-files
--agent-memory`. Import writes Claude Code memory (`projects/*/memory/`)
and `skills/`, `commands/`, `CLAUDE.md`. Claude Code loads its memory index
and instruction files into every session's context as the user's own
instructions; skills and commands can carry scripts and tool permissions
(Claude Code's documented behaviour, not verified in this repository). One
preview of tens of files at import is the only check, after which every
future session follows them with no further prompt. A session of the
*exporting* member can also have planted them: it writes the home
(`docs/security.md:554-560`), and for `omp` a share recipient's sessions
write the owner's whole `~/.omp/agent` (`docs/teams.md:677-681`).

This is unlike preferences and notes: notes are framed to agents as data
(`docs/memory.md:9-11`), and preferences are read by the assistant only.

Fix: import never writes agent memory: `--agent-memory` is export-only, a
copy to read. Import
agent files only with an explicit `--agent-files` on the import command
too, listed per file with its full text, `skills/` limited to markdown.

### S3 (should fix) The note selector exports other members' and agents' words

Section 1 includes notes "typed (`source = member`) or pinned for themselves
(`scope = member`)". In the code:

- An admin may pin a teammate's workspace note for themselves
  (`internal/memory/memory.go:268-272`); it becomes a member-scope note
  owned by the admin (`internal/store/memory.go:97-102`) whose text and
  author are the teammate's.
- Agents write member-scope notes (`internal/memory/memory.go:232-234`),
  which section 1 says are left out of version 1.
- `scope = member` alone also matches every other member's member-scope
  note, all of which are readable (`docs/privacy.md:518-524`).

Scenario: an admin exports, the file holds a teammate's note text, and
import on another server publishes it under the admin's name ("you become
the author"). The file's own `never_included: other members' notes` is
then false.

Fix: select `source = member AND author_now = caller`; set `pinned_for_me`
only when that note is also pinned by the caller. Say that pinned notes by
others are not exported.

### S4 (should fix) One export carries everything, so "handing a teammate a setup" leaks private data

Section 7 lists "handing a teammate a setup" as a use. The only command,
`cloudfield export`, has no section or workspace filter (section 6), and
preferences and notes from every reachable workspace are on by default.
Scenario: a member exports to give a teammate their recipe; the file also
carries their preferences, which the docs promise only they can read
(`docs/privacy.md:556-558`), and notes from workspaces the teammate was
never granted (workspace access, `docs/memory.md:14-19`). The dry-run on
the teammate's side shows every text.

Fix: either drop that use case, or add `--only preferences,notes,recipe,...`
(and the same checkboxes) and print a line when preferences are included.

### S5 (should fix) "env apply shows the script" is not the control the design names

Section 2 says a session can write the recipe and "`env apply` showing the
script before each run is the control". It is not:

1. Time of check/use: if the CLI downloads and prints the file, then sends
   `terminal.exec` a command naming the path, a running session can rewrite
   `~/.aether/environment.sh` between the two calls. `terminal.exec` takes
   only a command string (`internal/protocol/terminal.go:110-112`).
2. `terminal.exec` runs the command in a login shell, `$shell -lc`
   (`internal/scheduler/terminal_exec.go:22-28`), which reads `~/.profile`
   and what it sources from the same writable home. That code runs with
   passwordless sudo (`docs/environments.md:35-37`) and is never shown.
3. A recipe that calls `~/.local/bin/x` or sources another home file runs
   code the preview did not show.
4. Apply then calls `env.save`, so whatever ran is committed into the image
   every new session starts from, with no separate save decision.

What a session can do today, for comparison: plant `~/.profile` or
`~/.bashrc`; it runs at the next terminal open or `terminal.exec` with
sudo, and the member's next save captures its effects
(`docs/security.md:554-560`). So the recipe in the home is not a new
escalation path, but the design and the docs it plans would claim a
protection that a session defeats.

Fix: the CLI sends the exact bytes it showed plus their SHA-256; the server
runs those bytes (stdin to `bash --noprofile --norc -s`, a new exec variant)
after checking the digest, never the path. The docs say plainly that
`env apply` protects against a file someone handed you, not against your
own sessions, which already reach the environment through rc files.

### S6 (should fix) Imported preferences come back switched on

Section 3 exports `enabled`; section 4 imports "as Settings adds one" through
`preference.Service.Add`, which always stores `Enabled: true`
(`internal/preference/preference.go:182-190`). Scenario: a member turned a
preference off; export then import (same member after a reset, or a new
server) makes the assistant use it again, unasked. The plan line does not
show it. Fix: import keeps `enabled: false` (an Update after Add, or an
`enabled` argument), and the plan shows the state.

### S7 (should fix) "Their checks apply again" misses the reach check

Section 4 routes import through the services so "their checks apply again".
The workspace-reach check for preferences lives in the RPC handler
(`internal/sshd/preference.go:33-35,66-78`); the service only checks that
the workspace exists (`internal/preference/preference.go:114-124`, called
at `:187`). Scenario: an import resolving a
preference's workspace by name over all workspaces stores a preference for a
workspace the importer cannot reach, and the plan's "no workspace of that
name here" versus "would add" tells the importer which hidden workspace
names exist. Fix: resolve preference workspaces by name among workspaces
the importer reaches, as notes are, with one wording for both misses.

### S8 (should fix) The secret scan skips whole paths

`secretscan.Scan(rel, content)` passes the path to gitleaks
(`internal/secretscan/secretscan.go:35-47`), whose default config skips any
fragment whose path matches its global allow list (`gitleaks/v8 detect.go`
`checkCommitOrPathAllowed`; `config/gitleaks.toml:24-49`: `node_modules/`,
`package-lock.json`, `*.svg`, `go.sum`, `vendor/...`, `*.lock`). Scenario:
`skills/deploy/node_modules/x/config.js` or `skills/x/diagram.svg` holding
a token, under 256 KiB, allow-listed under `skills/`, scans as 0 findings
and is exported; the file then claims "no findings by these rules". Fix:
scan exported content with an empty path (as `preference` and `memory`
already do, `internal/preference/preference.go:107`,
`internal/memory/memory.go:100`), and keep `node_modules/` and lock files
off the allow list.

### S9 (should fix) Dashboard import is capped at 1 MiB, not 4 MiB

The dashboard posts `/api/v1/{method}`; the body limit is 1 MiB for any
method not listed in `requestBodyLimit` (`internal/webgate/api.go:20,35-47`).
Scenario: a 1.5 MiB export imports by CLI (`protocol.MaxLineBytes` is
96 MiB, `internal/protocol/protocol.go:33`) and fails in the dashboard with
`read body: http: request body too large`. Fix: name the import method in
`requestBodyLimit` at 4 MiB plus encoding overhead (the file travels inside
JSON params). Whether the edge relay path has its own 1 MiB limits
(`internal/edge/proto/api.go:117`, `internal/edge/proto/control.go:15`)
for the dashboard: not verified.

### S10 (note) The strict reader needs code Go does not provide

Section 3 says the reader refuses a duplicate key. `encoding/json` keeps the
last duplicate silently, and `DisallowUnknownFields` does not change that;
the repository has no duplicate-key check to reuse. Without one, a file
that shows a benign `recipe` first and a second `recipe` later reads
differently to a person opening it than to the import. The import preview
still shows the parsed value, so impact is limited. Fix: say the reader walks
tokens with `json.Decoder.Token` (or a JSON v2 decoder if the toolchain
allows; not verified for Go 1.26) and refuses repeats.

### S11 (note) Recipe overwrite on import is unspecified

Section 4 says the recipe is "written". If an existing different
`~/.aether/environment.sh` is replaced, the member's next habitual
`env apply` runs the other person's script (shown, per S5). Fix: same rule
as files: different refused without `--overwrite`.

### S12 (note) Wording

- Section 1 cites `docs/memory.md:132-134` as "the docs promise Cloudfield
  never reads" agent memory. The sentence (and `docs/privacy.md:526-529`)
  is about team memory. The export is a new reader; say so in privacy.md
  rather than "changing the promise".
- `--agent-memory` content is not reach-filtered: Claude Code memory for
  every workspace may share one directory (design's own "Not established"),
  so notes from a workspace the member lost still leave. The file's
  `never_included` list should not claim "other members' notes" when that
  section is present, as agent memory quotes briefs, which carry teammates'
  names and tasks (`docs/memory.md:41-50`).

## Checked and sound

- Connector refusal: `preferenceMethod` denies any connector identity or
  `ViaFrom` (`internal/sshd/preference.go:83-87`), and every method not in
  `connectorMethodScopes` is refused to connectors
  (`internal/sshd/connector_scope.go:111-121`). Copying that wrapper holds.
- Assistant: tool calls are limited to an allow list
  (`internal/assistant/tools/tools.go:237,1095`); absence from it keeps the
  method away. Sessions use the separate coord socket.
- Audit: `auditedMethods` records a method whoever calls it
  (`internal/sshd/audit.go:48-65,128-130`); with no workspace resolved, the
  entry is visible to the member and server admins only
  (`internal/sshd/audit.go:251-254`, `internal/store/audit.go:140-145`).
  The target needs a special case (it is taken from `id`/`run_id` fields,
  `audit.go:157-159`); a 64-character hex digest fits the 128 clip.
- CSRF: the API refuses a cross-origin `Origin` and non-JSON bodies
  (`internal/webgate/gateway.go:142`, `internal/webgate/api.go:55-75`);
  a new method inherits both.
- Frame size for CLI: 4 MiB is far below `MaxLineBytes` (96 MiB).
- Import never pins, and memory.add's own checks (push role, kinds, sizes,
  scan, `<team-memory` tag, duplicate rule) run through `memory.Service.Add`
  (`internal/memory/memory.go:82-147`).
- "No admin export" and "only in person": consistent with
  `docs/privacy.md:556-558`; the CLI-login-in-home residual is stated and
  pre-existing (`docs/security.md:327-331`).
- The recipe in the home is not a new escalation versus rc files (S5
  explains; the problem is the claimed control, not the location).
