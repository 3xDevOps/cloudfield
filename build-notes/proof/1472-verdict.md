FAIL (copy check, item 6 only; every behaviour in items 1-5 was shown working)

Build: verify-1472 = feat/dashboard-machines 203ba4b09 + feat/host-control
8b26380a2 (merge f9e55fea1, clean), `make build` with Bun 1.3.14 and Node
v22.23.5; the page built (string "Only when named" in web/dist). Server and
client installed; schema 127.

Shown, dark mode, 1440x900 and 390x844, real Chromium through the members'
`cloudfield gui` gateways over an SSH forward, second view after each change
(host.list through the gateway + database rows read-only):
1. No host row: page text identical to the reference page built from
   feat/host-control (= main's web/ at the merge base); host.list empty.
2. Planted host appears under "This server (primary)"; fingerprint dialog
   comes before any mode leaves "joined" (database still joined while it
   is open; Cancel keeps joined); Only when named, cap 2, demo ticked; all
   kept after reload; rows and host.list agree.
3. Collaborator: no mode, cap input, workspaces or Remove; fingerprint on
   the card = ssh-keygen -l of the stored key; switch on -> host_members row,
   collab home_allowed true, admin's stays false; kept after reload.
4. Real error: stale card after removed_at set behind the page shows
   "host.set: store: not found" (server message + method label).
5. Remove: card gone, heading back, host.list empty for both, row removed_at
   set, allow-list rows gone.

Why FAIL (item 6: nothing may say or imply sessions run on a host in this
release). The page also says "A host runs no sessions in this release.
Turning one on does not start sessions there yet.", but these strings say
or imply it (full list in transcript.md):
- "A host is a machine that joined this server with cloudfield-server host join to run its session VMs."
- Off: "Takes no new session. Sessions already on it stay."
- Workspaces: "Sessions of a ticked workspace may run on this machine."
- Session cap: "The most sessions this machine may hold at once."
- Only when named / On: "Will take a session ..." (future tense)
Lead's call whether these are acceptable next to the disclaimer.

Also seen: the page points at `cloudfield-server host join`, which this
build answers with `unknown command "host"`.

Not shown / differences from the brief:
- Recording is WebM (18.56 s), not GIF: no GIF encoder in the sandbox.
- Step-4 error came from a stale card (the page itself refuses a negative
  cap, so no refused cap value was reachable); removed_at was then cleared
  by hand so step 5 had a live host.
- A second planted row (host-verify1472b) was added and removed through the
  page only for stills (joined card at 1440, dialogs at 390).
- A host that really joins (link, release, report rows) is not shown: no
  second machine joins in this release.
- Remove dialog and stale error shot at 1440 only for the main host; the
  remove dialog at 390 is from the second row.
