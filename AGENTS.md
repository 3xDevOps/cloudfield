# Cloudfield

Cloudfield is a self-hosted development environment for coding agents. The
repository contains a Go server, edge relay and client CLI, an embedded
dashboard and the guides for running them on your hardware.

## Public documentation

The human quickstart is protected. Sessions must get the owner’s explicit
approval before editing `user-docs/quickstart.md` or `docs/quickstart.md`.
If a change would make a step stale, flag it for the owner.

Write for users in [docs/](docs/README.md). Top-level Markdown there ships
in the product. Read the affected guides before changing code. Update them
in the same pull request as any user-visible behavior, command or UI change.
Link each new guide from the reader task it supports in `docs/README.md`.

Write short task guides for people in `user-docs/`. Agents may propose
edits when the steps on the default release change. A person must approve
guide changes. Show one path, how to check the result and how to recover.
Replace stale steps within the word cap in `user-docs/catalog.json`. Link
to detail in `docs/`. Keep nightly instructions and internal terms out.
Run `make public-audit` (requires Python 3) before review.

Put new engineering notes, design records and contributor guides in
[engineering/](engineering/README.md). Never put working notes in `docs/`.
Edit shared guides at the path in the engineering index. Keep one copy.
Run `make public-audit` to catch guides missing from the reader index.
Keep temporary scratch work out of git. Both directories are public.
Keep private planning, tracker and deployment data out of the repository.

Docs carry no fluff. Every sentence earns its place; cut filler, marketing
prose, and repetition.

## Audience

The reader is a software developer who is new to Cloudfield. Assume working
fluency with git, a shell, containers and coding-agent CLIs.
Do not assume any knowledge of Cloudfield's own
concepts - workspace, session, harness, tool snapshot - and introduce each one
where it first appears.

In practice, across docs, CLI output, and dashboard copy:

- Give the exact command, and name the file or flag it touches.
- Show the real error. Never hide it behind a friendlier message.
- Keep the no-fluff rule above. Explain a concept once, then use it.
- Make every surface obvious on first contact, never by taking away
  developer control.
