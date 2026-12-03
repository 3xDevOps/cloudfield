# Recheck of the revised plan

Reader: an engineer who has to act on the plan, who wrote none of it.
Checked `docs/plans/2026-12-03-edge-at-scale.md` (working tree) against
`reviews/RESPONSE.md`, the three reviews, `model/model.py` (default,
`--hurts`, `--hurts --set members_per_server=20`),
`evidence/02-measurements.md` (Verification), and the code at
`6f177c29b` (and `origin/main` for `internal/edge/agent/agent.go`).

## Findings

### R1. Decision 9 and section 6.3 misstate today's policy choice

Plan, decision 9: "There is no default: setup makes the administrator
choose, and lists `account` first. ... Options: (a) leave the choice
neutral; (b) recommend `approved-devices` for teams in the docs and list
it first." Section 6.3: "There is no default; the administrator chooses
at setup."

Evidence:

- The choice is not neutral today. Setup's question already says, under
  option 2, "Recommended for a team with code or credentials to protect"
  (`cmd/aether-server/setup.go:403-406`). `docs/edge.md:552-554` already
  says "Choose `approved-devices` for a server holding code or credentials
  that must stay protected even if a GitHub account or the edge is taken
  over."
- There is a default outside setup and install. The `serve` flag
  defaults to `approved-devices` (`cmd/aether-server/main.go:330`), and
  `docs/edge.md:69` says "`edge-access` defaults to `approved-devices`".
  Only `setup` (`setup.go:411-433`) and `install --edge-url`
  (`install.go:216-222`) force a choice.

Should say: "Setup and `install --edge-url` make the administrator
choose. Setup lists `account` first and marks `approved-devices`
'Recommended for a team with code or credentials to protect'.
`docs/edge.md` gives the same advice. A server started with `serve` and
no `--edge-access` gets `approved-devices`. Options: (a) as today;
(b) list `approved-devices` first and make it setup's default answer."
Section 6.3: "Setup and install make the administrator choose
(decision 9)."

Severity: changes a sentence; the decision's options are wrong as
written.

### R2. "0.3 to 0.4 s" mixes two pool sizes, and "one writer connection" is ambiguous

Plan, 6.4: "with the store held to one connection, 3,000 enrollments that
change nothing took 0.3 to 0.4 s in place of 8.2 s."

Evidence: `reviews/distributed-systems.md`, E1 table, first row: pool as
built 8.19 s, bounded to 4 0.40 s, bounded to 1 0.28 s. "0.3 to 0.4" is
the 1 and 4 cases together, not one connection. The second row of the
same table matters to step 3. With an unchanged `BEGIN IMMEDIATE`
transaction added, one connection took 2.83 s and four took 0.42 s. The
reviewer's remedy is "one write connection ... and a separate pool for
reads" (F1, item 1). Step 3 says only "one writer connection for the
store", and a reader can take that to mean one connection for every read
as well.

Should say (6.4): "with the store's pool bounded to 1 or 4 connections,
3,000 enrollments that change nothing took 0.28 s or 0.40 s in place of
8.19 s." Step 3: "one writer connection for the store and a separate pool
for reads".

Severity: changes a number or a sentence.

### R3. Cost finding 4 is only half applied: step 14 and 6.2 still state 11,000 unconditionally

The verdict now says one input at the end of its range brings limits to
about 1,500 to 2,500. Two places still state the steady-load writer limit
with no condition:

- Step 14: "Before about 11,000 servers at a 10 ms `fsync` (model)".
- 6.2: "not the limit under steady load until about 11,000 servers on a
  slow disk".

Evidence: `model.py --hurts --set members_per_server=20` puts the writer
at 2,810 (base 11,204). The cost review's table puts it at 2,277 with
`ssh_setups_per_active_member_hour=60`. The cost review asked for exactly
this, with severity "changes the verdict or a ranked step" (steps 14 and
15). Step 15 was made conditional; step 14 was not. RESPONSE does not say
this part was declined.

Should say (step 14 "When"): "Before about 11,000 servers at a 10 ms
`fsync` on the expected guesses, about 2,300 to 2,800 with one team-size
or set-up guess at its heavy end (model); step 1's readings decide." Make
the same change in 6.2.

Severity: changes a ranked step's "when".

### R4. The verdict's bill at 10,000 servers drops the caveat the table carries

Plan, section 1: "The bill at 10,000 servers is about 80 to 110 EUR a
month where transfer is included".

Evidence: the model's expected peak at 10,000 is 1,652 Mbit/s, and the
1 Gbit/s port row is 6,053. Both 79.75 and about 107 EUR are the price of
one host that is already past its port. The section 4 row says so; the
verdict does not. Cost review finding 5 asked for it in the verdict, and
RESPONSE marks it fixed.

Should say: "... about 80 to 110 EUR a month for one host where transfer
is included, a host that is past its 1 Gbit/s port at that size, so add a
second host or regional relays".

Severity: changes a sentence.

### R5. Step 3's "no write when unchanged" never applies while origins are recorded

