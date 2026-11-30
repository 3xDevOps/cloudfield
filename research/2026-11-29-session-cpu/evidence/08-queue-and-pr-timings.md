# 08 - Pull request and merge queue timings, last 48 hours

Collected 2026-11-29 from GitHub with the `gh` CLI (read-only GETs and
GraphQL queries). Nothing was triggered, re-run, cancelled or commented. No
build or test ran locally. Raw JSON stayed under `/tmp`, outside the
repository. Pull requests are identified by number only. Durations in
`02-ci-timings.md` (step timings of 20 + 20 runs) are not repeated here.

## Window and counts

- Query time: about 2026-11-29T21:25Z. Window start: 2026-11-27T21:24Z (48 h earlier).
- Pull requests: every PR merged into `main` with `mergedAt` from window start
  on: **119 PRs**, merged 2026-11-27T21:52:46Z to 2026-11-29T21:13:40Z. All 119
  were created from 2026-11-26T07:30Z on.
- `ci.yml` workflow runs created from window start: 639 `pull_request` runs
  (336 success, 59 failure, 239 cancelled, 3 in progress, 2
  `action_required`) and 177 `merge_group` runs (91 success, 52 failure, 32
  cancelled, 2 in progress). Jobs were fetched for every finished run except
  two `pull_request` runs created minutes before the query (fetch error, not
  retried); they do not enter any job statistic.
- Run-level statistics below use runs whose jobs were fetched; in-progress
  runs are excluded.

## Method (exact commands and queries)

1. PR list: `gh pr list -R 3xDevOps/cloudfield --state merged --search
   "merged:>=2026-11-27T21:24:00Z" --limit 400 --json
   number,createdAt,mergedAt,isDraft` -> 119 rows. (A query that also asked for
   `commits` was refused by GraphQL: "exceeds the maximum limit of 500,000"
   nodes.)
2. Per PR, `gh api graphql` on `repository.pullRequest(number)` with
   `commits { totalCount }` and `timelineItems(first:100, itemTypes:[READY_FOR_REVIEW_EVENT,
   CONVERT_TO_DRAFT_EVENT, ADDED_TO_MERGE_QUEUE_EVENT,
   REMOVED_FROM_MERGE_QUEUE_EVENT, MERGED_EVENT, HEAD_REF_FORCE_PUSHED_EVENT,
   PULL_REQUEST_COMMIT])`, reading `createdAt` on each event, `reason` on
   `RemovedFromMergeQueueEvent`, and `commit { committedDate authoredDate }` on
   `PullRequestCommit`; paginated with `pageInfo.endCursor` until done. All
   event names existed; no query failed. Timeline totals: 2475 commits, 168
   `AddedToMergeQueueEvent`, 168 `RemovedFromMergeQueueEvent` (119 with reason
   `merged`), 131 `ReadyForReviewEvent`, 13 `ConvertToDraftEvent`, 31
   `HeadRefForcePushedEvent`, 119 `MergedEvent`.
3. Runs: `gh api --paginate
   'repos/3xDevOps/cloudfield/actions/workflows/ci.yml/runs?event=<pull_request|merge_group>&created=>=2026-11-26T00:00:00Z&per_page=100'`
   (1279 runs). A run maps to a PR by its `pull_requests[0].number`, else by
   `head_branch` equal to the PR's head ref (pull requests), or by the
   `pr-<n>-` segment of `head_branch` (merge queue).
4. Jobs: `gh api --paginate repos/3xDevOps/cloudfield/actions/runs/<id>/jobs`
   for every `success`, `failure` or `cancelled` run created from
   2026-11-27T00:00Z (1219 runs), keeping `name`, `conclusion`, `created_at`,
   `started_at`, `completed_at`. Skipped jobs are dropped.
5. Statistics by Python (`statistics.median`; p90 is nearest rank,
   `sorted[ceil(0.9 n) - 1]`; max exact). Timestamps have 1 s resolution.

Definitions:

- **first commit**: earliest `authoredDate` among the PR's commits. It is the
  authoring time, not the push time: GitHub does not expose when the first
  push happened. Child branches carry their ancestors' commits (project
  memory), so for stacked PRs it can predate the PR's own work by days. The
  robust alternative, PR creation to ready, is reported next to it.
- **ready**: the last `ReadyForReviewEvent` at or before the first enqueue; the
  PR's `createdAt` when it was never draft (1 PR).
- **first enqueue**: earliest `AddedToMergeQueueEvent` before merge. **in the
  queue**: first enqueue to `mergedAt`, which includes every re-enqueue.
- **removal**: a `RemovedFromMergeQueueEvent` whose `reason` is not `merged`.
  Reason strings are as the API returned them.
- **pushes**: not exposed directly. Reported as commits in the PR, force-push
  events, and the number of distinct `head_sha` values among the PR's
  `pull_request` runs (each push that started CI; pushes superseded
  before CI started are missed).
- **last PR CI run**: the latest-created `pull_request` run before merge whose
  conclusion is `success` or `failure`; wall time = its earliest job
  `created_at` to its latest job `completed_at` (the same wall-clock
  definition as `02-ci-timings.md`).
