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
| Identity | `team-certificate`, `machine-certificate`, `deny-list`, `owner-statement`, `serve-order` |
| Limits | `limits`, `settings` |
| Placement | `placement-grant`, `placement-lease`, `machine-order` |
| A certified controller | `lease-create` |
| A worker's own key | `worker-join`, `worker-report`, `worker-batch`, [`worker-resource-subscribe` and `worker-resource-sample`](resources.md) |

This module defines [team limits](limits.md) and `placement-grant`. Other kinds are
named so that no two share a context.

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
read. A reader allows 30 seconds between its clock and the signer's.

`signed.Open` does steps 1 to 3 and `signed.Decode` step 4.

## The placement grant

A worker creates nothing without a placement grant, and uses each grant
once. Package `placement/v1` holds it. Its payload, in order:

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

A worker takes its own id and cell, and the team and controller of the link
a create arrived on, from what it pinned when it joined. It takes none of
them from the request. With those it refuses a grant when:

- no placement key it pinned signed it, or its `key_id` is not that key's;
- `cell`, `worker`, `team` or `controller` is not its own;
- `epoch` is below the highest it has seen for the team;
- `session`, `kind` or `class` is not what the create asks for;
- `generation` is not above the highest it holds for `session`;
- the create asks for more CPU or memory than `shape`, or would end after
  `end_by`;
- its clock is more than 30 seconds before `issued_at` or after `create_by`;
- it has used `grant_id` before.

`Grant.Check` makes each check from the third on but the last, given the
highest epoch the worker has seen and the lowest generation it still takes.
The grant ids it has used are in the worker's own journal.

The worker writes the grant id to disk before it creates anything. A create
that repeats an earlier one exactly, with the same grant, gets the earlier
answer and creates nothing. The same grant with any other request is
refused.
