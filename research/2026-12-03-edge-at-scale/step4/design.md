# Edge signing key rotation: an offline root certifies each key

Nothing here is built. The plan of record, with the owner's decisions, is
[`engineering/plans/2026-12-03-edge-signing-key.md`](../../../engineering/plans/2026-12-03-edge-signing-key.md);
its "Terms" table defines signing key, root key (R), certificate, edge name
and introduction. This file is the design a builder implements and a
reviewer checks. Each rule is stated once, in the section named for it.
Paths are from the repository root.

## 1. Facts this rests on (origin/main cb8369dc8)

- One signing key, `edge_key` (`internal/edge/service/key.go:29`
  `loadKey`). It signs grants and both sides' regional passes
  (`internal/edge/relay/connect.go`), connector assertions
  (`internal/edge/service/universal.go`) and notices
  (`internal/edge/relay/relay.go` `signNotices`). The edge writes
  `Ready.EdgeKey` and the notices signature at
  `internal/edge/relay/control.go:258-259`.
- The server pins the key of its first Ready
  (`internal/edge/agent/session.go:325`, `State.pinFirst`) and verifies
  the notices under that key (`internal/edge/agent/session.go:331`,
  `VerifyNotices`). The notices message
  (`internal/edge/proto/notice.go:126`, `noticesMessage`) covers the
  server id, the origin, the server's nonce and the notices; the edge
  signs it with one of its own relay origins, chosen by the request's host
  (`internal/edge/relay/relay.go:417` `originOf`), so a proxy at another
  origin cannot pass it on.
- Grants and passes are verified under the pinned key
  (`internal/edge/agent/relay.go:55` for passes), connector assertions in
  `internal/connector/authorize.go:235` through
  `VerifyConnectorAssertion`; regional relays hold one public key
  (`cmd/aether-edge/relay.go:66` `parseRelayOptions`,
  `internal/edge/proto/api.go:323` `RegionalInfo.Check`). Clients check no
  edge signature.
- The owner and edge state are kept per pinned key under
  `keys/sha256-<fp>/`; pinning a key again finds its owner
  (`internal/edge/agent/state.go:54-56`). `claim.json`, `status.json` and
  `access_policy.json` are top level.
- Protocol `Version = 7`, `MinVersion = 1`
  (`internal/edge/proto/edgeproto.go:29-30`).
  `TestUpgradeRecordMatchesTheCode`
  (`internal/edge/cmd/release-edge/main_test.go:21`) fails when the
  protocol changes without `packaging/edge/upgrade.json`.
- `--regional-relays` comes from a flag or `AETHER_EDGE_REGIONAL_RELAYS`
  (`cmd/aether-edge/options.go:120`), so only the serving process knows it.
- `scripts/edge-update.sh`: `post_checks()` at 338, `revert()` at 484,
  `rollback()` at 690 with the protocol-6 refusal at 693-697. Operators
  copy the script by hand "at the release tag you install"
  (`docs/edge.md` "Installing the updater"); nothing updates it later. A
  blocking entry in `upgrade.json` `manual_steps` makes `release-check`
  hold the update (`cmd/aether-edge/releasecheck.go:136-149`); the script
  then exits 3, changes nothing and passes the release only on
  `--manual-steps-done` (`scripts/edge-update.sh:614-637`).
- `aether-edge` is released for Linux only: `EDGE_PLATFORMS := linux/amd64
  linux/arm64` (`Makefile:94`), and the release requires exactly
  `aether-edge-linux-amd64` and `aether-edge-linux-arm64`
  (`.github/workflows/release-build.yml:1090`).
- The project edge's relay origins are `DefaultURL`
  (`https://edge.cloudfield.ai`) and `FormerURL`
  (`internal/edge/client/edgeclient.go:34-35`); `Hosted(edgeURL)`
  (`internal/edge/client/edgeclient.go:41`) reports whether an edge URL
  names one of them.
