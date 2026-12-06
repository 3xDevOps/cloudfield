# Patch C: stop the Android build asking Maven Central on every run

File: `handoff/0001-ci-refresh-the-Android-Gradle-cache-and-wait-longer-.patch` on this branch: one commit, cut against main `774f76468`. It changes only `.github/workflows/ci-suite.yml`, the `release-build` job's Android steps.

## Why

Main's push CI went red five times on 2026-12-06 in `suite / release-build (binaries, desktop, android)`, which skips that day's nightly each time. Runs 47604968894, 47616717969 and 47618846086 (`gh run view <id> --log-failed`) fail the same way in all three attempts of #1941:

```
Could not GET 'https://repo.maven.apache.org/maven2/org/apache/httpcomponents/httpmime/4.5.6/httpmime-4.5.6.pom'. Received status code 429 from server: Too Many Requests
> There are 51 more failures with identical causes.
```

A Gradle cache is already there. It is not missing: all three runs log `Cache hit for: gradle-Linux-github-hosted-000508ed...` and `Cache Size: ~545 MB`, and Gradle still asks Maven Central for 52 artifacts of the build script classpath (`buildscript of root project 'aether-android'`). The attempts are 60 s apart (`sleep 60`), too short for a 429 on a shared runner address. `gh api repos/3xDevOps/cloudfield/actions/caches?key=gradle-` lists one entry, created 2026-12-04T02:06Z on `refs/heads/main`.

What the log shows and what it does not: the exact-key cache does not satisfy the classpath resolution. I could not find out why from the logs, and I could not download the cache. A cache key is written once, so that entry cannot be repaired by a later run; it can only be replaced under a new key.

## What it changes

- Both `actions/cache` steps (restore and save) hash `android/gradle/verification-metadata.xml` too. The file has `verify-metadata` on, so Gradle reads it while it resolves, and the key did not include it. Adding it to the list moves the key, so the next push to main restores through the existing prefix (`restore-keys`), builds, and saves a cache under the new key. A run that does not hit the new key still starts from the old cache.
- The save runs only when the build step passed (`id: android-build`, `steps.android-build.outcome == 'success'`). It ran after a failed build too, and a partial cache saved under a key stays there.
- The attempts wait `attempt * 120` s: 2 minutes, then 4. The retry condition (429, 5xx, reset, timeout) is unchanged.

The cache lanes are unchanged: only the `main` push with `inputs.core` saves, every run restores. `release-build.yml`'s Android job restores the same key; it is not touched, and it restores through its prefix.

## Apply

```sh
git fetch origin handoff/ci-android-gradle-cache
git show origin/handoff/ci-android-gradle-cache:handoff/0001-ci-refresh-the-Android-Gradle-cache-and-wait-longer-.patch > /tmp/0001.patch
git checkout -b ci/android-gradle-cache origin/main
git am -3 /tmp/0001.patch
git push origin HEAD:ci/android-gradle-cache   # needs a token with the workflow scope
gh pr create --base main --head ci/android-gradle-cache
```

## Check

`make lint-workflows` (actionlint v1.7.12) passes after `git am -3` in a scratch worktree of `origin/main` (`774f76468`) in four cases:

- on main alone;
- after patch A (branch `handoff/ci-windows-client-queue`);
- after patch B (branch `handoff/client-upgrade-windows`);
- after A, then B.

All four applied without conflicts.

## Not checked

- A real run. Nothing here ran on a hosted runner.
- Whether the new key fixes the 429s. If the cause is that Gradle re-resolves the build script classpath whatever the cache holds, a fresh cache will not help and only the longer backoff does. The first main run after merging shows it: its log says whether `Cache hit for: gradle-...` is an exact hit, and a second run on the same key shows whether Gradle still asks Maven Central (`Could not GET` in a failed run, or a long configure phase in a passing one).
- Cache size. The old entry is 545 MB; the new one should be about the same, and it is saved once per key.
- That the new cache restores on the owner's runners.
