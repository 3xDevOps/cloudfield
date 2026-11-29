# CPU per session: one page

Full plan: [`docs/plans/2026-11-29-session-cpu.md`](../../docs/plans/2026-11-29-session-cpu.md).
Nothing is built. Everything below was measured in a one-CPU session
sandbox or read from the code; nothing could be measured on two CPUs and
the server itself could not be read.

## The recommendation

1. Nobody should choose CPU. It stays one number per server that an admin
   sets. One CPU is how your server is set up; Cloudfield's default is up
   to 8.
2. One CPU hurts some checks and not others. Go unit tests compute 19% of
   the time; «RLINE» The dashboard's unit tests do need a second CPU: 16
   to 18 minutes at 94% busy.
3. Measure before raising it: read four things on the server, and run the
   same checks in three sessions at 1, 2 and 4 CPUs side by side. One
   evening.
4. Memory decides. Your sessions are stopped for memory, not CPU, and
   more CPUs raise what a session uses at once. So two CPUs goes to a few
   sessions first, with a stop rule on freezes and saves.
5. Build three small things before that: show on a session that it is
   held back, frozen or saved (to you and to the agent); stop a launch
   from asking for more than the server allows; count VMs that are saved
   while a check still runs in them.

The bigger delay is the merge queue: a merged pull request spent a median
117 minutes in it, and 36% of queue runs failed, mostly in jobs no
session can run. How much of the 211 minutes before "ready" is waiting on
CPU could not be measured.

## Phases

| Phase | What | Cost | Useful alone because |
| --- | --- | --- | --- |
| 0 | «RPHASE» Read the server (10 minutes). Three matched sessions at 1, 2, 4 CPUs | an evening, no server change | replaces every guess in the plan |
| 1 | Show held back, frozen, saved on the session and to the agent. Clamp launch limits to the server's. Count saves under a running check, then hold those VMs for a bounded time | three changes, the first medium, the others small | a slow session can be told from a slow test; a launch can no longer ask for 64 CPUs or 200 GiB |
| 2 | Two CPUs for a few lead sessions beside one-CPU ones, three days, stop the same day if freezes or saves leave last week's range. If it held: two as the server's number | nothing to build | first real answer to "does it help, and what does it cost the others" |
| 3 | Only if 2 held and sessions still wait: four; a CPU share per member if several members work at once; no spare VM while CPU is short | medium | each step gated by phase 1's figures |

Not to build: a CPU option on launches, the CLI or sub-sessions; machine
sizes; adding CPUs to a running VM; bursts on request; a build service.

## Decisions only you can make

1. **May anyone but an admin raise a session's CPU or memory?** Today any
   member can, without limit. Recommended: no.
2. **Why is the server at one CPU, and may sessions get two if the trial
   holds?** Recommended: allow the trial; keep one if the reason was
   memory and memory has not changed.
3. **Who reads the server and runs the three matched sessions?** No
   session can read the host. Recommended: do it before anything is
   built; the commands are in the plan, phase 0.
4. **Run this repository's Go tests four packages at a time?**
   Recommended: «R1»
5. **Build phase 1 before any trial?** Recommended: yes, the "held back,
   frozen, saved" lines first.
6. **Is fairness between members worth it now?** It would put all your
   own sessions, leads and sub-sessions, in one share against any other
   member's. Recommended: not now.
7. **Look at the merge queue next?** Recommended: yes, as its own piece
   of work.

## What three reviewers changed

A systems engineer (Opus), a product person (Opus) and `omp` on
`openai-codex/gpt-6.2-astra` attacked the first draft: 36 findings, 8
blocking. The draft's "free" test speed-up had not been measured with the
race detector that `make test` uses; its two-CPU trial could not have
detected harm or been undone; its fairness change could have disabled the
memory brake; its idle-check fix would have kept every dev server's VM
awake. All four are fixed in the plan; five suggestions were rejected,
with reasons, in the plan's Review section.
