# Rules for every collector and reviewer of this research

The question: is the Cloudfield edge (the relay at `edge.cloudfield.ai`,
`docs/edge.md`) the right thing for a fast-growing company to bet on: keep
it, evolve it, or replace part of it. Nobody has decided anything. Do not
assume the answer is "change it".

## Scope

Research only. Build nothing, change nothing that runs: no product code, no
merge, no change to the hosted edge, its hosts, its DNS or its Cloudflare
zone. You write only under `research/2026-12-03-edge-at-scale/` (and the
lead writes `docs/plans/2026-12-03-edge-at-scale.md`). Do not commit, push,
open pull requests or comment on GitHub; the lead does that.

## Evidence

Every claim carries one of:

- a file and line of this repository (`internal/edge/relay/splice.go:41`),
- a measurement you ran and can show (the command, the script path, the
  raw output saved under `research/2026-12-03-edge-at-scale/`),
- a URL you read yourself, with the date you read it (today is 2026-12-03)
  and a short quote or the exact number.

Otherwise write "not established". A vendor's price or limit carries its
URL. Read sources at the source: the vendor's own documentation, pricing
page, engineering blog, source repository or RFC, not a third-party
summary and not your memory. If a page could not be fetched, say so; do
not fill the gap from memory. Mark anything you infer as an inference.

## Rules that hold for you (word for word from the task)

- Never touch the live server this session runs on, the hosted edge or its hosts (no restart, deploy, systemd, data directory, other people's sessions or homes). Anything they need goes to me as a written handoff.
- No tags, releases, promotions, workflow dispatches or deployment approvals. No repository settings, rulesets, environments, runner groups or CI secrets. No Cloudflare or DNS change of any kind.
- Do not handle credentials: no agent login, token, signing key or secret is copied, printed, moved to another machine, put in a repository, a pull request, a log, a report or a message. Do not change sharing, roles or account access.
- Commit with the identity already configured. No AI tool as author or co-author, no "Generated with" line. Pull request descriptions say "This PR was made with the help of Claude Code." Follow CLAUDE.md and CONTRIBUTING.md.
- Never make anything up. A path, flag, number, price or behaviour comes from the code, a run, or the source you name with the date you read it; otherwise say you do not know. A vendor's price or limit carries its URL.
- Shell: put multi-step work in script files and run the file; no chained `rm`. A permission prompt stalls you until I look.
- Write "Cloudfield". Names only programs read keep `aether` (docs/plans/2026-11-15-cloudfield-rename.md).
- I am the owner's liaison. Send me a report when the draft is up and at once when you are blocked on something only he or I can unblock; do not wait in silence.

("Me" above is the liaison who gave the lead the task. A collector or
reviewer returns its result to the lead and reports to nobody else.)

## Also

- Do not load-test, scan or probe the hosted edge (`edge.cloudfield.ai`,
  `auth.cloudfield.ai`, `edge.onaether.dev`, `auth.onaether.dev`) or
  anyone's server. Do not sign in anywhere. Local runs in this sandbox
  only.
- The repository is public. Write no person's name, login, email, host
  name, IP address, session id or account id into any file. Do not search
  or quote team memory (`aether-internal memory`). Do not run
  `aether-internal` at all.
- No heredocs in shell commands; write a script file with the Write tool,
  then run it with one short command. No `pkill -f`. This sandbox has one
  CPU or a few (`nproc`), shared with other collectors: bound Go
  parallelism (`-p 2`) and record `nproc` with every measurement.
- Write your full findings to the file the lead named. Return to the lead
  at most 25 lines: the verdict, the five facts that matter most, and what
  is not established.
- Plain words. No filler. Short sentences. Tables where they compare.
