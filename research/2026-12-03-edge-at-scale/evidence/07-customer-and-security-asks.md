# 07 - What customers and security reviewers will ask of the edge

Collected 2026-12-03. Repository claims carry `file:line` at commit
`6f177c29b`. Outside claims carry a row number (`S 1.18`) of
[07-sources-raw.md](07-sources-raw.md), which holds the URL, the quote and how
it was checked; every page there was read on 2026-12-03. Stage rankings and
build costs are inferences and are marked so. Nothing was run against a live
edge. `nproc` is 8; no measurement was taken for this part.

## Verdict

The trust design already answers the hardest questions the questionnaires
and vendor pages below put to a hosted relay (can the vendor read traffic,
what can a compromised vendor do), and it is written down; whether that
exceeds what reviewers expect is an inference, not measured. What is missing is almost all around
the design, not in it: identity beyond GitHub, a record of who connected, a
published operations story (status, uptime, where data sits, who else
processes it, how to report a flaw), and team-level controls. None of the
gaps needs the relay to read SSH or needs a feature that a self-hosted edge
could not also have. Two common asks (session recording, central policy
decided at the relay) would tempt a design that breaks the two strengths.
For recording, Teleport and Tailscale record at the endpoint (S 4.7, 1.38);
for central policy no source here shows how others split it, and the
endpoint answer in section 3 is a proposal (inference).

## 1. What the design already answers well

| Strength | Evidence | What it answers in a review |
| --- | --- | --- |
| SSH is end to end; the relay copies bytes | `docs/edge.md:28-29`, `docs/edge.md:1582-1583`, `docs/plans/2026-09-27-edge-remote-access.md:29-30`; a TLS-terminating relay was rejected (`...edge-remote-access.md:59`) | "Can the vendor read our traffic?" No, for SSH. Same claim Tailscale makes of DERP (S 1.21, 1.31) and Teleport of its proxy (S 4.7). ngrok terminates TLS by default and sells end to end as "Contact us" (S 2.9, 2.13) |
| The server alone authorizes; the policy is set only on the server host | `docs/edge.md:29-30`, `docs/edge.md:562-564`, `docs/plans/2026-09-28-edge-access-policies.md:26-32` | "What can a compromised vendor do?" See the exact list below |
| Default policy `approved-devices`: a forged grant yields a pending device | `docs/edge.md:69`, `docs/edge.md:587`; tests `internal/edge/edgetest/malicious_test.go:109` (`TestMaliciousEdgeApprovedDevices`), `:359`, `:400` | Same purpose as Tailscale's Tailnet Lock: "even if Tailscale were malicious ... attackers can't send or receive traffic" (S 1.42). Here it is the default, not an opt-in |
| Host key pinned by server id on every connection | `docs/edge.md:42`, `docs/edge.md:429-431`, `...edge-remote-access.md:102-104` | The edge cannot pose as a linked server (`docs/edge.md:591-592`) |
| Claim secret and join secret never reach the edge | `docs/edge.md:536-538`, `...edge-access-policies.md:33-34` | The edge cannot take a claim |
| Secrets stored only as hashes | `docs/edge.md:1987-1988`; token hash `internal/edge/proto/id.go:104`; columns `internal/edge/store/edgestore.go:172,180-181,195` | A database leak yields no usable token. A stolen token alone gives nothing: the server also wants the device key (`docs/edge.md:589`) |
| Operator commands only remove and block | `docs/edge.md:2304-2305`, `...edge-access-policies.md:126-128` | No support back door to list in a review |
| Signed, attested, staged releases | Signed manifest `docs/security.md:1276-1284`; image attestations `.github/workflows/release-build.yml:499-512`; promotion attestation checked with cosign `docs/edge.md:1129-1141`, `docs/edge.md:2072-2080`; 24-hour soak and admin-only move to `stable` `docs/edge.md:2264-2268`; signer never runs the released commit's code `docs/security.md:1386-1396` | Change management and supply chain (CAIQ CCC-02.1, S 6.30; MVSP 3.5 provenance, S 6.93) |
| Anyone runs their own edge from the same binary | `docs/edge.md:918-928` | Residency, dedicated edge, "our data must stay on our hardware". ngrok sells this as a separate "Private Cloud Edition" (S 2.26); Teleport and Coder self-host (S 4.20, 5.13) |
| Both sides dial out on 443, through `HTTPS_PROXY` | `docs/edge.md:4-5`, `docs/edge.md:69-70`, `docs/edge.md:1593-1594` | No inbound firewall rule at the customer |
| An edge outage stops nothing that runs; direct paths and server-side revocation keep working | `docs/edge.md:632-643`, `docs/edge.md:623` | Softens the SLA question. Tailscale says the same of its coordination server (S 1.25) |
| Honest, tested attacker tables, and limits stated against itself | `docs/edge.md:580-603`, `...edge-access-policies.md:148-197`, `docs/security.md:1398-1421` | A threat model exists; it is not one document (section 2f) |
| Account deletion is self-service and reaches each server | `docs/edge.md:711-724`, `docs/privacy.md:340-349` | GDPR erasure |

### Exactly what a compromised edge, or its key, can do

From `docs/edge.md:580-603` and `docs/edge.md:857-863`:

- Under `account`: forge a grant for any account and reach every member's
  workspace on every `account` server on that edge (`docs/edge.md:548,587`).
- Under `approved-devices`: forged grants yield pending devices; it cannot
  admit one (`docs/edge.md:587`).
- Under both it cannot read SSH, impersonate a server to a linked client, or
  take a claim (`docs/edge.md:591-593`).
- Under both it can: learn who connects to which server, when and from
  where; deny service; send a first `--from-edge` link to another server;
  serve a join page that steals one invitation's secret (a pending device
  under `approved-devices`); make servers send unauthenticated `GET
  /v1/relay` to up to 16 hosts; forge an account deletion, which only removes
  access (`docs/edge.md:593-602`).
- MCP connector traffic is the exception: TLS ends at the edge, so a
  compromised edge reads and alters it, tokens included, under either policy
  (`docs/edge.md:602-603`, `docs/edge.md:858-863`).

A compromised regional relay can drop, delay, see addresses, connection ids
and byte counts, exhaust a server's connection count and misreport bytes. It
cannot open a connection, read SSH, learn an account, device or token, or
stop a revocation. It holds no database and no signing key
(`docs/edge.md:1546-1560`, `docs/edge.md:1577-1583`).