- **job queue wait**: job `started_at - created_at`. Check on 122 successful
  queue runs: the first end-to-end shard's `created_at` minus the `changes`
  job's `completed_at` has median 0 s, max 1 s, and the `changes` job is
  created 1 s after its run. So a job's `created_at` is when its `needs` were
  satisfied, and the wait is time spent waiting for a runner.
- **run runner wait**: run `created_at` to the earliest job `started_at`. The
  first job is always `changes` (611 of 611 `pull_request` runs and 175 of 175
  `merge_group` runs checked), a job of about 6 s, so this number is low
  by construction; the per-job waits are the better measure.

## A. Per-PR table

Minutes unless stated. fc = first commit author date to ready; cr = PR creation to ready; r>q = ready to first enqueue; q = first enqueue to merge; rm = queue removals other than merge (reasons); ci = wall minutes of the last non-cancelled pull_request CI run before merge.

| PR | draft first | fc>ready | cr>ready | r>q | q | rm (reasons) | commits | force-pushes | head SHAs in PR runs | ci last (min) |
|---|---|---|---|---|---|---|---|---|---|---|
| #1165 | yes | 1551.1 | 429.4 | 283.4 | 654.6 | 1 (manual) | 11 | 0 | 5 | 31.0 |
| #1133 | yes | 1925.0 | 1924.7 | 0.4 | 384.4 | 0 (-) | 60 | 3 | 24 | 22.5 |
| #1181 | yes | 431.0 | 189.7 | 216.4 | 758.3 | 2 (manual,manual) | 5 | 0 | 2 | 99.8 |
| #1184 | yes | 832.2 | 831.9 | 0.1 | 332.2 | 0 (-) | 8 | 0 | 4 | 15.2 |
| #1148 | yes | 1548.3 | 981.2 | 0.1 | 760.3 | 1 (merge_conflict) | 83 | 0 | 13 | 10.8 |
| #1200 | yes | 102.6 | 102.0 | 0.1 | 718.0 | 1 (merge_conflict) | 6 | 0 | 4 | 15.3 |
| #1206 | yes | 126.8 | 118.9 | 89.8 | 625.6 | 1 (manual) | 9 | 0 | 6 | 14.8 |
| #1187 | yes | 1551.2 | 121.6 | 585.0 | 632.6 | 2 (manual,manual) | 20 | 0 | 4 | 16.9 |
| #1186 | yes | 1220.7 | 1168.2 | 30.4 | 181.7 | 0 (-) | 16 | 0 | 7 | 14.5 |
| #1221 | yes | 236.1 | 176.4 | 0.1 | 176.6 | 0 (-) | 7 | 0 | 2 | 29.3 |
| #1157 | yes | 1551.1 | 480.1 | 597.0 | 687.5 | 2 (manual,manual) | 27 | 0 | 3 | 20.9 |
| #1203 | yes | 127.2 | 120.8 | 20.7 | 930.7 | 1 (merge_conflict) | 10 | 0 | 4 | 18.3 |
| #1218 | yes | 239.2 | 235.1 | 16.3 | 211.2 | 0 (-) | 8 | 0 | 6 | 16.0 |
| #1226 | yes | 37.9 | 37.6 | 12.4 | 192.2 | 0 (-) | 4 | 0 | 4 | 14.9 |
| #1222 | yes | 95.2 | 95.2 | 0.0 | 342.4 | 2 (manual,manual) | 8 | 0 | 7 | 19.6 |
| #1174 | yes | 1551.2 | 263.5 | 597.0 | 835.8 | 3 (manual,manual,manual) | 44 | 0 | 6 | 40.0 |
| #1232 | no | 1.3 | 0.0 | 18.5 | 201.4 | 0 (-) | 1 | 0 | 1 | 18.2 |
| #1227 | yes | 87.4 | 87.0 | 27.7 | 188.7 | 0 (-) | 11 | 0 | 9 | 8.1 |
| #1132 | yes | 1605.4 | 1604.3 | 31.4 | 1198.2 | 4 (manual,manual,manual,manual) | 75 | 6 | 20 | 11.6 |
| #1220 | yes | 9.1 | 8.6 | 111.9 | 479.5 | 2 (manual,manual) | 2 | 0 | 2 | 21.4 |
| #1223 | yes | 222.4 | 126.5 | 0.0 | 364.8 | 1 (manual) | 23 | 0 | 6 | 22.4 |
| #1233 | yes | 21.1 | 20.9 | 0.0 | 138.1 | 0 (-) | 1 | 0 | 1 | 11.6 |
| #1191 | yes | 1551.2 | 32.1 | 599.1 | 983.7 | 1 (manual) | 53 | 0 | 5 | 10.1 |
| #1235 | yes | 14.8 | 14.6 | 0.1 | 100.2 | 0 (-) | 1 | 0 | 1 | 8.8 |
| #1236 | yes | 22.9 | 22.9 | 0.0 | 98.0 | 0 (-) | 2 | 0 | 2 | 15.2 |
| #1131 | yes | 2868.9 | 2868.4 | 0.5 | 112.7 | 0 (-) | 54 | 6 | 13 | 15.8 |
| #1155 | yes | 205.6 | 205.4 | 525.9 | 1380.2 | 3 (manual,merge_conflict,merge_conflict) | 10 | 1 | 8 | 10.5 |
| #1219 | yes | 242.7 | 221.2 | 20.3 | 515.7 | 1 (merge_conflict) | 7 | 0 | 5 | 9.3 |
| #1202 | yes | 139.6 | 135.0 | 85.6 | 1195.7 | 1 (manual) | 18 | 0 | 5 | 10.0 |
| #1224 | yes | 222.7 | 88.5 | 0.0 | 505.0 | 1 (manual) | 38 | 0 | 8 | 10.9 |
| #1149 | yes | 2403.2 | 1684.0 | 19.9 | 521.2 | 2 (merge_conflict,manual) | 141 | 0 | 20 | 13.7 |
| #1242 | yes | 24.7 | 24.6 | 0.0 | 78.0 | 0 (-) | 1 | 0 | 1 | 18.7 |
| #1197 | yes | 1443.7 | 1443.6 | 0.9 | 75.8 | 0 (-) | 17 | 2 | 10 | 0.5 |
| #1176 | yes | 501.7 | 480.8 | 284.9 | 1211.3 | 2 (failed_checks,manual) | 10 | 1 | 9 | 14.1 |
| #1247 | yes | 22.2 | 22.1 | 0.0 | 131.2 | 0 (-) | 2 | 0 | 2 | 11.8 |
| #1244 | yes | 74.7 | 41.1 | 12.1 | 142.9 | 0 (-) | 6 | 0 | 2 | 11.4 |
| #1248 | yes | 17.9 | 17.8 | 0.0 | 148.1 | 0 (-) | 1 | 0 | 1 | 8.0 |
| #1238 | yes | 232.0 | 231.9 | 0.0 | 182.5 | 0 (-) | 7 | 0 | 7 | 12.6 |
| #1144 | yes | 2965.4 | 2873.7 | 19.8 | 174.9 | 0 (-) | 193 | 3 | 2 | 15.0 |
| #1237 | yes | 192.8 | 192.7 | 0.0 | 255.3 | 1 (failed_checks) | 5 | 0 | 5 | 10.7 |
| #1228 | yes | 745.1 | 523.6 | 0.6 | 224.3 | 1 (manual) | 55 | 0 | 7 | 10.9 |
| #1249 | yes | 21.1 | 21.0 | 0.0 | 111.5 | 0 (-) | 1 | 0 | 1 | 20.9 |
| #1251 | yes | 158.5 | 11.1 | 0.0 | 41.4 | 0 (-) | 1 | 0 | 1 | 10.9 |
| #1245 | yes | 143.7 | 142.7 | 122.4 | 68.4 | 0 (-) | 7 | 0 | 3 | 12.2 |
| #1143 | yes | 2610.5 | 3100.5 | 0.1 | 72.0 | 0 (-) | 271 | 0 | 16 | 13.6 |
| #1183 | yes | 2050.0 | 1968.5 | 156.8 | 87.8 | 0 (-) | 18 | 2 | 7 | 9.9 |
| #1173 | yes | 2361.9 | 2299.4 | 0.0 | 32.6 | 0 (-) | 288 | 0 | 3 | 8.2 |
| #1253 | yes | 63.8 | 63.6 | 0.0 | 84.0 | 2 (manual,failed_checks) | 7 | 0 | 6 | 14.4 |
| #1256 | yes | 76.8 | 75.9 | 0.1 | 92.8 | 0 (-) | 1 | 0 | 1 | 7.6 |
| #1258 | yes | 23.4 | 11.2 | 0.1 | 124.7 | 0 (-) | 1 | 0 | 1 | 9.3 |
| #1243 | yes | 482.0 | 421.1 | 0.1 | 124.8 | 1 (failed_checks) | 3 | 0 | 2 | 22.9 |
| #1263 | yes | 17.7 | 17.6 | 0.4 | 45.3 | 0 (-) | 1 | 1 | 2 | 6.9 |
| #1225 | yes | 733.5 | 561.3 | 11.6 | 523.1 | 1 (manual) | 74 | 0 | 22 | 23.4 |
| #1264 | yes | 14.2 | 14.2 | 0.0 | 40.2 | 0 (-) | 1 | 0 | 1 | 12.9 |
| #1199 | yes | 2473.9 | 1969.2 | 20.1 | 37.0 | 0 (-) | 22 | 0 | 5 | 18.5 |
| #1265 | yes | 26.4 | 26.2 | 0.0 | 78.8 | 0 (-) | 1 | 0 | 1 | 16.5 |
| #1259 | yes | 166.5 | 166.5 | 0.0 | 71.1 | 0 (-) | 9 | 0 | 9 | 15.5 |
| #1231 | yes | 1273.5 | 1010.1 | 19.5 | 54.8 | 0 (-) | 93 | 0 | 14 | 19.0 |
| #1260 | yes | 65.6 | 65.3 | 17.6 | 121.8 | 1 (merge_conflict) | 5 | 0 | 5 | 16.1 |
| #1229 | yes | 1356.4 | 1125.0 | 16.4 | 26.6 | 0 (-) | 90 | 0 | 13 | 15.9 |
| #1266 | yes | 22.0 | 15.2 | 0.1 | 142.7 | 0 (-) | 1 | 0 | 1 | 12.3 |
| #1261 | yes | 291.1 | 285.6 | 0.1 | 102.3 | 0 (-) | 2 | 0 | 2 | 13.3 |
| #1246 | yes | 708.6 | 700.7 | 0.1 | 142.7 | 0 (-) | 2 | 0 | 2 | 10.3 |
| #1215 | yes | 3955.9 | 2004.0 | 27.4 | 117.0 | 0 (-) | 69 | 0 | 5 | 12.7 |
| #1274 | yes | 37.3 | 37.3 | 0.0 | 37.7 | 0 (-) | 1 | 0 | 1 | 32.3 |
| #1250 | yes | 616.8 | 614.9 | 0.1 | 98.9 | 0 (-) | 10 | 0 | 6 | 19.9 |
| #1273 | yes | 39.8 | 76.0 | 0.0 | 64.1 | 0 (-) | 3 | 2 | 5 | 13.0 |
| #1268 | yes | 149.0 | 95.4 | 0.0 | 61.9 | 0 (-) | 1 | 0 | 1 | 14.2 |
| #1276 | yes | 87.2 | 86.1 | 0.0 | 89.0 | 0 (-) | 1 | 0 | 1 | 26.4 |
| #1269 | yes | 113.5 | 105.1 | 0.0 | 89.2 | 0 (-) | 1 | 0 | 1 | 31.4 |
| #1277 | yes | 80.8 | 50.2 | 0.1 | 111.5 | 0 (-) | 1 | 0 | 1 | 15.4 |
| #1282 | yes | 8.5 | 7.4 | 0.1 | 137.9 | 0 (-) | 1 | 0 | 1 | 7.1 |
| #1279 | yes | 96.7 | 36.0 | 0.0 | 159.9 | 0 (-) | 2 | 0 | 1 | 29.4 |
| #1257 | yes | 755.6 | 615.4 | 0.1 | 167.8 | 0 (-) | 18 | 0 | 5 | 32.7 |
| #1283 | yes | 5.7 | 3.7 | 8.8 | 159.8 | 0 (-) | 1 | 0 | 1 | 12.4 |
| #1280 | yes | 57.4 | 54.2 | 0.1 | 160.5 | 0 (-) | 1 | 0 | 1 | 21.3 |
| #1230 | yes | 1402.3 | 1170.5 | 11.7 | 470.2 | 1 (manual) | 95 | 0 | 15 | 13.7 |
| #1281 | yes | 63.0 | 63.0 | 12.5 | 163.9 | 0 (-) | 3 | 0 | 3 | 14.8 |
| #1267 | yes | 204.5 | 204.4 | 0.2 | 182.7 | 0 (-) | 5 | 0 | 4 | 22.7 |
| #1292 | yes | 17.1 | 5.2 | 10.8 | 38.0 | 0 (-) | 1 | 0 | 1 | 15.9 |
| #1293 | yes | 63.9 | 3.8 | 15.5 | 28.4 | 0 (-) | 1 | 0 | 1 | 19.2 |
| #1291 | yes | 73.7 | 51.6 | 12.6 | 40.9 | 0 (-) | 5 | 0 | 4 | 12.3 |
| #1294 | yes | 6.6 | 3.4 | 8.6 | 57.1 | 0 (-) | 1 | 0 | 1 | 11.9 |
| #1295 | yes | 29.1 | 28.6 | 15.7 | 27.8 | 0 (-) | 4 | 0 | 3 | 14.4 |
| #1286 | yes | 264.5 | 262.8 | 8.2 | 62.4 | 0 (-) | 16 | 0 | 13 | 10.7 |
| #1288 | yes | 234.2 | 234.2 | 0.0 | 130.0 | 1 (manual) | 18 | 0 | 13 | 20.6 |
| #1285 | yes | 317.1 | 316.0 | 1.9 | 78.3 | 1 (manual) | 16 | 0 | 13 | 17.0 |
| #1290 | yes | 291.4 | 290.9 | 10.5 | 29.9 | 0 (-) | 6 | 0 | 4 | 10.3 |
| #1305 | yes | 95.4 | 34.1 | 14.0 | 41.7 | 0 (-) | 5 | 0 | 5 | 13.2 |
| #1234 | yes | 1402.2 | 1139.4 | 24.2 | 597.2 | 1 (merge_conflict) | 37 | 0 | 12 | 6.6 |
| #1307 | yes | 380.4 | 15.4 | 0.0 | 191.4 | 1 (failed_checks) | 36 | 0 | 3 | 12.2 |
| #1318 | yes | 86.2 | 85.7 | 0.2 | 29.6 | 0 (-) | 2 | 0 | 2 | 17.3 |
| #1325 | yes | 37.7 | 37.3 | 0.3 | 57.0 | 0 (-) | 1 | 0 | 1 | 14.2 |
| #1323 | yes | 59.2 | 59.0 | 0.1 | 116.9 | 0 (-) | 1 | 0 | 1 | 9.2 |
| #1315 | yes | 115.2 | 114.8 | 0.3 | 109.2 | 0 (-) | 2 | 0 | 2 | 10.6 |
| #1314 | yes | 111.3 | 110.8 | 0.4 | 116.3 | 0 (-) | 3 | 0 | 2 | 11.9 |
| #1312 | yes | 142.8 | 126.2 | 0.2 | 109.3 | 0 (-) | 2 | 0 | 2 | 14.9 |
| #1300 | yes | 279.2 | 279.0 | 0.0 | 114.7 | 0 (-) | 6 | 0 | 5 | 13.2 |
| #1297 | yes | 223.8 | 414.8 | 0.0 | 96.4 | 0 (-) | 8 | 1 | 16 | 15.3 |
| #1331 | yes | 13.4 | 13.4 | 22.8 | 89.8 | 0 (-) | 2 | 0 | 2 | 26.0 |
| #1309 | yes | 281.2 | 280.6 | 8.8 | 65.2 | 0 (-) | 11 | 0 | 11 | 31.1 |
| #1320 | yes | 199.8 | 199.6 | 0.1 | 62.8 | 0 (-) | 8 | 0 | 5 | 9.0 |
| #1317 | yes | 226.4 | 226.1 | 0.3 | 82.2 | 0 (-) | 2 | 0 | 2 | 14.4 |
| #1333 | yes | 383.0 | 164.8 | 0.1 | 69.3 | 0 (-) | 20 | 0 | 8 | 19.4 |
| #1330 | yes | 192.7 | 190.7 | 0.0 | 69.5 | 0 (-) | 9 | 0 | 9 | 18.7 |
| #1316 | yes | 227.6 | 227.2 | 0.4 | 148.2 | 0 (-) | 2 | 0 | 2 | 16.4 |
| #1302 | yes | 256.0 | 330.3 | 0.1 | 222.7 | 2 (manual,manual) | 29 | 1 | 21 | 20.6 |
| #1332 | yes | 211.4 | 210.6 | 0.0 | 62.4 | 0 (-) | 4 | 0 | 4 | 16.5 |
| #1326 | yes | 298.2 | 274.5 | 0.1 | 79.2 | 0 (-) | 20 | 0 | 8 | 22.2 |
| #1335 | yes | 55.6 | 53.6 | 0.0 | 76.1 | 0 (-) | 4 | 0 | 3 | 21.0 |
| #1324 | yes | 319.3 | 312.9 | 0.0 | 97.3 | 0 (-) | 14 | 0 | 7 | 18.9 |
| #1322 | yes | 346.6 | 346.1 | 0.2 | 94.1 | 0 (-) | 2 | 0 | 2 | 15.3 |
| #1319 | yes | 353.7 | 353.4 | 0.3 | 115.2 | 0 (-) | 2 | 0 | 2 | 21.0 |
| #1328 | yes | 328.4 | 310.1 | 0.0 | 116.0 | 0 (-) | 5 | 0 | 3 | 19.6 |
| #1337 | yes | 59.7 | 51.5 | 0.1 | 117.5 | 0 (-) | 1 | 1 | 3 | 26.4 |
| #1311 | yes | 435.0 | 374.5 | 0.0 | 212.3 | 1 (manual) | 20 | 0 | 18 | 38.3 |
| #1303 | yes | 552.3 | 552.2 | 22.7 | 118.4 | 0 (-) | 17 | 1 | 16 | 22.6 |
| #1334 | yes | 274.9 | 274.8 | 27.1 | 92.5 | 0 (-) | 10 | 0 | 9 | 25.1 |
| #1287 | yes | 931.1 | 931.1 | 24.1 | 89.7 | 0 (-) | 9 | 0 | 7 | 24.3 |

