# 04. Direct connections and QUIC as alternatives for the data path

Collector 04. Every URL below was read on 2026-12-03. Pages were read through
a fetch tool that returns extracts; a quote marked (trimmed) is a part of a
longer sentence. Anything marked **inference** is my reasoning, not a source.
Nothing was measured: no run, no probe.

## 1. What Cloudfield does today (from the code)

| Fact | Where |
| --- | --- |
| Client opens a WebSocket to the edge with its device token; the edge authenticates, admits, and upgrades | `internal/edge/relay/connect.go:115-185`, `internal/edge/client/dial.go:101-141` |
| The edge sends the server an `open` with a one-use ticket and a signed grant (60 s) on the control channel; the server dials a second WebSocket back (the data socket) | `connect.go:257-325`, `connect.go:493-523`, `internal/edge/agent/relay.go:32-80`, `relay.go:94-144`, `internal/edge/proto/grant.go:31` |
| The splice is two user-space copy loops with a 32 KiB buffer each way; a read is written before the next read, so back-pressure is TCP flow control on each leg | `internal/edge/relay/splice.go:14-18`, `splice.go:24-71` |
| Every copied byte is counted against a monthly egress budget; over budget, all connections share a paced rate | `splice.go:49-62`, `splice.go:94-107`, `docs/edge.md:1962-1969` |
| A regional relay pairs the two sockets by connection id and a pass per side, and copies the same way; it holds no database, token or signing key | `internal/edge/regional/regional.go:171-345`, `docs/edge.md:1577-1589` |
| For a connection a regional relay carries, the edge no longer holds the bytes: it revokes by sending the server `close_conn`; a server cut off from the edge closes those connections itself within about 90 s | `connect.go:327-349`, `internal/edge/proto/control.go:270`, `internal/edge/agent/session.go:661-666` (the server's handler), `relay.go:170-240`, `docs/edge.md:615-621` |
| The client falls back from a regional relay to the edge and remembers the failure for 10 minutes | `dial.go:24-29`, `dial.go:58-96` |
| The client honours `HTTPS_PROXY` | `internal/edge/client/edgeclient.go:164-170` |
| The server already learns the client's address, as the edge states it | `connect.go:271-273`, `relay.go:60` |
| Limits: 48 SSH connections per server, 16 per device | `internal/edge/proto/limits.go:12,25`, `docs/edge.md:888-890` |
| An operator may put nginx in front of the edge (`--proxy-listen`), which then terminates TLS; firewall allows inbound TCP 443, TCP 80 for certbot behind nginx, and SSH on 22; no UDP | `docs/edge.md:962-974`, `docs/edge.md:1784-1790` |
| Git, control channel, terminals and `ssh` all travel on one SSH connection | `docs/networking.md:3-5` |
| Tailscale is already a documented path, and the default advice: "With no preference, use Tailscale" | `docs/networking.md:26-33` |
| Dependencies today: `coder/websocket`, `x/crypto`; no QUIC, ICE or STUN library | `go.mod:11,34` (grep for `quic`, `pion`, `tailscale` found nothing) |
| Size of the code a change would touch (non-test lines): client 1311, agent 3195, relay 3171, regional 447, proto 3107 | `wc -l` on `internal/edge/<pkg>/*.go` without `_test.go`, run 2026-12-03 |

Two points that shape everything below:

1. **The splice is not TCP-in-TCP.** The edge terminates each leg's TCP
   connection and WebSocket (and its TLS, unless nginx ends TLS in front
   under `--proxy-listen`) and copies bytes between them
   (`splice.go:46-70`, `connect.go:178-184`, `connect.go:514-520`). No TCP
   segment travels inside another TCP stream, so the "TCP meltdown" of
   tunnelled TCP does not apply. It is a split-TCP proxy. (Inference from
   the code.)
2. **The regional-relay design already took the edge out of the byte
   path.** Admission is a signed grant the server verifies
   (`relay.go:43-44`); revocation is a message to the server
   (`connect.go:343`). A direct path could reuse both unchanged in
   principle. (Inference.)

## 2. Family A: direct connection, relay as fallback

### 2.1 Tailscale (DERP, disco, peer relays)

| Question | Finding | Source |
| --- | --- | --- |
| How | Every connection starts on a DERP relay and upgrades: "You can use the connection immediately through the fallback path, while path discovery runs in parallel." | https://tailscale.com/blog/how-nat-traversal-works (2020-08-21) |
| What DERP is | "DERP routes packets to clients using curve25519 keys as addresses." "DERP is a last resort." Licence line: `SPDX-License-Identifier: BSD-3-Clause`. `MaxPacketSize = 64 << 10`, `KeepAlive = 60 * time.Second` | https://raw.githubusercontent.com/tailscale/tailscale/main/derp/derp.go |
| DERP transport | "Because DERP traffic is carried over HTTPS (TCP port 443) by design, it will succeed even when direct UDP is filtered, at the cost of higher latency." | https://tailscale.com/blog/nat-traversal-improvements-pt-1 (2025-10-15) |
| DERP cannot read | "A DERP server blindly forwards already-encrypted traffic from one device to another." | https://tailscale.com/kb/1232/derp-servers |
| Published direct share | "Internal metrics have indicated success rates for direct NAT traversal well north of 90% in typical conditions." "In other words, more than nine out of 10 connections between Tailscale nodes end up being direct P2P links." No method, sample or date range is given. The 2020 post says only "I'd estimate you could get a direct connection over 90% of the time" (trimmed) | pt-1 post above; 2020 post above |
| Share by bytes | not established: no Tailscale page read gives it | |
| Where direct fails | UDP blocked: "we've observed that the UC Berkeley guest Wi-Fi blocks all outbound UDP except for DNS traffic." Hard NAT on both sides: "To hit a 99.9% chance of success, we need each side to send 170,000 probes." CGNAT: "Mobile networks and large Internet Service Providers (ISPs) often use carrier-grade NAT (CGNAT)." "These systems tend to be very restrictive." Cloud NAT: "cloud providers' NAT services prioritize scalability and security over hole-punching friendliness." | 2020 post; pt-1 post |
| Relay quality | "DERP servers are reliable but have limited quality of service" (trimmed); "Using a relayed connection when a direct connection would be possible is one of the most common causes of performance issues." | https://tailscale.com/docs/reference/connection-types |
| Peer relays | Exist. A tailnet device relays over one UDP port; needs client 1.86 or later; tried before DERP. Public beta announced 2025-10-29, "can be enabled on all plans, including free"; "less throughput-constrained than Tailscale's managed DERP relays"; "All of this traffic, over any connection, is still end-to-end encrypted via WireGuard". The docs page read gives no beta or GA status ("Last validated Feb 4, 2026") | https://tailscale.com/docs/features/peer-relay , https://tailscale.com/blog/peer-relays-beta |
| Ports a client network must allow | TCP 443 out, UDP from 41641 to any, UDP 3478 out. With UDP blocked: "the relayed connection won't be as fast as a peer-to-peer one" (trimmed) | https://tailscale.com/docs/reference/faq/firewall-ports |
| Run your own relay | `derper --hostname=example.com`; needs HTTP 80, HTTPS 443, STUN 3478 and ICMP. Tailscale calls custom DERP "in alpha" and "an advanced operation"; it will not work behind a firewall or load balancer (the tool's paraphrase of the page's list) | https://tailscale.com/kb/1118/custom-derp-servers |
| Identity and admission | Node keys are the addresses (derp.go above). A custom DERP admits only a tailnet's nodes with `--verify-clients`, which needs `tailscaled` on the same host (custom DERP page). Peer-relay use is a grant, `tailscale.com/cap/relay` (peer-relay page) | as cited |
| What a relay costs Tailscale | not established: no figure published in the pages read | |

Using Tailscale's own code inside Cloudfield without a tailnet (its
`magicsock` and DERP packages as a library with Cloudfield's edge as the
coordinator): not established as supported; I read no source that says so.
Using Tailscale as a product is already documented (`docs/networking.md:35-118`)
and already gives direct paths to anyone who chooses it.

