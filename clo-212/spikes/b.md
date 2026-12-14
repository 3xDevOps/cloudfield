# Spike b: the network rule for the Assistant's sandbox

Plan part W-01: the Assistant's sandbox reaches over the network only (1) the
model vendor's hosts its agent needs (API, sign-in and token refresh) and
(2) the Cloudfield server's tool socket. Code is cited at `77f8ddec7`.
RAN = executed here and the output seen; READ = read in this repository or in
a downloaded package, with the place; DOC = an outside document, with its URL.

## Answer

**Recommended mechanism: no network device at all, plus a per-member proxy on
a unix socket.** The sandbox starts with no network interface but loopback
(Docker `--network none`; a VM with no network device). A small forwarder
inside it (a subcommand of the staged server binary, which every assistant
sandbox already mounts) listens on `127.0.0.1:3128` and pipes each connection
to `egress.sock`, a unix socket the server listens on in the member's
tool-socket directory. The server's proxy tunnels HTTP `CONNECT` only to the
running agent's host list, only to port 443, only to public addresses, and
only when the TLS ClientHello's SNI equals the `CONNECT` host and carries no
Encrypted ClientHello. The agent's own HTTP stack reaches the forwarder through
`HTTPS_PROXY`. The tool socket is already a unix socket, so the server needs no
IP route either.

Per sandbox runtime:

- **Docker (runc)**: **works with a change.** `--network none`, a unix-socket
  proxy, an SNI check and the forwarder all ran here (RAN, run 6 and run 7
  below). The assistant container never sets `NestedDocker`, so it never runs
  under Sysbox (READ `internal/runtime/docker.go:167-173`, `:389-391`). Sysbox therefore
  needs no answer of its own.
- **Session VMs (`session-runtime vm`, Cloud Hypervisor)**: **works with a
  change (not run).** The VM runtime already creates VMs with no network
  device (`Offline`, READ `internal/runtime/vm/engine.go:263-307`; used by
  dictation, `internal/runtime/vm/dictation.go:66`). It already forwards a
  unix socket at the top of a mounted root-only directory over vsock
  (READ `internal/runtime/vm/share.go:39-55`). W-01 maps the new spec field
  onto `Offline` and puts `egress.sock` beside the tool socket.
- **gVisor**: not a runtime Cloudfield supports. No `runsc` or gVisor code
  exists in `internal/` or `cmd/` (RAN `grep`).
- **Another machine (multi-machine VM hosts)**: does not apply. The assistant
  sandbox has mounts, and a host refuses a spec with mounts
  (READ `internal/runtime/vm/remote.go:466-476`), so it runs on the primary.

Per agent:

