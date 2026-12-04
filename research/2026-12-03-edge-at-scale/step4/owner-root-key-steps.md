# Creating the hosted edge's root key (R)

Nothing here is built yet. Do not run a command marked "not built yet"
until a release carries it. Commands follow the design
([`design.md`](design.md)) and may still change in review.

R is an offline key that certifies the edge's online signing key. Servers
pin R; with it the signing key can be replaced the same day, without a
person at each server. Whoever holds R and answers at the edge's address
can move every server that pins it.

## What you need
- An offline machine: Linux on amd64 or arm64, because `aether-edge` is
  released for Linux only (`EDGE_PLATFORMS` in the `Makefile`). It is not
  the edge host and not a server, and its network is off for every step
  that runs on it.
- An online machine and removable media. Only public files travel between
  the two: the `aether-edge` binary, the edge's `/v1/edge` answer and the
  certificate.
- The operator of the hosted edge, for steps 2 and 6. Commands on the
  edge host are given for a systemd install and for a container install
  from `packaging/edge/compose.yaml` in `/opt/aether-edge`, whose data
  directory is `/opt/aether-edge/data`. Which one the hosted edge runs is
  for its operator to know.

## 1. On the online machine
Download and check the binary as `docs/edge.md` "Installing" does
(`aether-edge-linux-<arch>` and `checksums.txt`, then `sha256sum --check
--ignore-missing checksums.txt`), and save the edge's answer:
```sh
curl -fsS -H 'Aether-Edge-Version: 1' https://<relay host>/v1/edge > edge.json
```
Copy the binary and `edge.json` to the media.

## 2. On the hosted edge host (its operator)
Print the signing key's fingerprint from the key file itself:
```sh
sudo ssh-keygen -lf /var/lib/aether-edge/edge_key    # systemd
sudo ssh-keygen -lf /opt/aether-edge/data/edge_key   # container
```
The operator gives you this `SHA256:` line by a channel other than the
media and other than `/v1/edge`, for example read aloud.

## 3. On the offline machine (not built yet)
```sh
aether-edge root new --edge <edge name> <directory>             # not built yet
```
It asks for a passphrase twice and writes into `<directory>`:
- `edge_root_key`: R's private key, encrypted with that passphrase, mode
  0600. It refuses an empty passphrase, and a directory that already holds
  `edge_root_key` or `edge_root_key.json`.
- `edge_root_key.json`: public: the edge name, R's public key, the numbers
  issued.
It prints R's public key and its `SHA256:` fingerprint. Write both down.

```sh
aether-edge root certify --root <directory> --info edge.json    # not built yet
```
It prints `certify SHA256:<fingerprint> as number 1 of edge <edge name>?`.
Type `yes` only if that fingerprint is the one from step 2; otherwise type
anything else and stop. It writes `<directory>/certificate-1`.

Copy only `certificate-1` to the media.

## 4. Keep
- `<directory>`, holding `edge_root_key` and `edge_root_key.json`, on
  encrypted storage you control, plus one offline copy of the whole
  directory, kept apart from the machine. After every `root certify`,
  update both copies: `edge_root_key.json` records the numbers issued.
- The passphrase in your own password store, never beside the files.
- Never on the edge host: `edge_root_key`, its copies or the passphrase.
  The edge refuses to start if `edge_root_key` is in its data directory; it
  cannot recognise a renamed copy.

## 5. Hand back to the builders
R's public key (base64) and the edge name, for the server binary. Nothing
else: never the private file or the passphrase.

## 6. On the hosted edge host (its operator, not built yet)
Once the hosted edge runs a release that carries the `root` commands:
```sh
# systemd:
sudo -u aether-edge aether-edge root install certificate-1      # not built yet; prints R's fingerprint and the edge name
# container:
sudo install -m 0644 certificate-1 /opt/aether-edge/data/
sudo docker exec aether-edge aether-edge root install /var/lib/aether-edge/certificate-1   # not built yet
# either, from any machine:
curl -fsS -H 'Aether-Edge-Version: 1' https://<relay host>/v1/edge | jq -r '.root_fingerprint, .edge_name'
```
Both must match step 3.

## 7. Publish
R's `SHA256:` fingerprint, beside the edge key's fingerprint, where server
administrators already compare it.

## Later (not built yet)
- Rotation: on the edge, `sudo -u aether-edge aether-edge key new`
  (systemd) or `sudo docker exec aether-edge aether-edge key new`
  (container); repeat steps 1 and 2, with `edge_key.next` in place of
  `edge_key`; on the offline machine `aether-edge root certify --root
  <directory> --info edge.json`, which certifies the `next` key; the
  operator installs `certificate-<m>` with `key install-cert` as step 6
  installs `certificate-1` with `root install`, then restarts the edge:
  `sudo systemctl restart aether-edge` (systemd), or in `/opt/aether-edge`
  `sudo docker compose stop aether-edge` and `sudo docker compose up -d
  --wait aether-edge` (container).
- Leak of the signing key: the same steps the same day, then `key retire`
  with the edge stopped as above: `sudo -u aether-edge aether-edge key
  retire` (systemd) or `sudo docker run --rm -v
  /opt/aether-edge/data:/var/lib/aether-edge <image> key retire`
  (container, `<image>` the running
  `ghcr.io/3xdevops/aether-edge@sha256:<digest>` from `.env`); then start
  it again.

## Losing or leaking R
Lost: no new signing key can be certified until a server release carries a
new R. Stolen: whoever also answers at the edge's address can move every
server that pins R. In both cases create a new R and certify the current
signing key with it (steps 1 to 3, in a new directory), have the operator
`root install` that certificate (it replaces the old root; step 6), and
tell the builders at once: a server release with the new R, naming the old one
revoked, returns the servers that install it to the real edge. Servers that
do not install it need `edge trust` by hand.
