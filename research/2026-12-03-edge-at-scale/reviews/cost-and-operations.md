# Review: cost and operations numbers

Reviewer role: a sceptic of cost and operations numbers. Read 2026-12-03
against `docs/plans/2026-12-03-edge-at-scale.md` (the plan) at the working
tree on commit `6f177c29b`. Nothing outside this sandbox was touched; two
vendor pages and the GitHub API (pull request sizes) were read.

## What I ran

- `python3 model/model.py --check`: `Check: ok (40 hand-computed values)`.
- `python3 model/model.py`, `--hurts`, `--scenario low`, `--scenario high`,
  saved to `/tmp/cr-*.txt` (scratch, not kept).
- One-input-at-a-time sensitivity: `/tmp/cr-review/sens.py` runs
  `model.py --hurts --set <input>=<its low or high>` for 15 inputs and
  prints the expected-case thresholds that move. Results quoted below.
- `model.py --set share_ssh_bytes_on_regional_relays=0.5 --set
  regional_relay_hosts=2` and `--set
  file_transfer_bytes_per_member_month=5368709120`.
- `gh pr view <n> --repo 3xDevOps/cloudfield --json additions,deletions,title`
  for #1397 to #1408, #1418, #837, #860; `gh pr list --search "edge in:title"`.
- Fetched today: https://www.hetzner.com/cloud/cost-optimized and
  https://aws.amazon.com/lightsail/pricing/.

## Findings

### 1. Step 2's "when" has no margin; the plan's own model says earlier

Plan, step 2: "Before 1,000 servers online (measured: fails at 2,000)".
Section 1: "with 1,000 servers reconnecting the edge recovered (100 to
106 s on a disk with a 10 ms `fsync`)".

Why it is wrong: 1,000 online is the largest count measured to recover,
not a safe point, and the run that recovered was already failing inside:

- On the 10 ms disk at 1,000 servers the edge logged "775 to 809
  'directory not stored; closing the control channel', 894 to 919 owner
  reports not recorded, 1,711 to 2,164 enrollments refused with
  `SQLITE_BUSY`" (`evidence/02-measurements.md:660-664`).
- The fake server sent a one-entry directory; the expected case has 5
  members, and "a bigger directory makes each `ReplaceDirectory` longer and
  the storm worse" (`02-measurements.md:758-760`).
- The storm had no clients. After the servers return, clients reopen their
  connections at 2 committed writes each: "7,680 writes and 81 s at 1,000
  servers on a 10 ms disk" (`evidence/03-growth-model.md:58`), on the same
  write lock, which the measured recovery did not include.
- The model's own computed row puts the deadline overrun at 595 servers
  claimed (476 online) at 10 ms (`model.py --hurts`, row "Restart,
  computed": 794 / 595 / 501). The plan's section 4 table leaves this row
  out and keeps only the measured one.
- More CPUs or a faster disk could move it the other way; that is not
  established (`02-measurements.md:684-685`).

What the plan should say: "Measured on 2 CPUs and loopback, 1,000 servers
online is the edge of recovery, not inside it; a fleet of 5-member teams
with clients reconnecting has not been measured. Do step 2 now, or before
about 500 servers online if step 1 shows the production disk near 10 ms."
Put the computed 595 row in section 4 beside the measured range.

Severity: **changes the verdict or a ranked step** (the "when" of step 2,
and the verdict sentence "before about 1,000 servers are online").

### 2. Step 3 is partly a configuration line today, not a pull request

Plan, step 3: "judge 'servers back' over a window that scales with the
count, and alert when an update fails | With step 2 | 1".

Why: the wait and the tolerance are already settings the operator can
change without code: `server_wait="${CLOUDFIELD_EDGE_UPDATE_SERVER_WAIT:-
${AETHER_EDGE_UPDATE_SERVER_WAIT:-120}}"` and the tolerance on the line
before (`scripts/edge-update.sh:89-90`), read from
`/etc/aether-edge-update.env` (`:76-78`), listed in
`packaging/edge/aether-edge-update.env.example:19-20`. Failure alerting is
an `OnFailure=` drop-in that "runs on every failure, a hold (exit 3) and a
rollback included" (`packaging/systemd/aether-edge-update.service:6-7`;
`docs/edge.md:2133`). The unit allows an hour (`TimeoutStartSec=1h`,
same file `:18`), so a 600 s wait fits. On tmpfs at 2,000 online, 1,952
and 1,839 servers were back at 3 minutes (`02-measurements.md:657`): a
longer wait would likely have passed those runs (inference); it would not
have passed the ext4 run (709 back).