- **Claude Code (claude-agent-acp 0.86.0 with Claude Code 2.1.287)**: **works
  with a change.** The adapter does no network calls of its own (READ: no
  `fetch(` in `dist/*.js` of the 0.86.0 tarball). It runs the Claude Code
  binary, which is Bun-compiled (READ: the string `Bun v1.4.3` in
  `claude-code-linux-x64@2.1.287`). Claude Code honours `HTTPS_PROXY`
  (DOC https://code.claude.com/docs/en/network-config). Bun's `fetch` used
  `HTTPS_PROXY` with no switch (RAN, Bun 1.4.5).
- **Codex (codex-acp 2.13.0 with Codex 0.172.0)**: **works with a change, less
  certain.** The adapter's only `fetch` is a custom-gateway model listing
  (READ `dist/index.js:44794-44820` of codex-acp 2.13.0). Model traffic comes
  from the Rust `codex app-server` binary. That binary carries `reqwest-0.12.28`,
  the strings `HTTPS_PROXY`, `https_proxy`, `NO_PROXY` and `system_proxy`, and
  a tokio-tungstenite fork with `src/proxy.rs`, for its WebSocket transport
  (READ: `strings` of `vendor/x86_64-unknown-linux-musl/bin/codex`). Whether
  both its HTTP and WebSocket paths honour the variable was not run. The
  per-agent test below decides this.

Rejected mechanisms:

- **An `--internal` Docker network plus a CONNECT proxy on its gateway.**
  Works for Docker only with a host `INPUT` rule. On an internal network the
  gateway is the host, and other host ports answer there (RAN, run 1 test 7)
  until such a rule is added (RAN, run 2).
- **nftables or iptables IP sets refreshed from DNS.** Does not work. The
  OpenAI hosts and the stand-in `example.com` resolve into the same shared
  CDN ranges (RAN), so an IP rule for the vendor admits unrelated sites.
- **A transparent SNI-filtering proxy.** Works, but needs per-sandbox DNAT
  rules for no gain over the explicit proxy, which the agents honour.
- **No network, with the server relaying the vendor API.** Does not work. The
  relay must terminate TLS and so reads the vendor token, which conflicts
  with "the vendor sign-in is held by the agent process".

## What was run

Environment: Docker 29.1.3 with runc 1.3.4, installed with apt in this
session's VM (RAN `docker version`). Go 1.27.0. Images
`curlimages/curl:latest` (digest `sha256:7e4453d5…9d4c`), `node:24-alpine`
(Node v24.24.0) and `oven/bun:1-alpine` (Bun 1.4.5). The spike proxy is
`/tmp/spike-b/proxy/main.go`, 130 lines, with three modes:

- a TCP listener with a host allowlist;
- the same on a unix socket;
- `forward`, a loopback-to-unix-socket forwarder.

With `SNI_CHECK=1` it peeks the ClientHello in the tunnel and refuses a
mismatched SNI or an ECH extension (0xfe0d). `example.com` stands in for the
vendor. No model vendor API was called and no key was used.

**Run 1 and run 2 (RAN): an `--internal` Docker bridge with ICC off.** The
proxy listened on gateway `172.18.0.1:3128`. A decoy HTTP server listened on
host port 8099.

```
== 1 allowed host via proxy            http=200 remote=172.18.0.1
== 2 host not on the list via proxy    curl: (7) CONNECT tunnel failed, response 403
== 3 direct, proxy bypassed by name    curl: (6) Could not resolve host: example.com
== 4 direct to a public IP (1.1.1.1)   Failed to connect to 1.1.1.1:443 ... Could not connect to server
== 5 DNS of an outside name            ** server can't find example.org: SERVFAIL
== 6 DNS straight to 8.8.8.8           nslookup: can't connect to remote host (8.8.8.8): Network unreachable
== 7 gateway, another host port (8099) http=200
== 8 docker0 host address :8099        Could not connect to server
== 9 metadata 169.254.169.254          Could not connect to server
== 12 CONNECT example.com:22           CONNECT tunnel failed, response 403
```

The proxy logged `DENY CONNECT example.org:443 ... not on the list`. Docker's
rules for an internal bridge are all in the forward path:

```
iifname "br-52b745d9a6b2" oifname "br-52b745d9a6b2" ... drop
ip saddr != 172.18.0.0/16 oifname "br-52b745d9a6b2" ... drop
ip daddr != 172.18.0.0/16 iifname "br-52b745d9a6b2" ... drop
```

Run 2 added three host `INPUT` rules: accept established connections, accept
`tcp dport 3128` to the gateway, reject the rest from the bridge. The proxy
kept working (`http=200`; `example.org` 403). Ports 8099 and 22 on the gateway
then answered `Could not connect to server`. An IPv6 literal
(`https://[2606:4700:4700::1111]/`) also failed with `Could not connect to
server`.

**Run 3 (RAN): how each runtime's `fetch` uses the proxy variables** (on the
internal network, `HTTPS_PROXY` set):

```
node, HTTPS_PROXY only: fetch failed: EAI_AGAIN
node, HTTPS_PROXY + NODE_USE_ENV_PROXY=1: fetch status 200
bun, HTTPS_PROXY only: fetch status 200
bun, no proxy: fetch failed: EAI_AGAIN
== tool socket over a read-only bind mount
tool socket answered
```

The existing proxy environment already sets `NODE_USE_ENV_PROXY=1` beside the
proxy variables (READ `internal/egress/hosts.go:84-93`).

**Run 4 and run 5 (RAN): a CONNECT name allowlist alone, and with the SNI
check.** A Node client sent `CONNECT example.com:443`, then spoke TLS inside
the tunnel with another SNI and Host:

