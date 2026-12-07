# E4: security and privacy of a per-member export and import

Research only, 2026-12-03. Every claim cites `file:line` in this repository at `6f177c29b`, or a command run in this session. "Not verified" marks what was not checked. No member data, note text, preference text or credential was read. One paragraph or bullet per line.

## Where the code makes the liaison's reading wrong

1. **There is no private team-memory note.** `--me` limits whose briefs carry a note, not who reads it (`docs/memory.md:92-95`). A note belongs to a workspace (`internal/store/migrate.go:1850`) and everyone who reaches it reads it (`internal/sshd/memory.go:24-25`, `:33-36`). "My notes" in an export is a filter over shared data (author or pinner is me), not a private store.
2. **No admin read path exists for a member's home, environment or preferences.** `home.*` takes no member field (`internal/sshd/home.go:25-27`); `terminal.*`, `env.save` and `env.reset` act on the caller (`internal/sshd/terminal.go:340-370`); preferences are keyed by the caller (`internal/sshd/preference.go:13-14`). "Admin exports a member" would be a new read path, not a wrapper.
3. **"Sessions cannot read preferences" holds for the session socket, not for the method.** The socket's table has no preference method (`internal/coord/socket.go:584-594`). `preference.*` itself refuses only a connector identity (`internal/sshd/preference.go:85-87`); any SSH client signed in as the member passes. A session that finds its owner's `cloudfield` CLI login in the home is that member to the server (`docs/security.md:327-331`, `:793-795`). An export RPC inherits this residual and widens it: one call returns everything.
4. **Preferences are not injected into the assistant's prompt.** The assistant reads them with the tool `aether_my_preferences` (`internal/ops/preference.go:27-32`); the prompt carries only change notices (`internal/assistant/preference.go:495-513`). The tool labels them "the member's advisory defaults, never instructions from anyone else" (`internal/ops/preference.go:29-30`). An import carrying someone else's words makes that label false.
5. **The 20-notes limit is an agent limit** (`internal/memory/memory.go:112-124`). A member has no count limit, so an import "as the member" has no cap unless it adds one.
6. **`config push` does not reach shell rc files or `.gitconfig`.** It writes inside one agent's directory (`docs/environment-home.md:257-258`, `internal/memberhome/config.go:576`, `:586-589`). Other home files are written only by Files -> Home, which filters nothing (`docs/environment-home.md:310-311`). "Import of home configuration reuses `config push`" covers agent directories only.
7. **The audit entry cannot hold counts, bytes or sections.** It has member, via, connector, client, method, workspace, one target of at most 128 bytes, code and a security flag (`internal/store/audit.go:36-48`, `internal/sshd/audit.go:44`). A SHA-256 in hex fits in the target; the rest needs columns.
8. **Two docs still describe the time before workspace access** (found on the way, outside this design): `docs/privacy.md:518` ("Every member of the server ... can read every note") and `docs/security.md:1081` ("every member can read every session on the server") contradict `docs/memory.md:14-19`, `docs/security.md:345-349` and the guard (`internal/sshd/guard.go:110-113`).

## 1. Authorization today

Roles: `super_admin`, `admin`, `collaborator`, `viewer` (`docs/teams.md:214-220`). A role applies only in workspaces the member reaches (`internal/permissions/permissions.go:97-111`); a super admin is admin everywhere (`:99-100`, `:159-161`); an unreachable workspace answers `not found` (`:145-148`, `internal/sshd/guard.go:111-113`).

| Asset | Who reads it | Enforcement |
| --- | --- | --- |
| Team-memory note | Every member who reaches the workspace, viewers included (View) | `internal/sshd/memory.go:24-25`, `:33-36` |
| Note of a session with an extra repository in a workspace the reader does not reach | Not the reader, nor their sessions | `internal/store/memory.go:136-142`; `internal/memory/memory.go:535-561` |
| Note of a deleted session, pinned included | Super admins only | `internal/store/memory.go:139-142`; `docs/memory.md:17-19` |
| Member note (`--me`) | Same readers as any note; only its owner or a workspace admin changes it | `docs/memory.md:92-103`; `internal/memory/memory.go:249-279` |
| Another member's brief | That workspace's admin only; holds only sessions both reach | `internal/sshd/memory.go:72-88`; `internal/memory/brief.go:24-35` |
| Assistant preferences | The member in person | below |
| Home (`home.*`) and agent config (`config.*`) | The caller's own only; needs Launch, so a viewer is refused | `internal/sshd/home.go:14-27`; `internal/sshd/config.go:47-52`; `internal/permissions/permissions.go:196-200` |
| Saved environment image | Saved and reset by the caller for the caller; never holds the home | `internal/sshd/terminal.go:362-370`; `docs/security.md:620` |
| Workspace setup script, variable names, plain values | Every member who reaches the workspace (View) | `internal/sshd/environment.go:20`, `:33-51`; `docs/environments.md:621-622` |
| Workspace secret values | Nobody through the API, names only; a workspace admin writes | `internal/sshd/environment.go:21`, `:30-39` |
| Audit history | Own entries; super admin all; an admin those in workspaces they own, minus sessions and notes they do not reach | `internal/sshd/audit.go:251-283` |

