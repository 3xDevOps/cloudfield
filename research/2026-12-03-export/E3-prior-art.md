# E3 - Prior art for a compact per-member export (memories + custom environment)

Research date: 2026-12-03. Every claim cites the URL that was fetched on that date. Pages were read through a fetch tool that returns extracts, so wording in quotes is short and exact, and everything else is paraphrase of the fetched page. "Not verified" marks what could not be read at a primary source. Where a documented URL redirected to another host, the URL that answered is the one cited and the redirect is noted.

Two terms used throughout:

- **Recipe**: a small text artefact a machine replays to rebuild state (script, package list, Dockerfile, YAML).
- **Snapshot**: a stored copy of the resulting disk state (image, VM disk).

## Findings that should shape the design

1. **Every coding-agent product that has an "environment" keeps a recipe as the thing a person owns and a snapshot only as a cache built from it.** The snapshot is never the portable artefact; none of the six products read offers a snapshot download (section 2.6).
2. **An export of user-declared intent survives time; an export of detected full state does not.** conda says so in its own docs (`--from-history`), apt keeps the manual/auto mark for the same reason, and Homebrew refuses to pin at all (section 2.3).
3. **Plain markdown or JSON Lines, one entry per note, is what the memory tools that stayed portable use.** The one named portable agent format, Letta's `.af`, lost its import/export routes in the current product (section 1.3).
4. **Nobody merges on import well.** ChatGPT has no import; Claude's import is paste-text through a model and documented as experimental; `.af` import creates a copy. A deterministic rule (stable id, skip identical, keep both on conflict) would be better than any prior art found (section 1).
5. **Secrets: the working pattern is exclude-by-construction plus a scan that warns, never the scan alone.** Letta nulls secret values; chezmoi keeps secrets out of the source and warns on add; a study of 124,230 public dotfiles repositories found 73.6% leaking sensitive data (section 3d).
6. **An imported environment recipe is code.** Every tool that runs one either asks for trust first (VS Code, Claude Code external imports) or documents that it runs arbitrary code (Codespaces dotfiles). None runs it silently with elevated rights across a trust boundary (section 3c).
7. **Small exports are synchronous downloads; the email-a-link-later job exists because archives are large.** A kilobyte-sized export needs no job queue, no expiring link and no split archives (section 1.4).

## Part 1 - Memory export and import

### 1.1 Chat assistants

| Product | What is exported | Format | Import | Merge / duplicates | Excluded / limits |
|---|---|---|---|---|---|
| ChatGPT account export | "your chat history and other relevant account data"; conversations as JSON plus other data as CSV or other formats; an `index.html` viewer (older exports: `chat.html`) | ZIP | None for memories | n/a | Page does not say whether saved memories are in the ZIP. Delivery by email or SMS, "can take up to 7 days", link "expires 24 hours after you receive it" |
| ChatGPT memory | Saved memories are viewed and deleted in settings; "stored separately from chat history" | none documented | None | n/a | "Sensitive information can appear in Memory if you share it" |
| Claude memory | Text of memory topics, shown under Settings, or by asking Claude to "Write out your memories of me verbatim" | Plain text a person saves to a file | Yes: paste text exported from another assistant, "Add to memory"; Claude "extracts key information" into individual entries | Not documented for import. A background review "merges duplicates" and moves outdated lines under a History heading, kept up to 30 days | Import is "experimental"; non-work personal details may not be kept |
| Claude account export | Conversations, account user data, voice recordings, recaps, a list of artifacts with links | ZIP (large exports split over several ZIPs) | No: exported data "can't be imported into another personal Claude account" | n/a | Uploaded originals and artifact contents excluded; memory is not listed among the contents |

Sources:

- ChatGPT export: https://help.openai.com/en/articles/7260999-how-do-i-export-my-chatgpt-history-and-data
- ChatGPT memory: https://help.openai.com/en/articles/8590148-memory-faq
- ChatGPT transfer between accounts: uploading `conversations.json` to a new chat is the only path; it does not "Transfer custom instructions, memories, GPTs, or other account settings", and "ChatGPT does not support fully merging accounts". https://help.openai.com/en/articles/9106926-transfer-exported-conversations-between-chatgpt-accounts
- Claude memory import/export: https://support.claude.com/en/articles/12123587-importing-and-exporting-your-memory-from-claude
- Claude memory model, admin limits ("Owners can't view or edit a user's individual memories"), reset semantics: https://support.claude.com/en/articles/11817273-using-claude-s-chat-search-and-memory-to-build-on-previous-context
- Claude account export, including who may export: individuals may; on Team and Enterprise a member may export their own data only after an owner turns on "Allow members to export their own data"; the primary owner exports the organization. Link "will expire 24 hours after it's created, and it may work only once". https://support.claude.com/en/articles/9450526-how-can-i-export-my-claude-data

Whether the ChatGPT ZIP contains a memories file: **not verified**; the official page is silent and only third-party pages describe the file list.

Lessons:

- The two largest assistants keep "account data export" (a compliance takeout) separate from "memory you can carry". Neither takeout is importable. The owner's request is the second kind.
- Claude's memory export format is the memory text itself. That works because each memory is already a short readable note.
- Import through a model is lossy by the vendor's own admission. A structured import does not need to be.

### 1.2 Coding agents