- A server's control connection ends by `session()` returning; `Run`
  redials after `minBackoff + rand(window)`
  (`internal/edge/agent/agent.go:197-215`). Relayed data sockets run on
  the agent's context, not the session's
  (`internal/edge/agent/relay.go:71`), and on the edge on the relay's
  (`internal/edge/relay/connect.go:275`). A second enrollment of the same
  server cancels the first with `errReplaced`
  (`internal/edge/relay/control.go:246`), and an open the replaced
  registration took is sent again once on the new one
  (`internal/edge/relay/connect.go:188-221`).

## 2. Signed objects (new `internal/edge/proto/root.go`)

```go
const (
	rootCertContext  = "aether-edge-root-cert-v1\x00"  // signed by R
	rootIntroContext = "aether-edge-root-intro-v1\x00" // signed by the signing key
	rootReadyContext = "aether-edge-root-ready-v1\x00" // signed by the signing key
)

// RootCert: R certifies Key as signing key number Seq of edge Edge.
type RootCert struct {
	Edge     string            `json:"edge"`
	Root     ed25519.PublicKey `json:"root"`
	Seq      uint64            `json:"seq"` // 1 for the first key
	Key      ed25519.PublicKey `json:"key"`
	IssuedAt time.Time         `json:"issued_at"` // display only
}

// RootIntro: signing key Key says the root of edge Edge is Root.
type RootIntro struct {
	Edge     string            `json:"edge"`
	Key      ed25519.PublicKey `json:"key"`
	Root     ed25519.PublicKey `json:"root"`
	IssuedAt time.Time         `json:"issued_at"` // display only
}
```

Both are encoded as `signPayload` does
(`internal/edge/proto/grant.go:112`), each at most `MaxGrantSize`.
`Edge` is letters, digits, dots and dashes, at most 64 bytes, never an
origin (which `edge move` changes).
`VerifyRootCert(root, edge, signed)` refuses another root or edge name,
`Key == Root`, a small-order `Key` or `Root` (the check
`parseRelayOptions` uses) and `Seq == 0`. `VerifyRootIntro(key, signed)`
refuses an intro not signed by `key` or whose `Key` is not `key`. Wherever
an intro is used, a certificate from the intro's `Root` and `Edge` for the
same key must verify beside it.

`SignRootReady(key, serverID, origin, nonce, cert, intro)` signs
`rootReadyContext` || server id || `\x00` || origin || `\x00` || nonce ||
the 4-byte big-endian length of `cert` || `cert` || the same for `intro`;
`VerifyRootReady` checks it under a given key. Server id, origin and nonce
are those of `noticesMessage`.

The three contexts are prefix-free against the grant, regional-pass,
connector-assertion and notices contexts and the host key's
`aether-edge-enroll-v1\x00`. R signs only certificates, and a certificate
with `Key == Root` is refused, so R never acts as a signing key.

## 3. Wire

- `Ready.Cert`: the certificate of `Ready.EdgeKey`, when the edge has one.
  `Ready.Intro`: the edge's `RootIntro` for that key.
  `Ready.RootSignature`: `SignRootReady` by `Ready.EdgeKey` over both, for
  this server, the origin it dialed and its `Hello.NoticeNonce`. Older
  servers ignore all three (`DecodeControl`,
  `internal/edge/proto/control.go:512`, uses `json.Unmarshal`).
- The server accepts `Ready.Cert` and `Ready.Intro` only when
  `Ready.RootSignature` verifies under `Ready.EdgeKey` for itself, the
  origin it dialed and the nonce it sent; otherwise it treats both as
  absent. Every use of `c'` or an intro below means one read this way. The
  signature also proves on this connection that the edge holds the key.
- `Hello.Root`: the root the server holds; `Hello.Cert`: the certificate
  it stores; `Hello.IntroRoot`: the root of an introduction in progress.
  All three are unsigned and each costs only the sending server if false.
- Key choice at the edge (`internal/edge/relay/control.go` and every
  signing site): a hello whose `Root` is the edge's R, or whose `Cert`
  verifies under the edge's R and name, gets the newest certified key; any
  other hello, including every protocol-7 server, gets `edge_key`. The
  control registry records the key per server, and grants, passes,
  assertions, notices and `Ready.RootSignature` for that server use it.
