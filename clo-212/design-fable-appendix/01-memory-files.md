# Memory for long-running agents as plain files with an index: web research

Collected 2026-12-14. Collection only, no design. "Opened" means the page was fetched and read. "Unverified (search snippet only)" means only a search result summary was seen, not the page.

## What exists

### Claude Code (opened)
Source: https://code.claude.com/docs/en/memory (current docs, undated)
- Two systems. CLAUDE.md is "instructions you write"; auto memory is "notes Claude writes itself".
- CLAUDE.md hierarchy: managed policy (Linux `/etc/claude-code/CLAUDE.md`), user, project, local. Files in directories above the cwd load at launch. Files in subdirectories load on demand. `@path/to/import` pulls in other files. `.claude/rules/*.md` hold one topic per file and can be path-scoped with `paths:` frontmatter.
- CLAUDE.md size guidance: "target under 200 lines per CLAUDE.md file". Longer files "consume more context and reduce adherence". Hard skip over 4 MiB. Startup warning at 40,000 characters per file on a 200K window.
- Project-root CLAUDE.md is re-read from disk and re-injected after `/compact`. Instructions given only in conversation are lost.
- Auto memory directory: `~/.claude/projects/<project>/memory/`, keyed by git repo. All worktrees and subdirectories of one repo share one directory. It is machine-local. Layout: a `MEMORY.md` index plus one topic file per memory (e.g. `user_role.md`, `feedback_testing.md`).
- Quote: "MEMORY.md ... Index, one line per memory, loaded at session start".
- Loading: "the first 200 lines or 25KB of MEMORY.md, whichever comes first, load at session start". Topic files are not loaded at startup. "Claude reads them on demand using its standard file tools".
- After each MEMORY.md write the harness measures the file. Near the limit it reminds Claude to "keep one line per entry, move detail into topic files, and merge or drop stale entries". Over the limit the write succeeds but returns an error telling Claude to rewrite the index, because "everything past the limit is dropped on the next load".
- Four memory types: `user`, `feedback`, `project` (decisions and deadlines "Claude can't derive from the code or git history"), `reference` (pointers to external systems).
- What Claude does not save: anything derivable from the codebase, and anything CLAUDE.md already says. It "doesn't save something every session".
- Frontmatter: when a memory file begins with YAML frontmatter, the harness records the write time in a `modified` ISO 8601 field "as ISO 8601 timestamp".
- Memory files are exempt from the transcript retention sweep (`cleanupPeriodDays`). Auto memory is on by default locally and off in self-hosted environments. Toggle: `autoMemoryEnabled`, or `CLAUDE_CODE_DISABLE_AUTO_MEMORY=1`. Location: `autoMemoryDirectory`.
- Docs say CLAUDE.md and memory are context, not enforcement: "They aren't enforced configuration". Use hooks for enforcement.