```
# allowlist only
CONNECT example.com: HTTP/1.1 200 Connection established
SNI=www.cloudflare.com Host=www.cloudflare.com: HTTP/1.1 200 OK title="Cloudflare: Build for the agent era"
SNI=example.com Host=www.cloudflare.com: HTTP/1.1 403 Forbidden
# with SNI_CHECK=1
SNI=example.com Host=example.com: HTTP/1.1 200 OK title="Example Domain"
SNI=www.cloudflare.com Host=www.cloudflare.com: TLS error ECONNRESET
proxy: DENY TLS in tunnel to example.com: SNI "www.cloudflare.com" ech=false
```

On a shared CDN edge, a tunnel opened for an allowed name reaches another
site when the client sends that site's SNI. The CDN refused a mismatch between
SNI and Host. A check that the SNI matches the CONNECT host closes the case.

**Run 6 (RAN): the recommended mechanism.** The container ran with
`--network none --user 1000:1000 --security-opt no-new-privileges=true`, the
proxy's unix socket read-only at `/run/egress`, and
`HTTPS_PROXY=http://127.0.0.1:3128` served by the in-container forwarder:

```
== interfaces        lo
== routes            local ::1 dev lo  metric 0
== N1 allowed host via loopback forwarder   http=200
== N2 host not on the list                  curl: (7) CONNECT tunnel failed, response 403
== N3 direct by IP 1.1.1.1                  Failed to connect to 1.1.1.1:443 ... Could not connect to server
== N4 DNS of an outside name                nslookup: can't connect to remote host (...): Network unreachable
== N5 IPv6 literal                          Failed to connect to 2606:4700:4700::1111:443 ... Could not connect to server
== N6 host port 8099 via docker0 address    Failed to connect to 172.17.0.1:8099 ... Could not connect to server
== N7 tool socket                           tool socket answered
proxy: ALLOW CONNECT example.com:443 from @ -> 172.66.147.243:443
proxy: DENY CONNECT example.org:443 from @: not on the list
```

**Run 7 (RAN): the same sandbox with each runtime's `fetch`:**

```
node24 --network none, NODE_USE_ENV_PROXY=1: fetch status 200
bun --network none: fetch status 200
```

**Destinations and CDNs (RAN `getent`, 2026-12-14):**

| Host | Resolved addresses |
|---|---|
| `api.anthropic.com`, `platform.claude.com`, `claude.ai` | `160.79.104.10` / `2607:6bc0::10` |
| `api.openai.com` | `162.159.140.245`, `172.66.0.243` |
| `auth.openai.com` | `104.18.41.241`, `172.64.146.15` |
| `chatgpt.com` | `104.18.32.47`, `172.64.155.209` |
| `example.com` (stand-in) | `104.20.23.154`, `172.66.147.243` |

The OpenAI hosts and the stand-in share the same CDN address ranges.

**How the sandbox is wired (READ):**

- Built by `assistantContainerPlan`
  (`internal/scheduler/assistant_container.go:199-285`): the standard image,
  a non-root user, `no-new-privileges` (no `Sudo`;
  `internal/runtime/docker.go:392-394`), CPU, memory and process limits, and
  an idle shell as the main process (`:58`). The adapter runs by managed exec
  (`internal/scheduler/assistant_host.go:60-71`). The next container
  (`assistant_ready.go`) comes from the same plan.
- The network is chosen by the runtime from the spec
  (`assistant_container.go:272-284`, `internal/runtime/docker.go:371-380`,
  `internal/runtime/vm/network.go:83-87`); the rule to add is a spec field
  for "no network device" (part 1 below).
- The server end is a unix socket. `assistant.sock` sits in
  `<assistant dir>/<member>/tools` (`internal/assistant/assistant.go:706-727`),
  mounted read-only at `/run/aether-assistant`
  (`assistant_container.go:262-264`, `internal/coordtransport/paths.go:24-26`).
  In a VM it crosses by vsock (`internal/runtime/vm/share.go:39-55`).