A reviewer will press on two things here. First, `account` puts the edge in
the authorization path of every server that chose it, and setup offers it
(`docs/edge.md:542-544`). Second, connectors are not end to end. Both are
documented; neither is hidden.

## 2. Topic by topic

### (a) Single sign-on beyond GitHub

**Exists.** GitHub OAuth, scope `user:email` (`docs/edge.md:943`). Accounts
are keyed by GitHub's numeric id, never login or email (`docs/edge.md:40`).
The stored shape is provider-neutral: `accounts(provider, subject)`
(`internal/edge/store/edgestore.go:160-161`), `Account.Provider`
(`internal/edge/proto/identity.go:52`), and an internal account id apart from
`(provider, subject)`, kept so "later explicit account linking or SSO does
not invalidate identities stored on servers"
(`...edge-access-policies.md:296`; `internal/edge/proto/identity.go:92-98`).
For SSO through an IdP today the docs point to the tailnet path: sign the
tailnet in through Okta, Google Workspace or Entra ID
(`docs/teams.md:178-187`).

**Partial.** The code is not provider-neutral. There is no provider
interface: sign-in is `githubConfig` and `githubAccount`
(`internal/edge/service/oauth.go:45,205`), and one constant is the only
provider any message may name (`internal/edge/proto/identity.go:14-17`).
`CheckProvider` refuses any other at the edge
(`internal/edge/proto/identity.go:39-44`, `internal/edge/service/access.go:63-64`)
and the server refuses a grant naming another provider, because grant
validation calls `Account.Validate` (`internal/edge/proto/grant.go:90`,
`identity.go:69-72`); it also filters its directory and owner lists to
GitHub (`internal/sshd/edge.go:841,852`, `internal/sshd/owner.go:125`,
`internal/sshd/connector.go:265`). In all, 12 non-test Go files name
`ProviderGitHub` or `CheckProvider`.
Google sign-in was built and removed (`...edge-access-policies.md:7-9`). The
reviewer account shows the cost of a second provider: it needed an edge
protocol version, and older servers refuse its assertion as malformed
(`docs/edge.md:853-855`). GitHub's endpoints can be overridden only in a Go
struct that tests use (`internal/edge/service/service.go:73-82`); no flag or
environment variable sets them (`docs/edge.md:1152-1173`), so GitHub
Enterprise Server is not reachable by configuration.

**Absent.** SAML. OIDC with any IdP. SCIM. Enforcing an organisation's SSO.
Account linking: "Another provider is another account ... no email match"
(`...edge-access-policies.md:118-120`). Deprovisioning in an IdP does not
close the edge path: "GitHub sign-ins at the edge ... stay open. Remove the
member to close them all" (`docs/teams.md:196-203`). Whether a GitHub
Enterprise Managed User can sign in through the github.com OAuth app: not
established.

**What "GitHub numeric id" means for a buyer.** A company without GitHub
cannot use the edge path at all. A company on GitHub gets GitHub's own
account security but no control from its IdP: an employee removed in Okta
keeps a working edge sign-in and a device token that never expires
(`docs/edge.md:624-625`) until someone runs `cloudfield member remove`.
Under `approved-devices` the leaver's existing approved devices keep working
until then too.

**What others do.** MVSP 2.1: single sign-on "for all customers at no
additional cost" (S 6.82). Google's VSAQ asks which of SAML 2.0, OIDC, LDAP
the product integrates (S 6.61). CAIQ IAM-07.1: "a process ... to
de-provision ... in a timely manner" (S 6.5). Teleport's free edition has
GitHub SSO only and puts SAML, OIDC and the named IdPs in Enterprise
(S 4.1); so GitHub-only is a known free-tier position. Coder gives OIDC free
and sells group sync (S 5.8, 5.9). Tailscale has SCIM on every paid plan
(S 1.2). ngrok sells SSO as a $10 per user add-on and SCIM in a further $15
add-on (S 2.1, 2.2).

### (b) Audit logs

**Exists, on the server.** A durable audit history of member approvals,
removals, role changes, device revocations, edge sign-in removals, account
shares and connector writes (`docs/connectors.md:1104-1120`), read with
`cloudfield audit` or the `audit.list` RPC, 200 entries a page, the newest
10,000 call entries and 10,000 change entries per member
(`docs/connectors.md:1133-1153`). Every act on a session is on the workspace
timeline with who did it (`docs/teams.md:226-227`). `device review` shows
each device with its account and first-seen time (`docs/edge.md:659-660`).

**Partial, on the edge.** The edge keeps state, not history: an account's
last GitHub sign-in (`edgestore.go:166`), a device's creation and last use
(`edgestore.go:199-200`). Its journal logs enrollments
(`internal/edge/relay/control.go:282`), refused enrollments and requests
refused at the proxy check (`control.go:154`,
`internal/edge/relay/forwarded.go:59-65`), internal failures, and reviewer
sign-ins (`internal/edge/service/reviewer.go:144-200`). A refused member
connection is only counted in `aether_edge_refusals_total`, not logged
(`internal/edge/relay/connect.go:108-111`). Retention is whatever the
operator sets in journald (`docs/edge.md:1956-1959`). Behind the packaged
nginx, its access log records every request's client address, time, path
and status (`docs/privacy.md:300-303`,
`packaging/nginx/aether-edge.conf.example:22-24`); a relayed connection's
path is `/v1/connect/{server_id}` (`internal/edge/proto/api.go:36`), so
that log holds address, server id, time and status, but no account or
device.

**Absent.**

- The edge binary writes no line and no row for a successful sign-in, a device
  token issued or revoked, or a connection it admitted. `oauth.go`,
  `api.go` and `access.go` contain no log call; the one line for an
  admitted connection is at debug level, for a handoff
  (`internal/edge/relay/connect.go:168`). `edge.db` has no event table
  (`edgestore.go:157-297`).
- The server does not record accepted relayed connections: "It logs
  accepted connections only at debug level, which the server does not emit"
  (`docs/privacy.md:336-338`). It logs refused ones
  (`internal/edge/agent/relay.go:60`) and keeps each device's
  `last_seen_at` as state (`internal/store/device.go:400`).
