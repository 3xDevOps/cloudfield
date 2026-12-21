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
| `worker` | The worker's id, 1 to 63 of `a-z 0-9 -`, the first not `-` |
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

## The snapshot

A snapshot is everything the worker holds at one moment. The worker takes
it under one lock, so that no create or end falls between its lists, and
copies it before it sends anything. It is one JSON value in the signed
encoding: compact, fields in this order, a list with nothing in it
written `[]`.

| Field | Meaning |
| --- | --- |
| `v` | Format version, 1 |
| `links` | The worker's link to each team's controller: `team`, `controller`, `epoch` and `state`, `up` or `down`. In ascending order of `team`, one per team |
| `holdings` | Every generation the worker holds, from the moment its create is in the worker's journal, whatever state it is in. In ascending order of `team`, then `session`, one per pair |
| `leases` | The highest `seq` of a placement lease the worker has taken for a team at an epoch: `team`, `epoch`, `class`, `seq`. In ascending order of `team`, then `epoch`, one per pair |
| `events` | Every event after those the service holds, in order |

A holding is an identity and `created_at`. The identity, in order:

| Field | Meaning |
| --- | --- |
| `team`, `session`, `generation` | What is held. A session id means nothing without its team: two teams may use the same one |
| `kind`, `class` | As in the [placement grant](signed-documents.md#the-placement-grant) |
| `epoch` | The epoch of the controller that asked for the create |
| `grant_id` | The grant the create was made under, or |
| `under`, `seq`, `create_id` | the [create statement](signed-documents.md#the-create-statement) it was made under: `placement-lease` or `serve-order`, the `seq` of that document, and the statement's create id |

Exactly one of the two sources is present. Two identities are the same
only when every field is.

`created_at` is the worker's clock when it first took the create, written
to its journal with the create, before the worker acts on it. A retry, a
restart and a stop never change it. A reader that has no such time for a
holding does not put the time the snapshot arrived in its place.

An event is `n`, `type`, the identity, and `at`:

- `n` numbers the worker's events from 1 without a gap, across restarts.
- `type` is `create` for a create the worker took, `end` for the confirmed
  end of one generation, which is gone from the worker and cannot come
  back, and `refuse` for a create the worker checked and did not take.
- `at` is the worker's clock at the event. On a `create` it is the
  holding's `created_at`.

A worker records a `create` for every create under a statement, also one
that has ended before any snapshot shows it. An event speaks only of its
exact identity: a refusal or an end of one generation says nothing of a
later one, nor of another team's session of the same id.

A reader refuses a snapshot whole when it is not in this encoding, when
its events are not exactly those after what the service holds through the
header's `cursor`, when a time is after the capture, when a `create` and
the holding it made disagree in any field or in their time, when an
`end` names a generation the snapshot still holds, or when it carries a
`create` of a generation it does not hold with no `end` of that exact
identity after it. A refusal, an earlier `end`, and an `end` that differs
in team, generation or source do not answer for the create. A snapshot
that is refused, incomplete or late proves nothing: it frees no place and
clears no earlier holding.

`DecodeSnapshot` sees only the events the snapshot carries. A `create`
in the staged chain the snapshot follows is the service's to match in
the same way, against the snapshot's holdings and the `end`s of the chain
and of the snapshot together.

## Parts and proofs

The snapshot's bytes are cut into parts of 32768 bytes, the last one
shorter or full: 1 to 32 parts, so at most 1048576 bytes. Each part is
posted with its own proof:

```json
{"worker_id":"<id>","proof":"<worker-inventory>","part":"<bytes>"}
```

`part` is the part's bytes in unpadded base64url. The largest body is
51983 bytes: an id of 63, a proof of 8192, a part of 43691 and 37 of JSON.

The proof's payload is a header, the same beside every part, then the
part's own two fields. In order:

| Field | Meaning |
| --- | --- |
| `v` | Format version, 1 |
| `op` | `snapshot` |
| `operator`, `cell`, `worker`, `certificate` | The enrolment |
| `challenge` | The challenge the worker captured under |
| `applied` | The `applied` the service gave with the challenge. The snapshot follows it and nothing else |
| `staged` | The chain of batches the snapshot follows. Zero and empty when it follows `applied` directly |
| `seq` | The snapshot's number: `applied.seq` plus one |
| `cursor` | The number of the worker's last event at the capture |
| `captured_at` | The worker's clock at the capture |
| `parts`, `bytes`, `sha256` | The count of parts, the length of the whole and its SHA-256 in lowercase hex |
| `part` | Which part this is, from 0 |
| `part_sha256` | The SHA-256 of this part's bytes |

The digest of a snapshot is the SHA-256 of its header in the signed
encoding, `v` through `sha256`. The same inventory captured under another
challenge, time or predecessor has another digest and is another
snapshot.

A reader, for each part: checks the proof under the enrolled worker's key
before it reads the part, then the id beside it, the part's encoding, its
length and its hash. For the whole: every part from 0 once and in order,
one header in all of them, and the length and hash the header names. It
parses nothing before all of that holds. Parts whose headers differ in any
field, as after a certificate was renewed between two of them, are no
snapshot.

`PartBody.Open`, `Assemble` and `DecodeSnapshot` make those checks.
`inventory/v1/testdata/snapshot.json` is a snapshot's bytes and
`vectors.json` its proof.

## Settlement

A snapshot is settled when the service has written, in one step, all that
it changes: the holdings, the events, the leases seen, and the new
`applied`, which is the snapshot's `seq`, its digest and its `cursor`.
Only then does the service answer the last part:

```json
{"worker":"<id>","applied":{"seq":5,"digest":"<hex>","cursor":95},"staged":{"through":0,"digest":""}}
```

Storing a part, staging a batch or answering a readiness report settles
nothing. When the write fails or its result is not known, the service
gives no such answer.

Before it settles a snapshot the service compares the header with what it
holds on disk:

| The header | The service |
| --- | --- |
| Is signed under another enrolment, such as a certificate since renewed | Refuses it |
| Has exactly the applied `seq`, digest and `cursor` | Answers as it did then. It applies nothing again and counts nothing as fresh |
| Has a `seq` below the applied one | Refuses it as stale |
| Has the applied `seq` and another digest or `cursor` | Refuses it as a conflict |
| Names another `applied` than the one held | Refuses it: there is a gap or a fork |
| Names a `staged` chain that is not the one held | Refuses it. A header with no chain is taken whatever chain the service holds |
| Was captured under another challenge than the one in force, or none is in force | Refuses it |

`Header.Against` makes these checks in this order. The deadline that runs
from the challenge is the service's own: it is counted on the service's
clock from the first time the challenge was issued, through the write to
disk, and no retry or repeated part extends it.

A worker writes the header to disk before it posts the first part, and
keeps every event until the service names that header's own tuple. With
the `applied` of a settlement, or of a cursor read after a lost answer or
a restart on either side:

- exactly the header's `seq`, digest and `cursor`: the snapshot is
  settled. The worker may forget its events through `cursor`, and no
  others.
- exactly the `applied` the header named: nothing was settled. The worker
  forgets nothing, and sends again or asks for a new challenge.
- anything else: the worker forgets nothing and starts from a new
  challenge and the `applied` it was just given.

`Header.Outcome` and `Settlement.Check` are that reading. The `applied`
tuple belongs to the worker, not to its certificate: it holds across a
renewal, while a snapshot signed under the old certificate is not taken
again after it.

The service matches an event to what it holds by the whole identity:
team, session, generation, kind, class, epoch and source. An event that
arrives twice has one effect. A refusal or an end of one generation frees
nothing of another, and a lease a worker reports as seen counts only when
the service finds that very lease, issued to that team at that epoch with
this worker named in it.

## Catching up on events

A worker that was out of reach may hold more events than fit in one
snapshot beside what it holds. It then sends the oldest ahead, in batches,
and the service stages them. A batch travels exactly as a snapshot does,
in parts with proofs, with these differences in the header:

| Field | In a batch |
| --- | --- |
| `op` | `stage` |
| `challenge` | One the worker asked for with `for` `stage`. Each batch has its own |
| `staged` | The chain the batch follows. Zero and empty for the first batch after `applied` |
| `seq` | 0: a batch is no snapshot |
| `cursor` | The number of the batch's last event |

Its bytes are `{"v":1,"events":[...]}`: every event after the chain's
last, or after `applied.cursor` when there is no chain, through `cursor`,
at least one. A worker cuts batches between events, never inside one.
`Pack` returns the longest run one batch holds.

Once the service has written a batch to disk, the chain it holds ends at
the batch's `cursor` and is named by the batch's digest. That digest
covers the header's `staged`, the chain before it, so one digest names
the whole chain and a proof never lists the batches. The service answers
the last part as it does a snapshot's, with `applied` unchanged and the
new `staged`.

Before it stages a batch the service refuses a header under another
enrolment, one that names another `applied` than the one held, one that
follows a chain other than the one held, and one captured under another
challenge than the one in force. A batch that is exactly the one the
chain ends with is answered as before and staged once. A batch with no
chain is taken whatever chain the service holds, which it then drops: the
worker has started again from the first event after `applied`.
`Header.AgainstChain` makes these checks.

A staged chain is an upload that can go on, and nothing more:

- It frees no place, clears no holding, counts no lease as seen and makes
  no worker fit for placement. A worker forgets no event because of it.
- The snapshot that follows it names the chain in `staged` and carries
  the events after it. The service settles the chain's events, the
  snapshot's and the snapshot itself in one write, or none of them.
- A chain belongs to the `applied` it followed and to the enrolment that
  signed it. After a snapshot is applied, or the certificate is renewed,
  the chain before it is not a chain: the worker stages again from the
  first event after `applied`.
- The deadline of a snapshot runs from the snapshot's own challenge. Time
  spent staging earns none.

With the answer to a batch, or to a cursor read after a lost one, a
worker whose batch is what the chain ends with sends the next. One whose
chain is still the one the batch followed sends the batch again. Any
other worker starts again from the first event after `applied`.
`Header.StageOutcome` is that reading.

How much a worker's journal and a service's staging area must hold, and
how fast a chain must drain against the events still arriving, are
measured where they run. This package fixes no capacity. An event that no
batch holds, and a snapshot whose holdings alone exceed 32 parts, are
refused, never cut short.
