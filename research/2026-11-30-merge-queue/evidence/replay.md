## Replay

Written by `scripts/replay.py`. Model:

- Entries are the real queue stints, arriving at their real AddedToMergeQueue
  times, in arrival order. One entry per group, as in runs.csv.
- An entry's builds use, in order, the real outcomes of its own runs in that
  stint: success, or failure with its class from evidence/failures-*.md.
  Cancelled runs and failures caused only by an entry ahead are dropped (the
  replay makes its own). A run's length is created_at to its last job's end.
  When the real outcomes run out, a build passes with the entry's last real
  passing length, else the window median.
- ALLGREEN: a failed build removes its entry; every entry behind it is
  rebuilt. An entry merges when it and every entry ahead have passed.
  HEADGREEN (validation only): a failed entry stays and merges when an entry
  behind it passes; at the head with nothing behind built, it leaves.
- Stints that ended in a manual or failed_checks removal leave at their real
  removal time unless a failed build removes them earlier; their builds never
  merge. merge_conflict stints are left out: they never got a run.
- An entry that a failure removed but that merged in reality is queued again,
  at the back, R minutes later (R is a parameter).
- Run lengths do not depend on how many runs are in flight (no runner limit).
- A discarded run stops when its group is discarded.

- Entries replayed: 228 stints (175 that merged or were still queued at the end); merge_conflict stints left out. Real intermittent failures in the outcomes of stints that merged: 46.
- Intermittent rate per run: runs whose failed jobs are all intermittent, infrastructure or not established, of the 204 runs that passed or failed with a class other than `entry ahead`: 60/204 = 0.294. By day: 11-27 19/58 (0.33), 11-28 26/69 (0.38), 11-29 15/73 (0.21), 11-30 0/4 (0.00). Cancelled runs with a failed job count by their class (failure tables, `failures-cancelled-runs.md` included).
- Passing run length median 31.8 min; failed run length (to its last job) median 31.0 min, n=76.
- Job-minutes of a passing run (sum of its jobs' run times) median 185; runner-minutes below = run-minutes x 185 / 31.8.

### Validation: the model at today's setting against what happened

Merged pull requests, first queued to merged, minutes. HEADGREEN was the rule for all but the last 4.3 h, so the HEADGREEN replay is the one to compare. R = 26.

| source | merged | median | p90 | total | intermittent failures replayed |
| --- | --- | --- | --- | --- | --- |
| real | 173 | 122 | 516 | 36586 | - |
| replay, build 2, headgreen | 162 | 134 | 558 | 35723 | 55 |
| replay, build 2, allgreen | 175 | 226 | 657 | 56334 | 53 |

On the 162 pull requests that merged in both replays, ALLGREEN adds 13151 minutes in total (81 per merged pull request; median of the per-PR difference 46).

### Trace replay: real outcomes, ALLGREEN

`R`: minutes before an entry removed by an intermittent failure (one that merged in reality) is queued again. `saved`: against build 2 with the same R, per pull request that merged in both. `mean in flight`: time-weighted mean of runs in flight.

| R | build | merged | queued to merged: median | p90 | total | saved: median | p90 | total | wait for a first run: median | p90 | runs started | runs discarded | discarded run-min | runner-min (all runs) | peak runs in flight | peak jobs (x19) | mean in flight |
| --- | --- | --- | --- | --- | --- | --- | --- | --- | --- | --- | --- | --- | --- | --- | --- | --- | --- |
| 0 | 2 | 175 | 214 | 651 | 54615 | 0 | 0 | 0 | 140 | 231 | 287 | 52 | 820 | 49063 | 2 | 38 | 1.86 |
| 0 | 3 | 175 | 133 | 601 | 41565 | 57 | 154 | 13051 | 59 | 190 | 394 | 130 | 2372 | 63527 | 3 | 57 | 2.43 |
| 0 | 4 | 175 | 112 | 554 | 37306 | 85 | 199 | 17310 | 21 | 155 | 463 | 184 | 3780 | 74370 | 4 | 76 | 2.84 |
| 0 | 5 | 175 | 98 | 527 | 35353 | 103 | 227 | 19262 | 0 | 120 | 513 | 222 | 4498 | 80601 | 5 | 95 | 3.08 |
| 26 | 2 | 175 | 226 | 657 | 56334 | 0 | 0 | 0 | 145 | 229 | 288 | 51 | 746 | 48970 | 2 | 38 | 1.86 |
| 26 | 3 | 175 | 148 | 618 | 43036 | 67 | 166 | 13298 | 52 | 187 | 396 | 132 | 2444 | 64033 | 3 | 57 | 2.44 |
| 26 | 4 | 175 | 124 | 564 | 38585 | 84 | 212 | 17749 | 19 | 150 | 472 | 191 | 3813 | 74860 | 4 | 76 | 2.86 |
| 26 | 5 | 175 | 101 | 554 | 36299 | 104 | 255 | 20035 | 0 | 120 | 512 | 220 | 4428 | 80496 | 5 | 95 | 3.07 |
| 60 | 2 | 175 | 231 | 671 | 57861 | 0 | 0 | 0 | 141 | 242 | 288 | 51 | 734 | 49080 | 2 | 38 | 1.87 |
| 60 | 3 | 175 | 143 | 621 | 43925 | 70 | 172 | 13935 | 47 | 203 | 401 | 134 | 2349 | 64005 | 3 | 57 | 2.44 |
| 60 | 4 | 175 | 137 | 596 | 40036 | 91 | 199 | 17825 | 16 | 155 | 469 | 185 | 3639 | 74386 | 4 | 76 | 2.84 |
| 60 | 5 | 175 | 128 | 576 | 38062 | 100 | 231 | 19798 | 0 | 126 | 521 | 226 | 4552 | 81698 | 5 | 95 | 3.12 |

### Trace replay with the runner pool held at today's size

As above (R = 26), but runs share a fixed pool: with k runs in flight, each progresses at min(1, 2 / k) of its real speed. That is the bound where the queue gets no runner beyond what two runs already had (see the runner section: jobs pile up at 20 running). The table above is the other bound.

| build | queued to merged: median | p90 | total | saved vs build 2: median | p90 | total | wait for a first run: median | runs discarded | runner-min |
| --- | --- | --- | --- | --- | --- | --- | --- | --- | --- |
| 2 | 226 | 657 | 56334 | 0 | 0 | 0 | 145 | 51 | 48970 |
| 3 | 359 | 783 | 77668 | -82 | -20 | -21333 | 223 | 90 | 53678 |
| 4 | 513 | 1006 | 100367 | -247 | -45 | -44032 | 314 | 129 | 56156 |
| 5 | 711 | 1315 | 129727 | -436 | -85 | -73393 | 425 | 134 | 59623 |

### Rate replay: intermittent failures drawn at random

Own-change failures stay where they were; every other build fails with probability f, independently, at the entry's passing length, including rebuilds. 100 seeds; each cell is the mean over seeds. R = 26. `cost per failure`: (total minutes at f minus total at f = 0) / intermittent failures replayed, same build setting.

| f | build | queued to merged: median | p90 | total | saved vs build 2: median | p90 | total | intermittent failures | cost per failure | runs started | runs discarded | runner-min |
| --- | --- | --- | --- | --- | --- | --- | --- | --- | --- | --- | --- | --- |
| 0.000 | 2 | 113 | 508 | 35729 | 0 | 0 | 0 | 0 | - | 255 | 71 | 44446 |
| 0.000 | 3 | 95 | 484 | 32928 | 9 | 40 | 2801 | 0 | - | 299 | 95 | 55047 |
| 0.000 | 4 | 88 | 484 | 31951 | 21 | 55 | 3778 | 0 | - | 342 | 127 | 63110 |
| 0.000 | 5 | 88 | 476 | 31532 | 21 | 60 | 4197 | 0 | - | 369 | 142 | 69330 |
| 0.078 | 2 | 134 | 562 | 39791 | 0 | 0 | 0 | 16 | 249 | 271 | 71 | 46326 |
| 0.078 | 3 | 113 | 524 | 36066 | 15 | 77 | 3725 | 19 | 169 | 334 | 114 | 58407 |
| 0.078 | 4 | 105 | 522 | 34928 | 23 | 88 | 4863 | 20 | 148 | 386 | 149 | 67606 |
| 0.078 | 5 | 102 | 513 | 34492 | 25 | 95 | 5299 | 22 | 133 | 430 | 178 | 75262 |
| 0.147 | 2 | 166 | 631 | 46022 | 0 | 0 | 0 | 32 | 318 | 283 | 68 | 48329 |
| 0.147 | 3 | 130 | 580 | 40084 | 24 | 146 | 5938 | 38 | 189 | 370 | 131 | 61919 |
| 0.147 | 4 | 119 | 557 | 38130 | 35 | 159 | 7891 | 40 | 155 | 433 | 176 | 72259 |
| 0.147 | 5 | 116 | 553 | 37648 | 37 | 164 | 8374 | 43 | 142 | 489 | 214 | 81269 |
| 0.294 | 2 | 449 | 1101 | 101647 | 0 | 0 | 0 | 81 | 816 | 336 | 68 | 57903 |
| 0.294 | 3 | 225 | 765 | 59288 | 201 | 721 | 42359 | 87 | 302 | 451 | 159 | 72106 |
| 0.294 | 4 | 188 | 703 | 51839 | 244 | 762 | 49807 | 95 | 209 | 570 | 253 | 86941 |
| 0.294 | 5 | 177 | 700 | 50159 | 256 | 775 | 51488 | 103 | 182 | 681 | 341 | 100425 |
