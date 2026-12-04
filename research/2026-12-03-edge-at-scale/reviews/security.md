# Security review of `docs/plans/2026-12-03-edge-at-scale.md`

Role: a security engineer who reviews remote-access products for
enterprise buyers. Read: the plan; `evidence/01`, `06`, `07`;
`docs/edge.md` (Access policies, What an attacker can do, Revoking access,
During an edge outage, MCP connectors, Regional relays, Egress budget,
Backup and recovery); `docs/security.md:42-43, 1025-1176`; the code named
below. Nothing was run against any hosted host. One URL was fetched
(Cloudflare terms, 2026-12-03). Line numbers are of the working tree at
`6f177c29b`.

## Findings

### S1. "A compromised edge cannot let itself in under the default policy" is not exactly true, and there is no default

Plan, 6.3: "**A compromised edge cannot let itself in** under the default
policy, where a forged sign-in only yields a device waiting for approval.
Under the `account` policy it can reach members of servers that chose it."

Wrong in three ways:

1. **There is no default a server lands on.** `cloudfield-server setup`
   "has no default: it repeats until the answer is 1 or 2"
   (`cmd/aether-server/setup.go:410-433`), and `account` is option 1.
   Install refuses `--edge-url` without `--edge-access`
   (`cmd/aether-server/install.go:215-222`); the flag itself refuses an
   empty value (`cmd/aether-server/edge.go:51-60`). Only an unset value
   inside the code reads as `approved-devices`
   (`internal/edge/proto/policy.go:18-28`, `cmd/aether-server/main.go:331`).
   `docs/security.md:42` says "By default a person approves every new
   device", which the setup code contradicts (worth a line under Found on
   the way). How many servers on the hosted edge chose `account` is not
   established; `edge.db` holds it (`servers.access_policy`,
   `internal/edge/store/edgestore.go:208`), so it is a read-only reading.
2. **Under `approved-devices` a compromised edge can still get in through
   an MCP connector.** `docs/edge.md:858-863`: TLS ends at the edge, and a
   compromised edge "can read and alter every connector request and
   answer, including tokens and the pairing code typed on the consent page,
   and act as that connector's member under either policy". A connector
   launches and messages sessions as that member (`docs/edge.md:743-744`),
   which is code execution in that member's workspaces. "Cannot let itself
   in" holds only for servers whose members use no connector.
3. Under `account` it is not "members of servers that chose it" but "any
   member, including a super admin, of every `account` server"
   (`docs/edge.md:548, 587`).

Should say: "Under `approved-devices` a forged sign-in yields only a pending
device; but a compromised edge reads and can act as any MCP connector it
relays, under either policy. Under `account` it acts as any member of every
`account` server. Setup has no default policy; the share of hosted servers
on `account` is a section 7 reading (`SELECT access_policy, count(*) FROM
servers` on a backup copy)." Add that reading to section 7.

Severity: **changes a sentence** (it is one of the two strengths the plan
says every step keeps; a buyer reads this sentence first).

### S2. "The relay cannot read SSH" lists one exception; the docs list more

Plan, 6.3: "**The relay cannot read SSH.** The exception is stated in the
docs: MCP connector requests are HTTP that the edge can read."

The SSH bytes claim is true (`docs/edge.md:28-29, 1582-1583`). But for a
buyer the statement is "the relay operator cannot get at my code", and
`docs/edge.md:591-603` lists what a compromised edge can still do besides
connectors: learn who connects to which server and when; send a client's
first `cloudfield link --from-edge` to another server
(`docs/edge.md:439`), after which `git push aether` delivers the repository
to that server; serve a join page whose script reads an invitation secret
and accept that invitation; make every server send unauthenticated
`GET /v1/relay` to 16 hosts of its choice (unsigned relay list). Under
`account` the forged grant (S1) reaches the same data SSH carries. Step 9
also turns "can learn who connects to what" from live observation into a
stored history (S9).

Should say: "SSH bytes are end to end. The edge and each regional relay see
who connects to which server, when and how much; a compromised edge can
also redirect a `--from-edge` first link, steal one invitation through the
join page, act through MCP connectors, and under `account` act as any
member." That is the trust page's text too (evidence 07 item 2 asks for
"the two exceptions"; there are more than two).

Severity: **changes a sentence**.

### S3. Step 10 does not answer "device tokens never expire", and the sign-in time it relies on is per account, not per device

Plan step 10: "Server setting for the maximum age of a sign-in; document key
custody", and 1: "device tokens that never expire" as a gap.

