# 05. Provider data paths and the database

Collector report. Read on 2026-12-03. Research only: nothing was built, run
against a hosted edge, or signed in to.

How to read the evidence:

- `file:line` is this repository at the commit checked out on 2026-12-03.
- A URL is a vendor page read on 2026-12-03. Most pages were read through a
  fetch tool that extracts the text and answers questions about it, so a
  quoted number is "as extracted from that page", not a screenshot. Three
  sources were read raw and are marked **raw**: the Cloudflare terms clause,
  the AWS price list file and the Azure retail price API.
- "Inference" marks a conclusion I drew. "Not established" means no source
  read today supports a value.
- Build costs (pull-request counts) are all my estimates, so all inference.
- No traffic, memory or CPU measurement was run for this report. `nproc` in
  this sandbox is 8; it was used only to parse two price files.

## 1. What the edge is today, from the code

| Fact | Evidence |
| --- | --- |
| Client and server both dial out; the edge splices; SSH is end to end | `docs/edge.md:28-31` |
| Both sides arrive as WebSockets over HTTPS (binary messages), wrapped as a `net.Conn` | `internal/edge/relay/connect.go:178-184`, `:235-237`, `:514-519` |
| A splice copies with one 32 KiB buffer per direction, no idle timeout in the copy loop | `internal/edge/relay/splice.go:18`, `:46-71` |
| The splice counts bytes in memory and saves them once a minute | `splice.go:150-153`, `:177-215`; `relay.go:137` |
| A regional relay (`aether-edge relay`) holds no database, no signing key, no token; it pairs two sockets by a 60-second signed pass | `docs/edge.md:1577-1589` |
| Nothing may sit in front of the edge or a regional relay, because both limit by client address | `docs/edge.md:932-934`, `:1613-1614` |
| The docs forbid a CDN in front: it "would see sign-in cookies, device tokens and OAuth codes in plain text, hide the client address the edge limits by, and cut the relay's long-lived WebSockets" | `docs/edge.md:958-960` |
| The edge has no PROXY protocol parser | `grep -rniE 'proxy.?proto' internal/edge` returns nothing |
| On `SIGTERM` a regional relay gives copies 2 seconds, then closes them | `docs/edge.md:1662-1663` |
| Adding or removing a regional relay restarts the edge, "which ends every connection once" | `docs/edge.md:1695-1696` |
| Limits: 48 SSH connections per server, 16 per device, 8 connector requests per server | `docs/edge.md:888-892`; counted in memory at `connect.go:408-421` |

### 1.1 What stops a second edge process

It is not the database. It is three things, in this order:

1. **The registry is in one process's memory.** `Relay` holds `servers`
   (one `registration` per control WebSocket), `conns`, `away`, `claims`,
   `directories`, `revoking`, `httpWaiting`, the address limiter, the
   regional relay states, the pacer and the egress meter
   (`internal/edge/relay/relay.go:188-253`). A client's connect is admitted
   by looking up `r.servers[c.serverID]` (`connect.go:394-396`), the open is
   sent on that registration's WebSocket, and the server's data socket must
   come back to the same process, which waits on `relayConn.attached`
   (`connect.go:31-33`, `:382-390`). The 48 and 16 limits are a loop over
   `r.conns` (`connect.go:408-421`). Revocation closes connections by
   walking the same map (`relay.go:541-626`). A second process would not
   know the first one's servers, connections, limits or revocations.
