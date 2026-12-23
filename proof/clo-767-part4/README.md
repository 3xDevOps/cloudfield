Remove this folder before #3332 is merged.

- `saves-fixes-removed.py <n>` and `start-elsewhere-fixes-removed.py <n>`:
  run in a checkout of the head they were written for (ade09f9c72 and
  31ac79c632), each takes out one fix, and one test must then fail. In the
  second, 3 and 5 did not compile at first and were run again.
- `measure_blocks_test.go.txt`: a test for `internal/hostlink/linkwire` that
  times SendBlocks over the disk image `MEASURE_IMAGE` names.
- `results.txt`: what they printed on the build machine.