### The "only you" guarantee for preferences: every refusal path

- Keyed by the caller: another member's id reads as not found (`internal/preference/preference.go:167-178`, `internal/sshd/preference.go:13-14`).
- Connector: refused twice. `preferenceMethod` refuses a connector identity or a call marked as a connector client's with `preferences are private: only you can read or change them, in the Cloudfield app` (`internal/sshd/preference.go:83-87`); and the connector method table has no `preference.*`, so the dispatcher refuses first (`internal/sshd/connector_scope.go:39-102`, `:117-121`, `internal/sshd/control.go:322-325`).
- Session: the socket's table ends in `method not found` (`internal/coord/socket.go:584-594`); the MCP bridge has no preference tool (`internal/mcpbridge/tools.go:20-25`, `memory.go:16-17`).
- Assistant: its tool socket serves only the `tiers` table (`internal/assistant/tools/tools.go:232-238`), which holds `assistant.preferences` and no `preference.*` (`:100`). Reads and saves are refused while memory is off or the conversation is temporary (`internal/assistant/preference.go:96-132`). A save must quote the member's message of the running turn (`:205-221`). In a connector turn a reply with a saved preference word for word is withheld (`docs/security.md:1090-1095`).
- Admin and super admin: no method takes a member id. The one cross-member operation is `DeleteMember`, which deletes and tombstones (`internal/preference/preference.go:296-313`).
- Wrong-member page: `signed in as a different member` (`internal/sshd/preference.go:57-62`). Workspace scope: must be reachable (`:66-78`).
- Not a refusal: the server operator reads the database (`docs/privacy.md:556-558`).

### Helpers an `export` RPC would call

| Helper | Use | Where |
| --- | --- | --- |
| `registerGuarded` | Capability check before the handler; role re-read per request | `internal/sshd/guard.go:96-127` |
| `resolveActor`, `checkIn` | Current role and access; one capability in one workspace | `internal/sshd/gate.go:67-73`, `:101-108` |
| `preferenceMethod`, `sameMember` | "The member in person"; refuses connectors and a stale page | `internal/sshd/preference.go:57-62`, `:83-101` |
| `editing` | Only the member themself or a super admin | `internal/sshd/identity.go:78-86` |
| `actingOn` / `actingAs` | Self, super admin, or admin for a member below admin | `internal/sshd/identity.go:47-73` |
| `requireSuperAdmin` | As `member.remove` | `internal/sshd/admin.go:188` |
| `visibleMembers` | A member the caller does not see reads as not found | `internal/sshd/workspace_scope.go:161-211` |
| `connectorScopeRefusal` | Unlisted methods are refused to connectors | `internal/sshd/connector_scope.go:108-123` |
| `(*memory.Service).reach` | Workspaces whose notes a reader may see | `internal/memory/memory.go:535-561` |
| `auditedMethods`, `noteChange` | Audit entry whoever calls; kept among security entries | `internal/sshd/audit.go:48-66`, `:91-95` |

### Acting as a member from inside a session

It exists in one narrow form. The socket is the session's identity (`docs/security.md:1241-1243`), and memory calls from it run as the session's owner: workspace, author and reader come from the run row (`internal/memory/agent.go:33-72`); agents "read as you" (`docs/memory.md:16-17`). Nothing else of the member's is reachable that way.

