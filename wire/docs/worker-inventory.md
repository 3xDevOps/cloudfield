# The worker inventory

A worker tells the fleet service that enrolled it what it holds, so that
the service can decide where a team's next VM goes without guessing. An
inventory is evidence: the service frees a place, or takes a lease as
seen, only on a complete inventory it has written to disk. Package
`inventory/v1` holds the messages. It defines no address, no retry timing
and no deadline: those belong to the connection that carries them.

The worker signs everything it sends with the key of its machine
certificate, as one of two kinds of
[signed document](signed-documents.md), each in an envelope of at most
8192 bytes:

| Kind | Payload |
| --- | --- |
| `worker-inventory-request` | A [request](#requests) to read the cursor or to get a challenge |
| `worker-inventory` | The proof beside one part of a snapshot or of a batch of events |

The service's answers are not signed. A worker trusts them as far as the
pinned connection they arrive on.

## Who a worker is

Every signed payload names the worker's enrolment, in this order:

| Field | Meaning |
| --- | --- |
| `operator`, `cell` | From the worker's machine certificate |
| `worker` | The worker's id, 1 to 63 of `a-z 0-9 -` |
| `certificate` | The SHA-256, in lowercase hex, of the envelope of the worker's current machine certificate |

The service takes all four from what it holds for the worker, and the key
from the worker's enrolment, never from the message. A renewed certificate
is another enrolment: nothing signed under the old one is taken under the
new.

## What the service holds

Two tuples describe what the service holds for a worker, and it gives
both in every answer:

- `applied`: `seq`, `digest` and `cursor`. The number and digest of the
  last snapshot it settled, and the number of the last event that snapshot
  carried it to. All are zero and empty before the first. Only an applied
  tuple lets a worker forget an event.
- `staged`: `through` and `digest`. The last event of the chain of batches
  it holds past `applied`, and the digest of the batch that ends there.
  Zero and empty when it holds none. A staged chain lets an upload resume.
  It settles nothing and frees nothing.

## Requests

A request is posted as

```json
{"worker_id":"<id>","request":"<worker-inventory-request>"}
```

`worker_id` outside the signature tells the service which key to check
the request with before it reads it. The payload, in order:

| Field | Meaning |
| --- | --- |
| `v` | Format version, 1 |
| `op` | `cursor` to read what the service holds, which changes nothing, or `challenge` to get a challenge |
| `for` | On a challenge, `snapshot` or `stage`: what the worker will prove under it. Empty on a cursor read |
| `operator`, `cell`, `worker`, `certificate` | The enrolment |
| `nonce` | 32 bytes in unpadded base64url, fresh for each request |
| `issued_at` | The worker's clock. The service allows 30 seconds either way |

The answer:

```json
{"nonce":"<nonce>","challenge":"<challenge>","applied":{"seq":4,"digest":"<hex>","cursor":90},"staged":{"through":0,"digest":""}}
```

- `nonce` is the request's. A worker refuses an answer with another.
- `challenge` is 32 bytes in unpadded base64url on the answer to a
  challenge, and empty on a cursor read. The service makes it for this
  enrolment, this `for` and the `applied` beside it, and counts its
  deadline from the moment it first issued it.

A request sent again byte for byte is the same request. It gets the same
answer, starts no new deadline and ends no later challenge. A worker that
wants a new challenge signs a new request with a new nonce.