## B. Summary over 119 PRs (n | median | p90 | max)

| Measure | n | median | p90 | max |
|---|---|---|---|---|
| first commit (author date) to ready, min | 119 | 211.4 | 1551.2 | 3955.9 |
| PR creation to ready, min | 119 | 166.5 | 1170.5 | 3100.5 |
| ready to first enqueue, min | 119 | 0.2 | 89.8 | 599.1 |
| first enqueue to merge, min | 119 | 116.9 | 654.6 | 1380.2 |
| first commit to merge, min | 119 | 387.4 | 2489.1 | 4100.4 |
| commits in the PR | 119 | 6 | 60 | 288 |
| force-pushes | 119 | 0 | 1 | 6 |
| distinct head SHAs seen in pull_request runs (proxy for pushes that started CI; all PRs were created after the first run fetched, 2026-11-26T06:29Z) | 119 | 4 | 13 | 24 |
| last PR CI run wall time, min | 119 | 15.2 | 26.4 | 99.8 |
| queue removals that were not the merge, per PR | 119 | 0 | 2 | 4 |

PRs that were draft at some point: 118 of 119. Never draft: 1.
PRs with >=1 non-merge queue removal: 33. Total non-merge removals: 49. Total enqueues (<= merge): 168.
Removal reasons (non-merge): manual=35, merge_conflict=9, failed_checks=5
PRs with no enqueue event before merge: 0
PRs with no last-CI-run wall time established: 0