| Tool | Where memory lives | Form | Portability stated by the vendor |
|---|---|---|---|
| Claude Code instructions | `~/.claude/CLAUDE.md` (user), `./CLAUDE.md` (project), `./CLAUDE.local.md` (personal, gitignored), managed policy at `/etc/claude-code/CLAUDE.md` on Linux | Markdown | Project file travels with the repository; user file "Lives on your machine, not in the repo" |
| Claude Code auto memory | `~/.claude/projects/<project>/memory/`, with a `MEMORY.md` index (first 200 lines or 25KB loaded at start) and topic files; `<project>` derived from the git repository | "plain markdown you can edit or delete at any time" | "Auto memory is machine-local... Files are not shared across machines or cloud environments." Location can be moved with `autoMemoryDirectory` |
| Codex instructions | `~/.codex/AGENTS.md` (or `AGENTS.override.md`), then one file per directory from the project root down; combined cap `project_doc_max_bytes`, "32 KiB by default"; home moves with `CODEX_HOME` | Markdown | Files; nothing further stated |
| Codex memories | `$CODEX_HOME/memories_v2/` (older stores `memories/`), off by default | Generated files | No export feature. Secrets are redacted from generated fields, yet the docs say to review memory files before sharing the Codex home |
| Cursor rules | `.cursor/rules/*.mdc`, "version-controlled"; user rules global; team rules from a dashboard; `AGENTS.md` | Markdown with front matter | Project rules travel by git. The fetched page has no Memories section |
| Windsurf | Rules in `.devin/rules/*.md`, `~/.devin/global_rules.md`, `AGENTS.md`, `AGENTS.local.md` | Markdown | Auto-generated memories: **not verified** (the documented URL redirected to a page that does not mention them) |
| GitHub Copilot Memory | Server-side: repository-level facts shared with collaborators, user-level preferences that follow the user | Opaque store | Members review and delete their own. Export exists only for Business and Enterprise administrators, who "can export or delete user-level preferences for their members". Default expiry "90 days" |
| Gemini CLI | `~/.gemini/GEMINI.md` (global), project `GEMINI.md` files, a per-project private memory folder | Markdown, edited by the agent with `write_file` / `replace` | Files; `@file.md` imports |

Sources:

- Claude Code memory: https://code.claude.com/docs/en/memory
- Claude Code, what reaches a cloud session: https://code.claude.com/docs/en/cloud-environments.md
- Codex AGENTS.md (redirected from developers.openai.com): https://learn.chatgpt.com/docs/agent-configuration/agents-md
- Codex memories (redirected from developers.openai.com): https://learn.chatgpt.com/docs/customization/memories?surface=app
- Cursor rules (cursor.com/docs/context/rules and /memories both redirected here; the page is branded "Grok Build" and keeps the `.cursor` paths): https://docs.grok.com/build/agents-window/rules
- Windsurf (docs.windsurf.com redirected here): https://docs.devin.ai/desktop/cascade/memories
- Copilot Memory: https://docs.github.com/en/copilot/concepts/agents/copilot-memory
- Gemini CLI memory files: https://raw.githubusercontent.com/google-gemini/gemini-cli/main/docs/tools/memory.md and hierarchy: https://raw.githubusercontent.com/google-gemini/gemini-cli/main/docs/cli/gemini-md.md

Lessons:

- Every local coding agent stores memory as markdown files under the agent's home. "Export" for them is copying a directory; none ships an export command, and Claude Code states that auto memory does not follow a person across machines. A server that hosts those homes can do the copy the vendors left out.
- Claude Code's auto memory key is derived from the repository path. A copy to another machine lands under a different `<project>` name unless the path matches. An export has to carry the notes with a stable project label rather than the directory name alone. (Inference from the path rule quoted above.)
- Codex's docs show the limit of redaction: it redacts, and still tells people to review before sharing.
- Copilot is the only one with an administrator export of a member's preferences, and the member-facing surface is review and delete only. It is the closest precedent for "admin may export a member's memory".

### 1.3 Memory frameworks

| System | Export | Format | Import | Notes |
|---|---|---|---|---|
| Letta agent file (`.af`) | One file per agent | JSON; holds model configuration, message history (with an `in_context` flag), system prompt, memory blocks, tool rules, environment variables, tools with "source code and JSON schema" | Originally `POST /v1/agents/import` | Secrets: "When you export agents with secrets, the secrets are set to `null`." Archival passages and data sources were not supported. Roadmap still listed "Migration support between schema changes" |
| mem0 | Asynchronous job: submit a schema and filters, get an id, fetch the result | JSON shaped by a caller-supplied Pydantic schema | Not documented on the export page | Filters by `user_id`, `agent_id`, `run_id`, `created_at`. The export is a model-produced reshaping, not a dump of the stored rows |
| Zep | None. List endpoints for nodes, edges, episodes with cursor pagination, page size up to 100 | API objects | n/a | `get_subgraph` "is built for agent exploration and visualization, not for exporting a graph" |
| LangGraph Store | None documented | Items are `(namespace tuple, key, JSON-serializable dict)` | n/a | Namespacing by `(<user_id>, "memories")` is the documented convention; backends include Postgres, MongoDB, Redis |
| MCP memory reference server | The store is the export | JSON Lines file (`memory.jsonl`), entities with observations and relations | Copy the file | Renamed its file from `memory.json` to `memory.jsonl`; the server migrates at start and "exits with an error rather than starting on an empty graph" if the rename fails |

Sources:

