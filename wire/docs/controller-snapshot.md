# The controller snapshot

A controller snapshot tells one team's controller which workers serve the
team and what is denied to it, at one committed state. The controller reads
it from the service that assigns workers and checks every byte itself.
Package `admission/v1` defines the snapshot, the two requests and their
replies. The reference reader is `internal/workeradmission`. The service
routes below describe the protocol. This repository supplies no server
for them.

## The snapshot

The [envelope](signed-documents.md) kind is `controller-snapshot`, signed
with the cell's identity key. `admissionv1.Open(doc, key)` reads one. The
payload fields, in order:

| Field | Meaning |
| --- | --- |
| `scope` | `operator`, `cell`, `team`, `controller_key` (the controller's Ed25519 public key, unpadded base64url) and `epoch`, from 1 |
| `generation` | The issuer's generation, from 1 |
| `cursor` | 32 bytes in lowercase hex that name the committed state, new at every change the scope can see |
| `seq` | Grows with every snapshot issued to the scope, from 1. Two snapshots of one `seq` are the same bytes |
| `issued_at`, `not_after` | UTC seconds, at most 24 hours apart |
| `key_certificate_sha256`, `floor_sha256`, `team_certificate_sha256` | SHA-256, in lowercase hex, of the three envelopes that travel beside the snapshot, each exactly as sent |
| `team_denied`, `controller_denied` | Either denies the controller every worker |
| `denied_workers` | The workers denied to this controller, ascending, each once. Always a list |
| `status` | `current` or `superseded` |
| `revision`, `issuance`, `workers` | With `current` only. `workers` is always a list |
| `min_revision` | With `superseded` only |

A row of `workers` holds, in order, `worker`, `action` (`assign` or
`withdraw`), the serve order's `epoch`, `seq` and `ref` (the SHA-256 of its
envelope, lowercase hex), and `resident_only`, which is set on a withdrawal
alone. Rows ascend by `worker`, each worker once.

A `superseded` snapshot assigns nothing. It says that no view below
`min_revision` may be used, and it still carries every restriction.

## What a reader keeps

- Check the scope against the one the reader pinned, the three digests
  against the envelopes received, and the root-signed key certificate and
  floor ([fleet link](fleet.md)). Verify the team certificate under the
  identity key and match it to the pinned scope.
- Store the restrictions before using anything else of the snapshot, also
  when the snapshot is `superseded` or its view is refused. They survive a
  restart.
- Refuse a `seq` or a `generation` below the highest taken. At an equal
  `seq` take only identical bytes.
- The reference reader keeps earlier denials at a higher `seq`. If a
  snapshot omits one, retain all previous and new denials and admit
  nothing on that snapshot.
- Grant only while `issued_at <= now < not_after` on the reader's own
  clock. A snapshot that ran out stops new admissions and ends nothing.

## Reading and watching

For each request, open a fresh TLS 1.3 connection to the service's pinned
key and present the controller's certificate. The reference client uses
`ClientConfig.Connect` in `internal/workeradmission` for this step.
POST compact JSON, at most 4096 bytes. Each end exports 32 bytes under the label
`EXPORTER-Cloudfield-Placement-v2` with no context. A reply carries them in
lowercase hex as `channel`. A request never does. A reply is at most 65536
bytes and echoes the request as `request`. Anything but a 200 is no answer.

| Path | Request fields, in order | Reply |
| --- | --- | --- |
| `/v2/placement/watch` | `scope`, `operation` (`watch`), `nonce`, `after` | `request`, `channel`, `status`, `cursor` |
| `/v2/placement/current` | `scope`, `operation` (`current`), `nonce`, `expected_cursor` | `request`, `channel`, `status`, then `key_certificate`, `floor`, `team_certificate`, `snapshot` |

`nonce` is 16 bytes in lowercase hex, new for each request.

A watch with an empty `after` answers `sample` with the committed cursor.
With a cursor in `after` it waits a bounded time and answers `unchanged`
with that cursor or `changed` with the new one. A cursor is not a fact
about workers.

A read answers `current` or `superseded` with the snapshot committed at
`expected_cursor` and its three documents. It answers `changed`, with no
document, when the committed cursor is another. Either request answers
`recovery-unconfirmed` while the service cannot confirm what is committed.
Keep `request`, `channel` and `status` but omit the cursor and documents.

For admission, arm a watch at the sampled or newly reported cursor.
Read at that cursor, match the current snapshot's `cursor` and confirm
it with a fresh sample. A change, failed watch, failed check, `superseded`
or `recovery-unconfirmed` blocks new links and creates. After a watch
failure, sample again before rearming. Resume only once the sequence
installs a current view with no intervening change.

## Vectors

`admission/v1/testdata/snapshot.json` holds three snapshots: each payload,
its envelope and the envelope's SHA-256. The identity key has a seed of 32
bytes of `0x01`.