### 2.2 iroh (n0-computer)

| Question | Finding | Source |
| --- | --- | --- |
| How | QUIC end to end between two endpoints named by public key; "The fastest route is a direct connection, so if necessary, iroh tries to hole-punch." "Should this fail, it can fall back to an open ecosystem of public relay servers." | https://github.com/n0-computer/iroh |
| Relay | "Relays are servers that temporarily route encrypted traffic until a direct, P2P connection is feasible." "Relay servers **cannot read** any of the traffic they handle; it's encrypted end-to-end." Client needs "Outbound TCP 443 to your relay servers."; "UDP 7842 on the relay is used to learn your own public address." | https://docs.iroh.computer/concepts/relays , https://docs.iroh.computer/about/faq |
| Published direct share | Three figures, none with a method. Docs: "In practice, roughly 9 out of 10 connections go direct; the relay is only a stepping stone." 1.0 post: "It's normal to see 95% of data transferred in a connection pass directly between devices." Bindings post: "Expect a 95–99% direct connection rate, depending on your use case and where in the world you deploy." A pricing post shows one chart at a "93.10 percent direct data rate" and a worked example that assumes about 2% relayed | FAQ above; https://www.iroh.computer/blog/v1 (2026-06-15); https://www.iroh.computer/blog/iroh-language-support (2026-06-18); https://www.iroh.computer/blog/shared-relays (2026-09-08) |
| Licence | Apache-2.0 or MIT | repository page above |
| Relay self-hostable | Yes: "Anyone can self-host relays for free without permission: iroh is openly licensed."; "self-host on a server with a public IP and a DNS name pointing to it." | shared-relays post; FAQ |
| Maturity | 1.0 on 2026-06-15: "Any change that affects the wire stability of iroh will always coincide with a major release." "The public relays we run have seen more than 200 million endpoints created, in the last 30 days alone." 13.2k stars. A search result lists a 1.0.2 "iroh-relay security fix"; I did not open that post | 1.0 post; repository page |
| Go | "There's no official Go version." Official: Rust, plus Python, Node.js, Swift, Kotlin. `iroh-ffi` lists "Go (_Community maintained_)" | FAQ; 1.0 post; https://github.com/n0-computer/iroh-ffi |
| What a relay costs | n0's cost: not established. n0's prices: Pro $19/month with 100 GB and $0.09/GB after; dedicated relays $199 per region; Pro shared relays throttle at 5 MB/s; public relays are rate-limited and unauthenticated | shared-relays post |
| Identity and admission | The endpoint's key is its address ("We can also use that same key as an address we can dial"). Relay admission: public relays none; paid relays take "an expiring, endpoint-bound relay capability token" | 1.0 post; relays page |