- Letta `.af` repository: https://raw.githubusercontent.com/letta-ai/agent-file/main/README.md
- Letta docs, current status: "Letta Code and Letta Cloud (the Letta API) no longer support `.af` import or export", and "The current self-hosted source no longer includes the V1 AgentFile import/export routes". https://docs.letta.com/guides/agents/agent-file
- mem0 export: https://docs.mem0.ai/platform/features/memory-export
- Zep: https://help.getzep.com/reading-data-from-the-graph
- LangGraph stores: https://docs.langchain.com/oss/python/langgraph/stores
- MCP memory server: https://raw.githubusercontent.com/modelcontextprotocol/servers/main/src/memory/README.md

LangMem export: **not verified** (not fetched).

Lessons:

- `.af` is the cautionary case for a rich format. It serialises an entire agent (tools with source code, message history, model settings), never shipped schema migration, and the vendor has since removed the routes. A memory export should carry notes, not the machinery around them.
- `.af`'s secret rule is worth copying exactly: keep the key, null the value. The reader sees that a variable existed and must supply it again.
- The MCP server shows the cheap stable shape: one JSON object per line, append-friendly, diffable, and a loud failure instead of a silent empty start when the file cannot be read.
- mem0's schema-driven export passes stored memories through a model. It cannot round-trip and should not be the pattern for a backup.

### 1.4 Takeout patterns

| Service | Who may export | Delivery | Format | Design points |
|---|---|---|---|---|
| Google Takeout | The account holder | Asynchronous: "from a few minutes to a few days"; email link or push to a cloud drive; archive "expires in about 7 days"; "can be downloaded only 5 times" | ZIP or TGZ, split at a chosen maximum size | Includes `archive_browser.html` as a human index. Re-authentication before download. Scheduled exports every 2 months |
| GitHub account archive | The account holder | Email link, valid seven days, password may be asked again | `tar.gz` | Snapshot "at the time you started the data export" |
| GitHub user migrations API | The account holder | `POST /user/migrations`, states `pending`, `exporting`, `exported`, `failed`; archive "automatically deleted after seven days" | `tar.gz` | Options `exclude_attachments`, `exclude_metadata`, `lock_repositories` |
| Slack | Owners, admins, or an Export Admin role; members cannot | Email when ready | ZIP of JSON: `channels.json`, `users.json`, `integration_logs.json`, one folder per conversation, one JSON file per day | Private data needs an approved application on higher plans. Files are links, not content |
| Linear | Admins for the workspace; members for limited issue views (250 issues) | "we'll email you a download link", expires after 12 hours | CSV; Markdown per issue | "This export action is recorded in the audit log." Private teams are an explicit toggle |
| Notion | Any member for pages; workspace owners for everything | Email link, "will expire after 7 days"; large exports "up to 30 hours" | HTML, Markdown and CSV, PDF | "Other people's private pages aren't included by default." Owners can "Disable export". A workspace cannot be rebuilt from an export |

Sources:

- https://support.google.com/accounts/answer/3024190?hl=en
- https://docs.github.com/en/get-started/privacy-on-github/requesting-an-archive-of-your-personal-accounts-data
- https://docs.github.com/en/rest/migrations/users?apiVersion=2022-11-28
- https://slack.com/help/articles/201658943-Export-your-workspace-data
- https://slack.com/help/articles/220556107-How-to-read-Slack-data-exports
- https://linear.app/docs/exporting-data
- https://www.notion.com/help/export-your-content

Lessons:

- The asynchronous job, emailed link, expiry and download cap all exist because the archives are large and are compliance takeouts. They are cost, not features.
- The parts worth keeping at any size: an index a person can read (Takeout), a point-in-time statement (GitHub), an audit entry for each export (Linear), an explicit toggle for other people's private data that defaults to off (Notion, Linear), and a stated rule on who may export whose data (Slack, Claude Team).
- None of these exports is importable into the same product. If import is wanted, it has to be designed in; it does not fall out of a takeout.

## Part 2 - Making an environment portable and small

### 2.1 Dev Containers

- Portable artefact: `devcontainer.json`, a few kilobytes of JSON naming an `image` or a `build.dockerfile`, a `features` map, and lifecycle commands. https://containers.dev/implementors/json_reference/
- Lifecycle order: `initializeCommand` (on the host), `onCreateCommand`, `updateContentCommand`, `postCreateCommand`, `postStartCommand`, `postAttachCommand`. The spec separates them by what they may see: `onCreateCommand` "will not typically have access to user-scoped assets or secrets"; `postCreateCommand` runs after the container is assigned to a user and can use "user specific secrets and permissions". Same URL.
- Features: a folder with `devcontainer-feature.json` and `install.sh`, run as root during the image build, options passed as environment variables, referenced by OCI registry reference, HTTPS tarball or local path, versioned with semver. https://containers.dev/implementors/features/
- Lockfile: `devcontainer-lock.json` beside the config "records the exact version, download information and checksums for each feature": `version`, `resolved` (with sha256), `integrity`. https://raw.githubusercontent.com/devcontainers/spec/main/docs/specs/devcontainer-lockfile.md
- Prebuilds (Codespaces): setup runs "up to and including any `onCreateCommand` and `updateContentCommand`", then "A snapshot of the generated container is then taken and stored"; `postCreateCommand` is not run. Rebuilt on push, on configuration change, or on a schedule; stored and billed like a codespace. https://docs.github.com/en/codespaces/prebuilding-your-codespaces/about-github-codespaces-prebuilds
- Personal layer: a dotfiles repository, cloned into each new container. VS Code settings `dotfiles.repository`, `dotfiles.targetPath`, `dotfiles.installCommand`. https://code.visualstudio.com/docs/devcontainers/containers Codespaces looks for `install.sh`, `install`, `bootstrap.sh`, `bootstrap`, `script/bootstrap`, `setup.sh`, `setup`, `script/setup`; with none, files starting with a period "are symlinked to the codespace's `~`". https://docs.github.com/en/codespaces/setting-your-user-preferences/personalizing-github-codespaces-for-your-account
- Where it breaks: unpinned image tags and feature versions drift; the lockfile exists to stop that.

