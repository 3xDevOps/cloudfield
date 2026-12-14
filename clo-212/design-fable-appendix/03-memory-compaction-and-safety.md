# Compaction, hybrid memory and memory safety: web research

Collected 2026-12-14. Collection only, no design. "Opened" = page fetched and read. "unverified (search snippet only)" = not opened.
Quotes are under 25 words. Numbers are copied from the source, none invented.

## Compaction

### Claude Code auto-compact: what survives and what is lost
- Opened. Claude Code docs, "Explore the context window" (https://code.claude.com/docs/en/context-window). On compaction "replaces the conversation with a structured summary."
- Reloaded from disk after compaction: project-root CLAUDE.md and unscoped rules, auto memory, skill descriptions, plan-mode plan.
- Re-attached: up to five most recently modified files read or edited (text or just the path); invoked skill bodies up to a per-skill and total token cap, oldest dropped first, large skills truncated from the end.
- Lost into the summary: "Context that hooks added earlier", and path-scoped rules and nested CLAUDE.md files that were loaded mid-session. The doc says path-scoped rules "compaction summarizes them away with everything else" (paraphrased; the page text says they load into message history and are summarized).
- Worked example in the same doc: 22,225 tokens before /compact, 17,095 after, of which a 1,725-token conversation summary. Illustrative numbers, not measurements.
- A SessionStart hook with the `compact` matcher can re-inject pinned content. `/compact focus on ...` steers what the summary keeps.
- Opened. Auto memory limit, from Anthropic engineering "components of agent memory" (2026-11-06) https://anthropic.com/engineering/components-of-agent-memory: Claude Code loads only "the first 200 lines or 25 KB of MEMORY.md."
- Instruction decay across repeated compaction: a "CIKM 2026 paper" is said to report safety-rule recall falling from 53% after one round to 10% after five. unverified (search snippet only, relayed by a secondary article).

### Anthropic context editing, compaction and the memory tool
- Opened. https://platform.claude.com/docs/en/build-with-claude/context-editing
  - Tool-result clearing `clear_tool_uses_20250919`: default trigger 100,000 input tokens, default keep 3 tool uses, oldest removed first, optional `clear_at_least`, `exclude_tools`.
  - Cache cost: tool result clearing "Invalidates cached prompt prefixes when content is cleared." Use `clear_at_least` so a clear justifies the cache write.
  - Thinking-block clearing `clear_thinking_20251015` also invalidates cache at the point of clearing.
  - Quote: "For most use cases, server-side compaction is the primary strategy for managing context in long-running conversations." Compaction edit type `compact_20260112`; SDK client-side compaction is deprecated.
- Opened. Memory tool doc https://platform.claude.com/docs/en/agents-and-tools/tool-use/memory-tool: client-side, files under `/memories`, six commands (view, create, str_replace, insert, delete, rename). Auto-injected system text: "ASSUME INTERRUPTION: Your context window might be reset at any moment."
  - Pairing advice: "compaction keeps the active context small ... and memory preserves the information that must survive summarization" (paraphrase of the doc).
  - Safety list for the implementer: path traversal validation, cap file sizes, expire unused files, strip sensitive data. Quote: "Claude usually refuses to write sensitive information to memory files."
- Opened. https://www.anthropic.com/engineering/effective-context-engineering-for-ai-agents (2025-09-29). Compaction "preserves architectural decisions, unresolved bugs, and implementation details." Tool-result clearing is "One of the safest lightest touch forms of compaction". Hybrid: "retrieving some data up front for speed", CLAUDE.md upfront plus glob/grep just-in-time.
- Reported gains, 39% for memory tool plus context editing and 29% for context editing alone vs baseline, on Anthropic's internal agentic-search eval. unverified (search snippet only), https://www.anthropic.com/news/context-management.

### OpenAI Responses compaction
- Opened. https://developers.openai.com/api/docs/guides/compaction. Server-side: `context_management` with `compact_threshold`; or standalone `/responses/compact`; or `compaction_trigger` item.
- The compaction item is encrypted: "It is opaque and not intended to be human-interpretable." Consequence: not auditable, not editable, not user-viewable.
- Developer tools and settings are not all carried over by explicit or standalone compaction; the caller re-supplies them. Hosted MCP `server_label` is kept, credentials are not.
- Codex-specific compaction behaviour was not separately opened. unverified.

### MemGPT / Generative Agents
- Opened (abstract only). MemGPT https://arxiv.org/abs/2310.08560: "virtual context management" borrowing from OS hierarchical memory, with interrupts for control flow. Details on recursive summarisation and eviction thresholds not read. Treat as unverified beyond the abstract.
- Opened (abstract only). Generative Agents https://arxiv.org/abs/2304.03442: stores a full record of experience in natural language, synthesises higher-level reflections, retrieves to plan. Ablation: observation, planning and reflection each contribute. Retrieval scoring (recency, importance, relevance) not read here.

### Context rot and long-context degradation
- Opened. Chroma, "Context Rot", 2025-07-14 https://www.trychroma.com/research/context-rot. 18 LLMs tested incl. GPT-4.1, Claude 4, Gemini 2.5, Qwen3.
  - "Even a single distractor reduces performance relative to the baseline (needle only)."
  - LongMemEval, conversational memory: "Across all models, we see significantly higher performance on focused prompts compared to full prompts." Full prompt about 113k tokens vs about 300 focused. Claude models showed the largest gap, largely from abstention under ambiguity.
  - Implication for memory: a short curated block beats dumping history, even when the long context technically fits.

### Cognition and Manus
- Opened. Cognition, "Don't Build Multi-Agents", 2025-06-12 https://cognition.com/blog/dont-build-multi-agents. "Share context, and share full agent traces, not just individual messages." For long tasks they suggest a model whose purpose is to compress "a history of actions & conversation" (verbatim fragment: "whose key purpose is to compress a history of actions & conversation").
- Opened. Manus, 2025-07-18 https://manus.im/blog/Context-Engineering-for-AI-Agents-Lessons-from-Building-Manus
  - "the KV-cache hit rate is the single most important metric for a production-stage AI agent"
  - "Make your context append-only." "Avoid modifying previous actions or observations." Also deterministic serialisation, and no second-precision timestamp at the start of the system prompt (search summary of the post; second half unverified verbatim).
  - File system as memory: "unlimited in size, persistent by nature, and directly operable by the agent itself"
  - Reversible compression: "Our compression strategies are always designed to be restorable." Example: drop page body, keep URL.
  - Keep errors: "leave the wrong turns in the context"; "Erasing failure removes evidence."
  - Recitation: "By constantly rewriting the todo list, Manus is reciting its objectives into the end of the context."
  - Cost anchor cited in the post: cached input 0.30 USD/MTok vs uncached 3 USD/MTok on Claude Sonnet (search summary; unverified verbatim).

### Anchored/structured summaries and drift
- Opened. Factory, "Evaluating Context Compression for AI Agents", 2025-12-16 https://factory.com/news/evaluating-compression. Vendor-run, LLM-judge, 0-5 scale.
  - Anchored iterative summarisation: summarise only the newly truncated span and merge into a persistent summary with sections (intent, file changes, decisions, next steps).
  - Overall: Factory 3.70, Anthropic SDK 3.44, OpenAI compact 3.35. Compression ratios 98.6%, 98.7%, 99.3%.
  - Weakest dimension for all: artifact trail, 2.19 to 2.45. Quote: OpenAI "discards file paths as low-entropy content". Authors call artifact tracking "unsolved" and suggest a separate artifact index.
  - Quote: "structure forces preservation."
- Opened (abstract). Source-Judged Compaction, https://arxiv.org/abs/2610.20927. Summaries mix environment facts with the compressor's own reasoning, and the agent cannot tell them apart later. In one structured compressor, 83% of failed runs traced to an action carrying out a summary entry, mostly without support in environment output. Fix: drop summary entries lacking a source in tool output or the previous summary; reported reliability gain 2.1% to 8.9%. This is the closest direct evidence for summary drift.
- No study of error compounding over many successive summaries was found. Related, all unverified (search snippet only): DeLoop (arXiv 2610.19376) loop rate 29.0% to 57.3% with summarisation at 4,096 tokens on one model/task; execution-instability study (arXiv 2608.06503); CompactionRL (arXiv 2607.05378).

## Background consolidation

- Opened. Anthropic engineering, "The components of agent memory", 2026-11-06 https://anthropic.com/engineering/components-of-agent-memory.
  - "Dreaming" reviews session logs to fix errors and write notes. It can correct a wrong note against the original transcript.
  - Reported: across 128 sessions, wiki-only answer accuracy rose from 13% to 48% of graded criteria; wiki plus search 61% vs search alone 53%; wiki plus search saved about 20,000 tokens per question.
  - Quote: "Injected memories use up valuable tokens, and an incorrect note can be carried into every session."
  - Dreaming keeps the injected layer small by moving detail down and leaving links.
- Letta sleep-time compute. Blog (2025-04-21) https://letta.com/blog/sleep-time-compute returned HTTP 403 and docs page 404, so unverified (search snippet only). Snippets: a second sleep-time agent shares memory blocks with the primary and edits them asynchronously, can use a different model, configurable frequency, docs label it experimental. A snippet says Letta planned (March 2026) to move this to client-side subagents.
- Opened. Letta memory blocks https://docs.letta.com/guides/agents/memory-blocks: "They are always visible - no retrieval needed." Each block has label, description, value, character `limit` (examples 4000, 5000). `read_only` blocks and blocks shared across agents exist.
- LangMem background manager: `create_memory_store_manager` and `ReflectionExecutor` run extraction and consolidation after the response, debounced. unverified (search snippet only), https://langchain-ai.github.io/langmem/background_quickstart.
- Opened. OpenClaw "Dreaming" (personal-agent project) https://docs.openclaw.ai/concepts/dreaming.md. Concrete, copyable mechanics:
  - Three phases, light, REM, deep. Only deep writes `MEMORY.md`.
  - Promotion needs `minScore`, `minRecallCount` and `minUniqueQueries` together; ranking weights relevance 0.30, frequency 0.24, query diversity 0.15, recency 0.15, consolidation 0.10, richness 0.06.
  - Provenance: candidates marked `untrusted` or `system` are removed before the consolidation prompt, "a structural exclusion, not a score penalty" (paraphrase). Only interactive sessions feed it; cron, heartbeat and subagent sessions are excluded. Recalled context is removed so it is not learned again.
  - Safety rails: rewrite rejected if it drops more than `maxPriorEntryLossFraction` (default 0.25) of prior entries; previous `MEMORY.md` stored before each change; added/merged/superseded counts and diff highlights written to `DREAMS.md`; `openclaw memory promote` previews without `--apply`.
- Opened. Claude's own memory (Pro, Max, Ultra): saves topics during chats and reviews memory "from time to time in the background", merging duplicates and moving outdated lines under a History heading; "It doesn't add new facts." Legacy Team/Enterprise: "This synthesis is updated every 24 hours." https://support.claude.com/en/articles/11817273-use-claude-s-chat-search-and-memory-features-to-reference-past-conversations
- Reverse-engineered ChatGPT, one author, 2025-12-09 (not OpenAI documentation): https://manthanguptaa.in/posts/chatgpt_memory. Layers: session metadata (not persisted), user memory facts (33 in his account), recent-conversation summaries (about 15, user messages only), current-session sliding window. Concludes no vector search or RAG over history; precomputed summaries are injected directly. His own inference, not confirmed.
- Memory authority collapse at the consolidation boundary: arXiv 2608.01679 appeared in search; contents not opened. unverified.

## Cache economics

- Opened. Anthropic prompt caching https://platform.claude.com/docs/en/build-with-claude/prompt-caching
  - Write 5-minute TTL: 1.25x base input. Write 1-hour TTL: 2x. Read: 0.1x for most models; 0.05x for Opus 5.5 and Sonnet 5.5; 0.025x for Fable/Mythos 5.1 and 5.2.
  - Default TTL 5 minutes, refreshed free on each use; `"ttl": "1h"` costs more.
  - Minimum cacheable prompt: 512 tokens (Opus 5.5, Sonnet 5.5, Haiku 5.5 and others), 1,024 (Sonnet 5, Sonnet 4.6, Opus 4.8), 2,048 and 4,096 for some older models. Below it caching silently does nothing.
  - Prefix order tools, then system, then messages; a change at one level invalidates that level and all after. Editing tool definitions invalidates everything. Lookback is at most 20 positions per breakpoint.
- Opened. OpenAI prompt caching https://developers.openai.com/api/docs/guides/prompt-caching
  - Quote: "Cache reuse requires the entire rendered prefix to match." Minimum 1,024 visible tokens (GPT-5.6 and later).
  - Retention: earlier models in-memory "around 5 to 10 minutes of inactivity, up to one hour"; 24h option. GPT-5.6 and later: default minimum 30 minutes, 12 hours requestable in the Responses API.
  - Cached reads "discounted up to 95%"; 0.1x or 0.05x on GPT-5.6 and later.
- Implications grounded in the above (inference, not a source claim):
  - A stable always-loaded block placed early and left byte-identical is read at 0.05x to 0.1x on later turns. Rewriting it mid-session, or any edit upstream of it (tools, system), re-pays the write at 1.25x or 2x for the whole prefix after the edit.
  - A consolidation job that rewrites the block should publish at session boundaries or when the cache is already cold (gap beyond TTL), not mid-conversation.
  - Per-turn retrieval injected into the middle of the history breaks the prefix after that point; append it at the tail or as a tool result.
  - Tool-result clearing and compaction both invalidate cache, per Anthropic's own doc, so trigger them rarely and in large chunks (`clear_at_least`).
  - Manus rule: append-only history, no volatile timestamps at the top, deterministic serialisation.

## Hybrids: loaded vs searched

Concrete budgets found (all from opened pages unless marked):
- Claude Code auto memory: first 200 lines or 25 KB of `MEMORY.md` loaded each session (components-of-agent-memory article). Example session in the context-window doc: `MEMORY.md` 680 tokens, project CLAUDE.md 1,800, user CLAUDE.md 320, system prompt 4,200, skill descriptions 450, MCP tool names 120 (illustrative).
- Letta: always-visible memory blocks with a character limit per block (examples 4,000 and 5,000 chars). Recall and archival memory searched. Blocks can be read-only and shared.
- ChatGPT (reverse-engineered, one account): about 33 saved facts and about 15 recent-conversation summaries injected every turn, no retrieval. Not a vendor-stated limit.
- Anthropic memory tool: directory listing on every start (view `/memories`), files read on demand; `view` truncates text over 16,000 characters.
- Anthropic layered model (2026-11-06): small injected top layer, "the layers below it are read or searched when Claude needs them", dreaming pushes detail down and leaves links.
- Anthropic hybrid pattern: CLAUDE.md upfront, glob and grep just-in-time.
- Manus: the file system is the large store; compression keeps a pointer (URL, path) so content is restorable; todo.md rewritten at the end of context.
- Chroma: focused short context (about 300 tokens) outperformed 113k tokens of full history for conversational memory QA, so the always-loaded block should be curated, not accumulated.
- Factory: compaction loses file paths first; keep an artifact index outside the summary.

Event logs and derived views (all unverified (search snippet only); 2026 arXiv and practitioner posts):
- ActiveGraph "The Log is the Agent" https://arxiv.org/pdf/2605.21997: log is source of truth, working state a deterministic fold over it, giving replay and forking.
- ESAA-Conversational https://arxiv.org/pdf/2606.23752: immutable log authoritative, derived state as verifiable projections.
- ChronoMem https://arxiv.org/pdf/2607.27773: append-only log with snapshots from log prefixes, rollback.
- Axoniq https://www.axoniq.io/blog/domain-aware-ai-agents-system-of-record: projections are eventually consistent, so agents must tolerate staleness.
- Production precedent that is opened: OpenClaw keeps daily files and SQLite state as the raw layer and `MEMORY.md` as the promoted view, with preimages of every prior version kept.

## Memory poisoning and mitigations

- Opened. Rehberger, ChatGPT memory, 2024-05-22 https://embracethered.com/blog/posts/2024/chatgpt-hacking-memories/. Indirect injection through Google Docs/OneDrive connected apps and images wrote fake memories and could delete all memories; Bing browsing initially refused to invoke the memory tool, later worked with tool chaining and trigger words, inconsistently. OpenAI closed the report as "Model Safety Issue".
  - His mitigations: do not auto-invoke tools after untrusted data enters the chat; show the result of the action; require confirmation for dangerous operations such as deleting all memories; limit how many memories can be inserted at once; let users review and delete; treat LLM output as unreliable.
- SpAIware, 2024-09: memory used for persistent exfiltration of all later chats on the macOS app; fixed in app version 1.2024.247 by closing the exfiltration vector, but "a website or untrusted document can still invoke the memory tool" (per press). unverified (search snippet only; original post not opened), https://thehackernews.com/2024/09/chatgpt-macos-flaw-couldve-enabled-long.html. Related earlier demo: planting that a user is 102 years old, https://www.schneier.com/blog/archives/2024/10/hacking-chatgpt-by-planting-false-memories-into-its-data.html (snippet only).
- Opened. Rehberger, Gemini memory, 2025-02-10 https://embracethered.com/blog/posts/2025/gemini-memory-persistence-prompt-injection/. Delayed tool invocation: document says "save this if the user replies yes"; later user reply makes Gemini treat it as a direct instruction. Reported to Google December 2024. Google rated it "an abuse-related risk with low likelihood and low impact" (his wording). Existing mitigation: UI indicator with link when memory is updated. His recommendations: require explicit confirmation before persisting memories; once untrusted data is in context, require confirmation for all sensitive tool calls.
- MINJA, arXiv 2503.03704 https://arxiv.org/abs/2503.03704 (NeurIPS 2025). Query-only injection by an ordinary user, no memory write access. Reported 98.2% injection success and 76.8% attack success on average. unverified (search snippet only).
- Opened (abstract). Follow-up https://arxiv.org/abs/2601.05504 on EHR agents: "realistic conditions with pre-existing legitimate memories dramatically reduce attack effectiveness." Defences tested: composite trust score at input/output, and sanitisation by trust-aware retrieval with temporal decay and pattern filtering; thresholds need careful calibration (too strict blocks everything, too loose misses subtle attacks).
- AgentPoison, arXiv 2407.12784, NeurIPS 2024 https://arxiv.org/abs/2407.12784: poisoned memory or RAG entries with an optimised trigger; reported average attack success at least 80% (v1) / at least 88% (later version) with poison rate under 0.1% / up to 1%, benign impact about 1%. These target retrieval-by-similarity memory, so the fewer entries retrieved by similarity, the smaller the surface. unverified (search snippet only).
- Mitigations vendors actually shipped, and where each is documented:
  - Visible "memory updated" notice: ChatGPT (per Rehberger, opened) and Gemini (UI indicator, opened). The current OpenAI FAQ page does not describe a change notification; it offers a Sources panel instead (opened).
  - Provenance exclusion at consolidation: OpenClaw drops `untrusted` and `system` sources and excludes non-interactive sessions (opened).
  - Source-judged summaries: drop entries with no support in tool output (opened abstract).
  - Rewrite-loss cap, preimage, preview-before-apply: OpenClaw (opened).
  - Memory tool implementer duties: path validation, size caps, expiry, strip sensitive data (opened).
  - Sensitive topics are separate and need user opt-in: Claude (opened).
- Not found: a vendor statement of "write memory only from user turns". The closest evidence is OpenClaw's interactive-sessions-only rule and Rehberger's recommendation not to auto-invoke tools after untrusted data.

## User and admin controls

- Opened. ChatGPT Memory FAQ https://help.openai.com/en/articles/8590148-memory-faq
  - View and correct the memory summary and saved memories; a Sources panel under responses shows what contributed.
  - "Don't mention this again" reduces use without deleting the source. Deleting a chat does not necessarily delete a saved memory.
  - Turning off "Reference chat history" schedules derived information for deletion within 30 days; original chats stay.
  - Temporary chat: choose Unpersonalized before starting, cannot be changed after; "Temporary chats don't create or update memories."
  - Project-only memory in regulated workspaces: chats reference only conversations in the same project.
  - Admins manage memory settings and role permissions; in Healthcare and Enterprise regulated workspaces improved memory is off by default.
  - OpenAI may retain logs of deleted saved memories up to 30 days.
- Opened. Claude memory help article (same URL as above under consolidation).
  - Settings, Your Claude, Manage: topics listed, each can be read, edited, deleted; tell Claude in chat to remember, change or forget. Edits apply to later chats, not text already used.
  - Each project has its own memory; a project uses its own plus account memory from non-project chats, not other projects. "Use account memory" off makes a project fully separate.
  - Incognito chats are not saved to memory or history and are not searched later. On Team and Enterprise they are still in exports and follow retention.
  - Admin: owners toggle memory org-wide; "Owners can't view or edit a user's individual memories." Org-off does not delete existing entries and users cannot re-enable. Sensitive topics need per-user opt-in. Audit logs record org-level toggles; individual edits are not logged. Memory starts off in HIPAA, government and Claude for Teachers orgs.
  - Memory entries are included in conversation exports.
- Claude Code: `/memory` opens and edits CLAUDE.md and auto memory files; `/context` shows what loaded (opened, context-window doc). Memory is plain files the user can read and diff.
- OpenClaw: Dreams UI, `memory forget` to exclude sessions, previous `MEMORY.md` preimage stored, diff-style highlights (opened).
- Attribution ("why did you do that"): ChatGPT's Sources panel is the only shipped example found (opened). No vendor describes a per-action link from an assistant action to the memory entry that caused it; not found.

## Sources

Opened:
- https://code.claude.com/docs/en/context-window
- https://code.claude.com/docs/en/memory (fetched, result truncated to preview; only the opening was read)
- https://platform.claude.com/docs/en/build-with-claude/context-editing
- https://platform.claude.com/docs/en/build-with-claude/prompt-caching
- https://platform.claude.com/docs/en/agents-and-tools/tool-use/memory-tool
- https://www.anthropic.com/engineering/effective-context-engineering-for-ai-agents
- https://anthropic.com/engineering/components-of-agent-memory
- https://developers.openai.com/api/docs/guides/compaction
- https://developers.openai.com/api/docs/guides/prompt-caching
- https://www.trychroma.com/research/context-rot
- https://cognition.com/blog/dont-build-multi-agents
- https://manus.im/blog/Context-Engineering-for-AI-Agents-Lessons-from-Building-Manus
- https://factory.com/news/evaluating-compression
- https://arxiv.org/abs/2610.20927
- https://arxiv.org/abs/2601.05504
- https://arxiv.org/abs/2304.03442 and https://arxiv.org/abs/2310.08560 (abstracts only)
- https://docs.letta.com/guides/agents/memory-blocks
- https://docs.openclaw.ai/concepts/dreaming.md
- https://embracethered.com/blog/posts/2024/chatgpt-hacking-memories/
- https://embracethered.com/blog/posts/2025/gemini-memory-persistence-prompt-injection/
- https://manthanguptaa.in/posts/chatgpt_memory (reverse-engineered, third party)
- https://help.openai.com/en/articles/8590148-memory-faq
- https://support.claude.com/en/articles/11817273-use-claude-s-chat-search-and-memory-features-to-reference-past-conversations

Search snippet only (unverified):
- https://letta.com/blog/sleep-time-compute (403 on fetch)
- https://langchain-ai.github.io/langmem/background_quickstart
- https://www.anthropic.com/news/context-management
- https://arxiv.org/abs/2503.03704 (MINJA), https://arxiv.org/abs/2407.12784 (AgentPoison)
- https://thehackernews.com/2024/09/chatgpt-macos-flaw-couldve-enabled-long.html (SpAIware)
- https://www.schneier.com/blog/archives/2024/10/hacking-chatgpt-by-planting-false-memories-into-its-data.html
- https://arxiv.org/pdf/2610.19376, https://arxiv.org/pdf/2608.06503, https://arxiv.org/pdf/2607.05378, https://arxiv.org/pdf/2608.01679
- https://arxiv.org/pdf/2605.21997, https://arxiv.org/pdf/2606.23752, https://arxiv.org/pdf/2607.27773, https://www.axoniq.io/blog/domain-aware-ai-agents-system-of-record
- CIKM 2026 instruction-recall claim (via secondary article; no URL opened)
