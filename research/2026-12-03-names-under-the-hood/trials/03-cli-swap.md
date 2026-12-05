# Trial 3: the CLI binary swap

Design stub of the trial that rows CLI-2 and CLI-3 wait for (plan, "Real
file `aether` on Linux and macOS, ..."; backlog `CLI-2`, `CLI-3`). The swap
makes `cloudfield` the real CLI file and `aether` a link to it. Merge-gate
rounds 2 and 3 of the plan's pull request (#1526) found the same place
wrong, so the design changes, not the wording: the plan's present swap section is the record of what failed, not
the design. Nothing here has run. Commands are not designed yet; the first
pull request of the trial writes them.

## Why

A person whose `aether` and `cloudfield` both stop working cannot update
their way out: `update` is a command of the broken binary. CLI-2 and CLI-3
ship only when this trial is green. The rest of B-core does not wait for it.

## Where the swap would live

From the code on `main`:

- `cmd/aether/main.go:24` calls `linkSecondName` (`cmd/aether/secondname.go`)
  on every start: today it only adds the `cloudfield` link.
- `cmd/aether/update.go:161` (`LinkAll` after an update) and `:407` (`Link`
  when there is nothing to install).
- `internal/selfupdate/links.go`: `Link`, `Symlink`, `linksTo`,
  `ErrNameTaken`, the `newNames` pairs.
- `internal/selfupdate/update.go` and `selfupdate.go`: the updater's own
  replace of the real file.
- `internal/selfupdate/lock_unix.go`, `lock_windows.go`: `lockFile`, used
  today only for the update-check state (`check.go:357-366`); the CLI update
  path takes no lock.
- `scripts/install.sh`: the install loop (`mv -f` at `:711`, the link loop
  after it) and its tests, `scripts/install-test.sh` (`make test-scripts`).

## What it settles

1. **One actor, under a lock.** One actor does the swap, holds a lock for
   it, and re-reads the layout after taking the lock. The lean: only the
   installer and the updater ever swap; a first start of the binary never
   rewrites its own files (it may still add the missing link, as today).
   The trial settles which lock the installer (a shell script) and the
   updater (Go) can share.
2. **Every step is safe to stop and rerun.** Each step is a rename that
   leaves both names working or changes neither. The layout is classified
   from what is on disk, never from a record, so a run over a finished or
   half-finished layout resumes from the step it reached or does nothing.
3. **The cases below are tests**, on Linux, macOS and Windows as far as the
   trial can run them.

## Requirements from merge-gate round 3

Each was checked against the round's report and, for (a) and (c), by a
scratch Go program on Linux (Go `os.Link` and `os.Rename`, kernel 6.18):

- **(a) Two overlapping first starts.** A finishes the swap. B had
  classified the old layout, hard-links the now-symlink `aether` (Go
  `os.Link` does not follow symlinks; the temp file is a symlink) and
  renames it over `cloudfield`. The result is `cloudfield -> cloudfield`;
  both names fail with ELOOP.
- **(b) The installer over its own finished layout.** Step 2's condition
  admits `cloudfield` absent, the link `Link` makes, or a hard link to
  `aether`'s file. The finished layout (`cloudfield` a regular file,
  `aether -> cloudfield`) is none of these, so the installer has no rule
  for a second install over its own result.
- **(c) A retry from the same-inode state.** With `aether` and
  `cloudfield` two names of one file, step 1 hard-links a temp to that
  file and step 2's rename over `cloudfield` succeeds without removing the
  temp (rename of two names of one inode does nothing). `.cloudfield.swap-*`
  is left behind and pins the old binary. The retry should resume at the
  symlink step.

## Cases

| Case | Start | Run | Green when |
| --- | --- | --- | --- |
| T1 | old layout (`aether` real, `cloudfield -> aether` or absent) | installer, then updater | finished layout; both names run |
| T2 | old layout | two overlapping swaps (installer and updater, updater and updater) | finished layout; no symlink loop; both names run |
| T3 | finished layout | installer for a newer version | `cloudfield` holds the new bytes; `aether -> cloudfield`; nothing else changed |
| T4 | finished layout | updater, and `update --version` to an older release | same as T3 for that version |
| T5 | old layout | each run killed after each step, then rerun | finished layout; no `.cloudfield.swap-*` or `.aether.swap-*` left |
| T6 | same-inode state (a swap cut after the second rename) | installer, updater | resumes at the symlink step; no temp left |
| T7 | two regular files with different inodes; a foreign `cloudfield` | installer, updater | neither file changed; the notice the plan gives |
| T8 | finished layout | `v0.10.0` `install.sh`, `v0.10.0` `update` | both names run afterwards, or the next new run restores the layout |
| T9 | Windows install | installer, updater | no swap; layout as the Windows row says |
| T10 | a first start in each layout above | start only | no file of the binary rewritten (if the lean holds) |
| T11 | old layout plus `cfd -> aether` (row CFD-1) | T1, T2 and T5's kills | `cfd` never rewritten or repointed; after every step `cfd`, `cloudfield` and `aether` run the same bytes |

macOS: no workflow runs on macOS (`.github/workflows/`); whether `os.Link`
follows a symlink there, and what BSD `ln -f` does on two names of one file,
are not known. The trial records the platform and version of each run and
marks what it could not run.

## Green

Every case above passes on Linux; every case the trial could run on macOS
and Windows passes, and those it could not run are listed. A rerun of any
case changes nothing. Then CLI-2 and CLI-3 are rewritten from the trial's
result, reviewed, and built.
