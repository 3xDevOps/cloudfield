# Servers accept a successor edge signing key

Step 4 of [the edge at scale](2026-12-03-edge-at-scale.md). Nothing here is
built. The design, its threat table and the checks behind it are in
[`research/2026-12-03-edge-at-scale/step4/design.md`](../../research/2026-12-03-edge-at-scale/step4/design.md).
Every command below marked "not built yet" is the design's; names may still
change in review.

## Today

An edge is the service that signs people in and relays SSH to servers
([`docs/edge.md`](../edge.md)). It signs grants, regional passes, connector
assertions and notices with one Ed25519 key, `edge_key` in its data
directory. A server pins that key on its first connection and refuses any
other with `edge key changed` until its administrator runs `sudo
cloudfield-server edge trust`. The server's owner is stored per pinned key,
so after `edge trust` the server is ownerless until it is claimed again.
Replacing the key, planned or after a leak, therefore needs a person at
every server.

## Terms

| Term | Meaning |
| --- | --- |
| Signing key | The edge's online key, `edge_key`, as today |
| Root key (R) | A new Ed25519 key that stays offline. It signs only certificates |
| Certificate | R's signed statement "for edge E, signing key K is number m" |
| Edge name | The name E an operator gives R when creating it, fixed in every certificate. One R per edge |
| Introduction | The signing key's signed statement "my root is R", which servers that predate this change can learn R from |

## What a server accepts, and from whom

Only R speaks for a new signing key; a signing key never names its
successor. A server that holds R switches to a new key at once when the
edge presents it with a certificate that verifies under that R for that
edge name, its number is higher than the one the server holds, and the
edge proves on the same connection that it holds the new key. The server
keeps its owner and refuses every lower number for good. A server that
missed several rotations goes straight to the newest key.

A server learns R in one of four ways:

| Server | How it gets R |
| --- | --- |
| On the project's edge (`https://edge.cloudfield.ai`) | R is a constant in the server binary, applied only while the pinned key is one the binary lists for that edge |
| New, on any edge with a root | At first connection, only if the presented signing key signs an introduction naming R and R certifies that key |
| Earlier, on a self-hosted edge | By hand, `sudo cloudfield-server edge root trust` (not built yet), or by the 30-day introduction below |
| On a release before this change, or on an edge with no root | Never; `edge trust` by hand, as today |

`sudo cloudfield-server edge status` shows R's fingerprint and the
certificate number. The edge's operator publishes R's fingerprint beside the
signing key's, where administrators already compare it.

## How a stolen signing key is bounded

A thief of `edge_key` cannot make a certificate, so it cannot move a server
that holds R. The operator certifies a new key with R the same day, and
each server with R refuses the stolen key from its next connection to the
real edge. Servers without R are as today. The one place the signing key
still speaks for R is the introduction, and there a thief must answer at
the edge's address on nearly every day of 30 while the administrator is
shown R's fingerprint and can refuse.

A thief of R who also answers at the edge's address can move every server
that holds R, for good. R is the new crown key. For the project's edge, a
later server release with a new constant recovers the servers that install
it. For a self-hosted edge, a stolen or lost R is recovered only by hand on
every server: `edge trust`, `edge root trust`, owner claimed again.

## How a server that missed a rotation recovers

At its next connection the edge presents its newest key and certificate;
the server checks them against R and switches. The edge keeps serving the
old key to servers without R until the operator retires it; those servers
then need `edge trust` and a new claim, as today.

## The introduction for earlier self-hosted servers

On by default. An edge whose operator installed a root sends an
introduction with every enrollment and once a day in the session. The
server counts days of its own monotonic clock, so changing the wall clock
does nothing. A day is absent when an enrollment in it came without the
introduction, or the server was connected and the daily message did not
come. The server takes R when
30 days have passed and at least 20 carried the introduction, and drops it
at the third absent day. During those days `edge status`, the
log and the dashboard's Needs you list name R's fingerprint and say to
compare it with the one the operator publishes. `sudo cloudfield-server
edge root refuse` (not built yet) ends it; `edge root trust` takes R at
once. An R equal to any key the server ever pinned is refused, and a
second introduction naming another R stops the count until the
administrator picks one.

## What the operator types

All of these are not built yet. `<edge name>` and file names are the
operator's choice.

Once, on an offline machine, then on the edge:

```sh
aether-edge root new --edge <edge name> edge_root_key      # asks a passphrase twice; writes edge_root_key and edge_root_key.json
aether-edge root certify --root edge_root_key <signing key> # certificate number 1 for the current key
sudo -u aether-edge aether-edge root install <certificate>  # on the edge
```

