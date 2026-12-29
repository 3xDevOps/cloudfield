# Signed team limits

Call `limitsv1.Verify(key, operator, team, token, now)` with a limits key
trusted for the operator and the team assigned to this reader. The
[envelope](signed-documents.md) kind is `limits`. The payload fields, in
order, are as follows.

| Field | Meaning |
| --- | --- |
| `version` | 1 |
| `min_reader` | Minimum reader version, starting at 1 |
| `operator`, `team_id` | The operator and team this document covers |
| `seq` | Increasing sequence for that team, starting at 1 |
| `issued_at`, `not_after` | UTC seconds, at most 24 hours apart |
| `limits` | An object with the team's ceilings |
| `hold` | Optional object containing a `reason_code` |

The ceilings, in order, are `awake_sessions`, `vcpus`, `memory_bytes` and
`disk_bytes`. Each is a positive integer when present. Omit a quantity
to leave it uncapped. A session VM's boot settings are separate.

Keep the highest accepted sequence across restarts. At the same sequence
accept only an identical payload, including when a new key signs it.
Readers below `min_reader` block new starts and leave running sessions
alone.

Verification accepts an issue time up to 30 seconds ahead. It also reads
a stored document past its end. `Document.Stale(now)` becomes true only
after `not_after` plus 30 seconds. Reject stale replacements, report stale
stored limits and keep enforcing them until a newer valid document arrives.
