Real-app proof of PR #2067 (issue #1987) and PR #2052 (issue #2049)
=====================================================================

Machine: the lead's Azure KVM test VM (Ubuntu 24.04, 8 vCPU, 31 GB, /dev/kvm,
kernel 7.0.0-1020-azure). Address and host name are scrubbed to <vm-ip>/<vm>.
Every id in these files (run-*, mem-*, ws-*) belongs to a throwaway private
instance made for one run and deleted with it. Member alice, workspace proof,
email alice@example.invalid are test data.

Trees (each shipped with git archive, built with go build on the VM):
  main      origin/main 0bbd0e4301d78a0ff00104310accc1aa392e8f38
            (newer than #2067's merge base 57f0c8d48)
  fix       #2067 head 1a2e8a06b3bfb3c3ef945b5415f87a9882da1131
  fix-conn  #2067 head merged locally with #2052 head 3ce4fd995bc7df195df454e3988a16ce8bb092ce
            (clean merge in scratch worktree /tmp/proof2067/wt, commit
            4e346f2245d3d20d0ea6870567a9e90198b9bb32, never pushed)

Files
  main-transcript.txt / main-server.log          main, scenarios A B C
  fix-transcript.txt / fix-server.log            fix, scenarios A B
  fix-conn-transcript.txt / fix-conn-server.log  fix-conn, scenario C
  main-d-transcript.txt / main-d-server.log      main, scenario D
  fix-conn-d-transcript.txt / fix-conn-d-server.log  fix-conn, scenario D
Script: /tmp/proof2067/scripts/proof2067.sh (made from
/tmp/lead/vmprep/proof2010.sh and proof1921.sh), probe client:
/tmp/proof2067/proofclient/main.go; ship.sh, fetch.sh, prep.sh beside them.
Every command line in a transcript starts with "$"; "[exit N after S s]"
follows it; "[started <UTC>]" gives its start time.

Scenarios
  A  session asleep on disk, its wake hangs; cloudfield close --outcome abandoned
  B  session asleep on disk, its saved state cannot load; plain close, kill,
     run.close_check, then close --force
  C  B's fault; aether_stop_session without and with acknowledge, then
     close --force and a relabel to merged
  D  (added; the #2049 case) B's fault plus a capture boot that never
     answers; once the session holds the capture boot error,
     aether_stop_session without/with acknowledge, a relabel, close --force
Each scenario has its own Enhanced (ACP) session whose turn wrote the
uncommitted file /workspace/proof-work-<X>.txt and then fell asleep, saved
to disk (`asleep ... it is saved to disk with every process`).

Stand-ins
 1. Hanging wake (A): /usr/local/bin/cloud-hypervisor was moved to
    cloud-hypervisor.proof-real and replaced by a 3-line sh wrapper: a start
    whose arguments contain --restore runs `sleep infinity` (a monitor that
    never makes its API socket, so the restore waits restoreTimeout, 60 s,
    internal/runtime/vm/save.go); any other start execs the real binary. The
    real binary was put back after A (and by the teardown trap).
 2. Save that cannot load (B, C, D): the VM's snapshot/state.json (Cloud
    Hypervisor's saved VM state, which it parses at --restore) was
    overwritten with the 11 bytes {"corrupt": . Cloud Hypervisor then exits:
    "Error deserialising VM state snapshot ... EOF while parsing a value at
    line 1 column 11". The memory file memory-ranges was left intact: Cloud
    Hypervisor maps it copy-on-write and reads none of it at restore (comment
    on engine.restore, save.go), so corrupting its bytes would not fail the
    load deterministically.
 3. Capture boot that never answers (D only): proof1921.sh's hang_helper -
    the image store's helper.raw replaced by an ext4 disk built as
    vmimage.buildHelper builds it, with /tmp/lead/vmprep/sleeper as /init.
 4. Connector (C, D): NOT the server's connector HTTP endpoint. That handler
    (connector.New) is mounted only as the edge agent's HTTP handler
    (internal/server/server.go newEdgeAgent), so a private instance without
    an edge, GitHub sign-in and OAuth consent has none. Instead proofclient
    registers the real ops (ops.RegisterConnector, every scope granted) on an
    MCP server with an in-memory transport; each call goes through the real
    tools.Prepare (member = alice's id) and then over SSH to the real server
    as alice (cli.Dial + Control), as internal/connector's call does with its
    in-process session. Not exercised: OAuth, the consent page, the
    connector grant and sshd's per-scope checks (connector_scope.go), the
    write rate limit. The "[call ...]" lines are proofclient's log of each
    RPC the tool made.
 5. From the earlier proofs: acp-mock (internal/acphost/acpmock/agent) and a
    stub codex in alice's home; --agent-definitions overrides codex, so
    coldStartRefusal answers "codex cannot restore its conversation in a new
    process" and a failed restore keeps the save instead of starting from
    disk. No agent CLI ran. alice links over loopback 127.0.0.1:22222;
    serve runs by hand with --run-sleep-after 1m --vm-unload-after 0; the
    data dir is a loop-mounted 128G sparse XFS (reflink).
 6. run.get and aether_get_session were read with proofclient get/session:
    `cloudfield sessions <id>` prints no waking line on either tree
    (cmd/aether/runs.go has none).

Results
 A main: the close had not answered at +20 s or +40 s; at +60 s:
   cloudfield: rpc error -32603: scheduler: capture evidence: ... guest: the VM is not running; Cloudfield is about to boot the VM to commit its work, and gives up by 2026-12-05T05:58:58Z
   server: "wake a sleeping session to end it; ending it asleep"; snapshot/
   gone; session abandoned. run.get at +25 s: "waking":true, no waking_since.
 A fix: answered at +20 s (exit 1):
   scheduler: session run-8wfcqkdw0f is asleep: Cloudfield has been waking the VM since 2026-12-05T06:02:10Z to end it, and gives up by 2026-12-05T06:05:37Z
   run.get: "waking":true,"waking_since":"2026-12-05T06:02:10.544998876Z";
   aether_get_session: "Cloudfield has been waking it since 2026-12-05T06:02:10.544998876Z."
   After the 60 s restore timeout the boot error was recorded (shown by the
   next close's warning: "the saved memory of this session cannot be loaded
   and will be discarded; ... The load failed: vm runtime: restore VM ...:
   context deadline exceeded ..."), snapshot/ kept. That close (06:03:40,
   right at the end of the 30 s backoff) started a second wake, which
   cleared the boot error (close_check then empty) and also hung on the
   wrapper; a close at 06:04:35 got, after 6 s, "scheduler: session
   run-8wfcqkdw0f: the saved memory of this session cannot be loaded ...;
   close it acknowledging this to end it without its saved memory". The
   session was not closed in A; it stayed asleep with its save until the
   teardown stopped its unit. A did not show a later successful wake.
 B main: close_check had no warning; the plain close answered in 2 s
   "session run-30cvhdzecg abandoned"; snapshot/ gone (save discarded
   unasked); kill then: "session run-30cvhdzecg abandoned". Branch commit
   aa2da55 "wip: ..." adds proof-work-B.txt.
 B fix: plain close (0 s) and kill (0 s) both refused:
   scheduler: session run-xr5fvw7psr: the saved memory of this session cannot be loaded and will be discarded; work not committed in it is lost. The load failed: vm runtime: VM run-xr5fvw7psr stopped while restoring; close it acknowledging this to end it without its saved memory
   snapshot/ kept; run.close_check: cleanup_pending with detail and
   boot_error = that boot error. close --force: "session run-xr5fvw7psr
   abandoned" in 2 s; snapshot/ gone; branch commit 20d10d1 "wip: ..." adds
   proof-work-B.txt.
 C main: aether_stop_session acknowledge false closed it in 2.6 s ("Closed
   (abandoned) session run-01s265xpp8"), save discarded. Main never records
   a boot error for this session, so Prepare/loop is not reached here; see D.
 C fix-conn: acknowledge false before any wake: run.close's refusal passed
   through word for word (is_error=true, 343 ms). Then acknowledge true and
   acknowledge false both (3-4 ms, no run.close):
   closing session run-q2pvxn5a6c over its boot error gives up what that error says is lost, which only a person can choose, so nothing was closed, and acknowledge true is refused the same way. Show the user the boot error in full, ... or with cloudfield close run-q2pvxn5a6c --outcome abandoned --force
   {"untrusted":{"warnings":[{"kind":"cleanup_pending","detail":"the saved memory ...","boot_error":"the saved memory ..."}]}}
   close --force closed it (2 s, snapshot/ gone); relabel merged acknowledge
   true: "Closed (merged)". Branch commit 63dc973 adds proof-work-C.txt.
 D main: acknowledge false: "closing session run-f57naszjxs has warnings
   (cleanup_pending), ... retry with acknowledge true to close anyway";
   acknowledge true (twice): plain run.close, refused each time with
   "scheduler: capture evidence: guest: the VM is not running; Cloudfield
   boots the VM to commit it again at 2026-12-05T06:28:09Z" - the loop.
   tools.Prepare refused nothing: main's tool sends no acknowledged field.
   Relabel merged: "Closed (merged)". close --force abandoned: closed.
 D fix-conn: the #2052 refusal for acknowledge false and true (twice), with
   boot_error "work in the VM was not captured: scheduler: boot the stopped
   VM to commit its work: vm runtime: helper ... vsock connect to port 1024:
   EOF" (the "..." is in the server's own text); no run.close sent. Relabel
   merged: "Closed (merged)". close --force abandoned: closed, printing
   "work in the VM was not captured: ...". No commit (the helper never ran).

Not done
 - Dashboard screenshots of Close session…: not made. The git-archive trees
   embed only web/dist/.gitkeep (no dashboard); building it needs Bun 1.3+
   and Node 22+ (Makefile "dashboard" target), neither on the VM, and Bun is
   not in this sandbox either.
 - A successful wake after the stall was not shown (see A fix).

Teardown
 Each run stopped its own server by pid and then `systemctl stop` of each
 unit it recorded by name from <data>/vm/*/vm.json (exit 5 = already gone),
 unmounted the XFS, detached the loop device and removed the data dir.
 Recorded units: main: aether-vm-run-{5z6er0t8sa,c0eh7hbxsw,30cvhdzecg,
 h6y8ffwbw8,01s265xpp8,pvqr0b8vwb}; fix: run-{8wfcqkdw0f,ehbjtyg8vz,
 n3798xzxrk,xr5fvw7psr}; fix-conn: run-{q2pvxn5a6c,ykbw0dtbpn}; main-d:
 run-{f57naszjxs,kctbphyq7p}; fix-conn-d: run-{5f0scv2dhe,yewc9mzkcx}.
 Afterwards: no aether-vm-* unit, no mount, no loop device, no aether,
 cloud-hypervisor, virtiofsd or sleep infinity process; the real
 cloud-hypervisor is back. docker.service, started by setup.sh, was stopped
 by name (docker.socket, started by the apt install, stays active). Left on
 the VM for the lead's deletion: /var/lib/cloudfield-proof/{cache,run.*}
 (transcripts and logs only) and ~proof/p2067.