The only sign-in time a grant carries is `Account.IdentityAt`, "the
account's last browser sign-in at the edge"
(`internal/edge/proto/identity.go:46-57`), stored per account
(`internal/edge/store/edgestore.go:166`, `store/accounts.go:43-46`). Any
browser sign-in by the account, on any device, refreshes it. So a device
whose token and key were stolen keeps passing a maximum-age check for as
long as the real person keeps signing in elsewhere. The token and the
device key sit side by side in the client's config directory
(`docs/edge.md:412-413`), so the realistic theft (laptop, backup, synced
dotfiles) yields both, and "A stolen device token: Nothing" (`:589`) does
not cover it. Evidence 07 item 11 asked for two things, a server setting
"and an optional device-token lifetime at the edge", and warned "The time is
the edge's word, so this limits stale sign-ins, not a compromised edge"; the
plan dropped both halves. Evidence 07 section 7 item 6 ("it answers 'tokens
never expire'") is wrong for the same reason.

Should say: "Step 10: a device-token lifetime or idle expiry at the edge
(the edge already keeps each device's last use, `edgestore.go:199-200`),
and, if a server-side age is wanted, a per-device sign-in time in the
grant. The age is the edge's word: it limits stale devices, not a
compromised edge."

Severity: **changes a ranked step** (content of step 10).

### S4. Key rotation ranked at step 10 as "document key custody" is too little and, given server update lag, too late

Plan step 10 and decision list; evidence 07 item 12 has "R as a
requirement" and "document custody and the compromise procedure".

Today a leaked `edge_key` has no recovery short of every operator running
`sudo cloudfield-server edge trust` by hand (`docs/edge.md:1993-1999`;
`docs/security.md:1042-1043`), and under `account` it admits the holder to
every `account` server as anyone (`docs/edge.md:587`). A successor key a
server accepts must already be in the server's binary before a compromise;
the more servers enroll before it ships, the more stay on binaries that
cannot follow. The plan recommends growth, adds a second host holding the
key (step 12) and hourly off-host backups (step 6), each a new place the
key or its backups can leak. The mechanism to build on exists: retirement
notices are already signed under the pinned key (`docs/edge.md:1303-1306`).

Should say: rank "a written compromise procedure" with step 6 (now), and
"servers accept a successor key announced under the pinned key, the
successor held offline" before step 12 and before the hosted edge grows
past the point where hand-run `edge trust` on every server is acceptable.
Step 6 should state that the off-host backup is `edge.db` only, never
`--with-key` (`docs/edge.md:2003`), and that the bucket is a sub-processor
for `docs/privacy.md`.

Severity: **changes a ranked step**.

### S5. Step 4 cannot end an abuser's connection at a regional relay

Plan step 4: "let a block end open connections without a restart"; 6.2:
"One owner of both ends can relay anything".

The abuser step 4 targets owns both ends. A connection at a regional relay
is ended only by its server, "on the edge's word" (`docs/edge.md:615-617`);
the relay has no close path (only `GET /v1/relay` and
`GET /v1/relay/conn/<id>`, `internal/edge/regional/regional.go:145-146`),
and "only stopping the relay ends that connection" (`docs/edge.md:1571`).
The abuser's server ignores `close_conn`. The server also picks its relay
itself (`home` message, `internal/edge/relay/control.go` `case
edgeproto.Home`), and "Connections already at a relay stay unpaced until
they end" (`docs/edge.md:1978-1979`). So the cheapest evasion of both the
block and the budget is to route through a relay. Counting per server or
account at relays is also missing: a relay reports one total since start
(`docs/edge.md:1587-1589`, `regional.go:396`), not per connection, and a
compromised relay can report a false count (`docs/edge.md:1554-1556`).

Should say: "Step 4 needs relays that count per connection and that the
edge can tell to drop a connection (or a maximum lifetime per pass), or a
blocked server is handed no relay. Per-account bytes must come from the
edge and its relays, never from a server's own report."

Severity: **changes a ranked step**.

### S6. Step 11 widens the revocation window, which the plan's rejection of the alternative hides

Plan, section 5 row "Relays admit without the edge for a time": "Not as
designed: a device revoked at the edge could open new connections until its
grant expires. Step 11 gets most of the gain without that." Step 11: "the
server reports the connections it still holds, the edge checks each against
its tokens and blocks before keeping it."

The rejection is stated correctly but too narrowly: evidence 06
(lines 376-407) says the grant would be renewable and that the window
"applies whenever the edge cannot reach the server, not only in an edge
outage". What the plan leaves out is that step 11 is the first half of that
same option and carries its own cost, which evidence 06 states: keeping
established connections for a time T means an edge-side revocation made
"during or just before an outage takes effect up to T later instead of up
to 90 s later", and "an attacker who can cut a server off from the edge but
not from the relay gains T". A server cannot tell an edge restart from a
partition, so step 11 replaces the documented 90 s bound
(`docs/edge.md:617-621`) with T for every partition. T is at least the
restart plus the server's reconnect wait, which step 2 makes grow with the
number of servers, and an updater rollback can add 180 + 300 + 120 s (plan
6.2).

Two design requirements the plan should name:

- The server proves each kept connection with the edge-signed grant it
  verified at open (`internal/edge/agent/relay.go:31-45` holds it), so the
  edge checks device, account and block against signed facts, not the
  server's word. Otherwise a server can attribute a connection to another
  account, which matters once step 4 counts and blocks per account.
- The check after restart must run whether or not step 2 skipped the
  directory write. Today the re-check of open connections runs from the
  directory store (`internal/edge/relay/control.go` `storeDirectory` calls
  `r.revoke`); step 2 removes that trigger for an unchanged directory, and
  after step 11 there are open connections to check.

A malicious server gains nothing new: it can already keep relay connections
past an edge restart, because the relay never asks the edge
(`docs/edge.md:1571`).

Should say: "Step 11 keeps established relay connections for at most T and
shows it on the server; an edge-side revocation then takes up to T, not
90 s, also in a partition. The docs' 90 s figure changes."

Severity: **changes a ranked step**.

### S7. Step 12's replica brings back deleted accounts and lifted blocks, not only revoked tokens

Plan step 12: "a second host with a replicated database and the key,
switched by DNS by hand"; 6.4 and 5 name "stale replica revives revoked
tokens" only in evidence 06.

`edge.db` holds "owed deletions and blocks" (`docs/edge.md:1987-1988`). A
replica behind the lost primary restores: revoked device tokens
(`docs/edge.md:2016-2018` already warns for backups), lifted
`accounts block`s, and deleted accounts with their personal data and the
deletions owed to servers that had not yet reconnected, so those servers
never remove that identity's devices (`docs/edge.md:612, 721-723`). The
last is an erasure that silently did not happen. The plan's step does not
mention any of it.

Should say: "Step 12 needs a replay after switching: revocations, blocks
and deletions since the replica's position, from the records of step 9 kept
off the edge host. So step 9 comes before step 12." Also state that the
standby host holds `edge_key` and is in the compromise surface of S1.

Severity: **changes a ranked step** (an ordering dependency).

### S8. Missed abuse: the edge-wide caps are a denial of service lever that growth makes likely

Plan 6.1: "The only edge-wide limits are 10,000 unclaimed servers, 16 relay
origins and 16 regional relays." 6.2 Abuse has no attack on them.

- **Unclaimed cap.** 3 unclaimed per IPv4 address, 3 per /64, 12 per /56,
  48 per /48, each held 30 minutes and renewable
  (`internal/edge/relay/control.go:289-313`, `proto/limits.go:26-28`).
  Holding 10,000 takes about 3,334 IPv4 addresses or about 209 IPv6 /48s;
  then no new server can enroll until they lapse, and each admission scans
  every registration under the registry mutex (`control.go:292`). The code
  comment says the per-block limits "do not bound a sender holding many
  blocks" (`relay/relay.go:145-148`).
- **`/mcp/<server id>` bodies.** The edge reads a body of up to 1 MiB whole
  before any slot or server check, for any id of the right shape
  (`internal/edge/relay/http.go:123-133`; `proto/id.go:29-31`), and the
  public server has no read timeout (`cmd/aether-edge/main.go:275-286`).
  A client that sends almost all of 1 MiB and stalls holds that buffer; one
  address block may hold 1,024 connections (`internal/edge/addrlimit`).
  Inference from code, not run: a handful of addresses can hold gigabytes
  of the one process. The packaged nginx streams the body
  (`proxy_request_buffering off`,
  `packaging/nginx/aether-edge.conf.example:62`), and its default 768
  connections (plan section 4) is then the cheaper target: one address with
  768 slow requests closes the front door for everyone.
- **Egress budget.** 6.2 names one account spending it; a compromised
  regional relay can also spend it with a false count, for the rest of the
  month, "also once the relay is removed" (`docs/edge.md:1554-1556`), and
  every relay added (plan: "more relays where people are") is another host
  that can.

Should say: add these to 6.2 Abuse; step 7 exports refusals by reason;
step 4 or a small step bounds edge-wide unclaimed admissions per larger
block and adds a body-read deadline. The local test of the body case is
cheap and should be run before the claim is made as fact.

Severity: **changes a sentence** (6.2), possibly a step; a single process
makes any memory DoS an outage for every account.

### S9. Step 9's records: new personal data and a flood path into the audit history

Plan step 9 and decision 8: "keeps the edge from holding more personal data
than a log with a retention period".

- No retention number is proposed. The hosted edge's journal retention is
  "the retention period its operator sets" (`docs/privacy.md:323`, evidence
  07). Records of who connected to which server from which address are the
  most sensitive data the edge will hold, and the hourly off-host backups
  of step 6 do not carry the journal, so the plan should say where the
  lines go, for how long, and that account deletion does not reach them
  (the retention period is the bound).
- On the server, the audit history keeps each member's newest 10,000 call
  entries and, apart, 10,000 changes, "so a flood of calls cannot push a
  security change out" (`docs/connectors.md:1148-1151`). If accepted
  connections go into the call class, an attacker using a member's account
  erases the record of what it launched (`run.launch` is a call entry,
  `:1140-1141`) by opening 10,000 connections. Connection records need a
  class of their own.

Severity: **changes a sentence**.

### S10. A buyer's review: incident notice, processor role and pen test are missing; order otherwise right

Plan step 8 lists "location, sub-processors, log retention". Evidence 07
also has: incident response and breach notice "Absent, H, 1 PR" (table,
around line 545; CAIQ SEF-08.1, GDPR Art. 33), controller or processor
role (line 315), and SOC 2 or a pen test (item 18, "every comparable
product read here" states SOC 2). The plan mentions none. A breach-notice
procedure and the processor role are questionnaire lines that block a DPA,
not features. SOC 2 is the owner's decision and should be in section 3,
even if the pick is "not yet". The first steps (SECURITY.md, trust page,
hosted facts, records) are in the right order.

Should say: add "incident and breach notice procedure; controller or
processor role" to step 8, and a decision on a pen test and SOC 2 to
section 3. Move key compromise procedure and device-token expiry earlier
(S3, S4).

Severity: **changes a ranked step**.

### S11. T3's TLS: stated as fact where the evidence says inference

Plan, section 2: "its data path is a provider's tunnel where TLS ends at
the provider"; table: "in T3's own use TLS ends at the provider".

Evidence 06 (lines 60-66) marks it "Inference": a proxied CNAME to a tunnel
whose ingress is a loopback HTTP origin, with Cloudflare's own table saying
that service type "Proxies incoming HTTPS requests to your local web
service over HTTP". The inference is strong, but the brief forbids stating
it as fact. Fairness also needs the other half from the same evidence: T3's
relay "never sees session tokens" and offers device approval
(`requireConnectDeviceApproval`), while Cloudfield's own edge ends TLS for
MCP connector traffic and sees its tokens (`docs/edge.md:858-863`). The
honest difference is SSH end to end for terminals and git, not "TLS ends at
the provider" versus "nobody ends TLS".

Cloudflare terms: fetched https://www.cloudflare.com/terms/ on 2026-12-03;
the lead-in "Unless otherwise expressly permitted in writing by
Cloudflare" and 2.2.1(j) "use the Services to provide a virtual private
network or other similar proxy services" are quoted correctly, "Last
Updated September 12, 2025". The section 2 bullet says the terms "forbid"
it without the qualifier section 8 has ("Whether Cloudflare's clause covers
a relay product; a legal question"); T3 runs a third-party product on
Cloudflare Tunnel on T3's own account (evidence 06), and an Enterprise
agreement exists as a separate contract. The bullet should carry the
qualifier, and the clause should not be a reason on its own.

Severity: **changes a sentence**.

### S12. Notes

- 6.3 "**A regional relay holds no key and no database.**" It holds its own
  TLS private key (`docs/edge.md:1577`). Say "no signing key, no database,
  no token". **Note.**
- Step 2's "write owner and directory only when they changed": safe if the
  comparison is against the stored rows, because the server, not the
  edge's directory, decides access (`internal/sshd/edge.go`; the edge's
  directory only pre-filters admission and lists servers,
  `internal/edge/service/access.go:76-95`). A stale directory at worst
  issues a grant the server refuses or refuses a new member until the next
  push. Owner reports self-heal at every session. The step should say the
  comparison covers every field, including invitation expiry and identity
  fields, and keep the post-store re-check (S6). **Note.**
- #1418 was not opened for this review.

## Checked and found sound

- Grants and regional passes live at most 60 s with 30 s skew
  (`proto/grant.go:28-33, 87`; `regionalpass.go:50-53`); passes name no
  account or device; a relay cannot open a connection or learn a token
  (`docs/edge.md:1556-1560, 1580-1582`). The plan's relay statements match,
  except S12's first note.
- The rejection of a provider path and of Workers on the ground that the
  provider reads sign-in tokens matches evidence 05 (Workers: "Cloudflare
  ends the outer TLS and sees tokens and cookies").
- "Session recording belongs on the server" matches evidence 07 and
  `docs/security.md:41`.
- Decision 3's warning that automatic failover risks two edges with one key
  is right; `flock` does not cross hosts (`docs/edge.md:1990-1991`).
- Step 4's direction (end open connections on a block) closes a documented
  gap (`docs/edge.md:613`) for connections the edge carries itself.
- Both strengths survive every step as written, with S6's revocation delay
  and S7's stale replica as the costs a buyer must be told.
