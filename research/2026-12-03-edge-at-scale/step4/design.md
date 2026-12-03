# Edge signing key rotation: an offline root certifies each key

Nothing here is built. The plan of record is
[`docs/plans/2026-12-03-edge-signing-key.md`](../../../docs/plans/2026-12-03-edge-signing-key.md).
Part 1 is the summary the owner decided on.
### What a server accepts
A certificate signed by the edge's offline root key R: "for this edge,
signing key K is number m". A server that pins R takes a new key at once
when its certificate verifies under that R for that edge, its number is
higher than the one it holds, and the edge proves on the connection that it
holds the key. It keeps its owner and refuses every lower number for good.
A server that missed several rotations goes straight to the newest key.
### From whom
Only R; the online key never names its successor, and `aether-edge serve`
refuses R's private file in its data directory. New servers pin R at first
connection only if the presented key signs "my root is R" (a proxy cannot
forge that); `edge status` shows R's fingerprint, published beside the
key's. Project-edge servers get R from the server release. Earlier
self-hosted servers get it by `cloudfield-server edge root trust`, or by an
introduction from the current key, repeated daily for 30 days, shown and
refusable. An edge with no R, and servers on older releases, stay as today.
### How a stolen current key is bounded
A thief of `edge_key` cannot make a certificate, so it cannot move a server
that pins R; it forges grants only while it also answers at the edge's
address, as today. The operator certifies a new key with R the same day,
and each server with R refuses the stolen key from its next connection to
the real edge; servers without R are as today. In the introduction, the
one place the current key still speaks, a thief must answer at the address
nearly every day of 30, while the administrator is shown R's fingerprint and
where to check it, and can refuse.
### How a server that missed the rotation recovers
At its next connection the edge presents its newest key and certificate;
the server checks them against R and switches. Servers on older releases or
without R keep the old key until the operator retires it, then need `edge
trust` and a new claim, as today.
### What the operator types
Once, offline: `aether-edge root new --edge <name> <file>`, `aether-edge root
certify` for the current key; on the edge `aether-edge root install <cert>`;
publish R's fingerprint. One root per edge. Each rotation: `aether-edge key
new`; `root certify` offline; add the new key to each regional relay;
`aether-edge key install-cert <cert>`; restart; later, edge stopped, `aether-edge
key retire`. A leak: the same, the same day. With a root installed,
`aether-edge-update --rollback` refuses releases older than this design.
### The decision that is the owner's
Decided by the owner on 2026-12-03: each pick below, as written.
1. Shape R against shape K as approved (the current key names its successor,
servers switch after a wait). K: 9 PRs, no new key to keep; a leak still
means `edge trust` everywhere; a key thief can stall rotations, or move
servers by holding the address most of the wait. R: 7 PRs, servers move at
once, a leak answered the same day; but R is a new crown key: for a
self-hosted edge a stolen or lost R is recovered only by hand on every server,
owners claimed again; R never changes without a person per server. Pick R.
2. The project edge's R as a constant in the server binary: the owner first
creates R offline and keeps it passphrase-encrypted with one offline copy,
never on the edge host, brought out at each rotation. A later release can
replace it: that is how a stolen hosted R is recovered, for servers that
install the release. Pick yes.
3. Introduction for earlier self-hosted servers, on by default or opt-in?
Pick on: opt-in leaves nearly all without R; the thief it admits must already
be the edge for a month, in the administrator's view.
### What this does not do
A thief of R who answers at the edge's address moves every server pinning R
for good. Servers that never install the release keep today's `edge trust`.
It changes nothing else in `docs/edge.md` "What an attacker can do", and
rotates no host keys, device keys or TLS certificates.

## Part 2. Detail

Version 3 of the design. Two adversarial reviews of earlier versions
preceded it; their findings, labelled F1 to F10 and G1 to G7 below, are
not published, and what each changed is stated where it applies. Paths
under `internal/edge/` are written without that prefix.

### 2.0 The second review, checked and applied

- G1, checked: true of v2. First use pins the key Ready presents
  (`agent/session.go:333`, `State.pinFirst`), trusted on first use as
  `docs/edge.md` says. The signature the server checks with that key
  (`session.go:339`, `VerifyNotices`; message in `proto/notice.go:126`
  `noticesMessage`) covers the server id, the dialed origin, the server's
  nonce and the notices, so it does not cover a root field v2 added to
  Ready. A proxy relaying the real edge at a new server's first connection
  could have named its own R' beside the real K, since a v2 `RootCert`
  carries no signature by K. Fixed as proposed (2.4, 2.7): first use pins R only
  with a `RootIntro` naming R signed by the presented K; the binary
  constant wins for listed keys; the edge flags a hello naming another
  root; `edge status` shows `edge root SHA256:<R>`; "First start and
  checks" step 2 publishes R's fingerprint beside the key's.
- G2, checked: true of v2's design (2.5 `Hello.Seq` unsigned, 2.8
  `install-cert` compared against it); no code exists yet. Fixed:
  `Hello.Cert` carries the certificate the server holds; the edge counts
  only certificates that verify under its own R for its own edge name, so
  a server can report only a number R really issued.
- G3: applied (2.9). Days are 24-hour spans of accumulated monotonic time;
  the edge re-sends the intro in the session once per such day; any
  enrollment or in-session check of a day without it makes the day
  absent, and absent wins.
- G4: applied. `root new --edge <name>` fixes the edge's name; every
  certificate and intro carries it, the server stores it with R and
  refuses another. One root per edge.
- G5: applied with one correction. `scripts/edge-update.sh` `rollback()`
  (around line 696) already refuses a previous release below protocol 6
  while address pairs exist; the same function gains: refuse a previous
  release whose `version --json` reports protocol below 8 while
  `edge_key.next` or `edge_root.json` exists. The automatic rollback after
  a failed update returns to the release that ran before that update, which
  already ran with these files, so it needs no guard; an automatic
  rollback reaches a protocol-7 release only when the failed update was
  itself from 7, before any root could be installed.
- G6: applied. For a pinned key in the binary's list, the constant
  replaces a stored root whose source is `release` or `first-use`; never
  one the administrator set by hand (`by-hand`) or that completed an
  introduction (the edge is not the project's then). Self-hosted: a stolen
  or lost R is recovered only by hand on every server (`edge trust`, `edge
  root trust`, owner claimed again); R cannot be changed without a person
  per server.
- G7: applied. `edge trust` sets the stored number to that of the
  certificate of the key it pins (0 when it has none from the stored root,
  which also clears the root).
- Also from the second review: R is refused when it equals any key the
  server ever pinned, at first use as well as at intro.
- Introduction default: on. Opt-in would leave nearly every earlier
  self-hosted server without R, so those fleets keep `edge trust` by hand
  for every rotation, which is the cost step 4 exists to remove. With G3 a
  thief must be the endpoint of every enrollment and daily check on all but
  two days of 30 while the notice shows; that thief already is the edge for
  that month. The administrator can refuse, and `edge root trust` ends it
  early either way. The edge serves an intro only once its operator ran
  `root install`, so an edge with no R exposes its servers only to a thief
  who holds both its key and its address for that month.

### 2.1 Facts this rests on (origin/main 3d6f036ad)

- One key `edge_key` (`service/key.go` `loadKey`); signing sites
  `relay/connect.go` (`SignGrant`, `SignRegionalPass` both sides),
  `service/universal.go` (`SignConnectorAssertion`), `relay/relay.go`
  `signNotices`; `Ready.EdgeKey` from `relay/control.go`; first-use pin in
  `agent/session.go` via `State.pinFirst` (`agent/state.go`); verification
  in `agent/relay.go` and `internal/sshd/connector.go` under the pinned
  key; `Ready.NoticesSignature` over the server's nonce is what this design
  uses as proof that the edge holds the key; one-key regional relays
  (`cmd/aether-edge/relay.go`, `regional/regional.go`,
  `proto/api.go` `RegionalInfo.Check`); clients never check edge
  signatures; protocol 7, `MinVersion` 1 (`proto/edgeproto.go`).
- What a server keeps per pin and must carry: owner
  (`keys/sha256-<fp>/owner.json`) and edge state (`edge_state.json`) are
  copied; notices are not (bound to the pin file, re-sent each Ready);
  `claim.json`, `status.json`, `access_policy.json` are top level and stay.
  Members, devices, approvals and connector tokens are not keyed by the
  edge key.

### 2.2 The release channel claim, checked

A review proposed carrying the project edge's R in the release-signed
manifest servers already verify. Checked:

- True that servers verify one: `internal/selfupdate/manifest.go`
  `VerifyManifest` checks an ed25519 signature over `aether-release.json`
  against keys built into the binary (`internal/selfupdate/keys.go`:
  `releaseKeys`, and `nightlyKeys` valid only for a manifest whose signed
  channel is nightly). Unknown manifest keys pass (`canonicalKeys`), so a
  field could be added. `docs/security.md` "Release signing": the seed is
  the secret `AETHER_RELEASE_SIGNING_KEY` in the `release` GitHub
  environment; nightlies use `AETHER_NIGHTLY_SIGNING_KEY`
  (`.github/workflows/release-build.yml`).
- Not true for every server: a server with `AETHER_NO_UPDATE_CHECK=1`
  fetches no manifest (`docs/install.md`), and a server reads a manifest
  only when checking or applying an update.
- Better, same trust: put the project edge's R in the server binary, in
  `internal/edge/agent` as a constant beside `DefaultURL`, with the
  fingerprints of that edge's signing keys it applies to. Any server that
  runs a release containing it has it, however it was installed, and every
  server must install such a release anyway to understand certificates.
  It applies only to a server whose pinned key is one of those listed, so
  no self-hosted edge's servers are touched.
- Trust it adds: whoever can produce a release the server runs (the release
  pipeline and its signing key, or the nightly key for nightly hosts) can
  name the project edge's root for those servers. They can already ship
  those servers any code, so no new power; it is a new use of that power,
  and the docs must say so. It needs the hosted R made, and the current
  hosted key certified, before the release that embeds it.

### 2.3 Shapes compared

| | Shape R (recommended) | Shape K (approved words, corrected) |
| --- | --- | --- |
| Planned rotation | One offline `root certify`; servers switch at once | `key rotate`; servers switch after the wait and re-assertion (2.9) |
| Leak of the online key | Certify a new key the same day; servers refuse the old at their next real connection | Nothing; `edge trust` on every server, as today |
| Thief of the online key | Cannot move any server | Can arm or freeze servers; bounded by wait, re-assertion, expiry, notices, refusal |
| Straggler | Newest key in one step | Chain to head in one step, one wait, proof for the head only (F2) |
| Restore, standby | Cannot equivocate: no edge mints certificates | Must refuse to mint over a number servers report (F7) |
| Operator | An offline key file and a ceremony per rotation | Nothing offline; must keep the edge serving statements on most days for the wait |
| Administrators | Nothing (or `edge root trust`) | Notices, out-of-band check, `accept <fp>`/`refuse` on doubt |
| Existing self-hosted servers | One introduction of R on K1's word, slow | Every rotation on K1's word |
| Pull requests | 7 | 9 |

### 2.4 Signed objects (new file `internal/edge/proto/root.go`)

Protocol `VersionRoot = 8` (`edgeproto.Version` 8, `MinVersion` 1).

```go
const (
	rootCertContext  = "aether-edge-root-cert-v1\x00"  // signed by R
	rootIntroContext = "aether-edge-root-intro-v1\x00" // signed by the signing key
)

