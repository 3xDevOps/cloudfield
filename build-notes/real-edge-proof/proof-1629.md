# Real-process edge proof: origin/perf/edge-store-writer

- ref `origin/perf/edge-store-writer` = `25c2b0ef31b90d20effd2444bdfb52a02f30991e`; built with `go build ./cmd/aether ./cmd/aether-edge ./cmd/aether-server` (GOTOOLCHAIN=go1.26.11) from a worktree of that commit into `$BIN` = `/tmp/edge-build/real-edge-proof/bin/25c2b0ef31b9`.
- origin/main = `cb8369dc8a2be2e08db3baa130d44943901214d3`, built the same way into `$MAINBIN` = `/tmp/edge-build/real-edge-proof/bin/cb8369dc8a2b`.
- run directory `$W` = `/tmp/edge-build/real-edge-proof/runs/run-SjmmJE`; host <sandbox>, 8 CPUs, load 12.87 11.34 9.41, started 2026-12-03T21:04:34Z.
- recipe: `/tmp/edge-build/real-edge-proof/run-proof.sh origin/perf/edge-store-writer /tmp/edge-build/real-edge-proof/proof-1629.md --backup-restore`

## What runs, and what stands in

Separate processes, each started below with its pid: `fakegh` (stand-in for github.com and api.github.com on https://127.77.60.1:443, throwaway CA), `aether-edge serve` (the real binary, `--dev-listen` plain HTTP on 127.0.0.1:44561, metrics on 127.0.0.1:44562, own data directory `$W/edge-data`), `aether-server serve` (the real binary, SSH on 127.0.0.1:44563, `edge-url http://127.0.0.1:44561`, `edge-access account`), and the real `aether` client as one process per command, with two client installs (`alice-laptop`, `alice-phone`), each its own config directory.

Stand-ins: GitHub is `fakegh`; the edge reaches it because it runs in its own user and mount namespace (`unshare -rm`) whose `/etc/hosts` maps github.com and api.github.com to 127.77.60.1, with `SSL_CERT_FILE` naming fakegh's CA. The person's browser is `curl` with a cookie jar; at fakegh's authorize page the browser adds `login=<user>` to choose who approves. The edge serves plain HTTP on loopback (`--dev-listen`), with no TLS, nginx or public DNS. The server runs without Docker (none on this host): sessions cannot start, which nothing below needs; relayed SSH carries the server's control channel (`aether status`, `device`) and git (`git ls-remote`/`push` with `aether edge-ssh`). A held relayed connection is `aether edge-ssh <host> "git-upload-pack '<workspace>.git'"` with a stdin that never sends: the server advertises its refs and waits.

Client commands below are shown as `[device] aether ...`; each runs as `env -i PATH=/usr/bin:/bin HOME=$W/<device>/home AETHER_CONFIG_DIR=$W/<device>/config AETHER_NO_UPDATE_CHECK=1 GIT_SSH_COMMAND='$BIN/aether edge-ssh' timeout 60 $BIN/aether ...` in `$W/<device>/home`. The claim secret is replaced by `<claim-secret>`; the client never prints its device token.

## 1. Start fake GitHub, the edge and the server

```text
[21:04:34.523] started fakegh, pid 30233: /tmp/edge-build/real-edge-proof/bin/fakegh -listen 127.77.60.1:443 -ca $W/fakegh-ca.pem
[21:04:34.615] started edge-1, pid 30247: env -i PATH=/usr/bin:/bin HOME=$W SSL_CERT_FILE=$W/fakegh-ca.pem unshare -rm sh -c mount --bind "$0" /etc/hosts && exec "$@" $W/hosts $BIN/aether-edge serve --dev-listen 127.0.0.1:44561 --metrics-listen 127.0.0.1:44562 --data $W/edge-data --signin-origin http://localhost:44561 --relay-origin http://127.0.0.1:44561 --github-client-id proof-fake-client-id --github-client-secret-file $W/gh-client-secret
[21:04:38.518] $ cat /proc/30247/cmdline   # the edge's own process
$BIN/aether-edge serve --dev-listen 127.0.0.1:44561 --metrics-listen 127.0.0.1:44562 --data $W/edge-data --signin-origin http://localhost:44561 --relay-origin http://127.0.0.1:44561 --github-client-id proof-fake-client-id --github-client-secret-file $W/gh-client-secret 
Name:	aether-edge
PPid:	29083
Uid:	1000	1000	1000	1000
[exit 0]

[21:04:38.533] $ sed -n 1,3p logs/edge-1.log
2026/12/03 21:04:38 WARN aether-edge: development mode: plain HTTP, no certificates listen=127.0.0.1:44561
2026/12/03 21:04:38 INFO aether-edge: serving signin=http://localhost:44561 relay=http://127.0.0.1:44561 metrics=127.0.0.1:44562
[exit 0]

[21:04:38.555] started server, pid 30293: env -i PATH=/usr/bin:/bin HOME=$W/server-home AETHER_NO_UPDATE_CHECK=1 $BIN/aether-server serve --config $W/server.conf
[21:04:38.570] $ cat $W/server.conf
data-dir = $W/server-data
addr = 127.0.0.1:44563
edge-url = http://127.0.0.1:44561
edge-access = account
[exit 0]

[21:04:39.629] $ grep -E 'edge|serving SSH' logs/server.log
aether-server dev (unknown) serving SSH on 127.0.0.1:44563 (data dir $W/server-data) from $W/server.conf
2026/12/03 21:04:39 INFO edge: access policy policy=account
2026/12/03 21:04:39 INFO edge: pinned edge key edge=http://127.0.0.1:44561 fingerprint=SHA256:<key>
2026/12/03 21:04:39 INFO edge: connected edge=http://127.0.0.1:44561 server_id=ipgty4hvyhxupzd33yrll26rws state=unclaimed
[exit 0]

[21:04:39.650] $ grep 'server enrolled' logs/edge-1.log
2026/12/03 21:04:39 INFO relay: server enrolled server=ipgty4hvyhxupzd33yrll26rws state=unclaimed protocol=7 agent_version=dev origin=http://127.0.0.1:44561
[exit 0]

```

## 2. A client signs in with (fake) GitHub, claims the server and runs commands through the edge

```text
[21:04:39.657] started login-alice-laptop, pid 30348: bash -c cd "$0" && exec "$@" $W/alice-laptop/home env -i PATH=/usr/bin:/bin HOME=$W/alice-laptop/home AETHER_CONFIG_DIR=$W/alice-laptop/config AETHER_NO_UPDATE_CHECK=1 timeout 120 $BIN/aether login --edge http://127.0.0.1:44561 --label alice-laptop --json
  (that is: [alice-laptop] aether login --edge http://127.0.0.1:44561 --label alice-laptop --json)
[21:04:39.869] browser (alice): curl with cookie jar
  GET http://localhost:44561/signin/github?next=/device -> 302 https://github.com/login/oauth/authorize?<client_id, PKCE challenge, state>
  GET https://github.com/login/oauth/authorize?...&login=alice (fakegh) -> 302 http://localhost:44561/signin/github/callback?<code, state>
  GET http://localhost:44561/signin/github/callback?<code, state> -> 303 http://localhost:44561/device
  POST http://localhost:44561/device user_code=<code> -> 200
  POST http://localhost:44561/device/confirm decision=approve -> 200: alice-laptop is signed in. Return to your terminal.
[21:04:45.857] [alice-laptop] aether login exited 0; its output:
  {"state":"pending","edge":"http://127.0.0.1:44561","signin_origin":"http://localhost:44561","user_code":"<code>","verification_uri":"http://localhost:44561/device","expires_at":"2026-12-03T21:14:39Z"}
  {"state":"signed_in","edge":"http://127.0.0.1:44561","signin_origin":"http://localhost:44561","user_code":"<code>","verification_uri":"http://localhost:44561/device","expires_at":"2026-12-03T21:14:39Z","account":{"id":"<account id>","provider":"github","subject":"1001","email":"alice@example.test","login":"alice","name":"alice","identity_at":"2026-12-03T21:04:39.930300755Z"},"device":{"id":"6292e5946333980d3ece59d08a746a36","label":"alice-laptop","key":"ssh-ed25519 <key>"}}
[21:04:45.924] $ aether-server edge claim-code --config $W/server.conf
claim link: aether://claim?edge=http%3A%2F%2F127.0.0.1%3A44561&server=ipgty4hvyhxupzd33yrll26rws#<claim-secret> (valid for 30 min, until 2026-12-03 21:34 UTC, 5 attempts)
on your computer, paste it into the Cloudfield app: Connect, Cloudfield relay; in a terminal:
  aether login --edge http://127.0.0.1:44561
  aether link --claim ipgty4hvyhxupzd33yrll26rws-<claim-secret> --edge http://127.0.0.1:44561
[exit 0]

[21:04:46.078] $ [alice-laptop] aether link --claim ipgty4hvyhxupzd33yrll26rws-<claim-secret> --edge http://127.0.0.1:44561
claiming server ipgty4hvyhxupzd33yrll26rws as alice (github), the account 127.0.0.1:44561 reported when this device signed in
claimed server ipgty4hvyhxupzd33yrll26rws
linked to server ipgty4hvyhxupzd33yrll26rws through 127.0.0.1:44561 as alice (super_admin)
[exit 0]

[21:04:46.209] $ [alice-laptop] aether status
client      dev (unknown)
config      $W/alice-laptop/config/aether/config.json
edge        http://127.0.0.1:44561: signed in as alice (github), device "alice-laptop" (6292e5946333980d3ece59d08a746a36)
link        server ipgty4hvyhxupzd33yrll26rws through 127.0.0.1:44561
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

[21:04:46.316] $ [alice-laptop] aether workspace init project
workspace ws-1mz2v3wgzh project
[exit 0]

[21:04:46.500] $ [alice-laptop] git init -q -b main project && git -C project commit -q --allow-empty -m 'proof commit'
2ebb0b9 proof commit
[exit 0]

[21:04:46.680] $ [alice-laptop] git -C project push ssh://aether@ipgty4hvyhxupzd33yrll26rws.edge.aether.invalid/ws-1mz2v3wgzh.git main   # GIT_SSH_COMMAND=aether edge-ssh
To ssh://ipgty4hvyhxupzd33yrll26rws.edge.aether.invalid/ws-1mz2v3wgzh.git
 * [new branch]      main -> main
[exit 0]

[21:04:46.800] $ [alice-laptop] git ls-remote ssh://aether@ipgty4hvyhxupzd33yrll26rws.edge.aether.invalid/ws-1mz2v3wgzh.git
2ebb0b9b41dc4dd9c294d2dc249b5d10c5aa8d67	HEAD
2ebb0b9b41dc4dd9c294d2dc249b5d10c5aa8d67	refs/heads/main
[exit 0]

[21:04:46.825] $ aether-server edge status --config $W/server.conf
edge         http://127.0.0.1:44561
edge access  account
server id    ipgty4hvyhxupzd33yrll26rws
connector    http://127.0.0.1:44561/mcp/ipgty4hvyhxupzd33yrll26rws  (add it to ChatGPT or Claude; get a code: cloudfield mcp)
universal    http://127.0.0.1:44561/mcp  (the connector URL for members with a GitHub account linked; cloudfield mcp prints each member's)
edge key     SHA256:<key>
owner        github alice (subject 1001)
connection   connected since 2026-12-03 21:04:39; the edge last answered 7s ago
measures     the server->edge control connection; it does not prove clients can reach the server
[exit 0]

```

## 3. Restart the edge process while a relayed connection is open

```text
[21:04:46.829] started held-1, pid 30615: bash -c cd "$0" && exec "$@" $W/alice-laptop/home env -i PATH=/usr/bin:/bin HOME=$W/alice-laptop/home AETHER_CONFIG_DIR=$W/alice-laptop/config AETHER_NO_UPDATE_CHECK=1 timeout 900 $BIN/aether edge-ssh ipgty4hvyhxupzd33yrll26rws.edge.aether.invalid git-upload-pack 'ws-1mz2v3wgzh.git'
  (that is: [alice-laptop] aether edge-ssh ipgty4hvyhxupzd33yrll26rws.edge.aether.invalid "git-upload-pack 'ws-1mz2v3wgzh.git'" < a FIFO nobody writes)
  held-1 output so far: 01032ebb0b9b41dc4dd9c294d2dc249b5d10c5aa8d67 HEAD.multi_ack thin-pack side-band side-band-64k ofs-delta shallow deepen-since deepen-not deepen-relative no-progress include-tag multi_ack_detailed symref=HEAD:refs/heads/main object-format=sha1 agent=git/2.43.0 003d2ebb0b9b41dc4dd9c294d2dc249b5d10c5aa8
[21:04:47.197] $ curl -s 127.0.0.1:44562/metrics | grep -E 'aether_edge_(splices|servers)'
aether_edge_servers{state="claimed"} 1
aether_edge_servers{state="unclaimed"} 0
aether_edge_splices 1
[exit 0]

[21:04:47.219] kill -TERM 30247   # the edge process
[21:04:50.880] held-1 (pid 30615) ended, 3s after SIGTERM to the edge
[21:04:50.884] held-1 exit status 0
[21:04:50.895] $ tail -n 4 logs/edge-1.log
2026/12/03 21:04:38 WARN aether-edge: development mode: plain HTTP, no certificates listen=127.0.0.1:44561
2026/12/03 21:04:38 INFO aether-edge: serving signin=http://localhost:44561 relay=http://127.0.0.1:44561 metrics=127.0.0.1:44562
2026/12/03 21:04:39 INFO relay: server enrolled server=ipgty4hvyhxupzd33yrll26rws state=unclaimed protocol=7 agent_version=dev origin=http://127.0.0.1:44561
[exit 0]

[21:04:50.919] $ tail -c 400 logs/held-1.log   # the client's side
-64k ofs-delta shallow deepen-since deepen-not deepen-relative no-progress include-tag multi_ack_detailed symref=HEAD:refs/heads/main object-format=sha1 agent=git/2.43.0
003d2ebb0b9b41dc4dd9c294d2dc249b5d10c5aa8d67 refs/heads/main
0000cloudfield edge-ssh: cli: "git-upload-pack 'ws-1mz2v3wgzh.git'" on server ipgty4hvyhxupzd33yrll26rws: wait: remote command exited without exit status or exit signal
[exit 0]

[21:04:50.924] started edge-2, pid 30691: env -i PATH=/usr/bin:/bin HOME=$W SSL_CERT_FILE=$W/fakegh-ca.pem unshare -rm sh -c mount --bind "$0" /etc/hosts && exec "$@" $W/hosts $BIN/aether-edge serve --dev-listen 127.0.0.1:44561 --metrics-listen 127.0.0.1:44562 --data $W/edge-data --signin-origin http://localhost:44561 --relay-origin http://127.0.0.1:44561 --github-client-id proof-fake-client-id --github-client-secret-file $W/gh-client-secret
[21:04:54.780] server enrolled at the new edge process, 7s after the SIGTERM
[21:04:54.857] $ tail -n +10 logs/server.log | grep edge
2026/12/03 21:04:47 WARN edge: edge is restarting (drain); reconnecting in 6.059s edge=http://127.0.0.1:44561
2026/12/03 21:04:49 INFO edge: the edge closed a relayed connection conn=b66470322125712d2caea1a9c4e629e8 error="failed to get reader: received close frame: status = StatusPolicyViolation and reason = \"server is not connected to the edge\""
2026/12/03 21:04:54 INFO edge: connected edge=http://127.0.0.1:44561 server_id=ipgty4hvyhxupzd33yrll26rws state=claimed
2026/12/03 21:04:54 INFO edge: answer to an ownership report no transfer waits for report=5f6363fd6e6114acff4712c513486f64 owner_provider=github owner_subject=1001 error=""
[exit 0]

[21:04:54.871] $ grep 'server enrolled' logs/edge-2.log
2026/12/03 21:04:54 INFO relay: server enrolled server=ipgty4hvyhxupzd33yrll26rws state=claimed protocol=7 agent_version=dev origin=http://127.0.0.1:44561
[exit 0]

[21:04:54.901] $ curl -s 127.0.0.1:44562/metrics | grep -E 'aether_edge_(splices|servers)'
aether_edge_servers{state="claimed"} 1
aether_edge_servers{state="unclaimed"} 0
aether_edge_splices 0
[exit 0]

[21:04:55.123] $ [alice-laptop] git ls-remote ssh://aether@ipgty4hvyhxupzd33yrll26rws.edge.aether.invalid/ws-1mz2v3wgzh.git   # a new relayed connection
2ebb0b9b41dc4dd9c294d2dc249b5d10c5aa8d67	HEAD
2ebb0b9b41dc4dd9c294d2dc249b5d10c5aa8d67	refs/heads/main
[exit 0]

[21:04:55.293] $ [alice-laptop] aether device list
ID              MEMBER          ACCOUNT       LABEL         STATUS    KEY                                                 LAST SEEN
dev-bdamh1zmyj  <member id>  github alice  alice-laptop  approved  SHA256:<key>  2026-12-03T21:04:55Z
[exit 0]

```

## 4. An admin revokes a device: its live relayed connection closes

```text
[21:04:55.299] started login-alice-phone, pid 30820: bash -c cd "$0" && exec "$@" $W/alice-phone/home env -i PATH=/usr/bin:/bin HOME=$W/alice-phone/home AETHER_CONFIG_DIR=$W/alice-phone/config AETHER_NO_UPDATE_CHECK=1 timeout 120 $BIN/aether login --edge http://127.0.0.1:44561 --label alice-phone --json
  (that is: [alice-phone] aether login --edge http://127.0.0.1:44561 --label alice-phone --json)
[21:04:55.515] browser (alice): curl with cookie jar
  GET http://localhost:44561/signin/github?next=/device -> 302 https://github.com/login/oauth/authorize?<client_id, PKCE challenge, state>
  GET https://github.com/login/oauth/authorize?...&login=alice (fakegh) -> 302 http://localhost:44561/signin/github/callback?<code, state>
  GET http://localhost:44561/signin/github/callback?<code, state> -> 303 http://localhost:44561/device
  POST http://localhost:44561/device user_code=<code> -> 200
  POST http://localhost:44561/device/confirm decision=approve -> 200: alice-phone is signed in. Return to your terminal.
[21:05:00.524] [alice-phone] aether login exited 0; its output:
  {"state":"pending","edge":"http://127.0.0.1:44561","signin_origin":"http://localhost:44561","user_code":"<code>","verification_uri":"http://localhost:44561/device","expires_at":"2026-12-03T21:14:55Z"}
  {"state":"signed_in","edge":"http://127.0.0.1:44561","signin_origin":"http://localhost:44561","user_code":"<code>","verification_uri":"http://localhost:44561/device","expires_at":"2026-12-03T21:14:55Z","account":{"id":"<account id>","provider":"github","subject":"1001","email":"alice@example.test","login":"alice","name":"alice","identity_at":"2026-12-03T21:04:55.699598179Z"},"device":{"id":"0afd05eb6fa05bac51c595dc65f0b568","label":"alice-phone","key":"ssh-ed25519 <key>"}}
[21:05:00.676] $ [alice-phone] aether link ipgty4hvyhxupzd33yrll26rws --edge http://127.0.0.1:44561
linked to server ipgty4hvyhxupzd33yrll26rws through 127.0.0.1:44561 as alice (super_admin)
[exit 0]

[21:05:00.687] started held-phone, pid 30912: bash -c cd "$0" && exec "$@" $W/alice-phone/home env -i PATH=/usr/bin:/bin HOME=$W/alice-phone/home AETHER_CONFIG_DIR=$W/alice-phone/config AETHER_NO_UPDATE_CHECK=1 timeout 900 $BIN/aether edge-ssh ipgty4hvyhxupzd33yrll26rws.edge.aether.invalid git-upload-pack 'ws-1mz2v3wgzh.git'
  (that is: [alice-phone] aether edge-ssh ipgty4hvyhxupzd33yrll26rws.edge.aether.invalid "git-upload-pack 'ws-1mz2v3wgzh.git'" < a FIFO nobody writes)
  held-phone output so far: 01032ebb0b9b41dc4dd9c294d2dc249b5d10c5aa8d67 HEAD.multi_ack thin-pack side-band side-band-64k ofs-delta shallow deepen-since deepen-not deepen-relative no-progress include-tag multi_ack_detailed symref=HEAD:refs/heads/main object-format=sha1 agent=git/2.43.0 003d2ebb0b9b41dc4dd9c294d2dc249b5d10c5aa8
[21:05:00.953] $ curl -s 127.0.0.1:44562/metrics | grep aether_edge_splices
aether_edge_splices 1
[exit 0]

[21:05:01.054] $ [alice-laptop] aether device list
ID              MEMBER          ACCOUNT       LABEL         STATUS      KEY                                                 LAST SEEN
dev-bdamh1zmyj  <member id>  github alice  alice-laptop  approved    SHA256:<key>  2026-12-03T21:05:01Z
dev-3e0pq0x2ah  <member id>  github alice  alice-phone   registered  SHA256:<key>  2026-12-03T21:05:00Z
[exit 0]

[21:05:01.173] $ [alice-laptop] aether device revoke dev-3e0pq0x2ah
revoked device dev-3e0pq0x2ah "alice-phone" of member <member id>
[exit 0]

[21:05:01.180] held-phone (pid 30912) ended within 0s of the revoke
[21:05:01.182] held-phone exit status 0
[21:05:01.205] $ tail -c 400 logs/held-phone.log
-64k ofs-delta shallow deepen-since deepen-not deepen-relative no-progress include-tag multi_ack_detailed symref=HEAD:refs/heads/main object-format=sha1 agent=git/2.43.0
003d2ebb0b9b41dc4dd9c294d2dc249b5d10c5aa8d67 refs/heads/main
0000cloudfield edge-ssh: cli: "git-upload-pack 'ws-1mz2v3wgzh.git'" on server ipgty4hvyhxupzd33yrll26rws: wait: remote command exited without exit status or exit signal
[exit 0]

[21:05:01.222] $ curl -s 127.0.0.1:44562/metrics | grep aether_edge_splices
aether_edge_splices 0
[exit 0]

[21:05:04.056] $ [alice-phone] git ls-remote ssh://aether@ipgty4hvyhxupzd33yrll26rws.edge.aether.invalid/ws-1mz2v3wgzh.git   # the revoked device again
cloudfield edge-ssh: device "alice-phone" was revoked on this server
fatal: Could not read from remote repository.

Please make sure you have the correct access rights
and the repository exists.
[exit 128]

[21:05:04.118] $ [alice-laptop] aether device list
ID              MEMBER          ACCOUNT       LABEL         STATUS    KEY                                                 LAST SEEN
dev-bdamh1zmyj  <member id>  github alice  alice-laptop  approved  SHA256:<key>  2026-12-03T21:05:04Z
dev-3e0pq0x2ah  <member id>  github alice  alice-phone   revoked   SHA256:<key>  2026-12-03T21:05:00Z
[exit 0]

```

## 6. Backup while the edge runs, restore, then run origin/main's edge on the data directory

```text
[21:05:04.129] $ aether-edge accounts list --data $W/edge-data   # while the edge runs
ACCOUNT      STATE   LOGIN  EMAIL               DEVICES  SERVERS OWNED  CREATED
github:1001  active  alice  alice@example.test  2        1              2026-12-03T21:04:39Z
[exit 0]

[21:05:04.162] $ aether-edge servers list --data $W/edge-data
SERVER ID                   STATE    NAME            OWNER        OWNER LOGIN OR EMAIL  SINCE
ipgty4hvyhxupzd33yrll26rws  claimed  <sandbox>       github:1001  alice                 2026-12-03T21:04:46Z
[exit 0]

[21:05:04.230] $ aether-edge backup --data $W/edge-data --with-key $W/backups/
backed up $W/edge-data/edge.db (schema 3) to $W/backups/edge-v3-20261203T210504.173205Z.db
backed up the edge key SHA256:<key> to $W/backups/edge-v3-20261203T210504.173205Z.db.key
[exit 0]

[21:05:04.258] $ ls -l $W/backups
total 168
-rw------- 1 <user> <user> 167936 Dec  3 21:05 edge-v3-20261203T210504.173205Z.db
-rw------- 1 <user> <user>    400 Dec  3 21:05 edge-v3-20261203T210504.173205Z.db.key
[exit 0]

[21:05:04.275] $ aether-edge restore --data $W/edge-data $W/backups/edge-v3-20261203T210504.173205Z.db   # edge still running: refused
aether-edge: another aether-edge process holds the lock: $W/edge-data/edge.lock; an edge is running on $W/edge-data: stop it first (docker compose stop, or sudo systemctl stop aether-edge), then restore
[exit 1]

[21:05:04.485] edge-2 (pid 30691) exited with status 0
[21:05:04.591] $ aether-edge restore --data $W/edge-data --key $W/backups/edge-v3-20261203T210504.173205Z.db.key $W/backups/edge-v3-20261203T210504.173205Z.db
restored $W/edge-data/edge.db from $W/backups/edge-v3-20261203T210504.173205Z.db (schema 3)
restored the edge key SHA256:<key> from $W/backups/edge-v3-20261203T210504.173205Z.db.key to $W/edge-data/edge_key
saved the files it replaced: $W/edge-data/backups/edge-before-restore-20261203T210504.554589Z.db, $W/edge-data/backups/edge_key-before-restore-20261203T210504.554589Z
[exit 0]

[21:05:04.597] $ ls -l $W/edge-data $W/edge-data/backups
$W/edge-data:
total 172
drwx------ 2 <user> <user>   4096 Dec  3 21:05 backups
-rw------- 1 <user> <user> 167936 Dec  3 21:05 edge.db
-rw------- 1 <user> <user>      0 Dec  3 21:04 edge.db.lock
-rw------- 1 <user> <user>      0 Dec  3 21:04 edge.lock
-rw------- 1 <user> <user>    400 Dec  3 21:05 edge_key

$W/edge-data/backups:
total 168
-rw------- 1 <user> <user> 167936 Dec  3 21:05 edge-before-restore-20261203T210504.554589Z.db
-rw------- 1 <user> <user>    400 Dec  3 21:05 edge_key-before-restore-20261203T210504.554589Z
[exit 0]

[21:05:04.627] $ $MAINBIN/aether-edge schema --json --data $W/edge-data   # origin/main's binary
{"schema":3,"compat_floor":1,"supported":3}
[exit 0]

[21:05:04.682] $ $MAINBIN/aether-edge accounts list --data $W/edge-data
ACCOUNT      STATE   LOGIN  EMAIL               DEVICES  SERVERS OWNED  CREATED
github:1001  active  alice  alice@example.test  2        1              2026-12-03T21:04:39Z
[exit 0]

[21:05:04.697] $ $MAINBIN/aether-edge servers list --data $W/edge-data
SERVER ID                   STATE    NAME            OWNER        OWNER LOGIN OR EMAIL  SINCE
ipgty4hvyhxupzd33yrll26rws  claimed  <sandbox>       github:1001  alice                 2026-12-03T21:04:46Z
[exit 0]

[21:05:04.705] started edge-main, pid 31184: env -i PATH=/usr/bin:/bin HOME=$W SSL_CERT_FILE=$W/fakegh-ca.pem unshare -rm sh -c mount --bind "$0" /etc/hosts && exec "$@" $W/hosts $MAINBIN/aether-edge serve --dev-listen 127.0.0.1:44561 --metrics-listen 127.0.0.1:44562 --data $W/edge-data --signin-origin http://localhost:44561 --relay-origin http://127.0.0.1:44561 --github-client-id proof-fake-client-id --github-client-secret-file $W/gh-client-secret
[21:05:04.725] $ cat /proc/31184/cmdline
$MAINBIN/aether-edge serve --dev-listen 127.0.0.1:44561 --metrics-listen 127.0.0.1:44562 --data $W/edge-data --signin-origin http://localhost:44561 --relay-origin http://127.0.0.1:44561 --github-client-id proof-fake-client-id --github-client-secret-file $W/gh-client-secret 
[exit 0]

[21:05:09.262] server enrolled at origin/main's edge, 5s after it started
[21:05:09.270] $ grep -E 'serving|server enrolled' logs/edge-main.log
2026/12/03 21:05:04 INFO aether-edge: serving signin=http://localhost:44561 relay=http://127.0.0.1:44561 metrics=127.0.0.1:44562
2026/12/03 21:05:09 INFO relay: server enrolled server=ipgty4hvyhxupzd33yrll26rws state=claimed protocol=7 agent_version=dev origin=http://127.0.0.1:44561
[exit 0]

[21:05:09.438] $ [alice-laptop] git ls-remote ssh://aether@ipgty4hvyhxupzd33yrll26rws.edge.aether.invalid/ws-1mz2v3wgzh.git   # through origin/main's edge, restored data
2ebb0b9b41dc4dd9c294d2dc249b5d10c5aa8d67	HEAD
2ebb0b9b41dc4dd9c294d2dc249b5d10c5aa8d67	refs/heads/main
[exit 0]

[21:05:09.558] $ [alice-laptop] aether status
client      dev (unknown)
config      $W/alice-laptop/config/aether/config.json
edge        http://127.0.0.1:44561: signed in as alice (github), device "alice-laptop" (6292e5946333980d3ece59d08a746a36)
link        server ipgty4hvyhxupzd33yrll26rws through 127.0.0.1:44561
server      dev
member      alice (<member id>), super_admin
workspace   project (ws-1mz2v3wgzh)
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
next        cloudfield agent add <name>
[exit 0]

[21:05:09.588] $ curl -s 127.0.0.1:44562/metrics | grep -E 'aether_edge_(splices|servers)\{'
aether_edge_servers{state="claimed"} 1
aether_edge_servers{state="unclaimed"} 0
[exit 0]

```

## Teardown

```text
[21:05:09.800] server (pid 30293) exited with status 0
[21:05:10.012] edge-main (pid 31184) exited with status 0
[21:05:10.220] fakegh (pid 30233) exited with status 143
[21:05:10.222] processes this run started that still run: none
```

## Result

Wall time 184s.
Every step above passed.
