# Patch A: run the Windows client tests in the merge queue for client changes

File: `handoff/0001-ci-run-the-Windows-client-tests-in-the-merge-queue.patch` on this branch: one commit, cut against main `35b761f04` (`git apply --check` passes there). Refreshed on 2026-12-06 after #2269 and #2270 changed the top comment of `ci.yml`; only that comment was merged by hand, keeping main's wording and adding the client clause.

## What it changes

- `scripts/ci-classify-areas.sh`: a new `client` mode. True for `cmd/aether/`, every package the client is built from for Windows or macOS (what `make vet-client` vets), the packages their Windows tests compile, the files they embed (`desktop/`, top-level `docs/*.md`, `web/embed.go`, `web/dist/`), `go.mod`, `go.sum`.
- `scripts/ci-classify-areas-test.sh`: cases for the mode, and a check that fails when the client or its Windows tests compile a package or embed a file the list misses.
- `.github/workflows/ci.yml`, `changes` job: computes `client` from the same file list as `vm`; a failed file list or classifier sets it true. Passes it to the suite.
- `.github/workflows/ci-suite.yml`: new required input `client`. The whole `windows` job (build, vet, unit tests) now runs when `inputs.full || (inputs.core && inputs.client)`. It was not split: the tests need the job's checkout, Go and cache steps, so a split would add a second Windows job. `windows-install`, the Defender scan and `release-build` are unchanged.
- `.github/workflows/ci-ready.yml`: passes `client: false` (the input is required). Since #2269 that workflow runs only by hand (`workflow_dispatch`).
- `docs/testing.md`: the merge-queue paragraph and the area table.

## Cost

One `windows-latest` job per merge-queue run that touches the client. In two push runs on 2026-12-05 the job took 3 to 4 minutes. Queue runs for other changes skip it.

- The patch puts a Windows runner back in the queue for client changes. Windows runner failures were part of why #1961 took it out.
- For a client change, the push to main runs `windows` again after the queue already ran it.

## Apply

```sh
git fetch origin handoff/ci-windows-client-queue
git show origin/handoff/ci-windows-client-queue:handoff/0001-ci-run-the-Windows-client-tests-in-the-merge-queue.patch > /tmp/0001.patch
git checkout -b ci/queue-runs-windows-client origin/main
git am /tmp/0001.patch
git push origin HEAD:ci/queue-runs-windows-client   # needs a token with the workflow scope
gh pr create --base main --head ci/queue-runs-windows-client
```

## Check

- `sh scripts/ci-classify-areas-test.sh` passes, and actionlint v1.7.12 (`make lint-workflows`) passes, both checked on `35b761f04` with the patch applied. `make test-scripts` as a whole was not run.
- Patch B (branch `handoff/client-upgrade-windows`, `af5a98e0a`) applies cleanly on top of this one with `git am -3`; with both applied, `make lint-workflows` and the classifier test pass.
- In the merge queue, a PR that touches the client (for example `internal/cli/`) shows `suite / windows` running. A PR that does not (for example `internal/server/` or `web/src/`) shows it skipped.

## Why (the incident)

Since #1961 the queue left `windows` to the push to main. #2134 went through the queue (commit at 12:26Z on 2026-12-05) with a Linux-only error-text assertion in `TestClaimCutOffSaysItWasNotConfirmed/reset`. Main's push CI was red in `suite / windows` from 12:45Z (run 47521376852), and the nightly skipped for about two hours.