// RootCert: R certifies Key as signing key number Seq of the edge Edge.
type RootCert struct {
	Edge     string            `json:"edge"`      // fixed by `root new --edge`, G4
	Root     ed25519.PublicKey `json:"root"`
	Seq      uint64            `json:"seq"`       // 1 for the first key
	Key      ed25519.PublicKey `json:"key"`
	IssuedAt time.Time         `json:"issued_at"` // display only
}

// RootIntro: signing key Key says the root of edge Edge is Root. Required
// with the certificate at first use (G1) and for the introduction (2.9).
type RootIntro struct {
	Edge     string            `json:"edge"`
	Key      ed25519.PublicKey `json:"key"`
	Root     ed25519.PublicKey `json:"root"`
	IssuedAt time.Time         `json:"issued_at"` // display only
}
```

Both encoded as `signPayload` does (base64url payload "." signature), each
at most `MaxGrantSize`. `Edge` is a short name the operator gives at `root
new` (letters, digits, dots and dashes, at most 64 bytes), never an origin,
which `edge move` changes. `VerifyRootCert(root, edge, signed)` refuses:
another root or edge name, `Key == Root`, small-order `Key` or `Root` (the
check `parseRelayOptions` uses), `Seq == 0`. `VerifyRootIntro(key, signed,
cert)` requires the intro signed by `key`, `Root` different from every key
the server ever pinned, and a `RootCert` from that `Root` for `key` with the
same `Edge` (so R consented and both name the same edge).

Domain separation: the two contexts are prefix-free against
`aether-edge-grant-v1\x00`, `-regional-pass-v1\x00`,
`-connector-assertion-v1\x00`, `-notices-v1\x00` and the host key's
`aether-edge-enroll-v1\x00`; no claim object is signed by an edge key
(`proto/claim.go`). R signs nothing but certificates, and a certificate
with `Key == Root` is refused, so R is never a grant key. Tests sign each
existing object and check none verifies as a certificate or intro, and the
reverse.

### 2.5 Wire

- `Ready.Root ed25519.PublicKey`, `Ready.Cert string` (the certificate of
  `Ready.EdgeKey`), `Ready.Intro string` (the edge's `RootIntro` for the
  key it presents, when it holds one). Older servers ignore them
  (`DecodeControl` uses `json.Unmarshal`).
- `Hello.Cert string`: the R-signed certificate of the key the server
  pins, empty if it has none (G2: no bare number). `Hello.IntroRoot`:
  fingerprint of an intro in progress. The edge verifies `Hello.Cert`
  under its own R and edge name; one that does not verify, or names
  another root, is counted as "foreign root" in `key status` (G1) and gets
  no newer certificate. A server can only report a number R issued; a
  missing or foreign certificate costs only that server.
- Control message `root_intro` (edge to server, protocol 8): the same
  signed `RootIntro`, sent in the session once per 24 hours of the
  session's life (G3).
- Edge choice (`relay/control.go` and the four signing sites): a hello
  whose `Cert` verifies under the edge's R gets the newest certified key;
  any other hello, including protocol < 8, gets the key in `edge_key` (the
  one old servers pin) until it is retired. The control registry records the key
  per server; grants, both regional passes, assertions and notices for that
  server use it.
- `GET /v1/edge` (`service/api.go` `apiEdgeInfo`, F6): `key` and
  `fingerprint` stay the `edge_key` key until it is retired; new `next`,
  `next_cert`, `root`, `root_fingerprint`, `edge_name`. `edge trust`
  on any server version keeps pinning a key the edge serves it; the updater's
  fingerprint check (`scripts/edge-update.sh`) needs no change, because
  `key` changes only at `key retire`, which runs with the edge stopped.
- `RegionalInfo.Fingerprints []string` beside `Fingerprint`; regional
  `--public-key` takes up to two comma-separated keys; `RegionalInfo.Check`
  takes the key a connection is signed with (2.8).

### 2.6 Storage

Edge data directory:
- `edge_key`: the key old servers pin; `edge_key.next`: the newer
  certified key during an overlap, mode 0600.
- `edge_root.json`: R's public key, the certificates of the held keys, the
  intro. Public, but lost means servers get no certificate: backed up with
  the key.
- `serve` refuses to start when the data directory holds `edge_root_key`,
  the name `root new` writes (as `relay` refuses `edge.db`). It cannot
  detect a renamed copy; the docs say never copy it to the host.
- `backup --with-key` writes `<file>.key`, `<file>.next.key`,
  `<file>.root.json`; `restore --key` takes `--next-key`, `--root`, under
  the lock that pairs key and database. No `edge.db` change, so
  `store_schema` and `store_compat_floor` stay; `upgrade.json` gets
  `protocol.version` 8 only.
- `scripts/edge-update.sh` `rollback()`: refuse a previous release below
  protocol 8 while `edge_key.next` or `edge_root.json` exists (G5), beside
  the protocol-6 address-pair check there.
- `aether-edge root new --edge <name> <file>` writes `<file>`, R's private
  key in OpenSSH format encrypted by the command itself with a passphrase
  it reads twice from the terminal without echo (`golang.org/x/term`),
  through `ssh.MarshalPrivateKeyWithPassphrase` (bcrypt KDF, aes256-ctr),
  already in the `golang.org/x/crypto` the repository uses; it refuses an
  empty passphrase, an existing file and a non-terminal input, and writes
  mode 0600. It also writes `<file>.json` (public: edge name, R's public
  key, numbers issued) and prints R's public key and fingerprint.
  `root certify --root <file> <public key>` asks for the passphrase,
  takes the next number from `<file>.json`, refuses to issue one twice,
  and writes the certificate. The owner may wrap the file further with a
  tool of his choice; the command does not rely on it.

Server (`internal/edge/agent/state.go`), new top-level `root.json`:
`{"edge": "<name>", "root": "<b64>", "source":
"first-use|release|by-hand|introduced", "seq": <n>, "cert": "<signed>",
"retired": ["SHA256:..."], "pinned_ever": ["SHA256:..."], "intro": {...}}`.
New methods `State.Root()`, `State.pinRoot(edge, root, source)`,
`State.succeed(next pin, cert)` (carries owner and edge state as 2.1
lists, keyed on `cert.Seq`),
and for the intro `recordIntro`, `refuseIntro`, `acceptIntro`.
`State.Pin` (`edge trust`) sets `seq` and `cert` to the certificate of the
key it pins when one from the stored root and edge is at hand, else clears
the root (G7).
- The binary's project-edge entry (`internal/edge/agent`, beside
  `DefaultURL`): edge name, R, and the fingerprints of the project's
  signing keys it applies to. At start, for a pinned key in that list, it
  replaces a stored root whose source is `release` or `first-use` and
  differs from the constant (G6); `by-hand` and `introduced` stay.

### 2.7 Server state machine

```
Unpinned --K in the binary's list--> Pinned(K, R_project, source release)
                                                        [the constant wins over Ready, G1]