For Cloudfield: iroh is the closest finished design to "end-to-end
encrypted, direct when possible, self-hostable relay". The blocker is the
language. Cloudfield's client and server are Go; a community-maintained Go
binding over a Rust library means cgo and a Rust build for every target
(Windows, macOS, Linux, Android). That is an inference about build cost; the
state and API coverage of the community Go binding are not established (I
did not read it).

### 2.3 ICE, STUN and TURN (WebRTC), with pion

| Question | Finding | Source |
| --- | --- | --- |
| Published share needing TURN | "we already observe that 22% of the conferences need some kind of TURN relay server." "9% of the conferences required TCP" (trimmed). Data: callstats.io customers, January 2015 to February 2016. Old, browser calls, one vendor | https://webrtchacks.com/usage-stats/ (2016-04-08) |
| Other figures | A Chrome-based figure of 17.7% is cited in search results from a Medium post; the page returned HTTP 403, so it is **not established** here. Google, Twilio and Cloudflare: no published share found. Cloudflare's TURN page states none | https://developers.cloudflare.com/realtime/turn/ |
| Relay cost as a price | Cloudflare TURN: "it costs $0.05/real-time GB outbound from Cloudflare to the TURN client." Ports offered: 3478/udp, 3478/tcp, 5349/tcp, with 443/udp, 80/tcp, 443/tcp as alternates | same page |
| Go implementation | `pion/webrtc`: MIT, v4.0.0, 16.9k stars, "No Cgo usage", "Full ICE Agent", "ICE Restart", "Trickle ICE", "TURN (UDP, TCP, DTLS and TLS)". `pion/turn`: MIT, 2.3k stars, "A toolkit for building TURN clients and servers in Go.", authentication through a handler the embedder writes | https://github.com/pion/webrtc , https://github.com/pion/turn |
| Identity and admission | ICE and TURN define none for the application. The application's own signalling channel says who may talk to whom; TURN checks a credential the application issues (pion/turn's AuthHandler) | pion/turn page; inference for the first sentence |

For Cloudfield: pion is the option that fits a Go codebase with no cgo. ICE
only finds a UDP path. SSH needs a reliable ordered stream on top, so
something must supply one: an SCTP data channel (what `pion/webrtc` gives),
or QUIC run over the path ICE found. Either is a second transport stack in
client and server. (Inference.) The edge's control channel and the connect
request already are a signalling channel between an admitted client and its
server (`connect.go:271-273`, `agent/relay.go:32`).

### 2.4 libp2p DCUtR, as an independent measurement

The only source here with a stated method: "Drawing on over 4.4 million
traversal attempts from 85,000+ distinct networks across 167 countries";
"We establish a contemporary baseline success rate of 70% ± 7.1% for the
hole-punching stage"; "yields statistically indistinguishable success rates
for both TCP and QUIC"; "with 97.6% of successful connections established on
the first attempt". (https://arxiv.org/abs/2510.27500, submitted
2025-10-31.)

Two things follow, both inferences:

- The vendors' "9 in 10" counts every pair, including pairs where one side
  has a public address or the two share a LAN. The paper's 70% is the
  hole-punch stage alone, which is the case Cloudfield's edge exists for
  ("a hotel network, a server behind home NAT": `docs/networking.md:32-33`).
  Cloudfield's own share is not established. The paper's population
  (libp2p nodes) is not Cloudfield's either, so neither figure transfers;
  the 70% is the closer analogue only because it isolates the hole-punch
  case. (The claim that the vendors' figures include public-address and
  same-LAN pairs is itself inference: no vendor page read states its
  population.)