draft first (n=118): median fc>ready 216.9, cr>ready 171.4, r>q 0.2, q 116.6, ci 15.1
never draft (n=1): median fc>ready 1.3, cr>ready 0.0, r>q 18.5, q 201.4, ci 18.2

### C. Median PR life split

| Part | all PRs median (min) | all PRs mean (min) | PRs never removed from queue, median (min) |
|---|---|---|---|
| (a) first commit to ready | 211.4 | 520.7 | 146.4 |
| (b) ready to first enqueue | 0.2 | 40.9 | 0.1 |
| (c) first enqueue to merge | 116.9 | 232.6 | 96.9 |
| total first commit to merge | 387.4 | 794.2 | 254.5 |
n all = 119, n never removed = 86
Mean share of total: a 53%, b 4%, c 44%
Sum-of-parts share of total time: a 66%, b 5%, c 29%

## D. merge_group runs created on/after 2026-11-27T21:24:00Z

Runs: 177 total; by conclusion: {None: 2, 'success': 91, 'cancelled': 32, 'failure': 52}
Completed runs whose jobs could not be fetched: []

- success: runner wait (run created to first job started), s: n|median|p90|max = 91 | 3 | 92 | 246;  run time (first job start to last job end), min: 91 | 30.8 | 38.1 | 50.1
- failure: runner wait (run created to first job started), s: n|median|p90|max = 52 | 3 | 156 | 415;  run time (first job start to last job end), min: 52 | 31.3 | 40.6 | 47.2
- success+failure: runner wait (run created to first job started), s: n|median|p90|max = 143 | 3 | 101 | 415;  run time (first job start to last job end), min: 143 | 31.2 | 38.5 | 50.1
- cancelled: runner wait (run created to first job started), s: n|median|p90|max = 32 | 3 | 65 | 245;  run time (first job start to last job end), min: 32 | 23.7 | 39.1 | 56.2