Unpinned --Ready.EdgeKey K, Ready.Intro signed by K naming R and edge E,
          Ready.Cert(R, E, m, K) valid, notices proof-->
          Pinned(K, R, E, seq m, source first-use)     [a relay cannot sign as K, G1]
Unpinned --no Root, or intro or cert missing or invalid--> Pinned(K, no root) [as today]
Pinned(K, R, first-use or release) --K in the list, constant differs--> Pinned(K, R_project, release) [G6]
Pinned(K, no root) --K in the binary's project-edge list--> Pinned(K, R_project, source release)
Pinned(K, no root) --`edge root trust`, admin typed yes--> Pinned(K, R, by-hand)
Pinned(K, no root) --valid Ready.Intro--> Introducing(R, 2.9)
Pinned(K, R, m) --Ready.EdgeKey K2, cert(R, E, m2 > m), NoticesSignature under K2 for this
                  server, origin and nonce--> succeed: Pinned(K2, R, m2), K retired;
                  owner and edge state carried; log info naming both fingerprints and m2
Pinned(K, R, m) --Ready.EdgeKey K' without a valid newer cert--> refused:
                  "edge key changed: pinned SHA256:<K> (certificate <m> from root SHA256:<R>);
                   the edge presents SHA256:<K'> with <no certificate | certificate <m'>, not newer>"