- TCP hole punching did as well as QUIC in that data. A TCP hole punch
  would carry SSH with no new transport stack. Whether Go's TCP stack can do
  a simultaneous open reliably on Windows, macOS and Android is not
  established.

### 2.5 UDP reachability

- "Measurement studies have shown between 3% [Trammell16] and 5% [Swett16]
  of networks block all UDP traffic" (RFC 9308, September 2022,
  Informational, https://www.rfc-editor.org/rfc/rfc9308.html). Google's
  2017 figure of 4.4% of clients appears only in slides in search results;
  not read at the source, not established.
- NAT state is short-lived: "UDP applications can assume that any NAT
  binding or other state entry can expire after just thirty seconds of
  inactivity." (RFC 9308.) A direct path needs keep-alives; on a phone that
  costs battery (inference).
- Corporate networks that force an HTTP proxy: Cloudfield works there today
  through `HTTPS_PROXY` (`edgeclient.go:164-170`). An HTTP proxy does not
  carry UDP, so those clients stay on the relay (inference).
- Android on mobile data: CGNAT, "very restrictive" in Tailscale's words
  (2.1). A share for Android is not established.

### 2.6 What a direct path would take in Cloudfield

**Replaces:** the data sockets and the copy loop for the connections that
go direct (`connect.go:178-184`, `connect.go:493-523`, `splice.go:24-71`,
`agent/relay.go:94-112`, `dial.go:101-141`). **Does not replace:** GitHub
sign-in, the directory, `Authenticate` and `Admit` (`connect.go:140-152`),
the grant, the control channel, MCP connector requests and claim
connections (which never leave the edge even with regional relays:
`docs/edge.md:1515-1516`), or the splice itself, which stays as the
fallback.

| Topic | Finding (inference unless a line is cited) |
| --- | --- |
| Admission | Stays at the edge. The server already refuses any connection without a grant signed by the pinned edge key for this server, connection and kind (`agent/relay.go:43-44`). The direct handshake must carry that grant, or be bound to the device key in it, before any SSH byte |
| Revocation | Same as a regional relay: `close_conn` to the server (`connect.go:343`), and the 90-second rule when the server cannot reach the edge (`docs/edge.md:615-621`). No new loss against regional relays. Against a connection the edge itself splices, the edge can no longer cut it alone |
| "Blocked by the operator" row | Unchanged: such connections already "Stay open until they end or the edge restarts" (`docs/edge.md:613`); with a direct path an edge restart no longer ends them |
| Exposure | The server's public address becomes visible to every admitted client. Today a client sees only the edge or a relay (`dial.go:236-238`). The client's address is already told to the server (`connect.go:271-273`). Local-network candidates would add private addresses on both sides unless filtered |
| Open UDP port | No inbound firewall rule on the server, but the server process holds a UDP socket reachable through its NAT mapping. It must drop every packet that is not an authenticated handshake. New attack surface on a product whose promise is "Through an edge it opens no port at all" (`docs/networking.md:7`) |
| Latency | Removes the detour through a relay for the direct share. Regional relays already shorten the detour (`docs/edge.md:1505-1510`). The gain over a nearby regional relay is not established and should be measured before building |
| Egress at the relay | Falls by the direct share of bytes. Vendors publish 93% to 98% by bytes (2.2); for Cloudfield's pairs, not established. Whatever stays on the relay is the hard-NAT, UDP-blocked and proxy-bound clients |
| Edge metering | Direct bytes are not counted by the egress budget (`splice.go:150-153`), which is the point |
| Build | Rough count, 8 to 12 pull requests: protocol version and candidate messages (`proto`), an address-discovery service at the edge (`relay`, or `regional`), a UDP socket, path finder and reliable transport bound to the grant on the server (`agent`), the same plus a race against the relay and fallback on the client (`client`), status and error text in the CLI, docs, and a NAT test bed for the integration suite. For scale: regional relays reached `main` in 6 commits whose message names them (`git log --oneline --grep=regional`), and added no transport |
| Run | An address-discovery (STUN) endpoint on UDP at the edge or a relay. The relays stay, sized for the fallback share |
| End-to-end SSH | Survives. SSH would run inside the new transport as it runs inside the WebSocket today |
| Run your own edge | Survives only if direct is optional. With it on, the operator opens a UDP port, and nginx's HTTP proxying does not help with it. With it off, nothing changes and everything goes through the splice |
| Lock-in | pion or quic-go: MIT Go libraries, low. iroh: its wire protocol and relay, and a Rust toolchain. Tailscale code as a library: not established as supported |

## 3. Family B: QUIC, MASQUE or WebTransport between the hops

### 3.1 What each is

