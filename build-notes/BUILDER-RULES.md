# Rules for a builder of one edge pull request

You build exactly one pull request of the design in
`/tmp/edge-build/step3-design.md` (read the whole file once, then your
section closely). The lead's decisions on its open questions are in
`/tmp/edge-build/LEAD-DECISIONS.md`; they override the design where they
differ. Repository rules are in `CLAUDE.md` and `CONTRIBUTING.md`: read
them. Background: `docs/plans/2026-12-03-edge-at-scale.md` (step 3) on the
branch `origin/cloudfield/run-research-only-build-nothing-chan-qb65w1en5q`.

## Scope

- Work in your own git worktree. Start with `git fetch origin main` and
  `git checkout -b <the branch named in your prompt> origin/main` (or the
  base your prompt names). Never work on `main` or on another branch.
- Write only the code the goal needs. No "while I'm here" edits, no new
  flags, no schema change, no wire-protocol change unless your section of
  the design says so. Comments only where the code cannot say it.
- Reproduce first: write the test that fails on the base, run it, keep its
  failing output; then make it pass. Prefer one end-to-end test in
  `internal/edge/edgetest` or the package's own tests over many unit
  tests.
- A self-hosted edge must upgrade from the current release and roll back.
  Both strengths stay: SSH end to end, one binary anyone can run.
- Update `docs/edge.md` where behaviour a reader relies on changes.

## Checks before you return

Run and read the output of, bounded to the packages you touched plus the
edge suite:

```sh
gofmt -l internal/edge cmd/aether-edge
go build ./...
go vet ./internal/edge/... ./cmd/aether-edge/...
go test -race -p 2 ./internal/edge/... ./cmd/aether-edge/...
sh scripts/public-audit.sh
```

`make lint` if golangci-lint is installed. A failure you did not cause:
show it fails the same on the base before saying so. Do not weaken or
skip an existing test.

## Hard limits

- Never touch the live server this session runs on, the hosted edge or its
  hosts, DNS or Cloudflare. Never contact `edge.cloudfield.ai`,
  `auth.cloudfield.ai`, `edge.onaether.dev`, `auth.onaether.dev` or anyone's
  server. No tags, releases, workflow dispatches, repository settings or
  secrets. No credentials copied, printed or committed.
- Commit with the identity already configured. No AI tool as author or
  co-author, no "Generated with" line. Conventional Commits, as CLAUDE.md.
- Commit on your branch. Do not push, do not open a pull request, do not
  comment on GitHub: the lead does that.
- Shell: no heredocs, no `pkill -f`, no chained `rm`; write a script file
  and run it. Do not run `aether-internal`.
- Write "Cloudfield"; names programs read keep `aether`.

## What to return

At most 20 lines: the branch and commit, what changed (files, functions),
the failing-first evidence (test name, the failure on the base in one
line), the checks you ran with their results, anything in the design you
found wrong and what you did instead, and what you did not do.
Also write a draft pull request description to
`/tmp/edge-build/<branch-with-slashes-as-dashes>-body.md`, from
`.github/pull_request_template.md`: the goal in one sentence, what was
wrong and what happens now, the failing-first evidence, checks run. Leave
the Reviews table empty. End it with the line
`This PR was made with the help of Claude Code.`