What the plan should say: add to step 1 (now, 0 pull requests): "set
`AETHER_EDGE_UPDATE_SERVER_WAIT` to several minutes and add an
`OnFailure=` notifier on the hosted edge." Keep the 1 pull request only for
a default that scales with the count.

Severity: **changes the verdict or a ranked step** (moves part of a step
into "cheap now" at zero cost).

### 3. Step 2's reconnect spreading is capped by agents already deployed

Plan, step 2: "spread reconnects over a window that grows with the number
of servers".

Why it needs saying: on a clean stop the edge already sends the window
(`drainRetryAfter = 3 s`, `drainJitter = 5 s`,
`internal/edge/relay/relay.go:149-153`), and agents in the field honour it
but clamp each part to their maximum backoff
(`internal/edge/agent/session.go:30-43`; `agent.go:213`,
`drain.wait(a.maxBackoff)`), which is 60 s
(`internal/edge/proto/limits.go:57`). So without a server release the
spread is at most 60 s of jitter. At the computed 47.6 reconnects a second
of a 10 ms disk (`model.py`, "Enrollments per second the edge can do"),
60 s carries about 2,860 servers online (arithmetic). A crash or a lost
host sends no drain, so spreading does nothing there; and a drain restart
with the real agent's messages was never run
(`02-measurements.md:761-762`). A delay of 60 s plus 60 s of jitter also
passes the updater's default 120 s by itself, which is why step 3 must land
first, not "with" it.

What the plan should say: "Spreading works for clean restarts up to the
60 s the deployed agents accept, about 2,900 servers online on a 10 ms
disk; past that, and for crashes, recovery rests on fewer writes and a
bounded store. Raise the updater's wait before widening the drain window."

Severity: **changes a number or a sentence**.

### 4. "Steady load is far behind" rests on one traffic guess; one input moves it to about 1,500

Plan, section 1: "Steady load is far behind those. In the expected case
one 4-core, 8 GB host holds until roughly 6,000 to 12,000 servers (model
on measured costs)". Step 15: "Not expected below about 10,000 servers".

Why: the low end of that range is the 1 Gbit/s port (6,053), and the port
speed is an assumption taken from an OVHcloud page
(`assumptions.json`, `threshold_port_bits_per_s`); the Hetzner page I
fetched today states no port speed. The "one CPU core" row (6,719) is not
a host limit on a 4-core host (all 4 cores: 26,874). Moving one input to
the end of its own stated range, all else expected (`sens.py`):

| One input at its stated end | Port 1 Gbit/s | 1 core | Memory 8 GB | Writer, 10 ms |
| --- | --- | --- | --- | --- |
| base (expected) | 6,053 | 6,719 | 11,767 | 11,204 |
| `members_per_server` = 20 | 1,513 | 1,718 | 3,138 | 2,810 |
| `file_transfer_bytes_per_member_month` = 5 GiB | 1,464 | 4,660 | - | - |
| `dashboard_bytes_per_hour` = 60 MiB | 2,079 | 1,936 | - | - |
| `peak_to_mean_ratio` = 15 | 2,421 | 2,845 | - | 8,514 |
| `ssh_setups_per_active_member_hour` = 60 | - | 5,115 | - | 2,277 |
| `share_members_active_peak` = 0.6 | - | 6,322 | 7,223 | 6,281 |

So a single traffic or population input, inside the range the model
itself states, puts steady load at the same 1,500 to 2,500 servers as the
restart limit. Section 4 is honest that "No traffic input is a measurement
of a real member"; section 1 and steps 14 and 15 then state thresholds as
if it were. Step 14's "before about 11,000 servers" moves to 2,277 with one
input. Past the port, the fix is regional relays carrying bytes (with half
the SSH bytes on 2 relays the port row moves to 12,088), not several edge
processes; the expected case sets the relay share to 0.

What the plan should say: "On the expected guesses, steady load reaches a
1 Gbit/s port (an assumed speed) at about 6,000 servers; with any one
traffic or team-size guess at its heavy end, at 1,500 to 3,000. Step 1's
bytes-per-server reading decides which." Make step 14's and 15's "when"
conditional on that reading.

