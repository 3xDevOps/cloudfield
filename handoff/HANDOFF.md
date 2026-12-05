# Patch: run the client upgrade test in CI; run the Windows install jobs for a branch

File: `handoff/0001-ci-run-the-client-upgrade-test-and-let-the-Windows-j.patch` on this branch: one commit, cut against main `6608f7daa`; `git apply --check` passes on main `5a5906103`. actionlint v1.7.12 passes on every workflow.

## What it changes

- `.github/workflows/ci-suite.yml`, job `integration-packages` (check `suite / integration (scheduler, other packages) / run`), its `run` input: before `make test-integration`, downloads `aether-linux-amd64` and `checksums.txt` of `v0.11.0-nightly.7` from `https://github.com/<repo>/releases/download/`, checks the binary with `sha256sum -c`, and passes `AETHER_CLIENT_UPGRADE_FROM=<binary>` and `AETHER_CLIENT_UPGRADE_BACK_TO=v0.11.0-nightly.7` through `sudo env`. The job already runs `./cmd/aether/upgradetest` as root and has network access, so no job is added. No token: release downloads are public, as `scripts/install.sh` uses them.
  - A 404 for `checksums.txt` (the release was pruned) prints `::notice::v0.11.0-nightly.7 has no published release ...`, leaves both variables empty, and the test skips.
  - Any other failed download or a checksum mismatch prints `::error::` and fails the job after the tests have run.
- `.github/workflows/windows-install.yml`: adds `workflow_dispatch:` with no inputs, as `kvm.yml` has. When it runs otherwise is unchanged (ci-suite.yml's full jobs). A manual run saves no cache: `save-caches` is a `workflow_call` input only, so `inputs.save-caches` is empty there.
- `docs/testing.md`, "How CI runs the suites": the command for a manual Windows run.

## Prune rule

`scripts/nightly-prune.sh` with `nightly-plan prune` (daily at 04:07 UTC, only while `NIGHTLY_PRUNE_ENABLED` is `true`) deletes the GitHub release of a nightly older than 72 hours whose build is at or below `stable.json`'s build, unless it is the newest nightly, a beta or stable was promoted from it, or a channel image tag still carries it. The git tag stays. `v0.11.0-nightly.7` is build 40 and was never promoted; `stable.json` was at build 33 (v0.10.0) on 2026-12-05. Its release goes at the first prune after a stable at build 40 or later is promoted.

## Cost

- Client upgrade test: runs wherever `integration-packages` runs: the merge queue, a pull request marked ready (`ci-ready.yml`), the daily CI run, a push to `release/X.Y`, and a push to main that does not reuse the queue's verdict. Downloads per run: about 36.5 MB plus `checksums.txt` in the step, and about 36.5 MB more when the test's `update --version` fetches the same release. Time: the test took 14 s locally with a warm build cache; in CI its `CGO_ENABLED=0 go build ./cmd/aether` may not hit the job's race-built cache, so allow about 1 to 2 minutes, run alongside the job's other packages. Not measured in CI.
- Windows: nothing until someone dispatches it. One manual run is the whole workflow: 1 Linux job, 2 `install-test`, 2 `install`, 2 `update` (amd64, arm64). In a recent daily CI run these took about 24 runner minutes together, about 6 minutes from start to end.

## Apply

```sh
git fetch origin handoff/client-upgrade-windows
git show origin/handoff/client-upgrade-windows:handoff/0001-ci-run-the-client-upgrade-test-and-let-the-Windows-j.patch > /tmp/0001.patch
git checkout -b ci/client-upgrade-windows-dispatch origin/main
git am /tmp/0001.patch            # or: git apply /tmp/0001.patch, then commit
git push origin HEAD:ci/client-upgrade-windows-dispatch   # needs a token with the workflow scope
gh pr create --base main --head ci/client-upgrade-windows-dispatch
```

The test is in draft pull request #2244. Either can merge first: without the test the variables are unused.

## Check

- In `suite / integration (scheduler, other packages) / run`, the step `Run` shows `aether-linux-amd64: OK`, then `--- PASS: TestIntegrationClientUpgradeToCfd` with `--- PASS: TestIntegrationClientUpgradeToCfd/update_back_to_a_release` (the job sets `GOFLAGS=-v`). `--- SKIP: TestIntegrationClientUpgradeToCfd` means the variable was empty; look for the notice. `read-only_directory` skips as root.
- Windows, for a branch of this repository rebased on a main that has this patch (the dispatched run uses the branch's copy of the workflow):

  ```sh
  gh workflow run windows-install.yml --ref <branch>
  gh run list --workflow windows-install.yml --branch <branch> --limit 1
  ```

  The run shows `update (amd64, running aether.exe and desktop)` and `update (arm64, ...)` with the step `Update a running aether.exe and desktop app under Defender`.

## Why

Nothing in CI set `AETHER_CLIENT_UPGRADE_FROM`, so the test only compiled and skipped. The Windows case for `scripts/update-smoke.ps1` was taken out of #2244 because it never ran; Windows jobs run only after main moves, so a separate pull request had no way to run it on a Windows runner first.

## Undone until applied

- The client upgrade test keeps skipping in CI. #2244's `docs/testing.md` says no CI job sets the variable; that sentence changes once both are on main.
- The Windows `update-smoke.ps1` case cannot run before it reaches main.
- When the release is pruned the test skips; building the old client from commit `cb8369dc8` (which #2244's docs show) would keep legs 1 to 3 running, at the cost of a fetch and a build. Not in this patch.