### Per-job queue wait (job started_at - created_at, s) and duration (completed - started, min), merge_group runs that finished success or failure

| Job | n | wait median | wait p90 | wait max | duration median | duration p90 | duration max | failed |
|---|---|---|---|---|---|---|---|---|
| CI gate | 143 | 3 | 107 | 466 | 0.1 | 0.1 | 0.1 | 52 |
| audit | 143 | 4 | 579 | 1480 | 0.1 | 0.1 | 0.2 | 0 |
| build-and-test | 143 | 6 | 485 | 1313 | 12.3 | 15.6 | 26.6 | 16 |
| changes | 143 | 3 | 100 | 414 | 0.1 | 0.2 | 0.3 | 0 |
| dashboard | 143 | 3 | 471 | 1318 | 10.6 | 14.2 | 14.9 | 3 |
| lint | 143 | 3 | 434 | 1385 | 6.6 | 8.3 | 9.6 | 6 |
| store-tests | 143 | 3 | 478 | 1414 | 4.5 | 5.5 | 6.0 | 0 |
| suite / arm64 | 143 | 23 | 344 | 649 | 2.8 | 3.3 | 4.0 | 0 |
| suite / dashboard-e2e (1/2) | 143 | 129 | 600 | 1346 | 15.2 | 16.6 | 22.5 | 1 |
| suite / dashboard-e2e (2/2) | 143 | 200 | 620 | 1427 | 19.4 | 21.1 | 32.7 | 7 |
| suite / edge-image / build and smoke (arm64) | 143 | 102 | 311 | 598 | 1.0 | 1.2 | 1.7 | 0 |
| suite / edge-image / build, smoke and upgrade (amd64) | 143 | 116 | 397 | 970 | 5.0 | 5.9 | 7.2 | 1 |
| suite / integration (server-flows, scheduler, rest, agents, smoke) | 143 | 81 | 522 | 1164 | 23.6 | 26.6 | 47.0 | 16 |
| suite / integration (server-rest, browser) | 143 | 133 | 617 | 1259 | 26.3 | 30.4 | 31.8 | 0 |
| suite / kvm / make test-kvm | 67 | 85 | 384 | 1059 | 24.0 | 26.1 | 28.6 | 10 |
| suite / release-build (binaries, desktop, android) | 143 | 168 | 572 | 1478 | 6.7 | 7.4 | 16.7 | 2 |
| suite / windows | 143 | 26 | 240 | 609 | 4.0 | 4.4 | 5.7 | 7 |
| suite / windows-install / install (powershell, Node on PATH, desktop zip) | 143 | 92 | 462 | 1546 | 7.7 | 8.6 | 10.9 | 0 |
| suite / windows-install / install (pwsh, Node downloaded, desktop source) | 143 | 134 | 386 | 932 | 7.3 | 8.1 | 8.7 | 0 |
| suite / windows-install / update (amd64, running aether.exe and desktop) | 143 | 102 | 411 | 1144 | 13.1 | 14.2 | 15.9 | 9 |
| suite / windows-install / update (arm64, running aether.exe and desktop) | 143 | 39 | 321 | 666 | 13.7 | 15.1 | 16.1 | 1 |
| all jobs | 2927 | 38 | 437 | 1546 | | | | |

