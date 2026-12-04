# 06. Control plane only (T3 Connect) and many small relays

Collected 2026-12-03. Every URL below was read on that date. Repository
lines are of this checkout (`main` at `6f177c29b`). `nproc` here is 8; no
measurement was run for this file, so every latency and throughput statement
is from a source or marked "not established". "Inference" marks a
conclusion I drew; "estimate" marks a build cost I guessed from the size of
past pull requests.

## 0. Cloudfield as built, in the terms this file uses

| Fact | Evidence |
| --- | --- |
| Client and server both dial out; the edge splices; SSH is end to end | `docs/edge.md:28-31` |
| The edge says who signed in; the server decides what they may do | `docs/edge.md:29-30` |
| Regional relays carry connections in place of the edge; sign-in, admission and revocation stay on the edge | `docs/edge.md:33-36` |
| The edge is one static binary with embedded SQLite | `docs/edge.md:920-921` |
| No proxy or load balancer may sit in front of the edge (it limits by client address) | `docs/edge.md:932-934` |

## A. Control plane out of the data path: T3 Connect

Source: `https://github.com/pingdotgg/t3code`, shallow clone, commit
`dfba2c3b056816d0817fc9bfa2203689fa6b4469` (committed 2026-12-02). Read as
data; nothing was run or installed. The paths the lead named exist as named.
`research/2026-11-27-multi-machine/` records nothing about T3 Code
(`grep -rn -i "t3code\|pingdotgg\|T3 Connect"` over `research/` and `docs/`
found nothing). It does record Tailscale DERP and Coder
(`research/2026-11-27-multi-machine/evidence/06-dev-environments-runners-orchestrators.md:44-48,252-253,282`),
which section B cites.

### A.1 What T3 built

| Question | Answer | Evidence (T3 repo path:line) |
| --- | --- | --- |
| Is the relay in the data path? | No. "Regular HTTP and WebSocket traffic goes directly from clients to the environment's tunnel hostname—the relay Worker is not in the data path." One exception: automation webhooks are forwarded | `docs/internals/06_t3-connect.md:4-12` |
| What is the relay? | A Cloudflare Worker with queues, a Durable Object for held webhooks, Postgres at PlanetScale through Hyperdrive, traces at Axiom; runtime secrets for Clerk, APNs and optional FCM (mobile push); T3 Chat (WorkOS) is queried for plan caps | `infra/relay/README.md:33-36,86-98,128-139`; `infra/relay/alchemy.run.ts:33-34`; `docs/internals/06_t3-connect.md:55-60` |
| Which tunnel product? | Cloudflare Tunnel. The host runs `cloudflared tunnel --no-autoupdate ... run` with `TUNNEL_TOKEN` in its environment | `apps/server/src/cloud/ManagedEndpointRuntime.ts:791-812` |
| Where does the host get `cloudflared`? | The server downloads a pinned release (`2026.10.4`) from `github.com/cloudflare/cloudflared/releases` and checks a SHA-256 | `packages/shared/src/relayClient.ts:31,107-134` |
| On whose Cloudflare account is the tunnel? | T3's. The relay Worker holds "Cloudflare Tunnel Read" and "Cloudflare Tunnel Write" and creates one tunnel per environment (`tunnels.create({ name, configSrc: "cloudflare" })`), sets its ingress, and writes a proxied CNAME `<host> -> <tunnel id>.cfargotunnel.com` in T3's zone | `infra/relay/src/environments/ManagedTunnelBinding.ts:40-46`; `ManagedEndpointProvider.ts:1318-1324,1392-1403,1446-1452`; `infra/relay/README.md:107-110` |
| What does the tunnel expose? | "only the server's own loopback HTTP origin" | `docs/internals/06_t3-connect.md:34-35` |
| How does a client get the address and credentials? | The relay stores the endpoint URLs per link. For a linked user the relay asks the environment (through the tunnel, 10 s limit, no redirects followed) to mint a one-time bootstrap credential bound to the client's DPoP key; the client redeems it "directly with the environment" for a session. "The relay never sees session tokens" | `docs/internals/06_t3-connect.md:18-21,36-37`; `infra/relay/src/environments/EnvironmentConnector.ts:135,195`; `infra/relay/src/persistence/schema.ts:73-75` |
| Who signs people in? | Clerk (a hosted identity service). The CLI uses a public PKCE OAuth client and Clerk's device grant | `docs/internals/06_t3-connect.md:3,64-69`; `docs/operations/02_connect-setup.md:9-14,20-27` |
| What does the relay store? | Environment links (user id, environment id, public key, endpoint URLs), tunnel allocations (hostname, tunnel id, DNS record id), hashed environment credentials, DPoP proof ids, mobile push tokens, agent activity rows, delivery attempts, account deletions | `infra/relay/src/persistence/schema.ts:21-225` |
| Trust in the relay | Relay and environment authenticate each other: the environment accepts only bounded, replay-guarded relay proofs; the relay verifies signed environment responses. "DPoP protects an honest exchange, not a compromised relay signing key." An opt-in setting, `requireConnectDeviceApproval`, moves trust to approved client key thumbprints | `docs/internals/06_t3-connect.md:22-33`; `SECURITY.md:101-102` |
| Tunnels per account | Default 3; a paid T3 Chat plan raises it to 10 or 100 | `packages/contracts/src/relay.ts:970-973` |
| Scale hint | "Down tunnels arrive at ~66k/day" (a comment on the sweep that deletes them) | `infra/relay/src/environments/ManagedEndpointReaper.ts:20` |
| Licence | MIT, "Copyright (c) 2026 T3 Tools Inc." | `LICENSE:1-3` |