| Thing | Status | Source |
| --- | --- | --- |
| QUIC | RFC 9000, May 2021, Standards Track. Streams over UDP; "Only clients are able to migrate in this version of QUIC." | https://www.rfc-editor.org/rfc/rfc9000.html (first 100 000 characters read; section 9 not reached) |
| CONNECT-UDP (MASQUE) | RFC 9298, August 2022, Standards Track. "This document describes how to proxy UDP in HTTP, similar to how the HTTP CONNECT method allows proxying TCP in HTTP." Works on every HTTP version; "SHOULD be performed over HTTP/3" | https://www.rfc-editor.org/rfc/rfc9298.html |
| CONNECT-IP | RFC 9484, October 2023, Standards Track. "This document describes how to proxy IP packets in HTTP." | https://www.rfc-editor.org/rfc/rfc9484.html |
| WebTransport over HTTP/3 | Not an RFC. `draft-ietf-webtrans-http3-17`, last updated 2026-11-02, working-group state "In WG Last Call", IESG state "I-D Exists" | https://datatracker.ietf.org/doc/draft-ietf-webtrans-http3/ |

### 3.2 Go implementations

| Library | Finding | Source |
| --- | --- | --- |
| `quic-go` | MIT, 11.9k stars. Implements RFC 9000, 9001, 9002, datagrams (RFC 9221), HTTP/3 (RFC 9114), HTTP datagrams (RFC 9297). Used by Caddy, cloudflared, Syncthing, Traefik, go-libp2p. Version line near v0.60: still 0.x | https://github.com/quic-go/quic-go |
| Migration in `quic-go` | Client calls `conn.AddPath`, `path.Probe`, `path.Switch`; the application must start it. NAT rebinding: "quic-go handles this automatically, so no action is needed from the application." | https://quic-go.net/docs/quic/connection-migration/ |
| `masque-go` | MIT, 269 stars, 103 commits. "an implementation of the CONNECT-UDP protocol RFC 9298, based on quic-go"; "provides both a client and a proxy implementation". UDP only | https://github.com/quic-go/masque-go |
| `webtransport-go` | MIT, 520 stars, 301 commits. "It currently implements [draft-16] of the specification", one draft behind | https://github.com/quic-go/webtransport-go |
| Release dates and versions of the three | not established: the pages showed none | |

### 3.3 What it would and would not fix

Said plainly: **QUIC between hops does little for a single byte stream.**

| Claim | Verdict |
| --- | --- |
| Head-of-line blocking of TCP-in-TCP | Not present today: the edge terminates TCP and copies bytes (`splice.go:46-70`). SSH is one ordered stream. Put on one QUIC stream it is still one ordered stream, and a lost packet still stalls everything behind it. QUIC removes blocking between streams, and SSH multiplexes its channels itself, above the transport (`docs/networking.md:3-5`). The gain appears only if the end-to-end transport changes, so that each terminal or git transfer has its own QUIC stream. That replaces SSH as the transport, which is the first strength. (Inference) |
| A phone changing network | A real gain, and it works per hop. With QUIC between client and relay, the client leg can move to the new path while the relay keeps the server leg; SSH sees no break. The client must drive it (`AddPath`, `Probe`, `Switch`). Today the WebSocket dies with its TCP connection and SSH with it. How often that happens to Cloudfield users, and whether reconnecting is already quick enough, is not established. (Inference from 3.2) |
| 0-RTT reconnect after a relay restart | Saves a round trip on the handshake. It does not save the session: the relay keeps a connection only in memory (`connect.go:284`, `splice.go:43`), so a restart ends the SSH connection whatever the transport. (Inference) |
| Egress cost | No change. The same bytes cross the relay |
| Single host | No change. QUIC does not add a second edge |
| End-to-end SSH | Unaffected when QUIC only replaces a hop |

MASQUE matters only as the fallback of Family A: if client and server spoke
QUIC end to end, a relay could carry those UDP packets with CONNECT-UDP when
no direct path exists. That is iroh's shape, built from IETF parts.
CONNECT-IP is for IP tunnels and has no use here. WebTransport exists so a
browser can open QUIC streams; Cloudfield's clients are Go programs that can
use QUIC directly, so it adds a draft dependency and nothing else.
(Inferences.)

### 3.4 Firewalls and reverse proxies

- UDP is blocked on 3% to 5% of networks (2.5), and an HTTP proxy does not
  carry it. So the WebSocket path must stay for good. QUIC is a second
  path, never a replacement. (Inference from RFC 9308 and
  `edgeclient.go:164-170`.)
