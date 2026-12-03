PASS

Pull request #1471, branch `feat/host-control` at 8b26380a2 (contains
#1437's head 7b29e136e; 1f846fc26's three commits rebased onto it), on the
one-machine test server on "primary" (`<server>`), mock agents, 2026-12-03.
Updated from #1437's build (7b29e136e), whose proof is /tmp/mm/verify/1437.

Shown, through each member's own `cloudfield gui` gateway (POST /api/v1/<method>):
1. host.list {} with no host: `{"hosts":[]}` for the super admin and for a
   collaborator (created with `cloudfield invite` and `cloudfield link --invite`).
2. Super admin: host.set host-none mode on: -32000 "store: not found"
   (HTTP 404); host.set x mode joined: -32602 "host.set: mode must be named,
   on or off, not joined" (400).
3. Collaborator: host.set: -32001 "host.set: permission denied: this
   requires the super_admin role" (403); host.workspace.set and host.remove
   refused the same way.
4. host.member.set {"host_id":"x"}: -32602 "host.member.set: allowed is
   required, true or false", for both members.
5. A planted host (key made on the machine): host.list shows it with link
   "never" and the fingerprint `ssh-keygen -l` gives for the key; the
   collaborator's view has no `workspaces` and no view has an address (the
   wire has no such field); host.set mode named and session_cap 2 return the
   host; host.workspace.set and the collaborator's host.member.set change the
   next host.list (admin sees the workspace, collab home_allowed true, admin
   home_allowed false); the database rows match after each change; `cloudfield
   audit` lists every change call with its outcome and the host as target;
   host.remove returns {} and the host leaves both lists; the row keeps
   `removed_at`, its allow-list rows are gone; a second remove is not found.
- Sessions after the update and 3 restarts: W working (ticks 1608 to 1613
  over 5 s), S asleep and it woke, C1 reopened; a new launch slept after
  320 s, woke, closed. Schema unchanged at 127, no migration.

Restart timings (systemctl to a client call answered / to `recovery: sessions done`, 2 sessions):
- main (3155192ae): 0.16/0.11, 0.16/0.12, 0.16/0.11 s
- #1437 build:     restarts 0.16/0.11, 0.17/0.12, 0.15/0.10 s
- this branch:     first start 0.14/0.09 s; restarts 0.16/0.11, 0.18/0.12, 0.16/0.11 s

Journal: one line main did not print, `WARN gitengine: refused what a
session VM reported ... context canceled`, written by the stopping process
during a timed restart (W's in-flight report cut by the stop); the running
branch server printed none. Not judged a fault of this pull request, whose
diff does not touch gitengine; not shown either way whether main prints it
on another restart.

Not shown:
- `cloudfield-server host list` / `host remove`: `unknown command "host"`,
  as the description says (registered with B2).
- Link states other than "never", a report, a refusal, `needs_update`: no
  host can connect before the link stream lands.
- That a connector or the assistant is refused: not driven.
- Restore: not done; the server stays on this build for the next verifier.
