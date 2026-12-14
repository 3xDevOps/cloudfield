# Memory for long-running agents: typed stores vs embedding/graph retrieval

Collected 2026-12-14. Collection only, no design. "Opened" = page fetched and read through the fetch tool (a small model summarised it; quotes come from that summary). "Unverified" = search snippet only. Vendor-reported numbers are marked as such.

## Typed stores

**Letta / MemGPT memory blocks** (opened: https://docs.letta.com/guides/agents/memory-blocks, undated)
- Blocks are prepended to the prompt: "always visible - no retrieval needed."
- Each block has a character `limit` ("the size limit (in characters) of the block"), resizable later.
- Shared blocks: several agents attach the same block, "update once, visible everywhere". Setting `value` replaces the whole block and with concurrent writers "the last write wins".
- `read_only` blocks: "the agent cannot update the block". Meant for shared policy text.
- Archival and recall memory (the out-of-context tiers) were not covered by the fetched page. Not verified here.
- Sleep-time compute paper (Letta + UC Berkeley), arXiv 2504.13171, Apr 2025. Search snippet only (unverified): about 5x less test-time compute for the same accuracy on Stateful GSM-Symbolic and Stateful AIME. https://arxiv.org/html/2504.13171v1
- Letta docs describe sleep-time agents as agents that "share the memory of your primary agents" and edit it in the background (search snippet, unverified): https://docs.letta.com/guides/agents/architectures/sleeptime/index.md
- Current docs now call it "Dreaming": background subagents "review recent conversations" and consolidate lessons. Trigger: after N completed steps or at context compaction. An optional "Agent reviews before applying" mode "uses more model tokens" (opened: https://docs.letta.com/guides/agents/architectures/sleeptime).
- Direction change (secondary source, unverified): 2026-03-16 Letta moved flagship memory from DB-editing tools to git-backed "context repositories" (MemFS) edited with bash. https://latent.space/wiki/letta-ai-558a42a5/

**LangGraph / LangMem** (opened: https://langchain-ai.github.io/langmem/concepts/conceptual_guide/, undated)
- Semantic: "the essential facts and other information that ground an agent's responses". Two forms: a collection of searchable records, or a "profile" (one current document).
- Episodic: "preserves successful interactions as learning examples". Procedural: "encodes how an agent should behave", starting from system prompts and refined by feedback.
- Hot path (agent saves during the turn): "immediate updates", cost is latency. Background (after the conversation or after inactivity): no latency, higher recall, delayed updates.
- Namespaces: "Group memories by organization, user, application, or any other hierarchical structure", with template variables such as user ID filled from config at runtime. Store supports direct lookup, semantic search and metadata filtering.

**CoALA taxonomy** (https://arxiv.org/abs/2309.02427, opened abstract only): the page names only "modular memory components". The working/episodic/semantic/procedural split is not confirmed from the page I read; LangMem's three types follow it. Unverified beyond the abstract.

**ChatGPT memory**
- Official (opened: https://openai.com/index/memory-and-new-controls-for-chatgpt/; updates 2024-02-13, 2025-04-10, 2025-06-03): two mechanisms, "Saved memories" (asked to keep) and "Chat history" (insight gathered from past chats). Memory on/off, and the two switchable separately, under Settings > Personalization > Memory. View and delete single memories or clear all. "Deleting a chat doesn't erase its memories." Temporary chat neither uses nor updates memory. Each GPT has separate memory not shared with its builder.
- How it is injected is not documented by OpenAI. Reverse engineering by one person (opened: https://llmrefs.com/blog/reverse-engineering-chatgpt-memory, updated 2025-12-13): four layers; session metadata; user memory (33 facts in that account, "included with every message"); recent-conversation summaries (~15 chats, user messages only, "injected directly without a retrieval search"); current session, which "get[s] trimmed first" when space is short. Author states this is not official; one account only.
- Another analysis (Eric Hayes) describes a separate "user insights" layer and a roughly one-day recent-chat record; layers differ between write-ups (search snippet, unverified): https://gigazine.net/news/20251226-reverse-engineered-chatgpt-memory-system
- Known problems (search snippets, unverified, advocacy-leaning): chat-history memory linked by some users and a lawsuit to fixation on personal details and "AI psychosis" (https://futurism.com/artificial-intelligence/chatgpt-memory-ai-psychosis); a preprint finds user memory profiles associated with the largest agreement-sycophancy increases, e.g. +45% for Gemini 2.5 Pro (https://arxiv.org/html/2604.13860v2); forum report of memories bleeding between chats (https://community.openai.com/t/memory-context-corruption-contradiction-in-chatgpt-gpt-4-5/1144222).
- Gemini / Copilot: no primary documentation found. Only press on cross-vendor memory import (Claude import dated 2026-03-02: https://macrumors.com/2026/03/02/anthropic-memory-import-tool/). Unverified.

## Embedding and graph retrieval

**Mem0** (paper opened: https://arxiv.org/html/2504.19413, Apr 2025; vendor)
- Extraction: each new message pair is processed with a conversation summary and the last m = 10 messages to yield candidate facts.
- Update: for each candidate, retrieve top s = 10 similar memories; the LLM picks one tool call: ADD ("no semantically equivalent memory exists"), UPDATE, DELETE (memory contradicted by new info), or NOOP. So every write costs at least one extraction LLM call plus one update call per candidate fact.
- Reported on LoCoMo (J, LLM-as-judge, GPT-4o-mini): full-context 72.90 (about 26,031 tokens/query, p95 total latency 17.117 s); Mem0 66.88 (about 1,764 memory tokens, p95 total 1.440 s, p95 search 0.200 s); Mem0 graph variant 68.44 (about 3,616 tokens, p95 total 2.590 s).
- Abstract claim (opened https://arxiv.org/abs/2504.19413): "91% lower p95 latency" and "saves more than 90% token cost" versus full-context, and "26% relative improvements" over OpenAI memory. Note full-context scored higher on accuracy in the paper's own table.
- Later vendor claims: 92.5% LoCoMo, 93.4-94.4% LongMemEval for a rewritten 2026 pipeline (search snippet, unverified; vendor, not independently reproduced): https://mem0.ai/library/agent-memory/ai-memory-benchmarks-in-2026
- Issue reports: self-published audit says 97.8% of 10,134 stored entries were junk (search snippet; the cited issue mem0ai/mem0#4573 not opened, unverified): https://github.kxpsado.workers.dev/jamebobob/mem0-vigil . Blog "auto-resolves memory conflicts until it silently deletes one you still need" (unverified): https://dev.to/mukesh_13/mem0-auto-resolves-memory-conflicts-for-you-until-it-silently-deletes-one-you-still-need-4f4m

**Zep / Graphiti** (paper opened: https://arxiv.org/html/2501.13956, Jan 2025; vendor)
- Temporal knowledge graph. Each fact edge has t_valid / t_invalid (when true in the world; prompt names valid_at / invalid_at) plus created/expired (when the system learned/retired it).
- Supersede rule: "it invalidates the affected edges by setting their tinvalid to the tvalid of the invalidating edge"; "Graphiti consistently prioritizes new information."
- Repo (opened: https://github.com/getzep/graphiti): "Facts have validity windows. When information changes, old facts are invalidated — not deleted." Extraction and dedup rely on LLM structured output; concurrent ingestion is opt-in (`max_coroutines`, default 20), otherwise episodes of one graph go one at a time.
- Abstract (opened https://arxiv.org/abs/2501.13956): DMR 94.8% vs MemGPT 93.4%; LongMemEval "accuracy improvements of up to 18.5%" and 90% lower latency.

**A-MEM** (https://arxiv.org/abs/2502.12110, opened abstract): Zettelkasten-style notes (description, keywords, tags), links between similar memories, and new memories "trigger updates to the contextual representations" of old ones. No numbers on the page.

**MemoryOS** (https://arxiv.org/abs/2506.06326, opened abstract): short / mid / long-term tiers; FIFO from short to mid, segmented pages from mid to long. Reports "average improvement of 49.11% on F1" on LoCoMo with GPT-4o-mini versus its baselines (not versus full-context).

**HippoRAG** (https://arxiv.org/abs/2405.14831, opened abstract): LLM + knowledge graph + Personalized PageRank; "up to 20%" better on multi-hop QA; single-step "10-30 times cheaper and 6-13 times faster" than iterative IRCoT. Document QA benchmark, not conversation memory.

**Generative Agents** (https://arxiv.org/html/2304.03442, opened): retrieval = recency (exponential decay, factor 0.995 per game hour since last retrieval) + importance (LLM rates 1-10 at write) + relevance (embedding cosine), each min-max normalised, weights all 1. Reflection fires when summed importance of recent events "exceeds a threshold" (150), about two or three times a day.

**Keyword vs vector vs hybrid**
- OpenClaw builtin memory (opened: https://docs.openclaw.ai/concepts/memory-builtin): markdown memory files chunked at "400 tokens with 80-token overlap"; keyword via "SQLite FTS5 (BM25 scoring)"; sqlite-vec optional, else in-process cosine; hybrid results get MMR by default; ranking mixes relevance, recency decay and write-time importance; debounced reindex on file change (1.5 s), 30 s polling fallback, 5-minute recovery scan. Hybrid weights not stated in the official page; a blog claims 70% vector / 30% BM25 (unverified): https://dev.to/clawsetup/hybrid-local-memory-in-openclaw-setupclaw-basic-setup-bm25-vectors-sqlite-vec-local-3184. Layout claim (unverified): long-term facts in MEMORY.md, daily notes in memory/YYYY-MM-DD.md.
- Letta's agent used only grep/search_files/open/close over a file (see next section). No controlled study found where keyword beat embeddings in general.
- Evidence for hybrid is vendor posts only (search snippets, unverified): embeddings under-weight rare proper nouns/identifiers (https://blogs.oracle.com/developers/hybrid-search-for-oracle-ai-agent-memory-combining-semantic-recall-with-exact-match); RRF fuses by rank, avoiding BM25-vs-cosine score scale mismatch (https://redis.io/blog/hybrid-search-benefits-rag-systems/); Elasticsearch memory layer reports R@10 0.89 on its own 168 questions (https://www.elastic.co/search-labs/kr/blog/agent-memory-elasticsearch).

## Benchmarks and what they really show

**LongMemEval** (opened: https://arxiv.org/html/2410.10813 and abstract; ICLR 2025)
- 500 questions, five abilities: information extraction, multi-session reasoning, knowledge updates, temporal reasoning, abstention. LongMemEval_S about 115k tokens of history; _M about 500 sessions / 1.5M tokens.
- "long-context LLMs show a 30%~60% performance drop on LongMemEvalS" versus reading only the evidence sessions. Pilot: offline GPT-4o 0.918; ChatGPT (GPT-4o) 0.577; Coze (GPT-4o) 0.330.
- Design findings: fact-augmented keys raised recall@k 9.4% and accuracy 5.4%; time-aware indexing/query expansion raised temporal recall 6.8-11.3%; round-level (not session-level) granularity helped.

**LoCoMo**: conversations of roughly 26k tokens (figure from the Mem0 table above: full-context ~26k tokens/query). Vendor-run numbers are inconsistent.
- Zep vs Mem0 dispute (opened: https://www.getzep.com/blog/lies-damn-lies-statistics-is-mem0-really-sota-in-agent-memory/, 2025-05-06): Zep says Mem0 ran Zep wrongly (user role given to both speakers, timestamps appended to text, sequential searches); Zep reports 75.14% +/- 0.17 corrected from an earlier higher figure; Mem0's paper had Zep at 65.99%. Search snippet (unverified): Mem0's rerun of the same code gave 58.44%, and Zep's first ~84% was wrong (category 5 removed from denominator only).
- Zep's own point: "Mem0's own results show their system being outperformed by a simple full-context baseline" (72.90 vs ~68).
- Letta filesystem result (search snippet; blog returned 403, unverified): a plain agent with grep/search_files/open/close over a file of the conversation scored 74.0% with GPT-4o mini, above Mem0's reported 68.5%. https://www.letta.com/blog/benchmarking-ai-agent-memory (2025-08-12). Letta's own experiment, not independently reproduced; Mem0 later reports 92.5% on a new pipeline.
- Audit (search snippet, 403 on fetch, unverified): 6.4% of LoCoMo answer key wrong (99 of 1,540 questions), and the judge accepts up to 63% of intentionally wrong answers. https://penfieldlabs.substack.com/p/we-audited-locomo-64-of-the-answer
- Commentary (unverified): LoCoMo never scored knowledge updates.

**Full-context beats memory, independent evidence**
- arXiv 2603.04814 (opened: https://arxiv.org/html/2603.04814): Mem0-style memory vs long-context GPT-5-mini: LoCoMo 57.68% vs 92.85%; LongMemEval 49.00% vs 82.40%. Cost per user on LongMemEval (~101.6k-token context): memory $0.0450 vs long-context $0.0265 at 1 turn, $0.0700 vs $0.0947 at 20 turns; break-even about 10 turns at 100k tokens.
- ConvoMem, arXiv 2511.10523 (search snippet, unverified): full-context 70-82% vs Mem0 30-45% on its harder cases; claims first ~150 conversations need no RAG. https://arxiv.org/html/2511.10523v1
- Zep paper on LongMemEval (gpt-4o-mini): full-context 55.4% / 31.3 s / 115k tokens vs Zep 63.8% / 3.20 s / 1.6k tokens. Full-context loses at this length because of long-context degradation, but wins at LoCoMo's length.
- Takeaway: results flip with history length. At ~26k tokens full-context wins; at ~115k, retrieval wins on cost and latency and sometimes accuracy.

## Temporal validity / supersede

- Supersede-not-overwrite: Graphiti/Zep (quotes above). Mem0 does the opposite in its default path: DELETE and UPDATE overwrite, so history is lost unless you keep it elsewhere (per paper's operation definitions, https://arxiv.org/html/2504.19413).
- LangMem "profile" form holds "a single up-to-date document" (overwrite semantic); collection form keeps records.
- Evidence it matters: LongMemEval makes knowledge updates and temporal reasoning two of five abilities and shows time-aware indexing helps temporal recall (6.8-11.3%).
- Zep's LongMemEval breakdown (gpt-4o-mini, https://arxiv.org/html/2501.13956): temporal reasoning 36.5% full-context vs 54.1% Zep; knowledge-update 76.9% vs 74.4% (a decline); with gpt-4o knowledge-update 78.2% to 83.3%. So the graph helps temporal questions clearly, and knowledge-update inconsistently. Vendor result.
- No source found that isolates supersede-vs-overwrite as an ablation. That the benefit comes from the validity window itself is not shown.
- Generative Agents and OpenClaw use recency decay in ranking instead of explicit validity (sources above).

## Multi-tenant, cost, privacy

- Namespaces: LangMem templates `{user_id}` into the namespace; Mem0 scopes by user_id/agent_id/run_id/metadata (opened: https://docs.mem0.ai/core-concepts/memory-operations/delete). Graphiti `group_id` is not enforced by the reference servers: "Any caller can read, change, or delete data in any `group_id`." Isolation is the integrator's job (https://github.com/getzep/graphiti).
- Letta shared blocks: last write wins under concurrent writers; `read_only` for shared reference.
- Deletion: Mem0 delete by id, batch up to 1000, `delete_all(user_id=...)`; empty filters raise an error in current versions, "Earlier versions wiped all project memories." ChatGPT: deleting a chat does not delete its memories; delete in Manage Memory. Graphiti invalidates rather than deletes, so right-to-forget needs a separate hard-delete path (my inference, not stated by the source).
- Cross-user leakage incident, general infrastructure: OpenAI 2023-03-20 outage, a redis-py asyncio bug let users see other users' chat-history titles; ~1.2% of Plus subscribers had payment-related info exposed (secondary reports, snippets only, unverified): https://openai.com/index/march-20-chatgpt-outage/ . No leakage incident specific to a memory feature found.
- Poisoning: MINJA reports 98.2% average injection success into an agent's memory through queries only, 76.8% attack success (search snippet, unverified): https://arxiv.org/abs/2503.03704 . Follow-up (EHR agents): moderation and sanitisation "largely ineffective" per search snippet: https://arxiv.org/html/2601.05504
- Cost per write: Mem0 = extraction call + per-candidate update call (above). Graphiti = multiple LLM structured-output calls per episode; no figure given. Letta Dreaming review mode uses extra tokens; LangMem background mode defers cost off the latency path. No published dollars-per-write figure found for any system.
- Read cost: Mem0 ~1.8k tokens/query, Zep ~1.6k vs 26k-115k full-context. Latency: Mem0 p95 search 0.2 s, total 1.4 s; Zep 3.2 s average total (IQR 1.3 s).
- ChatGPT's own design injects every saved fact each turn with no retrieval (reverse-engineered), a cheap point in the design space.

## Sources
- https://docs.letta.com/guides/agents/memory-blocks (opened)
- https://docs.letta.com/guides/agents/architectures/sleeptime (opened)
- https://arxiv.org/html/2504.13171v1 (snippet)
- https://latent.space/wiki/letta-ai-558a42a5/ (snippet)
- https://langchain-ai.github.io/langmem/concepts/conceptual_guide/ (opened)
- https://arxiv.org/abs/2309.02427 (abstract opened)
- https://openai.com/index/memory-and-new-controls-for-chatgpt/ (opened)
- https://llmrefs.com/blog/reverse-engineering-chatgpt-memory (opened)
- https://gigazine.net/news/20251226-reverse-engineered-chatgpt-memory-system (snippet)
- https://futurism.com/artificial-intelligence/chatgpt-memory-ai-psychosis (snippet)
- https://arxiv.org/html/2604.13860v2 (snippet)
- https://community.openai.com/t/memory-context-corruption-contradiction-in-chatgpt-gpt-4-5/1144222 (snippet)
- https://macrumors.com/2026/03/02/anthropic-memory-import-tool/ (snippet)
- https://arxiv.org/html/2504.19413 and /abs/2504.19413 (opened)
- https://mem0.ai/library/agent-memory/ai-memory-benchmarks-in-2026 (snippet)
- https://github.kxpsado.workers.dev/jamebobob/mem0-vigil (snippet)
- https://dev.to/mukesh_13/mem0-auto-resolves-memory-conflicts-for-you-until-it-silently-deletes-one-you-still-need-4f4m (snippet)
- https://docs.mem0.ai/core-concepts/memory-operations/delete (opened)
- https://arxiv.org/html/2501.13956 and /abs/2501.13956 (opened)
- https://github.com/getzep/graphiti (opened)
- https://www.getzep.com/blog/lies-damn-lies-statistics-is-mem0-really-sota-in-agent-memory/ (opened)
- https://www.letta.com/blog/benchmarking-ai-agent-memory (403; snippet)
- https://penfieldlabs.substack.com/p/we-audited-locomo-64-of-the-answer (403; snippet)
- https://arxiv.org/abs/2410.10813 and https://arxiv.org/html/2410.10813 (opened)
- https://arxiv.org/html/2603.04814 (opened)
- https://arxiv.org/html/2511.10523v1 (snippet)
- https://arxiv.org/abs/2502.12110, /2506.06326, /2405.14831 (abstracts opened)
- https://arxiv.org/html/2304.03442 (opened)
- https://docs.openclaw.ai/concepts/memory-builtin (opened)
- https://dev.to/clawsetup/hybrid-local-memory-in-openclaw-setupclaw-basic-setup-bm25-vectors-sqlite-vec-local-3184 (snippet)
- https://blogs.oracle.com/developers/hybrid-search-for-oracle-ai-agent-memory-combining-semantic-recall-with-exact-match, https://redis.io/blog/hybrid-search-benefits-rag-systems/, https://www.elastic.co/search-labs/kr/blog/agent-memory-elasticsearch (snippets)
- https://openai.com/index/march-20-chatgpt-outage/ (snippet)
- https://arxiv.org/abs/2503.03704, https://arxiv.org/html/2601.05504 (snippets)
