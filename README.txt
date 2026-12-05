Real-app proof of fix/pin-wanted-head (head 29925006b)
=====================================================

Machine: Azure VM run-s3xkvysmh0-pin (resource group cloudfield-tests, tags
run=run-s3xkvysmh0 purpose=pin-proof), Standard_D8ds_v7, Ubuntu 24.04, kernel
7.0.0-1020-azure, /dev/kvm; SSH only from the lead session's address. Address and host
name are scrubbed to <vm-ip>/<vm>. Every id (run-*, mem-*, ws-*) belongs to a
throwaway instance made for one run and deleted with it; alice,
alice@example.invalid and workspace proof are test data.

Trees (git archive from /workspace, built with go build on the VM):
  main  a611c3c7c (the branch's base)
  fix   29925006b (fix/pin-wanted-head)
Guest kernel built from main with `make kernel`, sha256 46759a3c...053d8.

Files
  main-transcript.txt = main-A-transcript.txt + main-B-transcript.txt
  fix-transcript.txt  = fix-A-transcript.txt  + fix-B-transcript.txt
  <tree>-<scenario>-server.log  the server's log of that run
Scripts: /tmp/lead/vmprep/proofpin.sh (from proof2010.sh), runallpin.sh,
shippin.sh, fetchpin.sh, kernelpin.sh; setup.sh unchanged. Azure:
/tmp/lead/azcreatepin.sh, aznsgpin.sh, azlistpin.sh, azdeletepin.sh.
Each command line starts with "$" and is followed by "[exit N after S s]".

Scenarios (one fresh server, data dir and session per tree and scenario)
  A  main = B. Session 1 (Enhanced, VM) forks at B. alice pushes H = B + y.txt
     to main. The guest makes the same H and resets its checkout to it; the
     server publishes H on the session branch and the snapshot records H's
     tree. The guest resets to B (branch back to B). main is force-pushed to
     unrelated history, reflogs expired, session 2 closed and deleted (the
     evidence prune). Read: git rev-list --objects H in session 1's store.
  B  main = B. Session 1 forks at B. alice pushes C = B + c.txt to the
     session branch (client fast-forward). The guest makes the same C,
     commits H = C + z.txt, resets to H; the server publishes H. Then as A.

Results
  A main: store holds H only through its alternates (copy without
     alternates: "could not get object info"); after the prune:
       $ git -C <store> rev-list --objects 1de16095...  -> fatal: bad object 1de16095f24779f5214fe5c029d601be5b23d793 [exit 128]
  A fix: after the prune, H (7e3e5915...) is still in the workspace
     repository through the held pin; rev-list --objects H lists H, B, seed,
     their trees and blobs [exit 0].
  B main: the store holds H itself but not C (copy without alternates: C
     "could not get object info"); after the prune:
       error: Could not read d00507a2f0f33da15f9beab1e38b1b6fab07f9ca
       fatal: Failed to traverse parents of commit 565d11e653601b4add7ddde739fdbc6b9b28f8eb [exit 128]
  B fix: same layout (store without alternates lacks C d7510190...); after
     the prune rev-list --objects H (82ff5509...) lists H, C, B, seed and
     c.txt, z.txt [exit 0]; cat-file -t C: commit.
  No WARN/ERROR line in any server log.

Stand-ins
 1. The guest cannot fetch: its origin is /dev/null (gitengine
    FillCheckoutFromPack, vm_stage.go) and the workspace has no upstream. The
    guest instead makes H (A) or C (B) with git commit-tree from the same
    tree, parent, identity and fixed dates as alice's, so it is the same
    commit (the transcript checks the guest's id equals alice's). The
    guest's object store then holds the commit as a fetch would leave it.
 2. The guest moves its branch off H by resetting to B (the fork point),
    so only the snapshot store's history still names H.
 3. reflog expire --expire=now --all stands in for 30 days passing; session
    2's close and delete start the evidence prune (marker file watched).
 4. acp-mock (internal/acphost/acpmock/agent) runs each turn ("run <sh>");
    the codex in alice's home is a stub that exits 1 and never runs. No
    agent CLI ran, no login, no real key: alice's ssh key is made per run
    and deleted.
 5. serve by hand (--session-runtime vm --run-sleep-after 1m
    --vm-unload-after 0); data dir on a loop-mounted 64G sparse XFS with
    reflink; alice links over 127.0.0.1:22222.

Not shown
 - Reading H's history through the server or CLI (dashboard snapshot view):
   only the store was read with git.
 - In B, the server's snapshot of HEAD H and the publish of H both happened;
   the order between them was not recorded. The no-alternates copy shows the
   outcome that matters: the store owned H and borrowed C.

Teardown (per run): server stopped by pid; systemctl stop of each recorded
aether-vm-<run>.service (exit 5 = already gone); umount, losetup -d, data
dir removed. Afterwards no aether-vm-* unit, mount or loop device.