Severity: **changes the verdict or a ranked step** (the verdict's "far
behind", steps 14 and 15's "when").

### 5. "80 EUR at 10,000 servers" prices a host the model says is too small, and one that cannot be bought today

Plan, section 1: "the bill for 10,000 servers runs from about 80 EUR to
about 7,300 USD a month"; step 5's money cell; decision 4: "a 90-fold
difference at 10,000 servers and the only large cost".

Why:

- At 10,000 servers expected the peak is 1,652 Mbit/s against the 1 Gbit/s
  port the model assumes (`model.py`, "Peak rate"; port row 6,053). The
  model README says "Where the CPU or memory row says one host is not
  enough, the cost row is too low by the extra hosts"
  (`model/README.md`, What the model does, Cost). The 79.75 EUR is one
  host past its own port.
- Hetzner's CX33 page, fetched today, still says "This product is
  currently unavailable. Please check back later." for the plan the 8.99
  EUR rests on (also flagged in `model/sources-prices.md:42-43`). The
  nearest listed EU 4 vCPU / 8 GB row is CPX32 at 35.99 EUR (NBG1)
  (`sources-prices.md:38`), so about 107 EUR at 10,000 servers
  (arithmetic: 35.99 + 70.76 transfer). The direction of the comparison
  stands; "90-fold" becomes about 68-fold.
- The ratio divides USD by EUR with no conversion; the plan should not
  print a multiple across currencies without saying so.
- AWS also sells an included-transfer product: Lightsail, 8 GB, "$44
  USD/mo", 2 vCPUs, "5 TB" transfer, but "Both inbound and outbound data
  transfer count towards your data transfer allowance" and overage at
  $0.09/GB in the page's example (https://aws.amazon.com/lightsail/pricing/,
  read 2026-12-03). For a relay, where every byte enters and leaves once,
  that is about 2.5 TB of egress, so it does not rescue AWS at scale; it
  does mean "hyperscaler" and "metered" are not the same thing, which
  decision 4's options imply.
- "The only large cost" is true of what the model counts. The model has no
  labour, monitoring, status page, backup bucket or on-call line. A
  finance reader will read "the only large cost" as total cost.

What the plan should say: "At 10,000 servers, transfer is 71 EUR at
Hetzner EU and 7,166 USD at AWS EC2 (model, expected, one host, currencies
not converted); the host itself must then be more than one 1 Gbit/s port
or carry half its bytes on relays (about 58 EUR in the model with two
relays). The plan whose price is used was listed as unavailable on
2026-12-03." Decision 4: "the largest cost the model counts".

Severity: **changes a number or a sentence**.

### 6. "One person can run it to about 1,000 servers" omits the step it depends on and has no evidence of load

Plan, section 6.2: "One person can run it to about 1,000 servers once
alert rules, a restore drill and a usage view exist; at 10,000 it needs
steps 2, 4, 11 and staged releases first."

Why: the plan's own step 2 says a restart stops recovering between 1,000
and 2,000 online, and finding 1 puts the margin lower. 1,000 claimed is
800 online, inside that zone with no headroom; so "to about 1,000" needs
steps 2 and 3, not only at 10,000. The source sentence
(`03-growth-model.md:1330`) is an inference with no frequency behind it:
"how often things break is not established, so this says what the work
is, not how many pages" (`:1322-1324`). The plan states it as a finding.

What the plan should say: "Inference, with no failure frequency: one
person can run it to about 1,000 servers once steps 2, 3, 6 and 7 are done
and alert rules ship."

Severity: **changes a number or a sentence**.

### 7. The status page trigger is 90 days too late for the plan's own decision 7

Plan, step 7: "Before the first team pays". Decision 7 picks "(b) a status
page now and a figure after 90 days of outside measurement".

Why: if the first paying team asks for an uptime figure, decision 7 needs
90 days of outside probes already behind it. "Before the first team pays"
gives zero days. The docs already ask for outside probes of `/healthz` and
the certificate (`03-growth-model.md:1309`, citing `docs/edge.md`); the
hosted edge's monitoring is not established (`:1305`).

What the plan should say: step 7's outside probes "now"; the public page
"at least 90 days before the first team pays".

Severity: **changes the verdict or a ranked step** (the "when" of step 7).

### 8. What an on-call person hits first is missing from section 6.2

Plan, section 6.2 "On call" names alerts, status page, announcements,
per-tenant series and standby. Missing, each with its source:

- **Certificate expiry.** With the edge's own certificates, "A failed
  renewal is reported nowhere" (`docs/edge.md:1010`). An expired
  certificate cuts off every client as a host loss does. No ranked step
  names it; step 7 should list a certificate-expiry probe.
- **GitHub outage.** New sign-ins fail; device-token connections need no
  GitHub call (`03-growth-model.md:1319`, citing
  `internal/edge/service/access.go:40-58`). The plan does not say this,
  and it is the first thing a status page must explain.
- **The update window.** The timer runs at 04:00 UTC with up to an hour's
  delay (`packaging/systemd/aether-edge-update.timer:8-9`), "working hours
  in Asia and the evening in the Americas" (`03-growth-model.md:1167-1168`),
  and a failure reaches nobody unless `OnFailure=` is added (finding 2).