- `GET /v1/edge` (`internal/edge/service/api.go:235` `apiEdgeInfo`): `key`
  and `fingerprint` stay `edge_key`; new `cert` (the certificate of `key`),
  `next`, `next_cert`, `root`, `root_fingerprint`, `edge_name`. `key`
  changes only at `key retire`, which runs with the edge stopped, so the
  updater's fingerprint check in `post_checks()` needs no change.
- `RegionalInfo.Fingerprints []string` beside `Fingerprint`; a regional
  relay's `--public-key` takes up to two comma-separated keys;
  `RegionalInfo.Check` takes the key the connection is signed with.

## 4. Edge files and commands

Data directory:
- `edge_key`: the key protocol-7 servers pin. `edge_key.next`: the newer
  key from `key new` to `key retire`, mode 0600.
- `edge_root.json`: R, the edge name, the certificate and intro of each
  held key. Public; backed up with the keys.
- `edge_observed.json`, written by `serve` with a rename at each start and
  whenever its content changes: the origins of `--regional-relays` it runs
  with, and the highest-numbered certificate any server sent in
  `Hello.Cert` that verifies under the edge's R and name, kept across
  restarts. `key install-cert` and `key retire` read their relay list and
  floor from it and refuse when it is missing: `start the edge once with
  this release`.
- `serve` refuses to start when the data directory holds `edge_root_key`.
  It cannot detect a renamed copy.
- `backup --with-key` also writes `<file>.next.key` and `<file>.root.json`;
  `restore --key` takes `--next-key` and `--root`, under the lock that
  pairs key and database. `edge.db` does not change.

Commands (`aether-edge root` runs on the offline machine except `root
install`):
- `root new --edge <name> <directory>` writes `<directory>/edge_root_key`,
  R's private key in OpenSSH format encrypted with a passphrase it reads
  twice from the terminal without echo (`golang.org/x/term`,
  `ssh.MarshalPrivateKeyWithPassphrase`), mode 0600, and
  `<directory>/edge_root_key.json` (edge name, R's public key, the numbers
  issued). It refuses an empty passphrase, input that is not a terminal,
  and a directory that already holds either file. It prints R's public key
  and `SHA256:` fingerprint.
- `root certify --root <directory> --info <file>`: `<file>` is the edge's
  `/v1/edge` answer, saved on another machine and carried over. The
  candidate is the file's `next`, or `key` when there is no `next`. It
  refuses when the file names another root or edge name, or the candidate
  already has a certificate in it. The number is one above the highest of
  `edge_root_key.json`'s numbers and the numbers of the certificates in the
  file that verify under R. It prints `certify SHA256:<candidate> as number
  <m> of edge <name>?`, signs only after `yes`, writes
  `<directory>/certificate-<m>` and records `m` in `edge_root_key.json`.
  A stale `edge_root_key.json` can therefore reissue only a number the
  edge never served, which no server holds.
- `root install <certificate>` (on the edge) refuses unless the
  certificate is for `edge_key`; writes `edge_root.json` with the
  certificate and an intro it signs with `edge_key`; prints R's
  fingerprint and the edge name. Over an installed root (a lost or stolen
  R) it replaces it, printing both fingerprints and asking `yes`.
- `key new` writes `edge_key.next` and refuses when it exists.
- `key install-cert <certificate>` refuses unless the certificate verifies
  under the edge's R and name, certifies `edge_key.next`, and its number is
  above every number in `edge_root.json` and above `edge_observed.json`'s
  reported certificate unless it is that same certificate byte for byte (a
  restore). It probes every relay in `edge_observed.json` and refuses while
  one does not list the new key. It adds the certificate and an intro
  signed by `edge_key.next`. The edge serves the new key from its next
  start.