- The vendor sign-in is a file in the assistant home, which is mounted
  read-write: `.claude/.credentials.json` and `.codex/auth.json`
  (`internal/scheduler/assistant_signin.go:74`). The agent process refreshes
  it. The server checks it at start against the vendor endpoints from the
  server process, not from the sandbox (`assistant_signin.go:36-60`,
  `assistant_container.go:163-169`).
- Sign-in runs in the same container: `claude-agent-acp --cli auth login` and
  `codex login --device-auth` (`assistant_host.go:75-78`). The adapter
  install runs in a separate short-lived container that needs the npm
  registry (`assistant_container.go:399-481`).
- Mechanisms the rule can reuse:
  - The egress proxy (`internal/egress/proxy.go`), on port 3128
    (`internal/egress/hosts.go:16`). It dials only checked public addresses
    (`proxy.go:410-459`, `:485-508`), names the source by address
    (`proxy.go:298-322`), and its host list for agents is `AgentHosts`
    (`hosts.go:18-27`).
  - The internal `aether-egress` network (`docker_network.go:18-22`).
  - The VM firewall for egress taps: only the proxy port is accepted, forward
    is rejected, and IPv6 is dropped (`internal/runtime/vm/network.go:186`,
    `:200-202`, `:210`).
  - `--network none`, used for dictation (`internal/runtime/docker_dictation.go:96`).

**What each agent needs (READ and DOC):**

| Agent | Needs | Sign-in only | Can be switched off |
|---|---|---|---|
| Claude Code | `api.anthropic.com` (API, feature flags, telemetry events); `platform.claude.com` (OAuth token exchange and refresh) | `claude.ai` (account authentication) | Datadog intake hosts, by `CLAUDE_CODE_DISABLE_NONESSENTIAL_TRAFFIC`, `DISABLE_TELEMETRY` or `DISABLE_ERROR_REPORTING`; `mcp-proxy.anthropic.com`, by `ENABLE_CLAUDEAI_MCP_SERVERS=false`; `downloads.claude.ai`, `code.claude.com`, `raw.githubusercontent.com` and `registry.npmjs.org` are not needed for a turn |
| Codex | `chatgpt.com` (model traffic under a ChatGPT sign-in: `https://chatgpt.com/backend-api/codex`, READ strings); `api.openai.com` (API-key sign-in, READ strings); `auth.openai.com` (token refresh, READ `assistant_container.go:167`) | `auth.openai.com` (device sign-in) | Statsig, by `analytics.enabled = false`; feedback upload, by `feedback.enabled = false`; update checks, by `check_for_update_on_startup = false` |

Sources: Claude Code from the network-requirements table at
https://code.claude.com/docs/en/network-config (DOC). Codex from its
configuration reference at
https://learn.chatgpt.com/docs/config-file/config-reference (DOC).

## What it means for the plan

**W-01's rule, to add:**

1. `runtime.Spec` gets a field for "no network device". Docker maps it to
   `NetworkMode: "none"`; the VM runtime maps it to `Offline`. The assistant
   plan sets it. *About 60 lines with tests.*
2. The egress proxy serves a per-member unix listener, `egress.sock`, in the
   member's tool-socket directory, which is root-only and the same one the VM
   trusts for vsock forwarding. The socket names the member, so no source
   address is trusted. Its host list is the running agent's own (table
   above), narrower than `AgentHosts`. Each denial is recorded once per
   member, as for runs. *About 200 lines plus 250 of tests.*
3. Before replaying a tunnel, the proxy reads the ClientHello and requires
   the SNI to equal the `CONNECT` host and no ECH extension. *About 80 lines
   plus 120 of tests* (Go's `tls.Server` with `GetConfigForClient` as in the
   spike).
4. The sandbox's main process becomes a forwarder subcommand of the staged
   server binary in place of the idle shell. It listens on `127.0.0.1:3128`,
   pipes to `/run/aether-assistant/egress.sock`, and exits on SIGTERM.
   *About 80 lines plus 80 of tests.*
