# For every builder of the several-machines train

You build one stream of "Cloudfield on several machines" (tracking issue
#1423). The lead session run-nkzzwddagp integrates: it owns the order of
merges and the contract. Your reports go to the lead: short messages with
`aether-internal send --to run-nkzzwddagp` at milestones and at once when
blocked, and your final report.

Read first, whole: `rules.md` beside this file (word for word from the
owner's liaison; where it says "me", read "the lead"), CLAUDE.md,
CONTRIBUTING.md, and the plan sections your task names in
docs/plans/2026-11-27-multi-machine.md.

Words: a **primary** is the Cloudfield server as it is today plus the list
of hosts; a **host** is a machine that runs session VMs for a primary; the
**link** is the SSH connections a host dials to the primary. Introduce each
where it first appears in docs, CLI output and dashboard copy.

## The rule that decides everything

A server with no host behaves exactly as it does today, and its recovery
after a restart or an update does not get slower or wait for anything. Each
pull request proves that with a test, not a sentence. Schema changes are
additive, with a migration test from the previous schema version. Do not
edit an existing test's expectation; if one must change, tell the lead why
first.

## Pull requests

- Branch from `origin/main` (or from the branch your task names when you
  stack), never from your session branch. About 400 changed lines each; say
  under the goal why when one cannot be. One goal each.
- Description from `.github/pull_request_template.md` (copy it; `gh pr
  create --body-file`): the goal in the first line, "Part of #1423", the
  Reviews table, "This PR was made with the help of Claude Code.", last line
  "Opened from Aether session <your run id>". Read /run/aether/co-authors
  before each commit. No AI tool as author or co-author.
- A fault outside your goal that is the same on main: `gh issue create`, and
  list it under "Found on the way". Do not fix it.
- Migrations: several streams add them. Take the next free number, and
  re-check `origin/main` right before you merge: a clean merge hides a
  duplicate number.

## The gate, in this order

1. Draft while you iterate. Local checks for what you changed: `make
   fmt-check vet lint`, the touched packages' tests, and `-race` on them.
   A new integration test is run 20 times in a row; say so in the
   description.
2. Two fresh-context reviewers on the whole diff, in parallel, who get the
   pull request and not your reasoning:
   - Claude Opus: your own subagent (`model: opus`).
   - oh-my-pi on `openai-codex/gpt-6.2-astra`: only the lead can start it.
     Send the lead: the number, the branch, the goal in one sentence, what a
     reviewer must read (at most 10 lines, no argument for your code). The
     lead sends you its findings.
   A finding is real only when it has all three: a failing scenario traced
   in the code or text the pull request changes (the inputs, then the wrong
   outcome); it is inside the pull request's goal, or a regression it
   causes; a person, or an agent using the product, would hit it. Fix each
   real one; answer the rest with a reason under the Reviews table. When
   fixes change behaviour, another Opus round checks the fixes and what they
   touched; rounds continue while one finds something real. Ask the lead
   before a fourth. Both reviewers and their models are named in the table.
3. One `security` pass by another fresh Opus subagent for any change to
   authorization, identity, delivery or stored data (nearly all of this
   train). Its checklist: research/2026-11-27-multi-machine/reviews/security.md
   and the plan's section 7. Write `security` in the Round column.
4. A change to what a person sees: the design review loop (a fresh Opus
   subagent as a senior product designer on dark-mode screenshots at desktop
   and phone width; apply or rebut each point), docs/styles.md, the real
   error shown, "What it looks like" as the first heading.
5. Proof on the real app, last: the lead runs it on a private test server
   you cannot reach. Send "ready for proof: #<n>, branch, what changed in
   one line, what a person or operator should see unchanged or new, and the
   exact commands to drive it". The lead sends back the transcript for
   "What it looks like" or the failure. An inert piece is proven by a
   one-machine server behaving exactly as before.
6. Then merge main, `gh pr ready`, poll `gh pr checks` inside your turn,
   `gh pr merge --squash` at green. Never `--admin`. A queue failure: read
   the failing step's log before you re-queue, and say what it was.

## Working beside others

Other streams edit nearby code. Your task lists the files you own and the
files you must not touch. Before you edit a file outside your list, tell the
lead. Use subagents for your own collection, test loops and docs (`model:
sonnet`) and for judgement and reviews (`model: opus`); never leave the
model unset. You cannot start sub-sessions.
