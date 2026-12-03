# Real-process edge proof: origin/perf/edge-conn-index

- ref `origin/perf/edge-conn-index` = `4b5590fd1b681ea9157bcfd5b38a0d5355020495`; built with `go build ./cmd/aether ./cmd/aether-edge ./cmd/aether-server` (GOTOOLCHAIN=go1.26.11) from a worktree of that commit into `$BIN` = `/tmp/edge-build/real-edge-proof/bin/4b5590fd1b68`.
- run directory `$W` = `/tmp/edge-build/real-edge-proof/runs/run-9IvWWB`; host <sandbox>, 8 CPUs, load 12.03 12.26 10.13, started 2026-12-03T21:07:40Z.
- recipe: `/tmp/edge-build/real-edge-proof/run-proof.sh origin/perf/edge-conn-index /tmp/edge-build/real-edge-proof/proof-1635.md --device-limit`

## What runs, and what stands in

Separate processes, each started below with its pid: `fakegh` (stand-in for github.com and api.github.com on https://127.77.137.1:443, throwaway CA), `aether-edge serve` (the real binary, `--dev-listen` plain HTTP on 127.0.0.1:44732, metrics on 127.0.0.1:44733, own data directory `$W/edge-data`), `aether-server serve` (the real binary, SSH on 127.0.0.1:44734, `edge-url http://127.0.0.1:44732`, `edge-access account`), and the real `aether` client as one process per command, with two client installs (`alice-laptop`, `alice-phone`), each its own config directory.

Stand-ins: GitHub is `fakegh`; the edge reaches it because it runs in its own user and mount namespace (`unshare -rm`) whose `/etc/hosts` maps github.com and api.github.com to 127.77.137.1, with `SSL_CERT_FILE` naming fakegh's CA. The person's browser is `curl` with a cookie jar; at fakegh's authorize page the browser adds `login=<user>` to choose who approves. The edge serves plain HTTP on loopback (`--dev-listen`), with no TLS, nginx or public DNS. The server runs without Docker (none on this host): sessions cannot start, which nothing below needs; relayed SSH carries the server's control channel (`aether status`, `device`) and git (`git ls-remote`/`push` with `aether edge-ssh`). A held relayed connection is `aether edge-ssh <host> "git-upload-pack '<workspace>.git'"` with a stdin that never sends: the server advertises its refs and waits.

Client commands below are shown as `[device] aether ...`; each runs as `env -i PATH=/usr/bin:/bin HOME=$W/<device>/home AETHER_CONFIG_DIR=$W/<device>/config AETHER_NO_UPDATE_CHECK=1 GIT_SSH_COMMAND='$BIN/aether edge-ssh' timeout 60 $BIN/aether ...` in `$W/<device>/home`. The claim secret is replaced by `<claim-secret>`; the client never prints its device token.

## 1. Start fake GitHub, the edge and the server

```text
[21:07:40.708] started fakegh, pid 32465: /tmp/edge-build/real-edge-proof/bin/fakegh -listen 127.77.137.1:443 -ca $W/fakegh-ca.pem
[21:07:40.793] started edge-1, pid 32480: env -i PATH=/usr/bin:/bin HOME=$W SSL_CERT_FILE=$W/fakegh-ca.pem unshare -rm sh -c mount --bind "$0" /etc/hosts && exec "$@" $W/hosts $BIN/aether-edge serve --dev-listen 127.0.0.1:44732 --metrics-listen 127.0.0.1:44733 --data $W/edge-data --signin-origin http://localhost:44732 --relay-origin http://127.0.0.1:44732 --github-client-id proof-fake-client-id --github-client-secret-file $W/gh-client-secret
[21:07:41.276] $ cat /proc/32480/cmdline   # the edge's own process
$BIN/aether-edge serve --dev-listen 127.0.0.1:44732 --metrics-listen 127.0.0.1:44733 --data $W/edge-data --signin-origin http://localhost:44732 --relay-origin http://127.0.0.1:44732 --github-client-id proof-fake-client-id --github-client-secret-file $W/gh-client-secret 
Name:	aether-edge
PPid:	31314
Uid:	1000	1000	1000	1000
[exit 0]

[21:07:41.282] $ sed -n 1,3p logs/edge-1.log
2026/12/03 21:07:41 WARN aether-edge: development mode: plain HTTP, no certificates listen=127.0.0.1:44732
2026/12/03 21:07:41 INFO aether-edge: serving signin=http://localhost:44732 relay=http://127.0.0.1:44732 metrics=127.0.0.1:44733
[exit 0]

[21:07:41.286] started server, pid 32518: env -i PATH=/usr/bin:/bin HOME=$W/server-home AETHER_NO_UPDATE_CHECK=1 $BIN/aether-server serve --config $W/server.conf
[21:07:41.293] $ cat $W/server.conf
data-dir = $W/server-data
addr = 127.0.0.1:44734
edge-url = http://127.0.0.1:44732
edge-access = account
[exit 0]

[21:07:42.500] $ grep -E 'edge|serving SSH' logs/server.log
aether-server dev (unknown) serving SSH on 127.0.0.1:44734 (data dir $W/server-data) from $W/server.conf
2026/12/03 21:07:42 INFO edge: access policy policy=account
2026/12/03 21:07:42 INFO edge: pinned edge key edge=http://127.0.0.1:44732 fingerprint=SHA256:<key>
2026/12/03 21:07:42 INFO edge: connected edge=http://127.0.0.1:44732 server_id=44cf53rbvw5px5q4ehxllobvvg state=unclaimed
[exit 0]

[21:07:43.228] $ grep 'server enrolled' logs/edge-1.log
2026/12/03 21:07:42 INFO relay: server enrolled server=44cf53rbvw5px5q4ehxllobvvg state=unclaimed protocol=7 agent_version=dev origin=http://127.0.0.1:44732
[exit 0]

```

## 2. A client signs in with (fake) GitHub, claims the server and runs commands through the edge

```text
[21:07:44.764] started login-alice-laptop, pid 32574: bash -c cd "$0" && exec "$@" $W/alice-laptop/home env -i PATH=/usr/bin:/bin HOME=$W/alice-laptop/home AETHER_CONFIG_DIR=$W/alice-laptop/config AETHER_NO_UPDATE_CHECK=1 timeout 120 $BIN/aether login --edge http://127.0.0.1:44732 --label alice-laptop --json
  (that is: [alice-laptop] aether login --edge http://127.0.0.1:44732 --label alice-laptop --json)
[21:07:45.001] browser (alice): curl with cookie jar
  GET http://localhost:44732/signin/github?next=/device -> 302 https://github.com/login/oauth/authorize?<client_id, PKCE challenge, state>
  GET https://github.com/login/oauth/authorize?...&login=alice (fakegh) -> 302 http://localhost:44732/signin/github/callback?<code, state>
  GET http://localhost:44732/signin/github/callback?<code, state> -> 303 http://localhost:44732/device
  POST http://localhost:44732/device user_code=<code> -> 200
  POST http://localhost:44732/device/confirm decision=approve -> 200: alice-laptop is signed in. Return to your terminal.
[21:07:50.262] [alice-laptop] aether login exited 0; its output:
  {"state":"pending","edge":"http://127.0.0.1:44732","signin_origin":"http://localhost:44732","user_code":"<code>","verification_uri":"http://localhost:44732/device","expires_at":"2026-12-03T21:17:44Z"}
  {"state":"signed_in","edge":"http://127.0.0.1:44732","signin_origin":"http://localhost:44732","user_code":"<code>","verification_uri":"http://localhost:44732/device","expires_at":"2026-12-03T21:17:44Z","account":{"id":"<account id>","provider":"github","subject":"1001","email":"alice@example.test","login":"alice","name":"alice","identity_at":"2026-12-03T21:07:45.143607199Z"},"device":{"id":"ff21d2698ad58d93aa0eebe33eae01f4","label":"alice-laptop","key":"ssh-ed25519 <key>"}}
[21:07:50.391] $ aether-server edge claim-code --config $W/server.conf
claim link: aether://claim?edge=http%3A%2F%2F127.0.0.1%3A44732&server=44cf53rbvw5px5q4ehxllobvvg#<claim-secret> (valid for 30 min, until 2026-12-03 21:37 UTC, 5 attempts)
on your computer, paste it into the Cloudfield app: Connect, Cloudfield relay; in a terminal:
  aether login --edge http://127.0.0.1:44732
  aether link --claim 44cf53rbvw5px5q4ehxllobvvg-<claim-secret> --edge http://127.0.0.1:44732
[exit 0]

[21:07:50.680] $ [alice-laptop] aether link --claim 44cf53rbvw5px5q4ehxllobvvg-<claim-secret> --edge http://127.0.0.1:44732
claiming server 44cf53rbvw5px5q4ehxllobvvg as alice (github), the account 127.0.0.1:44732 reported when this device signed in
claimed server 44cf53rbvw5px5q4ehxllobvvg
linked to server 44cf53rbvw5px5q4ehxllobvvg through 127.0.0.1:44732 as alice (super_admin)
[exit 0]

[21:07:50.819] $ [alice-laptop] aether status
client      dev (unknown)
config      $W/alice-laptop/config/aether/config.json
edge        http://127.0.0.1:44732: signed in as alice (github), device "alice-laptop" (ff21d2698ad58d93aa0eebe33eae01f4)
link        server 44cf53rbvw5px5q4ehxllobvvg through 127.0.0.1:44732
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

[21:07:50.947] $ [alice-laptop] aether workspace init project
workspace ws-5cpfg9szjx project
[exit 0]

[21:07:51.097] $ [alice-laptop] git init -q -b main project && git -C project commit -q --allow-empty -m 'proof commit'
20cb114 proof commit
[exit 0]

[21:07:51.323] $ [alice-laptop] git -C project push ssh://aether@44cf53rbvw5px5q4ehxllobvvg.edge.aether.invalid/ws-5cpfg9szjx.git main   # GIT_SSH_COMMAND=aether edge-ssh
To ssh://44cf53rbvw5px5q4ehxllobvvg.edge.aether.invalid/ws-5cpfg9szjx.git
 * [new branch]      main -> main
[exit 0]

[21:07:51.466] $ [alice-laptop] git ls-remote ssh://aether@44cf53rbvw5px5q4ehxllobvvg.edge.aether.invalid/ws-5cpfg9szjx.git
20cb114a5fe3a1074ab0f201d92c3b5541179231	HEAD
20cb114a5fe3a1074ab0f201d92c3b5541179231	refs/heads/main
[exit 0]

[21:07:51.502] $ aether-server edge status --config $W/server.conf
edge         http://127.0.0.1:44732
edge access  account
server id    44cf53rbvw5px5q4ehxllobvvg
connector    http://127.0.0.1:44732/mcp/44cf53rbvw5px5q4ehxllobvvg  (add it to ChatGPT or Claude; get a code: cloudfield mcp)
universal    http://127.0.0.1:44732/mcp  (the connector URL for members with a GitHub account linked; cloudfield mcp prints each member's)
edge key     SHA256:<key>
owner        github alice (subject 1001)
connection   connected since 2026-12-03 21:07:42; the edge last answered 9s ago
measures     the server->edge control connection; it does not prove clients can reach the server
[exit 0]

```

## 3. Restart the edge process while a relayed connection is open

```text
[21:07:51.507] started held-1, pid 404: bash -c cd "$0" && exec "$@" $W/alice-laptop/home env -i PATH=/usr/bin:/bin HOME=$W/alice-laptop/home AETHER_CONFIG_DIR=$W/alice-laptop/config AETHER_NO_UPDATE_CHECK=1 timeout 900 $BIN/aether edge-ssh 44cf53rbvw5px5q4ehxllobvvg.edge.aether.invalid git-upload-pack 'ws-5cpfg9szjx.git'
  (that is: [alice-laptop] aether edge-ssh 44cf53rbvw5px5q4ehxllobvvg.edge.aether.invalid "git-upload-pack 'ws-5cpfg9szjx.git'" < a FIFO nobody writes)
  held-1 output so far: 010320cb114a5fe3a1074ab0f201d92c3b5541179231 HEAD.multi_ack thin-pack side-band side-band-64k ofs-delta shallow deepen-since deepen-not deepen-relative no-progress include-tag multi_ack_detailed symref=HEAD:refs/heads/main object-format=sha1 agent=git/2.43.0 003d20cb114a5fe3a1074ab0f201d92c3b5541179
[21:07:51.766] $ curl -s 127.0.0.1:44733/metrics | grep -E 'aether_edge_(splices|servers)'
aether_edge_servers{state="claimed"} 1
aether_edge_servers{state="unclaimed"} 0
aether_edge_splices 1
[exit 0]

[21:07:51.773] kill -TERM 32480   # the edge process
[21:07:53.839] held-1 (pid 404) ended, 2s after SIGTERM to the edge
[21:07:53.859] held-1 exit status 0
[21:07:53.873] $ tail -n 4 logs/edge-1.log
2026/12/03 21:07:41 WARN aether-edge: development mode: plain HTTP, no certificates listen=127.0.0.1:44732
2026/12/03 21:07:41 INFO aether-edge: serving signin=http://localhost:44732 relay=http://127.0.0.1:44732 metrics=127.0.0.1:44733
2026/12/03 21:07:42 INFO relay: server enrolled server=44cf53rbvw5px5q4ehxllobvvg state=unclaimed protocol=7 agent_version=dev origin=http://127.0.0.1:44732
[exit 0]

[21:07:53.885] $ tail -c 400 logs/held-1.log   # the client's side
-64k ofs-delta shallow deepen-since deepen-not deepen-relative no-progress include-tag multi_ack_detailed symref=HEAD:refs/heads/main object-format=sha1 agent=git/2.43.0
003d20cb114a5fe3a1074ab0f201d92c3b5541179231 refs/heads/main
0000cloudfield edge-ssh: cli: "git-upload-pack 'ws-5cpfg9szjx.git'" on server 44cf53rbvw5px5q4ehxllobvvg: wait: remote command exited without exit status or exit signal
[exit 0]

[21:07:53.888] started edge-2, pid 481: env -i PATH=/usr/bin:/bin HOME=$W SSL_CERT_FILE=$W/fakegh-ca.pem unshare -rm sh -c mount --bind "$0" /etc/hosts && exec "$@" $W/hosts $BIN/aether-edge serve --dev-listen 127.0.0.1:44732 --metrics-listen 127.0.0.1:44733 --data $W/edge-data --signin-origin http://localhost:44732 --relay-origin http://127.0.0.1:44732 --github-client-id proof-fake-client-id --github-client-secret-file $W/gh-client-secret
[21:07:58.160] server enrolled at the new edge process, 7s after the SIGTERM
[21:07:58.181] $ tail -n +10 logs/server.log | grep edge
2026/12/03 21:07:51 WARN edge: edge is restarting (drain); reconnecting in 6.153s edge=http://127.0.0.1:44732
2026/12/03 21:07:53 INFO edge: the edge closed a relayed connection conn=ac56902b2b23c15488235987ed457d27 error="failed to get reader: received close frame: status = StatusPolicyViolation and reason = \"server is not connected to the edge\""
2026/12/03 21:07:57 INFO edge: connected edge=http://127.0.0.1:44732 server_id=44cf53rbvw5px5q4ehxllobvvg state=claimed
2026/12/03 21:07:58 INFO edge: answer to an ownership report no transfer waits for report=667166737eadad691e3a697d9bbf5f20 owner_provider=github owner_subject=1001 error=""
[exit 0]

[21:07:58.198] $ grep 'server enrolled' logs/edge-2.log
2026/12/03 21:07:57 INFO relay: server enrolled server=44cf53rbvw5px5q4ehxllobvvg state=claimed protocol=7 agent_version=dev origin=http://127.0.0.1:44732
[exit 0]

[21:07:58.251] $ curl -s 127.0.0.1:44733/metrics | grep -E 'aether_edge_(splices|servers)'
aether_edge_servers{state="claimed"} 1
aether_edge_servers{state="unclaimed"} 0
aether_edge_splices 0
[exit 0]

[21:07:58.360] $ [alice-laptop] git ls-remote ssh://aether@44cf53rbvw5px5q4ehxllobvvg.edge.aether.invalid/ws-5cpfg9szjx.git   # a new relayed connection
20cb114a5fe3a1074ab0f201d92c3b5541179231	HEAD
20cb114a5fe3a1074ab0f201d92c3b5541179231	refs/heads/main
[exit 0]

[21:07:58.425] $ [alice-laptop] aether device list
ID              MEMBER          ACCOUNT       LABEL         STATUS    KEY                                                 LAST SEEN
dev-36tmkqb0qw  <member id>  github alice  alice-laptop  approved  SHA256:<key>  2026-12-03T21:07:58Z
[exit 0]

```

## 4. An admin revokes a device: its live relayed connection closes

```text
[21:07:58.429] started login-alice-phone, pid 615: bash -c cd "$0" && exec "$@" $W/alice-phone/home env -i PATH=/usr/bin:/bin HOME=$W/alice-phone/home AETHER_CONFIG_DIR=$W/alice-phone/config AETHER_NO_UPDATE_CHECK=1 timeout 120 $BIN/aether login --edge http://127.0.0.1:44732 --label alice-phone --json
  (that is: [alice-phone] aether login --edge http://127.0.0.1:44732 --label alice-phone --json)
[21:07:58.662] browser (alice): curl with cookie jar
  GET http://localhost:44732/signin/github?next=/device -> 302 https://github.com/login/oauth/authorize?<client_id, PKCE challenge, state>
  GET https://github.com/login/oauth/authorize?...&login=alice (fakegh) -> 302 http://localhost:44732/signin/github/callback?<code, state>
  GET http://localhost:44732/signin/github/callback?<code, state> -> 303 http://localhost:44732/device
  POST http://localhost:44732/device user_code=<code> -> 200
  POST http://localhost:44732/device/confirm decision=approve -> 200: alice-phone is signed in. Return to your terminal.
[21:08:06.405] [alice-phone] aether login exited 0; its output:
  {"state":"pending","edge":"http://127.0.0.1:44732","signin_origin":"http://localhost:44732","user_code":"<code>","verification_uri":"http://localhost:44732/device","expires_at":"2026-12-03T21:17:58Z"}
  {"state":"signed_in","edge":"http://127.0.0.1:44732","signin_origin":"http://localhost:44732","user_code":"<code>","verification_uri":"http://localhost:44732/device","expires_at":"2026-12-03T21:17:58Z","account":{"id":"<account id>","provider":"github","subject":"1001","email":"alice@example.test","login":"alice","name":"alice","identity_at":"2026-12-03T21:07:58.712292581Z"},"device":{"id":"69b465313773e947b30a632fa580da20","label":"alice-phone","key":"ssh-ed25519 <key>"}}
[21:08:07.085] $ [alice-phone] aether link 44cf53rbvw5px5q4ehxllobvvg --edge http://127.0.0.1:44732
linked to server 44cf53rbvw5px5q4ehxllobvvg through 127.0.0.1:44732 as alice (super_admin)
[exit 0]

[21:08:07.104] started held-phone, pid 724: bash -c cd "$0" && exec "$@" $W/alice-phone/home env -i PATH=/usr/bin:/bin HOME=$W/alice-phone/home AETHER_CONFIG_DIR=$W/alice-phone/config AETHER_NO_UPDATE_CHECK=1 timeout 900 $BIN/aether edge-ssh 44cf53rbvw5px5q4ehxllobvvg.edge.aether.invalid git-upload-pack 'ws-5cpfg9szjx.git'
  (that is: [alice-phone] aether edge-ssh 44cf53rbvw5px5q4ehxllobvvg.edge.aether.invalid "git-upload-pack 'ws-5cpfg9szjx.git'" < a FIFO nobody writes)
  held-phone output so far: 010320cb114a5fe3a1074ab0f201d92c3b5541179231 HEAD.multi_ack thin-pack side-band side-band-64k ofs-delta shallow deepen-since deepen-not deepen-relative no-progress include-tag multi_ack_detailed symref=HEAD:refs/heads/main object-format=sha1 agent=git/2.43.0 003d20cb114a5fe3a1074ab0f201d92c3b5541179
[21:08:07.360] $ curl -s 127.0.0.1:44733/metrics | grep aether_edge_splices
aether_edge_splices 1
[exit 0]

[21:08:07.486] $ [alice-laptop] aether device list
ID              MEMBER          ACCOUNT       LABEL         STATUS      KEY                                                 LAST SEEN
dev-36tmkqb0qw  <member id>  github alice  alice-laptop  approved    SHA256:<key>  2026-12-03T21:08:07Z
dev-h2hsvd1dwj  <member id>  github alice  alice-phone   registered  SHA256:<key>  2026-12-03T21:08:07Z
[exit 0]

[21:08:07.680] $ [alice-laptop] aether device revoke dev-h2hsvd1dwj
revoked device dev-h2hsvd1dwj "alice-phone" of member <member id>
[exit 0]

[21:08:07.688] held-phone (pid 724) ended within 0s of the revoke
[21:08:07.691] held-phone exit status 0
[21:08:07.707] $ tail -c 400 logs/held-phone.log
-64k ofs-delta shallow deepen-since deepen-not deepen-relative no-progress include-tag multi_ack_detailed symref=HEAD:refs/heads/main object-format=sha1 agent=git/2.43.0
003d20cb114a5fe3a1074ab0f201d92c3b5541179231 refs/heads/main
0000cloudfield edge-ssh: cli: "git-upload-pack 'ws-5cpfg9szjx.git'" on server 44cf53rbvw5px5q4ehxllobvvg: wait: remote command exited without exit status or exit signal
[exit 0]

[21:08:07.730] $ curl -s 127.0.0.1:44733/metrics | grep aether_edge_splices
aether_edge_splices 0
[exit 0]

[21:08:07.913] $ [alice-phone] git ls-remote ssh://aether@44cf53rbvw5px5q4ehxllobvvg.edge.aether.invalid/ws-5cpfg9szjx.git   # the revoked device again
cloudfield edge-ssh: device "alice-phone" was revoked on this server
fatal: Could not read from remote repository.

Please make sure you have the correct access rights
and the repository exists.
[exit 128]

[21:08:08.012] $ [alice-laptop] aether device list
ID              MEMBER          ACCOUNT       LABEL         STATUS    KEY                                                 LAST SEEN
dev-36tmkqb0qw  <member id>  github alice  alice-laptop  approved  SHA256:<key>  2026-12-03T21:08:07Z
dev-h2hsvd1dwj  <member id>  github alice  alice-phone   revoked   SHA256:<key>  2026-12-03T21:08:07Z
[exit 0]

```

## 5. One device opens more relayed connections than its limit

```text
[21:08:08.027] started lim-1, pid 863: bash -c cd "$0" && exec "$@" $W/alice-laptop/home env -i PATH=/usr/bin:/bin HOME=$W/alice-laptop/home AETHER_CONFIG_DIR=$W/alice-laptop/config AETHER_NO_UPDATE_CHECK=1 timeout 900 $BIN/aether edge-ssh 44cf53rbvw5px5q4ehxllobvvg.edge.aether.invalid git-upload-pack 'ws-5cpfg9szjx.git'
  (that is: [alice-laptop] aether edge-ssh 44cf53rbvw5px5q4ehxllobvvg.edge.aether.invalid "git-upload-pack 'ws-5cpfg9szjx.git'" < a FIFO nobody writes)
[21:08:08.284] started lim-2, pid 891: bash -c cd "$0" && exec "$@" $W/alice-laptop/home env -i PATH=/usr/bin:/bin HOME=$W/alice-laptop/home AETHER_CONFIG_DIR=$W/alice-laptop/config AETHER_NO_UPDATE_CHECK=1 timeout 900 $BIN/aether edge-ssh 44cf53rbvw5px5q4ehxllobvvg.edge.aether.invalid git-upload-pack 'ws-5cpfg9szjx.git'
  (that is: [alice-laptop] aether edge-ssh 44cf53rbvw5px5q4ehxllobvvg.edge.aether.invalid "git-upload-pack 'ws-5cpfg9szjx.git'" < a FIFO nobody writes)
[21:08:08.522] started lim-3, pid 918: bash -c cd "$0" && exec "$@" $W/alice-laptop/home env -i PATH=/usr/bin:/bin HOME=$W/alice-laptop/home AETHER_CONFIG_DIR=$W/alice-laptop/config AETHER_NO_UPDATE_CHECK=1 timeout 900 $BIN/aether edge-ssh 44cf53rbvw5px5q4ehxllobvvg.edge.aether.invalid git-upload-pack 'ws-5cpfg9szjx.git'
  (that is: [alice-laptop] aether edge-ssh 44cf53rbvw5px5q4ehxllobvvg.edge.aether.invalid "git-upload-pack 'ws-5cpfg9szjx.git'" < a FIFO nobody writes)
[21:08:10.804] started lim-4, pid 947: bash -c cd "$0" && exec "$@" $W/alice-laptop/home env -i PATH=/usr/bin:/bin HOME=$W/alice-laptop/home AETHER_CONFIG_DIR=$W/alice-laptop/config AETHER_NO_UPDATE_CHECK=1 timeout 900 $BIN/aether edge-ssh 44cf53rbvw5px5q4ehxllobvvg.edge.aether.invalid git-upload-pack 'ws-5cpfg9szjx.git'
  (that is: [alice-laptop] aether edge-ssh 44cf53rbvw5px5q4ehxllobvvg.edge.aether.invalid "git-upload-pack 'ws-5cpfg9szjx.git'" < a FIFO nobody writes)
[21:08:11.075] $ curl -s 127.0.0.1:44733/metrics | grep aether_edge_splices   # after 4 held
aether_edge_splices 4
[exit 0]

[21:08:11.080] started lim-5, pid 984: bash -c cd "$0" && exec "$@" $W/alice-laptop/home env -i PATH=/usr/bin:/bin HOME=$W/alice-laptop/home AETHER_CONFIG_DIR=$W/alice-laptop/config AETHER_NO_UPDATE_CHECK=1 timeout 900 $BIN/aether edge-ssh 44cf53rbvw5px5q4ehxllobvvg.edge.aether.invalid git-upload-pack 'ws-5cpfg9szjx.git'
  (that is: [alice-laptop] aether edge-ssh 44cf53rbvw5px5q4ehxllobvvg.edge.aether.invalid "git-upload-pack 'ws-5cpfg9szjx.git'" < a FIFO nobody writes)
[21:08:11.307] started lim-6, pid 1011: bash -c cd "$0" && exec "$@" $W/alice-laptop/home env -i PATH=/usr/bin:/bin HOME=$W/alice-laptop/home AETHER_CONFIG_DIR=$W/alice-laptop/config AETHER_NO_UPDATE_CHECK=1 timeout 900 $BIN/aether edge-ssh 44cf53rbvw5px5q4ehxllobvvg.edge.aether.invalid git-upload-pack 'ws-5cpfg9szjx.git'
  (that is: [alice-laptop] aether edge-ssh 44cf53rbvw5px5q4ehxllobvvg.edge.aether.invalid "git-upload-pack 'ws-5cpfg9szjx.git'" < a FIFO nobody writes)
[21:08:11.529] started lim-7, pid 1039: bash -c cd "$0" && exec "$@" $W/alice-laptop/home env -i PATH=/usr/bin:/bin HOME=$W/alice-laptop/home AETHER_CONFIG_DIR=$W/alice-laptop/config AETHER_NO_UPDATE_CHECK=1 timeout 900 $BIN/aether edge-ssh 44cf53rbvw5px5q4ehxllobvvg.edge.aether.invalid git-upload-pack 'ws-5cpfg9szjx.git'
  (that is: [alice-laptop] aether edge-ssh 44cf53rbvw5px5q4ehxllobvvg.edge.aether.invalid "git-upload-pack 'ws-5cpfg9szjx.git'" < a FIFO nobody writes)
[21:08:11.797] started lim-8, pid 1066: bash -c cd "$0" && exec "$@" $W/alice-laptop/home env -i PATH=/usr/bin:/bin HOME=$W/alice-laptop/home AETHER_CONFIG_DIR=$W/alice-laptop/config AETHER_NO_UPDATE_CHECK=1 timeout 900 $BIN/aether edge-ssh 44cf53rbvw5px5q4ehxllobvvg.edge.aether.invalid git-upload-pack 'ws-5cpfg9szjx.git'
  (that is: [alice-laptop] aether edge-ssh 44cf53rbvw5px5q4ehxllobvvg.edge.aether.invalid "git-upload-pack 'ws-5cpfg9szjx.git'" < a FIFO nobody writes)
[21:08:12.069] $ curl -s 127.0.0.1:44733/metrics | grep aether_edge_splices   # after 8 held
aether_edge_splices 8
[exit 0]

[21:08:12.074] started lim-9, pid 1104: bash -c cd "$0" && exec "$@" $W/alice-laptop/home env -i PATH=/usr/bin:/bin HOME=$W/alice-laptop/home AETHER_CONFIG_DIR=$W/alice-laptop/config AETHER_NO_UPDATE_CHECK=1 timeout 900 $BIN/aether edge-ssh 44cf53rbvw5px5q4ehxllobvvg.edge.aether.invalid git-upload-pack 'ws-5cpfg9szjx.git'
  (that is: [alice-laptop] aether edge-ssh 44cf53rbvw5px5q4ehxllobvvg.edge.aether.invalid "git-upload-pack 'ws-5cpfg9szjx.git'" < a FIFO nobody writes)
[21:08:12.309] started lim-10, pid 1134: bash -c cd "$0" && exec "$@" $W/alice-laptop/home env -i PATH=/usr/bin:/bin HOME=$W/alice-laptop/home AETHER_CONFIG_DIR=$W/alice-laptop/config AETHER_NO_UPDATE_CHECK=1 timeout 900 $BIN/aether edge-ssh 44cf53rbvw5px5q4ehxllobvvg.edge.aether.invalid git-upload-pack 'ws-5cpfg9szjx.git'
  (that is: [alice-laptop] aether edge-ssh 44cf53rbvw5px5q4ehxllobvvg.edge.aether.invalid "git-upload-pack 'ws-5cpfg9szjx.git'" < a FIFO nobody writes)
[21:08:12.592] started lim-11, pid 1162: bash -c cd "$0" && exec "$@" $W/alice-laptop/home env -i PATH=/usr/bin:/bin HOME=$W/alice-laptop/home AETHER_CONFIG_DIR=$W/alice-laptop/config AETHER_NO_UPDATE_CHECK=1 timeout 900 $BIN/aether edge-ssh 44cf53rbvw5px5q4ehxllobvvg.edge.aether.invalid git-upload-pack 'ws-5cpfg9szjx.git'
  (that is: [alice-laptop] aether edge-ssh 44cf53rbvw5px5q4ehxllobvvg.edge.aether.invalid "git-upload-pack 'ws-5cpfg9szjx.git'" < a FIFO nobody writes)
[21:08:13.784] started lim-12, pid 1189: bash -c cd "$0" && exec "$@" $W/alice-laptop/home env -i PATH=/usr/bin:/bin HOME=$W/alice-laptop/home AETHER_CONFIG_DIR=$W/alice-laptop/config AETHER_NO_UPDATE_CHECK=1 timeout 900 $BIN/aether edge-ssh 44cf53rbvw5px5q4ehxllobvvg.edge.aether.invalid git-upload-pack 'ws-5cpfg9szjx.git'
  (that is: [alice-laptop] aether edge-ssh 44cf53rbvw5px5q4ehxllobvvg.edge.aether.invalid "git-upload-pack 'ws-5cpfg9szjx.git'" < a FIFO nobody writes)
[21:08:14.976] $ curl -s 127.0.0.1:44733/metrics | grep aether_edge_splices   # after 12 held
aether_edge_splices 12
[exit 0]

[21:08:14.989] started lim-13, pid 1237: bash -c cd "$0" && exec "$@" $W/alice-laptop/home env -i PATH=/usr/bin:/bin HOME=$W/alice-laptop/home AETHER_CONFIG_DIR=$W/alice-laptop/config AETHER_NO_UPDATE_CHECK=1 timeout 900 $BIN/aether edge-ssh 44cf53rbvw5px5q4ehxllobvvg.edge.aether.invalid git-upload-pack 'ws-5cpfg9szjx.git'
  (that is: [alice-laptop] aether edge-ssh 44cf53rbvw5px5q4ehxllobvvg.edge.aether.invalid "git-upload-pack 'ws-5cpfg9szjx.git'" < a FIFO nobody writes)
[21:08:15.203] started lim-14, pid 1265: bash -c cd "$0" && exec "$@" $W/alice-laptop/home env -i PATH=/usr/bin:/bin HOME=$W/alice-laptop/home AETHER_CONFIG_DIR=$W/alice-laptop/config AETHER_NO_UPDATE_CHECK=1 timeout 900 $BIN/aether edge-ssh 44cf53rbvw5px5q4ehxllobvvg.edge.aether.invalid git-upload-pack 'ws-5cpfg9szjx.git'
  (that is: [alice-laptop] aether edge-ssh 44cf53rbvw5px5q4ehxllobvvg.edge.aether.invalid "git-upload-pack 'ws-5cpfg9szjx.git'" < a FIFO nobody writes)
[21:08:15.437] started lim-15, pid 1291: bash -c cd "$0" && exec "$@" $W/alice-laptop/home env -i PATH=/usr/bin:/bin HOME=$W/alice-laptop/home AETHER_CONFIG_DIR=$W/alice-laptop/config AETHER_NO_UPDATE_CHECK=1 timeout 900 $BIN/aether edge-ssh 44cf53rbvw5px5q4ehxllobvvg.edge.aether.invalid git-upload-pack 'ws-5cpfg9szjx.git'
  (that is: [alice-laptop] aether edge-ssh 44cf53rbvw5px5q4ehxllobvvg.edge.aether.invalid "git-upload-pack 'ws-5cpfg9szjx.git'" < a FIFO nobody writes)
[21:08:15.684] started lim-16, pid 1317: bash -c cd "$0" && exec "$@" $W/alice-laptop/home env -i PATH=/usr/bin:/bin HOME=$W/alice-laptop/home AETHER_CONFIG_DIR=$W/alice-laptop/config AETHER_NO_UPDATE_CHECK=1 timeout 900 $BIN/aether edge-ssh 44cf53rbvw5px5q4ehxllobvvg.edge.aether.invalid git-upload-pack 'ws-5cpfg9szjx.git'
  (that is: [alice-laptop] aether edge-ssh 44cf53rbvw5px5q4ehxllobvvg.edge.aether.invalid "git-upload-pack 'ws-5cpfg9szjx.git'" < a FIFO nobody writes)
[21:08:15.914] $ curl -s 127.0.0.1:44733/metrics | grep aether_edge_splices   # after 16 held
aether_edge_splices 16
[exit 0]

[21:08:15.919] started lim-17, pid 1352: bash -c cd "$0" && exec "$@" $W/alice-laptop/home env -i PATH=/usr/bin:/bin HOME=$W/alice-laptop/home AETHER_CONFIG_DIR=$W/alice-laptop/config AETHER_NO_UPDATE_CHECK=1 timeout 900 $BIN/aether edge-ssh 44cf53rbvw5px5q4ehxllobvvg.edge.aether.invalid git-upload-pack 'ws-5cpfg9szjx.git'
  (that is: [alice-laptop] aether edge-ssh 44cf53rbvw5px5q4ehxllobvvg.edge.aether.invalid "git-upload-pack 'ws-5cpfg9szjx.git'" < a FIFO nobody writes)
[21:08:16.159] lim-17 exit status 0
[21:08:16.165] $ cat logs/lim-17.log   # connection 17 of one device
cloudfield edge-ssh: connect to server 44cf53rbvw5px5q4ehxllobvvg: 127.0.0.1:44732 refused: connection limit reached (HTTP 429)
[exit 0]

[21:08:16.170] held open at once by alice-laptop: 16; refused: connection 17
[21:08:16.182] $ curl -s 127.0.0.1:44733/metrics | grep -E 'aether_edge_(splices|refusals)'
aether_edge_splices 16
aether_edge_refusals_total{reason="connection limit reached"} 1
[exit 0]

[21:08:16.233] $ [alice-laptop] git ls-remote ssh://aether@44cf53rbvw5px5q4ehxllobvvg.edge.aether.invalid/ws-5cpfg9szjx.git   # one more while the 16 are held
cloudfield edge-ssh: connect to server 44cf53rbvw5px5q4ehxllobvvg: 127.0.0.1:44732 refused: connection limit reached (HTTP 429)
fatal: Could not read from remote repository.

Please make sure you have the correct access rights
and the repository exists.
[exit 128]

[21:08:16.476] lim-1 (pid 863) exited with status 143
[21:08:16.809] lim-2 (pid 891) exited with status 143
[21:08:18.683] lim-3 (pid 918) exited with status 143
[21:08:18.897] lim-4 (pid 947) exited with status 143
[21:08:19.106] lim-5 (pid 984) exited with status 143
[21:08:19.328] lim-6 (pid 1011) exited with status 143
[21:08:19.605] lim-7 (pid 1039) exited with status 143
[21:08:19.821] lim-8 (pid 1066) exited with status 143
[21:08:20.032] lim-9 (pid 1104) exited with status 143
[21:08:20.261] lim-10 (pid 1134) exited with status 143
[21:08:21.656] lim-11 (pid 1162) exited with status 143
[21:08:22.600] lim-12 (pid 1189) exited with status 143
[21:08:22.824] lim-13 (pid 1237) exited with status 143
[21:08:23.042] lim-14 (pid 1265) exited with status 143
[21:08:23.277] lim-15 (pid 1291) exited with status 143
[21:08:23.485] lim-16 (pid 1317) exited with status 143
[21:08:23.487] stopped the 16 held clients (SIGTERM by pid)
[21:08:23.573] $ curl -s 127.0.0.1:44733/metrics | grep aether_edge_splices   # after they closed
aether_edge_splices 0
[exit 0]

[21:08:23.703] $ [alice-laptop] git ls-remote ssh://aether@44cf53rbvw5px5q4ehxllobvvg.edge.aether.invalid/ws-5cpfg9szjx.git   # admitted again
20cb114a5fe3a1074ab0f201d92c3b5541179231	HEAD
20cb114a5fe3a1074ab0f201d92c3b5541179231	refs/heads/main
[exit 0]

```

## Teardown

```text
[21:08:23.917] server (pid 32518) exited with status 0
[21:08:24.127] edge-2 (pid 481) exited with status 0
[21:08:25.826] fakegh (pid 32465) exited with status 143
[21:08:27.190] processes this run started that still run: none
```

## Result

Wall time 197s.
Every step above passed.
