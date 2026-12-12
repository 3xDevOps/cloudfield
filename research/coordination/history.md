# Where Cloudfield work overlapped

**Cloudfield did not prevent all duplicate work.** A review of 71 pull requests (PRs) closed without merging found seven that repeated a fix in a concurrent PR and four that offered alternatives or overlapped in part. Eight pairs carried distinct Cloudfield session markers on both PRs. Six were under one GitHub account and two crossed accounts. A session is one agent working on a task ([docs/memory.md:3–7](https://github.com/3xDevOps/cloudfield/blob/768abba05e45192a0c3068239ab4c1ba1422ecd2/docs/memory.md#L3-L7)).

**Recommendation.** Look for an owner by failing test, symptom or feature across your own and teammates' sessions before starting. Keep file warnings as a second check. At [Cloudfield main `768abba05e45192a0c3068239ab4c1ba1422ecd2`](https://github.com/3xDevOps/cloudfield/commit/768abba05e45192a0c3068239ab4c1ba1422ecd2), radar warns when sessions change a common file. Agents can message earlier and are asked to announce scope. Neither mechanism reserves the task ([docs/teams.md:904–921](https://github.com/3xDevOps/cloudfield/blob/768abba05e45192a0c3068239ab4c1ba1422ecd2/docs/teams.md#L904-L921), [docs/coordination.md:3–7](https://github.com/3xDevOps/cloudfield/blob/768abba05e45192a0c3068239ab4c1ba1422ecd2/docs/coordination.md#L3-L7), [1287–1291](https://github.com/3xDevOps/cloudfield/blob/768abba05e45192a0c3068239ab4c1ba1422ecd2/docs/coordination.md#L1287-L1291)).

## Observed overlap

Each row links the closing explanation to the merged PR. Dates refer to the unmerged PR. Account compares GitHub openers. “Distinct” means two different session markers in the PR descriptions. A dash means at least one marker was missing.

| Opened in 2026 | Closed → merged | Account | Sessions | What overlapped |
| --- | --- | --- | --- | --- |
| Oct 14 | [#368](https://github.com/3xDevOps/cloudfield/pull/368#issuecomment-6162269208) → [#377](https://github.com/3xDevOps/cloudfield/pull/377) | Same | Distinct | Both moved `close(flight.done)` after removal of the finished read. |
| Nov 5 | [#779](https://github.com/3xDevOps/cloudfield/pull/779#issuecomment-6648434134) → [#776](https://github.com/3xDevOps/cloudfield/pull/776) | Same | Distinct | Identical line waiting only for the sheet's animations. |
| Nov 13 | [#888](https://github.com/3xDevOps/cloudfield/pull/888#issuecomment-6891007179) → [#894](https://github.com/3xDevOps/cloudfield/pull/894) | Same | Distinct | Same autosize fix and height cap for pasted tasks. |
| Nov 13 | [#919](https://github.com/3xDevOps/cloudfield/pull/919#issuecomment-6891006824) → [#938](https://github.com/3xDevOps/cloudfield/pull/938) | Same | Distinct | Broader fix for the hidden Mine toggle retained the first PR's wording. |
| Nov 13 | [#920](https://github.com/3xDevOps/cloudfield/pull/920#issuecomment-6891007538) → [#887](https://github.com/3xDevOps/cloudfield/pull/887) | Different | Distinct | Different approaches to terminal setup for successive sign-ins. |
| Nov 28 | [#1241](https://github.com/3xDevOps/cloudfield/pull/1241#issuecomment-7237964135) → [#1149](https://github.com/3xDevOps/cloudfield/pull/1149) | Same | Distinct | Both waited for restore before lowering simulated memory. One fix was inside an unrelated feature. |
| Nov 28 | [#1262](https://github.com/3xDevOps/cloudfield/pull/1262#issuecomment-7494831575) → [#2406](https://github.com/3xDevOps/cloudfield/pull/2406) | Same | — | Both built manual account switching. Switching agents was left out. |
| Nov 29 | [#1270](https://github.com/3xDevOps/cloudfield/pull/1270#issuecomment-7251581719) → [#1281](https://github.com/3xDevOps/cloudfield/pull/1281) | Different | Distinct | Both added Windows client vetting. The second covered macOS too. |
| Nov 29 | [#1275](https://github.com/3xDevOps/cloudfield/pull/1275#issuecomment-7248605949) → [#1277](https://github.com/3xDevOps/cloudfield/pull/1277) | Same | Distinct | One relaxed the memory check. The other waited and kept the threshold. |
| Nov 30 | [#1381](https://github.com/3xDevOps/cloudfield/pull/1381#issuecomment-7275470374) → [#1372](https://github.com/3xDevOps/cloudfield/pull/1372) | Different | — | Same `e.waitNoSpares(t)` at the same point in the test. |
| Dec 5 | [#2149](https://github.com/3xDevOps/cloudfield/pull/2149#issuecomment-7437152848) → [#2148](https://github.com/3xDevOps/cloudfield/pull/2148) | Same | — | Both waited for title lookups before comparing requests. The broader fix covered two more tests ([issue #2139](https://github.com/3xDevOps/cloudfield/issues/2139#issuecomment-7437153458)). |

The four alternatives or partial overlaps are #919, #920, #1262 and #1275. All eleven pairs shared a changed file. None shared a title. Confidence is high in the changes and outcomes, moderate in session attribution. Public markers can be edited. Accounts only approximate people. Overlapping PR lifetimes establish neither simultaneous editing nor unplanned effort.

## What a closure count misses

- **Both landed.** [#1004](https://github.com/3xDevOps/cloudfield/pull/1004#issuecomment-6935871959) and [#1005](https://github.com/3xDevOps/cloudfield/pull/1005#issuecomment-6935871620) opened 72 seconds apart under different accounts with distinct markers. Both initially disabled live release checks in the test harness. The first author shared test evidence and narrowed the patch to documentation and a test comment (`508fef439`, `92ca5f1ab`).
- **Already on main.** [#1908](https://github.com/3xDevOps/cloudfield/pull/1908#issuecomment-7412955515) proposed a bridge more than three hours after [#1627](https://github.com/3xDevOps/cloudfield/pull/1627) merged. Its author closed it after finding the existing path and tests (`e17b9f4d7`). Distinct markers, same account. The start of coding is unknown.
- **Work rescued.** September's [#151](https://github.com/3xDevOps/cloudfield/pull/151#issuecomment-7165690374) was ported in November as [#1118](https://github.com/3xDevOps/cloudfield/pull/1118). [#1190](https://github.com/3xDevOps/cloudfield/pull/1190#issuecomment-7494829808) and [#2422](https://github.com/3xDevOps/cloudfield/pull/2422) disagreed on closing a draft. The phone restore scenario survived (`2c4c5e858`).
- **Deliberate reuse or rejection.** [#16](https://github.com/3xDevOps/cloudfield/pull/16#issuecomment-5420202834) was rebuilt as [#17](https://github.com/3xDevOps/cloudfield/pull/17). [#178](https://github.com/3xDevOps/cloudfield/pull/178) combined [#175](https://github.com/3xDevOps/cloudfield/pull/175) and [#176](https://github.com/3xDevOps/cloudfield/pull/176). [#2382](https://github.com/3xDevOps/cloudfield/pull/2382#issuecomment-7470707115) folded back into its stated base [#2375](https://github.com/3xDevOps/cloudfield/pull/2375). [#1271](https://github.com/3xDevOps/cloudfield/pull/1271#issuecomment-7248337620) was dropped after measuring slower tests. None establishes independent duplicate work.
- **Reports can repeat.** Three of 121 issue comments explicitly called a report a duplicate in [#1537](https://github.com/3xDevOps/cloudfield/issues/1537#issuecomment-7373140808), [#1538](https://github.com/3xDevOps/cloudfield/issues/1538#issuecomment-7373142912) and [#1478](https://github.com/3xDevOps/cloudfield/issues/1478#issuecomment-7388323465). Repeated reports alone say nothing about implementation.

## Did agents use coordination?

In September [#136](https://github.com/3xDevOps/cloudfield/pull/136) explicitly reports using `coord.send` to divide server and dashboard work. [#144](https://github.com/3xDevOps/cloudfield/pull/144) reports an overlap warning but unavailable tools. [#152](https://github.com/3xDevOps/cloudfield/pull/152) reports broad overlap during sync, no visible peer and a narrower scope. In November [#1299](https://github.com/3xDevOps/cloudfield/pull/1299#issuecomment-7255718107) named two drafts to build on and [#1004](https://github.com/3xDevOps/cloudfield/pull/1004#issuecomment-6935871959) recorded yielding the shared edit. The November reports leave the channel unspecified.

[#388](https://github.com/3xDevOps/cloudfield/pull/388) let sessions in the same workspace (a configured repository) discover each other before file overlap on October 15. [#1108](https://github.com/3xDevOps/cloudfield/pull/1108) added session IDs to overlap notices on November 24. The November 28–29 pairs above followed both merges. Their PRs cannot show which build ran, whether radar fired, who saw a warning or whether messages prevented other duplicates.

## Reproduce the screen

Use [#2609](https://github.com/3xDevOps/cloudfield/pull/2609)'s GitHub merge time, 2026-12-12 05:35:56 UTC. Keep records created through then. Classify by `pull_request.merged_at`, then `closed_at`, through that time. Grouping all PRs by `title.lower()` gave ten identical-title pairs. Even two merges can represent one patch. [#1046](https://github.com/3xDevOps/cloudfield/pull/1046#issuecomment-6974736054) merged to the old base and [#1054](https://github.com/3xDevOps/cloudfield/pull/1054) took the same head to main.

```sh
C=768abba05e45192a0c3068239ab4c1ba1422ecd2
nice -n 19 timeout 30 git log --format='%B%x00' "$C"
for path in issues issues/comments pulls/comments; do
  q='per_page=100&sort=created&direction=asc'
  if [ "$path" = issues ]; then q="$q&state=all"; fi
  nice -n 19 timeout 240 gh api --paginate "repos/3xDevOps/cloudfield/$path?$q"
done
```

Search each record once per expression, ignoring case and collapsing whitespace. A looks for references to repeated work and B for coordination. Both include false positives such as feature descriptions.

```text
A  \b(same fix|same change|duplicate of|superseded by|folded into|already fixed by)\b
B  \boverlap (advisory|advisories|notice|notices)\b|\bcoord\.send\b
```

| August–December 2026 | Records | A | B |
| --- | ---: | ---: | ---: |
| Reachable commit messages | 1,998 | 18 | 12 |
| PR titles plus bodies (1,981 merged, 71 closed unmerged, 37 open) | 2,089 | 54 | 16 |
| Issue titles plus bodies | 521 | 3 | 0 |
| Conversation comments on PRs and issues | 1,988 | 45 | 3 |
| Inline review comments | 6,149 | 16 | 6 |

**Independent closure screen.** Of 71 closed unmerged PRs, 64 had a conversation comment by a GitHub `User`. Search the last such comment by creation time for `(?i)\b(same|duplicate|redundant)\b`. Of 21 hits, exclude planned replacements and folds (5), incidental wording (4) and prior main coverage (1). Require overlapping PR lifetimes, matching behavior and a common file. Check both patches with `gh api "repos/3xDevOps/cloudfield/pulls/$n/files?per_page=100"` and the merged change in Git. For issue comments use `(?i)\bduplicate of #\d+`.

**Attribution.** Compare `user.id` and the final capture in `(?im)^Opened from \w+ (run|session) (run-[a-z0-9]+)\s*$`. Exactly one line matched in 1,368 PRs, including historical wording ([docs/coordination.md:1243–1247](https://github.com/3xDevOps/cloudfield/blob/768abba05e45192a0c3068239ab4c1ba1422ecd2/docs/coordination.md#L1243-L1247)).

**Lower bound only.** This screen misses other wording, deleted records, review summaries, unpublished work and PRs still open. GitHub text reflects edits visible at collection. No live session data or private communications were checked. Effort lost and prevention rates are unknown.

## Would an exact lookup have found these cases?

For the eleven table pairs, compare GitHub GraphQL `title` lowercased, then compare sets of matches in `title` plus `body` on each side. No pair has equal titles. No pair shares a literal Linear issue prefix matched by `https://linear\.app/[^ /]+/issue/[A-Za-z]+-\d+`. Four pairs share a Go test token matched by `\bTest[A-Z][A-Za-z0-9_]*` (#1241, #1275, #1381 and #2149 and their counterparts). These are later, editable PR descriptions. They do not tell us the task text, issue links or test names known at launch. Test manual lookup by failure name alongside exact matching.

The narrow final-comment screen also misses [#914](https://github.com/3xDevOps/cloudfield/pull/914#issuecomment-6864934635). Its author reported taking it out of the queue because [#911](https://github.com/3xDevOps/cloudfield/pull/911) covered the same retry. The [last comment](https://github.com/3xDevOps/cloudfield/pull/914#issuecomment-6866018868) says “superseded” without a screen keyword. Both PRs changed `internal/guest/helper/main_linux.go`. Count this as additional evidence outside the eleven.
