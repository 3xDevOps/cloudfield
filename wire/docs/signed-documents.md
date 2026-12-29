# Signed documents

A signed document is a statement one party signs and another checks without
asking the signer: a grant to create a VM, a certificate, a limit. Every kind
travels in one envelope. Package `signed` writes and reads it.

## The envelope

```
base64url(payload) "." base64url(signature)
```

- Both parts are base64url without padding. A reader refuses any byte
  outside `A-Z a-z 0-9 - _`, a line end included, and an encoding whose
  unused trailing bits are not zero.
- The payload is compact JSON: no space between tokens, fields in the order
  the kind defines them.
- The signature is Ed25519 over these bytes: `cloudfield-<kind>-v1`, one
  NUL byte, then the payload exactly as sent.
- The whole envelope is at most 8192 bytes, or 65536 for the kinds `limits`
  and `settings`.

## Kinds

The kind is part of what is signed, so a signature over one kind is none
over another. The reader chooses the kind it expects and the key it trusts
for it. It never takes either from the document.

| Signed by a key for | Kinds |
| --- | --- |
| The root | `key-certificate`, `floor` |
| Identity | `team-certificate`, `machine-certificate`, `deny-list`, `owner-statement`, `serve-order`, [`controller-snapshot`](controller-snapshot.md) |
| Limits | `limits`, `settings` |
| Placement | `placement-grant`, `placement-lease`, `machine-order` |
| A certified controller | `lease-create` |
| A worker's own key | `worker-join`, `worker-report`, [`worker-resource-subscribe` and `worker-resource-sample`](resources.md) |
| A certified worker | [`usage-record`](#the-usage-record), [`worker-inventory`, `worker-inventory-request`](worker-inventory.md) |

Each kind has its own signature context. The payloads covered below
include `placement-grant`, [`placement-lease`](#the-placement-lease),
[`lease-create`](#the-create-statement) and `usage-record`. See
[team limits](limits.md) for the limits payload.

## Reading one

In this order:

1. Refuse a kind that is not in the table, and a public key that is not a
   point of the curve or is of small order.
2. Refuse an envelope over the size limit, without exactly one dot, or with
   a part that is not base64url as above.
3. Check the signature. Parse nothing before it holds.
4. Parse the payload. Refuse a field the reader does not know, anything
   after the JSON value, and a payload that is not byte for byte what the
   reader would write for the same values.
5. Apply the kind's own rules: who it is for, its version, its times.

A time is UTC to the second, as `2027-01-15T08:00:00Z`. No other form is
read. Apply the kind's clock rules. `signed.ClockTolerance` is 30 seconds
where used. Snapshot admission, for example, requires an unexpired view.

`signed.Open` does steps 1 to 3 and `signed.Decode` step 4.

## The placement grant

A placement grant authorizes one create. Standing documents can authorize
a create instead, as described below. Package `placement/v1` defines the
grant. Its payload, in order:

| Field | Meaning |
| --- | --- |
| `v` | Format version, 1 |
| `key_id` | The signing key: the first 8 bytes of the SHA-256 of its public half, in hex |
| `cell` | The worker's cell. Empty where there are no cells |
| `worker` | The one machine the grant is for, by the id its controller gave it |
| `team` | The team key |
| `controller`, `epoch` | The controller the grant was issued to, and its epoch, a number that grows when a controller is restored or replaced |
| `session` | The id of what is created: a session's, or a bare VM's |
| `kind` | What is created. `bare` for a bare VM |
| `class` | The worker class |
| `generation` | Which creation of `session` this is, from 1 |
| `labels` | For display. Left out when empty |
| `shape` | `cpu_millis` and `memory_bytes`: the most the create may ask for |
| `end_by` | The latest time what is created may still exist on the worker |
| `limits_seq` | The number of the limits the shape was checked against. 0 where the team has none |
| `grant_id` | 16 to 64 of `0-9 a-z`, unique among the signer's grants |
| `issued_at`, `create_by` | The window in which the create may start, at most 60 seconds |

### What a worker checks

Take worker and cell from local configuration and team and controller
from the authenticated link. Never take these from the create request.
For a new create, refuse a grant when:

- no trusted placement key signed it, or its `key_id` is not that key's;
- `cell`, `worker`, `team` or `controller` is not its own;
- `epoch` differs from the link epoch;
- `session`, `kind` or `class` is not what the create asks for;
- `generation` is not above the highest it holds for `session`;
- the create asks for more CPU or memory than `shape`, or would end after
  `end_by`;
- its clock is more than 30 seconds before `issued_at` or after `create_by`;
- it has used `grant_id` before.

`placementv1.Open` checks the signature and key ID. `Grant.Check` checks
scope, minimum epoch, request, minimum generation, shape, end and times.
The worker checks the exact link epoch and its journal. The reference
bare VM worker requires both `cell` and `class` to be empty.

The fleet worker also checks team policy. Refuse a `limits_seq` above
the sequence held, settings or limits requiring a newer reader, a hold,
limits not yet in force or a shape exceeding the team's CPU or memory
limit. Use local limits if configured when no team document is held and
`limits_seq` is zero.

Persist the grant ID on disk before creating. Refuse reuse for a different
request. An exact retry may return `repeat` without creating again. The
fleet worker rechecks the time window. The bare VM worker requires its
created entry to remain.

## The placement lease

A placement lease lets a team's controller go on creating while it cannot
reach whoever grants placements. It names the workers the team may create
on and how much each may hold. It creates nothing by itself: every create
under it carries a [create statement](#the-create-statement). Package
`placement/v1` holds it. Its payload, in order:

| Field | Meaning |
| --- | --- |
| `v` | Format version, 1 |
| `key_id` | The signing key, as in a grant |
| `cell` | The workers' cell. Empty where there are no cells |
| `team` | The team key |
| `epoch` | The epoch of the team's controller |
| `class` | The worker class the lease covers |
| `workers` | At least two, in ascending order of `worker`, each once. Each has `worker`, a machine's id, and `residents`, the most of the team's sandboxes of `class` that machine may hold, at least 1 |
| `seq` | From 1. It grows with each lease issued to the team at the epoch |
| `issued_at`, `not_after` | When the lease holds, at most 12 hours |

The envelope's size bounds how many workers a lease names.

### What a worker checks

For a new create, a worker refuses a lease when:

- no trusted placement key signed it, or its `key_id` is not that key's;
- `cell` is not its own, or `workers` does not name it;
- `team` is not the team of the link the create arrived on, or `epoch` is
  not exactly the epoch of that link's team certificate;
- `class` is not the class the create asks for;
- its clock is more than 30 seconds before `issued_at` or after `not_after`;
- it has seen a lease for the team at that epoch with a higher `seq`, or
  another lease with the same `seq`;
- the team already holds `residents` sandboxes of the class on it,
  excluding the session being created or replaced.

`Lease.Check` makes the second to the fifth check and returns the
worker's own `residents`. The highest `seq` seen and the count of the
team's sandboxes are the worker's to keep. A lease with a higher `seq`
replaces the cap. It never adds to it. A lease is void once the team's
epoch changes.

A [usage record](#the-usage-record) for work created under a lease names
the lease in `lease_id` by the SHA-256, in lowercase hex, of the lease's
envelope as the worker checked it.

## The create statement

A create statement is a controller's own signed word that it creates one
generation of one thing on one worker. It stands where a placement grant
would when the team's right to create comes from a standing document: a
placement lease, or the serve order that assigns the team to the worker.
The controller signs it, as kind `lease-create`, with the key of its team
certificate. That key gives it no power to pick a worker the standing
document does not name. Its payload, in order:

| Field | Meaning |
| --- | --- |
| `v` | Format version, 1 |
| `cell`, `worker`, `team` | As in a grant |
| `controller` | The signing key itself: the 32 bytes of the Ed25519 public key in unpadded base64url |
| `epoch` | The epoch of the controller's team certificate |
| `under` | `placement-lease` or `serve-order`: the kind of the standing document |
| `seq` | The `seq` of that lease or serve order |
| `session`, `kind`, `class`, `generation` | As in a grant |
| `shape`, `end_by` | As in a grant |
| `create_id` | 16 to 64 of `0-9 a-z`, unique among the team's grants and statements |
| `issued_at`, `create_by` | The window in which the create may start, at most 60 seconds |

### What a worker checks

A worker takes the controller's key from the team certificate of the link
the create arrived on. For a new create it refuses a statement when:

- that key did not sign it, or `controller` is not that key spelled as
  above;
- `cell`, `worker` or `team` is not its own;
- `epoch` is not exactly the epoch of the link's team certificate;
- `under` is not the kind of standing document the create is made under:
  a statement under a serve order is none under a lease, nor the other way;
- `seq` is not the `seq` of the lease it checked with the create, or of
  the serve order it holds for the team now;
- `session`, `kind` or `class` is not what the create asks for;
- `generation` is not above the highest it holds for `session`;
- the create asks for more CPU or memory than `shape`, or would end after
  `end_by`;
- its clock is more than 30 seconds before `issued_at` or after `create_by`;
- it has used `create_id` before.

`OpenStatement` makes the first check and `Statement.Check` each of the
rest but the last. The worker checks the journal for a repeat. For a new
admission it checks the signed shape against team limits and, under a
lease, checks the resident cap. It records the create ID before starting
work. A statement alone guarantees no capacity.

A usage record for work created under a serve order names that order in
`grant_id` by the SHA-256, in lowercase hex, of its envelope as the worker
holds it. The create id stays the statement's own and is no usage id.

## The usage record

A worker signs one interval at a time with its certified key. Use
[`usage/v1`](../usage/v1/record.go) and the ordinary 8192-byte envelope.
The payload has these fields in order.

| Field | Meaning |
| --- | --- |
| `v` | Format version, 1 |
| `worker`, `team`, `session` | The worker that ran the session and the team and session it ran |
| `attempt`, `class` | The session attempt from 1 and its worker class |
| `grant_id` or `lease_id` | Exactly one, from the placement that covered the work |
| `limits_seq` | The limits in force, 0 where the team has none |
| `state` | `awake`, `paused` or `stopped` |
| `start`, `end` | First second included and first second excluded. End must be later |
| `disk_bytes` | Session disk footprint at the end. Omit a missing reading and keep a measured zero |
| `previous` | Lowercase hex SHA-256 of the preceding envelope, empty for the first record |

Keep one chain per worker, team, session and attempt. A reader must
complete all four steps. The `usage/v1` library supplies `Verify` for
step 2 only.

1. Build the expected scope from the verified placement and limits. Use
   the worker ID from that placement. Select the key from a verified
   machine certificate for that exact worker ID, operator and cell. The
   connection that delivered the record cannot choose the key.
2. Call `usagev1.Verify` with the envelope, that key, the expected scope
   and the last accepted head. Use `usagev1.Head{}` only for a new chain.
   The function checks the signature, encoding, scope and previous digest
   and refuses overlapping intervals. A gap carries no observation.
3. Check that the certificate and the grant or lease authorize the entire
   interval. For a grant, use the lifetime of the work through `end_by`.
   The `create_by` deadline only governs when it can start. Refuse an end
   later than the reader's clock plus `signed.ClockTolerance` (30 seconds).
4. Store the signed envelope and advance the head together only if the
   stored head still matches the one used to verify it.
