# Worker batches

A worker keeps a record of each connection its VMs make and an event for
each VM that passes a network limit. It sends both to a collector: a
service of the operator, apart from the fleet service, that stores them
off the machine. This page is what the two say to each other.

## The connection

The worker is given the collector's origin, `https://host[:port]`, and a
pin of its key, as it is given the [fleet service's](fleet.md#the-connection).
It posts only to the two paths below on that origin, trusts only the pinned
key and follows no redirect.

| Path | Carries |
| --- | --- |
| `POST /v1/worker/flows` | Flow records |
| `POST /v1/worker/events` | Network events |

## The request

The body is compact JSON with exactly these fields, in this order, and at
most 1 MiB:

```
{"machine_certificate":"<machine-certificate>","batch":"<worker-batch>","records":[...]}
```

- `machine_certificate` is the worker's current machine certificate, as the
  fleet service issued it.
- `batch` is a `worker-batch`: a [signed document](signed-documents.md)
  signed with the key the certificate names.
- `records` is an array of 1 to 1024 records.

The payload of a `worker-batch`, in order:

| Field | Meaning |
| --- | --- |
| `version` | 1 |
| `worker_id` | The worker's id |
| `certificate_sha256` | SHA-256, in lowercase hex, of the bytes of the `machine_certificate` string |
| `route` | The path the request is posted to |
| `batch_id` | 32 lowercase hex digits, random, made once for the batch |
| `issued_at` | When this request was signed |
| `records_sha256` | SHA-256, in lowercase hex, of the bytes of the `records` array as sent |

## Records

A flow record, in order:

| Field | Meaning |
| --- | --- |
| `flow_id` | 32 lowercase hex digits that name the connection, the same after the worker's agent starts anew |
| `time` | When the connection began |
| `team`, `session` | The VM that made it |
| `protocol` | `tcp`, `udp`, `icmp`, or `ip-<number>` |
| `source_port` | The port the connection left the worker from, after address translation |
| `dst`, `dst_port` | The far side |
| `bytes` | Bytes in both directions so far |
| `end` | When the connection was gone. `0001-01-01T00:00:00Z` while it is open |

A connection has two records with one `flow_id`: one when it opens, with
no end, and one when it is gone. The first may arrive more than once, after
the worker's agent starts anew. Times are UTC. A record holds no payload
and no name the VM resolved.

An event, in order: `kind`, `team`, `session`, `at`. `kind` is `net.scan`,
`net.fanout`, `net.smtp`, `net.flood` or `net.rate`.

## What the collector checks

In this order, and before it looks for an earlier batch of the same id:

1. The machine certificate is one the fleet service issued, under a key the
   collector trusts for that, to a worker that is not denied. The collector
   issues no certificate.
2. `batch` is a `worker-batch` under the certificate's key.
3. `version` is 1, `worker_id` is the certificate's, `certificate_sha256`
   and `records_sha256` are the digests of what the request carries, `route`
   is the path it arrived on, and `issued_at` is within 30 seconds of its
   clock.

It answers:

| Status | When | The worker then |
| --- | --- | --- |
| 204 | The batch is stored durably, or the same worker sent the same `batch_id` with the same route and records before | Drops the batch |
| 400 | The request is malformed | Drops the batch and counts its records as lost |
| 403 | The identity or a binding does not hold | Sends the batch again later |
| 409 | The same worker sent the same `batch_id` with another route or other records | Drops the batch and counts its records as lost |
| 503 | It cannot store the batch now | Sends the batch again later |

## Sending again

A batch that got a 403, a 503, any status not in the table or no answer is
sent again at the worker's next flush, with no limit on tries, with the
same `batch_id`, the same route and the same `records` bytes. A batch that
got a 400 or a 409 is never sent again. Only `issued_at` and the signature are
new, and the certificate when it was renewed. Records that came in since
go in another batch. A collector that stored a batch and whose answer was
lost therefore sees it again and stores nothing twice.

## Vector

`signed/testdata/worker-batch.json` holds one request for each path, signed
at a fixed time with the Ed25519 key of the seed in the file, and the
SHA-256 of each. `context` is the bytes signed before the payload, in hex. A collector that accepts both
requests, and refuses each after any byte of its route, certificate or
records is changed, reads this version.
