# Real-process edge proof: origin/feat/regional-two-keys

- ref `origin/feat/regional-two-keys` = `c339e1bb7a4fa9cff6245d48e56abfe11dca84fa`; built with `go build ./cmd/aether ./cmd/aether-edge ./cmd/aether-server` (GOTOOLCHAIN=go1.26.11) from a worktree of that commit into `$BIN` = `/tmp/edge-build/real-edge-proof/bin/c339e1bb7a4f`.
- origin/main = `774ea3e3127adf5591ca320bb3a281b77d762028`, built the same way into `$MAINBIN` = `/tmp/edge-build/real-edge-proof/bin/774ea3e3127a`.
- run directory `$W` = `/tmp/edge-build/real-edge-proof/runs/run-JGRdQv`; host <sandbox>, 8 CPUs, load 3.65 6.55 7.03, started 2026-12-03T21:42:11Z.
- recipe: `/tmp/edge-build/real-edge-proof/run-proof.sh origin/feat/regional-two-keys /tmp/edge-build/real-edge-proof/proof-1657.md --regional-two-keys`

## What runs, and what stands in

Separate processes, each started below with its pid: `fakegh` (stand-in for github.com and api.github.com on https://127.77.140.1:443, throwaway CA), `aether-edge serve` (the real binary, `--dev-listen` plain HTTP on 127.0.0.1:44587, metrics on 127.0.0.1:44588, own data directory `$W/edge-data`), `aether-server serve` (the real binary, SSH on 127.0.0.1:44589, `edge-url http://127.0.0.1:44587`, `edge-access account`), and the real `aether` client as one process per command, with two client installs (`alice-laptop`, `alice-phone`), each its own config directory.

Stand-ins: GitHub is `fakegh`; the edge reaches it because it runs in its own user and mount namespace (`unshare -rm`) whose `/etc/hosts` maps github.com and api.github.com to 127.77.140.1, with `SSL_CERT_FILE` naming fakegh's CA. The person's browser is `curl` with a cookie jar; at fakegh's authorize page the browser adds `login=<user>` to choose who approves. The edge serves plain HTTP on loopback (`--dev-listen`), with no TLS, nginx or public DNS. The server runs without Docker (none on this host): sessions cannot start, which nothing below needs; relayed SSH carries the server's control channel (`aether status`, `device`) and git (`git ls-remote`/`push` with `aether edge-ssh`). A held relayed connection is `aether edge-ssh <host> "git-upload-pack '<workspace>.git'"` with a stdin that never sends: the server advertises its refs and waits.

With `--regional-two-keys`, also `aether-edge relay` (the real binary, a separate process: `--dev-listen` plain HTTP on 127.0.0.2:44590, origin `http://127.0.0.2:44590`, metrics on 127.0.0.1:44591, own data directory `$W/relay-data`), and the edge restarted with `--regional-relays http://127.0.0.2:44590`. The docs allow an `http://` relay origin only on a loopback host with `--dev-listen`, and a server measures an `http://` relay only when its edge is at an `http://` origin; so relay, edge and server speak plain HTTP here and no TLS, certificate or host name is involved. The relay is on 127.0.0.2, not 127.0.0.1: the edge refuses a relay on a host of its own address pairs (a first attempt on 127.0.0.1 got `aether-edge: --regional-relays: http://127.0.0.1:<port> is on 127.0.0.1, a host of this edge's address pairs; a regional relay runs on a host of its own`, transcript `proof-1657-attempt1.md`). The relays refused at start listen (if they started) on 127.0.0.1:44592.

Client commands below are shown as `[device] aether ...`; each runs as `env -i PATH=/usr/bin:/bin HOME=$W/<device>/home AETHER_CONFIG_DIR=$W/<device>/config AETHER_NO_UPDATE_CHECK=1 GIT_SSH_COMMAND='$BIN/aether edge-ssh' timeout 60 $BIN/aether ...` in `$W/<device>/home`. The claim secret is replaced by `<claim-secret>`; the client never prints its device token.

## 1. Start fake GitHub, the edge and the server

```text
[21:42:11.344] started fakegh, pid 16812: /tmp/edge-build/real-edge-proof/bin/fakegh -listen 127.77.140.1:443 -ca $W/fakegh-ca.pem
[21:42:11.442] started edge-1, pid 16825: env -i PATH=/usr/bin:/bin HOME=$W SSL_CERT_FILE=$W/fakegh-ca.pem unshare -rm sh -c mount --bind "$0" /etc/hosts && exec "$@" $W/hosts $BIN/aether-edge serve --dev-listen 127.0.0.1:44587 --metrics-listen 127.0.0.1:44588 --data $W/edge-data --signin-origin http://localhost:44587 --relay-origin http://127.0.0.1:44587 --github-client-id proof-fake-client-id --github-client-secret-file $W/gh-client-secret
[21:42:11.707] $ cat /proc/16825/cmdline   # the edge's own process
$BIN/aether-edge serve --dev-listen 127.0.0.1:44587 --metrics-listen 127.0.0.1:44588 --data $W/edge-data --signin-origin http://localhost:44587 --relay-origin http://127.0.0.1:44587 --github-client-id proof-fake-client-id --github-client-secret-file $W/gh-client-secret 
Name:	aether-edge
PPid:	16727
Uid:	1000	1000	1000	1000
[exit 0]

[21:42:11.717] $ sed -n 1,3p logs/edge-1.log
2026/12/03 21:42:11 WARN aether-edge: development mode: plain HTTP, no certificates listen=127.0.0.1:44587
2026/12/03 21:42:11 INFO aether-edge: serving signin=http://localhost:44587 relay=http://127.0.0.1:44587 metrics=127.0.0.1:44588
[exit 0]

[21:42:11.723] started server, pid 16862: env -i PATH=/usr/bin:/bin HOME=$W/server-home AETHER_NO_UPDATE_CHECK=1 $BIN/aether-server serve --config $W/server.conf
[21:42:11.744] $ cat $W/server.conf
data-dir = $W/server-data
addr = 127.0.0.1:44589
edge-url = http://127.0.0.1:44587
edge-access = account
[exit 0]

[21:42:12.638] $ grep -E 'edge|serving SSH' logs/server.log
aether-server dev (unknown) serving SSH on 127.0.0.1:44589 (data dir $W/server-data) from $W/server.conf
2026/12/03 21:42:12 INFO edge: access policy policy=account
2026/12/03 21:42:12 INFO edge: pinned edge key edge=http://127.0.0.1:44587 fingerprint=SHA256:<key>
2026/12/03 21:42:12 INFO edge: connected edge=http://127.0.0.1:44587 server_id=tyt2ajg2msp6yv7xgjfsz3c7gu state=unclaimed
[exit 0]

[21:42:12.676] $ grep 'server enrolled' logs/edge-1.log
2026/12/03 21:42:12 INFO relay: server enrolled server=tyt2ajg2msp6yv7xgjfsz3c7gu state=unclaimed protocol=7 agent_version=dev origin=http://127.0.0.1:44587
[exit 0]

```

## 2. A client signs in with (fake) GitHub, claims the server and runs commands through the edge

```text
[21:42:12.699] started login-alice-laptop, pid 16913: bash -c cd "$0" && exec "$@" $W/alice-laptop/home env -i PATH=/usr/bin:/bin HOME=$W/alice-laptop/home AETHER_CONFIG_DIR=$W/alice-laptop/config AETHER_NO_UPDATE_CHECK=1 timeout 120 $BIN/aether login --edge http://127.0.0.1:44587 --label alice-laptop --json
  (that is: [alice-laptop] aether login --edge http://127.0.0.1:44587 --label alice-laptop --json)
[21:42:13.352] browser (alice): curl with cookie jar
  GET http://localhost:44587/signin/github?next=/device -> 302 https://github.com/login/oauth/authorize?<client_id, PKCE challenge, state>
  GET https://github.com/login/oauth/authorize?...&login=alice (fakegh) -> 302 http://localhost:44587/signin/github/callback?<code, state>
  GET http://localhost:44587/signin/github/callback?<code, state> -> 303 http://localhost:44587/device
  POST http://localhost:44587/device user_code=<code> -> 200
  POST http://localhost:44587/device/confirm decision=approve -> 200: alice-laptop is signed in. Return to your terminal.
[21:42:18.686] [alice-laptop] aether login exited 0; its output:
  {"state":"pending","edge":"http://127.0.0.1:44587","signin_origin":"http://localhost:44587","user_code":"<code>","verification_uri":"http://localhost:44587/device","expires_at":"2026-12-03T21:52:12Z"}
  {"state":"signed_in","edge":"http://127.0.0.1:44587","signin_origin":"http://localhost:44587","user_code":"<code>","verification_uri":"http://localhost:44587/device","expires_at":"2026-12-03T21:52:12Z","account":{"id":"<account id>","provider":"github","subject":"1001","email":"alice@example.test","login":"alice","name":"alice","identity_at":"2026-12-03T21:42:13.506422017Z"},"device":{"id":"c1cb55ddd6811c346a48042c39ad2487","label":"alice-laptop","key":"ssh-ed25519 <key>"}}
[21:42:18.981] $ aether-server edge claim-code --config $W/server.conf
claim link: aether://claim?edge=http%3A%2F%2F127.0.0.1%3A44587&server=tyt2ajg2msp6yv7xgjfsz3c7gu#<claim-secret> (valid for 30 min, until 2026-12-03 22:12 UTC, 5 attempts)
on your computer, paste it into the Cloudfield app: Connect, Cloudfield relay; in a terminal:
  aether login --edge http://127.0.0.1:44587
  aether link --claim tyt2ajg2msp6yv7xgjfsz3c7gu-<claim-secret> --edge http://127.0.0.1:44587
[exit 0]

[21:42:19.545] $ [alice-laptop] aether link --claim tyt2ajg2msp6yv7xgjfsz3c7gu-<claim-secret> --edge http://127.0.0.1:44587
claiming server tyt2ajg2msp6yv7xgjfsz3c7gu as alice (github), the account 127.0.0.1:44587 reported when this device signed in
claimed server tyt2ajg2msp6yv7xgjfsz3c7gu
linked to server tyt2ajg2msp6yv7xgjfsz3c7gu through 127.0.0.1:44587 as alice (super_admin)
[exit 0]

[21:42:19.946] $ [alice-laptop] aether status
client      dev (unknown)
config      $W/alice-laptop/config/aether/config.json
edge        http://127.0.0.1:44587: signed in as alice (github), device "alice-laptop" (c1cb55ddd6811c346a48042c39ad2487)
link        server tyt2ajg2msp6yv7xgjfsz3c7gu through 127.0.0.1:44587
server      dev
member      alice (<member id>), super_admin
workspace   none
repo        none linked
agent       antigravity: not installed
agent       claude: not installed
agent       codex: not installed
agent       copilot: not installed
agent       cursor: not installed
agent       gemini: not installed
agent       omp: not installed
agent       opencode: not installed
agent       pi: not installed
next        cloudfield workspace import <path|url>
[exit 0]

[21:42:21.091] $ [alice-laptop] aether workspace init project
workspace ws-d7by7p6zw1 project
[exit 0]

[21:42:21.429] $ [alice-laptop] git init -q -b main project && git -C project commit -q --allow-empty -m 'proof commit'
bb28b20 proof commit
[exit 0]

[21:42:21.755] $ [alice-laptop] git -C project push ssh://aether@tyt2ajg2msp6yv7xgjfsz3c7gu.edge.aether.invalid/ws-d7by7p6zw1.git main   # GIT_SSH_COMMAND=aether edge-ssh
To ssh://tyt2ajg2msp6yv7xgjfsz3c7gu.edge.aether.invalid/ws-d7by7p6zw1.git
 * [new branch]      main -> main
[exit 0]

[21:42:21.935] $ [alice-laptop] git ls-remote ssh://aether@tyt2ajg2msp6yv7xgjfsz3c7gu.edge.aether.invalid/ws-d7by7p6zw1.git
bb28b20b5173f97d86e3bbdd4b6f994e1df09bc3	HEAD
bb28b20b5173f97d86e3bbdd4b6f994e1df09bc3	refs/heads/main
[exit 0]

[21:42:22.006] $ aether-server edge status --config $W/server.conf
edge         http://127.0.0.1:44587
edge access  account
server id    tyt2ajg2msp6yv7xgjfsz3c7gu
connector    http://127.0.0.1:44587/mcp/tyt2ajg2msp6yv7xgjfsz3c7gu  (add it to ChatGPT or Claude; get a code: cloudfield mcp)
universal    http://127.0.0.1:44587/mcp  (the connector URL for members with a GitHub account linked; cloudfield mcp prints each member's)
edge key     SHA256:<key>
owner        github alice (subject 1001)
connection   connected since 2026-12-03 21:42:12; the edge last answered 9s ago
measures     the server->edge control connection; it does not prove clients can reach the server
[exit 0]

```

## 3. Restart the edge process while a relayed connection is open

```text
[21:42:22.011] started held-1, pid 17199: bash -c cd "$0" && exec "$@" $W/alice-laptop/home env -i PATH=/usr/bin:/bin HOME=$W/alice-laptop/home AETHER_CONFIG_DIR=$W/alice-laptop/config AETHER_NO_UPDATE_CHECK=1 timeout 900 $BIN/aether edge-ssh tyt2ajg2msp6yv7xgjfsz3c7gu.edge.aether.invalid git-upload-pack 'ws-d7by7p6zw1.git'
  (that is: [alice-laptop] aether edge-ssh tyt2ajg2msp6yv7xgjfsz3c7gu.edge.aether.invalid "git-upload-pack 'ws-d7by7p6zw1.git'" < a FIFO nobody writes)
  held-1 output so far: 0103bb28b20b5173f97d86e3bbdd4b6f994e1df09bc3 HEAD.multi_ack thin-pack side-band side-band-64k ofs-delta shallow deepen-since deepen-not deepen-relative no-progress include-tag multi_ack_detailed symref=HEAD:refs/heads/main object-format=sha1 agent=git/2.43.0 003dbb28b20b5173f97d86e3bbdd4b6f994e1df09
[21:42:22.320] $ curl -s 127.0.0.1:44588/metrics | grep -E 'aether_edge_(splices|servers)'
aether_edge_servers{state="claimed"} 1
aether_edge_servers{state="unclaimed"} 0
aether_edge_splices 1
[exit 0]

[21:42:22.329] kill -TERM 16825   # the edge process
[21:42:24.421] held-1 (pid 17199) ended, 2s after SIGTERM to the edge
[21:42:24.426] held-1 exit status 0
[21:42:24.432] $ tail -n 4 logs/edge-1.log
2026/12/03 21:42:11 WARN aether-edge: development mode: plain HTTP, no certificates listen=127.0.0.1:44587
2026/12/03 21:42:11 INFO aether-edge: serving signin=http://localhost:44587 relay=http://127.0.0.1:44587 metrics=127.0.0.1:44588
2026/12/03 21:42:12 INFO relay: server enrolled server=tyt2ajg2msp6yv7xgjfsz3c7gu state=unclaimed protocol=7 agent_version=dev origin=http://127.0.0.1:44587
[exit 0]

[21:42:24.493] $ tail -c 400 logs/held-1.log   # the client's side
-64k ofs-delta shallow deepen-since deepen-not deepen-relative no-progress include-tag multi_ack_detailed symref=HEAD:refs/heads/main object-format=sha1 agent=git/2.43.0
003dbb28b20b5173f97d86e3bbdd4b6f994e1df09bc3 refs/heads/main
0000cloudfield edge-ssh: cli: "git-upload-pack 'ws-d7by7p6zw1.git'" on server tyt2ajg2msp6yv7xgjfsz3c7gu: wait: remote command exited without exit status or exit signal
[exit 0]

[21:42:24.513] started edge-2, pid 17305: env -i PATH=/usr/bin:/bin HOME=$W SSL_CERT_FILE=$W/fakegh-ca.pem unshare -rm sh -c mount --bind "$0" /etc/hosts && exec "$@" $W/hosts $BIN/aether-edge serve --dev-listen 127.0.0.1:44587 --metrics-listen 127.0.0.1:44588 --data $W/edge-data --signin-origin http://localhost:44587 --relay-origin http://127.0.0.1:44587 --github-client-id proof-fake-client-id --github-client-secret-file $W/gh-client-secret
[21:42:25.482] server enrolled at the new edge process, 3s after the SIGTERM
[21:42:25.520] $ tail -n +10 logs/server.log | grep edge
2026/12/03 21:42:22 WARN edge: edge is restarting (drain); reconnecting in 3.082s edge=http://127.0.0.1:44587
2026/12/03 21:42:24 INFO edge: the edge closed a relayed connection conn=338ad37f0faf2e104a73735c4bc322fe error="failed to get reader: received close frame: status = StatusPolicyViolation and reason = \"server is not connected to the edge\""
2026/12/03 21:42:25 INFO edge: connected edge=http://127.0.0.1:44587 server_id=tyt2ajg2msp6yv7xgjfsz3c7gu state=claimed
[exit 0]

[21:42:25.546] $ grep 'server enrolled' logs/edge-2.log
2026/12/03 21:42:25 INFO relay: server enrolled server=tyt2ajg2msp6yv7xgjfsz3c7gu state=claimed protocol=7 agent_version=dev origin=http://127.0.0.1:44587
[exit 0]

[21:42:25.587] $ curl -s 127.0.0.1:44588/metrics | grep -E 'aether_edge_(splices|servers)'
aether_edge_servers{state="claimed"} 1
aether_edge_servers{state="unclaimed"} 0
aether_edge_splices 0
[exit 0]

[21:42:25.716] $ [alice-laptop] git ls-remote ssh://aether@tyt2ajg2msp6yv7xgjfsz3c7gu.edge.aether.invalid/ws-d7by7p6zw1.git   # a new relayed connection
bb28b20b5173f97d86e3bbdd4b6f994e1df09bc3	HEAD
bb28b20b5173f97d86e3bbdd4b6f994e1df09bc3	refs/heads/main
[exit 0]

[21:42:25.844] $ [alice-laptop] aether device list
ID              MEMBER          ACCOUNT       LABEL         STATUS    KEY                                                 LAST SEEN
dev-ew4m0hd0b4  <member id>  github alice  alice-laptop  approved  SHA256:<key>  2026-12-03T21:42:25Z
[exit 0]

```

## 4. An admin revokes a device: its live relayed connection closes

```text
[21:42:25.856] started login-alice-phone, pid 17406: bash -c cd "$0" && exec "$@" $W/alice-phone/home env -i PATH=/usr/bin:/bin HOME=$W/alice-phone/home AETHER_CONFIG_DIR=$W/alice-phone/config AETHER_NO_UPDATE_CHECK=1 timeout 120 $BIN/aether login --edge http://127.0.0.1:44587 --label alice-phone --json
  (that is: [alice-phone] aether login --edge http://127.0.0.1:44587 --label alice-phone --json)
[21:42:27.186] browser (alice): curl with cookie jar
  GET http://localhost:44587/signin/github?next=/device -> 302 https://github.com/login/oauth/authorize?<client_id, PKCE challenge, state>
  GET https://github.com/login/oauth/authorize?...&login=alice (fakegh) -> 302 http://localhost:44587/signin/github/callback?<code, state>
  GET http://localhost:44587/signin/github/callback?<code, state> -> 303 http://localhost:44587/device
  POST http://localhost:44587/device user_code=<code> -> 200
  POST http://localhost:44587/device/confirm decision=approve -> 200: alice-phone is signed in. Return to your terminal.
[21:42:31.507] [alice-phone] aether login exited 0; its output:
  {"state":"pending","edge":"http://127.0.0.1:44587","signin_origin":"http://localhost:44587","user_code":"<code>","verification_uri":"http://localhost:44587/device","expires_at":"2026-12-03T21:52:25Z"}
  {"state":"signed_in","edge":"http://127.0.0.1:44587","signin_origin":"http://localhost:44587","user_code":"<code>","verification_uri":"http://localhost:44587/device","expires_at":"2026-12-03T21:52:25Z","account":{"id":"<account id>","provider":"github","subject":"1001","email":"alice@example.test","login":"alice","name":"alice","identity_at":"2026-12-03T21:42:27.65065663Z"},"device":{"id":"ca8f7a6fa0ed196d984a7c1bbbef138e","label":"alice-phone","key":"ssh-ed25519 <key>"}}
[21:42:32.022] $ [alice-phone] aether link tyt2ajg2msp6yv7xgjfsz3c7gu --edge http://127.0.0.1:44587
linked to server tyt2ajg2msp6yv7xgjfsz3c7gu through 127.0.0.1:44587 as alice (super_admin)
[exit 0]

[21:42:32.048] started held-phone, pid 17499: bash -c cd "$0" && exec "$@" $W/alice-phone/home env -i PATH=/usr/bin:/bin HOME=$W/alice-phone/home AETHER_CONFIG_DIR=$W/alice-phone/config AETHER_NO_UPDATE_CHECK=1 timeout 900 $BIN/aether edge-ssh tyt2ajg2msp6yv7xgjfsz3c7gu.edge.aether.invalid git-upload-pack 'ws-d7by7p6zw1.git'
  (that is: [alice-phone] aether edge-ssh tyt2ajg2msp6yv7xgjfsz3c7gu.edge.aether.invalid "git-upload-pack 'ws-d7by7p6zw1.git'" < a FIFO nobody writes)
  held-phone output so far: 0103bb28b20b5173f97d86e3bbdd4b6f994e1df09bc3 HEAD.multi_ack thin-pack side-band side-band-64k ofs-delta shallow deepen-since deepen-not deepen-relative no-progress include-tag multi_ack_detailed symref=HEAD:refs/heads/main object-format=sha1 agent=git/2.43.0 003dbb28b20b5173f97d86e3bbdd4b6f994e1df09
[21:42:32.652] $ curl -s 127.0.0.1:44588/metrics | grep aether_edge_splices
aether_edge_splices 1
[exit 0]

[21:42:32.798] $ [alice-laptop] aether device list
ID              MEMBER          ACCOUNT       LABEL         STATUS      KEY                                                 LAST SEEN
dev-ew4m0hd0b4  <member id>  github alice  alice-laptop  approved    SHA256:<key>  2026-12-03T21:42:32Z
dev-gthsr8622f  <member id>  github alice  alice-phone   registered  SHA256:<key>  2026-12-03T21:42:32Z
[exit 0]

[21:42:32.946] $ [alice-laptop] aether device revoke dev-gthsr8622f
revoked device dev-gthsr8622f "alice-phone" of member <member id>
[exit 0]

[21:42:32.949] held-phone (pid 17499) ended within 0s of the revoke
[21:42:32.952] held-phone exit status 0
[21:42:32.984] $ tail -c 400 logs/held-phone.log
-64k ofs-delta shallow deepen-since deepen-not deepen-relative no-progress include-tag multi_ack_detailed symref=HEAD:refs/heads/main object-format=sha1 agent=git/2.43.0
003dbb28b20b5173f97d86e3bbdd4b6f994e1df09bc3 refs/heads/main
0000cloudfield edge-ssh: cli: "git-upload-pack 'ws-d7by7p6zw1.git'" on server tyt2ajg2msp6yv7xgjfsz3c7gu: wait: remote command exited without exit status or exit signal
[exit 0]

[21:42:32.997] $ curl -s 127.0.0.1:44588/metrics | grep aether_edge_splices
aether_edge_splices 0
[exit 0]

[21:42:33.118] $ [alice-phone] git ls-remote ssh://aether@tyt2ajg2msp6yv7xgjfsz3c7gu.edge.aether.invalid/ws-d7by7p6zw1.git   # the revoked device again
cloudfield edge-ssh: device "alice-phone" was revoked on this server
fatal: Could not read from remote repository.

Please make sure you have the correct access rights
and the repository exists.
[exit 128]

[21:42:34.191] $ [alice-laptop] aether device list
ID              MEMBER          ACCOUNT       LABEL         STATUS    KEY                                                 LAST SEEN
dev-ew4m0hd0b4  <member id>  github alice  alice-laptop  approved  SHA256:<key>  2026-12-03T21:42:34Z
dev-gthsr8622f  <member id>  github alice  alice-phone   revoked   SHA256:<key>  2026-12-03T21:42:32Z
[exit 0]

```

## 7. A regional relay: the edge key alone, two keys, two wrong keys, malformed lists, origin/main, and an edge restart

```text
[21:42:34.315] $ curl -s -H 'Aether-Edge-Version: 1' http://127.0.0.1:44587/v1/edge   # "key" is the edge's public key
{"signin_origin":"http://localhost:44587","key":"<key>","fingerprint":"SHA256:<key>","version":7,"min_version":1}
[exit 0]

[21:42:34.510] three throwaway Ed25519 public keys from `openssl genpkey -algorithm ed25519 | openssl pkey -pubout -outform DER | tail -c 32 | base64`; each private key only passed through that pipe:
  EDGE_KEY=<key>   (the edge's own, from /v1/edge above)
  OTHER_A=<key>
  OTHER_B=<key>
  OTHER_C=<key>
```

### 7.1 The relay holds the edge key alone; the edge restarts with --regional-relays naming it

```text
[21:42:34.513] started relay-1, pid 17669: env -i PATH=/usr/bin:/bin HOME=$W $BIN/aether-edge relay --dev-listen 127.0.0.2:44590 --metrics-listen 127.0.0.1:44591 --data $W/relay-data --regional-origin http://127.0.0.2:44590 --public-key <key>
  (that is: aether-edge relay ... --public-key "$EDGE_KEY")
[21:42:34.554] $ curl -s -H 'Aether-Edge-Version: 1' http://127.0.0.2:44590/v1/relay
{"release":"dev","origin":"http://127.0.0.2:44590","fingerprint":"SHA256:<key>","fingerprints":["SHA256:<key>"],"time":"2026-12-03T21:42:34.55076745Z","draining":false,"relayed_bytes":0}
[exit 0]

[21:42:34.576] $ cat logs/relay-1.log
2026/12/03 21:42:34 WARN aether-edge: development mode: plain HTTP, no certificates listen=127.0.0.2:44590
2026/12/03 21:42:34 INFO aether-edge: serving regional=http://127.0.0.2:44590 edge_key=SHA256:<key> metrics=127.0.0.1:44591
[exit 0]

[21:42:34.795] edge-2 (pid 17305) exited with status 0
[21:42:34.810] started edge-r1, pid 17706: env -i PATH=/usr/bin:/bin HOME=$W SSL_CERT_FILE=$W/fakegh-ca.pem unshare -rm sh -c mount --bind "$0" /etc/hosts && exec "$@" $W/hosts $BIN/aether-edge serve --dev-listen 127.0.0.1:44587 --metrics-listen 127.0.0.1:44588 --data $W/edge-data --signin-origin http://localhost:44587 --relay-origin http://127.0.0.1:44587 --github-client-id proof-fake-client-id --github-client-secret-file $W/gh-client-secret --regional-relays http://127.0.0.2:44590
[21:42:41.454] $ grep -E 'serving|regional' logs/edge-r1.log
2026/12/03 21:42:34 INFO aether-edge: serving signin=http://localhost:44587 relay=http://127.0.0.1:44587 metrics=127.0.0.1:44588
2026/12/03 21:42:34 INFO relay: regional relay up regional=http://127.0.0.2:44590
[exit 0]

[21:42:41.495] $ tail -n +17 logs/server.log | grep -E 'edge:'
2026/12/03 21:42:41 INFO edge: connected edge=http://127.0.0.1:44587 server_id=tyt2ajg2msp6yv7xgjfsz3c7gu state=claimed
2026/12/03 21:42:41 INFO edge: regional relay chosen edge=http://127.0.0.1:44587 regional_relay=http://127.0.0.2:44590 times="[{Origin:http://127.0.0.1:44587 Took:970.742µs Error:} {Origin:http://127.0.0.2:44590 Took:110.886µs Error:}]"
[exit 0]

[21:42:41.523] $ aether-edge relays list --metrics-listen 127.0.0.1:44588
REGIONAL RELAY          STATE  SERVERS  CONNECTIONS  REASON
http://127.0.0.2:44590  up     0        0            -
[exit 0]

[21:42:41.613] $ aether-server edge status --config $W/server.conf
edge         http://127.0.0.1:44587
edge access  account
server id    tyt2ajg2msp6yv7xgjfsz3c7gu
connector    http://127.0.0.1:44587/mcp/tyt2ajg2msp6yv7xgjfsz3c7gu  (add it to ChatGPT or Claude; get a code: cloudfield mcp)
universal    http://127.0.0.1:44587/mcp  (the connector URL for members with a GitHub account linked; cloudfield mcp prints each member's)
regional     http://127.0.0.2:44590 answered fastest (edge 1ms, http://127.0.0.2:44590 100µs), measured 0s ago
edge key     SHA256:<key>
owner        github alice (subject 1001)
connection   connected since 2026-12-03 21:42:40; the edge last answered 0s ago
measures     the server->edge control connection; it does not prove clients can reach the server
[exit 0]

[21:42:41.632] started rel-1, pid 17833: bash -c cd "$0" && exec "$@" $W/alice-laptop/home env -i PATH=/usr/bin:/bin HOME=$W/alice-laptop/home AETHER_CONFIG_DIR=$W/alice-laptop/config AETHER_NO_UPDATE_CHECK=1 timeout 900 $BIN/aether edge-ssh tyt2ajg2msp6yv7xgjfsz3c7gu.edge.aether.invalid git-upload-pack 'ws-d7by7p6zw1.git'
  (that is: [alice-laptop] aether edge-ssh tyt2ajg2msp6yv7xgjfsz3c7gu.edge.aether.invalid "git-upload-pack 'ws-d7by7p6zw1.git'" < a FIFO nobody writes)
  rel-1 output so far: 0103bb28b20b5173f97d86e3bbdd4b6f994e1df09bc3 HEAD.multi_ack thin-pack side-band side-band-64k ofs-delta shallow deepen-since deepen-not deepen-relative no-progress include-tag multi_ack_detailed symref=HEAD:refs/heads/main object-format=sha1 agent=git/2.43.0 003dbb28b20b5173f97d86e3bbdd4b6f994e1df09
[21:42:41.920] $ curl -s 127.0.0.1:44591/metrics | grep -E 'aether_edge_(splices|relayed_bytes_total|regional_waiting|refusals)'   # the relay's metrics
aether_edge_splices 1
aether_edge_regional_waiting 0
aether_edge_relayed_bytes_total 6072
[exit 0]

[21:42:42.007] $ aether-edge relays list --metrics-listen 127.0.0.1:44588
REGIONAL RELAY          STATE  SERVERS  CONNECTIONS  REASON
http://127.0.0.2:44590  up     1        1            -
[exit 0]

[21:42:42.122] $ curl -s 127.0.0.1:44588/metrics | grep -E 'aether_edge_splices'   # the edge's metrics
aether_edge_splices 0
[exit 0]

[21:42:42.319] $ [alice-laptop] git ls-remote ssh://aether@tyt2ajg2msp6yv7xgjfsz3c7gu.edge.aether.invalid/ws-d7by7p6zw1.git   # a second relayed connection
bb28b20b5173f97d86e3bbdd4b6f994e1df09bc3	HEAD
bb28b20b5173f97d86e3bbdd4b6f994e1df09bc3	refs/heads/main
[exit 0]

[21:42:42.336] $ curl -s 127.0.0.1:44591/metrics | grep -E 'aether_edge_(splices|relayed_bytes_total|regional_waiting|refusals)'   # the relay's metrics
aether_edge_splices 1
aether_edge_regional_waiting 0
aether_edge_relayed_bytes_total 12356
[exit 0]

[21:42:42.556] rel-1 (pid 17833) exited with status 143
```

### 7.2 The relay restarts with two keys: another key first, the edge key second

```text
[21:42:42.792] relay-1 (pid 17669) exited with status 0
[21:42:42.801] started relay-2, pid 17947: env -i PATH=/usr/bin:/bin HOME=$W $BIN/aether-edge relay --dev-listen 127.0.0.2:44590 --metrics-listen 127.0.0.1:44591 --data $W/relay-data --regional-origin http://127.0.0.2:44590 --public-key <key>,<key>
  (that is: aether-edge relay ... --public-key "$OTHER_A,$EDGE_KEY")
[21:42:44.731] $ curl -s -H 'Aether-Edge-Version: 1' http://127.0.0.2:44590/v1/relay
{"release":"dev","origin":"http://127.0.0.2:44590","fingerprint":"SHA256:<key>","fingerprints":["SHA256:<key>","SHA256:<key>"],"time":"2026-12-03T21:42:42.857184609Z","draining":false,"relayed_bytes":0}
[exit 0]

[21:42:45.158] $ cat logs/relay-2.log
2026/12/03 21:42:42 WARN aether-edge: development mode: plain HTTP, no certificates listen=127.0.0.2:44590
2026/12/03 21:42:42 INFO aether-edge: serving regional=http://127.0.0.2:44590 edge_key=SHA256:<key>,SHA256:<key> metrics=127.0.0.1:44591
[exit 0]

[21:42:45.229] sleep 22   # longer than the edge's 20 s probe interval
[21:43:08.324] $ aether-edge relays list --metrics-listen 127.0.0.1:44588
REGIONAL RELAY          STATE  SERVERS  CONNECTIONS  REASON
http://127.0.0.2:44590  up     1        0            -
[exit 0]

[21:43:08.402] $ grep regional logs/edge-r1.log
2026/12/03 21:42:34 INFO relay: regional relay up regional=http://127.0.0.2:44590
[exit 0]

[21:43:08.413] started rel-2, pid 18110: bash -c cd "$0" && exec "$@" $W/alice-laptop/home env -i PATH=/usr/bin:/bin HOME=$W/alice-laptop/home AETHER_CONFIG_DIR=$W/alice-laptop/config AETHER_NO_UPDATE_CHECK=1 timeout 900 $BIN/aether edge-ssh tyt2ajg2msp6yv7xgjfsz3c7gu.edge.aether.invalid git-upload-pack 'ws-d7by7p6zw1.git'
  (that is: [alice-laptop] aether edge-ssh tyt2ajg2msp6yv7xgjfsz3c7gu.edge.aether.invalid "git-upload-pack 'ws-d7by7p6zw1.git'" < a FIFO nobody writes)
  rel-2 output so far: 0103bb28b20b5173f97d86e3bbdd4b6f994e1df09bc3 HEAD.multi_ack thin-pack side-band side-band-64k ofs-delta shallow deepen-since deepen-not deepen-relative no-progress include-tag multi_ack_detailed symref=HEAD:refs/heads/main object-format=sha1 agent=git/2.43.0 003dbb28b20b5173f97d86e3bbdd4b6f994e1df09
[21:43:08.725] $ curl -s 127.0.0.1:44591/metrics | grep -E 'aether_edge_(splices|relayed_bytes_total|regional_waiting|refusals)'   # the relay's metrics
aether_edge_splices 1
aether_edge_regional_waiting 0
aether_edge_relayed_bytes_total 6072
[exit 0]

[21:43:08.783] $ aether-edge relays list --metrics-listen 127.0.0.1:44588
REGIONAL RELAY          STATE  SERVERS  CONNECTIONS  REASON
http://127.0.0.2:44590  up     1        1            -
[exit 0]

[21:43:09.044] $ [alice-laptop] git ls-remote ssh://aether@tyt2ajg2msp6yv7xgjfsz3c7gu.edge.aether.invalid/ws-d7by7p6zw1.git   # a second relayed connection
bb28b20b5173f97d86e3bbdd4b6f994e1df09bc3	HEAD
bb28b20b5173f97d86e3bbdd4b6f994e1df09bc3	refs/heads/main
[exit 0]

[21:43:09.100] $ curl -s 127.0.0.1:44591/metrics | grep -E 'aether_edge_(splices|relayed_bytes_total|regional_waiting|refusals)'   # the relay's metrics
aether_edge_splices 1
aether_edge_regional_waiting 0
aether_edge_relayed_bytes_total 12356
[exit 0]

[21:43:09.342] rel-2 (pid 18110) exited with status 143
```

### 7.3 The relay restarts with two keys, neither the edge's

```text
[21:43:09.365] relay-2 (pid 17947) exited with status 0
[21:43:09.385] started relay-3, pid 18228: env -i PATH=/usr/bin:/bin HOME=$W $BIN/aether-edge relay --dev-listen 127.0.0.2:44590 --metrics-listen 127.0.0.1:44591 --data $W/relay-data --regional-origin http://127.0.0.2:44590 --public-key <key>,<key>
  (that is: aether-edge relay ... --public-key "$OTHER_A,$OTHER_B")
[21:43:09.449] $ curl -s -H 'Aether-Edge-Version: 1' http://127.0.0.2:44590/v1/relay
{"release":"dev","origin":"http://127.0.0.2:44590","fingerprint":"SHA256:<key>","fingerprints":["SHA256:<key>","SHA256:<key>"],"time":"2026-12-03T21:43:09.442527814Z","draining":false,"relayed_bytes":0}
[exit 0]

[21:43:15.001] $ aether-edge relays list --metrics-listen 127.0.0.1:44588
REGIONAL RELAY          STATE  SERVERS  CONNECTIONS  REASON
http://127.0.0.2:44590  down   1        0            other edge key: the relay holds "SHA256:<key>" and "SHA256:<key>", this edge's is SHA256:<key>; set the relay's AETHER_EDGE_PUBLIC_KEY to the key field of http://127.0.0.1:44587/v1/edge
[exit 0]

[21:43:15.029] $ grep regional logs/edge-r1.log
2026/12/03 21:42:34 INFO relay: regional relay up regional=http://127.0.0.2:44590
2026/12/03 21:43:14 WARN relay: regional relay down regional=http://127.0.0.2:44590 reason="other edge key: the relay holds \"SHA256:<key>\" and \"SHA256:<key>\", this edge's is SHA256:<key>; set the relay's AETHER_EDGE_PUBLIC_KEY to the key field of http://127.0.0.1:44587/v1/edge"
[exit 0]

[21:43:15.041] started rel-3, pid 18396: bash -c cd "$0" && exec "$@" $W/alice-laptop/home env -i PATH=/usr/bin:/bin HOME=$W/alice-laptop/home AETHER_CONFIG_DIR=$W/alice-laptop/config AETHER_NO_UPDATE_CHECK=1 timeout 900 $BIN/aether edge-ssh tyt2ajg2msp6yv7xgjfsz3c7gu.edge.aether.invalid git-upload-pack 'ws-d7by7p6zw1.git'
  (that is: [alice-laptop] aether edge-ssh tyt2ajg2msp6yv7xgjfsz3c7gu.edge.aether.invalid "git-upload-pack 'ws-d7by7p6zw1.git'" < a FIFO nobody writes)
  rel-3 output so far: 0103bb28b20b5173f97d86e3bbdd4b6f994e1df09bc3 HEAD.multi_ack thin-pack side-band side-band-64k ofs-delta shallow deepen-since deepen-not deepen-relative no-progress include-tag multi_ack_detailed symref=HEAD:refs/heads/main object-format=sha1 agent=git/2.43.0 003dbb28b20b5173f97d86e3bbdd4b6f994e1df09
[21:43:17.495] $ curl -s 127.0.0.1:44591/metrics | grep -E 'aether_edge_(splices|relayed_bytes_total|regional_waiting|refusals)'   # the relay's metrics
aether_edge_splices 0
aether_edge_regional_waiting 0
aether_edge_relayed_bytes_total 0
[exit 0]

[21:43:17.602] $ curl -s 127.0.0.1:44588/metrics | grep -E 'aether_edge_splices'   # the edge's metrics
aether_edge_splices 1
[exit 0]

[21:43:17.646] $ aether-edge relays list --metrics-listen 127.0.0.1:44588
REGIONAL RELAY          STATE  SERVERS  CONNECTIONS  REASON
http://127.0.0.2:44590  down   1        0            other edge key: the relay holds "SHA256:<key>" and "SHA256:<key>", this edge's is SHA256:<key>; set the relay's AETHER_EDGE_PUBLIC_KEY to the key field of http://127.0.0.1:44587/v1/edge
[exit 0]

[21:43:17.780] $ [alice-laptop] git ls-remote ssh://aether@tyt2ajg2msp6yv7xgjfsz3c7gu.edge.aether.invalid/ws-d7by7p6zw1.git   # another connection
bb28b20b5173f97d86e3bbdd4b6f994e1df09bc3	HEAD
bb28b20b5173f97d86e3bbdd4b6f994e1df09bc3	refs/heads/main
[exit 0]

[21:43:17.807] $ tail -c 300 logs/rel-3.log   # the client printed no relay error
bbdd4b6f994e1df09bc3 HEAD.multi_ack thin-pack side-band side-band-64k ofs-delta shallow deepen-since deepen-not deepen-relative no-progress include-tag multi_ack_detailed symref=HEAD:refs/heads/main object-format=sha1 agent=git/2.43.0
003dbb28b20b5173f97d86e3bbdd4b6f994e1df09bc3 refs/heads/main
0000
[exit 0]

[21:43:18.019] rel-3 (pid 18396) exited with status 143
```

### 7.4 Malformed key lists: the relay refuses to start

```text
[21:43:18.032] $ aether-edge relay --dev-listen 127.0.0.1:44592 ... --public-key "$OTHER_A,$OTHER_B,$EDGE_KEY"   # three keys
aether-edge: --public-key holds 3 keys; set it or AETHER_EDGE_PUBLIC_KEY to one key, or two separated by a comma
[exit 1]

[21:43:18.047] $ aether-edge relay --dev-listen 127.0.0.1:44592 ... --public-key "$EDGE_KEY,$EDGE_KEY"   # the same key twice
aether-edge: --public-key names the key SHA256:<key> twice; set it or AETHER_EDGE_PUBLIC_KEY to one key, or two different keys
[exit 1]

[21:43:18.075] $ aether-edge relay --dev-listen 127.0.0.1:44592 ... --public-key "$OTHER_A,<line feed>$EDGE_KEY"   # a line break after the comma
aether-edge: --public-key "<key>,\n<key>" holds a line break; set it or AETHER_EDGE_PUBLIC_KEY to two keys separated by a comma alone, on one line
[exit 1]

```

### 7.5 origin/main's relay on a two-key value (rollback): it refuses to start

```text
[21:43:18.144] $ $MAINBIN/aether-edge relay --dev-listen 127.0.0.1:44592 ... --public-key "$OTHER_A,$EDGE_KEY"
aether-edge: --public-key "<key>,<key>" is not an Ed25519 public key in base64; set it or AETHER_EDGE_PUBLIC_KEY to the key field that GET https://<edge relay host>/v1/edge answers
[exit 1]

[21:43:18.158] $ $MAINBIN/aether-edge relay --dev-listen 127.0.0.1:44592 ... --public-key "$EDGE_KEY,$OTHER_C"
aether-edge: --public-key "<key>,<key>" is not an Ed25519 public key in base64; set it or AETHER_EDGE_PUBLIC_KEY to the key field that GET https://<edge relay host>/v1/edge answers
[exit 1]

```

### 7.6 The edge restarts while the relay (two keys, as in 7.2) carries a connection

```text
[21:43:18.383] relay-3 (pid 18228) exited with status 0
[21:43:18.389] started relay-4, pid 18591: env -i PATH=/usr/bin:/bin HOME=$W $BIN/aether-edge relay --dev-listen 127.0.0.2:44590 --metrics-listen 127.0.0.1:44591 --data $W/relay-data --regional-origin http://127.0.0.2:44590 --public-key <key>,<key>
  (that is: aether-edge relay ... --public-key "$OTHER_A,$EDGE_KEY")
[21:43:18.485] sleep 22   # longer than the edge's 20 s probe interval
[21:43:40.515] $ aether-edge relays list --metrics-listen 127.0.0.1:44588
REGIONAL RELAY          STATE  SERVERS  CONNECTIONS  REASON
http://127.0.0.2:44590  up     1        0            -
[exit 0]

[21:43:40.540] started rel-6, pid 18684: bash -c cd "$0" && exec "$@" $W/alice-laptop/home env -i PATH=/usr/bin:/bin HOME=$W/alice-laptop/home AETHER_CONFIG_DIR=$W/alice-laptop/config AETHER_NO_UPDATE_CHECK=1 timeout 900 $BIN/aether edge-ssh tyt2ajg2msp6yv7xgjfsz3c7gu.edge.aether.invalid git-upload-pack 'ws-d7by7p6zw1.git'
  (that is: [alice-laptop] aether edge-ssh tyt2ajg2msp6yv7xgjfsz3c7gu.edge.aether.invalid "git-upload-pack 'ws-d7by7p6zw1.git'" < a FIFO nobody writes)
  rel-6 output so far: 0103bb28b20b5173f97d86e3bbdd4b6f994e1df09bc3 HEAD.multi_ack thin-pack side-band side-band-64k ofs-delta shallow deepen-since deepen-not deepen-relative no-progress include-tag multi_ack_detailed symref=HEAD:refs/heads/main object-format=sha1 agent=git/2.43.0 003dbb28b20b5173f97d86e3bbdd4b6f994e1df09
[21:43:40.801] $ curl -s 127.0.0.1:44591/metrics | grep -E 'aether_edge_(splices|relayed_bytes_total|regional_waiting|refusals)'   # the relay's metrics
aether_edge_splices 1
aether_edge_regional_waiting 0
aether_edge_relayed_bytes_total 6108
[exit 0]

[21:43:40.834] kill -TERM 17706   # the edge process
[21:43:41.053] rel-6 (pid 18684) still open after the edge exited, 1s after SIGTERM
[21:43:41.083] $ curl -s 127.0.0.1:44591/metrics | grep -E 'aether_edge_(splices|relayed_bytes_total|regional_waiting|refusals)'   # the relay's metrics   # edge down
aether_edge_splices 1
aether_edge_regional_waiting 0
aether_edge_relayed_bytes_total 6108
[exit 0]

[21:43:41.088] started edge-r2, pid 18742: env -i PATH=/usr/bin:/bin HOME=$W SSL_CERT_FILE=$W/fakegh-ca.pem unshare -rm sh -c mount --bind "$0" /etc/hosts && exec "$@" $W/hosts $BIN/aether-edge serve --dev-listen 127.0.0.1:44587 --metrics-listen 127.0.0.1:44588 --data $W/edge-data --signin-origin http://localhost:44587 --relay-origin http://127.0.0.1:44587 --github-client-id proof-fake-client-id --github-client-secret-file $W/gh-client-secret --regional-relays http://127.0.0.2:44590
[21:43:46.995] server enrolled at edge-r2, 6s after the SIGTERM
[21:43:46.997] rel-6 (pid 18684) ended, 6s after the SIGTERM to the edge
[21:43:46.999] rel-6 exit status 0
[21:43:47.018] $ tail -c 300 logs/rel-6.log   # the client's side
ailed symref=HEAD:refs/heads/main object-format=sha1 agent=git/2.43.0
003dbb28b20b5173f97d86e3bbdd4b6f994e1df09bc3 refs/heads/main
0000cloudfield edge-ssh: cli: "git-upload-pack 'ws-d7by7p6zw1.git'" on server tyt2ajg2msp6yv7xgjfsz3c7gu: wait: remote command exited without exit status or exit signal
[exit 0]

[21:43:47.038] $ cat logs/relay-4.log
2026/12/03 21:43:18 WARN aether-edge: development mode: plain HTTP, no certificates listen=127.0.0.2:44590
2026/12/03 21:43:18 INFO aether-edge: serving regional=http://127.0.0.2:44590 edge_key=SHA256:<key>,SHA256:<key> metrics=127.0.0.1:44591
[exit 0]

[21:43:47.071] $ tail -n +22 logs/server.log | grep -E 'edge:'
2026/12/03 21:43:40 WARN edge: edge is restarting (drain); reconnecting in 5.95s edge=http://127.0.0.1:44587
2026/12/03 21:43:46 INFO edge: connected edge=http://127.0.0.1:44587 server_id=tyt2ajg2msp6yv7xgjfsz3c7gu state=claimed
2026/12/03 21:43:46 INFO edge: regional relay chosen edge=http://127.0.0.1:44587 regional_relay="none, the edge answered fastest" times="[{Origin:http://127.0.0.1:44587 Took:489.68µs Error:} {Origin:http://127.0.0.2:44590 Took:523.901µs Error:}]"
2026/12/03 21:43:46 INFO edge: answer to an ownership report no transfer waits for report=f8355c8a559bce0150eb3d940be249ac owner_provider=github owner_subject=1001 error=""
[exit 0]

[21:43:47.077] $ grep -E 'serving|regional' logs/edge-r2.log
2026/12/03 21:43:41 INFO aether-edge: serving signin=http://localhost:44587 relay=http://127.0.0.1:44587 metrics=127.0.0.1:44588
2026/12/03 21:43:41 INFO relay: regional relay up regional=http://127.0.0.2:44590
[exit 0]

[21:43:47.103] $ curl -s 127.0.0.1:44591/metrics | grep -E 'aether_edge_(splices|relayed_bytes_total|regional_waiting|refusals)'   # the relay's metrics
aether_edge_splices 0
aether_edge_regional_waiting 0
aether_edge_relayed_bytes_total 6108
[exit 0]

[21:43:47.275] $ [alice-laptop] git ls-remote ssh://aether@tyt2ajg2msp6yv7xgjfsz3c7gu.edge.aether.invalid/ws-d7by7p6zw1.git   # a new relayed connection after the edge restart
bb28b20b5173f97d86e3bbdd4b6f994e1df09bc3	HEAD
bb28b20b5173f97d86e3bbdd4b6f994e1df09bc3	refs/heads/main
[exit 0]

[21:43:47.292] $ curl -s 127.0.0.1:44591/metrics | grep -E 'aether_edge_(splices|relayed_bytes_total|regional_waiting|refusals)'   # the relay's metrics
aether_edge_splices 0
aether_edge_regional_waiting 0
aether_edge_relayed_bytes_total 6108
[exit 0]

[21:43:47.330] $ aether-edge relays list --metrics-listen 127.0.0.1:44588
REGIONAL RELAY          STATE  SERVERS  CONNECTIONS  REASON
http://127.0.0.2:44590  up     0        0            -
[exit 0]

```

## Teardown

```text
[21:43:47.546] server (pid 16862) exited with status 0
[21:43:47.758] edge-r2 (pid 18742) exited with status 0
[21:43:48.020] relay-4 (pid 18591) exited with status 0
[21:43:49.611] fakegh (pid 16812) exited with status 143
[21:43:50.106] processes this run started that still run: none
```

## Result

Wall time 103s.
Every step above passed.
