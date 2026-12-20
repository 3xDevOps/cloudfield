# Fact check: docs/plans/2026-12-03-export.md

Checked 2026-12-03 against the repository at `6f177c29b` plus the uncommitted
plan and research files, the four E reports, and the primary URLs in E3,
re-fetched. Every code and docs line below was opened for this check, not
taken from the E reports. The E4 secret-scanner probe was not re-run.

## Wrong, unsupported or imprecise

| # | Plan claim (line) | Source checked | Verdict | Correction |
| --- | --- | --- | --- | --- |
| 1 | Budget: "worst case of the default sections is about 100 KB of preferences plus about 1.2 KB a note" (228-229) | `internal/protocol/memory.go:40-43`, `internal/store/memory.go:52-53`; E1 §1 | **wrong** | 1.2 KB is the *typical* note. The worst case is a 1024-byte body, 20 cited files of 512 bytes and a 120-byte title, about 11.5 KB a note (E1 §1). With the proposed 500-note cap, the worst case is about 5.6 MB before JSON escaping, which is over the 4 MiB budget. Preferences are 500 *characters* (`migrate.go:2258` uses `length()`), so 200 × 500 can be up to about 400 KB in UTF-8, not 100 KB. |
| 2 | "4 MiB limit" fits the transport; import is a button on Settings → Memory (66, 228, 309-313) | `internal/protocol/protocol.go:33` (`MaxLineBytes` = 96 MiB), `internal/protocol/client.go:80-93`, `internal/webgate/api.go:20,35-49`, `internal/localgw/local.go:195` | **imprecise (gap)** | Over SSH, a 4 MiB result or request fits: each NDJSON line may be 96 MiB, and even sixfold JSON escaping is about 24 MiB. From the dashboard, every `/api/v1/{method}` request body is capped at `webgate.MaxRequestBody` = 1 MiB unless the method is listed in `requestBodyLimit` (`api.go:35-49`). As planned, a dashboard import of a file over about 1 MiB is refused. The plan does not mention it. |
| 3 | "today's `config push` rules would take 852 files, 8.7 MB of vendored plugins" (117) | E2 B3 table; `scripts/E2/home_config.py:39-42,137-149`; E4 item 6 | **imprecise** | 852 files and 8.7 MB is the whole set. Plugins are 832 files and 7.9 MB, telemetry 3 files and 0.8 MB. Of the 852, 3 are dotfiles (`~/.gitconfig`, `~/.config/gh/config.yml`, `~/.ssh/aether_signing.pub`) that `config push` never reaches (it writes only inside an agent directory, `internal/memberhome/config.go:576`). So `config push` would take 849 files. |
| 4 | Hand-written agent files: "17 files, 30 KB in the measured home" (117) | `scripts/E2/home_config.py:39-42`; E2 B3; E1 §4; `mock/index.html` | **imprecise** | The 17 files (29,663 B) are everything E2's script kept apart from plugins and telemetry: `~/.claude` root files including `settings.json`, 2 `~/.omp` files, and the 3 dotfiles above. Except for skills, the plan's own section keeps all of these out (row 120 never includes `settings.json` or `.gitconfig`). The measured skills alone are 2 files, 14,448 B (E2 B3). E1 counts hand-written configuration as 11 files, 26 KiB, and the mock shows "6 files, 14 KB". These three figures need to be reconciled. |
| 5 | "The saved image: 2.6 GiB on disk; over 950 MB compressed" (145), in a table headed as measured (141) | E2 C row 1, E2 B1 | **unsupported** | E2 says "not measured (no Docker)". 950 MB is the current `:latest` layers (697 MB) plus the diff (254 MB). The image's real base is `v0.7.0-alpha.6` at 552.5 MB, which gives about 806 MB on E2's own method. `docker save` writes uncompressed layer tars, so "compressed" is not a `docker save` size either. 2.6 GiB is confirmed (`du` 2,721,532 KiB). |
| 6 | "caches (14.3 GB measured)" (189) | E2 B3: `~/.cache` 14,274,924 KiB | **wrong unit** | 14,274,924 KiB is 14.6 GB, or 13.6 GiB. 14.3 is the KiB count read as GB. E2 has the same error. |
| 7 | "86 files, 220 KB" agent memory (35, 118) | E2 B3: 224,834 B; E1 §4: 220 KiB | **imprecise** | 224,834 B is 225 KB, or 219.6 KiB. The count is consistent. The E reports disagree on the number of project directories: E1 says 5, E2 says 2. |
| 8 | Agents' memory files "are mostly that" (memories about the account and the server's environment) (35) | E1 §4, E2 B3 (sizes only; the contents were not read, by rule) | **unsupported** | Neither report classifies what the files hold. Only counts and sizes were measured. |
| 9 | "A setup script the member owns: 1.2 KB here" (149), in the measured table | E2 B5 | **imprecise** | E2: "about 1.2 KB … Not built; the sum of the measured parts". It is an estimate, not a measurement. |
| 10 | "A session can already write the home and so the recipe, as it can write `~/.local/bin` today (`docs/security.md:554-555`)" (184-185) | `docs/security.md:554-565` | **imprecise** | Lines 554-555 say sessions share the home, so code one session plants runs in the next. `~/.local/bin` is at `:562-565`. `:560-561` says Isolated sessions do not write to the home, so "a session can write the home" holds only for sessions that are not Isolated. |
| 11 | Recipe runs "with no egress control (`docs/environments.md:35-37`, E4 §4c)" (179) | `docs/environments.md:35-37`, `:739-741`; `docs/security.md:1486-1488` | **imprecise citation** | `environments.md:35-37` supports only passwordless sudo. Environment terminals bypassing egress control is at `docs/environments.md:739-741` and `docs/security.md:1486-1488`. |
| 12 | "The docs promise Cloudfield never reads it (`docs/memory.md:132-134`)" (118) | `docs/memory.md:132-135`, `docs/assistant.md:663-664` | **imprecise** | The doc says *team memory* never reads an agent's own memory. Elsewhere Cloudfield does read `~/.claude`: `config ls/cat/push` operate on it, though `projects/` is ignored. Say "team memory and the assistant never read it". |
| 13 | Several machines: "a host has no database, the home is one copy served from the primary, and saved environments are copied to a host on first use (`multi-machine.md:688-695`, decision 2 there)" (318-321) | `docs/plans/2026-11-27-multi-machine.md:690,695,696,1196-1204` | **imprecise (off by one)** | No database is at 690 and copy on first use at 695 (checked against a digest the primary holds). The home is at 696, outside the cited range. Decision 2 ("one member home served from the primary") is confirmed. |
| 14 | Prior art: "Codex, Devin, Claude Code cloud sessions, Jules and Copilot keep a setup script and rebuild the image from it" (336); "Every coding-agent product read keeps a script as the artefact and treats the built image as a cache" (151-152) | Fetched the Copilot customize-environment page, E3 §2.6 | **imprecise** | Copilot's setup steps "will be run" each time Copilot starts work. The page describes no image or snapshot. E3 also names Cursor as the exception, where a person can hold a snapshot id with no recipe. Codex (12 h cache), Devin (build on save and about every 24 h), Claude Code (filesystem snapshot reused) and Jules (snapshot on success) are confirmed. |
| 15 | "`pip freeze` records everything installed and breaks elsewhere" (337) | Fetched pip.pypa.io pip_freeze | **unsupported by the cited source** | The pip page says it outputs "installed packages in requirements format" and its example installs that output into another environment. It does not say it breaks elsewhere. The "not usually cross platform" warning is conda's, about explicit specs and plain `conda env export`. |
| 16 | "VS Code asks for trust before a dev container builds" (341) | Fetched code.visualstudio.com/docs/devcontainers/containers | **imprecise** | A local folder is trusted "before the window reloads", but **Open Folder in Container** "will ask for trust after the window reloads". The page does not order the prompt against the build. The Codespaces quote "run arbitrary scripts" is confirmed. |
| 17 | "Coding agents keep memory as plain markdown with no export command" (338) | E3 §1.2; fetched code.claude.com/docs/en/memory | **imprecise** | True for Claude Code, Gemini CLI and AGENTS.md. Copilot Memory is a server-side store with an admin export (E3), and Codex memories are generated files. |
| 18 | "Letta's agent file … never shipped schema migration" (339) | Fetched agent-file README and docs.letta.com | **imprecise** | The README roadmap item "Migration support between schema changes" is unchecked. "Never shipped" is an inference from that. The removed routes are confirmed word for word, and so are the contents (tools with source, history, model settings). |
| 19 | Not established: "Whether Claude Code names its memory directory after the working directory" (368-371) | Fetched code.claude.com/docs/en/memory | **imprecise** | The vendor docs say: "The `<project>` path is derived from the git repository … Outside a git repo, the project root is used instead." Because every checkout is `/workspace` (`docs/environments.md:641`), sharing is likely but still unverified. The question is answered more than the plan says. |
| 20 | Evidence link `research/2026-12-03-export/README.md` (14) | `ls research/2026-12-03-export/` | **wrong (broken link)** | There is no README.md in that directory. |
| 21 | "Settings → Memory is in the group *You* under 'Your account'" (22-23) | `web/src/routes/settings/registry.ts:34`, `web/src/routes/settings/memory.tsx:187` | **imprecise (minor)** | Group `You` and "Private preferences the assistant uses." are confirmed. `scope="Your account"` labels the Assistant switch section, not the page. |
| 22 | "Both existing path lists are deny lists that pass a credential under an unknown name (`docs/security.md:981-983`)" (128-130) | `docs/security.md:979-984`; `internal/profile/scan.go`, `internal/memberhome/home.go:50-70` | **imprecise citation** | The cited lines describe only the Files lock. The claim holds for both lists (see the code), but the doc line covers one. |