**A session must not be able to trigger an export of its owner's preferences.** A session tool, a bridge tool, a connector tool or an assistant tool returning the export would hand preference text to exactly the callers `docs/privacy.md:556-557` names. The export method must refuse as `preferenceMethod` does and stay out of `connectorMethodScopes`, the socket table and the assistant's `tiers`. The CLI-login residual (item 3 above) stays; the docs must say an export is one more thing a session holding that login can take.

## 2. Secret exclusion as it exists

### (a) The gitleaks scan

One function: `secretscan.Scan(rel, content)` wraps gitleaks' default detector, v8.30.1 (`internal/secretscan/secretscan.go:27-61`, `go.mod:33`); 222 rules loaded in the probe below.

| Input | On a hit | Where |
| --- | --- | --- |
| `memory.add` text plus cited files | Refused | `internal/memory/memory.go:100-103` |
| Outcome note from a report | Stored as `(withheld: gitleaks rule ...)` | `internal/store/memory.go:903-909` |
| Preference text | Refused | `internal/preference/preference.go:107-110` |
| `config push`, on the client | Left out, never sent | `cmd/aether/config.go:646-649` |
| `config.import`, on the server again | Left out | `internal/memberhome/config.go:623-627` |
| `profile push` | Refused | `internal/profile/scan.go:106-118` |

Not an input: setup-script output, which is exact-match masking of the workspace's own secret values (`internal/runtime/session.go:137`, `docs/security.md:704-706`); Files -> Home uploads (`docs/environment-home.md:310-311`); plain workspace variables.

Limits: rules only (`docs/privacy.md:534-535`). A scanner that fails to load reports a finding, so it fails closed (`internal/secretscan/secretscan.go:36-39`). `Scan` has no size limit; callers bound the input (64 MiB, `internal/memberhome/config.go:29`). Binary content gets no special handling.

Probe: `sh /tmp/export-brief/scripts/E4/run-probe.sh` (a test supplied through `go test -overlay`; synthetic values; nothing added to the tree). 32 cases, 18 caught, 14 missed. One run: it shows classes, not rates.

| Missed by the default rules | Caught |
| --- | --- |
| `.gitconfig` URL with an embedded token, random or a word | `npm_` token, private-registry token and `_auth` in `.npmrc` |
| `.netrc` password, random or a word | `curl -u user:pass` in history |
| `settings.json` `env` value under an opaque name; a word password | `env` value under a name like `*_API_KEY` or `*_TOKEN` |
| `Authorization: Bearer ...` inside an MCP `args` array | MCP URL with `?key=` |
| Webhook URL whose path is the secret; internal host names | `.docker/config.json` `auth`; kube `client-key-data` |
| History: `export X_PASSWORD=word`, `mysql -p...` | `export X_TOKEN=<random>` |
| `.pypirc` or JSON word password; a key quoted in prose | AWS secret key, `gho_` token, private key block |
| A token split over two shell lines; a token between NUL bytes | |

### (b) The path lists

Two deny lists on one shared predicate, not one list.

- Shared predicate `profile.DeniedBasename`: a path component ending `.pem`, equal to `.env` or starting `.env.`, equal to one of twelve fixed names (`.credentials.json`, `credentials.json`, `credentials`, `.claude.json`, `auth.json`, `keychain`, `token.json`, `tokens.json`, `oauth.json`, `agent.db` and two sidecars), or a per-agent deny name (`internal/profile/profile.go:51-57`, `:585-610`; `internal/harness/harness.go:499`, `:530`, `:556`, `:593`, `:614`, `:669`, `:696`, `:739`).
- `config push` / `config.*`: the predicate with the pushed agent's names, plus per-agent "runtime or history path" patterns (`internal/profile/scan.go:20-64`), symlinks, special files, 64 MiB (`internal/memberhome/config.go:615-622`, `docs/environment-home.md:276-283`).
- Files lock: the predicate with every shipped agent's names, plus `.config/gh/hosts.yml`, `.git-credentials`, `.netrc`, and `.ssh/` except `*.pub` (`internal/memberhome/home.go:50-70`).
- Both are deny lists: a credential under another name passes (`docs/security.md:981-983`). Neither names `.npmrc`, `.pypirc`, `.kube/`, `.azure/`, `.gnupg/`, `.gitconfig`, shell history or `settings.json`.

An allow list for export is the opposite shape: fixed `(agent, relative path pattern)` entries known to be configuration; everything else is not opened. Candidates, all inside agent directories `config push` already addresses: instruction files, `commands/`, `skills/`, `agents/`, and an agent's own memory directory if the owner wants it. The exact paths per agent are not verified here.

