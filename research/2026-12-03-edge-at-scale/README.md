# The edge at scale: evidence, model and reviews

Written 2026-12-03. The verdict, the owner's decisions and the comparison
are in
[`engineering/plans/2026-12-03-edge-at-scale.md`](../../engineering/plans/2026-12-03-edge-at-scale.md).
Nothing is built. No hosted edge or real server was contacted; every
measurement ran in a sandbox on loopback.

## What is here

| Path | What |
| --- | --- |
| `evidence/01-edge-as-built.md` | What the edge is today, with file and line, and every limit. Citations checked by a second reader |
| `evidence/02-measurements.md` | Memory, CPU, database and restart measurements of the edge binary, rerun and corrected by a second reader |
| `evidence/03-growth-model.md` | The model's assumptions, judged, its output, and where each thing first hurts |
| `evidence/04-direct-and-quic.md` | Direct connections with a relay as fallback; QUIC, MASQUE, WebTransport |
| `evidence/05-provider-paths-and-database.md` | Cloudflare, Fly.io, ngrok as the data path; a managed database |
| `evidence/06-control-plane-only-and-many-relays.md` | T3 Connect; geo DNS and anycast; standby and several edges |
| `evidence/07-customer-and-security-asks.md` | What buyers and security reviews ask, what exists; `07-sources-raw.md` holds the quotes |
| `evidence/COLLECTOR-RULES.md`, `VERIFIER-BRIEF.md` | The rules every collector and checker worked under |
| `handoff-hosted-edge.md` | Steps 1 and 2 of the plan as a runbook for the operator of the hosted edge |
| `step4/design.md`, `step4/owner-root-key-steps.md` | Step 4's design, with its threat table, and the owner's steps to create the root key; the plan is [`engineering/plans/2026-12-03-edge-signing-key.md`](../../engineering/plans/2026-12-03-edge-signing-key.md) |
| `model/` | `model.py` and `assumptions.json`: rerun with other numbers |
| `measure/` | The harness and raw output behind `02-measurements.md` |
| `reviews/` | Three reviews of the plan by readers who did not write it, a re-check of the revision, `RESPONSE.md` on what was done with each finding, and a reviewer's two experiments |

Each evidence file ends with a "Verification" or "Citation check"
section: what a second reader changed, and what stays unverified.

## Rerun the model

```sh
cd research/2026-12-03-edge-at-scale/model
python3 model.py --check
python3 model.py
python3 model.py --scenario high
python3 model.py --set fsync_seconds=0.001
python3 model.py --hurts
```

`model/README.md` names every input. Replace the traffic block with one
reading from the hosted edge: bytes a month divided by claimed servers.

## Rerun the measurements

```sh
sh research/2026-12-03-edge-at-scale/measure/run-all.sh
```

The harness is Go behind a build tag, so the repository's build, vet and
tests do not see it. `measure/README.md` has each command.

## How it was done

Seven collectors with fresh contexts, one per question, each under the
evidence rule in `COLLECTOR-RULES.md`. Then a second reader per file
opened every citation, fetched the vendor pages again, redid the sums and
reran the measurements. Then three reviewers attacked the plan. Build
costs in pull requests are estimates throughout. Stages of customer
demand are inference.

The repository audit forbids one dollar amount as a literal, so vendor
quotes that contain it read "USD 25" here in place of the dollar sign.
