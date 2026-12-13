# Sandbox lifecycle: proof on a throwaway server built from main

Built from main at `0e7361754` ("feat(server): bound the disk one session can use") in `/tmp/cfproof-build`: server,
CLI and dashboard (`bun run build` unmodified, Go binaries with `-X version.Commit=0e7361754`). Everything ran on
loopback inside this sandbox and was torn down afterwards. Test data only. The harness that made it is in
`/root/clo88/final-harness` (`lib/up.mjs`, `zzseed/main.go`, `lib/docker-standin.mjs`, `shoot.mjs`, `cli.sh`, `down.sh`).

## What ran

- One server (`aether-server serve --config /dev/null --git-view=false --min-free-disk -1`) and alice's
  `cloudfield gui` gateway; alice (super_admin), bob and carol signed in with `seedmember` + `edge.link`; workspaces
  `project` and `website`, each with a pushed `main`.
- 21 seeded sessions, Standard and Enhanced: ended (completed, failed, closed), open with no sandbox ("No sandbox
  since"), asleep, removed at the disk limit, archived, and a closed parent with three subsessions.
- The pictures are the real dashboard on that server, dark mode, 1440x900 (`-desktop`) and 390x844 (`-390`, touch).
  `shoot.mjs` changes no request or socket answer (no `page.route`, no `routeWebSocket`); it only sets the browser's
  active workspace preference to `project`.
- `transcript.txt`: the CLI as alice against the same server. `e2e.txt`: the end-to-end specs.

## How the states were made (read this before trusting a picture)

No session can start here (no Docker, no sudo, no KVM), so every state was written into the server's data directory
the way the server writes it, then read back by the server itself:

- Session rows through `internal/store`; kept conversation files through `acphost.Log` (`transcripts/<run>.items.jsonl`);
  terminal recordings through `ptyhost` (`transcripts/<run>.cast` and `.screen`); scheduler records
  (`scheduler/<run>.json`) for the asleep, released and disk-removed sessions, in the server's own format.
- The server reads scheduler records only when it starts, so it was stopped, seeded and started again. A server with
  members refuses to start without Docker (its terminal recovery lists containers and fails on
  `failed to connect to the docker API`). For that one restart a stand-in socket (`lib/docker-standin.mjs`, set as
  `DOCKER_HOST`) answered `/_ping` and an empty container list and HTTP 500 to everything else; it was stopped as soon
  as the server listened. Every Docker call after that met no daemon. That is why errors in the pictures read
  `[redacted]` or `unix:///tmp/cfproof-run/docker.sock` instead of `/var/run/docker.sock`.
- Idle sessions were seeded as the server leaves them after a turn ends (needs-attention, `turn ended without a report`,
  agent waiting). Completed subsessions were seeded as reviewed: the parent's close settles unreviewed completed
  children, and with no checkout behind a seeded session the server then closes them as "evidence unavailable".
- Subsessions were added after the restart, with the server running.

## What this run could NOT exercise (no sandbox can start here)

- Any sandbox start: launch, Resume of an ended session into a fresh sandbox, Resume and send delivering its message,
  the start steps (Starting sandbox, Checking out the branch, Reopening the conversation), and Retry after a failed
  start. Every Resume was refused by the server before a start (`run.resume` HTTP 503, "host capacity unavailable"),
  so the session stayed as it was and the product shows "Resume failed" with Dismiss, not Retry.
- That a resumed conversation is reopened and never replaced, and that a Standard session's agent stops and starts
  again: both need a running sandbox. The kept conversation files are shown only as the server reading them back.
- A session's end saving its work to the branch and deleting the sandbox: the ended sessions were seeded already ended.
- The 48 hour idle release and the removal at the disk limit actually happening: both states were seeded as their
  results. `cloudfield free` on an asleep session started a real release that cannot finish here (it retries
  "Removing the sandbox", see `freeing-after-cli-free-*.png`).
- Sizes: no sandbox was measured, so Details shows no "Sandbox size" row and Insights > Storage shows no
  "Sessions by size" list (the dashboard renders that block only when the server reports sessions). The disk-limit
  numbers in the pictures (33.1 GB of 32.0 GB) are seeded text the server repeats.
- 37 end-to-end tests skipped themselves for want of Docker (listed in `e2e.txt`).

## Files

| File | What it shows |
| --- | --- |
| `README.md` | This file. |
| `transcript.txt` | CLI as alice: `status`, `sessions` (SANDBOX column), `sessions <id>` for ended, no-sandbox, asleep and disk-removed sessions, `--archived`, `--needs-you`, `discard/resume/free --help`, `resume` on two ended sessions (server's refusal), `free` on a no-sandbox and an asleep session, then the asleep one releasing. |
| `e2e.txt` | Spec results: 33 passed, 0 failed, 37 skipped (no Docker); how they ran. |
| `ended-chat-desktop.png`, `ended-chat-390.png` | Completed Enhanced session: kept conversation, header Resume, finish box with Mark complete / Resume / Review later, live message box. |
| `ended-typed-desktop.png`, `ended-typed-390.png` | The same with text typed: the send button becomes "Resume and send". |
| `ended-terminal-desktop.png`, `ended-terminal-390.png` | Completed Standard session: recorded terminal screen, "Sandbox removed · read-only", header and finish box Resume. |
| `board-desktop.png`, `board-390.png` | Board: Finished cards each with Resume; the disk-removed session in Needs you with Resume; no-sandbox cards with Resume. |
| `lanes-desktop.png`, `lanes-390.png` | Lanes (24h): Resume on every finished and no-sandbox lane. |
| `needs-you-desktop.png`, `needs-you-390.png` | Needs you: "Sandbox removed at its disk limit: 33.1 GB of 32.0 GB" with Resume and Open; Finished: review rows with Resume. |
| `sidebar-desktop.png`, `sidebar-390.png` | Sidebar at rest (desktop; Resume shows on hover) and the phone Sessions list, which shows Resume on ended and no-sandbox rows. |
| `sidebar-hover-desktop.png` | Hovering a closed session's sidebar row: Resume on the row and its card. |
| `overview-desktop.png`, `overview-390.png` | All workspaces: Resume on every row that can resume (none on asleep rows). |
| `palette-archived-desktop.png`, `palette-archived-390.png` | Palette search "SQLite" finds the archived session under Archived. |
| `archived-opened-desktop.png`, `archived-opened-390.png` | That archived session opened from the palette: Resume, Restore, header Resume. |
| `subsessions-desktop.png`, `subsessions-390.png` | Closed parent's Details: Subsessions list with Resume on each ended subsession. |
| `subsession-dialog-desktop.png`, `subsession-dialog-390.png` | Resume on a subsession of the ended parent: "Resume this subsession?" with its parent / on its own / Cancel. |
| `nosb-chat-desktop.png`, `nosb-chat-390.png` | Enhanced session with no sandbox: "No sandbox since 12:48 PM", "Your message waits until the sandbox is up", Resume. |
| `nosb-terminal-desktop.png`, `nosb-terminal-390.png` | Standard session with no sandbox: "No sandbox since 02:48 PM · type to start a new one" over its recorded screen. |
| `nosb-details-desktop.png`, `nosb-details-390.png` | Details of the no-sandbox session: Sandbox "None" (no size row, nothing measured). |
| `asleep-enhanced-desktop.png`, `asleep-enhanced-390.png` | Asleep Enhanced session: "Asleep since 04:13 PM" with Resume; Details "Saved to disk while asleep". |
| `asleep-standard-desktop.png`, `asleep-standard-390.png` | Asleep Standard session in its Chat view: the same Asleep row. |
| `asleep-terminal-wake-failed-desktop.png`, `asleep-terminal-wake-failed-390.png` | Opening that session's Terminal woke it: "Wake failed" with the server's Docker error, Resume and Retry. |
| `asleep-terminal-wake-failed-open-desktop.png`, `asleep-terminal-wake-failed-open-390.png` | The Wake failed row opened: full error plus the asleep explanation. |
| `disk-removed-desktop.png`, `disk-removed-390.png` | Session removed at its disk limit: header and callout "Sandbox removed at its disk limit · 33.1 GB of 32.0 GB", Needs you item, Details "Removed at its disk limit". |
| `storage-desktop.png`, `storage-390.png` | Insights > Storage on this server: Cloudfield data, Docker storage unknown with the real Docker error. |
| `storage-end-desktop.png`, `storage-end-390.png` | The end of Storage: container sizes not measured; no "Sessions by size" block. |
| `resume-failed-enhanced-before-desktop.png`, `resume-failed-enhanced-before-390.png` | Before pressing Resume: completed Enhanced (desktop), closed Enhanced with no kept conversation (phone). |
| `resume-failed-enhanced-desktop.png`, `resume-failed-enhanced-390.png` | After one Resume press: "Resume failed · host capacity unavailable ..." above the message box, Dismiss. |
| `resume-failed-enhanced-open-desktop.png`, `resume-failed-enhanced-open-390.png` | That row opened: the full server error. |
| `resume-failed-standard-before-desktop.png`, `resume-failed-standard-before-390.png` | Before pressing Resume: completed Standard (desktop), failed Standard (phone). |
| `resume-failed-standard-desktop.png`, `resume-failed-standard-390.png` | After one Resume press: "Resume failed" at the top of the terminal, Dismiss. |
| `resume-failed-standard-open-desktop.png`, `resume-failed-standard-open-390.png` | That row opened: the full server error. |
| `freeing-after-cli-free-desktop.png`, `freeing-after-cli-free-390.png` | After `cloudfield free` on the asleep Enhanced session: "Freeing the sandbox", work saved to its branch, removal retrying with the Docker error. |

`freeing-after-cli-free-390.png` and `nosb-details-desktop.png` show "Your other tab controls": alice's previous
browser held control of that session seconds earlier.

## What looked wrong

1. The release error is not redacted the way the others are: `freeing-after-cli-free-*.png` and the `release failed`
   line in `transcript.txt` print `unix:///tmp/cfproof-run/docker.sock`, while resume and wake errors print `[redacted]`.
2. Opening an asleep Standard session's Terminal tab woke it at once, with no typing (`asleep-terminal-wake-failed-*`),
   while `cloudfield sessions <id>` says it sleeps "until a message, a typed terminal, cfd ssh or cfd resume wakes it".
3. On the second visit (phone, after the desktop wake failed) the terminal row reads `ptyhost: no terminal for session`
   with Retry instead of the wake error (`asleep-terminal-wake-failed-390.png`, `...-open-390.png`).
4. A refused Resume shows Dismiss, not Retry (`resume-failed-*`); pressing Resume again is the retry.
5. Phone: the opened "Resume failed" row opens upward into a short scroll area that cuts the error mid-sentence
   (`resume-failed-enhanced-open-390.png`, `resume-failed-standard-open-390.png`).
6. The board's and sidebar's "Working" group holds five sessions that all read "Turn ended", three with no sandbox
   (`board-desktop.png`, `sidebar-desktop.png`).
7. Minor: an inline code span followed by a colon renders with a gap (`src/reports : 12 pass` in `ended-chat-*.png`);
   the phone terminal fits 80 columns into 390 px, so the recorded screen is very small (`ended-terminal-390.png`).

Not a bug: asleep sessions show no Resume on board cards and rows. `web/src/lib/resume.ts` does this on purpose
("An open session that is only asleep gets none: using it wakes it").