Lessons: this is the standard two-layer model. The project layer (image, features, commands) is a recipe with a lockfile; the personal layer is dotfiles plus an install script; the prebuild snapshot is a cache keyed by the recipe. The split by secret visibility between "create" and "post-create" commands is a rule a replayed recipe needs too.

### 2.2 Hosted and self-hosted workspace products

| Product | Portable artefact | Snapshot role | Notes |
|---|---|---|---|
| Gitpod Classic | `.gitpod.yml` tasks (`before`, `init`, `command`) | Prebuilds "execute the `before` and `init` tasks" | "Any file changes made outside of `/workspace` file hierarchy from `init` tasks will be lost." A recipe that installs software outside the saved directory silently disappears |
| Ona (Gitpod successor) | Dev container plus tasks and services in `.ona/config.yaml`, triggers `manual`, `postDevcontainerStart`, `postEnvironmentStart`, `prebuild` | Prebuild runs the `prebuild` trigger "with no user secrets available" | An environment keeps the configuration it was created with until a person selects Apply |
| Coder | Template "written in Terraform" by template authors; member layer is `coder dotfiles <repo>` or a dotfiles module | none for the member | Same install-script search list as Codespaces, first match is executed |
| envbuilder | `devcontainer.json` or Dockerfile in the repository | Layer cache in a registry | README: "in maintenance mode and no new features are planned" |
| DevPod | `devcontainer.json`; `--dotfiles`, `--dotfiles-script` | none | Same script list; fallback links "every hidden file" into `$HOME`; no security note on the page |
| Daytona | Image reference, Dockerfile, or a declarative builder in code (`pip_install`, `run_commands`, `env`) | Snapshots are "persistent, point-in-time captures of sandbox state"; declarative images "cached for 24 hours" | Image references must pin: "the latest/lts/stable tags are not supported" |

Sources:

- Gitpod Classic (gitpod.io redirected here): https://ona.com/docs/classic/user/configure/workspaces/tasks
- Ona: https://ona.com/docs/ona/configuration/automations/overview
- Coder dotfiles: https://coder.com/docs/user-guides/workspace-dotfiles
- Coder templates: https://coder.com/docs/admin/templates
- envbuilder: https://raw.githubusercontent.com/coder/envbuilder/main/README.md
- DevPod: https://devpod.sh/docs/developing-in-workspaces/dotfiles-in-a-workspace
- Daytona snapshots: https://www.daytona.io/docs/en/snapshots/
- Daytona declarative builder: https://www.daytona.io/docs/en/declarative-builder/

Lessons: the administrator owns the base (template, image); the member owns a small personal layer (dotfiles repository plus one script). Daytona's refusal of moving tags is the simplest pinning rule found. Gitpod's lost-changes caveat is the failure to avoid: a recipe must only promise what the replaying server actually keeps.

### 2.3 Package and environment managers: detected state vs declared intent

| Tool | Declared intent (small, survives) | Resolved or detected state (exact, ages) |
|---|---|---|
| conda | `conda env export --from-history`: "will export only the packages you specifically chose"; recommended "If you want to make your environment file work across platforms" | Plain `conda env export` and explicit spec files: "not usually cross platform"; "Conda does not check architecture or dependencies when installing from a spec file" |
| apt | `apt-mark showmanual`: packages the person asked for | Automatically installed packages are dependencies, removable once nothing manual depends on them |
| Homebrew | `brew bundle dump` "records supported installed formulae, casks, taps and other package types as a `Brewfile`", with descriptions by default | None by choice: "`brew bundle` does not and will not have a concept of a `Brewfile` lock file" |
| pip | (requirements a person writes) | `pip freeze`: "Output installed packages in requirements format"; it "does **not** compute a lockfile or a solver result" |
| Nix flakes | `flake.nix` inputs, usually unlocked | `flake.lock`: JSON with a top-level `version` (7 in the example), each node holding `original` and `locked` with `narHash` and `rev` |
| mise | `mise.toml` with requests such as `node = "24"` or `latest` | `mise.lock` "records the exact versions that the requests in `mise.toml` resolved to", plus per-platform URLs and checksums where the backend provides them; `mise install --locked` |
| asdf | `.tool-versions`: one tool per line with exact versions | none; mise notes "Tools listed only in `.tool-versions` are not locked" |
| Home Manager | Nix expression for "programs, configuration files, environment variables and... arbitrary files" in a home directory | Pinned through the flake lock |
| devenv | `devenv.nix` with `packages`, `env`, `enterShell` | lock file: **not verified** |

Sources:

- conda: https://docs.conda.io/projects/conda/en/stable/user-guide/tasks/manage-environments.html and https://docs.conda.io/projects/conda/en/stable/commands/env/export.html
- apt-mark: https://manpages.debian.org/bookworm/apt/apt-mark.8.en.html
- Homebrew Bundle: https://docs.brew.sh/Brew-Bundle-and-Brewfile
- pip freeze: https://pip.pypa.io/en/stable/cli/pip_freeze/
- Nix flakes: https://nix.dev/manual/nix/latest/command-ref/new-cli/nix3-flake.html
- mise lock: https://mise.jdx.dev/dev-tools/mise-lock.html and config: https://mise.jdx.dev/configuration.html
- asdf: https://asdf-vm.com/manage/configuration.html
- Home Manager: https://nix-community.github.io/home-manager/introduction.html
- devenv: https://devenv.sh/basics/