Relay outage. The host keeps retrying its link at startup "only while the
relay itself is unavailable" (`apps/server/src/cloud/managedTunnelStartup.ts:113-118`).
Inference, from the statements above and not from a test: a client that
already holds an environment session talks to the tunnel host name and to
the environment only, so an established connection does not need the relay
and survives a relay outage; a new device cannot get a bootstrap credential
while the relay is down, and a host with no tunnel yet cannot get one. What
an established connection does need is Cloudflare and the host's
`cloudflared`. Whether a T3 client re-reads the relay on reconnect is not
established.

Who can read the bytes in T3's design. The tunnel's DNS record is
`proxied: true` (`ManagedEndpointProvider.ts:1452`) and its ingress service
is the host's loopback HTTP origin (`:1396-1401`). Cloudflare's own table
says of that service type: "Proxies incoming HTTPS requests to your local
web service over HTTP"
(https://developers.cloudflare.com/cloudflare-one/networks/connectors/cloudflare-tunnel/routing-to-tunnel/protocols/).
Inference: the client's TLS ends at Cloudflare, and T3's API and WebSocket
traffic is plain HTTP to Cloudflare. T3's repository claims no end-to-end
encryption above TLS; none was found (searched docs, `SECURITY.md`,
`apps/server/src`, `packages/shared/src`, `packages/client-runtime/src`).
T3 does have end-to-end application authentication: the environment issues
its own DPoP-bound sessions and checks a scope on every RPC
(`docs/internals/04_environment-auth.md:3-6,23-31`). That authenticates but
does not encrypt, and T3's own code says its WebSocket replay guard relies on
the transport: "Only encrypted transport prevents an active interceptor from
racing that use" (`apps/server/src/auth/EnvironmentAuth.ts:1604`), and that
transport ends at Cloudflare. So the T3 relay cannot read the data, and the
tunnel provider can.

### A.2 What T3's design depends on, and what it costs

| Dependency | On whose account | Published price or limit | URL |
| --- | --- | --- | --- |
| Cloudflare Tunnel, one per environment | T3's | "any organization can use the secure, outbound-only connection feature of the product at no cost" (post dated 2021-04-15) | https://blog.cloudflare.com/tunnel-for-everyone |
| More than 1,000 tunnels | T3's | "`cloudflared` tunnels per account: 1,000". "Tunnels for Platforms costs $4.50 per additional tunnel per month." "The first 1,000 tunnels in every account remain included at no cost." Inactive tunnels count | https://developers.cloudflare.com/cloudflare-one/account-limits/ and https://developers.cloudflare.com/tunnel/features/tunnels-for-platforms/ |
| Cloudflare Workers | T3's | Paid: "$5 USD per month" minimum, 10 million requests then $0.30 per million; "There are no additional charges for data transfer (egress) or throughput (bandwidth)." | https://developers.cloudflare.com/workers/platform/pricing/ |
| Postgres | T3's (PlanetScale) | Cheapest single node $5/month, cheapest 3-node $15/month | https://planetscale.com/pricing |
| Sign-in | T3's (Clerk) | Free to 50,000 monthly retained users; Pro USD 25/month, then $0.02 per user | https://clerk.com/pricing |
| Long-lived WebSockets through Cloudflare | Cloudflare | "When Cloudflare releases new code to its global network, we may restart servers, which terminates WebSockets connections." Idle WebSockets are closed after a period the page does not state | https://developers.cloudflare.com/network/websockets/ |
| Tunnel redundancy | Cloudflare | "`cloudflared` establishes four outbound-only connections ... to four different servers spread across at least two distinct data centers." | https://developers.cloudflare.com/cloudflare-one/networks/connectors/cloudflare-tunnel/configure-tunnels/tunnel-availability/ |

T3's doc calls the tunnel "its paid tunnel" and releases it at CLI shutdown
(`docs/internals/06_t3-connect.md:44-47`). With the $4.50 price above, the
inference is that T3 pays per live tunnel past 1,000; T3's actual bill is
not established. By list price, 10,000 live tunnels would be
9,000 x $4.50 = $40,500 a month (arithmetic on the quoted price; Enterprise
terms differ: "committed capacity or usage-based billing", same page).
Bandwidth through a tunnel has no published per-GB price that I read; the
2021 post is the only statement.

### A.3 The equivalent for Cloudfield

The edge would keep sign-in, the directory of servers, admission and
revocation, and would carry no SSH. The bytes would have to go through one
of three things:

| Bytes go through | What it is | Who can read the bytes | Third party needed |
| --- | --- | --- | --- |
| A provider tunnel per server (the T3 way) | Each Cloudfield server runs `cloudflared`; clients dial `<id>.<zone>` | SSH stays end to end if Cloudfield keeps SSH inside the WebSocket, as it does today. Cloudflare sees the same as a regional relay's host does today: addresses, timing, byte counts (`docs/edge.md:1546-1549`), not SSH. Inference | A Cloudflare account that owns every tunnel, a zone, API tokens |
| The server's own public address | Client dials the server directly | End to end | None, but the server needs an open port; Cloudfield's design is outbound-only (`docs/edge.md:22-23`) and already offers this as `--addr` links (`docs/edge.md:639-640`) |
| A regional relay | What #1397 to #1408 built | End to end; the relay's host sees metadata (`docs/edge.md:1546-1560`) | None |

Two facts make the provider-tunnel row a poor fit for Cloudfield:

1. Cloudflare's protocol table: "Non-HTTP services require installing
   `cloudflared` on the client for end users to connect"
   (https://developers.cloudflare.com/cloudflare-one/networks/connectors/cloudflare-tunnel/routing-to-tunnel/protocols/).
   Cloudfield already wraps SSH in a WebSocket (`internal/edge/relay/connect.go:178-184`),
   so it could use the HTTP service type and avoid that, but then every
   server still runs a second binary (`cloudflared`) that Cloudfield does
   not build. Inference.
2. Run-your-own-edge. Today the requirements are a Linux host, two DNS
   names and a GitHub OAuth app (`docs/edge.md:930-938`). A T3-style edge
   also needs a Cloudflare account with tunnel and DNS write tokens, and the
   self-hoster pays $4.50 per server past 1,000. T3's relay cannot be
   deployed without Cloudflare: its README lists `CLOUDFLARE_ACCOUNT_ID`,
   `CLOUDFLARE_API_TOKEN`, PlanetScale and Axiom credentials as required
   (`infra/relay/README.md:128-139`). Its contract lists three provider
   kinds, `manual`, `cloudflare_tunnel` and `t3_relay`
   (`packages/contracts/src/relay.ts:155-159`), but the only other use of
   `t3_relay` in the repository is a mobile showcase fixture
   (`apps/mobile/src/features/showcase/showcaseEnvironmentRows.ts:37`); the
   relay's provisioning code creates only Cloudflare tunnels.

| Aspect | T3-style for Cloudfield |
| --- | --- |
| Latency | Client to nearest Cloudflare data centre to the server's `cloudflared`. Likely shorter than through one edge host for far-apart users. Not measured; not established |
| Egress cost | The edge host's egress falls to near zero. No per-GB price published for tunnel traffic (above) |
| End-to-end SSH | Survives only if SSH stays inside. T3 itself does not have it |
| Run your own edge | Broken as "one binary, OAuth app, DNS": adds a provider account, tokens, and `cloudflared` on every server |
| Lock-in | High: tunnel API, `cfargotunnel.com` CNAMEs, per-tunnel price and the 1,000 limit are one vendor's |
| Build cost (estimate) | 8 to 12 pull requests: a provider package under `internal/edge/` (create, configure, delete, reap tunnels), `internal/edge/agent` (download, verify, supervise `cloudflared`), `internal/edge/client` (dial a host name per server), `internal/edge/service` and `store` (allocations), updater, docs. Calibration: regional relays were 6 pull requests and about 10,500 added lines (`gh pr list --repo 3xDevOps/cloudfield --search "regional relay"`: #1397 2141, #1398 1578, #1399 1792, #1403 4488, #1404 77, #1408 482) |
| Revocation | Changes kind. Today the edge closes a spliced connection itself (`docs/edge.md:609-611`). With bytes elsewhere, every revocation travels edge to server, as for regional relays (`docs/edge.md:615-621`) |
| Biggest risk | A provider restart or policy change ends every session at once, and the two strengths depend on a company Cloudfield does not control |

### A.4 How far regional relays already go this way

Further than the name suggests. For a handed-off connection the edge
authenticates and admits, answers `200` with the relay's origin and a pass,
and upgrades nothing (`internal/edge/relay/connect.go:167-177`). No byte of
that SSH connection crosses the edge. The edge keeps only a list entry
(`connect.go:41-46`) and the power to end it by `close_conn`
(`connect.go:334-349`). The relay "holds the edge's public key and nothing
else: no database, no account and no token" (`internal/edge/regional/regional.go:4-5`).

So for SSH, Cloudfield with regional relays is already "control plane out of
the data path", with a data plane Cloudfield ships itself. What differs from
T3:

- The edge still carries: claim connections and MCP connector requests
  (`docs/edge.md:1515-1516`); connections of servers below protocol 7, of
  clients that did not ask, of servers whose relay is down, and everything
  once the egress budget is spent (`docs/edge.md:1517-1522`); and every
  fallback (`docs/edge.md:1596-1597`).
- A connection at a relay does not outlive the edge: "A regional relay keeps
  no connection up without the edge" (`docs/edge.md:638-639`). T3's
  established connections do outlive its relay (inference, A.1). That is the
  one availability property T3 has and Cloudfield does not; option (3) in
  section B.5 is the way to get it without a provider.

## B. Many small relays, geo DNS, anycast

### B.1 Regional relays as built (#1397, #1398, #1399, #1403, #1404, #1408)

| Step | How it works | Evidence |
| --- | --- | --- |
| Listed | `AETHER_EDGE_REGIONAL_RELAYS`, comma-separated, at most 16; changing the list restarts the edge, "which ends every connection once". The edge sends the list in every `ready` | `docs/edge.md:1677-1696`; `internal/edge/proto/limits.go:60` |
| Probed | The edge does `GET /v1/relay` at start and every 20 s, 5 s limit. `up` = 200, not draining, same edge key, same origin, clock within 30 s. One failure marks it down, one success up | `internal/edge/relay/regionals.go:64-125,132-165`; `docs/edge.md:1700-1707` |
| Chosen | By the server, not the client. After each `ready` and every 10 minutes the server sends two requests to the edge and each relay on one new connection and times the second; fastest wins, the edge wins a tie; it reports the choice in `home` | `internal/edge/agent/home.go:48-123,131-172`; `internal/edge/proto/limits.go:64` |
| Client's part | None in the choice. The client sends `Aether-Edge-Regional-Relay: accept`, follows the origin the edge names, and on failure retries through the edge and asks for no relay for 10 minutes | `internal/edge/client/dial.go:26-28,58-110`; `docs/edge.md:1591-1607` |
| Handed off | The edge admits as usual, then signs two passes (server side, client side), each naming relay, connection and side, valid 60 s; sends `open` to the server and `200` with the pass to the client | `internal/edge/relay/connect.go:281-283,310-318,167-177`; `internal/edge/proto/grant.go:30-33` |
| Paired | The relay verifies each pass under the edge key, parks the server side, waits up to 10 s for the client side, copies bytes, counts them | `internal/edge/regional/regional.go:171-195,237-304,335-339` |
| Revoked | The edge cancels its list entry and sends `close_conn` to the server, which closes its side. The relay is never told | `internal/edge/relay/connect.go:334-349`; `docs/edge.md:1530-1533,1559` |
| Edge unreachable | The server closes carried connections unless a `carried` list arrives within 30 s of the control connection ending; with up to 60 s to notice silence, about 90 s | `internal/edge/proto/limits.go:55,66-70`; `docs/edge.md:617-621` |
| Counted | Each probe reads the relay's byte total and adds the difference to the edge's one monthly egress budget. The edge takes the number as reported | `internal/edge/relay/regionals.go:99-114`; `docs/edge.md:1971-1983` |
| Updated (#1408, merged 2026-12-03) | `aether-edge-update` on the relay's host pulls, checks the promotion attestation, switches, checks the release and `healthcheck --ready`, rolls back otherwise. No database, key or backup. Run relays at 02:00 UTC, before the edge's 04:00 window | `docs/edge.md:2135-2175`; `gh pr view 1408 --repo 3xDevOps/cloudfield` (+482 -63, `scripts/edge-update.sh`, `internal/edge/edgetest/upgrade_relay_test.go`) |

What still passes through the one edge:

| Through the edge | Evidence |
| --- | --- |
| Every sign-in (GitHub OAuth) | `docs/edge.md:33-36` |
| Authentication and admission of every connection, relayed or handed off | `internal/edge/relay/connect.go:139-157` |
| The control connection of every server (one WebSocket each, pinged every 20 s) | `internal/edge/relay/control.go:35-72`; `internal/edge/proto/limits.go:54-55` |
| Claim connections | `docs/edge.md:1515-1516,1607` |
| MCP connector requests | `docs/edge.md:1515-1516`; `internal/edge/relay/relay.go:3-4` |
| Every revocation | `docs/edge.md:1557-1559` |
| The bytes of every connection that was not handed off | `docs/edge.md:1512-1522` |

### B.2 Server-measured choice against Tailscale's client-measured choice

Tailscale: "The client selects a home DERP server based on latency
information." "If the DERP region becomes unreachable, the Tailscale client
selects the next closest region." "Most regions have at least three DERP
servers." A DERP server "blindly forwards already-encrypted traffic"
(https://tailscale.com/kb/1232/derp-servers). No anycast is mentioned on
that page. The control plane "carries virtually no traffic"
(https://tailscale.com/blog/how-tailscale-works). The earlier research
records the same split
(`research/2026-11-27-multi-machine/evidence/06-dev-environments-runners-orchestrators.md:252-253`).

| | Tailscale DERP | Cloudfield regional relays |
| --- | --- | --- |
| Who measures | Each node (both ends have a home region) | The server only (`home.go:48-81`) |
| Whose latency is minimised | Each node's to its own home; traffic goes "through the DERP nearest to each recipient" (how-tailscale-works) | Server to relay. The client's distance is not measured |
| On relay failure | Node picks the next region | Client falls back to the edge for 10 minutes (`dial.go:28`); server reports no relay until its next control connection (`docs/edge.md:1767-1769`) |
| Relays per region | "at least three" in most | One origin per entry, 16 entries |

Inference: the server-measured choice is right when the person sits near
their server and wrong by up to one relay hop when they do not (a server in
Europe, its owner travelling in Asia: the relay is next to the server and
the long leg is client to relay, which is the same long leg they would have
to the server anyway). A relay near the server never makes the path longer
than server-to-client plus a short detour, so the built choice is safe. No
measurement of how much a client-side measurement would gain was made: not
established.

### B.3 Geo DNS and latency DNS

Regional relays need none: the edge names the relay per connection. Geo DNS
matters for (a) the edge's own name, if there were several edges, and (b) a
single relay name that resolves by region.

| Product | Offers | Price | URL |
| --- | --- | --- | --- |
| Route 53 latency routing | Answers by lowest latency to an AWS region | Zone $0.50/month; latency queries "$0.60 per million"; geo queries $0.70 per million; health check of a non-AWS endpoint $0.75/month, each optional feature (HTTPS, fast interval) $2.00/month | https://aws.amazon.com/route53/pricing/ |
| Cloudflare Load Balancing | Standard, Geo, Dynamic (latency), Proximity, Least Outstanding Requests steering; non-Enterprise limits 20 load balancers, 20 pools, 20 endpoints, monitor interval 15 s minimum | "Starting at $5/mo". Price per endpoint and per query: not established (the pages read do not state it; the dashboard does) | https://developers.cloudflare.com/load-balancing/understand-basics/traffic-steering/steering-policies/ , https://developers.cloudflare.com/load-balancing/reference/limitations/ , https://www.cloudflare.com/plans/network-cdn/ |
| IBM NS1 Connect | Filter chains for steering | Essentials "From $108.00" a month for 100M queries, Standard "From $380.00"; the page showed a 60% promotion to 2026-12-14 and contradicts itself on included queries | https://www.ibm.com/products/ns1-connect/pricing |

Limits of DNS steering for Cloudfield (inference, from the design above):

- It picks by the resolver's location at lookup time, once. A relayed
  connection has two ends; DNS sees one. The edge's per-connection naming
  already knows the server's measured choice, which DNS cannot.
- A relay verifies that a pass names its own origin
  (`regional.go:178`) and answers `421` for any other host
  (`regional.go:153-156`). One shared name over several relays would need
  passes that name the shared origin and both sides landing on the same
  host, which DNS does not guarantee. Geo DNS for relays is therefore a
  protocol change, not a DNS record.
- DNS failover of the edge's name does work for a standby (B.5 option 1);
  its speed is the record's TTL plus the health check interval.

### B.4 Anycast

How anycast TCP behaves for long connections:

- NVIDIA's Cumulus anycast guide: "TCP applications that have longer-lived
  flows should not be used as anycast services." When the next hop changes,
  the new node "would have no connection built and would send a TCP reset
  message back to the client."
  (https://docs.nvidia.com/networking-ethernet-software/cumulus-linux-43/Network-Solutions/Anycast-Design-Guide)
- Cloudflare runs TCP on anycast and built a load balancer to keep
  connections: ECMP changes "cause rehashing events, which break
  connections to all the servers in an ECMP group"; Unimog "can maintain
  connections that last for many days" by keeping the previous server per
  bucket (https://blog.cloudflare.com/unimog-cloudflares-edge-load-balancer/).
  That is inside one data centre. What Cloudflare publishes about a route
  moving a connection between data centres: not found, not established.
  Cloudflare does say it ends WebSockets itself on code releases (A.2).
- Fly.io: "We announce global IP blocks from all of our datacenters over
  BGP, otherwise known as Anycast"; the proxy "will terminate TLS on the
  host a client connects to, and then forward the connection to the nearest
  available Machine" (https://docs.fly.io/networking/services). What Fly
  publishes about long-lived connections under route changes: nothing on
  the two pages read (services, fly-proxy). Not established.
- LinkedIn's 2015 post "TCP over IP Anycast - Pipe dream or Reality?"
  returned 404 on 2026-12-03. Its numbers are not established here.

What running anycast needs:

| Route | Needs | Price | URL |
| --- | --- | --- | --- |
| Own anycast | "Your own IP space"; "at minimum a /24 of IPv4 space, or a /48 of IPv6"; own ASN "or we can assign a private one"; Vultr: "If you plan to use multiple locations (anycast) we cannot guarantee the even distribution of connections" | Vultr's BGP price: its page returned 403; not established. The cost of a /24 and an ASN: not researched, not established | https://docs.vultr.com/configuring-bgp-on-vultr |
| Borrowed anycast (Fly.io) | Run the relay as a Fly app | Dedicated IPv4 "$2/month"; shared IPv4 and anycast IPv6 free; egress $0.02/GB in North America and Europe, $0.04 Asia Pacific, Oceania, South America, $0.12 Africa and India; smallest machine $2.19/month | https://docs.fly.io/about/pricing |

Fit with Cloudfield (inference):

- Fly's proxy sits in front of the app. The edge and a regional relay both
  require that nothing sits in front, because they limit by client address
  (`docs/edge.md:932-934,1613-1614`). On a dedicated IPv4 Fly accepts "raw
  TCP" and lets the app "handle TLS termination" (services page), but the
  client address then needs the PROXY protocol or equivalent, which the
  relay does not read. A code change.
- Anycast puts both sides of a connection at "the nearest" node, each by its
  own route. Client and server far apart land on different nodes. A relay
  pairs two sockets in one process's memory (`regional.go:77-78`), so
  anycast relays need either a per-node unicast name in the pass (which is
  what exists today) or node-to-node forwarding (which does not).
- So anycast helps only as a way to find a relay, and the edge already does
  that with better information. Its real use would be the edge's own name.

### B.5 What remains a single point, and three ways to remove it

After regional relays the single point is the edge process: sign-in,
admission of every connection, every server's control connection, claims,
MCP requests, and (by the 90 s rule) every connection at a relay.

State the edge holds in memory, which any multi-process design must share
or re-find (`internal/edge/relay/relay.go:188-253`, `control.go:36-72`,
`connect.go:24-47`):

| In memory | Why it matters across processes |
| --- | --- |
| `servers map[string]*registration`: the live control WebSocket of each server, with its chosen relay (`home`) | A client's `open` must be written to the process that holds that socket |
| `conns map[string]*relayConn`: every open connection, spliced or carried, with account and device | Revocation walks this map (`control.go:725-754`); per-server 48 and per-device 16 limits count it (`connect.go:408-421`) |
| The spliced sockets themselves | Die with the process |
| `away`, `claims`, `directories`, `revoking`, `httpWaiting`, `httpLimited`, `carriedDrops` | Short-lived coordination, per server |
| `http *http.Transport`: pooled MCP connections per server | Per process |
| `regionals`: probe state and byte baselines | Egress double-counted or missed if two processes probe |
| `pace`, `egress`: one pacer and one meter for the 256 KiB/s throttle | The budget is a global promise (`docs/edge.md:1964-1969`) |
| `addrs`: open connections per client address | Limits become per process |

On disk: `edge.db` (SQLite, one process: a second gets "another aether-edge
process holds the lock", `docs/edge.md:2026-2027`; "`flock` does not lock
across NFS", `:1990-1991`) and `edge_key`, of which "whoever holds a copy
can act as the edge" (`:1993-1994`).

**(1) Warm standby edge, replicated `edge.db`, DNS failover.**

- Build (estimate): 2 to 4 pull requests, mostly a runbook and a test:
  ship `aether-edge backup` output (`docs/edge.md:2001-2009`) or a SQLite
  replication tool to a second host that holds a copy of `edge_key`;
  health-checked DNS failover of both host names. The servers already
  reconnect on their own (`docs/edge.md:634`) with backoff 1 s to 60 s
  (`internal/edge/proto/limits.go:56-57`).
- Does not remove the outage, shortens it: every control connection and
  every spliced connection still drops, and connections at relays close if
  the gap passes 30 s after the server notices (`limits.go:66-70`).
- Risks: `edge_key` on a second host doubles where the edge can be
  impersonated from. A standby behind on replication brings back revoked
  device tokens ("Restoring an older backup brings back device tokens
  revoked since", `docs/edge.md:2016-2018`) and loses egress counts. Both
  hosts up at once (split brain) means two edges signing grants from
  diverging databases. ACME certificates for the same names on two hosts
  need DNS to point at the standby, or a shared certificate.
- Two strengths: untouched. A single-edge self-hoster ignores it: nothing
  changes in the binary.
- Run cost: one more small host and a DNS health check (Route 53: $0.75 to
  $2.75 a month per check, B.3).

**(2) Several active edge processes on one database.**

- Build (estimate): 10 or more pull requests and the largest risk in this
  file. Needs: a networked database or a replicated SQLite in place of the
  embedded one (`internal/edge/store`); a way to find which process holds a
  server's control connection and forward `open`, `close_conn`, MCP requests
  and revocation walks to it (every row of the table above); shared limits
  and one egress budget; one probe owner per relay; and a load balancer or
  DNS in front, which the address limits forbid today
  (`docs/edge.md:932-934`).
- What it buys: an edge restart or host loss drops only the control
  connections and splices on that process. Sign-in and admission stay up.
- Two strengths: SSH untouched. Run-your-own-edge is at risk: unless the
  single-process SQLite path stays the default and fully tested, a
  self-hoster inherits a database server and a cluster. Two code paths to
  keep correct for good.
- Run cost: a managed Postgres (from $15/month for three nodes at one
  vendor, A.2) or equivalent, two or more hosts, a load balancer.

**(3) Relays that outlive the edge, with signed short-lived grants.**

- What changes: today the server closes carried connections about 90 s into
  an edge outage (`docs/edge.md:617-621`). The relay itself never asks the
  edge anything after the pass (`regional.go:178`), so the rule lives
  entirely in the server (`internal/edge/agent/relay.go:183-216`). Letting
  the server keep carried connections for a stated time T without the edge
  is a change to that grace, plus, for new connections during an outage, a
  renewable signed grant the client holds and the server verifies under the
  pinned edge key.
- Build (estimate): keeping established connections for T: 2 to 3 pull
  requests (`internal/edge/agent`, `internal/edge/proto`, docs, the
  integration suite). Admitting new connections without the edge: 5 to 8
  more (grant issue and renewal in `internal/edge/relay` and `client`, a way
  for the server to learn the client's wish without the control connection,
  which today is the only path an `open` takes).
- The security trade, stated plainly: revocation "travels from the edge to
  the server" (`docs/edge.md:1559`). During an outage it cannot travel. So
  an edge-side revocation that closes relayed connections today
  (`cloudfield logout`, the Devices page, account deletion;
  `docs/edge.md:609-612`) made during or just before an outage takes
  effect up to T later instead of up to 90 s later. (An operator's
  `aether-edge accounts block` is not in this list: it already leaves
  relayed connections open "until they end or the edge restarts",
  `docs/edge.md:613`.) A server-side revocation still works ("Every
  revocation and approval made on a server works", `docs/edge.md:641`;
  closed within 3 seconds, `:610`). An attacker who can cut a server off from
  the edge but not from the relay gains T of continued access for an
  already admitted device; today they gain 90 s. With the second part
  (grants for new connections) they gain more: today a server cut off from
  the edge accepts no new connection through edge or relay, because an
  `open` only arrives on the control connection; with grants, a device
  revoked on the edge can open new connections until its last grant
  expires. That window is the grant's lifetime, a second number beside T,
  and it applies whenever the edge cannot reach the server, not only in an
  edge outage. Inference. Device tokens already never expire
  (`docs/edge.md:624-625`), so that grant lifetime would be the first
  time-bound credential that matters during an outage.
- Two strengths: SSH untouched. Run-your-own-edge untouched if T is a
  server setting with today's behaviour as default; an edge with no relays
  gains nothing and changes nothing, because its bytes die with it.
- Biggest risk: a revocation that silently does not land. It needs a
  visible state on the server ("edge unreachable, N connections kept until
  hh:mm") or it breaks the rule that the product shows what is true.

## Comparison

Build costs are estimates in pull requests; "n.e." = not established.

| Option | Replaces | Build cost | Run cost | Latency effect | Egress effect | End-to-end SSH | Run-your-own-edge | Lock-in | Biggest risk |
| --- | --- | --- | --- | --- | --- | --- | --- | --- | --- |
| T3-style control plane only (provider tunnel per server) | The edge's splice and the regional relays | 8 to 12 | First 1,000 tunnels free, then $4.50 per tunnel a month; Worker-class control plane from $5/month | Path via provider's nearest data centre; n.e. | Edge egress near zero; provider per-GB price n.e. | Kept only if SSH stays inside; provider sees metadata | Broken as one binary: needs a provider account, tokens, `cloudflared` on each server | High | Provider restart, limit or price change hits every session; strengths depend on a third party |
| Regional relays as built | Nothing; already merged | 0 | One small host per relay; egress at each relay's provider | Shorter when server and client are near a relay; server-measured; n.e. in numbers | Moves bytes off the edge host; one shared budget | Kept (`docs/edge.md:1557`) | Kept; relays optional, same binary | None | The edge stays a single point; relay list change restarts the edge |
| Regional relays + geo DNS (one relay name) | The edge naming the relay per connection | 3 to 5 (pass and pairing change) | $0.60 to $0.70 per million queries plus checks (Route 53) | No gain over the edge's naming; can be worse (DNS sees one end) | None | Kept | Adds a DNS product for those who use it | Low to medium | Two sides resolving to different relays |
| Anycast (own or borrowed) | Per-relay host names, or the edge's address | Own: n.e., needs /24 and BGP; borrowed: 3 to 6 (client address behind a proxy) | Fly: $2/month per IPv4, $0.02 to $0.12 per GB | Finds a near node; long connections can reset on route change | Fly per-GB price applies | Kept | Self-hosters cannot be asked to hold an ASN; optional at best | Medium (borrowed) | Long-lived SSH reset by a route change; two sides at different nodes |
| Warm standby edge | Manual restore after edge host loss | 2 to 4 | One more host, a DNS health check | None | None | Kept | Kept; optional runbook | Low | `edge_key` on two hosts; stale replica revives revoked tokens; split brain |
| Active-active edges | The single edge process | 10+ | Networked database, 2+ hosts, load balancer | None | None | Kept | At risk: second code path, or a database server for everyone | Low to medium | Cross-process registry bugs in admission and revocation |
| Relays that outlive the edge | The 90 s rule | 2 to 3 for established connections; 5 to 8 more for new ones | None | None | None | Kept | Kept if default stays as today | None | Edge-side revocation delayed by T during an outage, and new connections by a revoked device admitted until its grant expires |

## When this is worth it for Cloudfield and when it is not

The T3-style design is not worth it. Its one real gain, that established
connections do not need the control plane, comes with a provider that
terminates TLS in T3's own use, a per-tunnel price past 1,000, a second
binary on every server and a control plane that cannot be deployed without
that provider. It trades away "anyone can run their own edge" and makes
"the relay cannot read it" depend on Cloudfield keeping SSH inside a
tunnel someone else owns. Regional relays already give Cloudfield the same
shape for SSH with its own data plane. Geo DNS and anycast for relays are
not worth it either: the edge already names a relay per connection using
the server's own measurement, which neither can match, and anycast is
documented as unsafe for long TCP flows (NVIDIA); Cloudflare's published
fix (Unimog) keeps connections across rehashing inside one data centre
only, and nothing read here shows long flows surviving a route change
between data centres. Active-active edges are not worth it until one edge process cannot
hold the control connections or an edge restart is a measured, recurring
cost to people; nothing read here establishes either, and the capacity of
one edge is another collector's question. What is worth it, in order, if
edge outages turn out to matter: a warm-standby runbook (small, optional,
no code path for self-hosters), then letting servers keep connections at a
relay for a bounded, visible time without the edge, with the revocation
delay stated in `docs/edge.md` as plainly as the 90 s is today. If edge
outages are rare and short in practice, the right amount of this to build
is none.

## Not established

- Any latency or throughput number for any option; nothing was measured.
- T3's actual Cloudflare bill and whether its tunnels are on list price.
- Whether a T3 client needs the relay to reconnect an existing session.
- A per-GB price or fair-use limit for traffic through Cloudflare Tunnel.
- Cloudflare Load Balancing price per endpoint and per query.
- Vultr's BGP price (page returned 403) and the cost of a /24 and an ASN.
- LinkedIn's anycast TCP results (page returned 404).
- What Cloudflare or Fly.io publish about connections moving between data
  centres on a route change.
- How many control connections one edge process holds before it degrades.

## Verification

Verified 2026-12-03 by a reader who did not write this file. T3 Code was
shallow-cloned again into an empty directory under `/tmp`; HEAD is
`dfba2c3b056816d0817fc9bfa2203689fa6b4469`, the commit cited. Read only,
nothing run. This checkout is `6f177c29b`, as cited.

Citations checked:

- T3 repository: every path:line citation in A.1-A.3 opened. All say what the sentence
  claims except the provider-kind list (changed below). Confirmed: tunnels
  created on the relay's own Cloudflare account (`tunnels.create` at
  `ManagedEndpointProvider.ts:1324`), one per environment, proxied CNAME to
  `<id>.cfargotunnel.com` (`:1446-1452`), ingress `http://<loopback>:<port>`
  (`formatOriginService`, `:380-385`); `cloudflared 2026.10.4` with SHA-256
  per platform; tunnel caps 3/10/100; "~66k/day"; MIT licence, T3 Tools Inc.
- End-to-end layer: searched T3's docs, `SECURITY.md` and server, shared and
  client-runtime source for encryption above TLS; none. App-level
  authentication exists and was missing from the file (added).
- This repository: every `file:line` citation opened (`docs/edge.md`,
  `internal/edge/relay/{connect,control,relay,regionals}.go`,
  `internal/edge/regional/regional.go`, `internal/edge/agent/{home,relay}.go`,
  `internal/edge/client/dial.go`, `internal/edge/proto/{limits,grant}.go`).
  Confirmed: handed-off connection answered `200` with origin and pass and
  no WebSocket accept (`connect.go:167-177`); the server measures, the edge
  wins a tie (`home.go:48,85`); 90 s = `ControlIdleTimeout` 60 s +
  `CarriedGrace` 30 s (`limits.go:55,69`), enforced in the server
  (`agent/relay.go:183-216`); "A regional relay keeps no connection up
  without the edge" (`docs/edge.md:638-639`); the in-memory maps listed in
  B.5 exist in `relay.go:188-253`. Four line ranges were off by one and
  were fixed.
- PR sizes re-read with `gh pr view`: #1397 +2141, #1398 +1578, #1399 +1792,
  #1403 +4488, #1404 +77, #1408 +482; sum 10,558 ("about 10,500" holds).

Numbers re-fetched (all found as quoted): Cloudflare 1,000 tunnels per
account, $4.50 per additional tunnel a month, "The first 1,000 tunnels in
every account remain included at no cost", inactive tunnels count,
Enterprise "committed tunnel capacity or usage-based billing"; tunnel "at no
cost" (2021 post); HTTP service type quote and "Non-HTTP services require
installing `cloudflared` on the client"; Workers $5 USD/month, 10 million
then $0.30 per million, no egress charge; WebSockets terminated on
releases; four connections, two data centres; PlanetScale $5 and $15;
Route 53 $0.50 zone, $0.60 latency, $0.70 geo, $0.75 non-AWS check, $2.00
per optional feature; Fly $2/month IPv4, $0.02/$0.04/$0.12 per GB, $2.19;
NVIDIA, Unimog, Fly services, Tailscale DERP and Vultr quotes. Worked sum
9,000 x $4.50 = $40,500 is right. Clerk and NS1 prices were not re-fetched
(not in a verdict).

Claims changed:

- Relay row, old: Worker, queues, DO, PlanetScale, Axiom. New: adds Clerk,
  APNs, optional FCM and T3 Chat (WorkOS) for plan caps.
- Trust row, old: DPoP and device approval only. New: adds the mutual
  relay/environment authentication (`06_t3-connect.md:22-26`).
- Who can read the bytes, old: "claims no end-to-end encryption". New: same,
  plus T3 has end-to-end application authentication (DPoP-bound sessions,
  per-RPC scopes) but no encryption, and its own code says its replay guard
  relies on the transport, which ends at Cloudflare. Conclusion unchanged.
- A.3 fact 2, old: "the only managed provider kind is `cloudflare_tunnel`
  beside `manual`". New: three kinds incl. `t3_relay`, which is used only
  in a mobile showcase fixture; provisioning creates only Cloudflare
  tunnels.
- B.5 option 3, old: edge-side revocations incl. "operator block" delayed
  from 90 s to T. New: operator block removed (it already leaves relayed
  connections open, `docs/edge.md:613`); added that grants for new
  connections let a device revoked on the edge open new connections until
  its last grant expires, a second window beside T, during any edge-server
  partition, where today none can be opened. Comparison row updated.
- Verdict, old: anycast unsafe "unless one builds what Cloudflare built".
  New: Unimog is published for one data centre only; nothing read shows
  long flows surviving an inter-data-centre route change.

Judgement. The verdicts follow from the evidence and are hedged as they
should be: "T3-style not worth it" rests on sourced facts (Cloudflare
terminates TLS, per-tunnel price past 1,000, Cloudflare credentials required
to deploy); "build none if outages are rare" keeps no-change open. All build
costs are estimates in pull requests, calibrated only by line counts of the
regional-relay PRs. Inferences: T3 established sessions survive a relay
outage; server-side measurement is "safe"; anycast and DNS fit. Option 3's
security trade was understated for the new-connection part and is now
stated; for established connections it was right.

Still unverified: everything already under "Not established"; whether a T3
client re-reads the relay on reconnect; Clerk and NS1 prices; Cloudflare
Load Balancing per-endpoint price.