- Device approvals are not audited: `member.device.approve` is not in
  `auditedMethods` (`internal/sshd/audit.go:48-66`; "member approvals" in
  `docs/connectors.md:1115` is `member.approve`). The device row keeps who
  approved it (`approved_by`, `internal/store/device.go:360`) but no
  approval time, so an approval from the CLI or dashboard leaves state,
  not history.
- Edge operator actions (`accounts block`, `servers remove`) leave no record
  beyond the block rows (`edgestore.go:236-245`).
- No export, no streaming, no retention setting. The history is capped by
  count, not time.

So "which device connected to which server, when" cannot be answered today
from either side. Where the edge sits behind the packaged nginx, "which
address reached which server id, when, and with what status" can be read
from the nginx access log, for as long as the operator keeps it.

**What others do.** MVSP 2.7: logs "must include user ID, IP address, valid
timestamp, type of action performed, and object of this action ... stored
for at least 30 days at no additional charge", covering "Authentication
events (success and failure)" (S 6.89, 6.90). CAIQ LOG-09.1, LOG-02.1
(S 6.13, 6.18). VSAQ `servers_logging` (S 6.69). Tailscale: configuration
audit logs on all plans for 90 days, flow logs and SIEM streaming on Premium
and Enterprise (S 1.4-1.8). ngrok: audit logs in the $15 add-on, export
priced per event (S 2.2, 2.8). Cloudflare: Access logs 24 hours free, 30
days Standard, 180 days Enterprise (S 3.3). Coder and Ona: audit logs on the
paid plan (S 5.10, 5.19).

### (c) Status page and uptime

**Exists.** `/healthz`, `/readyz`, Prometheus `/metrics` on loopback, and
the alerts to set (`docs/edge.md:1884-1894`, `docs/edge.md:1945-1949`). The
updater checks readiness, the key fingerprint and that claimed servers
return, and rolls back (`docs/edge.md:2076-2080`). Outage behaviour is
documented (`docs/edge.md:632-643`).

**Absent.** A status page, an uptime figure, an SLA, a maintenance notice
period, an incident history. Nothing in `docs/` names one (searched
`status page`, `SLA`, `uptime`). What the hosted edge's operator monitors in
practice: not established from the repository. A planned upgrade drops every
relayed connection for seconds (`docs/edge.md:2047`), and so does adding a
regional relay (`docs/edge.md:1696`).

**What others do.** Tailscale: "commercially reasonable efforts to maintain
at least 99.9% Uptime", 48 hours' maintenance notice, public status page
(S 1.18-1.20). Teleport Cloud: 99.9% (S 4.21). Cloudflare Business and
Enterprise: 100% (S 3.19, 3.20). ngrok: status page with 90-day uptime, no
contractual figure found (S 2.29). CAIQ I&S-02.1 (S 6.49); VSAQ
`network_monitoring_availability` (S 6.68).

### (d) Regions and data residency

**Exists.** Sign-in data is one `edge.db` on one host (`docs/edge.md:1987-1989`).
The privacy policy lists each field held and how long
(`docs/privacy.md:310-327`). Regional relays carry bytes on a shorter path:
each server measures and picks the fastest (`docs/edge.md:1752-1760`).

**Partial.** Regional relays are a latency feature, not a residency one.
The choice is by speed and the edge wins a tie (`docs/edge.md:1759-1760`);
nobody can pin one. Claim connections and connectors always go through the
edge (`docs/edge.md:1515-1516`). Sign-in, admission and revocation stay at
the edge (`docs/edge.md:33-36`), so account data and connection metadata sit
where the edge is whatever relay carries the bytes, and a relay adds a second
host that sees addresses and byte counts (`docs/edge.md:1564-1565`).

**Absent.** Where the hosted edge and its backups are: not stated in
`docs/privacy.md` (not established). A way for a customer to pin a region.
A statement of which countries bytes transit.

**What others do.** CAIQ DSP-19.1: "specify and document physical data
locations, including locales where data is processed or backed up" (S 6.36).
VSAQ `dc_countries` (S 6.79). MVSP 1.6 (S 6.87). ngrok pins domains to
regions for "data residency for GDPR" (S 2.24, 2.25). Cloudflare sells
Regional Services as an Enterprise add-on and warns it is "a compliance
solution, not a performance optimization" with SLA exclusions for one
country (S 3.15-3.17). Tailscale lets a tailnet disable DERP regions and
sells regional routing on Premium (S 1.33, 1.9). GitHub offers residency
only on Enterprise Cloud (S 5.5). Ona and Teleport answer it by running in
the customer's cloud (S 5.16, 4.20).

### (e) Private or dedicated edges

**Exists.** A customer runs `aether-edge` from a release binary or image
(`docs/edge.md:918-928`), with backup, restore, signed automatic updates and
operator commands (`docs/edge.md:1985-2033`, `docs/edge.md:2061-2080`,
`docs/edge.md:2296-2337`). A server changes edges with documented steps
(`docs/edge.md:75-83`). Behind the customer's own reverse proxy the edge
needs no certificate of its own (`docs/edge.md:964-965`).

**Partial.** A self-hosted edge still needs a GitHub OAuth app and outbound
HTTPS to GitHub (`docs/edge.md:935-938`), and the requirements name a public
IPv4 address (`docs/edge.md:932-933`). Whether one runs wholly inside a
private network: not established; nothing in the docs covers it.

**Absent.** A dedicated edge the company runs for one customer. Private
network reachability of the hosted edge. IP allow lists: the edge counts
requests per address for rate limits only (`docs/privacy.md:333-334`), and
the client address the edge reports to a server is "never an input to
authentication" (`...edge-remote-access.md:159-160`). Published addresses of
the hosted edge for a customer's outbound firewall rule: not established.
With regional relays a server may also dial up to 16 hosts the edge names in
an unsigned list (`docs/edge.md:597-601`), which an egress allow list must
anticipate.

**What others do.** ngrok: dedicated agent connect IPs at $900 per month
per region, account-wide IP restrictions in the governance add-on, a
separate private edition (S 2.7, 2.2, 2.26). Teleport and Coder: self-host
(S 4.20, 5.13). CAIQ I&S-06.1 on tenant segregation (S 6.47).

### (f) What a security review asks

