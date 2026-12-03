# Queue capacity

Written by `scripts/capacity.py` from `data/`.

## Runs in flight

A run is in flight from `created_at` to the moment it stopped doing queue work: its first cancelled job for a cancelled run, else its last job. A discarded group's run keeps its runners until the next queue run cancels it, so more than two can be in flight although the queue builds two entries at once.

- before (69.8 h): 0 in flight 6%, 1 in flight 11%, 2 in flight 81%, 3 in flight 2%, 4 in flight 1%, 5 in flight 0%, 6 in flight 0%
- after (4.3 h): 0 in flight 37%, 1 in flight 35%, 2 in flight 27%, 3 in flight 1%

## Pull requests merged per batch

Merges whose `MergedEvent` times are within 10 seconds of each other count as one batch.

- before: 162 merged in 121 batches over 69.8 h (2.32 per hour); batch sizes: 1: 92, 2: 18, 3: 10, 4: 1
- after: 10 merged in 9 batches over 4.3 h (2.33 per hour); batch sizes: 1: 8, 2: 1

## Entries queued and merged per day

| day (UTC) | queued (all additions) | first-time queueings | merged | removed without merging |
| --- | --- | --- | --- | --- |
| 11-27 | 77 | 57 | 48 | 23 |
| 11-28 | 74 | 47 | 54 | 25 |
| 11-29 | 78 | 63 | 67 | 16 |
| 11-30 | 7 | 5 | 4 | 1 |

## Wait for the first run by queue depth

Minutes from an entry being queued to its first run, by how many entries were already in the queue when it was added.

| entries ahead when queued | stints with a run | median wait for the first run | max |
| --- | --- | --- | --- |
| 0 to 1 | 31 | 0.3 | 0.3 |
| 2 to 3 | 36 | 17.3 | 50.5 |
| 4 to 5 | 34 | 45.1 | 83.8 |
| 6 to 7 | 34 | 76.8 | 211.3 |
| 8 to 9 | 27 | 108.2 | 237.3 |
| 10 to 11 | 11 | 136.4 | 249.2 |
| 12 or more | 27 | 239.7 | 383.2 |