- **A fix during an incident on `stable`.** Promotion refuses a release
  younger than 24 hours unless a `soak_override_reason` is given
  (`.github/workflows/promote-edge.yml:35, 195`), and the timer then runs
  only at the next 04:00 window. The runbook needs "promote with a reason,
  then run `aether-edge-update` by hand"; the plan's step 6 "written
  procedure for a lost host" should also cover a bad release.
- **Backups never removed.** "`backup` never removes old copies, and a full
  volume stops the next upgrade" (`docs/edge.md:2010-2011`); the updater
  writes one per switch into `/var/lib/aether-edge/backups`
  (`scripts/edge-update.sh:20, 567`) and deletes none. At today's sizes
  (4.6 MiB at 1,000 servers, model) this is years away on an 80 GB disk,
  so it is a note; but step 6's "off-host backup every hour" with no
  retention is about 39 GiB a year at 1,000 servers and 390 GiB at 10,000
  (arithmetic, 24 x 365 x model size). Step 6 should name a retention.

Severity: **changes a number or a sentence** (certificate and update
window); **note** (backups, GitHub, `stable`).

### 9. Step 12's trigger compares the wrong costs

Plan, step 12: "When an hour of nobody connecting costs more than a second
host | 2 to 4 | One more host".

Why: by the plan's own price a second host is 8.99 EUR a month
(`model.py`, `hetzner_eu`), and one hour of a lost host cuts off every
member (5,000 at 1,000 servers, `model.py`, "people who cannot connect").
That trigger is met almost at once. The real cost of a standby is the 2 to
4 pull requests, replication to operate, and the risk the plan names in
decision 3 ("two edges running at once with one key").

What the plan should say: "When the hours of a rebuild (not measured;
step 6 measures it) cost more than building and running replication";
or tie it to decision 3's "(c) when a paying team depends on the hosted
edge", which is the trigger the plan actually uses.

Severity: **changes a number or a sentence**.

### 10. Pull-request counts are the wrong unit and two are low

Plan, section 2 header: "Pull request counts are estimates."

Calibration (GitHub API, today): the regional-relay feature was #1397
(+2,141), #1398 (+1,578), #1399 (+1,792), #1403 (+4,488), #1404 (+77),
#1408 (+482): 6 pull requests, 10,558 lines added, followed by fixes
#1238 (+608) and #1463 (+142). One pull request ranged from 77 to 4,488
lines, so a count says little about cost.

- **Step 11** (3 to 5): it changes the same carried-session protocol as
  #1403, adds a re-admission check that answers for a person
  (CLAUDE.md requires a security pass for authorization changes), and
  needs the decision #1403 left open. On the evidence of #1403 alone this
  is 3 to 5 pull requests of the larger kind, plus follow-up fixes as the
  relays needed; the plan should give it in lines or weeks, about the
  size of the relay work (inference from the calibration).