5. The assistant environment adds `HTTPS_PROXY`, `https_proxy`,
   `NODE_USE_ENV_PROXY=1`, `NO_PROXY`,
   `CLAUDE_CODE_DISABLE_NONESSENTIAL_TRAFFIC=1` and
   `ENABLE_CLAUDEAI_MCP_SERVERS=false`. A managed Codex configuration file
   sets analytics, feedback and update checks off, in the `/etc/codex`
   policy directory the plan already mounts (`assistant_container.go:38-41`).
   *About 60 lines plus 80 of tests.*
6. **A test per agent.** The Docker integration suite installs the pinned
   adapter and CLI, as the existing issuer test does
   (`assistant_container.go:160-162`). It starts the real assistant plan with a
   made-up sign-in file and a test proxy behind `egress.sock` that records
   each `CONNECT` and answers 403. It asserts that:
   - the CLI's first token refresh or API call arrives as a `CONNECT` to that
     agent's host (`platform.claude.com` or `api.anthropic.com`;
     `auth.openai.com` or `chatgpt.com`);
   - no `CONNECT` names a host outside the list;
   - a direct TCP connection to a public address and to the host fails from
     inside;
   - there is no interface but `lo`.

   It needs Docker but no other privilege, and runs in the integration job
   (merge queue), not in plain `make test`. A VM twin runs on the KVM shard.
   *About 300 lines.*
7. Docs: `docs/assistant.md` ("Where it runs": the network rule and the
   denial message) and `docs/security.md`. *About 60 lines.*

The proxy, SNI and forwarder unit tests need no privilege and run in
`make test`. No host firewall rule is needed, because the sandbox has no
route. The server needs no capability beyond what it already uses to create
containers and VMs.

**Size.** The network rule alone is about 1,000 to 1,100 lines. The 1,200 for
W-01 also covers the turn tools, the audit row, and turning off vendor memory
and user instruction files, which spike a sizes. **The estimate does not
hold.** Plan W-01 at about 2,000 lines: 1,050 for the network rule, plus
spike a's figure for the rest, if that is near the 900 the remainder implies.
Keep the risk at high. The H.7 row "network rule" is answered: W-01 is not
held, given the change above.

**For section L ("A hosted team's members affect each other").** With this
rule, a member's sandbox has no address to send from and no route to another
member's sandbox, the host, metadata services or the LAN. Its only way out is
its own socket, which names it. What remains is that an allowed vendor host
receives what the agent sends. W-01's no-shell rule keeps the agent's CLI the
only sender.

## Not tested

- **The real agents' traffic.** No agent CLI was executed (rule).
  - Claude Code's proxy support and host list are DOC plus strings of the
    `claude-code-linux-x64@2.1.287` binary. The assistant runs the binary
    carried by `@anthropic-ai/claude-agent-sdk@0.3.287`'s platform package,
    which I did not download. That it is the same build is an assumption.
  - Codex's proxy support for HTTP and for its WebSocket transport is READ
    from strings only.
  - The per-agent test in item 6 is what settles both.
- **The VM runtime.** Not run: no KVM here, and mount tests in this session
  are not allowed. That an `Offline` assistant VM still takes managed execs,
  sign-in TTYs and the forwarded `egress.sock` is READ, not RAN.
- **Codex's managed configuration.** Whether Codex 0.172.0 reads a managed
  configuration file in `/etc/codex` for `analytics`, `feedback` and
  `check_for_update_on_startup`, and that file's exact name, was not checked.
- **The sign-in flows.** Whether `claude-agent-acp --cli auth login` and
  `codex login --device-auth` need hosts beyond the table (for example
  `claude.com`) was not checked.
- **ECH.** Refusing ECH was tested only as code. No client sent ECH.
- **IPv6 on a Docker network with IPv6 enabled.** The spike network had IPv6
  off. Under `--network none` there is no IPv6 route either way (RAN).
- **The adapter install container.** The rule for it (npm registry only) is
  out of W-01's scope as written and was not looked at further.
- **Anthropic's addresses.** Whether `160.79.104.0/23` is Anthropic's own
  range rests only on the resolved address. The IP list page linked from the
  DOC above was not read.
- **Load.** Two short steps (a 1-second proxy rebuild and one container run)
  started when the one-minute load read 8.4 and 9.5, above the limit of 8.
  Every later step waited until the load was below 8.