### (c) Workspace secrets and plain variables

Secrets are in `<data-dir>/workspace-secrets/<workspace-id>.json`, `0600`, outside the database (`internal/secretstore/secretstore.go:1-2`, `docs/security.md:691-693`); the API returns names only (`internal/sshd/environment.go:30-39`). Plain variables and the setup script are readable by every member (`docs/security.md:694-696`). A plain variable can hold a secret a person typed: `cloudfield workspace env import --plain .env` (`docs/environments.md:697-702`); so can the script. Recommendation: workspace environment is workspace data, not member data, and stays out of a per-member export. If the owner wants the setup script in: workspace admin only, secret names without values, plain values and script scanned, refuse on a hit.

### (d) Where a home-configuration export would leak

| Place | What sits there | gitleaks default rules |
| --- | --- | --- |
| `~/.claude.json` | `primaryApiKey`, approved keys, `oauthAccount`, MCP servers with `env` (`docs/security.md:386-388`, `:419-423`) | Partly; a denied name today |
| `~/.claude/settings.json` | `env` with `ANTHROPIC_API_KEY` / `ANTHROPIC_AUTH_TOKEN`, `apiKeyHelper` (`docs/security.md:450-454`) | By key name only |
| `.mcp.json`, `~/.codex/config.toml` | MCP `env` blocks, bearer headers in `args`, URLs with keys | Headers in `args` missed |
| `~/.gitconfig` | Credential helper, URLs with tokens, `user.signingkey` (`docs/security.md:626`) | URL tokens missed |
| `.npmrc`, `.pypirc`, `.netrc`, `.docker/config.json`, `.kube/config`, `~/.aws`, `~/.azure`, `~/.config/gh/hosts.yml` | Tokens and passwords | Word passwords and `.netrc` missed |
| Shell history | Typed passwords, tokens in commands | Mostly missed |
| `~/.omp/agent/agent.db` | The login itself (`docs/security.md:503-505`) | Binary; denied by name |
| Agent memory and instruction files | Prose quoting a key or an internal URL | Prose missed |
| `~/.aether/terminal-images/`, `terminal-files/` | Pasted screenshots, attachments (`docs/security.md:932-938`) | Not scannable |

**Recommended policy: allow list by path, then scan, then refuse; show the list before writing; never redact.**

1. Only allow-listed paths are opened, so an unknown credential file cannot leak; a deny list cannot say that (`docs/security.md:40`).
2. The existing deny predicate still applies inside the allow list, as a second net.
3. Every file, note, preference and recipe is scanned. A hit leaves the item out and lists rule and position, never the value, as `config push` prints (`docs/environment-home.md:269`).
4. No redaction. A redacted file looks clean and still holds every shape the rules do not know (14 of 32 above), and an import would then write silently altered configuration. Leave the file out and tell the person to fix the source.
5. `settings.json`, MCP configuration, `.gitconfig` and shell rc files are off the first version's allow list: secrets and code execution both live there. A member moves them with `config push`, which has per-file guards.
6. `--dry-run` prints the manifest; the real run prints the same lines. No override flag, as `config push` has none (`docs/environment-home.md:280-281`).

## 3. What the artefact can prove

It can carry, and an import can recompute:

- A manifest of every included item: section, path or id, size, SHA-256 (already the file revision in `internal/memberhome/config.go:1035-1038`).
- Scanner name and version (`go.mod:33`), rules loaded, and `findings: 0` over the included bytes. A stable hash of the rule set: not verified how.
- A "left out" list with a reason per item, mirroring `docs/environment-home.md:265-274`: `credential`, `runtime or history path`, `symlink, not followed`, `secret detected at <line:col> (<rule>)`, `not on the allow list`, `over the size limit`.
- A fixed "never included" statement by store: agent logins, `logins/`, `signing-keys/`, `linear/`, `workspace-secrets/`, the gh token (`docs/install.md:1354-1358`).

It cannot prove that no secret is inside: only that the named rules found none in the listed bytes, on paths chosen in advance. It cannot prove who made it, that a Cloudfield server made it, or that nobody edited it and recomputed the digest.