| Review item | Today | Evidence |
| --- | --- | --- |
| Threat model document | Exists in substance, spread over three places; no single page a reviewer is sent | `docs/edge.md:580-603`, `docs/edge.md:1546-1578`, `...edge-access-policies.md:148-197`, `docs/security.md:1025-1068` |
| What a compromised edge can do | Exists, tested | Section 1 above |
| What a compromised regional relay can do | Exists | `docs/edge.md:1546-1560` |
| `edge_key` storage | A file, mode 0600, in the data directory; the edge refuses a looser mode. No HSM or KMS path: `loadKey` reads a file and returns the private key | `internal/edge/service/key.go:21,28-67`, `docs/edge.md:1988-1989` |
| `edge_key` rotation | Absent. "It never changes." A new key makes every server refuse the edge until an operator runs `edge trust` on each host, and each server reports itself ownerless. A server pins one key. The release signing key, by contrast, rotates through a bridge release | `docs/edge.md:1993-1999`, `docs/edge.md:390-399`, `...edge-access-policies.md:323,341-345`, `docs/security.md:1298-1302` |
| `edge_key` compromise | Stated: "whoever holds a copy can act as the edge". No recovery short of the re-trust above | `docs/edge.md:1993-1994` |
| Token lifetimes | Device token: never expires. Browser session: 30 days after last use. Grant and regional pass: 60 seconds. Sign-in code: 10 minutes. Invitation: 7 days. Claim code: 30 minutes | `docs/edge.md:624-626`, `internal/edge/proto/limits.go:75`, `internal/edge/proto/grant.go:31`, `internal/edge/service/api.go:16` |
| Token storage | Edge: hashes only. Client: `edge-tokens.json` and the device key, mode 0600 | `internal/edge/proto/id.go:104`, `docs/edge.md:412-413` |
| Revocation latency | On the server: at once, or within 3 seconds. At the edge: relayed connections close at once, direct ones stay. Through a regional relay with the edge unreachable: about 90 seconds. Operator block: open connections stay until they end or the edge restarts | `docs/edge.md:607-621` |
| Recovery from a taken-over account | Documented, manual, per server | `docs/edge.md:650-678` |
| Signed releases, attestations | Exists | Section 1 |
| SBOM | Absent: the edge image build sets `sbom: false` (with `provenance: false`, so containerd cannot add unknown/unknown manifests); no other SBOM step exists in the repository | `.github/workflows/release-build.yml:363-366` |
| Vulnerability scanning | `govulncheck`, advisory. The doc says it runs "on every pull request that changes code"; the workflow step has `if: ${{ github.event_name != 'pull_request' }}`, so it runs on other events (such as the merge queue) only | `docs/security.md:1458-1463`, `.github/workflows/ci.yml:244-249` |
| Dependency update tooling | No `.github/dependabot.yml`; other tooling not established | file absent |
| Vulnerability disclosure | Partial: "Do not report a security problem in a public issue", with no private channel, scope or safe harbour named. No `SECURITY.md` | `docs/security.md:15-19`, `CONTRIBUTING.md:506-509` |
| Penetration test | Not established; no document mentions one | - |
| SOC 2, ISO 27001 | Absent | - |
| Change management | Strong in the repository: reviewed pull requests, merge queue, signed promotion, 24-hour soak, admin-only `stable` | `docs/edge.md:2250-2268`, `docs/security.md:1408-1421` |
| Access to production | Not established: no document says who can reach the hosted edge's host, key or database, or how | - |
| Logging | Journal with operator-set retention; no security event log | Section 2b |
| Backup | Documented and automated around upgrades; refuses to migrate without a verified copy | `docs/edge.md:2001-2018`, `docs/edge.md:2051-2054` |
| Tested restore | `restore` exists and upgrade rollback is tested in CI; a periodic restore drill of the hosted edge: not established | `docs/edge.md:2023-2033`, `Makefile:305-306` |
| Incident response, breach notice | Absent | - |
| DPA, sub-processor list | Absent. `docs/legal/` holds only the connectors' privacy and terms pages | `docs/legal/` |
| GDPR items present | Field-by-field inventory with purpose and retention; self-service deletion; deletion reaches servers; backups named; a contact for copy and deletion requests; public change history | `docs/privacy.md:310-331`, `docs/privacy.md:340-349`, `docs/privacy.md:15-17`, `docs/privacy.md:705-708` |
| GDPR items missing | Hosting location; sub-processors (GitHub as identity provider, the host, the certificate authority are implied, not listed); the hosted edge's own log retention period ("the retention period its operator sets"); controller or processor role | `docs/privacy.md:323` |

**What others publish.** Tailscale: SOC 2 Type II; SSO and MFA for
production; backups hourly and restore tested yearly; access reviewed
quarterly; peer review for code; vendor review (S 1.26, 1.29, 1.30). ngrok:
SOC 2 Type II under NDA, yearly pen test, sub-processor list with 10 days'
notice, a trust centre holding a CAIQ Lite and a BC/DR policy, and "If your
team has a security questionnaire, we'll complete it" (S 2.10, 2.17-2.19,
2.28). Teleport: SOC 2 Type II, ISO 27001, yearly published audits
(S 4.24, 4.25); HSM for CA keys only when self-hosted, AWS-managed keys with
no customer key on Cloud (S 4.13-4.15). Coder: yearly SOC 2 Type II
(S 5.14). Questionnaire items: CAIQ CEK-12.1 key rotation, CEK-13.1
revocation on compromise, LOG-12.1 key events (S 6.24, 6.25, 6.19);
TVM-07.1 independent pen test (S 6.34); BCR-08.3 restore, BCR-06.1 yearly
exercise (S 6.27, 6.28); SEF-03.1, SEF-08.1 incident plan and breach notice
(S 6.40, 6.42); STA-08.1, STA-09.1 supply chain inventory and bill of
material (S 6.44); DSP-13.1 sub-processing (S 6.39). MVSP 1.1 disclosure
policy, 1.4 yearly pen test, 1.7 notice within 72 hours, 4.2 MFA to
production, 4.3 sub-processor list, 4.4 backup elsewhere and tested DR
(S 6.83, 6.86, 6.88, 6.94-6.96). GDPR Art. 28 and 33 (S 8.1-8.6). SOC 2:
the five categories are security, availability, processing integrity,
confidentiality and privacy (S 7.1); the criteria text was not read (S 7.2),
so no criterion number is cited here.

### (g) Admin controls a team lead expects

