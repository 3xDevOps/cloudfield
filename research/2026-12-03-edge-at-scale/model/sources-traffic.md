# Traffic model sources: per-activity byte figures

Collected 2026-12-03. Part A is this repository (file and line at the working
tree's `HEAD`, `6f177c29b`, unless a commit is named). Part B is published
sources, each read on 2026-12-03. "Inference" marks arithmetic done here on a
sourced number. Nothing was measured on a live server or the hosted edge.

## A. This repository

### A1. Measured numbers

The dashboard measurements come from the research of PR #1175, which is not on
`main`: it is in commit `e8c0815e2`
(`git show e8c0815e2:research/2026-11-26-dashboard-performance/README.md`),
abbreviated `DP/` below. They were taken "in a sandbox (1 CPU) against a real
`aether-server` and a real `cloudfield gui` gateway holding one seeded store"
(`DP/README.md:4-6`). The seed "repeats more than real data; the real ratio is
not established" (`DP/README.md:37`).

| figure | value | unit | what it is | source |
| --- | --- | --- | --- | --- |
| 1,000-event `workspace.timeline` page | 356,410 | bytes | uncompressed JSON of one Lanes history page | `DP/evidence/payload-sizes.txt:1` |
| same page, gzip -6 | 21,634 | bytes | 16x smaller; nothing compresses it on the wire today | `DP/evidence/payload-sizes.txt:1`, `DP/README.md:37` |
| `run.list`, 600 sessions | 350,941 | bytes | uncompressed; 23,543 gzipped | `DP/evidence/payload-sizes.txt:2` |
| one session in `run.list` | 585 | bytes | average over 600 seeded sessions | `DP/evidence/payload-sizes.txt:5` |
| one `run.status` reread event | 385 | bytes | average over 658 rereads in a page | `DP/evidence/payload-sizes.txt:3` |
| one event (page average) | 356 | bytes | inference: 356,410 / 1,000 | `DP/evidence/payload-sizes.txt:1` |
| cold open of the dashboard | 25 requests, 368 | KB | 95% of it `run.list`, 4 serial waves | `DP/README.md:38` |
| reload on a session | 37 | requests | `budget.get` 8 times | `DP/README.md:38` |
| Lanes, 24h window | 12 requests, 4.44 | MB | uncompressed JSON, seeded busy workspace, before the reread filter | `DP/README.md:15` |
| Lanes, leave and return | 2 requests, 745 | KB | small workspace | `DP/README.md:39` |
| idle open session view | 10 | requests / 30 s | polls: `dev.terminal.list`, `run.room.status`, `presence.heartbeat`, `disk` | `DP/README.md:40` |
| reread rate of a waiting session | up to 1 | per minute | documented upper bound, the seed's assumption | `DP/README.md:34`, `DP/README.md:52-54` |
| seeded event mix, busy workspace, 1 h | 1,163 rereads, 148 status, 161 mail, 166 acks | events | synthetic seed, not a real server | `DP/evidence/seed-summary.txt` |
| one gateway call on a 150 ms link | 453 → 152 | ms | 3.0 round trips before channel reuse (#1178), 1 after | `DP/README.md:35` |
| stream first byte | 4 | round trips | "from code", not measured | `DP/README.md:35` |
| server time, 1,000-event page / `run.list` | < 16 | ms median | idle host | `DP/README.md:43-45` |
| slowest `run.room.post` through the local gateway over SSH | 57 (p99 42) | ms | under load; edge round trips "were not measured" | `docs/dashboard-frontend.md:1833-1836` |
| event held in the browser | about 0.3 | KB | memory per Lanes event | `docs/dashboard-frontend.md:2330` |
| connector `tools/list` | 20,953 | bytes | whole JSON, 35 tools; names, descriptions and schemas are 14,814 bytes, largest tool 2,041 | `docs/chatgpt-plugin.md:163-166` |
| session sandbox, agent only | 6 | % of one CPU | machine busy 17.7 s of 300 s, no sub-agents | `research/2026-11-29-session-cpu/measurements/summary.md` (`agent-only-300`), `docs/plans/2026-11-29-session-cpu.md:256-259` |
| started session VM, no agent | 139 to 140 | MiB | memory held, VM tests | `docs/install.md:78` |
| session VM overhead | at most 265 | MiB | kernel and helper at a 3 GiB limit | `research/2026-11-29-session-cpu/evidence/07-main-recheck.md:96-98` |
| CI cache archives | ~384, ~425, ~164 | MB | Go modules, Go build, bun caches restored by CI | `research/2026-11-29-session-cpu/evidence/02-ci-timings.md:175-180` |
| this repository's pack | 144.81 | MiB | `git count-objects -vH` in this checkout (106,653 objects, all remote branches); run 2026-12-03, `nproc` 8 | measured here |
| example regional latency | 85 / 12.3 | ms | documentation example output, not a measurement | `docs/edge.md:1777` |

### A2. Constants that fix traffic volume

| figure | value | unit | what it is | source |
| --- | --- | --- | --- | --- |
| edge control ping | 20 | s | server-to-edge control WebSocket ping interval | `internal/edge/proto/limits.go:54` |
| edge control idle timeout | 60 | s | edge marks a server offline after this without control traffic | `internal/edge/proto/limits.go:55` |
| control reconnect backoff | 1 to 60 | s | | `internal/edge/proto/limits.go:56-57` |
| regional measure | 10 | min | server re-measures edge and regional relays | `internal/edge/proto/limits.go:64` |
| directory push | 5 s / 1 min | | relay `directoryInterval`, agent `directoryRefresh` | `internal/edge/relay/relay.go:136`, `internal/edge/agent/agent.go:81` |
| max control message | 1,048,576 | bytes | one control-channel message | `internal/edge/proto/control.go:15` |
| grant | 8,192 max, 60 s life | bytes | signed grant sent with each relayed connection | `internal/edge/proto/grant.go:31-36` |
| gateway SSH keepalive | 30 | s | `keepalive@openssh.com` sent only after 30 s without a byte from the server; dropped after 10 intervals (5 min) | `internal/localgw/backend.go:60-74`, `internal/cli/dial.go:173` |
| sync daemon keepalive | 30 | s | same SSH global request | `internal/syncd/syncd.go:33`, `:392` |
| sync daemon push / catch-up | 15 s / 5 min | | default intervals | `internal/syncd/syncd.go:34-35` |
| browser WebSocket ping | 30 s (pong within 60 s) | | gateway to browser, local leg, not through the edge | `internal/webgate/socket.go:33-34` |
| relay splice buffer | 32 | KiB per direction | read again only after the previous write; back-pressure by TCP | `internal/edge/relay/splice.go:14-18` |
| throttled rate | 256 | KiB/s, all splices together | after `--egress-budget` is spent; chunk 4 KiB; "at most about 650 GiB more in a 31-day month" | `internal/edge/relay/relay.go:138-144`, `docs/edge.md:1962-1969` |
| egress count | both directions, no TLS framing | | what `aether_edge_egress_month_bytes` counts | `docs/edge.md:1964-1968` |
| spliced stream idle timeout | none | | "an idle terminal is legitimate" | `internal/edge/proto/limits.go:8-9` |
| SSH connections | 48 per server, 16 per device | | relay limits | `internal/edge/proto/limits.go:12`, `:25` |
| MCP connections | 8 per server, 16 waiters, 4 long calls | | `KindHTTP`, one request at a time each | `internal/edge/proto/limits.go:16-24` |
| MCP idle connection | 30 | s | edge closes an idle `KindHTTP` connection | `internal/edge/proto/limits.go:53` |
| MCP request body | 1,048,576 | bytes | `413` above it | `internal/edge/proto/api.go:117`, `internal/edge/relay/http.go:141`, `docs/edge.md:872` |
| edge API request body | 65,536 | bytes | | `internal/edge/proto/api.go:113` |
| connector results | 4 KiB text; 6,000 bytes a file, 12,000 a page | | cuts applied by the server | `docs/connectors.md:1020`, `:460-462` |
| gateway JSON body | 1 | MiB | ordinary `/api/v1` and `/local/v1` calls | `internal/webgate/api.go:20`, `docs/local-gateway.md:387` |
| file calls | 64 MiB decoded, 96 MiB body | | `home.upload`, `home.download`, `files.upload`, `terminal.file` | `docs/local-gateway.md:1970-1974` |
| SSH frame admission | 64 | KiB | larger frames need a separate admission (2 global, 1 per member) | `docs/local-gateway.md:1981-1982` |
| terminal read | 4,096 | bytes | one read from an attach | `internal/ptyhost/ptyhost.go:57` |
| terminal replay ring | 1 | MiB | newest output kept and replayed on attach | `internal/ptyhost/ptyhost.go:60`, `docs/terminal.md:532-539` |
| terminal screen bootstrap | 200 scrollback rows; 1,048,576 cells max | | what the dashboard gets on attach instead of the transcript | `internal/ptyhost/screen.go:21`, `docs/local-gateway.md:3051-3062` |
| keeper terminal chunk | 32 | KiB | | `internal/acpkeeper/term.go:18` |
| terminal client frame | 64 | KiB | browser to gateway | `internal/webgate/socket.go:19`, `docs/local-gateway.md:3144` |
| `terminal exec` output | 1 MiB, 10 min | | | `docs/terminal.md:587` |
| transcript flush | 2 | s | to disk, not the wire | `internal/ptyhost/transcript.go:23` |
| agent text flush | 16 ms or 2 KiB | | ACP text is batched before an item is written | `internal/acphost/project.go:17-18` |
| ACP item frame | 32 KiB cut; replay window 200 | | one frame per item; larger is truncated | `docs/local-gateway.md:3361-3363`, `internal/acphost/session.go:620` |
| event replay batch / bus buffer | 512 / 256 | events | | `internal/events/inproc.go:16`, `internal/events/bus.go:100` |
| browser preview frame | 16 KiB metadata + 2 MiB image | | one WebSocket message | `internal/protocol/development_stream.go:14-15` |
| dashboard polls | shells 2 s visible / 10 s hidden; presence 10 s; team heartbeat 15 s; system stats 5 s; ports 3 s; merge and waiting launch 5 s; push activity 20 s | | timers in the page; each is one gateway call | `web/src/routes/run/shells.tsx:21`, `web/src/routes/run/room.ts:11`, `web/src/routes/team/sync.ts:13`, `web/src/routes/insights/system/use-system-stats.ts:9`, `web/src/routes/browser/ports.tsx:17`, `web/src/store/sync.ts:899-900`, `web/src/lib/push.ts:126` |
| Lanes history | 1,000 a page; budget 5,000 / 10,000 / 25,000 events | | by window | `docs/dashboard-frontend.md:2326-2330` |
| coordination | body 4 KiB, batch 16 KiB, request line 64 KiB | | agent mail | `research/2026-11-27-multi-machine/evidence/02-agent-coordination.md:72`, `internal/coord/socket.go:64` |

### A3. Not established in this repository

- Dashboard bundle size: `web/dist` is empty here and no document states it.
  `DP/README.md:62` lists "bundle and font loading" as not measured.
- Terminal output rate (bytes/s) of any real session; bytes of a keepalive or
  ping on the wire; transcript size of a real session.
- Per-connection memory or CPU of the relay. Only the 32 KiB splice buffer per
  direction is fixed by code.
- Round-trip time or throughput through the hosted edge
  (`DP/README.md:55-56`; `docs/dashboard-frontend.md:1835`).
- Size of a real workspace's clone, fetch or push; size of a real `aether.db`.
- The real event mix of a live server (`DP/README.md:51-54`).

## B. Published figures (all read 2026-12-03)

| figure | value | unit | what it is | source |
| --- | --- | --- | --- | --- |
| SSH minimum packet | about 28 | bytes | "The minimum packet size is in the order of 28 bytes (depending on negotiated algorithms)." | RFC 4253 §5.3, https://www.rfc-editor.org/rfc/rfc4253.txt |
| one keystroke on the wire, SSH over TCP/IP | about 51 | bytes | "The minimum size of a TCP/IP header is 32 bytes. Thus, the increase is actually from 33 to 51 bytes (roughly)." Per direction, before the echo and the ACK | RFC 4253 §5.3, same URL |
| SSH packet format | 4 + 1 + payload + ≥4 padding + MAC | bytes | "There MUST be at least four bytes of padding."; "The minimum size of a packet is 16 (or the cipher block size, whichever is larger) bytes (plus 'mac')." | RFC 4253 §6, same URL |
| SSH maximum packet | 32,768 payload / 35,000 total | bytes | "uncompressed payload length of 32768 bytes or less", "total packet size of 35000 bytes or less" | RFC 4253 §6.1, same URL |
| OpenSSH interactive pacing | 20 | ms | "sending interactive traffic at fixed intervals (default: every 20ms) when there is only a small amount of data being sent." (`ObscureKeystrokeTiming`, added in 9.5; the page was read through a summarizing fetch, so only this sentence is quoted) | https://www.openssh.org/txt/release-9.5 |
| interactive keystroke rate | 9,986 keystrokes in about 40 | hours | "traces contributed by six users, covering about 40 hours of real-world usage and including 9,986 total keystrokes" | Mosh paper, USENIX ATC 2012, §4, https://mosh.org/mosh-paper.pdf (text extracted from the PDF) |
| Mosh frame rate cap / heartbeat | 50 Hz / 3 s | | "We cap the maximum frame rate at 50 Hz"; heartbeat "interval of 3 seconds" | same paper, §2 |
| GitHub recommended repository size | < 1 GB ideal, < 5 GB | | "We recommend repositories remain small, ideally less than 1 GB, and less than 5 GB is strongly recommended." | https://docs.github.com/en/repositories/working-with-files/managing-large-files/about-large-files-on-github |
| GitHub file limits | 50 MiB warn, 100 MiB block | | "GitHub blocks files larger than 100 MiB." | same URL |
| GitHub repository limits | 10 GB on disk; push 2 GB; object 1 MB recommended, 100 MB enforced; 15 read ops/s | | "This limit is enforced at 2GB."; "The recommended maximum limit is 15 operations per second per repository." Read through a summarizing fetch; the 10 GB cell was returned as a table value, not a sentence | https://docs.github.com/en/repositories/creating-and-managing-repositories/repository-limits |
| named repository sizes | jquery/jquery 40; apple/swift 750; torvalds/linux 4,000 | MB | table "Repo, blobs, trees, commits, Size (MB)"; dated December 22, 2020 | https://github.blog/open-source/git/git-clone-a-data-driven-study-on-cloning-behaviors/ |
| full clone time, same repos | 2 s; 50 s; 5 min | | "T1, full clone"; shallow clone 300 ms; 8 s; 1.2 min. The article gives times, not transferred bytes | same URL |
| Claude SSE text delta | 128 for 5 characters of text | bytes | byte count of the documented example event `content_block_delta` with `"text": "Hello"` (inference: counted here; about 123 bytes of framing per delta) | https://platform.claude.com/docs/en/build-with-claude/streaming |
| Claude SSE ping | 36 | bytes | `event: ping` / `data: {"type": "ping"}`; "Event streams might also include any number of `ping` events." (inference: counted here) | same URL |
| characters per token | about 3.5 on older models; about 30% more tokens on newer | | "a token represents approximately 3.5 English characters"; newer tokenizer "produces approximately 30 percent more tokens for the same text" | https://platform.claude.com/docs/en/about-claude/glossary |
| 1M tokens | about 2.5M | Unicode characters | "1M tokens is roughly 555k words or 2.5M Unicode characters on the current tokenizer" (2.5 characters a token) | https://platform.claude.com/docs/en/about-claude/models/overview |
| max output of one response | 128K | tokens | "Max output: 128K tokens" for the current models | same URL |
| fast mode | up to 2.5x | output tokens/s | "Fast mode delivers up to 2.5x higher output tokens per second"; no absolute rate is given | https://platform.claude.com/docs/en/build-with-claude/fast-mode |
| MCP message size limit | none stated | | the 2025-06-18 transports page gives framing rules and no size limit; "The body of the POST request MUST be a single JSON-RPC request, notification, or response." | https://modelcontextprotocol.io/specification/2025-06-18/basic/transports |
| MCP tool result size limit | none stated | | the tools page says only that servers MUST "Rate limit tool invocations" and clients SHOULD "Implement timeouts for tool calls" | https://modelcontextprotocol.io/specification/2025-06-18/server/tools |
| Claude Code MCP tool output | 25,000 tokens default; warning at 10,000 | | "the default maximum is 25,000 tokens"; "a warning when any MCP tool output exceeds a fixed 10,000 tokens" | https://code.claude.com/docs/en/mcp |
| Claude Code MCP text result | 50,000 characters, up to 500,000 | | "saves a successful result with no image content to a file once it's longer than 50,000 characters"; "up to a hard ceiling of 500,000 characters" | same URL |
| ChatGPT tool list limit | unverified | | this repository cites a forum report of "less than 5000 tokens" and calls it unverified | `docs/chatgpt-plugin.md:152-158` |

### B1. Inferences from the table (not sourced numbers)

- Typing: 9,986 keystrokes / 40 h is 250 keystrokes an hour. At 51 bytes each
  way plus an echo packet and ACKs (roughly 4 TCP segments, 51 + 51 + 32 + 32
  bytes), that is about 166 bytes a keystroke and about 42 KB an hour of typing
  traffic. The paper's users worked in shells, editors and mail; output bytes
  from the host are not in this figure.
- OpenSSH pacing bounds a typing burst at 50 packets a second each way.
- Agent text stream at the model API: about 123 bytes of SSE framing per delta
  event. Bytes an hour need a tokens-per-second figure, which is not
  established, and this stream runs between the session and the model vendor,
  not through the edge. What crosses the edge is Cloudfield's own ACP item
  frames (A2: flushed every 16 ms or 2 KiB, 32 KiB cut).
- A Claude Code MCP result of 25,000 tokens is about 62 KB at 2.5 characters a
  token or 88 KB at 3.5; the 50,000-character rule puts ordinary text results
  at or under about 50 KB. The edge accepts a 1 MiB request body.

### B2. Not established

- Bytes per hour or kbit/s of an interactive SSH session from a measurement
  paper: the Mosh paper gives keystroke counts and latencies, no byte counts.
  Tried: the paper (text extracted locally), RFC 4253, the OpenSSH 9.5 notes.
- Transferred bytes of a typical `git clone`, `fetch` or `push`, and any median
  repository size: the GitHub study reports clone times and on-disk size only.
  git-sizer and kernel.org were not read.
- Output tokens per second of any model as an absolute number: the Anthropic
  models overview gives only "Comparative latency" words and the fast mode
  page only a multiplier. OpenAI's streaming format was not read.
- Size of a real coding-agent transcript: no primary source found or read.
- Any ChatGPT limit on MCP request or response size: the Apps SDK reference
  (https://developers.openai.com/apps-sdk/reference, first 100,000 of 101,427
  characters read) states none.
- The MCP specification states no message size limit in the two pages read;
  other pages of the specification were not read.