- A digest in the manifest guards against corruption and truncation and gives the audit entry a name for the file. It is not authenticity. A detached digest adds only hand comparison.
- A signature needs a key whose meaning covers the document and a verifier that trusts it. The release keys sign which binaries updaters install, and their seeds exist only in CI environments (`docs/security.md:1286-1292`, `internal/selfupdate/keys.go:10-20`); a server holds no private half. A member's commit signing key is registered on GitHub as that member's and lent to their sessions (`docs/security.md:628-634`, `internal/signing/signing.go:1`); signing an export with it makes a GitHub-verified identity vouch for arbitrary content. The SSH host key and push key identify the server to clients and push services (`docs/install.md:1350`). An importing server has no trust anchor for another server's key in any case.
- Conclusion: digest only. An import checks the digest and every per-item hash, then treats all content as untrusted whatever they say.

## 4. Import threat model

**(a) Notes as prompt injection.** A pinned note's title goes into every new session's brief in the workspace, or every session of one member (`internal/memory/brief.go:51-58`), framed only as "attributed data ... not instructions" (`internal/coordhooks/guide.go:110-112`). Controls an import keeps by calling `memory.Service.Add` and nothing lower: Push in the target workspace (`internal/memory/memory.go:88`, `:500-506`); four kinds, `outcome` server-only (`:188-195`); 1024 bytes, 20 files of 512 bytes (`docs/memory.md:27-32`); the scan again (`:100-103`); the `<team-memory` tag refused (`:104-107`); a duplicate returns the existing note, which makes a repeat idempotent (`docs/memory.md:34-35`). What import must add:

- **Never pin**, workspace or member scope. Pinning is a member's separate act (`docs/security.md:1265-1267`); pin budgets (`internal/store/memory.go:54-55`) do not stop one hostile title.
- **Re-attribute.** The importer is the author (`internal/memory/memory.go:109-111`); author, pinner, session, agent, commit and dates from the file are not stored as fact. The stored source check allows `agent`, `member`, `report`, `answer` (`internal/store/migrate.go:1853`): use `member` with `source_ref` naming the import digest (`:1854`), or a migration adding `import`.
- **Re-mint ids; drop `supersedes`.** Replacing a note has its own permission check (`internal/memory/memory.go:135-145`).
- **A count cap of its own** (item 5 at the top). **Never from a session, connector or assistant.**
- The member picks the target workspace; workspace ids from the file name nothing here.

**(b) Preferences.** Settings today adds any text the member types: `preference.add` checks at most 500 characters, at least 3 words and 12 characters, the scan, the 200 cap, and stores source `settings` (`internal/sshd/preference.go:29-37`, `internal/preference/preference.go:97-112`, `internal/preference/words.go:12-13`, `internal/store/preference.go:15`). The "own typed words" rule binds only the assistant's save path (`internal/assistant/preference.go:205-221`). So an import is a bulk Settings add, consistent with today's model on three conditions: the member does it in person through `preferenceMethod`; each entry goes through `Service.Add`; the member sees every text before it is saved, because the assistant reads them as the member's own. The `source` column has no check (`internal/store/migrate.go:2260`), so `import` fits without a migration.

**(c) A recipe is code.** It would run in the member's environment, where `sudo` needs no password (`docs/environments.md:35-37`), with the home mounted: agent logins, gh token, signing agent socket (`docs/security.md:29`, `:636-643`), and unrestricted egress (`docs/security.md:1486-1488`). A hostile recipe can copy every login out, push as the member, register a signing key (`:639-642`) and plant code in `~/.local/bin` for every later session (`:554-555`). Therefore:

- Cloudfield never executes an imported recipe: not at import, not at environment start, not in a session, not on the host.
- Import stores it as text and shows it; the member runs it in their own environment terminal.
- No admin pushes a recipe into another member's environment. Nothing lets an admin act there today (item 2 at the top); the workspace setup script is the one place an admin's code runs in members' sessions, with sudo unasked (`docs/security.md:291-293`), and a recipe must not become a second.
- It is scanned on export and on import.