| Control | Today | Evidence |
| --- | --- | --- |
| Members and devices of one server | Exists: lists, approve, revoke, review | `docs/edge.md:525-529`, `docs/edge.md:572-578`, `docs/edge.md:656-660` |
| A person's own devices and servers at the edge | Exists: Devices, Servers and Account pages | `docs/edge.md:46-47` |
| Organisation view across servers | Absent. Ownership is one account per server; `team` is reserved in the wire type and refused; the schema allows only `account`. "Teams above the server" is listed as "Can wait" | `internal/edge/proto/identity.go:134-136`, `internal/edge/store/edgestore.go:209`, `...edge-access-policies.md:299,308-310` |
| Device posture | Absent. The nearest control is a person approving each device after seeing its label, account, key and role | `docs/edge.md:549` |
| Session lifetime policy | Absent: fixed constants; device tokens never expire | `internal/edge/proto/limits.go:75`, `docs/edge.md:624-625` |
| Forced re-authentication | Partial: only account deletion demands a sign-in from the last 5 minutes; invitations match only within 24 hours of the last GitHub sign-in. Grants already carry the time of the account's last browser sign-in at the edge (`identity_at`, set by the edge), so a server could enforce a maximum age | `docs/edge.md:714-718`, `docs/edge.md:915-916`, `internal/edge/proto/identity.go:48-57`, `internal/edge/proto/grant.go:49`, `...edge-remote-access.md:184-186` |
| IP restrictions | Absent | Section 2e |
| Roles | Exists on the server: four roles, workspace-scoped | `docs/teams.md:208-220` |

**What others do.** Tailscale: device posture by plan, custom roles on paid
plans (S 1.11, 1.12). Teleport: device trust, dual authorization in
Enterprise (S 4.18, 4.19). Codespaces: organisation policies on Team and
Enterprise (S 5.1, 5.2). CAIQ IAM-03.1 identity inventory reviewed, IAM-08.1
access review at least yearly, IAM-10.1 time-limited privileged access
(S 6.3, 6.6, 6.7).

## 3. Asks that could tempt a design that breaks the two strengths

| Ask | The tempting design | Why it breaks a strength | How others solve it at the endpoint |
| --- | --- | --- | --- |
| Session recording, command logging | Record at the relay | The relay would have to terminate SSH. Teleport: proxy mode "terminates (decrypts) SSH", is "less secure", and is disabled on its own cloud (S 4.6, 4.8, 4.9). Cloudflare logs commands through its own SSH proxy and a CA the server must trust (S 3.7-3.9; that it terminates SSH is an inference, S 3.13) | Teleport records at the node by default "because Teleport's Proxy Server cannot see the SSH traffic" (S 4.7). Tailscale streamed recordings from the destination node to a recorder the customer runs, "not visible to Tailscale" (S 1.38, 1.39). Here: record on the server, which already ends the SSH connection. `docs/security.md:41` says SSH sessions are not recorded today |
| Central policy: who may connect, posture, IP rules decided by the vendor | The edge decides and the server obeys | Moves authorization to the edge. Today "admission never implies authorization" (`...edge-access-policies.md:26-27`) and no remote party can loosen a server's policy (`...edge-access-policies.md:28-30,131`) | Proposal, inference; no source here shows how others split it: let the edge carry facts (identity, time of sign-in, later group claims) in the signed grant and let the server apply policy. A rule the edge enforces may only refuse, as its directory check and operator commands do today |
| SCIM that admits people | Provisioning at the edge creates members | The edge would grant. "A compromised edge cannot add a member" (`...edge-remote-access.md:36-38`) | Deprovision only: a removal fits the rule that edge commands remove and never grant. Provisioning stays an invitation the server accepts |
| SSO, audit and organisation features only in the hosted service | A closed control plane beside the open relay | Ends "anyone can run their own edge" as an answer to residency and dedicated asks | Keep each feature in `aether-edge`. Teleport and Coder gate by licence in one binary (S 4.1, 5.9); MVSP wants SSO for all customers (S 6.82) |
| DDoS shield, WAF or fixed IPs in front | A CDN or proxy before the edge | It "would see sign-in cookies, device tokens and OAuth codes in plain text" and hide the client address the limits use (`docs/edge.md:958-960`) | A layer-4 pass-through keeps TLS at the edge (inference; not tested) |
| More features through the connector path | Reuse `/mcp`, where TLS already ends at the edge | Widens the one place the edge reads traffic (`docs/edge.md:858-863`) | Keep it the stated exception |

## 4. Gaps: who asks, when, and the smallest answer

Stages are an inference from where comparable products put each feature and
from which questionnaire carries it: **T** first team sale, **H** first
100-person customer, **R** first regulated customer. Every stage letter in
this section and in section 6 is an inference, not a customer's statement. Build cost is a rough
count of pull requests of this repository's usual size, an estimate, not a
measurement. "Self-hosted too" says whether someone running their own edge
needs the same thing.

1. **Private disclosure channel.** MVSP 1.1 (S 6.83); that most reviews ask
   it is an inference. Stage T. Smallest answer: a `SECURITY.md` with a private channel, scope and
   response time. 1 PR, documentation. Self-hosted: served by the same file.
2. **One trust page.** Stage T. Smallest answer: one page that gathers the
   attacker tables, the relay statement, key handling, lifetimes and
   revocation times, and states the two exceptions (`account`, connectors).
   1 PR, documentation; the content exists. Self-hosted: yes, it reads the
   same.
3. **Hosted-edge facts.** Where it runs, sub-processors, log retention
   period, who can reach production, backup place and restore drill,
   incident and breach notice. CAIQ DSP-19.1, STA-08.1, SEF-08.1; GDPR
   Art. 28, 33. Stage T for location and sub-processors, H for the rest.
   1-2 PRs of documentation, plus decisions only the operator can make.
   Self-hosted: no; each operator states their own.
4. **Status page and an uptime target.** Stage T for the page, H for a
   number in a contract. No product PR: outside probes of `/healthz` on each
   host name, as `docs/edge.md:1947-1949` already advises, and a page. A
   figure should wait for measured history. Self-hosted: no.
5. **Edge security events.** Sign-in success and failure, device token
   issued and revoked, connection admitted or refused, operator command;
   each with account id, device id, server id, client address, time. MVSP
   2.7; CAIQ LOG-09.1. Stage H; a GitHub-using team may ask at T. Smallest
   answer: structured journal lines (1-2 PRs, edge). Next: an event table
   with a retention setting and an export command (2-3 more). These are
   personal data and extend `docs/privacy.md:310-327`. Self-hosted: yes.