### Failed merge_group runs: failing jobs (conclusion failure; excluding CI gate and the suite wrapper rows)

Failed runs: 52 of 143 finished (success+failure) = 36%
- suite / integration (server-flows, scheduler, rest, agents, smoke): failed in 16 runs
- build-and-test: failed in 16 runs
- suite / kvm / make test-kvm: failed in 10 runs
- suite / windows-install / update (amd64, running aether.exe and desktop): failed in 9 runs
- suite / windows: failed in 7 runs
- suite / dashboard-e2e (2/2): failed in 7 runs
- lint: failed in 6 runs
- dashboard: failed in 3 runs
- suite / release-build (binaries, desktop, android): failed in 2 runs
- suite / dashboard-e2e (1/2): failed in 1 runs
- suite / edge-image / build, smoke and upgrade (amd64): failed in 1 runs
- suite / windows-install / update (arm64, running aether.exe and desktop): failed in 1 runs

Failing-job sets:
- 7 run(s): suite / windows-install / update (amd64, running aether.exe and desktop)
- 6 run(s): suite / windows
- 6 run(s): build-and-test
- 5 run(s): suite / dashboard-e2e (2/2)
- 5 run(s): build-and-test; suite / integration (server-flows, scheduler, rest, agents, smoke)
- 4 run(s): suite / integration (server-flows, scheduler, rest, agents, smoke)
- 2 run(s): suite / release-build (binaries, desktop, android)
- 2 run(s): build-and-test; lint; suite / integration (server-flows, scheduler, rest, agents, smoke); suite / kvm / make test-kvm
- 2 run(s): suite / kvm / make test-kvm
- 1 run(s): suite / dashboard-e2e (2/2); suite / windows
- 1 run(s): suite / dashboard-e2e (2/2); suite / integration (server-flows, scheduler, rest, agents, smoke)
- 1 run(s): build-and-test; suite / kvm / make test-kvm
- 1 run(s): build-and-test; dashboard; lint; suite / integration (server-flows, scheduler, rest, agents, smoke); suite / kvm / make test-kvm
- 1 run(s): suite / dashboard-e2e (1/2)
- 1 run(s): suite / kvm / make test-kvm; suite / windows-install / update (amd64, running aether.exe and desktop)
- 1 run(s): build-and-test; dashboard; suite / integration (server-flows, scheduler, rest, agents, smoke)
- 1 run(s): suite / edge-image / build, smoke and upgrade (amd64)
- 1 run(s): suite / integration (server-flows, scheduler, rest, agents, smoke); suite / windows-install / update (arm64, running aether.exe and desktop)
- 1 run(s): lint; suite / kvm / make test-kvm; suite / windows-install / update (amd64, running aether.exe and desktop)
- 1 run(s): lint; suite / integration (server-flows, scheduler, rest, agents, smoke); suite / kvm / make test-kvm
- 1 run(s): lint; suite / kvm / make test-kvm
- 1 run(s): dashboard

