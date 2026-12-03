# PR #1472 (`feat/dashboard-machines`) on the second test server

Server: the test server on `<server>` (/tmp/mm/verify/HOWTO-2.md), mock
agents only, test members `admin` (super admin) and `collab`
(collaborator), workspace `demo`. Scripts: `scripts/` (build-1472.sh,
install-1472.sh and db.sh run on the machine; gw.sh starts the gateways;
drive.mjs is the one Playwright script, run per step with `node drive.mjs
<1..6>`). Full outputs: `raw/` (`drive-N.txt` per step, `text-*.txt` the
page text as shown, fingerprints replaced by `SHA256:<fingerprint>`).

## Build: the page is in the binaries

`origin/feat/dashboard-machines` 203ba4b09 merged with
`origin/feat/host-control` 8b26380a2 in the scratch branch `verify-1472`
of the machine's clone (local only): f9e55fea1. Merge clean. Bun 1.3.14
(web/.bun-version, from the GitHub release, SHA256 checked) and Node
v22.23.5 (nodejs.org, SHA256 checked) installed under
/var/lib/aether/build/tools. Then `make build` (`raw/build.log`):

```
cd web && bun install --frozen-lockfile && bun run build
▲ Next.js 16.3.4 (Turbopack) ... ○ (Static) prerendered as static content
CGO_ENABLED=0 go build -ldflags '-s -w -X ...Version=v0.11.0-nightly.5-39-gf9e55fea1 -X ...Commit=f9e55fea1 ...' -o dist/ ./cmd/aether-server ./cmd/aether ./cmd/aether-edge
web/dist/_next/static/chunks/3db_znyjushoc.js      <- grep 'Only when named' in web/dist: found
```

Before this, web/dist held only a 56-byte placeholder index.html, so the
earlier proofs' binaries carried no real page.

A reference client from `origin/feat/host-control` (its web/ equals main's
at the merge base: `git diff origin/main...origin/feat/host-control -- web/`
is empty), page built the same way: `ref-aether`.

Install (`raw/install.log`): server stopped, database copied to
/var/lib/aether/verify/db-before-1472/, `aether-server` and `aether`
installed, started; `cloudfield version` -> `aether v0.11.0-nightly.5-39-gf9e55fea1 (f9e55fea1)`,
schema 127, members admin super_admin and collab collaborator.