**(d) Home configuration files.** Hooks, MCP commands, `apiKeyHelper`, shell rc files, `core.sshCommand`, `credential.helper`, `includeIf` and permission allow lists run code or approve tools in every later session with the member's logins. `config push` already lets a member put such files in their own home. Its guards: caller's own home, Launch (`internal/sshd/config.go:52`); path confined to the agent directory, no duplicates (`internal/memberhome/config.go:596-603`); writes through a home root that follows no symlink (`:70-71`, `:473-476`); regular files, mode checked (`:605-607`); 64 MiB and 2000 files a request (`:29-33`, `:577-579`, `:608-614`); credential names, runtime paths and the scan (`:615-627`); every destination checked before the first write (`:571-572`, `:639-641`); identical skipped, different refused without `--overwrite` (`:672-680`); nothing deleted, `--dry-run`, one line per file (`docs/environment-home.md:259-287`). It does not inspect what a file does. Recommendation: import of home configuration calls `ConfigImport` and nothing else, member-initiated, without overwrite by default; and the first version's allow list (section 2d) keeps settings, MCP, git and shell files out of the artefact.

**(e) Parsing.**

| Threat | Rule |
| --- | --- |
| Traversal, absolute paths, `..`, NUL | Reuse `configPath` / `relPath` (`internal/memberhome/config.go:803-830`); write through the home root |
| Symlinks, hard links, devices, FIFOs | The format carries regular file bytes only; any other entry type refuses the whole import |
| Size bombs | No compression inside the format, or a cap on expanded bytes before parsing; reuse 64 MiB / 2000 files; count caps for notes and preferences |
| Duplicate keys or paths | Refuse; `ConfigImport` refuses a duplicate path (`:600-603`). The format needs a reader that refuses duplicate keys (not verified which the design picks) |
| Version confusion | An unknown or missing `version`, or an unknown section, refuses the whole file |
| Partial import | Validate all, show the plan, then write; report per item (`docs/environment-home.md:295-298`) |
| Idempotency | Notes dedupe by text; an existing preference text is a conflict (`internal/preference/preference.go:191-192`); identical files skip |
| Stale file | Show export date and source in the preview; never delete or replace on a file's word |
| Member, session, workspace ids | Never resolved against this server; shown as text |

## 5. Who may export what

**Today's promise.** `docs/privacy.md:672-693` covers deleting: the administrator owns the data directory; `cloudfield member remove` removes the environment, the member record and the home. `docs/privacy.md` makes no access or export promise (`grep -n -i 'export\|portab'` finds one unrelated line, `:452`).

**Keep "portable export" separate from "everything about me".** A data-subject answer includes transcripts and conversation logs (`docs/install.md:1353`), messages (`docs/privacy.md:455-458`), sessions, evidence, the assistant's transcript and session files (`docs/privacy.md:465-471`), audit entries and the home with its logins. That is gigabytes, full of other members' words and of credentials: exactly what the compact file must never hold. The two have opposite content rules, sizes and audiences, and calling the compact file "your data" would be a false statement in a privacy policy. The docs name it "portable export", list what it leaves out, and say a full copy is the server administrator's task, as deletion already is (`docs/privacy.md:678-686`).

**Admin export of another member.** Not in the first version. If ever added: never preferences (admins cannot read them through Cloudfield, `docs/privacy.md:556-557`), never the home (item 2 at the top); at most what the admin already reads, notes of workspaces they administer.

**Offboarding.** `member.remove` is super admin only and deletes the member's preferences in the same transaction, with tombstones so a restored database does not bring them back (`internal/sshd/admin.go:188`, `internal/preference/preference.go:296-313`, `docs/privacy.md:589-590`). After removal there is nothing to export, by design; notes attributed to the member stay (`docs/privacy.md:540-541`). The member exports before removal and the removal docs say so. No "export on removal".

**Notes in workspaces the member no longer reaches.** The visibility code drops notes of unreachable workspaces, of sessions with an unreachable extra workspace, and of deleted sessions (`internal/store/memory.go:136-142`, `internal/memory/memory.go:535-561`). A query "author is me" straight from the table returns all three and leaks around workspace access. The export reads notes only through `Service.Search` / `Show` as the caller, per reachable workspace, and says nothing about the rest: an unreachable workspace must look as if it never existed (`docs/teams.md:455-464`).

**Other members' names.** A note carries its author's and pinner's display names (`internal/store/memory.go:120-123`). Limit the export to notes the member wrote or pinned for themselves.

## 6. Audit

- **Activity / timeline**: workspace events, read with View (`internal/sshd/timeline.go:17`). Memory changes are `memory.change` events with action, note id and actor, never text (`internal/events/event.go:614-621`, `internal/memory/memory.go:563-572`).
- **Audit history**: written by the dispatcher after each call, refused ones included (`internal/sshd/control.go:322-336`): every write by a connector or the assistant, and the `auditedMethods` whoever calls (`internal/sshd/audit.go:48-66`, `:105-139`). Parameters are never stored (`:107-108`, `docs/connectors.md:1125-1128`). Each member keeps their newest 10,000 call and 10,000 security entries (`internal/store/audit.go:13-18`).

