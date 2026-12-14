# Servers accept a successor edge signing key

Step 4 of [the edge at scale](2026-12-03-edge-at-scale.md). Nothing here is
built. The
design, its threat table and the checks behind it are in
[`research/2026-12-03-edge-at-scale/step4/design.md`](../../research/2026-12-03-edge-at-scale/step4/design.md).

## Today

An edge is the service that signs people in and relays SSH to servers
([`docs/edge.md`](../../docs/edge.md)). It signs grants, regional passes, connector
assertions and notices with one Ed25519 key, `edge_key` in its data
directory. A server pins that key on its first connection and refuses any
other with `edge key changed` until its administrator runs `sudo
cloudfield-server edge trust`. The server's owner is stored per pinned key,
so after `edge trust` to a key it never pinned the server is ownerless until
it is claimed again. Replacing the key, planned or after a leak, therefore
needs a person at every server.

## Terms

| Term | Meaning |
| --- | --- |
| Signing key | The edge's online key, `edge_key`, as today |
| Root key (R) | A new Ed25519 key, created and used only on an offline machine. It signs only certificates |
| Certificate | R's signed statement "for edge E, signing key K is number m" |
| Edge name | The name E an operator gives R when creating it, fixed in every certificate. One R per edge |
| Introduction | The signing key's signed statement "my root is R", from which a server that already pinned the key without a root can learn R over 30 days |

## What a server accepts

Only R speaks for a new signing key. A server that holds R switches to a
new key at once when the edge presents it with a certificate from that R
for that edge, numbered above the one the server holds, and proves on the
same connection that it holds the key. The server keeps its owner and
refuses every lower number. A server that missed several rotations goes
straight to the newest key. Identical certificates are accepted again; a
different key at the same number is refused.

## How a server gets R

| Server | How |
| --- | --- |
| On the project's edge (`edge-url` `https://edge.cloudfield.ai` or `https://edge.onaether.dev`) | R is a constant in the server binary; the server takes it when the edge presents a certificate from it for the key the server pins. A server on any other edge never takes it |
| New, on a self-hosted edge with a root | At first connection, when the presented key signs an introduction naming R and R certifies that key |
| Earlier, on a self-hosted edge | `sudo cloudfield-server edge root trust`, or the 30-day introduction below |
| On a release before this change, or on an edge with no root | Never; `edge trust` by hand, as today |

`sudo cloudfield-server edge status` will show R's fingerprint and the
certificate number. The edge's operator publishes R's fingerprint beside
the signing key's.

## A stolen signing key

A thief of `edge_key` cannot make a certificate, so it moves no server that
holds R. Until the operator retires the key it can still do what
`docs/edge.md` lists for the signing key, including what needs no address:
connector assertions through the honest edge and regional passes on relays
that list it. The operator certifies a new key the same day; servers with R
refuse the stolen key from their next connection to the real edge, and
administrators review devices, members and connectors admitted since the
leak. A server that first connected while the thief also held the edge's
address may hold the thief's root; on the project's edge the constant
replaces it if the server reaches the real edge before the stolen key is
retired; otherwise `edge trust` and `edge root trust` do.

## A stolen or lost R

A thief of R who also answers at the edge's address moves every server
holding R. The project's R reaches only servers of the project's edge,
and a server release with a new R that names the old one revoked returns
every server that installs it to the real edge.
On a self-hosted edge, a stolen or lost R is recovered only by hand on every
server: `edge trust`, `edge root trust`, and a new claim unless the server
pinned that key before.

## The introduction

On by default, for servers that pinned the key before the edge had a root.
It counts days of the server's own monotonic clock, re-enrolls once a day
without dropping a connection, and takes R after 30 days on which the edge
presented the introduction; it ends at the third day on which an
enrollment did not. A day with no enrollment, such as one the server was
off, counts neither way. While it runs, `edge status`, the log
and the dashboard's Needs you list name R's fingerprint and say to compare
it with the one the operator publishes. `sudo cloudfield-server edge root
refuse` ends it and refuses every later one until `edge root trust`. No
release counts days before the release that shows them.

## What the operator types

Once (not built yet), on a machine kept offline for these steps, with the
edge's `/v1/edge` answer carried in as a file:

```sh
aether-edge root new --edge <edge name> <directory>           # writes <directory>/edge_root_key and edge_root_key.json
aether-edge root certify --root <directory> --info edge.json  # shows the key's fingerprint, asks yes; writes <directory>/certificate-1
```

On the edge, then publish R's `SHA256:` fingerprint. A systemd install
and a container install run edge commands differently; whoever runs the
edge knows which it has. The container forms assume
[`packaging/edge/compose.yaml`](../../packaging/edge/compose.yaml) in
`/opt/aether-edge`, with the data directory at `/opt/aether-edge/data`:

```sh
sudo -u aether-edge aether-edge root install certificate-1   # systemd
sudo install -m 0644 certificate-1 /opt/aether-edge/data/    # container
sudo docker exec aether-edge aether-edge root install /var/lib/aether-edge/certificate-1
```

`aether-edge serve` refuses to start while `edge_root_key` is in its data
directory.

Each rotation, and the same steps the same day after a leak (not built
yet). The offline step, the same for both:

```sh
aether-edge root certify --root <directory> --info edge.json  # with /v1/edge saved again after key new
```

On a systemd install:

```sh
sudo -u aether-edge aether-edge key new                       # writes edge_key.next
# root certify offline; on each regional relay add the new key to AETHER_EDGE_PUBLIC_KEY and restart it
sudo -u aether-edge aether-edge key install-cert certificate-<m>
sudo systemctl restart aether-edge
# later: remove the old key from each relay, then:
sudo systemctl stop aether-edge
sudo -u aether-edge aether-edge key retire
sudo systemctl start aether-edge
```

On a container install, in `/opt/aether-edge`, with `<image>` the running
`ghcr.io/3xdevops/aether-edge@sha256:<digest>` from `.env`:

```sh
sudo docker exec aether-edge aether-edge key new
# root certify offline; on each regional relay add the new key to AETHER_EDGE_PUBLIC_KEY and restart it
sudo install -m 0644 certificate-<m> data/
sudo docker exec aether-edge aether-edge key install-cert /var/lib/aether-edge/certificate-<m>
sudo docker compose stop aether-edge
sudo docker compose up -d --wait aether-edge
# later: remove the old key from each relay, then:
sudo docker compose stop aether-edge
sudo docker run --rm -v /opt/aether-edge/data:/var/lib/aether-edge <image> key retire
sudo docker compose up -d --wait aether-edge
```

`key install-cert` and `key retire` refuse while a relay disagrees or does
not answer. `aether-edge-update`, once copied from this change's release,
refuses to roll back below it while the new files exist; that release
holds an automatic update until the operator has copied it.

A server administrator types nothing on the project's edge. On a
self-hosted edge, at most `sudo cloudfield-server edge root trust` or `edge
root refuse` (not built yet).

## Decisions

Taken by the owner on 2026-12-03.

1. **Shape: R certifies each signing key.** The alternative, the current
   key naming its successor with servers switching after a wait, cannot
   answer a leak without `edge trust` everywhere. R costs an offline key
   and a ceremony per rotation. **Decided: R.**
2. **The project edge's R is a constant in the server binary.** The owner
   creates R offline, keeps it passphrase-encrypted with one offline copy,
   never on the edge host. Whoever can publish a server release can already
   ship servers any code; the constant is a new use of that power, and
   `docs/security.md` will say so. **Decided: yes.**
3. **The introduction is on by default,** shown to the administrator and
   refusable. **Decided: on.**

## Pull requests

Seven. The parent plan estimated 2 to 3 for the shape decision 1 replaced.

| # | Ships |
| --- | --- |
| 1 | `feat(edgeproto)`: certificate and introduction formats, verifiers, golden vectors; protocol stays 7 |
| 2 | `feat(regional)`: regional relays verify under up to two keys |
| 3 | `feat(edgeagent)`: the server's acceptance rule, root on first use, `edge root trust`, `edge trust` keeping the number, `edge status` rows |
| 4 | `feat(edge)`: two keys, the `root` and `key` commands, `/v1/edge` fields, backup and restore, protocol 8 with `upgrade.json` and the updater's rollback refusal. `upgrade.json` carries a blocking manual step to install `aether-edge-update` from that release first, because the script never updates itself. Split in two if over 400 lines |
| 5 | `feat(edgeagent)`: the project edge's R and revoked roots in the binary. Waits on the owner |
| 6 | `feat(dashboard)` with `feat(edgeagent)`: the introduction's notice and `edge root refuse`, counting nothing; design review |
| 7 | `feat(edgeagent)` with `feat(edge)`: the introduction's counting |

Each changes what a server trusts, so each gets a security pass by a fresh
reviewer beyond the merge gate in `CLAUDE.md`. The docs each changes ship in
it; design section 13 lists them.

## What waits on the owner

Once a release carries pull request 4: create R offline and hand back its
public key and the edge name, which pull request 5 waits on; certify the
hosted signing key; once that release runs on the hosted edge, have its
operator run `root install`; publish R's fingerprint. The steps are in
[`owner-root-key-steps.md`](../../research/2026-12-03-edge-at-scale/step4/owner-root-key-steps.md).

## Not covered

Host keys, device keys and TLS certificates do not rotate here. Nothing
else in [What an attacker can do](../../docs/edge.md#what-an-attacker-can-do)
changes except what the design's threat table states.
