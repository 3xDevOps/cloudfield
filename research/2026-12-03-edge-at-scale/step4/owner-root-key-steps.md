# Creating the hosted edge's root key (R)

Nothing here is built yet. Do not run anything until the pull request that
adds each command has merged and a release carries it. Commands follow the
design ([`design.md`](design.md)) and may still change in review.

R is an offline key that certifies the edge's online signing key. Servers
pin R; with it the signing key can be replaced the same day, without a
person at each server. Whoever holds R can move every server that pins it.

## Where
A machine you control that is not the edge host and is not a server: best
offline, at least not reachable from the internet and holding no SSH key
to the edge host. The `aether-edge` binary from a release (not built yet).

## Create R and certify the current signing key (not built yet)
```sh
aether-edge root new --edge <edge name> edge_root_key   # not built yet
```
It asks for a passphrase twice and writes:
- `edge_root_key`: R's private key, encrypted by the command with that
  passphrase, mode 0600. It refuses an empty passphrase.
- `edge_root_key.json`: public: the edge name, R's public key, numbers
  issued.
It prints R's public key and its `SHA256:` fingerprint.

Get the current signing key's public key and check it against the edge:
```sh
curl -fsS -H 'Aether-Edge-Version: 1' https://<relay host>/v1/edge | jq -r .key
sudo ssh-keygen -lf /var/lib/aether-edge/edge_key   # on the edge host: the fingerprint /v1/edge prints
aether-edge root certify --root edge_root_key <public key>   # not built yet; writes the certificate, number 1
```

## Keep
- `edge_root_key` and `edge_root_key.json` on encrypted storage you
  control, plus one offline copy (removable media, kept apart from the
  machine). Keep `edge_root_key.json` with both copies: it records the
  numbers issued.
- The passphrase in your own password store, never beside the file.
- Never on the edge host: `edge_root_key`, its copies or the passphrase.
  The edge refuses to start if a file of that name is in its data
  directory; it cannot recognise a renamed copy.

## Publish
R's `SHA256:` fingerprint only, beside the edge key's fingerprint, where
server administrators already compare it.

## Hand back to the builders
- R's public key (base64) and the edge name, for the server binary.
- The certificate for the current signing key (number 1).
Nothing else. Never the private file or the passphrase.

## Later (not built yet)
- Rotation: on the edge `aether-edge key new`; here `aether-edge root
  certify --root edge_root_key <new public key>`; the certificate goes to
  the edge (`aether-edge key install-cert <cert>`).
- Leak of the signing key: the same steps the same day, then `aether-edge
  key retire` on the stopped edge.
- Each time: keep the updated `edge_root_key.json` on both copies.

## Losing or leaking R
Lost: no new signing key can be certified; rotations go back to `edge trust`
by hand on every server, until a server release carries a new R. Stolen:
whoever also answers at the edge's address can move every server that pins
R; the project's servers are re-rooted only by a release with a new R, for
servers that install it. Tell the builders at once in either case.