- Put the actions people use most on the surface, as visible buttons and
  controls beside what they act on. Overflow menus are for rare actions,
  never the only way to a common one
  ([engineering/design-system/controls.md](engineering/design-system/controls.md#surface-the-common-actions)).

## Before changing code

1. Read the relevant public documentation and source package.
2. Reuse existing helpers and dependencies instead of adding duplicates.
3. Keep credentials, host keys, invite codes, profile homes, transcripts, and
   runtime state outside the source tree.
4. Prefer an end-to-end check over duplicate unit tests.
5. Never make anything up. Paths, flags, environment variables, API fields,
   versions, logos, measurements and citations come from the real source:
   read it, run it, or say you do not know.

## Checks

```sh
make fmt-check
make vet
make lint
make test
make test-scripts
make public-audit
```

The Android build and tests run in digest-pinned containers. Install
Docker, make, git and host tools including `unzip` and `cmp`.

```sh
make android
```

The integration suite needs Docker and real git:

```sh
make test-integration
```

The dashboard end-to-end suite drives a real browser against a real
`cloudfield gui` gateway and a real server. It needs Docker, real git, Bun,
Node.js and Playwright's Chromium. From the repository root, run

```sh
(cd web && bun install --frozen-lockfile && bunx playwright install chromium)
make test-e2e
```

The dashboard checks run from `web/`:

```sh
bun install --frozen-lockfile
bun run typecheck
bun run test
```

## Code style

- Write only the code the change needs. No dead code, single-use helpers,
  flags nobody sets, branches for cases that cannot happen, or "while I'm
  here" edits.
- Comment only when the code cannot say it: a constraint, an invariant, or an
  external quirk that is not obvious from the diff, and keep it concise. Never
  restate what the code does, narrate a change, add section banners or leave
  commented-out code. Most files need no comments at all. Explain
  operation in `docs/` and design decisions in `engineering/` or the commit
  message.
- Keep Go files below 1000 lines where practical.
- Return errors with context; do not log and swallow them.
- Avoid speculative configuration, abstractions, and compatibility paths.
- Keep public examples safe to copy and free of credential-shaped values.

## Commits

Commit messages and pull request titles follow
[Conventional Commits](https://www.conventionalcommits.org/en/v1.0.0/).
Use the pull request title as the squash commit title on `main`.

```
type(scope): summary

What was wrong before, what happens now, and why this approach.

Fixes #123
```

Header:

- `type` is one of `feat` (new user-visible capability), `fix` (corrects
  wrong behavior), `docs`, `refactor` (no behavior change), `perf`, `test`,
  `build` (Makefile, `go.mod`, packaging, desktop shell), `ci`, `chore`
  (housekeeping that ships no code change), or `revert`.
- `scope` names what changed: `cli`, `server`, `dashboard`, `desktop`,
  `docs`, or an `internal/` package such as `scheduler` or `syncd`. Omit it
  when the change spans the repository.
- The summary is imperative and lowercase, has no trailing period, and fits
  in 72 characters. It completes the sentence "this commit will ...". Say
  what the user gets, not which files moved.
- Mark a breaking change with `!` before the colon and a `BREAKING CHANGE:`
  footer that states the migration.

Body and footer:

- Add a body whenever the summary alone does not explain why. Wrap it at 72
  characters. Leave out how; the diff shows that.
- Reference issues with `Fixes #n` or `Closes #n`. A revert uses
  `revert: <original header>` and `This reverts commit <sha>.` in the body.

AI assistance, per [AI_POLICY.md](AI_POLICY.md):

- If an AI tool helped, add `This PR was made with the help of <name of
  tool>.` to the pull request description.
- Never list an AI tool as an author: no `Co-Authored-By:` trailer naming one
  and no "Generated with" line, in any commit or pull request description.

One commit, one type. A feature or fix carries its own tests and docs under
its type; a summary that needs "and" for two unrelated changes is two
commits. Never `wip`, `update`, `fix stuff`, `misc`, or emoji.

```
feat(cli): add cfd gui build to package the desktop app
fix(scheduler): reattach to surviving containers after a server restart
docs(quickstart): explain how to get the desktop app
refactor(store): collapse sessions into workspaces
feat(server)!: delete a session's sandbox when it ends
```

## Pull request descriptions

Copy `.github/pull_request_template.md` with
`cp .github/pull_request_template.md /tmp/pr-body.md`. Fill in the copy
and pass it to `gh pr create --body-file /tmp/pr-body.md`.

- The first line states the goal in one sentence. The change does not grow
  past that goal. Keep pull requests small, and split a task where a part
  ships and is reviewed on its own, such as a refactor or a migration the
  change builds on. Never split one per file, per commit type or per review
  finding. Most tasks are one or a few pull requests; more needs the
  go-ahead of the person who gave the task, and a plan they approved is
  that go-ahead for the cut it names. A brief that names two unrelated
  changes is two tasks.
- A change to what a person sees has `## What it looks like` as its first
  heading: dark-mode screenshots at desktop and phone width, before and
  after where there was a before, shown inline; then two lines of plain
  words on what a person can now do. A GIF of a flow, recorded from its
  end-to-end spec, is optional. A CLI change gets a terminal transcript
  there instead. Test data only: no real names, hosts or ids. Attach the
  pictures directly to the PR description with `gh pr create --attach`
  or `gh pr edit --attach`. Never commit PR media or create a branch for it.
  See [Pictures for a pull request](engineering/testing.md#pictures-for-a-pull-request)
  for the commands and browser upload option.
- Report security problems privately per [SECURITY.md](SECURITY.md).
  For other unrelated faults also on `main`, open an issue
  (`gh issue create`) and list it under
  `## Found on the way`. The session that found it does not build it; that
  is a new task for the person who gave this one.
- `## Reviews` is a table with one line per review round: round, reviewer
  and model, findings fixed, findings answered without a change. The answers
  and their reasons go under the table.

## Working in parallel as a Cloudfield agent

Many sessions share the same CI runners.

- A task that asks for research, a plan or a design ends when that is
  delivered. Building it is a new task the person starts.
- A plan cuts its build into as few pull requests as stay reviewable: one
  per step that ships on its own, not one per row of a table.
- Keep a pull request as a draft while you iterate. Pull request CI runs
  `changes` and `audit`, selects `lint`, `script-tests`, `build-and-test`,
  `unit-tests`, `store-tests` and `dashboard` by path and reports `CI gate`.
  The merge queue runs those jobs,
  the integration and dashboard end-to-end jobs, and the VM tests when a
  change can affect them. The push to
  `main` runs the rest (arm64, the edge image, Windows, the release build),
  so a regression only those jobs catch reaches `main` before that push's
  red `CI gate` reports it. Pull
  request CI runs the Go unit tests under the race detector too, as the
  merge queue does,
  and `lint` type-checks the client and its tests for Windows and macOS
  (`make vet-client`). Windows client tests run in full CI, including
  pushes to `main` and release branches and the daily run.
- Push milestones freely. Do not wait on CI or rerun it between pushes.
- Locally, run the check [engineering/testing.md](engineering/testing.md#which-suite-to-run)
  maps to your change, narrowed to the tests you added or touched
  (`go test -run`) where it can be. Skip a full suite that pull request CI
  or the merge queue runs for you (Go unit tests, integration, dashboard
  end-to-end, VM tests); run one locally only to reproduce a failure CI
  reported. No job before `main` runs the Assistant eval, the Session
  prompt eval, `make android` or the edge image, so run the one your change
  touches. The Windows client tests need a Windows machine; without one,
  `make vet-client` is the check. Where a failure in the queue would
  hold up the entries behind yours, as for a change to the integration
  suites themselves,
  `gh workflow run ci-ready.yml --ref <branch>` runs the integration and
  end-to-end jobs on your branch first.
- Mark the pull request ready (`gh pr ready <n>`) only when it is done;
  then the merge gate applies.
- The merge gate, with no review bot to wait for:
  - Get an adversarial review from a fresh-context reviewer who did not
    write the change. A subagent is enough; give it the pull request,
    not the author's reasoning. Fix each real finding in this
    pull request, not in a new one, and answer the rest with a reason in
    the pull request description.
  - A second independent reviewer with a fresh context joins round 1
    for changes to concurrency, authorization, stored data, message or
    wake delivery, or a diff over about 400 lines. Use a different model
    family when available. Every other pull request has one reviewer.
  - A finding is real only when it has all three: a failing scenario traced
    in the code or text the pull request changes (the inputs, then the
    wrong outcome); it is inside the pull request's stated goal, or is a
    regression the pull request causes; a person, or an agent using the
    product, would hit it. Style, hypotheticals and "could be stricter" are
    not findings.
  - Round 1 reviews the whole diff. When its fixes change behavior, round 2
    checks only those fixes and what they touched. There is no round 3:
    fix round 2's real findings, each with a test that fails without the
    fix, and go on. If a fix is too risky to merge unreviewed, keep the
    pull request a draft and ask the person or lead who gave the task.
    Never split a pull request to get past the rounds. A rebase or a
    wording-only fix needs no new review.
  - A change to authorization, to anything that answers for a person (such
    as always allow), to message or wake delivery, or to stored data also
    gets one security-minded pass by a fresh reviewer after the rounds end.
    It is not a numbered round: write `security` in the table's Round
    column. Its real findings are fixed, each with a test; the pass is not
    repeated.
  - The merge gate's reviewers do not review the pictures under
    `What it looks like`; the design review below is separate.
  - `CI gate` green on the current head.

  Then `gh pr merge <n> --squash` puts it in the merge queue, which runs
  the jobs above on the merge result before `main` moves. Never pass
  `--admin`.
- A UI change also gets one design review: a fresh-context reviewer
  (a subagent is enough) reviews dark-mode screenshots at the affected
  widths as a senior product designer would. Apply or rebut each point,
  then re-shoot the screenshots for the description.
  Cloudfield is dark-first, so every screenshot is dark mode; force
  `colorScheme: 'dark'` in headless browsers.

## Repository shape

- `cmd/cloudfield` is the client CLI.
- `cmd/cloudfield-server` is the Linux server.
- `cmd/cloudfield-edge` is the edge relay.
- `internal/` contains the server, protocol, storage, runtime, and dashboard
  packages.
- `web/` contains the embedded dashboard source.
- `desktop/` and `android/` are the two thin shells around the dashboard.
- `docs/` contains the guides shipped to users.
- `engineering/` contains contributor guides and engineering records.

`CLAUDE.md` carries the same public guidance for tools that look for that file.

## Cursor Cloud specific instructions

Cloud Agents keep a managed `~/.gitconfig` that rewrites `github.com` URLs
to an authenticated HTTPS remote. `git remote get-url` follows that
rewrite, so `make test` fails `TestOriginURL` and
`TestRecordWorkspaceOriginToleratesARefusal`. Run the suite with a global
config that has only a name and email:

```sh
git config --file /tmp/aether-gitconfig user.name "Aether Test"
git config --file /tmp/aether-gitconfig user.email test@example.com
GIT_CONFIG_GLOBAL=/tmp/aether-gitconfig make test
```

Leave `~/.gitconfig` in place. Pushes use it.