6. **Server connection record and export.** Record each accepted relayed
   connection and device approval in the audit history, and export it as
   JSON lines. Stage H. 2-3 PRs, server. This is the better home for "who
   reached this server": the server knows the member and role, and it works
   with any edge. Self-hosted: yes, unchanged.
7. **OIDC sign-in at the edge.** Stage H. A company without GitHub cannot
   use the edge path; it can still use Cloudfield through the tailnet path
   with its own IdP (`docs/teams.md:178-187`), so whether OIDC at the edge
   decides a sale is an inference. Smallest answer: one generic OIDC provider configured per
   edge, issuer plus subject as the key. Estimated 4-6 PRs: edge sign-in
   handler and configuration; an edge protocol version so servers accept a
   second provider name in grants (`grant.go:90`); the server's identity
   mapping, invitations, owner and connector checks (`internal/sshd/edge.go`,
   `owner.go`, `connector.go`, `identity.go`) and the edge's store and
   operator commands that name GitHub; client wording that says "github
   account"; documentation. An edge serving
   many customers needs a per-organisation issuer, which needs the
   organisation object of item 10. SAML: not costed; an inference is that
   OIDC covers the three IdPs named in the task, not verified at their
   sources. Edge and server. Self-hosted: yes, and it is simpler there (one
   issuer per edge).
8. **GitHub Enterprise Server.** Stage H for that buyer. Smallest answer:
   expose the three endpoint overrides that exist for tests as
   configuration, for self-hosted edges. 1-2 PRs, edge. Not tested against a
   real instance.
9. **Deprovisioning.** CAIQ IAM-07.1. Stage H. Smallest answer today is
   documentation: `cloudfield member remove` is the off-boarding step
   (`docs/teams.md:196-203`). Next: a removal call an IdP can drive, which
   blocks the account at the edge and reuses the path that already tells
   each server to drop an identity (`docs/edge.md:721-724`, table
   `account_reach` at `edgestore.go:256`). 2-3 PRs after item 7. Edge, with
   the server acting on it. Self-hosted: yes.
10. **Organisation above servers.** A team lead's view of members and
    devices across servers. Stage H. The reserved `team` principal and the
    internal account id were kept for this. Read-only view first: 3-5 PRs,
    edge, estimated loosely. It must stay a view: the server keeps deciding.
    Self-hosted: optional.
11. **Sign-in age and token lifetime.** Stage H. Smallest answer: a server
    setting that refuses a grant whose GitHub sign-in is older than N days,
    using the time grants already carry; and an optional device-token
    lifetime at the edge. 1-2 PRs each. Server first, since it holds
    without trusting the edge's clock beyond the grant. The time is the
    edge's word, so this limits stale sign-ins, not a compromised edge.
    Self-hosted: yes.
12. **`edge_key` rotation and custody.** CAIQ CEK-12.1, CEK-13.1. Stage H
    as a questionnaire line, R as a requirement. Smallest answer now:
    document custody and the compromise procedure. Next: let a server accept
    a successor key announced under the pinned key, as retirement notices
    are already signed (`docs/edge.md:1303-1306`), which also gives
    recovery a path that is not "every operator runs `edge trust`". 2-3
    PRs, edge and server. A KMS or HSM signer: not costed; the key is used
    as an in-memory Ed25519 key today. Self-hosted: yes.
13. **Region choice.** Stage R, sometimes H in the EU. Smallest answer:
    say plainly that regional relays shorten the path and do not pin data,
    and that a self-hosted edge is the residency answer (documentation, 1
    PR). Next: a server setting naming the relays it will use, which fits
    the server already choosing (1-2 PRs, server). Account data in one
    region per customer needs an edge per region or per customer.
14. **Dedicated edge run by the company.** Stage R. The binary, updater and
    backup tooling are the same, so this is an operations and pricing
    decision with no product PR identified. Each dedicated edge is its own
    key, database and OAuth app.
15. **IP restrictions.** Stage H to R. At the edge it is a refusal the edge
    may make (1-2 PRs), but a compromised edge would skip it, and the server
    cannot check it without trusting the edge's word for the address. Say so
    in the trust page. A server-side rule on the direct port is the stronger
    form.
16. **Session recording.** Stage R. On the server only (section 3). Not
    costed: how much of a session the server already keeps was not examined
    here.
17. **SBOM.** STA-09.1. Stage H. 1 PR, build. Self-hosted: benefits.
18. **SOC 2 Type II, pen test.** Stage H (inference: every comparable
    product read here, Tailscale, ngrok, Teleport, Coder and Ona, states
    SOC 2; ngrok, Teleport and Coder cite pen tests or audits). Organisational, not pull
    requests. Items 3, 5 and 12 are evidence an auditor would ask for.
    Coder's note applies to self-hosted customers: the report "covers ...
    not your self-hosted deployment" (S 5.14).
19. **The `account` policy on a shared edge.** Not a missing feature: a
    reviewer who reads `docs/edge.md:587` will ask why it is offered.
    Smallest answer: the trust page recommends `approved-devices` for teams
    and says what `account` trades. Documentation.

Found on the way, same on `main`, outside this research: `docs/security.md:1460`
says `govulncheck` runs "on every pull request that changes code";
`.github/workflows/ci.yml:247` skips it on every pull request.

## 5. Not established

- Where the hosted edge and its backups run, who can reach them, its log
  retention period, whether a restore has been drilled, whether a pen test
  has been done. The repository does not say; nobody was asked.
- Whether GitHub Enterprise Managed Users can sign in through the
  github.com OAuth app. Whether the endpoint overrides work against GitHub
  Enterprise Server.
- Whether a self-hosted edge runs with no public address.
- (Resolved in verification: device approvals are not in the audit
  history; the device row keeps `approved_by` without a time.)
- SOC 2 criterion numbers (the AICPA text is behind a login, S 7.2); SIG
  Lite and VSA question text (licensed or behind registration, S 6.53,
  6.58); Cloudflare Zero Trust plan prices and the free plan's IdP support;
  which Tailscale plans include "SSO with any IdP" (S 1.15).
- That the three named IdPs are all served by plain OIDC: not read at their
  sources.
- Real demand. Every stage here is inferred from vendors' packaging and
  public questionnaires, not from a Cloudfield customer.

## 6. Summary table