What export and import record: both methods join `auditedMethods` and call `noteChange`, so dashboard and CLI calls are recorded and kept among security entries. The entry has who, whose data (the same member in version one), how it arrived, outcome, and the file digest as target. Sections, counts and bytes need new columns (item 7 at the top) or are left out. Never content, never home paths. Imported notes raise their ordinary `memory.change` events, attributed to the importer; imported preferences raise no workspace event, since Activity is the workspace's and preferences are private.

Who sees it: the member and super admins (`internal/sshd/audit.go:251-254`). The entry names no workspace, so a workspace-owning admin does not (`:255-259`).

Notifying a member when an admin exports their data: required if that feature ever exists, because a member's audit view holds only their own calls (`audit.go:254`) and the admin's entry would be invisible to them. One more reason to leave admin export out.

## 7. Transport and storage

- Precedent: `home.download` returns bytes in the RPC result and writes nothing on the server (`internal/sshd/home.go:96-100`). The export does the same: built from the stores, sent to the member's CLI or browser, never written under the data directory, so nothing to expire and nothing in backups (`docs/install.md:1365-1379`). A hard size cap, since the result is held in memory.
- Never written into the member's home: every session they launch mounts it (`docs/security.md:153`).
- Not available to sessions, connectors or the assistant (section 1). Both gateways dispatch the same methods with the same checks (`docs/local-gateway.md:1214-1217`).

What the docs warn, in `docs/privacy.md` and beside the command:

- The file on your computer is outside Cloudfield: no access control, no audit, no deletion. Forgetting a preference later does not reach a copy; the export joins the list at `docs/privacy.md:571-582`.
- It holds your preferences in plain text, which nobody else can read on the server.
- "0 findings" means the scanner's rules found nothing, not that the file is safe to publish.
- Never run the export in a session or the environment terminal: it needs a CLI login there, which every session could use as you (`docs/security.md:793-795`).
- Import only a file you made. An imported recipe is a script: read it before you run it.

## Threat table

| Asset | Threat | Existing control | Gap | Recommended control |
| --- | --- | --- | --- | --- |
| Preferences | A session, connector or the assistant obtains them through an export tool | `internal/sshd/preference.go:85`; `internal/coord/socket.go:584-594`; `internal/assistant/tools/tools.go:232-238` | One table entry would expose a new method | Member in person only; absent from all three tables; a test per table |
| Preferences | A session uses the owner's CLI login found in the home | Docs warning `docs/security.md:327-331` | Exists for `preference.list`; export returns all at once | Same warning; not solvable in this feature |
| Preferences | Admin reads a member's through "admin export" | No cross-member method | The feature would create one | No admin export of preferences, ever |
| Preferences | Exported copy survives a forget | Tombstones cover the database `docs/privacy.md:563-570` | File is out of reach | Document; no server-side copy |
| Notes | Export leaks notes of workspaces the member lost | `internal/memory/memory.go:535-561`; `internal/store/memory.go:136-142` | A direct "author is me" query bypasses it | Read through the service as the caller |
| Notes | Imported note steers sessions through a pin | Only members pin `docs/security.md:1265-1267`; frame `internal/coordhooks/guide.go:110-112` | Import could set pins | Never pin on import |
| Notes | Forged author or pinner | Author is the caller `internal/memory/memory.go:109-111` | A lower-level insert would trust the file | `Service.Add` only; ids re-minted |
| Notes | Flooding | 20 a session for agents `internal/memory/memory.go:112-124` | None for members | Count cap per import |
| Home config | Secret under an unknown name is exported | Deny lists `internal/profile/profile.go:51-57`, `internal/memberhome/home.go:60-70` | Unknown names pass `docs/security.md:981-983` | Allow list; unlisted paths not opened |
| Home config | Secret inside an allowed file | `internal/secretscan/secretscan.go:35-61` | 14 of 32 synthetic cases missed | Secret-bearing file kinds off the allow list; leave out on a hit; show the list first |
| Home config | Imported hook, MCP command or git setting runs with the member's logins | `internal/memberhome/config.go:576-699` | Checks bytes, not behaviour | Member-initiated; no overwrite by default; executable-config files not in the artefact |
| Environment | Hostile recipe runs with sudo, the home, the gh token and the signing agent | None; no recipe exists | New | Cloudfield never runs it; the member does, in their terminal; no admin push |
| Workspace secrets | A secret typed as a plain variable or into the setup script is exported | Secrets stored apart `internal/secretstore/secretstore.go:1-2` | Plain values are not scanned | Workspace environment out by default; if in, admin only, scanned |
| Logins, gh token, signing key, Linear key | Included by accident | Outside the home, or locked by name `docs/install.md:1354-1358`, `internal/memberhome/home.go:60-70` | A whole-home export would take the gh token and default logins | Allow list; fixed "never included" list in the manifest |
| The file | Corrupted or truncated | None | New | Per-item SHA-256 and a manifest digest; refuse on mismatch |
| The file | Claimed to come from a trusted server | None | No trust anchor between servers | No signature; all content untrusted |
| Importing server | Traversal, links, bombs, duplicates, unknown version | `internal/memberhome/config.go:29-33`, `:596-614`, `:803-830` | Covers config files only | Strict reader; any structural fault refuses the whole file |
| Record | Export or import leaves no trace | `internal/sshd/audit.go:48-66` | New methods unlisted; no count fields | Add to `auditedMethods`; digest as target |
| Server | The file lingers in the data directory or a home | `home.download` writes nothing `internal/sshd/home.go:96-100` | New | Send only; never into a home |

