## Shorter runs, replayed

Uses the trace replay of replay.py (ALLGREEN, R = 26). A passing run is cut to
the latest end among its remaining jobs; failed runs keep their length. When a
set of jobs is dropped, a failed run whose failed jobs all lie in that set
becomes a pass: for an intermittent failure that is time saved, for an own
change it is a failure the queue no longer catches.

`saved` is against the unchanged trace replay at the same build setting, per pull request that merged in both.

| change | build | median cut of a passing run | failures that become passes: intermittent | own change (now uncaught in the queue) | saved per merged PR: median | p90 | total | runner-min |
| --- | --- | --- | --- | --- | --- | --- | --- | --- |
| noise: every passing run moved by a random -0.5 to +0.5 min (20 draws; total saved min -921, max 62, sd 389) | 2 | - | - | - | - | - | - | - |
| both integration jobs 2 min shorter | 2 | 2.0 | 0 | 0 | 6 | 25 | 1731 | 48193 |
| both integration jobs 5 min shorter | 2 | 4.7 | 0 | 0 | 13 | 65 | 4087 | 47237 |
| both integration jobs 10 min shorter | 2 | 4.7 | 0 | 0 | 17 | 87 | 5451 | 46750 |
| drop the ready jobs from the queue run | 2 | 8.6 | 12 | 3 | 56 | 143 | 12566 | 45315 |
| drop windows-install from the queue run | 2 | 0.0 | 8 | 0 | 0 | 93 | 5924 | 47960 |
| drop the ready jobs and windows-install | 2 | 9.7 | 21 | 3 | 55 | 182 | 13974 | 43807 |
| noise: every passing run moved by a random -0.5 to +0.5 min (20 draws; total saved min -21, max 637, sd 196) | 3 | - | - | - | - | - | - | - |
| both integration jobs 2 min shorter | 3 | 2.0 | 0 | 0 | 2 | 6 | 560 | 63188 |
| both integration jobs 5 min shorter | 3 | 4.7 | 0 | 0 | 5 | 13 | 1025 | 62129 |
| both integration jobs 10 min shorter | 3 | 4.7 | 0 | 0 | 7 | 19 | 1468 | 61457 |
| drop the ready jobs from the queue run | 3 | 8.6 | 12 | 3 | 15 | 60 | 4601 | 58570 |
| drop windows-install from the queue run | 3 | 0.0 | 8 | 0 | 0 | 34 | 1631 | 62987 |
| drop the ready jobs and windows-install | 3 | 9.7 | 21 | 3 | 21 | 82 | 6083 | 56069 |
# The candidates on one baseline

Written by `scripts/same_baseline.py`. Baseline: rate replay (`replay.py`), failure rate 0.078 (runs with a source not fixed on main, 16 of 204), 2 entries built at once, ALLGREEN, requeue after 26 minutes, mean over 100 seeds. Saved: minutes per merged pull request against that baseline. The trace replay in `candidates.md` uses the window's own failures instead, which overloads the queue and magnifies every saving; these rows are the ones to compare with each other.

7 of the 16 runs with a source not fixed failed only in the integration or dashboard-e2e jobs (45928558280, 46051193542, 46163786859, 46184101482, 46222967937, 46244807477, 46268798781), so dropping those jobs from the queue run also lowers the rate to 0.044: the savings of the first three rows overlap and do not add.

| change | saved median | saved mean | saved total |
| --- | --- | --- | --- |
| intermittent failures still open fixed (rate to 0) | 1 | 23 | 4062 |
| integration and dashboard-e2e out of the queue run, rate unchanged | 14 | 17 | 2936 |
| the same, rate 0.044 | 16 | 26 | 4582 |
| both integration jobs 5 minutes shorter | 5 | 8 | 1390 |
| 3 built at once, runners unlimited | 15 | 21 | 3725 |
| 3 built at once, runner pool 2 runs' worth | -11 | -15 | -2600 |
| 3 built at once, runner pool 2.5 runs' worth | 5 | 10 | 1804 |
| 3 built at once, runner pool 3 runs' worth | 15 | 21 | 3725 |