- `key retire`, with the edge stopped: probes every relay in
  `edge_observed.json` (`GET /v1/relay`) and refuses while one lists the
  old key or does not answer, naming the relay and
  `AETHER_EDGE_PUBLIC_KEY=<new key>`; then moves `edge_key.next` to
  `edge_key` and deletes the old key. After start, the edge's probe marks a
  relay listing a retired key down with `lists retired key SHA256:<fp>` in
  `relays list` and `key status`.
- `key status`: held keys and numbers, servers by key, servers whose
  `Hello.Cert` names another root, servers reporting an introduction of a
  root the edge did not serve, relays listing a retired key.

## 5. Server state

New top-level `root.json` (`internal/edge/agent/state.go`):

```json
{"edge": "<name>", "root": "<b64>", "source": "first-use|release|by-hand|introduced",
 "seq": 0, "cert": "<signed>", "refused": false, "intro": {...}}
```

`seq` 0 means no certificate is stored, and `cert` is then empty.
`source` is display only. `refused` and `intro` are used by section 9.
New methods: `State.Root()`, `State.setRoot`, `State.succeed` (switch the
pin and carry the owner and edge state), and `recordIntro`, `refuseIntro`,
`acceptIntro`. `edge status` gains `edge root  SHA256:<R> (edge <name>,
<source>)` and `certificate  <seq>`.

## 6. Server rules

### 6.1 Accepting a key, for a server that holds a root

The edge presents key K' with certificate c' (number m', when it verifies
under the server's root and edge name for K'). The server pins K and stores
number s and certificate c.