### Dashboard end-to-end shards, success runs: job duration

- suite / dashboard-e2e (1/2): n|median|p90|max min = 91 | 15.3 | 17.3 | 22.5
- suite / dashboard-e2e (2/2): n|median|p90|max min = 91 | 19.2 | 21.1 | 32.7

Longest job (started to completed) in each successful run: suite / integration (server-rest, browser)=52; suite / integration (server-flows, scheduler, rest, agents, smoke)=31; suite / kvm / make test-kvm=6; suite / dashboard-e2e (2/2)=2

Last job to finish (excluding gate) in each successful run: suite / integration (server-rest, browser)=52; suite / integration (server-flows, scheduler, rest, agents, smoke)=25; suite / kvm / make test-kvm=8; suite / dashboard-e2e (2/2)=5; suite / dashboard-e2e (1/2)=1

## E. pull_request runs of ci.yml created on/after 2026-11-27T21:24:00Z

Runs: 639; by conclusion: {None: 3, 'success': 336, 'cancelled': 239, 'failure': 59, 'action_required': 2}
- success: runner wait (run created to first job started), s: n|median|p90|max = 335 | 46 | 451 | 1078;  run time min: 335 | 14.4 | 21.5 | 85.9
- failure: runner wait (run created to first job started), s: n|median|p90|max = 59 | 70 | 394 | 875;  run time min: 59 | 16.8 | 26.8 | 34.8
- success+failure: runner wait (run created to first job started), s: n|median|p90|max = 394 | 48 | 435 | 1078;  run time min: 394 | 14.9 | 22.1 | 85.9
- cancelled (with a started job): runner wait (run created to first job started), s: n|median|p90|max = 217 | 54 | 385 | 1234;  run time min: 217 | 8.4 | 17.9 | 33.3

### Per-job queue wait for pull_request runs (success+failure), s

| Job | n | wait median | wait p90 | wait max |
|---|---|---|---|---|
| CI gate | 394 | 11 | 259 | 914 |
| audit | 394 | 32 | 370 | 1219 |
| build-and-test | 326 | 56 | 383 | 1284 |
| changes | 394 | 25 | 311 | 1006 |
| dashboard | 221 | 33 | 366 | 1607 |
| lint | 326 | 43 | 347 | 1161 |
| store-tests | 326 | 38 | 388 | 1298 |
| all jobs | 2381 | 30 | 347 | 1607 |

First job to start: pull_request/changes=611; merge_group/changes=175

## F. Time in the queue, split (PRs with a successful queue run under their own number)

Source: `merge_group` runs with `conclusion` success whose `head_branch`
contains `pr-<n>-`, matched to the PR; 92 of 119 PRs have one (the rest were
merged by a batch run named for another PR, or by a run not matched; not
established which). Minutes, n=92:

| Step | median | p90 | max |
|---|---|---|---|
| last enqueue to that run's creation | 55.1 | 160.6 | 383.2 |
| the run, created to last job completed | 32.0 | 39.2 | 60.9 |
| last job completed to `mergedAt` | 0.4 | 0.5 | 0.5 |

Of a median 117 min first enqueue to merge, the PR's own successful run is
about 32 min; the rest is waiting for entries ahead and re-enqueues. The 33
PRs with at least one non-merge removal have a median enqueue-to-merge of 521
min; the 86 without, 97 min.

## G. The one-CPU session VM and PR #1253

