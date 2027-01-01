# Return one stopped session on a fresh joined machine

Use a disposable lab with a single synthetic member, workspace and session.
This checks recovery of work across machines. It does not test conversation
recovery or a running VM migration. Only a Go test can change the choice
in this drill. Do not use it on a shared or production controller.

## Prepare three Linux instances on two physical hosts

- Verify from the hypervisor inventory that workers A and B run on distinct
  physical hosts. Put the main server in its own VM on B's physical host,
  with its own data disk. Never share a machine identity, VM directory,
  home, checkout or disk between the three instances.
- Follow [machine requirements](../docs/machines.md#before-you-start).
  Check XFS reflinks, clock sync and available disk and memory on each.
  For a nested VM, enable nesting on its physical host and pass through
  the CPU virtualization features. On each instance check
  `grep -Eq '(^| )(vmx|svm)( |$)' /proc/cpuinfo`, then test KVM access
  and the required KVM_CAP_USER_MEMORY2 extension.

  ```sh
  sudo python3 - <<'PYTHON'
  import fcntl, os
  fd = os.open("/dev/kvm", os.O_RDWR)
  assert fcntl.ioctl(fd, 0xae00) == 12
  assert fcntl.ioctl(fd, 0xae03, 231) > 0
  PYTHON
  ```

- Run the same `cloudfield-server` binary on all three. Compare
  `sha256sum "$(command -v cloudfield-server)"` after each join and before
  resume. Stop on a mismatch. Keep each worker's initial data directory
  empty and join B only after A is removed.
- Use the default controller directory and a regular database file. Use
  the standard environment and leave CPU and memory limits enabled. Set
  these options explicitly on the controller.

  ```sh
  sudo cloudfield-server config set session-runtime vm
  sudo cloudfield-server config set durable-commits true
  sudo cloudfield-server config set carry-git-work true
  ```

Build the test binary from the same revision on a trusted Linux builder
outside the lab data directory.

```sh
go test -p 2 -c -o joined-return.test ./internal/server
```

Place the binary in a root-controlled directory on the controller.
Keep the controller service stopped. For each start, run the foreground
server from [the fake agent guide](../docs/harnesses.md#the-fake-agent).
For each stop, press Ctrl+C there and wait for clean exit. Leave automatic
restarts disabled. Never delete database sidecars or start a second writer.
Use no agent logins.

## Make the work on A

Follow [Add a machine](../docs/machines.md#add-a-machine) for A. Check
`cloudfield machine list` for on, connected, no refusal and zero sessions.
Use full IDs for A, B and SESSION below. On the linked client, in an empty
directory, create a seed with an interactive shell and a read-only probe.

```sh
git init -b main
printf '%s\n' 'exec bash --noprofile --norc -i' > agent.sh
printf '%s\n' '.outside-git' > .gitignore
cat > probe.sh <<'PROBE'
set -euo pipefail
git merge-base --is-ancestor "$1" HEAD
git check-ignore -q .outside-git
git rev-parse --verify refs/stash
git cat-file commit "$1" | sha256sum
git cat-file blob "$1:tracked" | sha256sum
git cat-file blob refs/stash:tracked | sha256sum
sha256sum tracked loose .outside-git /var/lib/state/return-lab
PROBE
git add .gitignore agent.sh probe.sh
git commit -m seed
cloudfield workspace import "$PWD" --name return-lab
cloudfield session "return lab" --workspace return-lab --agent fake --mode standard --machine A
```

Confirm SESSION on A and one VM there. In `cloudfield attach SESSION`,
run this once in the checkout. Stop on any failure.

```sh
head -c 1024 /dev/urandom > tracked
git add tracked
git commit -m 'only on A'
git rev-parse HEAD
head -c 1024 /dev/urandom > tracked
git stash push -m 'only on A'
head -c 1024 /dev/urandom > tracked
head -c 1024 /dev/urandom > loose
head -c 1024 /dev/urandom > .outside-git
head -c 1024 /dev/urandom > /var/lib/state/return-lab
git status --short
bash probe.sh "$(git rev-parse HEAD)"
```

Record A's commit as COMMIT. Keep the probe output separately on the
client. Require a modified tracked file and an untracked loose file.
The ignored checkout file and the marker on the VM state disk cannot
come from the branch alone. Never copy any fixture bytes to B.

## Verify the release and change the choice

1. From the client run `cloudfield close SESSION --outcome completed`.
   Wait for completion and zero sessions in `cloudfield machine list`
   and `sudo cloudfield-server host status` on A. Stop the controller.
2. On the controller opt in for just this session. Capture the successful
   test output including both receipts, wake, generation and operation
   digest. Use that digest as DIGEST in both later checks.

   ```sh
   printf '%s\n' SESSION | sudo tee /run/cloudfield-joined-return-lab >/dev/null
   sudo ./joined-return.test -test.v -test.run '^TestJoinedReturnLab$' -- saved SESSION A
   ```

3. Restart the foreground server. Wait for A to reconnect with no sessions,
   run `cloudfield machine remove A` and confirm normal removal. Stop on
   any warning about work loss or an unconfirmed stop. Never force removal,
   attest power-off or discard sessions. Preserve A's status and leave A
   removed with no VM.
4. Join unused B normally. Require on, connected, zero sessions and no
   refusal. Check the workspace and member allow B. Keep the lab idle and
   settings unchanged. Stop the controller. Run once on the controller.

   ```sh
   sudo ./joined-return.test -test.v -test.run '^TestJoinedReturnLab$' -- choose SESSION A B DIGEST
   ```

   Require identical receipts and the same operation. This only changes
   the chosen machine of the unplaced run. The ordinary resume checks the
   live link, binary digest, memory, disk and admission policy.

## Prove the return

Restart the foreground server and wait for B to be ready again. On the
client run `cloudfield resume SESSION`. Never use **Start again**, a
local transfer or a new launch. Wait for the shell. A Standard session
without a recorded conversation can open directly in the shell.

On the controller, while the session runs, verify the original operation,
one placement and a confirmed create and boot on B at generation 2.

```sh
sudo ./joined-return.test -test.v -test.run '^TestJoinedReturnLab$' -- check SESSION A B DIGEST
```

Check the session ID, one VM on B, zero on A and no local fallback.
In `cloudfield attach SESSION` run `bash probe.sh COMMIT` **before writing**.
Require success and exactly the same lines as A. Then record
`git status --short`. Closing can commit previously dirty or untracked
bytes. Report their actual status separately. Finally verify new work
with `printf 'resumed\n' > after-return && cat after-return`.

Keep only the synthetic IDs, build hashes, timestamps, placement and VM
counts, receipt and probe output, Git status and write result. On failure
preserve the lab and record the failed check. Never patch records or
reseed work. Remove the opt-in with
`sudo rm /run/cloudfield-joined-return-lab` after the drill.
