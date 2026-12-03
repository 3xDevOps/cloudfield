# Cloudfield

Cloudfield is a self-hosted development environment for coding agents. The
public repository contains one Go server, one Go CLI, an embedded dashboard, and
the operational guides needed to run them on your own hardware.

## Public documentation

Project documentation lives in `docs/`. Read the guides affected by a change
before editing code, and update those guides when behavior or commands change.
The repository does not contain private planning, tracker, or deployment data.

Docs carry no fluff. Every sentence earns its place; cut filler, marketing
prose, and repetition.

## Audience

The reader is a software developer who is new to Cloudfield. Assume working
fluency with git, a shell, containers, and coding-agent CLIs such as Claude
Code, Codex, and opencode. Do not assume any knowledge of Cloudfield's own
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
  ([docs/styles.md](docs/styles.md#surface-the-common-actions)).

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

The Android shell builds and tests in a container pinned by digest, so it
needs Docker and nothing else:

```sh
make android
```

The integration suite needs Docker and real git:

```sh
make test-integration
```

The dashboard end-to-end suite drives a real browser against a real
`cloudfield gui` gateway and a real server. It needs Docker, real git, and
Playwright's browser:

```sh
(cd web && bunx playwright install chromium)   # once, from the repo root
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
  commented-out code. Most files need no comments at all. How something works,
  why it is designed that way, and how to operate it belong in `docs/` and the
  commit message, not in comments.
- Keep Go files below 1000 lines where practical.
- Return errors with context; do not log and swallow them.
- Avoid speculative configuration, abstractions, and compatibility paths.
- Keep public examples safe to copy and free of credential-shaped values.

## Commits

Commit messages and pull request titles follow
[Conventional Commits](https://www.conventionalcommits.org/en/v1.0.0/). Pull
requests are squash-merged, so the PR title becomes the commit on `main` and
must follow the same rules.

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

One commit, one type. A summary that needs "and" is two commits. Never
`wip`, `update`, `fix stuff`, `misc`, or emoji.

```
feat(cli): add aether gui build to package the desktop app
fix(scheduler): reattach to surviving containers after a server restart
docs(quickstart): explain how to get the desktop app
refactor(store): collapse sessions into workspaces
feat(cli)!: drop the aether dash command
```

## Pull request descriptions

`.github/pull_request_template.md` holds the layout. `gh pr create --body-file`
ignores it, so copy it and fill in the copy:
`cp .github/pull_request_template.md /tmp/pr-body.md`.

- The first line states the goal in one sentence. The change does not grow
  past that goal. A diff over about 400 lines says, under the goal, why it
  cannot be split.
- A change to what a person sees has `## What it looks like` as its first
  heading: dark-mode screenshots at desktop and phone width, before and
  after where there was a before, shown inline; for a flow, one GIF of at
  most 20 seconds recorded from the end-to-end spec that covers it; then two
  lines of plain words on what a person can now do. A CLI change gets a
  terminal transcript there instead. Test data only: no real names, hosts
  or ids. The files live on a branch that holds nothing else, never on
  `main`, and are linked by commit.
  [docs/testing.md](docs/testing.md#pictures-for-a-pull-request) has the
  commands.
- A fault outside the goal that is the same on `main` is not fixed in this
  pull request: open an issue (`gh issue create`) and list it under
  `## Found on the way`.
- `## Reviews` is a table with one line per review round: round, reviewer
  and model, findings fixed, findings answered without a change. The answers
  and their reasons go under the table.

## Working in parallel as a Cloudfield agent

Many sessions share the same CI runners.

- Keep a pull request as a draft while you iterate. Pull request CI runs
  only `changes`, `audit`, `lint`, `script-tests`, `build-and-test`,
  `unit-tests`, `store-tests` and `dashboard`; marking it ready runs the
  integration and dashboard end-to-end jobs once, and the merge queue runs
  the full suite. Pull
  request CI runs the Go unit tests under the race detector too, as the
  merge queue does,
  and `lint` type-checks the client and its tests for Windows and macOS
  (`make vet-client`); before, the queue's Windows job was the first to
  check them for Windows, and nothing checked the tests for macOS.
- Push milestones freely. Do not wait on CI or rerun it between pushes.
- Run the checks for what you changed locally first; see
  [docs/testing.md](docs/testing.md).
- Mark the pull request ready (`gh pr ready <n>`) only when it is done;
  then the merge gate applies.
- The merge gate, with no review bot to wait for:
  - An adversarial review by an Opus reviewer with a fresh context that
    did not write the change (a subagent is enough; give it the pull
    request, not the author's reasoning). Fix each real finding and answer
    the rest with a reason in the pull request description.
  - A finding is real only when it has all three: a failing scenario traced
    in the code or text the pull request changes (the inputs, then the
    wrong outcome); it is inside the pull request's stated goal, or is a
    regression the pull request causes; a person, or an agent using the
    product, would hit it. Style, hypotheticals and "could be stricter" are
    not findings.
  - Round 1 reviews the whole diff. When its fixes change behavior, another
    such reviewer checks the fixes and what they touched, and so on: rounds
    continue while one finds something real and end at the first that does
    not. There is no fixed number. A rebase or a wording-only fix needs no
    new review.
  - Before a fourth round, stop and ask the person or lead who gave the
    task. Four rounds usually mean the change is too large or a fix keeps
    breaking something else, and the answer is often to split it.
  - A change to authorization, to anything that answers for a person (such
    as always allow), to message or wake delivery, or to stored data also
    gets one security-minded pass by a fresh reviewer after the rounds end.
    It is not a numbered round: write `security` in the table's Round
    column. Its real findings are fixed, and a fix that changes behavior
    gets a round like any other.
  - The merge gate's reviewers do not review the pictures under
    `What it looks like`; the design review below is separate.
  - `CI gate` green on the current head, and no failed `suite` job from
    marking it ready.

  Then `gh pr merge <n> --squash` puts it in the merge queue, which runs
  the full suite once per batch before `main` moves. Never pass `--admin`.
- A UI change also gets a design review loop: a fresh-context Opus
  reviewer (a subagent is enough) reviews dark-mode screenshots at the
  affected widths as a senior product designer would. Apply or rebut each
  point and re-shoot until none blocks.
  Cloudfield is dark-first, so every screenshot is dark mode; force
  `colorScheme: 'dark'` in headless browsers.

## Repository shape

- `cmd/aether` is the client CLI.
- `cmd/aether-server` is the Linux server.
- `internal/` contains the server, protocol, storage, runtime, and dashboard
  packages.
- `web/` contains the embedded dashboard source.
- `desktop/` and `android/` are the two thin shells around the dashboard.
- `docs/` contains public operational and protocol documentation.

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