2. **An exclusive file lock.** The edge holds `edge.lock` exclusively
   (`cmd/aether-edge/data.go:26-31`, `main.go:123`); a second process on the
   same data directory is refused with `another aether-edge process holds
   the lock` (`data.go:37`). The lock guards one data directory; a second
   edge on another host with its own data directory never meets it. So it
   follows from the local-file store and is not a barrier of its own
   (verifier's inference).
3. **The store is a local SQLite file** (pure-Go `modernc.org/sqlite`, WAL,
   `busy_timeout(5000)`, `foreign_keys(1)`, `temp_store(memory)`,
   `_txlock=immediate`: `internal/edge/store/edgestore.go:18`, `:99-100`).
   The docs require a local filesystem because `flock` does not lock across
   NFS (`docs/edge.md:1990-1991`).

Plain statement: a managed or replicated database alone does not let a
second edge process run. Item 1 remains; item 2 would change with the store. A managed database would be
one of several prerequisites for an active-active edge, and the smallest
one. What the design already offers for scale-out of bytes is the regional
relay, which needs no database at all.

### 1.2 What writes to `edge.db`, and when

| Write | When | Evidence |
| --- | --- | --- |
| `UPDATE devices SET last_used_at` | Every request and every connection a device token makes; an SSH or claim connection authenticates twice, so writes it twice | `store/devices.go:242-243`, comment `:261-264`; caller `service/access.go:44` via `service/relay.go:37`; the two calls `relay/connect.go:140`, `:359` |
| `UPDATE web_sessions SET expires_at` | Every signed-in page | `store/accounts.go:131-133`; caller `service/web.go:146` |
| `INSERT INTO account_reach ... ON CONFLICT DO NOTHING` | Every admitted SSH or claim connection | `store/deletions.go:72-74`; `service/relay.go:43-48`, `:62-67`; `relay/connect.go:151` |
| `UPDATE servers` (name, policy, origin, build) | Each server enrollment (each control connection) | `store/servers.go:68-81`; `service/access.go:149` |
| `INSERT ... egress` | At most once a minute, when bytes were relayed | `store/egress.go:24-26`; `relay/splice.go:177-215`; `relay/relay.go:137` |
| Replace a server's directory | When a server pushes one, at least 5 seconds apart per server | `store/servers.go:218-240`; `relay/relay.go:131-136` |
| `connector_use` upsert | At most once an hour per server and relay origin | `store/origins.go:90-97`; `relay/http.go:241` |
| Device sign-in: create, poll, decide, redeem | Each `cloudfield login` | `store/devices.go:44-50`, `:120-135`, `:93-99`, `:175-205` |
| Account upsert and session insert | Each GitHub sign-in | `store/accounts.go:21-46`, `:96-101`; `service/oauth.go:187-195` |
| Claim, owner transfer, owner drop, server delete | Rare, per server | `store/servers.go:113-137`, `:159-170`, `:185-186`, `:208-209` |
| Block, unblock, delete account, owed deletions | Operator or account action | `store/admin.go:26-37`, `:105-117`, `:218-260`; `store/deletions.go:22-29`, `:61-63` |
| Origin pair recording | Edge start and stop | `store/origins.go:46-70`, `:82-84` |
| Sign-out, device revocation, dropped device sign-in | Person's action | `store/accounts.go:136-137`, `store/devices.go:145-146`, `:291-292` (added by the verifier) |

So the database is not "written rarely": it takes one small write per
device-token request, and three per admitted SSH connection (two device
updates and one `account_reach` insert). But every write is one short row update, its rate
follows the rate of requests and new connections, and no write happens per
relayed byte. Relayed traffic reaches the database only as one counter a
minute.

Reads are in the connection path: a connect authenticates the token, checks
admission, and checks both again before attaching
(`relay/connect.go:357-378`). With a remote database each of those becomes a
network round trip, and a database outage becomes an edge that admits
nobody. With the local file they are in-process calls.

The size of a production `edge.db` is **not established** (no access to a
hosted edge, by the rules). Inference from the schema
(`edgestore.go:156-327`): rows per account, device, server, directory entry
and month; no log or history table that grows with traffic.

### 1.3 What losing `edge.db` costs today

`docs/edge.md:2012-2018`: a lost `edge.db` "forgets every account, device
token and owner: each client runs `cloudfield login` again", and each
server must be claimed again. "Members, roles and devices live on the
servers and survive." Restoring an older backup "brings back device tokens
revoked since". The signing key is the part that cannot be regenerated
without every server running `edge trust` (`docs/edge.md:1993-1999`); it
never changes, so one offline copy covers it.

Existing safety: `aether-edge backup` takes a consistent `VACUUM INTO`
snapshot while the edge runs and checks it with `PRAGMA integrity_check`
(`store/backup.go:156`, `:266-284`, `:307-332`); a verified backup is taken
before each migration and five are kept (`backup.go:26-28`, `:42`); restore
is one command (`docs/edge.md:2023-2033`). The docs say to back up daily
(`docs/edge.md:2001`), so the documented recovery point is up to 24 hours.

## 2. Family A: a provider's tunnel or network as the data path

### A1. Cloudflare Tunnel with Access

What it is. `cloudflared` on the server "creates outbound-only connections
to Cloudflare's global network"
(https://developers.cloudflare.com/cloudflare-one/networks/connectors/cloudflare-tunnel/).
For non-browser TCP, the server runs `cloudflared tunnel --hostname
tcp.site.com --url tcp://localhost:7870` and each client runs `cloudflared
access tcp --hostname tcp.site.com --url localhost:9210`; "`cloudflared`
will need to be installed on each user device that will connect"
(https://developers.cloudflare.com/cloudflare-one/access-controls/applications/non-http/cloudflared-authentication/arbitrary-tcp/).
For SSH the client config line is `ProxyCommand /usr/local/bin/cloudflared
access ssh --hostname %h`; the method "requires having `cloudflared`
installed on both the server machine and on the client machine, as well as
an active zone on Cloudflare"; `cloudflared` opens a browser to sign in
(https://developers.cloudflare.com/cloudflare-one/networks/connectors/cloudflare-tunnel/use-cases/ssh/ssh-cloudflared-authentication/).

The SSH page lists four methods
(https://developers.cloudflare.com/cloudflare-one/networks/connectors/cloudflare-tunnel/use-cases/ssh/):
client-side `cloudflared`; Access for Infrastructure (needs the Cloudflare
One Client or Cloudflare WAN on the client); self-managed keys through the
Cloudflare One Client; a browser-rendered terminal.

What Cloudflare can see.

- Client-side `cloudflared`: the page says only "The traffic is proxied over
  this connection". Whether the wrapper's TLS ends at Cloudflare is not
  stated on the pages read. Inference: it does (the hostname is in a
  Cloudflare zone and Access checks a login there), and the SSH session
  inside stays between `ssh` and `sshd`, so Cloudflare sees ciphertext,
  addresses, timing and byte counts, as Cloudfield's relay does today.
- Access for Infrastructure: Cloudflare runs an "SSH proxy", issues
  short-lived certificates from a Cloudflare SSH CA the server must trust,
  and "SSH command logs contain the actual SSH commands that a user ran on
  the target"
  (https://developers.cloudflare.com/cloudflare-one/networks/connectors/cloudflare-tunnel/use-cases/ssh/ssh-infrastructure-access/).
  A party that logs the commands reads the session. This mode ends
  end-to-end SSH.
- The browser-rendered terminal: not stated; inference: the same, since
  Cloudflare renders the terminal.

Limits (https://developers.cloudflare.com/cloudflare-one/account-limits/):
1,000 `cloudflared` tunnels per account; 25 active replicas per tunnel; 500
Access applications; 50,000 routes per account; 1,000 virtual networks.
Limits on bandwidth or concurrent connections per tunnel: not established.

Price (https://www.cloudflare.com/plans/sase-zero-trust.md): Free "$0",
"50 users"; Pay-as-you-go "$7" "/user/month", users "No limit"; Contract
"Custom". The page lists "Application Connector Software" and "Zero Trust
Network Access (ZTNA)" in all three plans; it does not use the word Tunnel.
A per-GB price for tunnel traffic: none on the pages read, so not
established.

Terms. The Self-Serve Subscription Agreement ("Last Updated September 12,
2025", the version served on 2026-12-03), section 2.2.1 "Restrictions",
"Unless otherwise expressly permitted in writing by Cloudflare" (**raw**,
https://www.cloudflare.com/terms/), forbids to "(j) use the Services to
provide a virtual private network or other similar proxy services", and (as
extracted) to "(a) rent, lease, loan, export, or sell access to the Services
to any third party". Section 8, "Termination of Use" (raw): Cloudflare may suspend "at
any time, with or without notice for any reason or no reason at all". The
CDN clause on video and "a disproportionate percentage of pictures, audio
files, or other large files" is in the service-specific terms for the Free,
Pro and Business CDN
(https://www.cloudflare.com/service-specific-terms-application-services/);
that page has no Tunnel or Zero Trust bandwidth section. Whether a
remote-access product for third parties is a "similar proxy service" under
(j) is a legal question this report cannot settle; it is the biggest risk
of every Cloudflare-carried variant on a self-serve plan.

Whose account.

- **Cloudfield's account carries everyone.** One tunnel per customer server
  means at most 1,000 servers at the published limit, and 500 Access
  applications if each server is its own application. Every person who
  signs in is a seat: 50 free, then $7 each a month. Clause (a) and (j)
  apply to Cloudfield directly. A higher limit and a contract price: not
  established.
- **Each customer brings a Cloudflare account.** No cost to Cloudfield; a
  team of up to 50 pays nothing. But each customer needs a Cloudflare
  account, a zone on Cloudflare (a domain), a tunnel, an Access application
  and an identity provider, and every client machine needs `cloudflared`.
  This is not something Cloudfield replaces its edge with; it is a
  documented alternative beside it, like the tailnet path the docs already
  name (`docs/edge.md:30-31`).

What it would replace: the splice, the server's dial-out, admission and
sign-in (Access with an identity provider replaces the GitHub sign-in at
the edge). Cloudfield's device tokens, claim flow, per-server limits,
revocation path, the MCP connector pass-through and the dashboard's account
pages would need a new home or go away.

Run cost (published prices only; one seat per person, not per connection):

| Size | Arithmetic | Month |
| --- | --- | --- |
| Up to 50 people, any traffic | free plan | $0 |
| 1,000 people | 1,000 x $7 | $7,000 |
| 10,000 people | 10,000 x $7 | $70,000 |
| Per GB at 1 TB or 10 TB | no per-GB price published | not established |

How many people 1,000 or 10,000 concurrent connections represent is not
established; a device may hold 16 connections (`docs/edge.md:888-889`), so
seats are fewer than connections.

Latency: traffic enters Cloudflare near each side ("Each connector sends
traffic to the nearest Cloudflare data center", tunnel page). A measured
comparison with the current relay: not established.

Run-your-own-edge: gone in its present form. A self-hoster would need a
Cloudflare account and a zone, and would run no edge at all.

### A2. Cloudflare Spectrum

What it is: "Spectrum provides security and acceleration for any TCP or UDP
based application"; "Available on Paid plans"; "Custom TCP/UDP applications
require an Enterprise plan with Spectrum as a paid add-on"
(https://developers.cloudflare.com/spectrum/).

Protocols per plan
(https://developers.cloudflare.com/spectrum/protocols-per-plan/): Pro and
Business get SSH ("one app allowed") and Minecraft ("one app allowed"),
Business also RDP; "TCP (IP or DNS origin)" is "No" on Pro and Business and
"Paid add-on" on Enterprise, which "requires Spectrum Enterprise access,
which is separate from a zone's Enterprise plan".

Price. The SSH product page shows "5GB monthly data allowance $1/GB overage
fees" and "10GB monthly data allowance $1/GB overage fees"
(https://www.cloudflare.com/application-services/products/cloudflare-spectrum/ssh/);
the extraction lost the column headings, so "5 GB is Pro, 10 GB is
Business" is inference. Plan prices: Pro "$20" "/mo billed annually, or
USD 25/mo billed monthly"; Business "$200" annually or "USD 250/mo billed monthly"
(https://www.cloudflare.com/plans/network-cdn.md). Enterprise Spectrum
price per GB: not published on the pages read, not established. The billing
help page redirects to the plans page and gave no numbers.

Fit. The relay is HTTPS with WebSockets on 443, not the SSH protocol on a
Spectrum "SSH" app. Fronting it as raw TCP on 443, so that Cloudflare does
not end TLS, is "TCP (IP or DNS origin)": Enterprise only. It would give
anycast entry and DDoS absorption. The origin stays one host and one
process. The edge would see Spectrum's address in place of the client's
unless it learned the PROXY protocol, which it does not parse today
(section 1). Spectrum sends PROXY protocol v1 or v2 on TCP apps, and "This
feature requires an Enterprise plan"
(https://developers.cloudflare.com/spectrum/how-to/enable-proxy-protocol/).

Run cost for the only self-serve variant (an SSH app on Pro, monthly
billing, which the relay cannot use as it is):

| Size | Arithmetic | Month |
| --- | --- | --- |
| 1 TB | USD 25 + (1,000 GB - 5 GB) x $1 | $1,020 |
| 10 TB | USD 25 + (10,000 GB - 5 GB) x $1 | $10,020 |
| Raw TCP on Enterprise, either size | not published | not established |

Connection count is not priced on the pages read.

It replaces only the front door. End-to-end SSH is untouched in pass-through
mode. A self-hoster needs nothing from Cloudflare unless they want the same
front.

### A3. Cloudflare Workers and Durable Objects as the relay

Limits read today:

- Worker CPU per request: Free "10 ms", Paid "5 min (default: 30 seconds)";
  wall time for HTTP requests "No limit"; memory "128 MB" per isolate
  (https://developers.cloudflare.com/workers/platform/limits/).
- Runtime updates: existing requests and connections get "up to 20 minutes
  to finish. This includes streaming HTTP responses and WebSocket
  connections", after which the old process "terminates its remaining
  requests and connections" (same page). How often that happens: not
  established.
- Durable Object: CPU "30 seconds (default) / configurable to 5 minutes"
  per invocation; WebSocket message "32 MiB (only for received messages)";
  "soft limit of 1,000 requests per second" per object; wall time "No hard
  limit while the caller stays connected"
  (https://developers.cloudflare.com/durable-objects/platform/limits/).
- Hibernation: "Billable Duration (GB-s) charges do not accrue during
  hibernation"; "Events such as alarms, incoming requests, and scheduled
  callbacks prevent hibernation"; "Outgoing WebSockets do not hibernate";
  "an open outbound WebSocket connection prevents eviction for up to 15
  minutes"; "A forced code update disconnects WebSockets attached to the
  running instance"; with hibernation, clients "remain connected to the
  Cloudflare network"
  (https://developers.cloudflare.com/durable-objects/best-practices/websockets/).
- Location: "a Durable Object is instantiated in a data center close to
  where the initial `get()` request is made"; "Durable Objects do not
  currently change locations after they are created"; a `locationHint` is
  "best effort and not a guarantee"
  (https://developers.cloudflare.com/durable-objects/reference/data-location/).
- TCP: `connect()` makes outbound TCP; Cloudflare IP ranges, `localhost`
  and private addresses are refused; from a Durable Object an open socket
  "incurs duration charges for up to 15 minutes per connection"; "Inbound
  TCP is in public beta"
  (https://developers.cloudflare.com/workers/runtime-apis/tcp-sockets/).
  Not needed here: both Cloudfield sides already dial in as WebSockets
  (section 1).

Prices read today:

- Workers Paid: "a minimum charge of $5 USD per month"; "10 million
  included per month", then "+$0.30 per additional million" requests; "30
  million CPU milliseconds included", then "+$0.02 per additional million";
  "There are no additional charges for data transfer (egress) or throughput
  (bandwidth)"; "WebSocket connections made to a Worker are charged as a
  request"; "WebSocket messages routed through a Worker do not count as
  requests"
  (https://developers.cloudflare.com/workers/platform/pricing/).
- Durable Objects: requests 1 million a month included, then "$0.15 per
  million"; duration 400,000 GB-s included, then "$12.50 per million GB-s";
  a 20:1 ratio for incoming WebSocket messages (100 messages bill as 5
  requests); outgoing messages are not charged; "Duration billing charges
  for the 128 MB of memory your Durable Object is allocated, regardless of
  actual usage"; `accept()` on a WebSocket "will incur duration charges for
  the entire time the WebSocket is connected"
  (https://developers.cloudflare.com/durable-objects/platform/pricing/).
  That page does not mention egress; that the Workers "no egress charge"
  sentence covers Durable Objects is inference.

Can two long-lived WebSockets be spliced in one object for hours? By the
published limits, yes: both are incoming, there is no wall-time limit while
the peers stay connected, and each message is one invocation. Three limits
on "for hours": a forced code update disconnects them; a runtime update
gives 20 minutes (whether that applies to hibernatable sockets is not
established); and Cloudflare's proxy may restart, "which terminates
WebSockets connections"
(https://developers.cloudflare.com/network/websockets/, which also says an
idle connection is closed after "a period of time", with no number). Not
tested here.

Unit prices, derived:

- One object awake for one hour: 3,600 s x 0.128 GB = 460.8 GB-s; x $12.50
  / 1,000,000 = **$0.00576 per object-hour**. With one object per spliced
  connection that is the price per connection-hour while bytes keep it
  awake. A hibernating object costs no duration.
- What the pricing page says about the time between messages (read by the
  verifier, same URL): duration is billed "while the Durable Object is
  actively running or is idle in memory but unable to hibernate";
  "Durable Objects that are idle and eligible for hibernation are not
  billed for duration, even before the runtime has hibernated them". With
  the Hibernation API the bill therefore follows the time handlers run,
  not the "short period" before eviction. With plain `accept()` it is "the
  entire time the WebSocket is connected". A socket that passes bytes
  continuously delivers an event on every message, and events "prevent
  hibernation" (websockets page), so such an object never hibernates and
  is billed for its whole wall time.
- Per GB relayed, requests only (every relayed byte arrives as an incoming
  message; outgoing is free): messages per GB / 20 x $0.15 / 1,000,000.

  | Mean message size | Messages per GB (10^9 B) | Billed requests | Per GB |
  | --- | --- | --- | --- |
  | 32 KiB (the splice's buffer, `splice.go:18`) | 30,518 | 1,526 | $0.00023 |
  | 1 KiB | 976,563 | 48,828 | $0.0073 |
  | 100 B (keystrokes) | 10,000,000 | 500,000 | $0.075 |

  The real message-size mix of Cloudfield traffic: not established.
- Egress: $0.

Worked price: 1,000 concurrent spliced connections held 8 hours a day for
30 days, 1 TB relayed in the month.

```
connection-hours   1,000 x 8 x 30                  = 240,000 h
seconds            240,000 x 3,600                 = 864,000,000 s
GB-s               864,000,000 x 0.128             = 110,592,000
less included      110,592,000 - 400,000           = 110,192,000
duration           110.192 x $12.50                = $1,377.40   (one object per connection, never hibernating)

messages at 32 KiB 10^12 / 32,768                  = 30,517,578
billed requests    30,517,578 / 20                 = 1,525,879
less included      1,525,879 - 1,000,000           = 525,879
requests           0.525879 x $0.15                = $0.08
  at 1 KiB:        48,828,125 - 1,000,000 = 47,828,125  -> $7.17
  at 100 B:        500,000,000 - 1,000,000 = 499,000,000 -> $74.85

connection setups  2 sockets x connections opened, 1 request each: under $1 unless millions are opened
Worker requests    one per upgrade, inside the 10 million included
egress             $0
plan minimum       $5
```

| Case | Month |
| --- | --- |
| Upper bound: one object per connection, never hibernates (plain `accept()`, or bytes that never pause), 100 B messages | $5 + $1,377.40 + $74.85 = **$1,457.25** |
| One object per connection, never hibernates, 32 KiB messages | $5 + $1,377.40 + $0.08 = **$1,382.48** |
| Lower bound: Hibernation API, objects idle between bursts, 32 KiB messages | about **$5** plus the seconds handlers run |
| Same, 10,000 connections and 10 TB, never hibernating | 1,105,920,000 - 400,000 = 1,105,520,000 GB-s -> $13,819.00; requests $2.14 (32 KiB) to $749.85 (100 B); **$13,826 to $14,574** |

Two things move the bill between the bounds. First, hibernation: an idle
terminal sends nothing and can hibernate; a session with output or SSH
keepalives wakes the object on each message. With the Hibernation API the
pricing page bills only while a handler runs, not the wait before eviction
(see above), so the awake share is the share of time with bytes in flight.
At size S that is small on average: 1 TB over 240,000 connection-hours is
about 1.2 kB/s per connection (arithmetic; the burst pattern is not
established). Inference: with the Hibernation API the S bill sits much
nearer the lower bound than the upper; the upper bound holds for plain
`accept()` or for sessions that stream without pause. Whether a splice
built on the Hibernation API works for hours was not tested. Second, packing: duration is charged per object,
not per socket (Cloudflare's own example: "100 objects, 50 WebSockets
each", $137.50 duration), so one object per server or per shard divides the
duration bill, at the price of one single-threaded object carrying all of
that server's bytes and the 1,000 requests-per-second soft limit.

What it would replace: the whole edge. Sign-in, the device flow, admission,
the registry (one object per server is a natural home for it), the splice,
limits, revocation, the connector pass-through, and the store (Durable
Object storage or D1). It is a rewrite in TypeScript or Rust of
`internal/edge/relay`, `service` and `store` (3,171 non-test Go lines in
`relay` alone, `wc -l internal/edge/relay/*.go` less the `_test.go`
files), with the
wire protocol kept so servers and clients do not change.

Effect on the strengths. End-to-end SSH survives: the object copies opaque
bytes. But Cloudflare ends the outer TLS (inference, and a necessary one:
the Worker that replaces the edge must read the device token and the
sign-in cookie to check them, so they are plaintext inside Cloudflare's
runtime), so it sees what the edge's own
docs say a CDN would see: sign-in cookies, device tokens and OAuth codes
(`docs/edge.md:958-960`). Today only the edge operator sees those.
Run-your-own-edge: a self-hoster would need a Cloudflare account and
Workers Paid, or Cloudfield keeps the Go edge as well and maintains two
implementations of one security-critical protocol.

Latency: both sides enter at a near Cloudflare site; the object lives where
it was first created and does not move, so a server that roams or a client
far from the object's site pays the detour. Measured effect: not
established.

Terms: clause 2.2.1(j) above applies to a relay built on Workers as much as
to a tunnel.

### A4. Fly.io: the existing relay binary on Fly Machines

Network. "We announce global IP blocks from all of our datacenters over
BGP, otherwise known as Anycast"; "If you don't specify handlers, we just
forward TCP to your app as-is"; the `tls` handler "terminates TLS using
Fly.io-managed application certificates, then forwards a plaintext
connection"; the `proxy_proto` handler "adds information about the original
connection, including client IP + port" (https://docs.fly.io/networking/services).
17 regions host Machines: ams, arn, cdg, dfw, ewr, fra, gru, iad, jnb, lax,
lhr, nrt, ord, sin, sjc, syd, yyz (https://docs.fly.io/reference/regions).

Deploys and long-lived connections. `kill_timeout`: "The default is 5
seconds. You can set it up to a maximum of 300 seconds (5 minutes)"; the
default strategy is rolling: "One by one, each running Machine is taken
down and replaced"; `auto_stop_machines` defaults to `"off"`; concurrency
type `connections` is the default, `soft_limit` 20 if unset, no
`hard_limit` if unset (https://docs.fly.io/reference/configuration). An idle
timeout for raw TCP services is not stated there: not established. So a
deploy ends every connection on a Machine after at most 5 minutes, and the
relay itself gives 2 seconds on `SIGTERM` (section 1). That is the same as
restarting a relay on any host today.

Prices (https://docs.fly.io/about/pricing): shared-cpu-1x 1 GB "$6.70" a
month in `iad`/`ewr`, "$7.73" in `fra`, "$8.50" in `sin`; shared-cpu-2x 2 GB
"$13.39" and performance-1x 2 GB "$33.00" in `iad`/`ewr` (other regions'
prices for those sizes: not established, the table did not load). Outbound
data: "$0.02/GB in North America and Europe", "$0.04/GB in Asia Pacific,
Oceania, and South America", "$0.12/GB in Africa and India"; "Inbound data
is free". "Dedicated IPv4 addresses are $2/mo"; shared IPv4 and anycast
IPv6 are free, and shared IPv4 routes by the app's domain.

Fit. `aether-edge relay` already is a stateless regional relay. On Fly:

- Raw TCP pass-through on 443 keeps TLS ending in the Cloudfield binary, so
  Fly sees what any hosting provider sees.
- The relay "limits open connections by client address" and "Nothing may
  sit in front of it" (`docs/edge.md:1613-1614`). Fly Proxy is in front, so
  every client would share the proxy's address unless the relay learned to
  read the PROXY protocol header (one change, about 1 pull request).
- Both sockets of a pair must reach the same process. One Fly app spread
  over regions behind one anycast address would send the client to its
  nearest Machine and the server to its nearest, which can differ.
  Inference: use one app, one host name and one Machine per relay, which is
  how regional relays are listed today (`docs/edge.md:1677-1682`). Anycast
  then gives a near entry point to the one Machine, not a choice of
  Machine.
- The relay's Let's Encrypt TLS-ALPN-01 through a TCP pass-through:
  inference that it works; not tested.

Run cost, three relays (`iad`, `fra`, `sin`), each with a dedicated IPv4:

| Item | 1,000 connections, 1 TB | 10,000 connections, 10 TB |
| --- | --- | --- |
| Machines | 1 GB shared: $6.70 + $7.73 + $8.50 = $22.93 | 2 GB shared-cpu-2x: 3 x $13.39 = $40.17 at the `iad` price (others not established) |
| IPv4 | 3 x $2 = $6 | $6 |
| Egress, all in North America or Europe | 1,000 GB x $0.02 = $20 | 10,000 x $0.02 = $200 |
| Egress, all in Asia Pacific or South America | 1,000 x $0.04 = $40 | $400 |
| Egress, all in Africa or India | 1,000 x $0.12 = $120 | $1,200 |
| **Month** | **about $49 to $149** | **about $246 to $1,246** |

Machine sizing is inference from one number: a splice holds two 32 KiB copy
buffers (`splice.go:18`, `:47`; the regional relay uses the same size,
`internal/edge/regional/regional.go:41-44`), so 10,000 splices hold at
least 640 MiB in buffers before TLS state and goroutine stacks. Real memory
and CPU per connection: not established here.

What it replaces: nothing in the product. It is a hosting choice for
regional relays. The edge (sign-in, admission, registry, `edge.db`) stays
where it is. Both strengths are untouched: SSH is end to end, and a
self-hoster needs no Fly account, since a relay runs on any host.

Lock-in: low (a container image and DNS). Egress is metered per GB, which
the docs warn about: "run relays where egress is flat-rate or capped by the
provider" when no budget is set (`docs/edge.md:1981-1983`).

### A5. ngrok

Prices (https://ngrok.com/pricing, as extracted): Free $0, 1 GB out, 3
endpoints; Hobbyist $10 a month, 5 GB then $0.10/GB, 1 TCP address;
Pay-as-you-go "$20 base", "5 GB included, then $0.10/GB; $0.09/GB up to
50TB; $0.085/GB at 50TB+", unlimited online endpoints, 100 TCP addresses
then "contact us", TCP/TLS connections "5k included, then $2 per 100k", 3
users then $5 each; Enterprise "Minimum spend $10,000 per year". Where the
$0.10 tier ends and the $0.09 tier begins is not clear from the extraction.

Limits (https://ngrok.com/docs/pricing-limits/): TCP connection rate
"100/min" Free, "150/min" Hobbyist, "600/min (contact ngrok for higher)"
Pay-as-you-go. Concurrent connections per endpoint and idle timeouts: not
on the page, not established.

How it works. "ngrok assigns public TCP endpoints a random
ngrok-controlled hostname and a random port"; a reserved TCP Address gives
a fixed one (https://ngrok.com/docs/universal-gateway/tcp/). The agent runs
on the server side; the page names no client-side software, so a plain
`ssh` to the address works (inference). For TLS endpoints, "you can achieve
end-to-end encryption by terminating at the agent or your upstream
service", and then "the ngrok cloud service can not see payload"
(https://ngrok.com/docs/universal-gateway/tls/).

Fit.

- **As Cloudfield's data path**: one ngrok account carrying every customer
  server hits "100 TCP addresses, then contact us" and 600 new connections
  a minute. A public TCP endpoint has no Cloudfield sign-in in front of it:
  anyone on the Internet reaches the server's SSH port, and only the
  server's own SSH check stands. The edge's admission, per-server limits,
  revocation and connector pass-through are not in that path.
- **As what a customer already has**: a customer with an ngrok account can
  expose a server's SSH port without any edge. Cloudfield could document it
  beside the tailnet path. It costs that customer $0 to $20 a month plus
  data.

Run cost on one Pay-as-you-go account:

| Size | Arithmetic | Month |
| --- | --- | --- |
| 1 TB | $20 + (1,000 - 5) x $0.10 | $119.50 |
| 10 TB | $20 + (10,000 - 5) x $0.10 | $1,019.50 ($919.55 if all at $0.09) |
| New connections | 5,000 included, then $2 per 100,000 | small unless connections churn |
| 1,000 or 10,000 concurrent | no published concurrent limit or price | not established |

End-to-end SSH survives (TCP pass-through). Run-your-own-edge: with ngrok
as the path there is no edge to run, and each self-hoster needs an ngrok
account.

## 3. Family B: the database

Context from section 1: one small write per device-token request, reads in
the connection path, a database that total loss turns into "log in again
and claim again", and a second edge process blocked by memory state, not
by SQLite (the file lock guards one data directory).

### B0. SQLite plus a tested restore (today, plus a drill)

- Removes: nothing new. It proves the existing backup restores.
- Recovery point: the backup interval; "Back `edge.db` up daily"
  (`docs/edge.md:2001`) means up to 24 hours. A cron every 15 minutes with
  the same command makes it 15 minutes.
- Recovery time: a new host, the binary, `aether-edge restore`, DNS. Not
  measured.
- Cost: storage for small files. Build: 0 to 1 pull request (a restore
  drill in the docs or a script). Self-hosters: unchanged.

### B1. Litestream (continuous replication of the SQLite file)

- What it is: "Streaming SQLite Replication"; "Runs as a separate process
  so you can integrate into existing applications with no code changes";
  latest release line "v0.5.x", "Actively maintained"
  (https://litestream.io/). "It runs as a separate background process and
  continuously copies write-ahead log pages from disk to a replica";
  "Litestream works by effectively taking over the checkpointing process";
  a snapshot "every 24 hours by default"; "Each database replicates to a
  single replica destination" (https://litestream.io/how-it-works/).
  `sync-interval` "Defaults to `1s`"; replica types "abs", "file", "gs",
  "nats", "oss", "s3", "sftp", "webdav"
  (https://litestream.io/reference/config/).
- Removes: loss of the edge host's disk between backups.
- Recovery point: about the sync interval, 1 second by default (inference;
  the page does not state the loss bound). Replication is asynchronous.
- Recovery time: same as B0 with a `litestream restore` in place of the
  backup copy. No failover; one writer.
- Cost: an object-storage bucket for a small database. Litestream's own
  config reference gives the request cost that dominates: "sync-interval:
  1s with constant writes: ~2,592,000 requests/month = $12.96/month" at
  the AWS S3 price it quotes ($0.000005 per request); 10 s is $1.30
  (https://litestream.io/reference/config/, read by the verifier). An edge
  that writes on every device-token request writes near-constantly when
  busy (inference). AWS's own S3 price was not read. No licence fee.
  Latest release v0.5.19, published 2026-12-02 (GitHub releases API).
- Self-hosters: optional sidecar. The edge stays one binary with embedded
  SQLite; the store keeps one back end.
- Build: 1 to 2 pull requests (compose file and guide, restore drill). One
  thing to check first: Litestream takes over checkpointing and holds a
  read transaction, while `aether-edge backup` and restore run `PRAGMA
  wal_checkpoint(TRUNCATE)` (`store/backup.go:242-249`). Whether the two
  coexist: not tested, not established.

### B2. LiteFS

- What it is: "a distributed file system that transparently replicates
  SQLite databases"; "stable and running in production environments" yet
  pre-1.0; "We are not able to provide support or guidance for it. Use with
  caution." (https://docs.fly.io/litefs). It "intercepts SQLite journal and
  WAL writes over FUSE", uses "leases via Consul to determine the current
  primary node", and "asynchronous replication"
  (https://docs.fly.io/litefs/how-it-works). The repository README says
  "actively maintained but is currently in a beta state"
  (https://github.com/superfly/litefs). Latest release v0.5.14, published
  2025-04-22; last commit 2026-10-30; repository not archived (GitHub API,
  read by the verifier). The state of LiteFS Cloud: not established.
- Removes: host loss, by keeping a live replica. But a replica database
  does not make a second edge (section 1.1), so the replica would sit under
  a cold standby.
- Cost to the single binary: FUSE and a Consul lease on every edge host.
  Build: 3 or more pull requests. Vendor says it does not support it.
- Verdict from the sources: a larger moving part than the failure it
  removes.

### B3. libSQL / Turso

- Prices (https://turso.tech/pricing): Free $0 (5 GB, 500 million rows
  read, 10 million written, 1 day point-in-time restore); Developer
  "$4.99" (9 GB, 2.5 billion read, 25 million written, 10 days); Scaler
  "$24.92" (30 days); Pro "$416.58" (90 days).
- What it is: "Fully managed platform for Turso and libSQL databases, with
  branching, analytics, backups" (https://docs.turso.tech/introduction).
  Self-hosting the server and a Go driver without cgo: not established
  from the page read.
- Removes: disk loss (managed backups, point-in-time restore).
- Costs: every `UseDevice` write and every admission read becomes a
  network call to another company, and that company's outage stops
  admissions. A self-hoster would need a Turso account, or the store keeps
  the local SQLite path as a second back end.
- Build: 2 to 4 pull requests if the SQL carries over unchanged (not
  established), plus the outage handling.

### B4. Cloudflare D1

- Prices (https://developers.cloudflare.com/d1/platform/pricing/): Paid
  "First 25 billion / month included + $0.001 / million rows" read, "First
  50 million / month included + $1.00 / million rows" written, "First 5 GB
  included + $0.75 / GB-mo"; "There are no data transfer (egress) or
  throughput (bandwidth) charges". Needs Workers Paid, $5 a month.
- Limits (https://developers.cloudflare.com/d1/platform/limits/): "10 GB
  (Workers Paid) / 500 MB (Free)"; Time Travel "30 days (Workers Paid) / 7
  days (Free)"; "Each individual D1 database is inherently single-threaded,
  and processes queries one at a time".
- Fit: only as the store of a Workers edge (A3). Use from the Go edge over
  an HTTP API: not established from the pages read. On its own it is not an
  option.

### B5. Managed Postgres

| Service | Entry price | Source |
| --- | --- | --- |
| Neon | Free: 100 CU-hours and 1 GB per project. Launch: "$0.106/CU-hour", "$0.35/GB-month", "no monthly minimum", history "Up to 7 days", suspends after 5 minutes unless disabled | https://neon.com/pricing |
| Supabase | Free: 500 MB, "paused after 1 week of inactivity", no automatic backups. Pro "from USD 25/month", "Daily backups stored for 7 days", point-in-time recovery "$100 per month per 7 days retention" | https://supabase.com/pricing |
| AWS RDS for PostgreSQL, us-east-1 | db.t4g.micro $0.016/h Single-AZ (x 730 h = $11.68), $0.032/h Multi-AZ ($23.36); gp3 $0.115/GB-month Single-AZ, $0.23 Multi-AZ. With 20 GB: $13.98 and $27.96 | **raw**: https://pricing.us-east-1.amazonaws.com/offers/v1.0/aws/AmazonRDS/current/us-east-1/index.csv, publication date 2026-12-02. The pricing page itself showed no numbers |
| Azure Database for PostgreSQL Flexible Server, East US | B1ms $0.017/h (x 730 = $12.41); B2s $0.068/h ($49.64); backup storage $0.095/GB-month; storage $0.115/GB-month (meter "Flex Server Storage / Storage", verifier). High availability on Burstable: not established | **raw**: https://prices.azure.com/api/retail/prices (filter: service "Azure Database for PostgreSQL", region `eastus`, consumption). The pricing page showed "$-" |
| Fly Managed Postgres | Developer "$4.00" (Shared-1x, 256 MB, storage included, 5 GB cap); Basic: Shared-2x, 1 GB, "$38.00"; Starter "$72.00"; Launch "$282.00"; storage "$0.28 per GB" except Developer; "All plans include high availability and backups" (as extracted; verifier re-read: the product page does list Developer) | https://docs.fly.io/mpg, https://docs.fly.io/about/pricing |

- Removes: disk and database-host loss; gives point-in-time restore and,
  on the dearer tiers, failover of the database.
- Does not remove: the edge host and process as the single point. The
  relay still runs in one process (section 1.1).
- Adds: a network hop on every token check and admission
  (`connect.go:357-378`), and a new way to be down.
- Self-hosters: either they must run Postgres, which ends "one static
  Linux binary ... with an embedded SQLite database"
  (`docs/edge.md:920-921`), or the store keeps two back ends for good. The
  store's SQL is SQLite-specific in places: `unixepoch()`
  (`edgestore.go:382`), `WITHOUT ROWID` (`:261`), triggers (`:306-326`),
  `VACUUM INTO` backups (`backup.go:284`), pragmas (`edgestore.go:100`),
  SQLite error codes (`:453-458`). Backup, restore, the compat-floor
  migration scheme and the `retiring` report read the file directly.
- Build: 6 to 10 pull requests for a second back end with its tests, and
  every later store change written twice.

## 4. Comparison tables

Sizes: S = 1,000 concurrent long-lived connections and 1 TB relayed a
month; L = 10,000 and 10 TB. Run costs are from the arithmetic above and
exclude what Cloudfield pays for its present host, which this report did
not establish. Build cost is inference throughout.

### Family A

| Option | Replaces | Build cost | Run cost S / L | Latency | Egress | End-to-end SSH | Run your own edge | Lock-in | Biggest risk |
| --- | --- | --- | --- | --- | --- | --- | --- | --- | --- |
| Keep the relay; add regional relays as today | nothing | 0 | host prices: not established | regional relay shortens the path; servers measure it (`docs/edge.md:1750-1759`) | paid at each host | kept | kept | none | one edge process for sign-in and admission |
| A1 Cloudflare Tunnel + Access, Cloudfield's account | splice, dial-out, admission, sign-in | 8 to 15 PRs, mostly removing and re-homing | $7 per person: $7,000 at 1,000 people, $70,000 at 10,000; per GB not established | near entry on both sides; not measured | no per-GB price found | kept with client-side `cloudflared`; lost with Access for Infrastructure | lost: a Cloudflare account and zone, no edge | high | terms 2.2.1(a) and (j); 1,000 tunnels per account |
| A1 variant: customer's own Cloudflare account, documented beside the edge | nothing in Cloudfield | 1 PR (a guide) | $0 to Cloudfield; customer free to 50 people | as above | none to Cloudfield | kept | kept (edge unchanged) | none for Cloudfield | support load for a path Cloudfield does not control |
| A2 Spectrum in front of the relay | front door only | 1 to 2 PRs (PROXY protocol, guide) | raw TCP needs Enterprise: not established. SSH-app price would be $1,020 / $10,020 | anycast entry; origin still one host | $1/GB on Pro and Business SSH apps | kept in pass-through | kept; front is optional | medium | price unknown without a sales quote; client address only through PROXY protocol, which is Enterprise-only |
| A3 Workers + Durable Objects as the edge | everything: sign-in, admission, registry, splice, store | 25 to 40 PRs (a rewrite), or two implementations | S: $5 to $1,457; L: $5 to $14,574, by hibernation, packing and message size (upper bound only without the Hibernation API or with unbroken streams) | near entry; object fixed where first created | $0 | kept, but Cloudflare ends the outer TLS and sees tokens and cookies | lost unless the Go edge is kept too | very high | terms 2.2.1(j); forced disconnects on updates; duration bill if sessions never idle |
| A4 Fly.io for regional relays | nothing; a hosting choice | 1 PR (PROXY protocol) plus config | S: $49 to $149; L: $246 to $1,246, by region | near anycast entry to one Machine per relay | $0.02 to $0.12 per GB | kept | kept; no Fly account needed | low | per-GB egress with no cap; client-address limits until PROXY protocol |
| A5 ngrok as the path | splice and dial-out; drops admission | 3 to 6 PRs | $119.50 / $1,019.50 | not established | $0.09 to $0.10 per GB | kept | lost: each needs an ngrok account | high | server SSH port public with no edge sign-in; 100 TCP addresses per account |

### Family B

| Option | Replaces | Build cost | Run cost (entry; S and L are the same, the database does not grow with relayed bytes) | Latency | Egress | End-to-end SSH | Run your own edge | Lock-in | Biggest risk |
| --- | --- | --- | --- | --- | --- | --- | --- | --- | --- |
| B0 SQLite + tested restore | nothing | 0 to 1 PR | about $0 | none | none | none | unchanged | none | recovery point is the backup interval (24 h as documented) |
| B1 Litestream | the backup cron, not the store | 1 to 2 PRs | bucket price: not established | none (separate process) | small | none | unchanged; sidecar optional | low | interplay with the edge's own `wal_checkpoint(TRUNCATE)` untested |
| B2 LiteFS | the file system under the store | 3+ PRs | Consul and a second host: not established | FUSE on every write: not measured | replication traffic | none | harder: FUSE and Consul | medium | beta, unsupported by its vendor |
| B3 Turso / libSQL | the store's engine | 2 to 4 PRs | $4.99 (Developer), $24.92 (Scaler) | a network call per token check | none listed | none | account needed, or two back ends | medium | third party in the admission path |
| B4 Cloudflare D1 | the store, only with A3 | part of A3 | inside Workers Paid $5 | in-platform | $0 | none | lost with A3 | very high | only exists with the Workers rewrite |
| B5 Managed Postgres | the store's engine | 6 to 10 PRs, then every store change twice | Neon $0 to usage; RDS $13.98 single, $27.96 Multi-AZ; Azure $12.41; Supabase USD 25; Fly $4 (Developer) or $38 (Basic) | a network call per token check | provider-dependent | none | must run Postgres, or two back ends | medium | large cost for a failure that is already recoverable; still one edge process |

## 5. When each family is worth it

**Family A.** For Cloudfield as the default path, none of the provider data
paths is worth it today. Tunnel with Access, Workers and ngrok each remove
"anyone can run their own edge" or make it depend on an account at that
provider; Workers puts Cloudflare where it reads sign-in cookies and
device tokens, which the edge's own guide rules out, and Tunnel with
Access replaces those with a Cloudflare sign-in that Cloudflare holds by
design; and the
Cloudflare self-serve terms forbid using the services "to provide a virtual
private network or other similar proxy services", which a relay business
would have to clear in writing before building on it (the clause itself
allows what Cloudflare permits in writing). The Workers price runs from
about $5 a month, with the Hibernation API and sessions that idle between
bursts, to about $1,400 a month per 1,000 connections held 8 hours a day,
without it or with sessions that stream without pause. The pricing page
bills hibernation-eligible idle time at zero, so the low end is the
likelier at 1 TB a month (inference), but the burst pattern and whether a
hibernating splice works were not established. What is worth it is narrower.
Fly.io, or any host with many regions, is a reasonable place to run more of
the regional relays Cloudfield already has, at about $49 to $149 a month
for three regions at 1 TB, once the relay can read a PROXY header; that
keeps both strengths and adds no lock-in. Spectrum is worth a sales
conversation only if a volumetric attack on the one edge host becomes a
real event, since its raw-TCP price is not published. A customer's own
Cloudflare Tunnel or ngrok is worth one page of documentation as an
alternative, not a product change. A provider path becomes worth it for
Cloudfield itself only if the company decides that operating relay hosts is
not its business and accepts a hosted-only product; that is a decision
about the second strength, not a technical finding.

**Family B.** A managed database is not worth it now. The database is not
what keeps the edge to one process: the registry of control connections and
splices lives in memory (the exclusive lock only guards one data
directory, section 1.1), so Postgres,
Turso or LiteFS alone buys recovery, not scale or availability. And
recovery is cheap to get without them: the data is small rows, total loss
means people log in and claim again while members and roles survive on the
servers, and backup, verification and restore already exist. The step that
pays is the cheapest: a tested restore drill and a shorter backup interval
(B0), and if a recovery point of seconds is wanted, Litestream as an
optional sidecar (B1) after its interplay with the edge's own checkpoint is
tested. Managed Postgres becomes worth its 6 to 10 pull requests and its
cost to self-hosters only as one part of a decision to run several edge
processes, and then the registry has to move out of memory first; that
larger design, not the database, is the question to decide.

## 6. Not established

- Size and write rate of a production `edge.db`; memory and CPU per
  spliced connection; the message-size mix of relayed traffic; how many
  people stand behind 1,000 or 10,000 concurrent connections.
- What Cloudfield pays for its present edge host and egress.
- Cloudflare: per-GB or concurrent-connection limits on Tunnel; where the
  `cloudflared access` wrapper's TLS ends (stated nowhere on the pages
  read); Spectrum Enterprise price; the idle timeout of proxied
  WebSockets; how often runtime updates disconnect sockets and whether
  hibernatable sockets survive them; the share of time a relayed session
  has bytes in flight; whether clause 2.2.1(j) covers a relay product.
- Fly.io: Machine prices outside `iad`, `ewr`, `fra`, `sin`; idle timeout
  of raw TCP services; TLS-ALPN-01 through a TCP pass-through.
- ngrok: concurrent connection limits, idle timeouts, the boundary between
  the $0.10 and $0.09 tiers.
- Litestream beside the edge's own checkpointing; LiteFS Cloud status;
  Turso self-hosting and a cgo-free Go driver; D1 from outside Workers;
  object-storage prices at the provider's own page; Azure Burstable high
  availability.
- Any latency number. None was measured for this report.

## Verification

Verifier with a fresh context, 2026-12-03. Nothing was run against a
hosted edge; no sign-in.

**Repository citations checked: about 100**, every `file:line` in sections 1 to
4. All say what the sentence claims; no line number was wrong. Two claims
were incomplete (below). The write list was checked against every
`ExecContext`/`BeginTx` in `internal/edge/store/*.go`.

**External sources re-fetched: about 40 pages.** Read raw (curl or JSON API):
Cloudflare terms, Spectrum overview, Spectrum PROXY protocol and
configuration pages, Cloudflare WebSockets, Durable Object data location,
TCP sockets, Tunnel and SSH pages, D1 pricing and limits, AWS RDS price
list CSV (publication date 2026-12-02T14:22:57Z), Azure retail price API,
Litestream pages, LiteFS page, README and GitHub releases. Through the
fetch tool: Cloudflare Zero Trust plans, account limits, Workers and
Durable Objects pricing and limits, Durable Object WebSockets, Spectrum SSH
product page, network-cdn plans, Fly pricing, services, configuration,
regions and MPG, ngrok pricing, limits and TLS, Turso pricing and
introduction, Neon, Supabase. Every price and limit in the comparison
tables matched. Every worked sum was redone and is right: DO $1,377.40,
$0.08, $7.17, $74.85, $1,457.25, $1,382.48, $13,819.00, $2.14, $749.85;
per-GB request table; Spectrum $1,020 / $10,020; Fly $22.93, $48.93,
$148.93, $246.17, $1,246.17; ngrok $119.50, $1,019.50, $919.55; RDS
$13.98, $27.96; Azure $12.41, $49.64; Tunnel $7,000 / $70,000.

Load-bearing claims confirmed: clause 2.2.1(j) word for word, and (a), in
the Self-Serve Subscription Agreement "Last Updated September 12, 2025",
current on 2026-12-03, under "Unless otherwise expressly permitted in
writing by Cloudflare"; section 8 suspension text word for word; 1,000
tunnels, 25 replicas, 500 applications, 50,000 routes, 1,000 virtual
networks; Zero Trust $7/user/month, Free 50 users; DO $0.15/M requests,
$12.50/M GB-s, 20:1, outgoing free, 128 MB billed; Workers "no additional
charges for data transfer (egress)" (the DO pricing page is silent on
egress, so DO egress $0 stays inference); Fly prices, egress tiers,
`proxy_proto` (v1 default, v2 optional); ngrok prices and rate limits;
Spectrum "Available on Paid plans", raw TCP Enterprise add-on; Neon,
Supabase, Turso entries; Litestream v0.5.x, 1 s sync, one replica;
LiteFS beta and unsupported by Fly.io.

Hibernation question: a WebSocket that passes bytes continuously does not
hibernate. Each incoming message is an event, "Events such as ... incoming
requests ... prevent hibernation", and the object is evicted only after it
"receives no events (such as alarms or messages) for a short period"
(DO WebSockets page). But the pricing page bills nothing for an idle,
hibernation-eligible object "even before the runtime has hibernated
them", which the report had not used.

Claims changed (old -> new):

- `edge.lock` stops a second edge process; "Items 1 and 2 remain" -> the
  lock guards one data directory and follows from the local store; only
  the in-memory registry is a barrier of its own (inference).
- One write per device-token request -> also three per admitted SSH
  connection (token checked at `connect.go:140` and `:359`, plus
  `account_reach`).
- Write list -> added sign-out, device revocation, dropped device sign-in
  (`accounts.go:136-137`, `devices.go:145-146`, `:291-292`).
- Whether Spectrum sends PROXY protocol: not established -> it sends v1
  or v2 on TCP apps, Enterprise plan only.
- How long a DO stays awake after a message: not established -> not
  billed under the Hibernation API; the S bill likely sits near the low
  end (inference); the $1,377 duration line is the bound for plain
  `accept()` or unbroken streams.
- Section 5: "Workers and Tunnel put Cloudflare where it can read ...
  device tokens" -> Workers does; Tunnel with Access replaces the tokens
  with Cloudflare's own sign-in.
- Section 5: Workers "poor if they do not (about $1,400)" -> a range whose
  low end is likelier at 1 TB (inference), not established.
- Cloudflare ends the outer TLS in A3 -> kept, marked as a necessary
  inference (the Worker must read the token to check it).
- Fly $4 Developer Postgres "unresolved" -> listed on the MPG page
  (256 MB, 5 GB cap); "High availability with automatic failover" quote
  -> "All plans include high availability and backups" (as extracted).
- Azure storage per GB: not established -> $0.115/GB-month.
- Litestream object-storage cost: not established -> Litestream's own
  example, $12.96/month in S3 requests at 1 s with constant writes;
  latest release v0.5.19 (2026-12-02).
- LiteFS release date: not established -> v0.5.14, 2025-04-22; last commit
  2026-10-30.

Verdicts. Family A's "none worth it as the default path" stands; the
terms, run-your-own-edge and token-exposure reasons are sourced. The
Workers cost argument leaned toward "no change" beyond the evidence and
was rewritten; it does not carry the verdict. Family B's "not worth it
now" stands: the in-memory registry alone keeps the edge to one process.
Build costs (PR counts) remain the collector's inference throughout.

Still unverified: whether clause 2.2.1(j) covers a relay (legal);
where the `cloudflared access` TLS ends; Spectrum Enterprise and Tunnel
per-GB prices; Fly MPG Developer high availability; the "nearest
Cloudflare data center" quote, which the fetch tool reported but the raw
Markdown of the Tunnel page does not contain (probably a diagram
caption); every latency, memory and message-size figure.