E = edge, S = server, D = documentation, O = operations or organisation.
Cost is an estimate in pull requests.

| Ask | Today (evidence) | Stage first asked (inference) | Smallest answer | Cost | Lives |
| --- | --- | --- | --- | --- | --- |
| Vendor cannot read traffic | Exists for SSH (`docs/edge.md:28-29`); connectors excepted (`docs/edge.md:858-863`) | T | Keep; say the exception up front | 0 | - |
| Compromised relay cannot admit itself | Exists under `approved-devices`, the default (`docs/edge.md:587`); not under `account` | T | Recommend `approved-devices` for teams | 1 | D |
| Threat model on one page | Partial: three places (`docs/edge.md:580-603`, `:1546-1578`; `...edge-access-policies.md:148-197`) | T | One trust page | 1 | D |
| Vulnerability disclosure | Partial: no channel (`CONTRIBUTING.md:506-509`) | T | `SECURITY.md` | 1 | D |
| Where data is, sub-processors, DPA | Absent (`docs/privacy.md:290-349` has neither; `docs/legal/`) | T | State them; a DPA template | 1-2 + legal | D, O |
| Status page | Absent; probes exist (`docs/edge.md:1945-1949`) | T | Outside probes and a page | 0 | O |
| Uptime figure or SLA | Absent | H | Measure first, then a target | 0 | O |
| SSO with a company IdP (OIDC, SAML) | Absent on the edge; GitHub only, hard-wired (`internal/edge/proto/identity.go:14-17,39-44`; `internal/edge/service/oauth.go:45,205`); tailnet path exists (`docs/teams.md:178-187`) | H | One generic OIDC provider | 4-6 | E, S |
| GitHub Enterprise Server | Absent as configuration (`internal/edge/service/service.go:73-82`) | H | Expose endpoint settings | 1-2 | E |
| SCIM, deprovisioning | Absent; manual `member remove` (`docs/teams.md:196-203`) | H | Document; then removal-only call | 1, then 2-3 | D, then E |
| Enforce an org's SSO | Absent | H | Follows OIDC per organisation | with OIDC | E |
| Audit: sign-ins and connections at the edge | Absent in the edge (`internal/edge/store/edgestore.go:157-297`; `internal/edge/relay/connect.go:168`); nginx access log has address, server id, time, status (`docs/privacy.md:300-303`) | H | Structured event lines, then table and export | 1-2, then 2-3 | E |
| Audit: admin actions on the server | Exists, capped by count, no export (`docs/connectors.md:1104-1151`) | H | Add connections and approvals; JSON export | 2-3 | S |
| SIEM export, retention setting | Absent | H | Export command; retention in days | in the two rows above | E, S |
| Region pinning, residency | Partial: relays by latency only (`docs/edge.md:1752-1760`); self-hosting answers it (`docs/edge.md:918-928`) | R (H in the EU) | Say what relays are; server-side relay list | 1, then 1-2 | D, S |
| Dedicated edge run for a customer | Absent as an offer; the binary allows it | R | Operate one per customer | 0 | O |
| Private reachability, fixed addresses | Partial: both sides dial out via proxy (`docs/edge.md:69-70`); addresses unpublished | R | Publish host names and addresses | 0-1 | D, O |
| IP allow lists | Absent (`docs/privacy.md:333-334`) | H-R | Edge refusal, stated as not a server guarantee | 1-2 | E |
| Key custody and rotation of `edge_key` | File only; never rotates (`internal/edge/service/key.go:28-67`; `docs/edge.md:1993-1999`) | H as a question, R as a need | Document custody; successor-key notice | 1, then 2-3 | D, then E, S |
| Token and session lifetime policy, forced re-auth | Absent; device token never expires (`docs/edge.md:624-625`); grants carry last sign-in time (`internal/edge/proto/identity.go:57`, `grant.go:49`) | H | Server setting for maximum sign-in age | 1-2 | S |
| Revocation latency | Exists and documented (`docs/edge.md:607-621`) | T | Keep; put in trust page | 0 | - |
| Organisation view of members and devices | Absent; `team` reserved (`internal/edge/proto/identity.go:134-136`) | H | Read-only view | 3-5 | E |
| Device posture | Absent; a person approves each device (`docs/edge.md:549`) | R | Not before a customer asks | - | S |
| Session recording | Absent (`docs/security.md:41`) | R | On the server, never the relay | not costed | S |
| Signed releases, provenance | Exists (`docs/security.md:1276-1284`; `.github/workflows/release-build.yml:499-512`; `docs/edge.md:1129-1141`) | H | Keep | 0 | - |
| SBOM | Absent (`.github/workflows/release-build.yml:366`) | H | Publish one per release | 1 | build |
| Backup and tested restore | Tooling exists (`docs/edge.md:2001-2033`); drill of the hosted edge not established | H | Run and record a drill | 0 | O |
| Incident response, breach notice | Absent | H | A short written procedure | 1 | D, O |
| SOC 2 Type II, pen test | Absent / not established | H | Start when a sale needs it | 0 | O |
| Run your own edge | Exists (`docs/edge.md:918-928`) | R | Keep every feature in the binary | 0 | - |

## 7. Cheap now, closes the most

1. `SECURITY.md` with a private reporting channel. One documentation PR;
   answers MVSP 1.1 and the first line of every review.
2. One trust page built from text that already exists: what the edge can
   and cannot do, the regional relay statement, key handling, lifetimes,
   revocation times, the two exceptions, and "regional relays are not
   residency; your own edge is". One documentation PR; it turns the
   strongest part of the product into something a reviewer can be sent.
3. State the hosted edge's facts in `docs/privacy.md`: location,
   sub-processors, log retention in days. Needs the operator's answers, not
   code.
4. Structured security event lines at the edge and accepted-connection
   records on the server. Two to four PRs; closes the largest functional
   gap (who connected to what, when) on both hosted and self-hosted edges
   without touching the trust design.
5. A status page fed by outside `/healthz` probes. No product change.
6. A server setting for the maximum age of a GitHub sign-in. One or two
   PRs; it answers "tokens never expire" and off-boarding lag before any
   SSO work, and keeps the decision on the server.

The larger item, OIDC at the edge, gates the edge path (not Cloudfield as
a whole, which has the tailnet path) for a customer that does not use
GitHub. It adds a provider name to a signed wire format that servers
validate, and the reviewer account showed that costs a protocol version;
whether to design it before a customer asks is a judgement this evidence
does not settle.

