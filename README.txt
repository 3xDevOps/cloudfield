Real-app proof of PR #2142 (fix/connector-close-own-boot-failure, 5217c51a8)
==========================================================================

Machine: the pin proof's Azure VM run-s3xkvysmh0-pin (Standard_D8ds_v7,
Ubuntu 24.04, kernel 7.0.0-1020-azure, /dev/kvm). Address and host name are
scrubbed to <vm-ip>/<vm>. Every id (run-*, mem-*, ws-*) belongs to a
throwaway instance made for one run and deleted with it; alice,
alice@example.invalid and workspace proof are test data.

Trees (git archive from /workspace, go build on the VM):
  main  origin/main 9affda88e96a8b05e3f9b71e13e11bb98033096d (has #2067, #2052)
  fix   5217c51a822a947417cc6bbf66c9b9ee8ccd95d8
Files: main-transcript.txt, main-server.log, fix-transcript.txt,
fix-server.log. Script /tmp/proof2142/scripts/proof2142.sh (from
/tmp/proof2067/scripts/proof2067.sh; scenario steps in scen2142.sh),
ship.sh, fetch.sh, run2142.sh; probe client /tmp/proof2142/proofclient.go
(copy of /tmp/proof2067/proofclient/main.go). Each command line starts with
"$", followed by "[exit N after S s]"; "[started <UTC>]" gives its start.

Each tree: one server, two Enhanced sessions; each turn wrote the
uncommitted /workspace/proof-work-<X>.txt and the session fell asleep,
saved to disk. Then cloud-hypervisor was wrapped (stand-in 1) and:
  E (as asked) state.json overwritten with the 11 bytes {"corrupt":
  F (added)    snapshot/ moved aside: the saved state is gone
Each: run.close_check; aether_stop_session abandoned acknowledge false;
close_check + run.get; acknowledge true; close_check + run.get; then
cloudfield close <id> --outcome abandoned --force, sessions, close_check,
run.get, the branch.

Results
 E, both trees the same (the corrupt save is the session's boot_error
   before any capture boot, so the connector never reaches the capture boot):
   - ack false: run.close's refusal passed on: "scheduler: session <id>:
     the saved memory of this session cannot be loaded ...; close it
     acknowledging this to end it without its saved memory". Not closed
     (run.get status needs-attention).
   - ack true: #2052's refusal, no run.close: "closing session <id> over
     its boot error gives up what that error says is lost, ... so nothing
     was closed ...".
   - close --force: discarded the save, booted to capture, the wrapper
     refused: exit 1, "cloudfield: rpc error -32603: scheduler: capture
     evidence: scheduler: boot the stopped VM to commit its work: vm
     runtime: VM <id> stopped while booting / monitor.log: / proof
     stand-in: cloud-hypervisor refuses this boot". The session is then
     Closed/abandoned and holds boot_error "work in the VM was not
     captured: ...". The script did not run a second --force here (its
     check saw status Closed).
 F (the PR's path: run.close's own capture boot fails):
   main, ack false: the raw error, run.close then nothing else:
     scheduler: capture evidence: scheduler: boot the stopped VM to commit its work: vm runtime: VM run-979mw6pgct stopped while booting
     monitor.log:
     proof stand-in: cloud-hypervisor refuses this boot
   fix, ack false: run.close failed as on main, then run.close_check and
     run.get, and the answer (is_error=true, 769 ms):
     session run-h4whbkgjv2 was closed as abandoned, but booting its stopped VM to commit its work failed. Show the user the boot error in full; ... or with cloudfield close run-h4whbkgjv2 --outcome abandoned --force. The boot error: work in the VM was not captured: ...
     run.get right after: "status":"abandoned".
   both, ack true (the session now holds the boot error): #2052's
     refusal from closeWarned, no run.close sent, the same text on both
     trees. So the new answer appears only on the call whose run.close
     ran the failed boot; ack true never gets it here.
   both, close --force: exit 0, "session <id> abandoned" / "work in the VM
     was not captured: scheduler: boot the stopped VM to commit its work:
     vm runtime: VM <id> stopped while booting"; no boot, nothing
     committed: the branch is still the seed commit; close_check still
     lists the cleanup_pending boot_error.

Stand-ins
 1. Capture boot failure: /usr/local/bin/cloud-hypervisor moved to
    cloud-hypervisor.proof-real and replaced by a sh wrapper: a start with
    --restore execs the real binary; any other start prints "proof
    stand-in: cloud-hypervisor refuses this boot" to stderr and exits 1.
    Installed after both sessions slept, so only wakes and capture boots
    saw it; restored at the end and by the teardown trap (checked: ELF).
 2. Save that cannot load (E): 11-byte state.json, as in #2067's proof.
 3. Save gone (F): snapshot/ renamed snapshot.proof-gone; the close's wake
    fails with "open .../snapshot/config.json: no such file or directory"
    and the close boots the disk to capture (failure-handling.md: "its
    saved state was gone when a close or kill woke it").
 4. Connector: proofclient registers the real ops (ops.RegisterConnector,
    all scopes) on an in-memory MCP server and calls each RPC over SSH as
    alice; not the edge's HTTP connector, OAuth, consent or sshd scope
    checks (as #2067's stand-in 4).
 5. acp-mock and a stub codex (never run); no agent CLI, no login. serve by
    hand (--run-sleep-after 1m --vm-unload-after 0), 128G loop XFS,
    loopback link.

Not shown: the dashboard (Close session…); the answer for acknowledge true
(it cannot arise once the boot error is stored, see F); a second --force in E.

Teardown: server stopped by pid, each recorded aether-vm-<run>.service
stopped by name, umount, losetup -d. Afterwards: no aether-vm-* unit, mount,
loop device or aether/cloud-hypervisor/virtiofsd process; real
cloud-hypervisor in place.