## Confirmed

| Claim (plan line) | Source checked | Verdict |
| --- | --- | --- |
| `terminal.exec` limit is 10 minutes, `protocol.go:121` (162) | `internal/protocol/protocol.go:121` `TerminalExecTimeout = 10 * time.Minute`; `internal/scheduler/terminal_exec.go:46-66` starts the terminal if needed | confirmed |
| `home.download` returns bytes in the RPC result, `home.go:96-100` (233) | `internal/sshd/home.go:96-101` returns `HomeDownloadResult{Content, Size}` | confirmed |
| The store returns the existing note for the same text, ignoring case and whitespace (251-252) | `internal/store/memory.go:214-220` (hash of lowercased, whitespace-collapsed body), `:360-399` (`ON CONFLICT DO NOTHING`, reads the existing live note; refuses with a conflict if it is a session's the caller cannot see) | confirmed (with the unseen-session refusal) |
| Members have no count limit; agents 20 a session (115, 257) | `internal/memory/memory.go:112-123` (only when `run != nil`), `internal/protocol/memory.go:43` | confirmed |
| `memory.add` cannot store an outcome note (116) | `internal/memory/memory.go:186-194` `checkNote` | confirmed |
| Outcome notes are rewritten by later reports (116) | `internal/store/memory.go:988-991` | confirmed |
| Preferences: at most 200, 500 characters (113) | `internal/store/preference.go:14-15`, `internal/preference/preference.go:25-26`, `internal/store/migrate.go:2258` | confirmed |
| Removal deletes preferences in the same transaction, `privacy.md:589-590` (283) | `docs/privacy.md:589-590`; `internal/preference/preference.go:296-313` | confirmed |
| `config push`: identical skipped, different refused without `--overwrite`, nothing deleted (262-263) | `internal/memberhome/config.go:672-680` (Excluded "identical" / "differs") | confirmed |
| `cloudfield env reset` needs `--yes` without a terminal (102) | `cmd/aether/env.go:53-56` | confirmed |
| `preference.*` refuses a connector (272) | `internal/sshd/preference.go:80-87` | confirmed |
| Only you read preferences, `privacy.md:556-557` (276) | `docs/privacy.md:556-558` | confirmed |
| Member and super admins see the audit entry, `audit.go:251-254` (289) | `internal/sshd/audit.go:251-254` (non-`ServerAdmin` is limited to own entries plus owned workspaces); `internal/permissions/permissions.go:175-176` (`ServerAdmin` = super_admin) | confirmed (an entry with no workspace is not shown to workspace admins) |
| `docs/security.md:327-331` CLI login in the home acts as the member (297-298) | opened | confirmed |
| `docs/install.md:1365-1374` backup omits Docker-saved environments (175, 390) | opened; only `session-runtime vm` image paths are listed | confirmed |
| `docs/environment-home.md:15-17` home survives save and reset (157) | opened | confirmed |
| `docs/environment-home.md:280-281` scanner hit left out, no override (134) | opened | confirmed |
| `docs/privacy.md:678-686` administrator owns deletion (295) | opened | confirmed |
| `docs/privacy.md:518`, `docs/security.md:1081` outdated; `docs/memory.md:14-19` (383-385) | opened all three | confirmed |
| `--me` limits briefs, not readers (24-25) | `docs/memory.md:92-95`; `internal/store/memory.go:30-37` | confirmed |
| No digest, size, save time or base recorded; label `aether.previous-image` (26-28, 170) | `internal/store/sqlite.go:780-785`, `internal/scheduler/environment_image.go:100-103`, `environment_save.go:71` | confirmed |
| No image load path (145) | grep: `SaveImage` at `internal/runtime/docker_image.go:95`, no load function | confirmed |
| gitleaks 8.30.1 (85, 203) | `go.mod:33` | confirmed |
| Scanner `memory.add` uses (131) | `internal/memory/memory.go:100-103` `secretscan.Scan` | confirmed |
| `memory.Service.Add`, `preference.Service.Add`, `memberhome.ConfigImport` exist (248-249) | `internal/memory/memory.go:74`, `internal/preference/preference.go:182`, `internal/memberhome/config.go:576` | confirmed |
| `telemetry/` and installed plugin trees are not ignored: 835 files, 8.7 MB (386-388) | `internal/profile/scan.go:20-55`; 832+3 files, 7,879,778+800,006 B in E2 | confirmed |
| Workspace env readable by every member, written by admins (122) | `internal/sshd/environment.go:19-20`; `cmd/aether/workspace_env.go:17` | confirmed |
| `cloudfield memory ls` exists (115, 279) | `cmd/aether/memory.go:86` | confirmed |
| Preferences: the assistant reads them as the member's own words (259) | `internal/ops/preference.go:28-29` | confirmed |
| `memory.change` events exist (290) | `internal/events/event.go:94-97` | confirmed |
| Multi-machine decision 2: one home from the primary (321) | `docs/plans/2026-11-27-multi-machine.md:1196-1204` | confirmed |
| Measurements matching E2: 254 MB tar.gz, 34,227 paths; 42 B package list; 80 B tag; 140 MB downloads; 278 MB unowned tool; 1 of 3 tools; 8-week-old base; 2.6 GiB | E2 B1-B5, C | confirmed (one member, one image, as the plan says at 141, 373) |
| "14 of 32 synthetic secrets missed, tokens in git URLs among them" (120) | E4 §2a (probe not re-run) | matches E4 |
| Prior art: conda `--from-history`; `brew bundle dump` (and no lock) | fetched conda manage-environments, docs.brew.sh | confirmed |
| Letta routes removed; contents | fetched docs.letta.com, agent-file README | confirmed |
| Claude memory import is pasted text, a model extracts, "experimental"; merge of imports not documented | fetched support.claude.com 12123587 | confirmed |
| Codespaces "Dotfiles have the ability to run arbitrary scripts" | fetched | confirmed |
| MSR 2023: 124,230 repositories, 73.6% "leak potentially sensitive information" | fetched abstract page | confirmed ("potentially") |
| ChatGPT (email or SMS, link expires 24 h), Takeout (email link, about 7 days, 5 downloads), GitHub (email link, 7 days) | fetched all three | confirmed |
| Codex cache 12 h, Devin blueprint to snapshot about every 24 h, Claude Code snapshot reuse, Jules snapshot on success | fetched all four | confirmed |

## Internal consistency

- 852 vs 835 files: consistent. 852 is the whole allow-list set, 835 is plugins plus telemetry. Row 117 conflates them (item 3).
- 254 MB vs 950 MB: different things (diff vs image). 950 MB is unsupported (item 5).
- 220 KB vs 224,834 B: same data, mixed units (item 7).
- 17 files / 30 KB vs E1's 11 files / 26 KiB vs the mock's 6 files / 14 KB: not reconciled (item 4).
- The console example "Import 39 items" adds 10 + 18 + 11 = 39. "added 10 preferences, 29 notes" matches. The plan states the numbers are invented.
- Proposals (`cloudfield export/import`, `env apply`, `env draft`, `~/.aether/environment.sh`, the standard-image label, the 500-note cap, the audit entries) are worded as proposals. None is presented as existing behaviour.
- The 4 MiB budget conflicts with the 500-note cap at the worst case (item 1).

## Privacy scan

Patterns searched in the plan, E1-E4, `scripts/E2/*` and `mock/*`: email addresses, `mem-`/`run-`/`note-`/`con-`/`mis-` ids, `ghp_`/`gho_`/`sk-`/`xox`/`AKIA`/private-key blocks/JWTs, IPv4 addresses and private host suffixes, base64-like strings of 40 or more characters, personal names, `/root` and home paths.

| Hit | File:line | Must remove before a public push? |
| --- | --- | --- |
| No email, member id, run id, token or key | none | none |
| `gho_` as a word (a probe category, no value) | `E4-security-privacy.md:94` | no |
| `13.148.923.383` | `mock/icons.js:27` | no: SVG path numbers, not an address |
| "Alice" | `mock/index.html:49` | no: the public docs use it (`docs/memory.md:118`) |
| `3xdevops/aether-standard` registry repository | `scripts/E2/03-registry.sh:7`, `04:6`, `05:9`, `E2:132` | no: public image (`internal/server/server.go:62`) |
| `/root/...` paths, `/root/.claude/projects` | `scripts/E2/09-compress.sh:19`, `E2:272,278,480` | no: `/root` is the documented home of every member (`docs/environments.md:35`) |
| Live server's shared home filesystem: its size and total use | `E2-environment.md:291` | **should remove**: describes the live server and other members' aggregate usage, beyond "this session's own home" |
| Session owner's home inventory: "4 SDK directories, `~/.gradle`", "two cloud CLI directories (43 files)", `~/.docker` 158 files, "one key directory", shell history size, `~/.ssh/aether_signing.pub` | `E2-environment.md:301,306,342` | review: counts only, no contents. The SDK and cloud-CLI hints plus exact sizes describe the owner's private toolset. Consider dropping them. |
| Exact sizes that fingerprint the withheld tools: a large apt package from a third-party repository, a zip-installed CLI, an installer zip | `E2-environment.md:224-225,240,253,366-367` | review: the report withholds the names, but these sizes, paths and install routes identify the tools. Round them or drop the paths if the names are meant to stay private. |
| Owner activity timestamps: apt installs (a time of day), `/etc/group` change (a date) | `E2-environment.md:171,458` | low; consider dropping |
| Real note or preference text | none found. The mock and plan texts are generic invented examples | none |