Pinned(K, R, m) --Ready.EdgeKey K, Ready.Cert for K with seq != m--> refused (another root
                  numbering, or a replay)
any --`edge trust`--> as today; seq set to the pinned key's certificate (G7, 2.6)
```

`edge status` gains `edge root  SHA256:<R> (edge <E>, <source>)` and
`certificate  <m>`; `docs/edge.md` "First start and checks" step 2 has the
operator publish R's fingerprint beside the key's.

Revocation is by number: once a server holds `m2`, every key certified
below `m2` is refused. A server that missed rotations jumps to the newest
in one step (F2). The edge presents the newest key only to servers whose
hello names its R; it cannot present a stale one to them without losing
them, so a stolen older key keeps working only against servers that have
not yet seen the newer certificate.

### 2.8 Rotation, overlap and relays

| Who | Two keys | For how long |
| --- | --- | --- |
| Edge | holds `edge_key` (K1) and `edge_key.next` (K2) | from `key install-cert` to `key retire` |
| Regional relays | verify passes under K1 or K2 | K2 added before `key install-cert`; K1 removed before `key retire` |
| Servers with R | never: switch at once | n/a |
| Servers without R or below 8 | K1 only | until retire, then `edge trust` |
| Clients | nothing | n/a |

- `key install-cert` refuses unless the certificate verifies under the
  edge's R and edge name, certifies `edge_key.next`, and its number is above
  both the numbers it holds and the highest number among the certificates
  servers sent in `Hello.Cert` since start that verify under the edge's R
  (F7, G2: a server can report only what R issued, so no anonymous server
  can block a rotation; the check catches the operator's own restore or
  standby mistakes). It probes every
  origin in `--regional-relays` and refuses while one does not list K2.
- `key retire` runs with the edge stopped (so `/v1/edge` `key` changes only
  at a start the operator makes, never under the updater). It probes every
  relay's `GET /v1/relay` and refuses while one still lists K1 or does not
  answer, naming the relay and `AETHER_EDGE_PUBLIC_KEY=<K2>` (F9, fails
  closed); then moves `edge_key.next` to `edge_key` and deletes K1. After
  start, the edge's probe marks a relay that lists a retired key down with
  `lists retired key SHA256:<fp>` in `relays list` and `key status`, so it
  carries nothing for the edge. A relay operator who never removes K1 still
  verifies passes forged with K1; only that operator can stop it.
- A leak: the same commands, then `key retire` the same day; servers below 8
  or without R need `edge trust` after it.

### 2.9 Introducing R to existing self-hosted servers (the only use of K1's word)

Recommended: both ways, automatic on by default. By hand,
`sudo cloudfield-server edge root trust` fetches `/v1/edge`, shows
`root_fingerprint`, asks for `yes` (one person per server, once, no owner
loss). Automatically, because otherwise most such servers never learn R and
stay on today's `edge trust` for ever; the bound below makes it cost a thief
a sustained hold of the address, which already gives them the edge.

Rules (F1, F3, F4, F5, F8, G3):
- A day is a 24-hour span of persisted accumulated monotonic time (sum of
  `CLOCK_BOOTTIME` deltas written with each heartbeat), counted from the
  first valid intro; the wall clock is not an input, so stepping it does
  nothing. A reboot loses at most the delta since the last heartbeat,
  which only delays.
- Each day is present or absent. It is absent if any enrollment in it came
  without the intro, or if the server was connected during it and no
  `root_intro` message arrived in that session within it; it is present if
  at least one enrollment or `root_intro` in it carried the intro and
  nothing made it absent. Absent wins. A day with neither is not counted.
- Completes when 30 days have elapsed, at least 20 are present, and the
  completing enrollment carries the intro.
- Expires, with a warning, at the third absent day.
- A second intro naming another R: conflict; automatic completion stops;
  the administrator picks with `edge root trust SHA256:<R>`, shown both
  fingerprints. A conflict whose other side the edge stops serving expires
  by the rule above.
- Log, `edge status` row and Needs you entry name R's fingerprint, never
  the signing key's, and where to check it: "compare SHA256:<R> with the
  root fingerprint your edge's operator publishes, not with the edge
  itself; if it differs run `sudo cloudfield-server edge root refuse` and
  tell the operator". `refuse` is reversible by `edge root trust <fp>`.
- Refused when `Root` equals any key the server ever pinned.
- Hello reports the intro in progress (`Hello.IntroRoot`), so the real
  edge flags one it did not serve in `key status`; a thief on the edge host
  suppresses this.
- The edge serves an intro only after its operator ran `root install`; an
  edge with no R serves none.

### 2.10 Threat table

"Address" means answering TLS at the edge's relay origin: DNS or BGP
hijack with a certificate, a CDN or proxy in front, or the host. What a
compromised edge can do today is in `docs/edge.md` "What an attacker can
do"; this design changes none of it except as the table says.

| Attacker | Today | Shape R |
| --- | --- | --- |
| Online key only | Nothing: grants need the address | Same |
| Online key + address | Forge grants while held | Same while held, and only to servers that have not seen a newer certificate. Cannot move a server. Against self-hosted servers without R: may start an intro of its own R'; must be the endpoint of every enrollment and daily check on all but two of 30 monotonic days, visible, refusable, conflicts with the real intro |
| Address only, at a new server's first connection (proxy relaying the real edge) | The key is trusted on first use (`docs/edge.md`) | Cannot pin its own root: the intro must be signed by the real K (G1). Can strip the root: the server pins K alone, as today; the constant or intro fills it later |
| Any enrolled server (anonymous) | n/a | Sends a foreign or bogus `Hello.Cert`: counted for itself only, blocks nothing (G2) |
| R only | n/a | Nothing without the address |
| R + address | n/a | Certifies its own key with a higher number: every R-pinning server it reaches moves for good. Project edge: a release with a new constant re-roots servers that install it (G6). Self-hosted: `edge trust` and `edge root trust` by hand on every server, owner claimed again. The crown key |
| A second edge sharing R | n/a | Refused: certificates name the edge (G4); docs require one R per edge |
| Edge release rolled back below 8 | n/a | `--rollback` refuses while a root or next key is installed (G5) |
| Edge host (both online keys, no R) | Full impersonation while held | Same while held; cannot move servers; operator certifies a new key with R |
| Network attacker without keys | Deny service | Same; replays of old certificates are refused by number; withholding delays a server's switch |
| Malicious regional relay | Drop, delay, metadata | Same; lying about its keys only breaks its routing |
| Old edge backup restored by the operator | Same key | Servers that saw a newer certificate refuse the old key (availability); restore `edge_root.json` and `.next.key` too |
| Old backup stolen (retired key) | Is the live key | Retired key: only servers that never saw the newer certificate (below 8, without R) |
| Release pipeline or signing key | Ships code to updating servers | Also names the project edge's root, through the same release |

### 2.11 Pull requests (7)

Nothing accepts a certificate or intro before its verifier and tests are
in; R pin-on-first-use ships in the first server release that understands
certificates; relays take two keys on every relay before the first
`key install-cert`; nothing emits certificates before servers verify them.

1. `feat(edgeproto)`: `root.go` (`RootCert`, `RootIntro` with `Edge`, the
   `root_intro` message), verify functions, golden vectors in
   `proto/testdata`. Failing-first tests: cert under another root or edge
   name; `Key == Root`; small-order keys; `Seq` 0; a grant, pass,
   assertion and notices signature presented as a cert or intro, and the
   reverse; intro without R's cert for the key; intro and cert naming
   different edges.
2. `feat(regional)`: two keys, `RegionalInfo.Fingerprints`, per-key `Check`,
   retired-key flag in the probe. Tests: pass under the second key; third
   refused; old edge reading new info.
3. `feat(edgeagent)`: server `root.json`; first-use pin of R only with the
   intro signed by the presented key and the certificate (G1); switch at
   once with the notices proof and carry-over; refusal by number and edge
   name; `Hello.Cert`; `edge status` root rows; `edge root trust`; `edge
   trust` setting the number (G7). Failing-first tests (edgetest fake
   edge): a relay swapping `Ready.Root`/`Cert` for its own R' with the real
   K and notices signature pins no root; first use with a valid intro pins
   R; newer cert switches and keeps the owner; equal or lower number,
   other edge name refused; cert without possession proof does not switch;
   straggler two rotations behind jumps to head; `edge trust` to K1 during
   overlap then K2 again works; concurrent `edge move` stops.
4. `feat(edge)`: key ring, `edge_root.json`, Ready fields, `Hello.Cert`
   verification and foreign-root count, per-server key choice at all
   signing sites, `/v1/edge` fields, `root new|certify|install`, `key
   new|install-cert|retire|status`, refusals of 2.8, `serve` refusing
   `edge_root_key`, backup and restore, the updater's rollback guard (G5),
   `upgrade.json` protocol 8; `TestEdgeUpgrade` gains a rotation across an
   update and a refused rollback below 8. Failing-first test: a server
   sending a `Hello.Cert` with a huge number under another root does not
   block `install-cert` (G2). Split into edge protocol and commands if over
   400 lines.
5. `feat(edgeagent)`: the project edge's entry in the binary (after the
   owner makes R and certifies the hosted key). Tests: listed key pins R;
   another key does not; a stored `first-use` or `release` root that
   differs is replaced; a `by-hand` one is not (G6).
6. `feat(edgeagent)` + `feat(edge)`: the intro of 2.9, edge serving it in
   Ready and as `root_intro` daily, `edge root refuse`, alarms in `key
   status`. Security pass. Tests: wall clock stepped forward 20 times in
   one afternoon completes nothing; 19 present days do not complete; a day
   with one present and one absent enrollment is absent; a connected day
   without `root_intro` is absent; third absent day expires; second R
   conflicts; R equal to a pinned key refused.
7. `feat(dashboard)`: Needs you entry and Remote access rows for the intro
   and for the root, with design review.

### 2.12 Shape K, corrected, for comparison

What "servers accept a successor signing key that the current key signed"
needs to survive the reviews:
- Chain to the head in one step, one wait from the first unapplied entry,
  possession proof for the head key only (F2).
- Wait counted in wall and accumulated monotonic time, no future
  `first_seen` (F5); completes only if the edge kept serving the statement on
  most days of the wait and on the switch enrollment; an unconfirmed
  pending expires after 3 absent days (F1).
- Conflict: the administrator picks by fingerprint, `edge successor accept
  SHA256:<fp>`, owner carried; a side the edge stops serving expires (F3).
- Notices name the out-of-band source; `refuse` reversible (F8).
- `/v1/edge` `key` unchanged until retire, `next` beside it (F6).
- `key rotate` refuses over a number servers report; restore pairs the
  statements file with the keys (F7).
- Retire checks relays, fails closed (F9).
- An R pinned on K1's word takes the slow path and its own alarm text;
  R pin-on-first-use ships with the first server release (F4).
Cost: about 9 pull requests; bounds a planned rotation well; a leak still
needs `edge trust` everywhere; a K1 thief can freeze rotations and, holding
the address on most days for the wait, move servers. Operators: no offline
key. Administrators: a notice to check on every rotation.

### 2.13 Docs to change

- `docs/edge.md`: "Checking the connection" (refusal texts by number,
  root rows); "What an attacker can do" (add the root key);
  "Backup and recovery" (the key now rotates; new files; R offline, never on
  the host); "Regional relays" (two keys, order); "Upgrades" (`key retire`
  with the edge stopped); "First start and checks" (making R, one per edge, and publishing its
  fingerprint beside the key's in step 2); "Automatic updates" (the
  rollback refusal below 8); "Operator
  commands" (`root` and `key` commands; they are the exception to "None
  grants anything"); new "Rotating the signing key" and "When the signing
  key leaks".
- `docs/security.md`: "Edge remote access" pin bullet; "Release signing":
  the release also names the project edge's root.
- `docs/testing.md` "Edge upgrade qualification": the rotation step.
- `docs/edge-retire.md`: `edge move` stops if the pin changes while it runs.

### 2.14 What the security pass should press on

- That `Ready.EdgeKey` is trusted only through first use or a valid newer
  certificate with the possession proof; `/v1/edge` stays untrusted except
  in `edge trust`/`edge root trust` after a person's `yes`.
- First use pins R only with an intro signed by the presented K (G1): is
  there any path where a root from Ready is stored without it, including
  `edge trust` and the constant?
- The edge name: chosen by the operator, not secret; check it is compared
  everywhere a certificate or intro is verified.
- `Hello.Cert` counting (G2) and the foreign-root count: a flood of
  bogus hellos must cost the edge bounded work (one signature check each,
  after the enrollment signature).
- The binary's project-edge list: binding by pinned key, not by URL; a
  self-built binary can name any root, as it can run any code.
- The intro rules: day counting, monotonic persistence across reboots and
  restores of the server's data directory, expiry, conflict.
- Seq: uint64 with no jump bound; a thief of R can choose any number. Is a
  bound worth it (it does not help once R is stolen)?
- `key retire` refusals and the relay probe when a relay is unreachable.
- Hello fields are unsigned: confirm each only costs availability.

### 2.15 What in the reviews is not taken, and why

- F10, R in the release manifest: replaced by a constant in the server
  binary, same trust, reaches servers with `AETHER_NO_UPDATE_CHECK=1`, no
  fetch.
- F10, dropping the possession proof: not taken, because it costs nothing
  (notices are already signed per nonce) and stops a replayed certificate
  from moving a server to a key no reachable edge holds (availability).
- F10, a `not_before` in the certificate: no clock input is needed;
  ordering is by number.
- F7's restore refusal from server reports: under R a restored edge cannot
  mint, so the refusal moves to `key install-cert`.
- F1's present-on-most-days rule for shape K: applied to the intro as 20
  of 30, since the intro is one-time and slower is cheap.
- G5's automatic rollback case: the rollback after a failed update returns
  to the release that ran before that update, which already ran with the
  root files, so only `--rollback` (`rollback()` in
  `scripts/edge-update.sh`) gets the guard (2.0).
- Everything else in the second review is taken as proposed.