- nginx: "The `ngx_http_v3_module` module (1.25.0) provides experimental
  support for HTTP/3."; "This module is not built by default"; "The module
  is experimental, caveat emptor applies."
  (https://nginx.org/en/docs/http/ngx_http_v3_module.html.) That page
  mentions no extended CONNECT, WebTransport, datagrams or MASQUE. The
  change log from 1.31.10 (2026-11-23) back to 1.29.5 has HTTP/2 to
  backends (`ngx_http_proxy_v2_module`) and nothing on HTTP/3 to backends,
  extended CONNECT or datagrams; five of those releases carry HTTP/3
  security fixes (https://nginx.org/en/CHANGES). It does add
  `ngx_http_tunnel_module` (1.31.0), which "handles HTTP/1.1 CONNECT
  requests and establishes an end-to-end virtual connection"; its page
  names no HTTP/2, HTTP/3, extended CONNECT or CONNECT-UDP
  (https://nginx.org/en/docs/http/ngx_http_tunnel_module.html). So:
  whether nginx can pass WebTransport or CONNECT-UDP to the edge today is
  **not established, and its own documentation does not say it can**. An
  operator behind nginx (`docs/edge.md:962-974`) would have to open UDP
  around nginx to the edge, and the edge would have to end TLS itself for
  that port, which `--proxy-listen` exists to avoid.
- A regional relay ends TLS itself and nothing may sit in front of it
  (`docs/edge.md:1612-1614`), so it is the easier place for a QUIC
  listener.
- Firewall docs change from "inbound TCP 443" to TCP and UDP 443
  (`docs/edge.md:1786-1790`).

### 3.5 CPU

- Fastly, 2020-04-30, synthetic, low-end hardware: untuned QUIC "was able
  to achieve approximately 40% of TLS 1.3 over TCP" (trimmed); after
  batching (GSO), fewer ACKs and larger packets, "464 Mbps (1% faster than
  TLS 1.3 over TCP)".
  (https://www.fastly.com/blog/measuring-quic-vs-tcp-computational-efficiency)
- "QUIC is not Quick Enough over Fast Internet", WWW '24: "the
  UDP+QUIC+HTTP/3 stack suffers a data rate reduction of up to 45.2%"
  against HTTP/2 on fast links, caused by "high receiver-side processing
  overhead". (https://arxiv.org/abs/2310.09423)
- A figure for `quic-go` relaying against Go's TCP+TLS: not established.
  Nobody has measured Cloudfield's relay either way in this file. If CPU at
  the relay matters, measure both on the edge's own hardware class first.

### 3.6 Cost

Build, rough, 5 to 8 pull requests (inference): a QUIC listener in `relay`
and `regional`, a dial that races QUIC against the WebSocket and remembers a
failure as `regionalRetry` does (`dial.go:24-29`), the same in the `agent`
attach, a protocol version, migration driven from the client and the
Android shell, docs for firewall and nginx, tests. Run: a UDP port on every
edge and relay, two paths to monitor, a 0.x dependency in the security
path.

## 4. Comparison

Build cost and risk cells are inference. "n.e." is not established.

| | Tailscale-style direct + DERP | iroh | ICE/TURN with pion | QUIC / MASQUE / WebTransport between hops |
| --- | --- | --- | --- | --- |
| Replaces | Data sockets and copy loop for the direct share; splice stays as fallback | The same, plus the relay protocol and addressing by its keys | The same; edge control channel is the signalling | The WebSocket on each hop; the copy loop stays |
| Published direct share | "more than nine out of 10 connections", no method | "roughly 9 out of 10 connections"; 93% to 98% of bytes; no method | 22% of conferences needed TURN (2015-16, callstats.io) | Does not apply; all bytes stay on the relay |
| Independent check | libp2p: 70% ± 7.1% for the hole-punch stage | same | same | none |
| Build cost | 8 to 12 PRs if written on Go libraries; reuse of Tailscale's code n.e. | Rust library behind cgo on four platforms; Go binding is community-maintained; PR count n.e. | 8 to 12 PRs: `proto`, `agent`, `client`, `relay`, docs, NAT test bed | 5 to 8 PRs: `relay`, `regional`, `client`, `agent`, docs |
| Run cost | Relays for the fallback share, plus STUN on UDP | Own `iroh-relay` (free to self-host) or n0's from $19/month | Relays for the fallback share, plus STUN; or TURN at $0.05/GB from a vendor | Same relays, plus a UDP port and a second path to watch |
| Latency effect | Removes the relay detour for the direct share; gain over a regional relay n.e. | same | same | None on the path; fewer stalls on a network change |
| Egress effect | Falls by the direct share of bytes; Cloudfield's share n.e. | same | same | None |
| End-to-end SSH | Kept, inside a new transport | Kept only if SSH runs inside an iroh stream; otherwise iroh's QUIC replaces it | Kept, inside a data channel or QUIC | Kept, untouched |
| Run your own edge | Kept if direct is optional; with it, one more UDP port and no nginx for it | Operator runs `iroh-relay` beside `aether-edge`: two binaries | As Tailscale-style | Kept; UDP 443 beside TCP 443; nginx cannot be shown to proxy it |
| Lock-in | Low on own code; n.e. on Tailscale's | High: wire protocol, relay, Rust toolchain | Low: MIT, pure Go | Low to medium: MIT, `quic-go` is 0.x, WebTransport is a draft |
| Biggest risk | Server address shown to clients and a UDP socket on a product that promises no open port | cgo and Rust in a static Go binary on Windows, macOS, Linux and Android | A second transport stack to secure and keep working across NAT types nobody on the team can reproduce | Work that changes neither egress, nor the single host, nor a byte stream's behaviour |

## 5. When this is worth it for Cloudfield and when it is not

A direct path is worth building only if relay egress or relay latency is a
measured problem that regional relays do not solve. It attacks exactly those
two things and nothing else: it does not make sign-in or admission more
available, and it does not remove the relays, since somewhere between one in
ten pairs (vendors) and three in ten (the one measurement with a method)
still need them, along with every client behind an HTTP proxy or a
UDP-blocking network. Its price is a second transport stack in client and
server, the server's address shown to every admitted client, and a UDP
socket on a server whose documentation says it opens no port. People who
want direct paths can already choose Tailscale, which the docs recommend
first. QUIC between hops shows no gain on head-of-line blocking, because
the splice is not TCP-in-TCP and SSH stays one ordered stream, and no
evidence here shows a throughput gain (the CPU sources in 3.5 point the
other way; Cloudfield's relay was not measured); its one real gain is keeping a session alive when a phone changes
network, and that must be weighed against a permanent second path and a
reverse proxy that cannot be shown to carry it. A spliced TCP relay with
regional relays may well be good enough. The evidence that would decide:
(1) the edge's bytes per month and their price against the budget
(`aether_edge_egress_month_bytes`, `docs/edge.md:1962-1983`), from the
operator, since I may not probe the hosted edge; (2) round-trip time through
the nearest regional relay against a direct path for real pairs, which
`edge status` already half-measures (`docs/edge.md:1771-1778`); (3) the
share of Cloudfield servers and clients whose NAT allows a hole punch, which
a passive address-discovery probe could report before any transport is
built; (4) how often sessions die from a network change on phones. If (1)
and (2) are small, keep the splice and add relays. If (1) is large and (3)
is high, the pion-style direct path with the splice as fallback is the
option that keeps both strengths and stays in Go.

## 6. Not established

- Tailscale's direct share by bytes, its method, and what DERP costs to run.
- iroh's method behind 90%, 93%, 95% and 95–99%; the state of its community
  Go binding.
- Any recent, methodical share of WebRTC sessions on TURN. The 17.7% Chrome
  figure (HTTP 403) and Google's 4.4% UDP-blocked figure (slides only) were
  not read at the source.
- Cloudfield's own direct-capable share, its egress, and its latency through
  the edge against a regional relay or a direct path.
- CPU of `quic-go` against Go TCP+TLS for relaying.
- Whether nginx can proxy WebTransport, extended CONNECT over HTTP/3 or
  CONNECT-UDP: its documentation and recent change log do not mention any
  (only HTTP/1.1 CONNECT, through `ngx_http_tunnel_module` since 1.31.0).
- Release versions and dates of `quic-go`, `masque-go`, `webtransport-go`.
- Whether Tailscale's `magicsock`/DERP can be used as a library outside a
  tailnet.
- How the Android shell reaches the edge at the socket level; I read only
  that it has an Edge mode (`docs/local-gateway.md:82`).

## 7. Found on the way

`docs/networking.md:160-162` and `164-166` are the same paragraph twice.

## Verification

Verifier, 2026-12-03. Did not write this file. No probes, nothing run but
`grep`, `awk`, `wc`, `git log` and `curl` of two public files into
`/tmp/v04` (Tailscale `derp/derp.go`, nginx `CHANGES`).

**Repository citations checked (all of section 1, 2.6, 3.3, 3.4):** 41
file:line references opened. All say what the sentence claims, except the
two corrected below. Confirmed in particular: `splice.go:14-18` (32 KiB,
read after write), `splice.go:46-71` (pipe between two `net.Conn`, counts
before write), `agent/relay.go:43-44` (`VerifyGrant` against the pinned
edge key, scope issuer/server/conn/kind), `connect.go:343`
(`reg.send(edgeproto.CloseConn{...})`, wire type `close_conn` at
`proto/control.go:270`), `proto/grant.go:31` (`GrantTTL = 60 *
time.Second`), `limits.go:12,25` (48, 16), `dial.go:24-29` (10 min),
`edgeclient.go:164-170` (`http.ProxyFromEnvironment`),
`docs/edge.md:615-621` (about 90 s), `docs/networking.md:7` and `31`
(quotes exact), `go.mod` (no quic, pion, tailscale, stun in `go.mod` or
`go.sum`), the five `wc -l` counts (identical), 6 commits for
`git log --grep=regional`.

**Load-bearing claims:**

- Splice terminates each leg, so QUIC between hops fixes no head-of-line
  blocking: holds. The edge accepts a WebSocket per leg
  (`connect.go:178-184`, `514-520`) and copies between them; SSH channels
  share one ordered stream end to end. Precision added: behind
  `--proxy-listen` nginx, not the edge, ends TLS.
- Server verifies a signed grant; regional relays revoke by `close_conn`:
  holds; the server's handler is `agent/session.go:661-666`.
- RFC 9308 "between 3% [Trammell16] and 5% [Swett16] of networks block
  all UDP traffic" and the thirty-second NAT sentence: re-fetched, exact;
  September 2022, Informational.
- Tailscale "well north of 90%" and "more than nine out of 10": exact,
  pt-1 post 2025-10-15, no method. 2020 "over 90% of the time": exact
  (an estimate). UC Berkeley, 170,000 probes, CGNAT, cloud NAT, DERP over
  443, connection-types, firewall ports, custom DERP (alpha, advanced,
  80/443/3478/ICMP, no LB, `--verify-clients`), peer relays (1.86,
  before DERP, `tailscale.com/cap/relay`, Feb 4 2026, beta post
  2025-10-29 quotes), kb/1232 quote, derp.go lines (BSD-3-Clause, "DERP is
  a last resort.", 64 KiB, 60 s): all re-fetched and exact.
- iroh: "roughly 9 out of 10", "95% of data" (v1, 2026-06-15), "95–99%
  direct connection rate" (2026-06-18), "93.10 percent", ~2% relayed,
  $19/100 GB/$0.09/GB, $199/region, 5 MB/s (2026-09-08): exact. Worked
  sum in that post: 400 GB - 100 GB = 300 GB x $0.09 = $27 + $19 = $46,
  matches. Licence Apache-2.0 or MIT (iroh and iroh-ffi): confirmed.
  "There's no official Go version": exact; iroh-ffi lists "Go (Community
  maintained)": exact; the FAQ also names a third-party go-iroh.
- libp2p: 4.4 million attempts, 85,000+ networks, 167 countries, 70% ±
  7.1%, TCP and QUIC indistinguishable, 97.6%: exact, arXiv 2510.27500,
  submitted 2025-10-31.
- nginx `ngx_http_v3_module`: 1.25.0, experimental, not built by default,
  no extended CONNECT/WebTransport/datagrams/MASQUE/HTTP/3 upstream:
  confirmed. Five releases 1.29.5..1.31.10 with HTTP/3 security fixes:
  counted five (1.31.9, 1.31.7, 1.31.6, 1.31.2, 1.31.0). Missed by the
  collector: `ngx_http_tunnel_module` (HTTP/1.1 CONNECT only).
- WebTransport: draft-ietf-webtrans-http3-17, 2026-11-02, "In WG Last
  Call", "I-D Exists", not an RFC: confirmed. webtransport-go "implements
  draft-16": exact.
- webrtchacks 22% and 9%, Jan 2015-Feb 2016, 2016-04-08; Cloudflare TURN
  $0.05/GB and ports, no share; pion/webrtc (MIT, 16.9k, v4.0.0, bullets);
  quic-go (MIT, 11.9k, RFC list, users, v0.60 mention); quic-go migration
  docs; masque-go (MIT, 269, 103); Fastly 40% and 464 Mbps (2020-04-30);
  WWW '24 45.2% and receiver-side overhead: all re-fetched and exact.

**Claims changed:**

- Old: firewall "inbound TCP 443 only". New: TCP 443, TCP 80 for certbot
  behind nginx, SSH 22, no UDP (`docs/edge.md:1786-1790`).
- Old: revocation cites `relay.go:170-240` only. New: adds
  `proto/control.go:270` and `agent/session.go:661-666`.
- Old: "The edge terminates each TCP+TLS connection". New: each leg's TCP
  and WebSocket, and TLS unless nginx ends it under `--proxy-listen`.
- Old: nginx change log has "nothing on ... CONNECT". New: it adds
  HTTP/1.1 CONNECT (`ngx_http_tunnel_module`, 1.31.0); still nothing on
  extended CONNECT, HTTP/3 upstreams, datagrams or CONNECT-UDP. Verdict
  unchanged.
- Old: Cloudfield's share "is more likely near the lower figure than the
  higher". New: not established; populations differ; the vendors'
  population is itself inference.
- Old: QUIC between hops "not worth it for throughput". New: no evidence
  here of a throughput gain; Cloudfield's relay not measured.

**Unverified (not re-fetched by me):** RFC 9000/9298/9484 dates and quotes,
pion/turn page, iroh 1.0.2 security fix (the collector also did not open
it), the 17.7% and 4.4% figures (already marked not established).

**Judgement:** The verdict stands. It conditions any build on measurements
(egress, RTT through regional relays, NAT share, phone network changes)
rather than leaning to keep or change. Build counts (8 to 12, 5 to 8 PRs),
risk and lock-in cells are inference and marked so.