Publish R's `SHA256:` fingerprint. `aether-edge serve` refuses to start
while `edge_root_key` is in its data directory.

Each rotation, and the same steps the same day after a leak:

```sh
sudo -u aether-edge aether-edge key new                     # on the edge: writes edge_key.next; /v1/edge shows it as next
aether-edge root certify --root edge_root_key <new key>     # offline
# on each regional relay: add the new key to AETHER_EDGE_PUBLIC_KEY (up to two, comma-separated), restart it
sudo -u aether-edge aether-edge key install-cert <certificate>
sudo systemctl restart aether-edge
sudo -u aether-edge aether-edge key status                  # foreign roots, relays listing a retired key
# later: remove the old key from each relay, then, with the edge stopped:
sudo -u aether-edge aether-edge key retire
```

`key install-cert` refuses while a relay in `--regional-relays` does not
list the new key; `key retire` refuses while a relay still lists the old
one or does not answer. `aether-edge backup --with-key` also copies the
new files, and `aether-edge-update --rollback` refuses a release older than
this change while a root is installed.

A server administrator types nothing on the project's edge. On a
self-hosted edge, at most:

```sh
sudo cloudfield-server edge root trust     # shows R's fingerprint from the edge, asks for yes
sudo cloudfield-server edge root refuse    # refuses an introduction in progress
```

## Decisions

Taken by the owner on 2026-12-03.

1. **Shape: R certifies each signing key.** The alternative, the current
   key naming its successor with servers switching after a wait (the
   approved wording of step 4), cannot answer a leak without `edge trust`
   everywhere and lets a key thief stall rotations. R costs an offline key
   and a ceremony per rotation. **Decided: R.**
2. **The project edge's R is a constant in the server binary.** The owner
   creates R offline, keeps it passphrase-encrypted with one offline copy,
   never on the edge host, and brings it out at each rotation. Whoever can
   publish a server release can already ship servers any code; the
   constant is a new use of that power, and `docs/security.md` will say
   so. **Decided: yes.**
3. **The introduction for earlier self-hosted servers is on by default,**
   shown to the administrator and refusable. Opt-in would leave nearly all
   of them on `edge trust` for every rotation. **Decided: on.**

## Pull requests

Seven, in this order: nothing accepts a certificate before its verifier
and tests merge; regional relays take two keys before the first `key
install-cert`; nothing emits certificates before servers verify them.
Step 4 of the parent plan estimated 2 to 3 for the shape decision 1
replaced.

| # | Ships |
| --- | --- |
| 1 | `feat(edgeproto)`: the certificate and introduction formats, their verifiers and golden vectors, edge protocol 8. Tests that no existing signed object verifies as either, and the reverse |
| 2 | `feat(regional)`: regional relays that verify under up to two keys and report both; the edge marks a relay that lists a retired key |
| 3 | `feat(edgeagent)`: the server side. R pinned on first use only with a valid introduction; switch at once with the possession proof, owner carried; refusal by number and edge name; `edge status` rows; `edge root trust`; `edge trust` setting the number |
| 4 | `feat(edge)`: the edge side. Two keys, `root new`, `root certify`, `root install`, `key new`, `key install-cert`, `key retire`, `key status`, the newest key per server, `/v1/edge` fields, backup and restore of the new files, the updater's rollback refusal, `TestEdgeUpgrade` with a rotation. Split in two if over 400 lines |
| 5 | `feat(edgeagent)`: the project edge's R as a constant in the server binary. Cannot merge before the owner has created R and certified the hosted key |
| 6 | `feat(edgeagent)` and `feat(edge)`: the 30-day introduction and `edge root refuse` |
| 7 | `feat(dashboard)`: the Needs you entry and Remote access rows for the root and the introduction |

Gates for every one of them, beyond the merge gate in `CLAUDE.md`: each
changes what a server trusts, so each gets a security pass by a fresh
reviewer on the change, and a second on the fix round. Number 7 also gets
the design review. The docs each changes ship in the same pull request; the
design's section 2.13 lists them.

## What waits on the owner

Before pull request 5 can merge: create R offline, certify the hosted
edge's current signing key, and hand back R's public key, the edge name and
the certificate. Once pull request 4 is released on the hosted edge:
install the certificate there and publish R's fingerprint. The steps are in
[`owner-root-key-steps.md`](../../research/2026-12-03-edge-at-scale/step4/owner-root-key-steps.md).
Pull requests 1 to 4 and 6 to 7 do not wait.

## Not covered

Host keys, device keys and TLS certificates do not rotate here. Nothing
else in [What an attacker can
do](../edge.md#what-an-attacker-can-do) changes except what the design's
threat table states.