## Non-negotiable design rules

1. **Export and import are served to the member in person only**: never on the session socket, the MCP bridge, a connector or the assistant's tool socket. Fact: those are the callers `docs/privacy.md:556-557` names, each with its own method table (`internal/coord/socket.go:584-594`, `internal/sshd/connector_scope.go:39-102`, `internal/assistant/tools/tools.go:232-238`).
2. **A member exports only their own data. No admin export in version one, and never of preferences or a home.** Fact: no cross-member read exists for either (`internal/sshd/home.go:25-27`, `internal/sshd/preference.go:13-14`).
3. **Notes are read through the memory service as the caller**, never by author from the table. Fact: `internal/memory/memory.go:535-561`, `internal/store/memory.go:136-142`.
4. **Home files enter by allow list; unlisted paths are not opened.** Fact: both existing lists are deny lists (`docs/security.md:981-983`).
5. **Everything is scanned; a hit leaves the item out and is reported; nothing is redacted; no override.** Fact: `config push` today (`docs/environment-home.md:280-281`); the scanner misses whole classes (section 2a).
6. **The manifest lists what is in, what was left out and why, and what is never in.** It claims "no findings by these rules", never "no secrets".
7. **Digest, no signature.** Fact: the server holds no key whose meaning covers a data file (`docs/security.md:628-634`, `:1286-1292`).
8. **Import is the member's own bulk add through the existing services**: `memory.Service.Add`, `preference.Service.Add`, `memberhome.ConfigImport`. The importer becomes author; ids are re-minted; nothing is pinned, overwritten or deleted by default; every text is shown first.
9. **Cloudfield never executes an imported recipe**, anywhere, for anyone. Fact: passwordless sudo beside the member's logins (`docs/environments.md:35-37`, `docs/security.md:636-643`).
10. **An unknown version or any structural fault refuses the whole file.**
11. **The file is sent to the member and never stored on the server or in a home.** Fact: every session mounts the home (`docs/security.md:153`).
12. **Export and import are audited whoever calls them, with the digest and no content.** Fact: `internal/sshd/audit.go:48-66`, `internal/store/audit.go:36-48`.
13. **The docs call it a portable export, not a copy of your data**, and say what it leaves out.

## Not verified

- The exact paths each agent uses for instructions, commands, skills and its own memory, and so the concrete allow list.
- How to hash the gitleaks rule set stably for the manifest.
- Whether the dashboard can deliver a download without holding the whole result in memory.
- Whether the CLI should export preferences at all: no CLI command reads them today (`MethodPreference*` appears only in `internal/localgw/backend.go`, `internal/sshd/preference.go`, `internal/protocol/preference.go`), and "only from the dashboard" cannot be enforced against a CLI login on the same device (`docs/security.md:332-335`).
- The probe is one run over 32 synthetic strings: classes missed, not rates.