Gateways: `cloudfield gui --json --port 18471` (admin), `18472` (collab),
`ref-aether gui --json --port 18473` (admin, reference), on 127.0.0.1 of
the machine, reached from the sandbox through `ssh -L` only. Chromium
(Playwright 1.63.0 from the PR's web/), `colorScheme: 'dark'`, 1440x900
and 390x844. Second view after each change: `POST /api/v1/host.list`
through the gateway with the member's bearer token, and `db.sh rows`
(sqlite3 -readonly). Tokens were not written to any file kept; gateways
killed at the end.

## 1. No host row

Shots `01-nohost-pr-{1440,390}.png` (this build) and
`01-nohost-main-{1440,390}.png` (reference). The page text of the two is
identical (`diff raw/text-nohost-pr.txt raw/text-nohost-main.txt`: no
difference). Heading "The server's machine"; no host section.

```
admin: POST /api/v1/host.list {} -> HTTP 200 {"hosts":[]}
collab: POST /api/v1/host.list {} -> HTTP 200 {"hosts":[]}
hosts: host-verify0001|build-box|named|2|...|removed      (#1471's removed row; not listed)
```

## 2. Super admin

Planted as the e2e spec does, key made on the machine (`db.sh plant`):

```
planted host-verify1472 build-box
host-verify1472|build-box|joined|0||0|0
admin:  host.list -> {"hosts":[{"id":"host-verify1472","name":"build-box","fingerprint":"SHA256:<fingerprint>","mode":"joined","session_cap":0,"link":"never",...,"home_allowed":false}]}
collab: host.list -> the same, home_allowed false
```

The heading becomes "This server (primary)". The card as shown
(`raw/text-card-joined-admin.txt`, shots `02-joined-admin-390.png`,
`02b-joined-admin-1440.png`):

```
A host is a machine that joined this server with cloudfield-server host join to run its session VMs.
build-box   Joined, not taking sessions
Link        Has not connected since this server started.            [Not connected]
Release     Not known until this machine connects.
Fingerprint Joined, not taking sessions. Compare this fingerprint with the one the command printed, then turn the machine on.
            [Not checked yet]  SHA256:<fingerprint>
Mode        Pick one once the fingerprint matches.
            Off | Only when named | On
            Off              Takes no new session. Sessions already on it stay.
            Only when named  Will take a session only when its launch names this machine.
            On               Will take a session when its launch names this machine, and later also when Cloudfield picks it.
Let this machine serve my home
            A machine that serves your home can read and write all of it: your agent logins, your gh token, and files your sessions on every machine use. You can allow it once a super admin picks its mode.
Session cap The most sessions this machine may hold at once. 0 means none. You can set it once a mode is picked.   [0] [Save]
Workspaces  Sessions of a ticked workspace may run on this machine. You can tick them once a mode is picked.   [ ] demo
Memory and disk  This machine has not reported since this server started.   [No report]
Remove this machine  If the fingerprint does not match, remove it.   [Remove]
A host runs no sessions in this release. Turning one on does not start sessions there yet.
```

While joined: session cap input disabled: true; workspace checkbox
disabled: true.

Clicking "Only when named" opens the dialog first (`03-fingerprint-dialog-{1440,390}.png`):

```
Is this the machine you joined?
Compare this fingerprint with the one cloudfield-server host join printed on that machine. If they differ, another machine holds this place: remove it instead.
SHA256:<fingerprint>
[Cancel] [They match: set to Only when named]
mode in the database while the dialog is open (must still be joined): true
```

(In step 6, Cancel on the same dialog left the mode `joined` in the database.)

"They match" -> radio checked; then cap 2 + Save; then tick demo. After each:

```
mode named:  host-verify1472|build-box|named|0|mem-7f1dfh8hv6|1|0     host.list mode "named" (both members)
cap 2:       host-verify1472|build-box|named|2|mem-7f1dfh8hv6|1|0     host.list session_cap 2 (both)
demo ticked: host_workspaces host-verify1472|ws-pk7q5e1tss|mem-7f1dfh8hv6
             admin host.list ..."workspaces":["ws-pk7q5e1tss"]; collab's has no workspaces
```

Reload: "Only when named" checked, cap `2`, demo ticked: kept
(`04-set-admin-{1440,390}.png`). The card now reads "Fingerprint: Of this
machine's key, as cloudfield-server host join printed it.", "Workspaces:
Sessions of a ticked workspace may run on this machine. 1 of 1 ticked.",
"Remove this machine: Revokes its key and closes its connections."

Recording: `video/flow-super-admin-1440.webm`, 18.56 s (ffprobe), plant
already done, from page load through dialog, cap, tick and reload. WebM,
not GIF: the sandbox has no GIF encoder (Playwright's ffmpeg has libvpx only).

## 3. Collaborator (own browser context)

After the switch was visible: radiogroups 0, Remove buttons 0, Save
buttons 0, cap inputs 0, checkboxes 0. Card (`raw/text-card-collab.txt`,
`05-collab-{1440,390}.png`): build-box / Only when named, Link, Release,
Fingerprint ("Of this machine's key, as cloudfield-server host join printed
it."), "Let this machine serve my home" (switch), "Session cap ... 2" as
text, Memory and disk. No Mode, Workspaces or Remove rows.

```
CHECK fingerprint on the card equals ssh-keygen -l of the stored public key: yes
```

Switch on:

```
host_members: host-verify1472|mem-akfhgyva9y
collab: host.list ... "home_allowed":true
admin:  host.list ... "home_allowed":false
```

Reload: on, kept (`06-collab-home-on-{1440,390}.png`). The admin's own
switch stays off after a reload.

## 4. The real error

With the admin's card open, `removed_at` set on the row in the database
(`db.sh stale`), then cap 3 + Save on the stale card. Shown under the cap
(`07-stale-error-1440.png`, `raw/text-card-stale-error.txt`):

```
host.set: store: not found
```

The server's message is `store: not found` (code -32000, as #1471's proof
recorded); the dashboard's API client adds the method label
(web/src/lib/api.ts:357). The input kept 3, the card stayed. host.list:
`{"hosts":[]}`; a fresh load at 390: no card. `db.sh revive` cleared
`removed_at` again so step 5 had a live host (allow-list rows untouched by
the planted removal).

## 5. Remove

`08-remove-dialog-{1440,390}.png`:

```
Remove build-box?
This server refuses its key from now on and closes its connections.
• Hosts run no sessions in this release, so this server sent it no session, home, login or secret.
• Nothing on that machine is erased: the aether-host service, its data directory and its key stay there until you remove them on that machine.
[Cancel] [Remove machine]
```

"Remove machine": card gone, heading back to "The server's machine"
(`09-removed-{1440,390}.png`).

```
admin:  host.list -> {"hosts":[]}     collab: host.list -> {"hosts":[]}
host-verify1472|build-box|named|2|mem-7f1dfh8hv6|1|1   (removed_at set)
host_workspaces: (none)   host_members: (none)
```

## 6 (pictures). A second planted row

`host-verify1472b` (also named build-box) planted only for the joined card
at 1440 with the card in view (`02b`) and the dialogs at 390; Cancel on the
fingerprint dialog kept `joined`; removed again through the page dialog
at 390; host.list empty, row `removed_at` set.

## Copy check (brief item 6)

The page carries "A host runs no sessions in this release. Turning one on
does not start sessions there yet." below the host cards, and the remove
dialog "Hosts run no sessions in this release ...". Strings that say or
imply that sessions run on a host, as shown:

1. "A host is a machine that joined this server with cloudfield-server host join to run its session VMs."
2. Mode, Off: "Takes no new session. Sessions already on it stay."
3. Mode, Only when named: "Will take a session only when its launch names this machine."
4. Mode, On: "Will take a session when its launch names this machine, and later also when Cloudfield picks it."
5. Session cap: "The most sessions this machine may hold at once. 0 means none."
6. Workspaces: "Sessions of a ticked workspace may run on this machine."
7. Serve my home: "... files your sessions on every machine use."

2 and 6 are present tense; 1 states the purpose; 3 and 4 are future.

Also seen: the page tells the reader to compare with what
`cloudfield-server host join` printed; on this build
`sudo cloudfield-server host join --help` prints `aether-server: unknown command "host"`.

## Pictures

Test data only: members admin/collab, host build-box, workspace demo,
sidebar session titles from the mock tasks. No masking was needed: the
script masked any element holding the machine's host name or addresses
and found none. The fingerprints shown are of throwaway keys whose private
halves were deleted at once.