1. K' is K: connect as today. Store m' and c' when m' > s.
2. K' is not K: switch to K' only when c' verifies, m' > s or c' is c byte
   for byte, and `Ready.NoticesSignature` verifies under K' for this
   server, the dialed origin and its nonce (c' was read under
   `Ready.RootSignature` by K', section 3). Switching pins K', stores m'
   and c', and copies the owner and edge state from K's directory into
   K''s, replacing what was there. Log at info: both fingerprints and m'.
3. Otherwise refuse: `edge key changed: pinned SHA256:<K> (certificate
   <s> from root SHA256:<R>); the edge presents SHA256:<K'> with <no
   certificate | certificate <m'>, not newer | a certificate from another
   root>`.

Every key certified below s is refused from then on, until `root.json` is
restored from an older copy. Rule 2's byte-for-byte case returns a server
to its certified key after an older release or `edge trust` pinned
another (6.4).

### 6.2 How a server gets a root

1. First use (no pin): if section 7 applies to the server and c' verifies
   under R_p and E_p for K', pin K' with root R_p, s = m', source
   `release`. Else if
   `Ready.Intro` is signed by K' and names R and E, and c' verifies under
   R and E for K', pin K' with R, s = m', source `first-use`. Else pin K'
   alone, as today.
2. Project entry on a pinned server: section 7.
3. `sudo cloudfield-server edge root trust [SHA256:<R>]`: fetches
   `/v1/edge`, refuses unless `key` is the pinned key and `cert` verifies
   under `root` and `edge_name` for it (and, when a fingerprint is given,
   `root` has it); shows `root_fingerprint` and the edge name; on `yes`
   stores the root, s and c from `cert`, source `by-hand`, clears
   `refused` and any introduction.
4. The introduction (section 9) completes: source `introduced`.

A server never takes a root equal to a key that has a directory under
`keys/`.

### 6.3 `edge trust`

Pins `/v1/edge` `key` as today. When a root is stored and `/v1/edge` `cert`
verifies under it for `key`, it stores that number and certificate, even a
lower one: the administrator chose the key. Otherwise it clears the root
and keeps `refused`.

### 6.4 An older server release

A release before this design ignores `root.json`. During an overlap, such
a server sends no `Hello.Cert`, is offered `edge_key` and, if it had
switched to the newer key, is refused with `edge key changed`. The
recovery is to run this release again, or for the operator to finish with
`key retire`; `edge trust` is not needed, and if it was run, rule 6.1.2
returns the server to its certified key at the first enrollment of this
release.

## 7. The project edge's entry in the server binary

Beside `DefaultURL`: the edge name E_p, the root R_p, and a list of
revoked project roots, empty at first. No signing key is listed.

This section applies only to a server whose `edge-url` names the project
edge (`Hosted`, section 1) or whose stored root is R_p or in the revoked
list. A server of a self-hosted edge that never held a project root
therefore never takes R_p from a release, whatever certificate its edge
presents.

1. A server this section applies to, whose root is not R_p or that has
   none, and whose edge presents the key it pins with a certificate that
   verifies under R_p and E_p, takes R_p as its root with that number,
   source `release`, whatever root it held. A certificate under R_p
   therefore never moves such a server to a different key; only rule 6.1
   does that, once R_p is its root.
2. At start, a server whose stored root is in the revoked list replaces it
   with R_p, s = 0, no certificate, pin and owner unchanged. At its next
   enrollment the honest edge's key and certificate under R_p are newer
   than 0, so rule 6.1 moves it to that key with the possession proof.

A stolen or lost R_p is answered by a release with a new R_p and the old
one revoked; servers that install it return to the honest edge without a
person. What stays unrecoverable without a person at the server: a server
that never installs that release, and every server of a self-hosted edge
whose R is stolen or lost (`edge trust`, `edge root trust`, and a new
claim unless the server pinned that key before).

The trust this adds: whoever can produce a release a server runs (the
release pipeline and its signing key, `internal/selfupdate/keys.go`) can
name the project edge's root for that server. They can already ship it any
code; `docs/security.md` "Release signing" must say so. A server with
`AETHER_NO_UPDATE_CHECK=1` gets the constant from whatever release it
installs, with no fetch.

## 8. Rotation, overlap and relays

| Who | Two keys | For how long |
| --- | --- | --- |
| Edge | `edge_key` (K1) and `edge_key.next` (K2) | from `key new` to `key retire`; K2 served from the start after `key install-cert` |
| Regional relays | verify passes under K1 or K2 | K2 added before `key install-cert`; K1 removed before `key retire` |
| Servers with the root | switch at once | n/a |
| Servers without it, or on an older release | K1 only | until `key retire`, then `edge trust` |
| Clients | nothing | n/a |

A leak: the same commands the same day, then `key retire`. A relay operator
who never removes K1 still verifies passes signed with K1; only that
operator can stop it.

## 9. The introduction

For a pinned server with no root. On by default.

1. Start: not `refused`, no introduction in progress, and a Ready
   presenting the pinned key K with an intro signed by K naming R and E and
   a certificate under R and E for K. R must pass the rule at the end of
   6.2. A Ready to which section 7.1 applies starts nothing here.
2. Time: a day is 24 hours of the server's accumulated monotonic time
   (`CLOCK_BOOTTIME` deltas, persisted in `root.json` with each heartbeat),
   counted from the start. The wall clock is not an input.
3. While an introduction is in progress, a connected server enrolls again
   when 24 hours of that time have passed since its last enrollment, so
   every day the server runs has an enrollment. It dials a new control
   connection and completes an enrollment on it, with a fresh
   `NoticeNonce`, before it closes the old one; the edge cancels the old
   registration with `errReplaced` and sends an open the old one took
   again on the new one (section 1). It does not end the session through
   `session()` returning and the redial: that cuts no established
   connection, but SSH opens that arrive during the 1 to 2 s wait get
   `not connected`, an open already sent fails
   (`internal/edge/relay/connect.go:467`), and connector requests wait for
   the server up to `HTTPReturnWait`, 30 s
   (`internal/edge/proto/limits.go:48`). Each day's enrollment is new, so
   one captured enrollment never counts for a later day.
4. Each enrollment presenting K is present (valid intro and certificate
   naming the same R and E), conflicting (a valid intro naming another
   root), or absent (anything else). A day is absent when it had an absent
   enrollment, present when it had a present one and no absent one, and
   uncounted when it had none.
5. It completes at the enrollment that makes the 30th present day: the
   server takes R with that enrollment's certificate number, source
   `introduced`. It ends with a warning at the third absent day. A
   conflicting enrollment ends the count; both roots are shown and only
   `edge root trust SHA256:<R>` takes one.
6. `sudo cloudfield-server edge root refuse` ends it and sets `refused`.
   While `refused` is set no introduction starts; only `edge root trust`
   clears it.
7. While it runs, the log, the `edge status` row and the dashboard's Needs
   you entry name R's fingerprint, never the signing key's: "compare
   SHA256:<R> with the root fingerprint your edge's operator publishes, not
   with the edge itself; if it differs run `sudo cloudfield-server edge
   root refuse` and tell the operator".
8. After it completes, R moves the server like any root (6.1). Undo:
   `edge trust`, which clears a root that does not certify the key the edge
   serves (6.3), or `edge root trust`; then `edge root refuse` to start no
   other.
9. The server reports the root in `Hello.IntroRoot`; the edge lists in `key
   status` servers introducing a root it did not serve. A thief on the edge
   host suppresses this.

No release counts introductions before the release that shows them and
offers `edge root refuse` (section 12, pull requests 6 and 7).

## 10. Updates and rollback

- `edgeproto.Version` becomes 8, and `packaging/edge/upgrade.json`
  `protocol.version` 8, in the pull request that gives the edge its key
  ring and root files, together with the guard below. Earlier pull
  requests leave both at 7.
- `rollback()` and `revert()` in `scripts/edge-update.sh` read the target
  release's protocol from `version --json`, as the protocol-6 check does.
  When it is below 8 and the data directory holds `edge_root.json` or
  `edge_key.next`, `rollback()` refuses and changes nothing; `revert()`
  leaves the new release running, writes state `broken` and stops, naming
  the files. `revert()` meets this only when `root install` or `key new`
  ran during the `post_checks()` of an update from protocol 7.
- The guard is in the script, which never updates itself (section 1). So
  the protocol-8 release's `upgrade.json` carries a blocking
  `manual_steps` entry whose `since` is that release, so it applies to
  every update from an older one: id `install-updater`, summary `install
  aether-edge-update from this release's tag before applying it`,
  `doc_url` the `docs/edge.md` "Installing the updater" anchor. An older
  updater holds the update with exit 3 and changes nothing, logging
  `edge-update: held: <version> (<digest>): manual step install-updater
  (since <version>) must be done first: ...`. The operator copies
  `scripts/edge-update.sh` from that tag to
  `/usr/local/sbin/aether-edge-update`, then runs `sudo aether-edge-update
  --manual-steps-done`; the new script then runs the update, guard
  included. Regional relays' updaters are held by the same entry.
- An operator who runs `--manual-steps-done` without copying the script
  gets protocol 8 under the old one, whose `--rollback` has no guard.
  Rolled back after `key install-cert`, the edge serves `edge_key` with no
  certificate, and every server that switched refuses with `edge key
  changed: pinned SHA256:<K2> (certificate <s> from root SHA256:<R>); the
  edge presents SHA256:<K1> with no certificate` until the edge runs
  protocol 8 again.
- A server rolled back below this design: 6.4.

## 11. Threat table

"Address" means answering TLS at the edge's relay origin. What an edge or
its signing key can do today is what `docs/edge.md` "What an attacker can
do" states; this table describes the new scheme.

| Attacker | Today | With a root |
| --- | --- | --- |
| Signing key only | As `docs/edge.md` states for the signing key | Until `key retire`, what `docs/edge.md` lists for the signing key, including, without the address, connector assertions that pass through the honest edge (`internal/connector/authorize.go:235`) and regional passes on relays that still list it. Servers with the root refuse it from their next enrollment after the new key is served; the rest after retire need `edge trust`. After a leak each server's administrator reviews the devices, members and MCP connectors admitted since the leak and revokes what they did not expect ("Revoking access") |
| Signing key + address | As `docs/edge.md` states | The same while held, against servers that have not seen a newer certificate. Moves no server that holds a root. A new server that first connects during the hold pins the thief's key with the thief's root (6.2.1) and is not answered by a rotation: on the project edge rule 7.1 replaces that root at its next enrollment at the honest edge while the stolen key is still `edge_key`; otherwise `key status` lists it among foreign roots and its administrator runs `edge trust` and `edge root trust`. Against servers without a root: may start an introduction of its own root, and completes only by being the endpoint of the server's enrollments on 30 days with at most two others; then its root moves that server at will whenever it holds the address, until undone (9.8) |
| Address only, at a new server's first connection | The key is trusted on first use | Presenting its own key, it can also present its own root, which the server pins as it pins any first key; only the published fingerprints show it. Relaying the real edge, it cannot name another root (the intro must be signed by the presented key) but can strip the root |
| Any enrolled server | n/a | False `Hello` fields cost only that server |
| R only | n/a | Moves no server. Can raise `key install-cert`'s floor by enrolling a server that sends a high-numbered certificate; the operator then issues above it and treats R as stolen |
| R + address | n/a | Certifies its own key at any number: every server holding that R that it reaches moves. A project R_p reaches only servers section 7 applies to: those holding R_p, and new ones that first connect during the hold (6.2.1); a release revoking it returns them at their next enrollment at the honest edge (7.2). Servers of a self-hosted edge never take R_p. A self-hosted R: `edge trust` and `edge root trust` by hand on every server holding it |
| A second edge sharing R | n/a | Refused: certificates name the edge; one R per edge |
| Edge rolled back below protocol 8 | n/a | Refused by an updater copied from the protocol-8 release or later (section 10). An older updater passed with `--manual-steps-done`, or a binary swapped by hand, costs availability: servers that switched refuse the old key until protocol 8 runs again |
| Edge host (both signing keys, no R) | Full impersonation while held | The same while held; moves no server that holds a root; the operator certifies a new key |
| Network attacker without keys | Deny service | The same; old certificates are refused by number; withholding delays a switch |
| Malicious regional relay | Drop, delay, metadata | The same; lying about its keys breaks only its routing |
| Old edge backup restored | Same key | Servers that saw a newer certificate refuse the old key until the operator restores `edge_root.json` and `.next.key` too |
| Old backup stolen (a retired key) | Is the live key | Works only against servers that have not enrolled at the honest edge since the newer certificate: those without a root, on an older release, or with the root but offline since |
| Release pipeline or signing key | Ships code to updating servers | Also names the project edge's root (section 7) |

## 12. Pull requests (7)

Nothing accepts a certificate before its verifier is tested; relays take
two keys before the first `key install-cert`; protocol 8 ships with the
edge features it names; no release counts introductions before it shows
them.

1. `feat(edgeproto)`: `root.go`, verifiers, `SignRootReady`, golden
   vectors in `internal/edge/proto/testdata`; protocol stays 7.
   Failing-first tests: certificate under another root or edge name; `Key
   == Root`; small-order keys; `Seq` 0; each existing signed object
   presented as a certificate, intro or root-ready signature, and the
   reverse; intro whose `Key` is not the signer; a root-ready signature for
   another server, origin or nonce, or with `cert` and `intro` swapped.
2. `feat(regional)`: two keys, `RegionalInfo.Fingerprints`, per-key
   `Check`, the retired-key mark. Tests: pass under the second key; a
   third refused; an old edge reading the new info.
3. `feat(edgeagent)`: section 5, 6, the `Hello` fields, `edge status`
   rows, `edge root trust`. Failing-first tests with the `edgetest` fake
   edge: a relay replacing `Ready.Cert` and `Ready.Intro` beside the real
   key pins no root; a valid certificate without `Ready.RootSignature` is
   ignored; first use with a valid intro pins R; a newer
   certificate switches and keeps the owner; a lower number, or an equal
   number with a different certificate for another key, is refused; the
   identical certificate at equal number is accepted; a certificate
   without the possession proof does not switch; a server two rotations
   behind goes to the newest; `edge root trust` stores the number of
   `/v1/edge` `cert`; `edge trust` to K1 during an overlap, then K2 again
   at the next enrollment; `edge trust` under an older release, then this
   one, returns to K2; a concurrent `edge move` stops.
4. `feat(edge)`: section 3 edge side, 4, protocol 8 with `upgrade.json`
   and its blocking `install-updater` step, section 10's guard.
   `TestEdgeUpgrade` gains a rotation across an update, a hold of the
   update by the previous release's updater until `--manual-steps-done`,
   and refused `rollback()` and `revert()` below 8. Failing-first tests:
   a `Hello.Cert` under another root does not block `install-cert`;
   `install-cert` accepts the identical reported certificate and refuses
   another at that number; `key retire` without `edge_observed.json`
   refuses; `root certify` with an `--info` file showing number 3 issues 4
   from a ledger showing 2. Split into protocol and commands if over 400
   lines.
5. `feat(edgeagent)`: section 7, once the owner has created R. Tests: a
   certificate under R_p for the pinned key replaces another root; a
   certificate under R_p for another key moves nothing; a revoked root is
   replaced at start with number 0 and the server moves at its next
   enrollment; a server whose `edge-url` is not the project edge's, with a
   self-hosted root or none, never takes R_p, at first use or later.
6. `feat(dashboard)` with `feat(edgeagent)`: the `edge status` row, log
   line and Needs you entry for an introduction, Remote access rows for the
   root, and `edge root refuse` with `refused`. Nothing counts yet. Design
   review.
7. `feat(edgeagent)` with `feat(edge)`: section 9's counting and daily
   enrollment, and `key status`'s introduction alarm. Tests: the wall clock
   stepped 30 times in an afternoon completes nothing; 29 present days do
   not complete; a day with a present and an absent enrollment is absent;
   reconnects every 12 hours count each day once; the third absent day
   ends it; a conflict ends it; after `refuse`, a new intro starts nothing
   until `edge root trust`.

## 13. Docs to change

- `docs/edge.md`: "Checking the connection" (refusal texts, root rows);
  "What an attacker can do" (the root key); "Backup and recovery" (the key
  rotates; new files; R never on the host); "Regional relays" (two keys,
  order); "Upgrades" and "Automatic updates" (`key retire` with the edge
  stopped, the refusal below 8, the `install-updater` step); "First start
  and checks" (making R, publishing its fingerprint beside the key's in step 2); "Operator
  commands" (`root` and `key`); new "Rotating the signing key" and "When
  the signing key leaks", the latter with the review in section 11.
- `docs/security.md`: the edge pin bullet; "Release signing" (section 7).
- `docs/testing.md` "Edge upgrade qualification": the rotation step.
- `docs/edge-retire.md`: `edge move` stops if the pin changes while it
  runs.

## 14. What the security pass should press on

- `Ready.EdgeKey` is trusted only at first use or through 6.1.2;
  `/v1/edge` only in `edge trust` and `edge root trust` after a person's
  `yes`.
- No path stores a root from a Ready without the intro (6.2.1) or the
  project entry (7.1), and none reads `Ready.Cert` or `Ready.Intro`
  without `Ready.RootSignature` (section 3).
- Section 7 never applies to a server whose `edge-url` is not the
  project edge's, unless its stored root is a project root.
- The edge name is compared wherever a certificate or intro is verified.
- `Hello.Cert` checking costs the edge one signature check per hello,
  after the enrollment signature.
- Section 9's day counting across reboots, restores of the server's data
  directory, and the daily enrollment.
- `Seq` has no jump bound; a thief of R can choose any number.

## 15. Alternatives not taken

- The current key naming its successor, servers switching after a wait:
  a leak still needs `edge trust` everywhere, and a key thief can stall
  rotations. The owner chose R.
- R in the release-signed manifest (`internal/selfupdate/manifest.go`):
  same trust as the constant, but a server with `AETHER_NO_UPDATE_CHECK=1`
  fetches no manifest.
- Dropping the possession proof: it costs nothing and stops a replayed
  certificate moving a server to a key no reachable edge holds.
- A signing key list in the binary: a server moved to an unlisted key
  could not be re-rooted; section 7 keys on the root instead.
