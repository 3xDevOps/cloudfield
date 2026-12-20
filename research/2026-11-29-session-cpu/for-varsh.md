# CPU per session: one page

Full plan: [`engineering/plans/2026-11-29-session-cpu.md`](../../engineering/plans/2026-11-29-session-cpu.md).
Nothing is built. Everything below was measured in a one-CPU session
sandbox or read from the code. Nothing could be measured on two CPUs, and
the server itself could not be read.

## The recommendation

1. Nobody should choose CPU. It stays one number per server that an admin
   sets. One CPU is how your server is set up; Cloudfield's default is up
   to 8.
2. One CPU hurts some checks and not others. Go unit tests compute 19% of
   the time and mostly wait; the dashboard's unit tests are 94% busy for
   16 to 18 minutes and need a second CPU; lint and compiling are in
   between.
3. Measure before raising it: one read of the server (15 minutes) and the
   same checks in three sessions at 1, 2 and 4 CPUs side by side (an
   evening). Nothing here ran above one CPU.
4. Memory decides. Your liaison reports sessions frozen and saved for
   memory, not CPU, and more CPUs raise what a session uses at once. So
   two CPUs goes to a few sessions first, beside one-CPU ones, with a
   stop rule on freezes and saves.
5. Build three things before that: show on a session that it is held
   back (waiting for CPU), frozen or saved to disk (stopped for memory),
   to you and to the agent; stop a launch from
   asking for more than the server allows; count VMs that are saved
   while a check still runs in them.

More CPU does not touch the merge queue: a merged pull request spent a
median 117 minutes in it and 36% of queue runs failed. How much of the
211 minutes before "ready" is waiting on CPU could not be measured.

## Phases

| Phase | What | Cost | Useful alone because |
| --- | --- | --- | --- |
| 0 | Read the server. Three matched sessions at 1, 2, 4 CPUs. An option to run Go tests four packages at a time | an evening; no server change | replaces every guess in the plan |
| 1 | Show held back, frozen, saved on the session and to the agent. Clamp launch limits to the server's. Count saves under a running check, then hold those VMs for a bounded time | three changes: the first medium, the others small | a slow session can be told from a slow test; a launch can no longer ask for 64 CPUs or 200 GiB |
| 2 | Two CPUs for a few lead sessions beside one-CPU ones, three days; stop the same day if freezes, saves or the others' waits for CPU leave last week's range. If it held, two becomes the server's number | nothing to build | the first real answer to "does it help, and what does it cost the others" |
| 3 | Only if 2 held and sessions still wait: four CPUs; a CPU share per member if several members work at once; no spare VM while CPU is short | medium to large | each step is gated by phase 1's figures |

Not to build: a CPU option on launches, the CLI or sub-sessions; machine
sizes; adding CPUs to a running VM; bursts on request; a build service.

## Decisions only you can make

Decided on 2026-11-30: every recommendation below stands. The host read
(3) comes before anything in phases 2 and 3 is built; phase 1 is built
first (5).

1. **May anyone but an admin raise a session's CPU or memory?** Today any
   member can, without limit. Recommended: no.
2. **Why is the server at one CPU, and may sessions get two if the trial
   holds?** Recommended: allow the trial; keep one if the reason was
   memory and memory has not changed.
3. **Who reads the server and runs the three matched sessions?** No
   session can read the host. Recommended: do it before anything is
   built; the commands and the script are in the plan, phase 0.
4. **Run this repository's Go tests four packages at a time?**
   Recommended: as an option, not the default. Without the race detector
   it is close to free (a quarter to a half less time). With it, it saves 12 of 31
   minutes and costs 1.2 GiB more memory and a full CPU while it runs.
5. **Build phase 1 before any trial?** Recommended: yes, the "held back,
   frozen, saved" lines first.
6. **Is fairness between members worth it now?** It would put all your
   own sessions, leads and sub-sessions, in one share against any other
   member's, and it moves every VM's cgroup, which the memory brake
   depends on. Recommended: not now.
7. **Look at the merge queue next?** Recommended: yes, as its own piece
   of work.

## What review changed

A systems engineer (Opus), a product person (Opus) and `omp` on
`openai-codex/gpt-6.2-astra` attacked the first draft: 36 findings, 8
blocking; a fourth Opus check of the revision found ten more. The draft's
"free" test speed-up had not been measured with the race detector that
`make test` uses; its two-CPU trial could not have detected harm or been
undone; its fairness change could have disabled the memory brake; its
idle-check fix would have kept every dev server's VM awake. All are fixed
in the plan. Five suggestions were rejected, with reasons, in the plan's
Review section.