### G1. Quote on the dashboard end-to-end suite in a one-CPU session sandbox

Source: https://github.com/3xDevOps/cloudfield/pull/1309#issuecomment-7255867017
(`gh api repos/3xDevOps/cloudfield/issues/comments/7255867017`; created
2026-11-29T12:30:54Z, body shows a status written at 21:05Z). Section "Rule
for dashboard changes (owner, 2026-11-29)", verbatim:

> The whole end-to-end suite cannot finish in a one-CPU session sandbox (3 h for 28 of 188 tests).

The comment says nothing else about the suite in a session VM: no stall
description, no per-test times, no CPU or memory figures. The same section
continues with the rule that replaces a local whole-suite run: affected specs
locally, CI's `dashboard` job green, the dark-mode design review, and "the
merge queue's two `dashboard-e2e` shards are the whole-suite run". Against it,
in the window the two queue shards took a median 15.3 min and 19.2 min (n=91
successful runs each) on hosted runners.

### G2. PR #1253 timing measurements

Source: `gh pr view 1253 -R 3xDevOps/cloudfield --json body`, section "The
cost, plainly" (PR merged 2026-11-28T17:13:08Z), verbatim table:

```
| | "Unit tests" step | whole job |
| pull request runs without `-race`, the 25 most recent successful on 2026-11-28 | median 341 s (296 to 369) | median 439 s |
| merge queue runs with `-race`, the 25 most recent successful on 2026-11-28 | median 740 s (440 to 795; a reviewer's sample: 392 to 795) | median 857 s |
| this pull request, same commit 3239ce5aa: draft run 46157621700 without `-race` | 358 s | |
| this pull request, same commit: ready run 46159989471 with `-race` | 351 s | |
```

Its prose, verbatim: "So the cost per run lies between nothing and about
400 s; the final head's own run, with the detector, took 569 s, about 230 s
over the pull request median." and "if every one of the 840 pull request CI
runs of the week 11-21 to 11-28 paid the full 400 s, that would be about 93
runner hours a week". Its explanation for the spread: "`go-cache` saves only on
`main`, where `make test` already runs with `-race`, so a pull request run with
the detector restores `main`'s race-built objects and its cached test results
for packages whose inputs did not change". These are the PR author's figures;
they were read, not re-measured. `02-ci-timings.md` section 4 compares them
with fresh medians (PR `-race` unit tests 555 s, queue 640 s).

## H. Median PR life (from section C)

All figures are medians over the 119 PRs, so the parts do not add to the
median total.

| Part | Median | What it contains |
|---|---|---|
| (a) first commit to ready | 211 min (3 h 31 min); PR creation to ready 167 min | Agent session work on a draft PR: model turns, local builds and tests, pushes, draft CI runs, review rounds |
| (b) ready to first enqueue | 0.2 min (12 s); 71 of 119 PRs enqueued within 1 min, 43 after 10 min or more; p90 90 min | `gh pr ready` then `gh pr merge`; the long tail is PRs held or waiting |
| (c) first enqueue to merge | 117 min; p90 655 min | Waiting for entries ahead (about 55 min before the PR's own run starts, section F), the run itself (about 32 min), re-enqueues |
| total first commit to merge | 387 min (6 h 27 min) | |

Mean share of each PR's total: (a) 53%, (b) 4%, (c) 44%. Share of summed
minutes: (a) 66%, (b) 5%, (c) 29%.

Other medians: 6 commits per PR; 4 distinct head SHAs with CI; 0 force-pushes
(31 in total, p90 1); last PR CI run 15.2 min wall (p90 26.4, max 99.8);
33 of 119 PRs left the queue at least once (49 removals: 35 `manual`, 9
`merge_conflict`, 5 `failed_checks`).

## Cannot show

GitHub's API cannot tell:

- How much of (a) is the model thinking and writing versus local `go build`,
  `go test`, `make lint`, Playwright or vitest runs, or waiting for hosted CI.
  No event marks the start or end of a local command. Whether more CPU in the
  session would shorten (a) is therefore not established by this data.
- When the first push happened (only authored and committed dates of commits,
  which survive rebases and stacking), or pushes that CI never saw.
- Whether a session was idle, asleep or waiting for a person during (a), (b)
  or (c); whether a PR sat ready because of a human decision.
- What a `manual` removal was: the reason string does not say who or what
  dequeued the entry. Why `failed_checks` is only 5 of 49 removals while 52
  queue runs failed is not established (the PR #1253 text says a failed entry
  can stay in line).
- Why per-job runner waits reach 20+ minutes (p90 about 7 min): whether it is
  repository-wide concurrency, shared runner capacity or a platform issue.
  Only the waits were measured, not their cause.
- How the one-CPU session VM compares with the 4 vCPU hosted runner for the
  same work: the only session-VM figure is the single quoted sentence in G1;
  its "28 of 188 tests" is not reproduced or broken down here.
- The tests per end-to-end shard, and test-level time inside a job: the job
  step timings in `02-ci-timings.md` stop at step level.
- Pushes superseded before CI started, and cancelled runs' cause (239 `pull_request`
  and 32 `merge_group` runs were cancelled; concurrency settings are assumed,
  not read here).
- Merge queue entries that were batched: the PR-to-run match in section F
  covers 92 of 119 PRs.