- **Step 2** (3 to 5): "keep that test" means a storm test at 2,000 to
  10,000 servers in CI. The harness that does it needed 2 dedicated CPUs
  for the edge and 5 for the load generator and 200 loopback addresses
  (`02-measurements.md:53-57, 585-590`), and runs for minutes; the CI
  runners are shared (CLAUDE.md, "Many sessions share the same CI
  runners"). Either the test runs at 2,000 nightly or the plan says what it
  costs on the runners. The count may hold; "cheap now" for the test does
  not.
- The rest (steps 4, 9, 10, 13) look plausible against comparable merged
  work (#860, +1,712, one cross-cutting user-visible feature).

What the plan should say: give each step a size class with the
calibration above, and mark step 11 "about the size of the regional-relay
work".

Severity: **changes a number or a sentence**.

### 11. Section 6.4 is stale: #1418 is merged

Plan, section 6.4: "**#1418** (open draft, another session's)".

Why: `gh pr view 1418` today: state MERGED, merged at
2026-12-03T04:19:25Z.

What the plan should say: "#1418 (merged 2026-12-03)". The judgement that
it is independent stands.

Severity: **changes a number or a sentence**.

### 12. Smaller mismatches

| Plan | Evidence or model | Fix |
| --- | --- | --- |
| 4: "47 to 49 KB of memory per idle server" | "47 to 49 (5,000 to 40,000 servers); 62 at 1,000" (`02-measurements.md:514`); the model's high is 61.7 | Add "62 at 1,000" |
| 6.2: "about 1 KB a person, measured" | 1.07 KB, confidence "extrapolated" (sum of rows, `02-measurements.md:544`) | "about 1 KB a person, summed from measured rows" |
| 4, table: sign-in row, Kind "measured" | The cost per account is measured; the 0.1 s threshold is "a choice, not a measurement" (`assumptions.json`, `threshold_signin_hold_s`) | Kind "model on measured cost; threshold a choice" |
| 4, table: restart row "between 1,250 and 2,500" | That is the expected case only; low 1,667 to 3,333, high 1,053 to 2,105 (`--hurts`) | Give all three like the other rows |
| 1, item 3: "about 2,800 USD" | 2,837 USD (`03-growth-model.md:1271-1272`) | "about 2,840 USD" |
| 5, Cloudflare Tunnel: "7 USD a person past 50: 7,000 at 1,000 people" | Free up to 50; past that every seat pays: "1,000 x $7" (`05-provider-paths-and-database.md:220-222`). "A person past 50" reads as 950 x 7 = 6,650 | "free to 50 people, then 7 USD for every person: 7,000 at 1,000" |
| 1, item 3: "about 13 EUR where transfer is included" | True only if the host's 20 TB is otherwise unused; past 2,204 servers (expected) it is already spent. On an included-transfer host the harm is port share (100 Mbit/s is a tenth of the assumed port), not money | Add "and a tenth of a 1 Gbit/s port" |
| 2, step 5: "Before about 11 servers on a metered provider" | At 11 servers the overage is cents; AWS transfer is 72.69 USD at 100 servers (`model.py`). The 100 GB is also account-wide across all AWS services (`sources-prices.md`), so it may already be spent | Trigger on "transfer passes the host's own price"; the move itself is a restart and a DNS change, not free |
| 4, table: "nginx ... 45" with no step | Earliest threshold in the table; whether nginx fronts the hosted edge and how it counts a proxied WebSocket are both not established (`03-growth-model.md:1394`) | Name it in step 1's readings outcome: raise `worker_connections` if nginx is in front |

Severity: **changes a number or a sentence** (each).

## Checked and found sound

- Every cell of section 4's expected table matches `model.py` output
  (members, connections, bytes, peak rate, memory, both provider rows,
  people cut off). Every cell of the "first hurts" table matches
  `--hurts` except the omissions in findings 1 and 12.
- "24% of members active at peak" is 0.8 x 0.3; "0.12 and 997 GiB" match
  `03-growth-model.md:237-238`.
- "One abuser equals about 4,000 expected servers": 32.9 TB / 7.66 GiB =
  about 4,000; arithmetic holds; it scales inversely with the traffic
  guess (about 1,000 with 20 members a server).
- "100 people cut off at 83 servers": matches; moves 21 to 250 across
  `members_per_server` and `share_members_active_peak` ranges, and 70 to
  111 across `share_servers_online`. The plan labels the threshold a
  choice; fine.
- "11 servers pass a metered provider's free 100 GB": matches; 3 to 27
  across single-input ranges. Small either way, so its use in step 5 is
  the issue (finding 12), not the number.
- The measured claims in section 1 item 1 are quoted with their platform
  ("2 CPUs", "10 ms fsync", "3 runs of 3") and match the verifier's
  "words that may be repeated" (`02-measurements.md:692-696`). The
  rollback claim ("past that point a good release is rolled back") is
  supported at 2,000 online (p90 160 and 177 s against 120 s) and the
  second-storm part is marked inference in the evidence; the plan should
  keep "inference" on "a second storm" if it repeats it.
- Hetzner, AWS and Azure prices in the model match `sources-prices.md`;
  the re-fetched Hetzner page still gives 8.99 EUR, 20 TB and 1.00 EUR a
  TB (with the same "per hour" label artifact), and states no fair-use
  clause and no port speed.
- AWS t3.xlarge is burstable at a 40% baseline per vCPU
  (`sources-prices.md:80`), 1.6 vCPU sustained, above the model's 1.49
  cores at 10,000 servers; the larger 16 GiB host overstates AWS's host
  price by about 61 USD against t3.large, which does not change the
  comparison (transfer is 98% of the AWS bill).
- Alternatives table: Workers (5 to 1,457 / 5 to 14,574 USD), Fly.io,
  ngrok, T3 tunnels, Spectrum, the database rows and the build counts
  match evidence 04, 05 and 06. Workers is dismissed on the two strengths
  and the terms clause, not on cost, so its low end (about 5 USD with
  hibernation) does not contradict the verdict.
- No recommended step touches end-to-end SSH or the single binary; steps
  5 and 12 keep "anyone can run their own edge" because both are hosting
  choices.