Not verified (pages not reachable): `apt-clone`, `dpkg --get-selections`, devbox (`devbox.json` and lock), Ansible.

Lessons:

- The package manager already knows which packages the person asked for (apt's manual mark, conda's history, Homebrew's dump). Detecting installed state is workable when it reads that mark and not the full package list. A base image marks its own packages as manual too, so the member's layer is the difference between the manual set now and the manual set of the base image. (Inference; the mark semantics are from the apt-mark page.)
- The pattern that scales is two files or two sections: intent (short, readable, cross-platform) and lock (exact, generated, optional to honour). conda, Nix, mise and dev containers all converged on it.
- `pip freeze` and plain `conda env export` are the anti-pattern for a portable export: complete, exact, and tied to the platform and date.

### 2.4 Dotfiles managers

| Tool | Model | Machine-specific files | Secrets |
|---|---|---|---|
| chezmoi | Single source directory in git; files generated into place, attributes in file names (`dot_`, `private_`, `encrypted_`) | Go templates; per-machine data in `~/.config/chezmoi/` outside the repository; `.chezmoiignore` (itself a template) | Templates call a password manager at apply time, so "secrets never need to be stored in a repo"; `chezmoi add --secrets` is `ignore`, `warning` or `error`, default `warning`; `--encrypt` |
| yadm | Git repository over `$HOME` | Alternate files with `##os.Linux`, `##hostname`, `##class` suffixes, chosen by score | Patterns in `~/.config/yadm/encrypt`; `yadm encrypt` writes one encrypted archive; "recommended that you use a private repository when keeping confidential files, even though they are encrypted" |
| GNU Stow | "a symlink farm manager" | none | none; ignore lists exist (details **not verified**, page rate-limited) |
| Bare git repository | git over `$HOME` | none | none (**not verified** at a primary source) |

Sources:

- https://www.chezmoi.io/user-guide/password-managers/
- https://www.chezmoi.io/user-guide/frequently-asked-questions/design/
- https://www.chezmoi.io/reference/commands/add/
- https://www.chezmoi.io/user-guide/manage-machine-to-machine-differences/
- https://yadm.io/docs/encryption and https://yadm.io/docs/alternates
- https://www.gnu.org/software/stow/manual/html_node/index.html

Lessons:

- Dotfiles managers are allow-list tools: a file is in only after a person adds it. Nothing in this class exports a home by default and subtracts.
- chezmoi layers three defences: secrets are references resolved at apply time, a scan warns at the moment a file is added, and machine data lives outside the shared source. The scan is the last line, not the first.
- Its `--autotemplate` carries a documented warning that the greedy substitution "occasionally generates templates with unwanted variable substitutions". Automatic rewriting of a person's configuration on export needs review by that person.

### 2.5 Docker as the baseline

- `docker save`: "Contains all parent layers, and all tags + versions". Full image, gigabytes for a development image. https://docs.docker.com/reference/cli/docker/image/save/
- `docker export`: "Export a container's filesystem as a tar archive"; it "doesn't export the contents of volumes". https://docs.docker.com/reference/cli/docker/container/export/
- `docker commit`: turns a container's changes into an image; "Commits do not include any data contained in mounted volumes"; the container is paused by default. https://docs.docker.com/reference/cli/docker/container/commit/ The current reference page does not carry a "prefer Dockerfiles" warning (looked for, not found); Docker's layer guide presents commit as building layers by hand in contrast to a Dockerfile. https://docs.docker.com/get-started/docker-concepts/building-images/understanding-image-layers/
- `docker diff`: lists files Added, Deleted or Changed "since the container was created". https://docs.docker.com/reference/cli/docker/container/diff/
- Layers: "Every layer is stored by a digest of its contents, so two identical layers are the same layer, stored once." Same layer guide.
- Digests and tags: "Image tags are mutable"; pin "to a specific digest", at the price that "you're opting out of automated security fixes". https://docs.docker.com/build/building/best-practices/ and https://docs.docker.com/dhi/core-concepts/digests/
- Unpinned `apt-get install` resolves to whatever the mirror has on the day; the documented form of a pin is `package-foo=1.3.*`. Same best-practices page, which also says to "rebuild your images regularly".
- Image back to recipe: `docker history` shows the command that created each layer and its size. https://docs.docker.com/reference/cli/docker/image/history/ Whaler "reverse engineer[s] docker images into the Dockerfile that created it" and "Searches added filenames for potential secret files". https://raw.githubusercontent.com/P3GLEG/Whaler/master/README.md Both recover build instructions only. A layer made by `docker commit` has no instruction to recover, so interactive installs are invisible to them. (Inference from what the two pages say they read.)
- Image comparison: container-diff compares images by history, file system, size, and Apt, RPM, pip and npm packages, with JSON output. "This project is archived"; it points to diffoci. https://raw.githubusercontent.com/GoogleContainerTools/container-diff/master/README.md

Lessons:

- The content-addressed layer is the right reference for a base: a digest is 71 characters and names gigabytes exactly. It is only useful where the target can pull that digest.
- A committed image is a snapshot with no recipe inside. The portable artefact has to be captured at the package-manager level (container-diff's Apt, pip and npm analysers are the same idea) and not recovered from layers later.
- A file-level difference (`docker diff`) is exact but is neither small nor readable for a development image, and it sweeps in caches and credentials.

### 2.6 Coding-agent sandboxes (closest shape)

| Product | Recipe | Snapshot | Relation | Secrets |
|---|---|---|---|---|
| OpenAI Codex cloud | Setup script and optional maintenance script on a `universal` base image, with pinned runtime versions | Container state cached "up to 12 hours" | Cache invalidated when the setup script, maintenance script, variables or secrets change; maintenance script runs on resume of a cached container | Secrets "are only available to setup scripts" and "removed before the agent phase starts" |
| Cursor cloud agents | `.cursor/environment.json` with `install`, `start`, `terminals`, `build.dockerfile`, or a `snapshot` id | A successful build "captures the resulting disk state and becomes active" | Agent-driven setup is "recommended", Dockerfile is "advanced"; install script "must be idempotent" because it runs on existing disk state | Dashboard secrets injected as environment variables; a snapshot can capture `.env.local` files |
| Devin | Blueprint: "A YAML configuration that describes what to install", sections `initialize`, `maintenance`, `knowledge`; organization and repository blueprints are additive | "A frozen, bootable image of the environment that sessions start from" | Build on save and "~every 24 hours"; "Session changes don't persist back to the snapshot" | Removed before the snapshot is saved, but a secret written to a file during `initialize` "will persist in the snapshot" |
| Claude Code cloud sessions | Setup script (Bash, "run as root on Ubuntu 24.04"), environment variables, network level | "Anthropic snapshots the filesystem and reuses that snapshot" when setup finishes in roughly five minutes | Rebuilt when the script or allowed hosts change and at expiry "after roughly seven days"; "You don't need to enable caching or manage snapshots yourself" | "Anyone who uses the environment can read its environment variables and setup script"; keys go in network secrets attached by a proxy outside the VM |
| GitHub Copilot cloud agent | `.github/workflows/copilot-setup-steps.yml`, one job named `copilot-setup-steps`, on the default branch, `timeout-minutes` at most 59 | None; runs each time on an ephemeral runner | n/a | Agent variables and secrets (details on a linked page, not read) |
| Jules | Setup script in repository configuration on an Ubuntu VM with preinstalled toolchains | "Upon success, a snapshot of your environment is taken" and reused | Snapshot follows the script | Not covered on the page |

Sources:

- Codex cloud (developers.openai.com redirected here): https://learn.chatgpt.com/docs/environments/cloud-environment
- Cursor (cursor.com/docs/cloud-agent redirected here; branded "Grok Build", keeps `.cursor/environment.json`): https://docs.grok.com/build/agents-window/cloud-agent and https://docs.grok.com/build/agents-window/cloud-agent/setup
- Devin: https://docs.devin.ai/onboard-devin/repo-setup and https://docs.devin.ai/onboard-devin/environment/blueprints
- Claude Code: https://code.claude.com/docs/en/cloud-environments.md and https://code.claude.com/docs/en/claude-code-on-the-web
- Copilot: https://docs.github.com/en/copilot/how-tos/use-copilot-agents/coding-agent/customize-the-agent-environment
- Jules: https://jules.google/docs/environment/

Lessons:

- All six are recipe-first. Five add a snapshot as a cache the product rebuilds; Cursor is the only one where a person can end up holding a snapshot id with no recipe behind it, and its own docs steer the precise case to a Dockerfile.
- No page read describes exporting or downloading the snapshot. The recipe is what moves, because it is text in a repository or a settings form.
- Devin states the general rule for interactive installs: session changes do not flow back into the snapshot; the blueprint must be edited. A product that does let a person save an interactively built image (as Cloudfield's Save environment is described in the brief) has state no recipe describes, and needs the detection step from section 2.3 to get one.
- Three vendors document the same leak: a secret present while the snapshot is taken ends up inside it (Devin `initialize`, Cursor `.env.local`, Claude Code variables readable by every user of the environment). A recipe export avoids the class entirely as long as it carries variable names and never values.
- Rebuild-on-a-timer (Devin daily, Claude Code weekly, Codex 12 hours) is how they keep an unpinned recipe from rotting unnoticed: the breakage shows up within a day, not at the next migration.

## Part 3 - Lessons

### What not to copy

| Mistake | Who | Evidence |
|---|---|---|
| A takeout that cannot be imported, with memory left out or unstated | ChatGPT, Claude account export | https://help.openai.com/en/articles/9106926-transfer-exported-conversations-between-chatgpt-accounts , https://support.claude.com/en/articles/9450526-how-can-i-export-my-claude-data |
| Import by pasting text through a model, merge behaviour unstated | Claude memory import ("experimental") | https://support.claude.com/en/articles/12123587-importing-and-exporting-your-memory-from-claude |
| A rich whole-agent format with no schema migration; routes later removed | Letta `.af` | https://raw.githubusercontent.com/letta-ai/agent-file/main/README.md , https://docs.letta.com/guides/agents/agent-file |
| Export shaped by a model instead of a dump of stored rows | mem0 | https://docs.mem0.ai/platform/features/memory-export |
| Memory keyed to a machine path, no way to carry it | Claude Code auto memory ("machine-local"), Codex memories | https://code.claude.com/docs/en/memory , https://learn.chatgpt.com/docs/customization/memories?surface=app |
| Member has no export; only an administrator does | Copilot Memory, Slack | https://docs.github.com/en/copilot/concepts/agents/copilot-memory , https://slack.com/help/articles/201658943-Export-your-workspace-data |
| Full resolved state as the portable file | plain `conda env export`, `pip freeze` | https://docs.conda.io/projects/conda/en/stable/user-guide/tasks/manage-environments.html , https://pip.pypa.io/en/stable/cli/pip_freeze/ |
| Recipe promises state the platform does not keep | Gitpod `init` outside `/workspace` | https://ona.com/docs/classic/user/configure/workspaces/tasks |
| Snapshot as the only artefact; secrets baked into it | Cursor snapshot with `.env.local`; Devin `initialize` | https://docs.grok.com/build/agents-window/cloud-agent , https://docs.devin.ai/onboard-devin/environment/blueprints |
| Running a personal install script with no prompt and no warning | DevPod dotfiles page has no security note | https://devpod.sh/docs/developing-in-workspaces/dotfiles-in-a-workspace |
| Publishing a home directory's configuration without an allow list | 73.6% of 124,230 public dotfiles repositories leaked sensitive data | https://conf.researchr.org/details/msr-2023/msr-2023-technical-papers/3/Connecting-the-dotfiles-Checked-In-Secret-Exposure-with-Extra-Lateral-Movement-St |

### What works

| Practice | Who | Evidence |
|---|---|---|
| Memory as plain markdown notes with a small index | Claude Code, Gemini CLI, Codex AGENTS.md | https://code.claude.com/docs/en/memory , https://raw.githubusercontent.com/google-gemini/gemini-cli/main/docs/tools/memory.md |
| One JSON object per line; fail loudly when the file cannot be read | MCP memory server | https://raw.githubusercontent.com/modelcontextprotocol/servers/main/src/memory/README.md |
| Keep the secret's name, null its value | Letta `.af` | https://raw.githubusercontent.com/letta-ai/agent-file/main/README.md |
| Intent file plus generated lock file with digests | dev containers, Nix, mise | https://raw.githubusercontent.com/devcontainers/spec/main/docs/specs/devcontainer-lockfile.md , https://nix.dev/manual/nix/latest/command-ref/new-cli/nix3-flake.html , https://mise.jdx.dev/dev-tools/mise-lock.html |
| Export what the person asked for, taken from the package manager's own record | conda `--from-history`, apt manual marks, `brew bundle dump` | https://docs.conda.io/projects/conda/en/stable/commands/env/export.html , https://manpages.debian.org/bookworm/apt/apt-mark.8.en.html , https://docs.brew.sh/Brew-Bundle-and-Brewfile |
| Base named by digest; moving tags refused | Docker, Daytona | https://docs.docker.com/build/building/best-practices/ , https://www.daytona.io/docs/en/snapshots/ |
| Snapshot as a cache the server rebuilds from the recipe | Codex, Devin, Claude Code, Jules, Codespaces prebuilds | section 2.6 sources; https://docs.github.com/en/codespaces/prebuilding-your-codespaces/about-github-codespaces-prebuilds |
| Setup phases split by what secrets they may see | dev container spec, Codex, Ona | https://containers.dev/implementors/json_reference/ , https://learn.chatgpt.com/docs/environments/cloud-environment , https://ona.com/docs/ona/configuration/automations/overview |
| Allow list for home files, scan that warns on add, per-machine data kept apart | chezmoi | https://www.chezmoi.io/reference/commands/add/ , https://www.chezmoi.io/user-guide/manage-machine-to-machine-differences/ |
| Human-readable index inside the archive; audit entry per export; others' private data off by default | Takeout, Linear, Notion | https://support.google.com/accounts/answer/3024190?hl=en , https://linear.app/docs/exporting-data , https://www.notion.com/help/export-your-content |

### The six questions

**(a) Detected state vs declared recipe: which survives time.** Declared intent survives. conda documents that the full export is platform-bound and that `--from-history` is the cross-platform form (https://docs.conda.io/projects/conda/en/stable/user-guide/tasks/manage-environments.html). Detection works when it reads the package manager's record of what was requested (apt manual marks, Homebrew dump) and fails when it lists everything installed (`pip freeze`). For an environment a person built interactively there is no declared recipe, so detection is the only source; the usable form is "requested packages now, minus requested packages in the base image", per package manager, shown to the person before it is written.

**(b) Unpinned vs pinned replays.** Both fail alone. Unpinned replays drift (Docker: tags are mutable; apt resolves on the day). Fully pinned replays stop resolving when a mirror drops the version and opt "out of automated security fixes" (https://docs.docker.com/build/building/best-practices/). The tools that last carry both: a loose request and the exact version it resolved to (mise, Nix, dev container lockfile). Homebrew chose no lock at all and says so. For a compact export: record the name and the version observed at export; replay installs by name and reports where the result differs from the recorded version. The base image is the one thing worth pinning by digest.

**(c) Who treats an imported environment file as code needing consent.**

- VS Code: Workspace Trust "lets you decide whether code in your project folder can be executed"; reopening a folder in a container asks to trust the folder, cloning into a volume asks to confirm "that cloning a repository means you trust the repository", attaching asks once per container. https://code.visualstudio.com/docs/editing/workspaces/workspace-trust , https://code.visualstudio.com/docs/devcontainers/containers
- Codespaces: no prompt; isolation is the control ("Each codespace is hosted on its own newly-built virtual machine"), with documented warnings that `devcontainer.json` can run "arbitrary code supplied in a `postCreateCommand`" and that "Dotfiles have the ability to run arbitrary scripts, which may contain unexpected or malicious code". https://docs.github.com/en/codespaces/reference/security-in-github-codespaces , https://docs.github.com/en/codespaces/setting-your-user-preferences/personalizing-github-codespaces-for-your-account
- Claude Code: external `@path` imports in a project memory file show "an approval dialog listing the files" once per project. https://code.claude.com/docs/en/memory
- mise: "An untrusted project cannot make mise fetch a URL when you `cd` into it." https://mise.jdx.dev/configuration.html
- Coder, DevPod: the first matching install script in the member's own dotfiles repository is executed; consent is the act of naming the repository.

Pattern: a recipe a person wrote for themselves runs on their say-so inside their own sandbox. A recipe from someone else is shown and confirmed first. No tool read lets one person's recipe run with another person's rights without a prompt. An import that crosses members or is done by an administrator is the second case.

**(d) Secrets in exports.**

- Exclude by construction: Letta nulls secret values on export; chezmoi keeps secrets as references resolved at apply time; Codex removes secrets before the agent phase; Claude Code keeps keys outside the VM in a proxy.
- Exclude by path: Claude Code's upload to a cloud session leaves out uncommitted "files named like credentials or keys", including `.env`, `*.tfvars`, `id_rsa` and `*.pem`, and prints a "Left on this machine:" notice naming them. https://code.claude.com/docs/en/claude-code-on-the-web
- Scan: `chezmoi add --secrets` defaults to `warning`. GitHub push protection "blocks pushes that contain secrets *before* they reach your repository" and is on by default for personal accounts pushing to public repositories, for supported patterns only; secret scanning covers "your entire Git history on all branches". https://docs.github.com/en/code-security/secret-scanning/introduction/about-push-protection , https://docs.github.com/en/code-security/secret-scanning/introduction/about-secret-scanning
- Redact, then still review: Codex memories.
- Failed: public dotfiles repositories. "We mined 124230 public dotfiles repositories"; "73.6% of repositories leak potentially sensitive information", most often e-mail addresses (1.2 million), and also "RSA private keys, API keys, installed software versions, browsing history". https://conf.researchr.org/details/msr-2023/msr-2023-technical-papers/3/Connecting-the-dotfiles-Checked-In-Secret-Exposure-with-Extra-Lateral-Movement-St (abstract page; the paper PDF returned 403 and its cited incidents are **not verified**).

Order that the evidence supports: allow list of home paths first; names of variables without values; a pattern scan over everything that remains, which blocks the export and names the file; and a printed list of what was left out, as Claude Code's upload does. Note from the study: installed software versions and e-mail addresses count as leaks when the file is public, so the export should be treated as private to the member even after secrets are removed.

**(e) Formats that stayed stable vs ones that broke.**

- Stable: plain markdown memory files (Claude Code, Gemini CLI, AGENTS.md read by several tools: Claude Code, Codex, Cursor, Windsurf pages above); `flake.lock` with an explicit top-level `version` field; Slack's ZIP of per-day JSON with fixed index files; `.tool-versions`, a line format that a second tool (mise) reads.
- Broke or moved: Letta `.af` (routes removed, migration never shipped); the MCP memory file rename (`memory.json` to `memory.jsonl`, handled by an automatic rename that refuses to start empty); Codex memories (`memories/` to `memories_v2/`, both still read); ChatGPT's export viewer (`chat.html` to `index.html`).
- What the survivors share: text, one record per line or per file, a version field at the top, and readers that keep reading the previous version.

**(f) Size limits and async jobs.**

- Async with expiring links: ChatGPT (up to 7 days, link 24 hours), Claude (link 24 hours, may work once), Takeout (minutes to days, 7 days, 5 downloads, split archives), GitHub (7 days), Linear (12 hours), Notion (up to 30 hours to build, 7 days). Sources in section 1.4 and 1.1.
- Synchronous: every file-based memory (copy the directory) and every recipe format in Part 2, because they are kilobytes.
- Size limits that exist for context reasons and bound a memory export in practice: Claude Code loads the first 200 lines or 25KB of `MEMORY.md` and skips instruction files over 4 MiB; Codex caps combined instructions at 32 KiB. https://code.claude.com/docs/en/memory , https://learn.chatgpt.com/docs/agent-configuration/agents-md
- Claude Code's cloud handoff has a hard cap and a fallback ladder: bundle under 100 MB, else current branch only, else a squashed snapshot, else fail. https://code.claude.com/docs/en/claude-code-on-the-web

A compact export sits in the synchronous class. A stated size budget with a refusal that names the largest items is the equivalent of that fallback ladder, and removes any need for a job, a stored archive on the server, or a link that must expire.

## Not verified

- Whether the ChatGPT export ZIP contains saved memories.
- Cursor Memories and Windsurf auto-generated memories (storage, scope, export): the vendor URLs redirected to pages that do not mention them.
- LangMem; devbox; devenv lock file; `apt-clone`; `dpkg --get-selections`; Ansible; GNU Stow ignore lists and `--dotfiles`; the bare-git-repository dotfiles method.
- How Copilot administrators export member preferences (format, audit entry): the linked management pages returned 404.
- Incidents cited inside the MSR 2023 dotfiles paper (PDF returned 403).
- Typical sizes of each artefact were not measured here; "kilobytes" for recipe files is an observation about text files, not a measurement.