## Verification

Verified 2026-12-03 by a second reader who did not write the file, at
commit `6f177c29b`. Edits above are in place; this section lists them.

**Citations checked.** About 140 `file:line` citations opened: every Go
citation (`identity.go`, `oauth.go`, `access.go`, `service.go`,
`limits.go`, `grant.go`, `api.go`, `id.go`, `key.go`, `edgestore.go`,
`connect.go`, `control.go`, `forwarded.go`, `reviewer.go`,
`internal/sshd/edge.go`, `malicious_test.go`), every `docs/edge.md`,
`docs/privacy.md`, `docs/security.md`, `docs/teams.md`,
`docs/connectors.md` and plan citation, `ci.yml`, `release-build.yml`,
`Makefile`, `CONTRIBUTING.md`, and the absence of `SECURITY.md` and
`.github/dependabot.yml`. Most were exact or within one line. Confirmed with
special care: GitHub is the only provider (`identity.go:14-17,39-44`;
`oauth.go:45,205`; servers refuse other providers through grant
validation, `grant.go:90`); `edge.db` has no event table (all 15
`CREATE TABLE` statements read, `edgestore.go:157-297`); `oauth.go`,
`api.go` and `access.go` contain no log call; the only admitted-connection
log is debug-level (`connect.go:168`); the server logs accepted relayed
connections only at debug (`docs/privacy.md:337-338`); the attacker
tables (`docs/edge.md:580-603`, `:1545-1559`, `:857-863`); `edge_key`
never changes (`docs/edge.md:1993-1998`); device tokens never expire
(`docs/edge.md:624-625`); `SessionIdle = 30 * 24 * time.Hour`
(`limits.go:75`); grants carry `Account` with `identity_at`
(`grant.go:49`, `identity.go:57`, `internal/edge/relay/connect.go:298-308`);
`ci.yml:247` skips `govulncheck` on pull requests while
`docs/security.md:1460` says it runs on them; `sbom: false` at
`release-build.yml:366` (also `:210`, `:837`), and no SBOM step anywhere.

**External claims re-fetched** (curl, tags stripped, phrase found):
Tailscale pricing (SCIM on Standard card and "all paid plans" FAQ;
configuration audit logs on all plans; flow logs Premium and up), KB
1290 SCIM plans, 1203 audit 90 days, 1219 flow logs plans, 1255 streaming
plans, 1226 Tailnet Lock quote, 1246 recording quotes and deprecation,
`/sla` 99.9% and 48 hours; Teleport feature matrix (SSO row, Community
"GitHub"; Recording Proxy Mode ✖ ✔ ✔), Cloud FAQ ("Recording proxy mode
is disabled for Teleport Cloud customers", 99.9%, AWS-managed keys),
session-recording architecture (4.7, 4.8, 4.9 quotes); MVSP 1.1, 1.7,
2.1, 2.7; ngrok pricing ($10 SSO, $15 governance suite, $900 connect IPs,
end-to-end TLS "Contact us"); Coder pricing (OIDC free, group sync, audit
logging, SOC 2 note); Google VSAQ SSO choices; CSA CAIQ v4.1 bundle
re-downloaded and every CAIQ id cited in this file found with its
question text (IAM-03.1, 07.1, 08.1, 10.1; LOG-02.1, 09.1, 12.1;
CEK-12.1, 13.1; DSP-13.1, 19.1; STA-08.1, 09.1; TVM-07.1; SEF-03.1,
08.1; CCC-02.1; BCR-06.1, 08.3; I&S-02.1, 06.1). All matched. No worked
price sums in this file to redo.

**Claims changed** (old -> new):

- Verdict: "stronger than what most reviewers expect" -> answers the
  sources' hardest relay questions; exceeding expectations is inference.
- Verdict: "comparable products solve both at the endpoint" -> sourced
  for recording only; central-policy answer is a proposal (inference).
- Section 3 central-policy row -> marked as an unsourced proposal.
- 2a: server GitHub check cited only as directory filters -> the real
  check is grant validation (`grant.go:90`); 12 non-test files name it.
- 2b: "journal logs ... refusals" -> enrollment and proxy refusals only;
  refused member connections are counted, not logged (`connect.go:108-111`).
- 2b: added the nginx access log (address, server id via
  `/v1/connect/{server_id}`, time, status) the hosted edge keeps
  (`docs/privacy.md:300-303`); "cannot be answered from either side" kept
  for device and account, qualified for address and server id.
- 2b: device approvals "not established" -> not audited
  (`member.device.approve` absent from `internal/sshd/audit.go:48-66`);
  row keeps `approved_by`, no time (`internal/store/device.go:360`).
- 2b: server keeps `last_seen_at` per device and logs refused relayed
  connections (`internal/edge/agent/relay.go:60`).
- 2f/4: `govulncheck` doc quote -> "on every pull request that changes code".
- 2g/6: "grants carry the sign-in time" cite `identity.go:62` (a method)
  -> `identity.go:48-57`, `grant.go:49`; noted the time is edge-asserted.
- Item 1: "Asked by every reviewer" -> MVSP 1.1; "most ask" is inference.
- Item 7: "decides the sale for a company without GitHub" -> gates the
  edge path only; the tailnet path with any IdP exists; decisive is
  inference. Added the server and edge files OIDC would touch.
- Item 18: "every comparable hosted product has SOC 2" -> every product
  read here; Coder also cites pen tests; marked inference.
- Section 7: "worth designing before it is needed" -> judgement not
  settled by this evidence.
- Section 4 intro: every stage letter (T, H, R) stated as inference.
- Line fixes: `docs/edge.md:582`->`580`, `:858`->`857`, `:854-856`->`853-855`,
  `:715`->`714`; `docs/connectors.md:1133-1151`->`1133-1153`;
  `release-build.yml:366`->`363-366`.

**Still unverified.** Everything section 5 lists. Tailscale pricing
check marks (icons). Whether the hosted edge actually runs the packaged
nginx config's log format (privacy.md says an nginx logs each request;
the format is the packaged example's). PR counts in sections 4 and 6
are estimates, not checked. `07-sources-raw.md` rows not cited by this
file's verdicts were not re-fetched (Cloudflare, Ona, GitHub, GDPR,
SIG, VSA, AICPA); the raw file was not changed.