Plan, step 3: "no write when a reconnecting server's name, owner and
directory are unchanged".

Evidence: `enrollQuery` sets `enrolled_at = COALESCE(?, enrolled_at)`.
When the relay origin is recorded, `e.At` is the time of the current
reconnect (`internal/edge/store/servers.go:57-63, 81-83`), so the row
changes on every reconnect. Distributed-systems F1 item 2 says that
column "needs its own decision (batch it or drop it)". Section 7 lists
"Whether origins are recorded" as a reading, which shows the case is real
on the hosted edge.

Should add to step 3: "while origins are recorded, `enrolled_at` changes
at every reconnect; batch it or drop it, or the skip does nothing."

Severity: changes a ranked step's content.

### R6. Step 3 says "stored late" where the code says "failed"

Plan, step 3: "do not close a control connection because its directory
was stored late".

Evidence: `relay/control.go:692-695` closes the channel only when
`storeDirectory` returns an error, which is a store that failed or ran
past `directoryTimeout` = 10 s (`relay.go:130`, `control.go:704`). A late
store that succeeds closes nothing.

Should say: "... because its directory could not be stored within 10 s".

Severity: changes a sentence.

### R7. RESPONSE cites the wrong cost findings in four rows

RESPONSE "Fixed" credits:

- "Outside probes ... 90 days" to cost 4. It is cost 7.
- "Steady load is far behind" to cost 3. It is cost 4.
- "Spreading reconnects" to cost 8. It is cost 3.
- "On-call gaps" to cost 6, 7. It is cost 6, 8.

Anyone who follows a row to its finding opens the wrong one.

Should say: renumber those four rows as above.

Severity: changes a sentence (RESPONSE only).

### R8. The verdict states a production fact about regional relays that is not established

Plan, section 1: "Regional relays (merged in #1397 to #1408) already take
SSH bytes off the edge's host."

Evidence: `assumptions.json`, `share_ssh_bytes_on_regional_relays`, says
"whether the hosted edge lists any relay is not established". The model
sets that share to 0, and decision 2 depends on it.

Should say: "Regional relays (merged in #1397 to #1408) can take SSH
bytes off the edge's host; whether the hosted edge lists any is a
section 7 reading."

Severity: changes a sentence.

## Checked and sound

- Every RESPONSE "Fixed" row except those above is in the plan and
  correctly stated: verdict item 1 and step 3 (DS F1/F2); the spreading
  caution (60 s agent cap at `agent/session.go`; the drain only lengthens
  the wait, `agent.go:222` at `origin/main`; grace 30 s, `proto/limits.go:69`);
  the updater settings in step 2 (`scripts/edge-update.sh:89-90`); probes
  and decision 7; verdict item 4 and step 4; the split of step 5 and its
  caution; step 11 with the signed grant and the 90 s caution; step 12
  with fencing and the dependency on steps 4 and 9; step 10; 6.2's
  denial-of-service list (3,334 IPv4 addresses, 209 /48s, inference
  marked); steps 8 and 9 and decisions 8 and 10; the T3 and Cloudflare
  wording; the on-call items; 6.4 on #1418; step 14 holds the sign-in
  index; "no signing key".
- Every finding marked "changes a ranked step" or "changes the verdict"
  in the three reviews appears in RESPONSE. The only gaps are R3 and R5
  (parts left out) and R7 (wrong citations).
- Numbers: 595 (`--hurts`, Restart computed, expected); 100 to 106 s, 3
  runs of 3, 2 CPUs, 10 ms (`02`, lines 656-658, 673-696); 1,500 to 2,500
  (`members_per_server=20`: port 1,513, one core 1,718; other single
  inputs to 2,421); 79.75 and about 107 EUR; 7,287 USD; 2,837 USD and 13
  EUR (`03`, lines 1270-1273); 0.66 ms at 38,400 (DS E2); every row of
  section 4's two tables against model output.
- Code claims: the `EnrollServer` `UPDATE` runs at every enrollment
  (`servers.go:68-83`); the pool has no bound (`edgestore.go:99-104`, no
  `SetMaxOpenConns` outside tests); a regional relay keeps one atomic
  total and serves only `GET` info and conn (`regional.go:83, 145-146,
  166`), and the edge reads that total (`relay/regionals.go:105-111,
  164`); a changed key is refused until `edge trust` (`docs/edge.md:74,
  394, 1999`); #1418 is MERGED at 2026-12-03T04:19:25Z, and its cap is 1 s
  plus at most 14 s, so "15 s" is right.
- Step references in sections 1, 2, 3, 5, 6 and 7 point at the right
  steps after the renumbering. The verdict table, the steps and the
  decisions agree, apart from R1, R3 and R4. No step recommends what a
  caution warns against.
- Section 1 is about one page (about 65 lines with its table). Its
  measured claims name 2 CPUs and the disk, and its model claims say
  "model's expected case", apart from R8.
- Not fixed and not listed, but minor: "47 to 49 KB" leaves out "62 at
  1,000" (cost 12); "about 13 EUR" leaves out "a tenth of the port"
  (cost 12).
