# Where Cloudfield work collides at merge

**Budget for conflict resolution across sessions, even under one account.**
GitHub removed 39 of 1,774 queued Cloudfield pull requests (2.2%) for merge
conflicts. Of those, 37 later merged. Git reproduces collisions under one
GitHub account and across accounts. The history cannot measure avoided
conflicts or duplicated effort.

## What Cloudfield and GitHub do today

At [Cloudfield main `768abba05e45192a0c3068239ab4c1ba1422ecd2`](https://github.com/3xDevOps/cloudfield/commit/768abba05e45192a0c3068239ab4c1ba1422ecd2),
conflict radar warns active sessions editing the same file. It takes no lock and
excludes changes brought in from `main` and extra repositories
(`docs/coordination.md:3-10`, `docs/teams.md:904-912`). This repository's GitHub
queue tests a proposed merge before advancing `main` (`docs/testing.md:1998-2009`).

Cloudfield can alert an agent waiting for a merge if a removal stands for
one minute ([#874](https://github.com/3xDevOps/cloudfield/pull/874), `docs/watches.md:446-458`). A wait for CI checks can report
`conflicting` when a fresh read after five minutes still finds the same
open PR head in conflict, with no counted checks and none pending
([#1482](https://github.com/3xDevOps/cloudfield/pull/1482), `internal/watch/wait_pr.go:188-200,218-223,288-296`).

## Observed queue history

The window runs from [#1](https://github.com/3xDevOps/cloudfield/pull/1) opening August 19, 2026 through [#2609](https://github.com/3xDevOps/cloudfield/pull/2609) merging December 12 at
05:35:56 UTC. Entries include retries. Each month counts distinct PRs.
Links identify every PR removed for `merge_conflict`, with ×2 for repeats.

| UTC | PRs queued | Entries | Conflict exits | Affected PRs |
| --- | ---: | ---: | ---: | --- |
| Aug | 20 | 21 | 3 | [#11](https://github.com/3xDevOps/cloudfield/pull/11), [#16](https://github.com/3xDevOps/cloudfield/pull/16), [#22](https://github.com/3xDevOps/cloudfield/pull/22) |
| Sep | 156 | 158 | 2 | [#30](https://github.com/3xDevOps/cloudfield/pull/30), [#108](https://github.com/3xDevOps/cloudfield/pull/108) |
| Oct | 284 | 284 | 0 | 0 |
| Nov | 632 | 988 | 23 | [#737](https://github.com/3xDevOps/cloudfield/pull/737), [#743](https://github.com/3xDevOps/cloudfield/pull/743), [#896](https://github.com/3xDevOps/cloudfield/pull/896), [#897](https://github.com/3xDevOps/cloudfield/pull/897), [#910](https://github.com/3xDevOps/cloudfield/pull/910), [#917](https://github.com/3xDevOps/cloudfield/pull/917), [#921](https://github.com/3xDevOps/cloudfield/pull/921), [#923](https://github.com/3xDevOps/cloudfield/pull/923), [#1003](https://github.com/3xDevOps/cloudfield/pull/1003), [#1148](https://github.com/3xDevOps/cloudfield/pull/1148), [#1149](https://github.com/3xDevOps/cloudfield/pull/1149), [#1155](https://github.com/3xDevOps/cloudfield/pull/1155) ×2, [#1164](https://github.com/3xDevOps/cloudfield/pull/1164), [#1200](https://github.com/3xDevOps/cloudfield/pull/1200), [#1203](https://github.com/3xDevOps/cloudfield/pull/1203), [#1219](https://github.com/3xDevOps/cloudfield/pull/1219), [#1234](https://github.com/3xDevOps/cloudfield/pull/1234), [#1241](https://github.com/3xDevOps/cloudfield/pull/1241), [#1260](https://github.com/3xDevOps/cloudfield/pull/1260), [#1308](https://github.com/3xDevOps/cloudfield/pull/1308), [#1338](https://github.com/3xDevOps/cloudfield/pull/1338), [#1346](https://github.com/3xDevOps/cloudfield/pull/1346) |
| Dec 1–12 | 682 | 855 | 14 | [#1393](https://github.com/3xDevOps/cloudfield/pull/1393) ×2, [#1395](https://github.com/3xDevOps/cloudfield/pull/1395) ×2, [#1515](https://github.com/3xDevOps/cloudfield/pull/1515), [#1652](https://github.com/3xDevOps/cloudfield/pull/1652), [#1730](https://github.com/3xDevOps/cloudfield/pull/1730), [#1792](https://github.com/3xDevOps/cloudfield/pull/1792), [#1845](https://github.com/3xDevOps/cloudfield/pull/1845), [#1873](https://github.com/3xDevOps/cloudfield/pull/1873), [#2000](https://github.com/3xDevOps/cloudfield/pull/2000), [#2112](https://github.com/3xDevOps/cloudfield/pull/2112), [#2183](https://github.com/3xDevOps/cloudfield/pull/2183), [#2533](https://github.com/3xDevOps/cloudfield/pull/2533) |
| Total | 1,774 | 2,306 | 42 | 39 |

Of 2,306 entries, 1,766 exited as `merged` and [#2607](https://github.com/3xDevOps/cloudfield/pull/2607) was still unmatched at
cutoff. Of 539 other exits, 42 carried `merge_conflict`. GitHub
reported 292 `manual`, 193 `failed_checks`, 6 `invalid_merge_commit`,
3 `checks_timed_out` and 3 `branch_protection_failure`. [#896](https://github.com/3xDevOps/cloudfield/pull/896) hit both a
conflict and failed checks on separate attempts. A manual exit can follow
failed CI (26 in the earlier [queue study](../2026-11-30-merge-queue/evidence/timings.md#5-leaving-the-queue-without-merging), [#1347](https://github.com/3xDevOps/cloudfield/pull/1347)).

The [#1270 closure](https://github.com/3xDevOps/cloudfield/pull/1270#issuecomment-7251581719) describes a collision with #1281. Its three `RemovedFromMergeQueueEvent` records are all `manual`. [#914](https://github.com/3xDevOps/cloudfield/pull/914#issuecomment-6864934635) has two manual removals. Neither enters the conflict count. [#1241](https://github.com/3xDevOps/cloudfield/pull/1241#issuecomment-7237964135) has one `merge_conflict` removal at 10:28:08 UTC on Nov 28, exactly the `mergedAt` time of [#1149](https://github.com/3xDevOps/cloudfield/pull/1149). The closure links the removal to the repeated fix.

In 39 of 42 cases the PR reentered, with a median delay of 22 min 22 s
including idle time. [#11](https://github.com/3xDevOps/cloudfield/pull/11) merged without another recorded entry. [#16](https://github.com/3xDevOps/cloudfield/pull/16) and
[#1241](https://github.com/3xDevOps/cloudfield/pull/1241) closed unmerged. Including [#1241](https://github.com/3xDevOps/cloudfield/pull/1241) brings the earlier study's 12
conflict exits to 13 in its November 27–30 window
(`research/2026-11-30-merge-queue/README.md:6-10`, same directory,
`research/2026-11-30-merge-queue/evidence/timings.md:174-189`).

## Two conflicts reproduced in Git

Each pair has distinct session markers in the PR descriptions. Account
comparisons use PR authors. In each pair the PRs overlapped in time.

| PR authors | Earlier change on main | Later PR and recovery, UTC | Reproduced conflict |
| --- | --- | --- | --- |
| Same account | [#1306](https://github.com/3xDevOps/cloudfield/pull/1306) merged Nov 30 at 04:00 | [#1346](https://github.com/3xDevOps/cloudfield/pull/1346) removed 04:16, merged main in [`f3f08cf1f`](https://github.com/3xDevOps/cloudfield/commit/f3f08cf1ff61cd88f2a0b365e15164661321abb4), requeued 04:38, landed 04:58 | `web/src/components/launch/launch-dialog.tsx` |
| Different accounts | [#1157](https://github.com/3xDevOps/cloudfield/pull/1157) merged Nov 28 at 03:39 | [#1149](https://github.com/3xDevOps/cloudfield/pull/1149) removed 05:07, merged main in [`055703693`](https://github.com/3xDevOps/cloudfield/commit/0557036934bdb61cce8e5e7967b4de24643b89bf), requeued 05:36, later removed manually, landed 10:28 | `internal/scheduler/steer.go` |

I replayed the linked merge commits' parents with GitHub Compare's merge
bases (`7ae3e5484` and `acf39a456`, respectively) and hash-verified blobs.
`git merge-file -p <branch> <base> <main>` returned 1 with one conflict in
each named file. Only the earlier PR shown changed that file on main since
the base. The other shared files merged cleanly (six and four respectively).
These edits likely explain the removals. GitHub's events
identify only the removed PR.

## What a queue count misses

- **Git resolution outside the queue.** [#98](https://github.com/3xDevOps/cloudfield/pull/98) records resolving conflicts with
  main in [`13dcdd25c`](https://github.com/3xDevOps/cloudfield/commit/13dcdd25cf312719f1d7394dd1ed2e04091083c7) on September 8. Its timeline has no queue entry.
- **Rebase rework.** In [#1131](https://github.com/3xDevOps/cloudfield/pull/1131), [`623cef777`](https://github.com/3xDevOps/cloudfield/commit/623cef77790145f9b02561b4f38851dd34038cd9) reports restoring guide content
  from [#1124](https://github.com/3xDevOps/cloudfield/pull/1124) overwritten during rebase. The fix preceded queue entry.
  A force-push alone establishes neither a rebase nor a conflict.
- **Stale base.** [#2609](https://github.com/3xDevOps/cloudfield/pull/2609)'s head `5e165137e` was one commit behind [#2608](https://github.com/3xDevOps/cloudfield/pull/2608).
  Their 19 and 12 changed paths were disjoint. Both merged.
- **Invalid merge commit.** [#2556](https://github.com/3xDevOps/cloudfield/pull/2556) had all six such exits. A force-push
  replaced [`f38b58c14`](https://github.com/3xDevOps/cloudfield/commit/f38b58c144187057877f58d0a2c7c7a4bab3bfb9) with [`ea71b2a4c`](https://github.com/3xDevOps/cloudfield/commit/ea71b2a4ce09b1295bb9cf46e8a1398da41d19d7), preserving the tree and changing
  two parents to one. It then merged. The cause remains unknown.

## Evidence limits

**High confidence in the recorded events.** With `gh api graphql` I
paginated all 2,083 PRs returned for base `main` across states through the
cutoff. I compared each PR's first and last 100 queue timeline items
(`AddedToMergeQueueEvent`, `RemovedFromMergeQueueEvent`, timestamps and
reasons), rereading five discrepancies individually after batch omissions.
Squashing obscures branch history (`AGENTS.md:107-109`). Only three of 1,989 first-parent commits
have multiple parents (`git rev-list --first-parent --count` at the pin,
with and without `--merges`).

Of 39 affected PR descriptions, 22 had a session marker on its own line
across historical wordings ([#257](https://github.com/3xDevOps/cloudfield/pull/257), [#1115](https://github.com/3xDevOps/cloudfield/pull/1115), [#1416](https://github.com/3xDevOps/cloudfield/pull/1416), `docs/coordination.md:1243-1249`).
These editable markers suggest Cloudfield use. They cannot establish who
controlled the sessions, whether they shared a workspace or which version
they used. Radar warnings, messages, waits, abandoned local work and
historical branch settings were outside this review.