### Anthropic API memory tool (opened)
Source: https://platform.claude.com/docs/en/agents-and-tools/tool-use/memory-tool
- Client-side tool `memory_20250818`. Claude issues file commands, the app executes them against storage it controls. Quote: "Memory lives entirely in your application".
- Commands: `view` (directory 2 levels deep, or file with line numbers and optional `view_range`), `create`, `str_replace`, `insert`, `delete`, `rename`. The tool description truncates the text view of files over 16,000 characters.
- The API injects a protocol into the system prompt: "ALWAYS VIEW YOUR MEMORY DIRECTORY BEFORE DOING ANYTHING ELSE" and "ASSUME INTERRUPTION: Your context window might be reset at any moment".
- Suggested anti-clutter prompt: "Do not create new files unless necessary".
- Security section (the developer's job): validate every path against `/memories` traversal (`../`, `%2e%2e%2f`), cap file sizes, cap characters returned by `view`, expire files not accessed for a long time, strip sensitive data before writing ("Claude usually refuses to write sensitive information" is the only built-in guarantee). The page does not mention memory poisoning or prompt injection.
- Pairs with context editing and with server-side compaction ("memory preserves the information that must survive summarization").
- Recommended multisession pattern: initializer session writes a progress log and a feature checklist, later sessions read them first, and the last step of each session updates the log.

### Context editing (opened)
Source: https://platform.claude.com/docs/en/build-with-claude/context-editing
- Beta header `context-management-2025-06-27`. `clear_tool_uses_20250919` clears the oldest tool results first. Defaults: `trigger` 100,000 input tokens, `keep` 3 tool uses, optional `clear_at_least`, `exclude_tools`.
- Interplay: "As context nears the clearing threshold, Claude gets an automatic warning to save important information to its memory files". Clearing invalidates the prompt cache from that point. The page recommends server-side compaction as the primary strategy for most long conversations.
- Announcement (Anthropic, 2025-09-29): memory tool plus context editing gave 39% improvement on an internal agentic-search eval; context editing alone 29%; 84% fewer tokens in a 100-turn web-search eval. Unverified (search snippet only): https://www.anthropic.com/news/context-management

### Anthropic "Effective context engineering for AI agents" (opened)
Source: https://www.anthropic.com/engineering/effective-context-engineering-for-ai-agents (2025-09-29)
- Just-in-time retrieval: agents keep "lightweight identifiers (file paths, stored queries, web links, etc.)" and load data at runtime with tools. Claude Code works this way.
- Structured note-taking: "the agent regularly writes notes persisted to memory outside of the context window".
- Compaction: summarise near the limit and restart. The hard part is choosing what to keep.

### Anthropic multi-agent research system (opened)
Source: https://www.anthropic.com/engineering/multi-agent-research-system (2025-06-13)
- The lead agent writes its plan to memory early because the context may be truncated past 200,000 tokens. Agents summarise finished phases and store key facts externally.
- Subagents write outputs to external storage and pass "lightweight references back to the coordinator", which cuts token cost and copy loss.
- Token use: agents about 4x a chat, multi-agent about 15x. Token usage alone explained about 80% of BrowseComp variance.

### Anthropic "Effective harnesses for long-running agents" (opened)
Source: https://www.anthropic.com/engineering/effective-harnesses-for-long-running-agents (2025-11-26)
- Memory across sessions is external artifacts: `claude-progress.txt`, git history with descriptive commits, an `init.sh`.
- The feature list is JSON with 200+ entries and only the `passes` field editable. Quote: "the model is less likely to inappropriately change or overwrite JSON files compared to Markdown files".
- Failures named: declaring the project done early, half-finished work left undocumented, features marked done without end-to-end tests.

### OpenClaw (opened docs; formerly Clawdbot/Moltbot per commit-history URLs, unverified)
Source: https://docs.openclaw.ai/concepts/memory
- Plain Markdown in the agent workspace. Quote: "The model only remembers what gets saved to disk; there is no hidden state."
- `MEMORY.md`: curated durable facts and decisions, loaded at session start, "not a raw transcript, daily log, or exhaustive archive".
- `memory/YYYY-MM-DD.md`: daily notes, searchable but not injected every turn. Today's and yesterday's load on a bare `/new` or `/reset`.
- Optional `USER.md` (stable preferences, replaced in place) and `DREAMS.md` (background consolidation summaries for human review).
- Search: `memory_search` (hybrid vector plus keyword) and `memory_get` (read a path). Automatic recall has a one-second budget.
- Silent "memory flush" turn before compaction, on by default. Flush writes are append-only to the daily note. Skipped if the workspace is read-only.
- If `MEMORY.md` exceeds the bootstrap budget the file stays whole on disk and the injected copy is truncated. `/context` shows raw vs injected size.
- Template rule (https://docs.openclaw.ai/reference/templates/AGENTS, opened): MEMORY.md "only in direct chats with your human, never in group or shared chats". Periodically move stable points from daily notes into MEMORY.md and drop stale ones.
- Practitioner numbers (https://velvetshark.com/openclaw-memory-masterclass, 2026-03-05, opened): keep MEMORY.md under 100 lines; `bootstrapMaxChars` 20,000 per file, `bootstrapTotalMaxChars` 150,000 total; hybrid search weights 0.7 vector, 0.3 text; sessions reset daily at 4:00 AM by default. Other sources give different defaults for the total (24,000 in older docs), so verify per version.

### Cline Memory Bank (opened)
Source: https://docs.cline.bot/features/memory-bank
- Folder `memory-bank/` with six files: `projectbrief.md`, `productContext.md`, `activeContext.md`, `systemPatterns.md`, `techContext.md`, `progress.md`. Set up by custom instructions in `.clinerules`.
- Load model is read-everything: "I MUST read ALL memory bank files at the start of EVERY task - this is not optional." No index, no on-demand loading.
- Docs: accuracy depends on updating after milestones. The page gives no token or cost figures.

### Cursor and Windsurf (search snippets only, plus one opened Devin page)
- Cursor Memories (0.51), forum: https://forum.cursor.com/t/0-51-memories-feature/98509. Unverified (search snippet only). Snippets say memories were unavailable under legacy Privacy Mode, and contents and index are stored on Cursor's servers. Later docs and forum posts conflict, so treat privacy behaviour as unclear.
- Windsurf Cascade Memories: https://docs.devin.ai/desktop/cascade/memories. Unverified (search snippet only; the fetch returned a different page). Snippets: auto-generated memories are workspace-scoped, stored locally at `~/.codeium/windsurf/memories/`, not committed. Docs recommend putting durable shareable knowledge in Rules or AGENTS.md instead.
- Rules cost (opened, https://docs.devin.ai/desktop/cascade/memories page text): "Rules are in the context of every session, so they cost tokens on every message."

### OpenAI Codex AGENTS.md (search snippet only)
Source: https://developers.openai.com/codex/guides/agents-md. Unverified (search snippet only).
- Walks from the repo root down to the cwd, at most one file per directory (`AGENTS.override.md`, then `AGENTS.md`, then fallbacks). Stops adding files at `project_doc_max_bytes`, default 32 KiB. The chain is rebuilt on every run.

### Devin Knowledge and playbooks (opened)
Source: https://docs.devin.ai/product-guides/knowledge
- A Knowledge item is a trigger description plus content "a handful of sentences". Quote: "Devin retrieves Knowledge when relevant, not all at once or all at the beginning."
- Advice: split large material into small focused items, because the full item is read when retrieved. Pinning scopes: no repo (retrieved when relevant), one repo (always), all repos (always). The page states no count or size limits.
- The page says Knowledge is deprecated and migrating to Skills.
- Devin suggests Knowledge from chat feedback and the user edits or dismisses it before it is saved (search snippet only).

### Manus (opened)
Source: https://manus.im/blog/Context-Engineering-for-AI-Agents-Lessons-from-Building-Manus
- The file system is "the ultimate context": unlimited, persistent, agent-operable. Compression must be restorable (drop page contents, keep the URL).
- A `todo.md` rewritten as work proceeds "recites" objectives at the end of context. A typical task takes about 50 tool calls.
- KV-cache hit rate is "the single most important metric" for a production agent. Keep the prefix stable and append-only. A second-precise timestamp early in the system prompt breaks caching. Cached input is roughly 10x cheaper (Claude Sonnet figure in the post).

## Evidence it works / fails

- Letta LoCoMo (2025-08-12): conversation history stored as files, agent given `grep`, `search_files`, `open`, `close`, GPT-4o mini, scored 74.0% against Mem0's reported 68.5% (graph variant). Primary page https://www.letta.com/blog/benchmarking-ai-agent-memory returned HTTP 403, so figures come from a secondary write-up that opened fine: https://signals.aktagon.com/articles/2026/02/benchmarking-ai-agent-memory-is-a-filesystem-all-you-need/ and a search snippet of the Letta post.
  - Letta's reason, as relayed: agents are post-trained on coding tasks, so they are good at file operations.
  - Caveats from the secondary write-up: one model, one benchmark, no variance, the 68.5% Mem0 figure not re-run, LoCoMo "emphasizes retrieval over dynamic memory management", and Letta has a commercial interest.
- Rebuttals and context (secondary):
  - Nicolo Boschi (2026-02-02, opened) https://buttondown.com/nicoloboschi/archive/file-based-agent-memory-great-demo-good-luck-in/: file memory degrades on big corpora ("attention dead zone"), multi-hop questions need many iterative searches, temporal queries need structure, and failure is "gradual degradation rather than hard failure". He is a competing vendor (Hindsight), which I infer from the post's framing rather than a stated fact. The post says Manus's `todo.md` approach reportedly consumed about 30% of tokens on file management. That figure is repeated without a primary source.
  - The Zep critique of Mem0's benchmark and Mem0's newer 92.5% LoCoMo claim are unverified (search snippet only). A search found no re-run of the Letta filesystem experiment against newer Mem0 numbers. LoCoMo is also contested as a benchmark (Zep post, search snippet only: https://blog.getzep.com/lies-damn-lies-statistics-is-mem0-really-sota-in-agent-memory/).
- Anthropic internal eval (announcement, snippet only): memory tool plus context editing +39% over baseline on agentic search.
- Anthropic harness post (opened): external progress file plus git plus a JSON checklist let multi-session coding work resume, but agents still marked features done without testing.
- Cognition and Cursor give no public memory benchmarks I could find.

## Failure modes and known mitigations

Items marked "claudeissues mirror" are third-party mirrors of GitHub issues. I did not open the originals. Treat details as unverified (search snippet only). Search page: results listed under https://claudeissues.com/issue/58736-bug-concurrent-write-race-on-shared-memory-md-across-concurrent-claude-code-sess

| Failure | Evidence | Mitigation seen in sources |
|---|---|---|
| Index bloat and silent truncation | Claude Code truncates at 200 lines or 25KB (opened docs). Issues report the newest entries lost first because entries are appended at the bottom and truncation cuts from the bottom (claudeissues mirror 40210, 57574, 92998). OpenClaw truncates the injected copy past 20,000 chars (opened) | Harness warns near limit and errors over limit (Claude Code docs). `/context` shows raw vs injected (OpenClaw). Keep one line per entry, move detail to topic files |
| Index loaded whole, partly, or not at all is invisible to the model | claudeissues mirror 82056 (snippet only) | None found |
| Stale or contradictory notes | Cline docs: files "lose accuracy" unless updated (opened). Claude Code records `modified` time in frontmatter so Claude and user can see freshness (opened). Issue 85075 says months-old MEMORY.md loads with no freshness signal (snippet only) | Timestamps in frontmatter. Claude Code tells Claude to "merge or drop stale entries". Memory tool doc suggests expiring unused files. Third-party page claims stale memories carry a "verify before relying" caveat (snippet only) |
| Duplicates and clutter | Memory tool doc: Claude "still creates cluttered memory files" sometimes (opened) | Prompt: "rename or delete files that are no longer relevant. Do not create new files unless necessary" (opened) |
| Model forgets to write | OpenClaw practitioner: "Never written to a file (most common)" (opened); instruction in chat lost at compaction. Claude Code: "doesn't save something every session" (opened) | Silent pre-compaction flush turn (OpenClaw). Context-editing warning before clearing (Anthropic). API protocol "ASSUME INTERRUPTION" prompt. Explicit "remember X" writes immediately (Claude Code docs) |
| Model over-writes or damages notes | Harness post: models overwrite Markdown more than JSON (opened). `create` "creates or overwrites" existing files (memory tool doc, opened) | Structured JSON with one editable field. Append-only flush to daily note (OpenClaw). `str_replace` needs a unique match. Git history |
| Concurrent writers | Issue reports lost updates when sessions in one repo share one MEMORY.md with no documented locking (claudeissues mirror 58736, snippet only). Claude Code shares one directory across worktrees (opened) | None documented. Per-agent or per-session directories, or append-only files, are not described in the sources |
| Poisoned or injected memory | MINJA (arXiv 2503.03704): attacker plants records through normal queries; 98.2% injection success, 76.8% attack success (snippet only). MemoryGraft (arXiv 2512.16962): fake "successful experiences" persist until purged (snippet only). Rehberger: ChatGPT memory spyware 2024 (patched exfil, but "A website or untrusted document can still invoke the memory tool to store arbitrary memories"); Gemini long-term memory planted via delayed tool invocation, 2025 (snippet only: https://www.schneier.com/blog/archives/2024/10/hacking-chatgpt-by-planting-false-memories-into-its-data.html) | Claude Code asks approval for external imports and ignores repo-supplied `autoMemoryDirectory` under `blockReadsOutsideWorkingDirectories` (opened). OpenClaw excludes untrusted files, keeps MEMORY.md out of group chats (opened). Memory tool docs cover path traversal and sensitive data only |
| Private memory leaks into shared contexts | OpenClaw template rule restricts MEMORY.md to direct chats (opened) | Load personal memory only in private sessions |
| Cost of loading every turn | Rules "cost tokens on every message" (opened). Cline reads all files every task (opened). Manus: unstable prefix kills cache (opened). Context editing invalidates the cache (opened) | Index-always plus files-on-demand (Claude Code). Trigger-based retrieval (Devin). Stable append-only prefix (Manus). `clear_at_least` (Anthropic) |
| Compaction loses nuance | OpenClaw: "Compaction is lossy" (velvetshark, opened) | Durable rules in files, flush before compaction. Claude Code re-injects CLAUDE.md after compaction |
| Retrieval at scale | Boschi: file search degrades on large corpora and multi-hop questions (opened) | Hybrid vector plus keyword search over daily files (OpenClaw) |

## Numbers

- Claude Code `MEMORY.md` load cap: first 200 lines or 25KB, whichever first. Topic files not loaded at start. CLAUDE.md target under 200 lines, skipped over 4 MiB, warning at 40,000 chars per file on a 200K window. Docs opened.
- Memory tool: `view` truncates text over 16,000 characters; line cap 999,999; directory listing 2 levels deep. Docs opened.
- Context editing defaults: trigger 100,000 input tokens, keep 3 tool uses. Docs opened.
- Anthropic multi-agent: 200,000-token truncation point; agents 4x and multi-agent 15x chat tokens; token usage about 80% of BrowseComp variance. Opened.
- Harness post: 200+ feature entries in one JSON file. Opened.
- OpenClaw: per-file bootstrap 20,000 chars; total 150,000 chars (older docs 24,000); MEMORY.md practitioner target under 100 lines; flush at about 156,000 tokens of a 200K window with `reserveTokensFloor` 40,000; recall budget 1 second; hybrid weights 0.7/0.3. Docs and velvetshark opened; the total default conflicts across versions.
- Codex AGENTS.md: 32 KiB combined default. Snippet only.
- Letta LoCoMo: 74.0% (GPT-4o mini, filesystem tools) vs Mem0 68.5% as reported by Letta. Mem0 later claims 92.5% (snippet only). Not apples to apples.
- Anthropic context management: +39% (memory plus editing), +29% (editing alone), 84% token reduction in a 100-turn eval. Snippet only.
- Manus: about 50 tool calls per task; roughly 10x cached-token price gap. Opened.
- MINJA: 98.2% injection and 76.8% attack success. Snippet only.
- Devin Knowledge: "a handful of sentences" per item; no stated limits. Opened.

## Structure practitioners converge on (from the opened sources)

- Always-loaded small index plus separate detail files read on demand: Claude Code (one line per entry), OpenClaw (MEMORY.md plus searchable daily files), Devin (trigger line plus content), Anthropic's just-in-time pattern. Cline is the outlier with read-all.
- One memory per file, with a typed kind in the name or frontmatter: Claude Code `user`, `feedback`, `project`, `reference`; Cline by topic (brief, context, patterns, tech, progress).
- Dated entries: `modified` frontmatter (Claude Code); daily files by date (OpenClaw).
- Do not store what the code already says: Claude Code skips anything derivable from the repo or already in CLAUDE.md.
- Separate curated long-term memory from raw daily log, and move stable points up periodically with stale ones removed (OpenClaw).
- Separate stable preferences, replaced in place (`USER.md`), from decisions and facts.
- Write before context loss: pre-compaction flush; warn before clearing.
- Structured JSON for state that must not be rewritten.
- I found no source that documents a "why" line convention beyond Claude Code's `project` type description (decisions and deadlines not derivable from code). Claude Code's `feedback` type covers corrections "and approaches you confirm", but the docs do not specify a body format. Reported practice of "why" lines is unverified.

## Sources

Opened:
- https://code.claude.com/docs/en/memory
- https://platform.claude.com/docs/en/agents-and-tools/tool-use/memory-tool
- https://platform.claude.com/docs/en/build-with-claude/context-editing
- https://www.anthropic.com/engineering/effective-context-engineering-for-ai-agents
- https://www.anthropic.com/engineering/multi-agent-research-system
- https://www.anthropic.com/engineering/effective-harnesses-for-long-running-agents
- https://manus.im/blog/Context-Engineering-for-AI-Agents-Lessons-from-Building-Manus
- https://docs.openclaw.ai/concepts/memory
- https://docs.openclaw.ai/reference/templates/AGENTS
- https://velvetshark.com/openclaw-memory-masterclass
- https://docs.cline.bot/features/memory-bank
- https://docs.devin.ai/product-guides/knowledge
- https://docs.devin.ai/desktop/cascade/memories (opened, but it covered rules cost and not memories)
- https://signals.aktagon.com/articles/2026/02/benchmarking-ai-agent-memory-is-a-filesystem-all-you-need/
- https://buttondown.com/nicoloboschi/archive/file-based-agent-memory-great-demo-good-luck-in/

Search snippet only (unverified):
- https://www.letta.com/blog/benchmarking-ai-agent-memory (fetch returned HTTP 403)
- https://www.anthropic.com/news/context-management
- https://developers.openai.com/codex/guides/agents-md
- https://forum.cursor.com/t/0-51-memories-feature/98509
- https://arxiv.org/html/2503.03704v5 (MINJA)
- https://arxiv.org/pdf/2512.16962 (MemoryGraft)
- https://www.schneier.com/blog/archives/2024/10/hacking-chatgpt-by-planting-false-memories-into-its-data.html
- https://blog.getzep.com/lies-damn-lies-statistics-is-mem0-really-sota-in-agent-memory/
- https://claudeissues.com/issue/58736-bug-concurrent-write-race-on-shared-memory-md-across-concurrent-claude-code-sess
- https://claudeissues.com/issue/57574-auto-memory-memory-md-silently-truncated-at-25kb-long-running-projects-lose-rece
- https://claudeissues.com/issue/40210-bug-memory-index-appends-new-entries-at-bottom-but-truncates-from-bottom-newest
- https://claudeissues.com/issue/85075-auto-memory-months-old-memory-md-silently-loads-into-every-session-no-freshness
- https://claudeissues.com/issue/82056-a-session-cannot-determine-whether-its-auto-memory-index-loaded-whole-truncated

Not covered: Windsurf's own memory page (fetch redirected to a different page), Cursor's current memory docs, Devin playbooks in depth, Letta primary post.
