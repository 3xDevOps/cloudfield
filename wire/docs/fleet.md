# The fleet link

A fleet service admits machines to a pool of workers and tells each when to
stop taking work. Package `fleet/v1` holds what the two say to each other.
The worker dials the service, never the other way.

## The connection

HTTPS with TLS 1.3. The worker is given the service's URL,
`https://host[:port]`, and a pin: `sha256:` and the unpadded base64url
SHA-256 of the DER SubjectPublicKeyInfo of the service's own certificate.

- The worker accepts a connection only when the first certificate the
  service presents has the pinned key. It consults no certificate
  authority and no name, and checks the pin before it writes a request.
- It follows no redirect and uses no proxy.
- Every call is a `POST` of JSON, answered with JSON. A request is at most
  65536 bytes and a reply at most 1048576.
- Bytes travel as unpadded base64url, a SHA-256 as lowercase hex, and a
  time as UTC to the second, `2027-01-15T08:00:00Z`.

Any answer but 200 has the body `{"error":<code>,"reason":<text>}`:

| Status | `error` | The worker |
| --- | --- | --- |
| 400 | `malformed` | Shows the reason |
| 403 | `denied` | Shows the reason and reports again after 5 minutes |
| 409 | `conflict` | Reports again with its next sequence number |
| 503 | `retry` | Reports again at its next interval |

## Signed documents

Everything either side must be able to prove later is a
[signed document](signed-documents.md): the envelope, the size limits and
the reading order are the same here. The operator's root key certifies
keys; those keys sign the rest.

| Kind | Signed by | Payload, in order |
| --- | --- | --- |
| `key-certificate` | The root | `version`, `operator`, `purpose`, `cell_id`, `seq`, `public_key`, `issued_at`, `not_after` |
| `floor` | The root | `version`, `operator`, `purpose`, `cell_id`, `min_seq` |
| `machine-certificate` | An identity key | `version`, `operator`, `cell_id`, `worker_id`, `public_key`, `classes`, `issued_at`, `not_after` |
| `deny-list` | An identity key | `version`, `operator`, `cell_id`, `seq`, `issued_at`, `controllers`, `workers`, `teams` |
| `machine-order`, `action` `drain` | A placement key | `version`, `operator`, `cell_id`, `worker_id`, `order_id`, `action`, `issued_at`, `not_after`, `deadline` |
| `machine-order`, `action` `remove-team` | A placement key | `version`, `operator`, `cell_id`, `worker_id`, `order_id`, `action`, `team_id`, `epoch`, `withdrawal_seq`, `issued_at`, `not_after` |
| `worker-join` | The worker | `version`, `public_key`, `credential_sha256`, `issued_at` |
| `worker-report` | The worker | The [report](#the-report) |

`version` is 1. A cell is one pool of workers under one operator.
`purpose` is `identity`, `placement` or `limits`. A key certificate's `seq`
numbers the keys of one purpose in one cell, from 1; a floor revokes every
key of that purpose below `min_seq`, and never goes down. A `limits` key
serves every cell of its operator: its certificate and its floor have an
empty `cell_id`, and those of every other purpose name a cell. A deny list is the
whole of what the cell no longer trusts, and a higher `seq` replaces a
lower one. A worker refuses a list with a lower `seq` than the one it
holds, and one with the same `seq` that is not the same signed list.

A worker takes a document signed by a certified key only when the key's
certificate is signed by the root it holds, is inside its dates, is at or
above the floor for its purpose, and is for the worker's own operator
and, unless it is a `limits` key, its cell. A worker refuses a join or a
reply that carries a key certificate or floor of any other scope, and
refuses to start from stored state that holds one.

## Join

`POST /v1/worker/join`

```json
{"version":1,"public_key":"<key>","token":"<token>","proof":"<worker-join>"}
```

or, where the machine's supplier signs an identity for each instance:

```json
{"version":1,"public_key":"<key>","identity_document":"<bytes>","identity_signature":"<bytes>","proof":"<worker-join>"}
```

- `public_key` is the Ed25519 key the worker made for itself.
- Exactly one of `token` and the identity pair is present. `token` is the
  join token as the worker was given it. `identity_document` is the
  supplier's document byte for byte, and `identity_signature` the
  supplier's signature over those bytes: for an EC2 instance, the RSA
  signature (PKCS #1 v1.5 with SHA-256) that the instance metadata service
  serves at `/latest/dynamic/instance-identity/signature`, decoded from
  its base64.
- `proof` is a `worker-join` signed with the worker's key. Its
  `credential_sha256` is the SHA-256 of the token's bytes or of the
  document's bytes. It shows that whoever presents the credential holds
  the key. A proof alone admits nothing: the service checks the credential
  itself.

The answer:

```json
{"worker_id":"<id>","operator_anchor":"<root key>","key_certificates":["<key-certificate>"],"machine_certificate":"<machine-certificate>","settings":{"profile":"shared","targets":["192.0.2.10:8443"],"max_rtt_us":3000,"build_sha256":"<hex>","min_microcode":{"GenuineIntel-6-143-8":721421827}}}
```

`worker_id` is 1 to 63 of `a-z 0-9 -` and starts with a letter or digit.
The worker keeps the root key and
refuses the answer unless the machine certificate is signed by a certified
identity key, names `worker_id` and the worker's own key, and is inside
its dates. From then on the certificate's operator and cell are the
worker's.

`settings` are what this one worker tests itself against. They are not
signed and are trusted as far as the pinned connection:

| Field | Meaning |
| --- | --- |
| `profile` | What the machine is for: `shared`, `control` or `own`. A worker that does not know the value applies every host check |
| `targets` | The `host:port` addresses the worker must be near, at most 8 |
| `max_rtt_us` | The round-trip limit in microseconds. A worker never allows more than 3000, whatever this says |
| `build_sha256` | The SHA-256 of the binary the worker must be running |
| `min_microcode` | The lowest microcode revision by CPU, as `<vendor>-<family>-<model>-<stepping>`. A CPU that is not listed fails |
| `release` | Under `own`: the tag of the release `build_sha256` is the binary of, from which the worker installs it. Left out when it is of no release |
| `browser_image` | Under `own`: the image the sessions' headless browsers run from. Left out where it is the one the worker's build names |
| `session_image` | Under `own`: the image sessions start from. The worker reports `testing` with the reason `session_image` until it holds it |

Under `own` the machine works for one team that owns it. Such a worker
holds a round trip to no limit, and `targets` may be empty.

## The report

`POST /v1/worker/report`

```json
{"worker_id":"<id>","report":"<worker-report>"}
```

`worker_id` outside the signature tells the service which key to check the
report with before it reads it. The payload, in order:

| Field | Meaning |
| --- | --- |
| `version` | 1 |
| `worker_id` | The same id |
| `machine_certificate` | The worker's current certificate, whole |
| `seq` | Grows by one with every report, across restarts. The worker writes it to disk before it signs |
| `issued_at` | The worker's clock. The service allows 30 seconds |
| `state` | See below |
| `reason` | One code, or empty |
| `cores`, `memory_bytes`, `disk_bytes` | The machine |
| `max_rtt_us` | The worst target's median round trip, rounded up to the microsecond. 0 when none was measured, which is never a pass |
| `build_sha256` | The SHA-256 of the running binary |
| `vms` | How many VMs the machine holds |
| `order_id` | The drain order being served, or empty |
| `ack_seq` | The `seq` of the last report whose whole reply the worker checked, applied and wrote to disk. 0 before the first |
| `stale_limits` | The ids, sorted and each once, of the teams the worker serves under limits that are out of date. Left out when there are none. A report with neither this nor `stale_limits_overflow` clears the list before it. It changes nothing about the worker's state |
| `stale_limits_overflow` | `true` when `stale_limits` leaves out teams that did not fit the report, also when none fitted. Left out otherwise. A report with it is partial: it never clears the last complete list, with or without `stale_limits` |

A worker reports when it starts, when its state or reason changes, and
every 15 seconds.

| State | Meaning |
| --- | --- |
| `testing` | Started, checks not finished |
| `ready` | Every check passed |
| `refused` | A check failed; `reason` names the first |
| `draining` | Takes no new VM. `reason` is `sessions_active` while it holds some, and `receipt_missing` when it holds none and cannot show that its controller released each one it held |
| `drained` | Draining, holds none, and can show that |

A report carries a code and numbers, never an address, a path or an
error's text. The codes for `refused`: `hyperthreading`,
`nested-virtualization`, `page-merging`, `swap`, `mitigations`,
`microcode`, `disk-encryption`, `kvm`, `clock`, `build`, `controller_rtt`
(a target is further than the limit) and `controller_unreachable` (a
target gave no sample, or none was named).

The round trip to a target is the median of 60 TCP connections to it. The
worst target counts.

The service decides readiness again from the report, so a worker cannot
pass by ignoring its settings. Nothing is placed on a worker before a
`ready` report was answered 200.

### The reply

```json
{"orders":["<machine-order>"],"documents":[{"kind":"key-certificate","envelope":"<key-certificate>"}],"machine_certificate":"<machine-certificate>"}
```

Every member is optional. A worker under the `own` profile also takes
`settings`, in the form the join has them: they replace the ones it holds,
and must name the profile `own` too. A worker under any other profile does
not apply a reply that carries them.

- `documents` are `key-certificate`, `floor`, `deny-list`, `settings`,
  `serve-order` and `limits`. The kind beside each envelope lets the
  worker pick the key to check it with before it parses anything. This
  package does not define the payload of `settings`, `limits` or
  `serve-order`: a worker checks `settings` and `limits` under the
  `limits` keys in force, and a `serve-order`, which assigns a team to
  the worker, under the identity keys.
- `machine_certificate` renews the worker's certificate, which lasts 24
  hours and is renewed from 12.
- `orders` are machine orders for this worker.

Whatever order a reply lists them in, a worker applies key certificates
and floors first, then the deny list, settings, serve orders and limits,
then a renewed machine certificate, then orders.

The service sends what is current with every reply, and the worker applies
it again without effect. The worker raises `ack_seq` only when it has
checked and applied the whole reply: a reply that was lost, cut short, or
that holds a document the worker cannot check or does not read, is not
acknowledged.

## Drain

A `machine-order` with `action` `drain` tells one worker to take no new VM.
The worker refuses an order that is not signed by a certified placement
key, is not for its operator, cell and id, has no `order_id`, has a
`deadline` before its `not_after`, or arrives outside `issued_at` to
`not_after`.

`not_after` ends the time in which the order may start a drain. `deadline`
is when whatever the drain has not emptied is stopped.

The worker writes the drain to disk, with the order's id and deadline,
before it acknowledges the reply, and reports `draining` at once. A drain
survives a restart and is never undone by a later report. The order a
worker already serves may be sent again at any time and changes nothing.

The worker reports `drained` when it holds no VM and can show that every
VM it held was released by its controller; an empty machine alone is not
that. It removes nothing and never leaves the pool by itself: denying its certificate and removing it
are the service's, after `drained`.

### Removing a team

A `machine-order` with `action` `remove-team` tells one worker to drop a
team for good, after the team's assignment to it was withdrawn at `epoch`
and `withdrawal_seq`. It has no `deadline`. The worker reads `action`
only once a placement key's signature on the order held, then reads the
payload that action has, and refuses one that is not for its operator,
cell and id, or that lacks `order_id`, `team_id`, a positive `epoch` or
`withdrawal_seq`, or an `issued_at` before its `not_after`.

A removal is carried out only in a reply whose every document was
applied, and acknowledged with that reply. The same order sent again
after it was carried out is answered as the first time and removes
nothing more.

### Order ids

An `order_id` names one signed order for as long as the worker is in the
fleet, whatever its `action`. Before an order does anything, the worker
writes its id to disk with the SHA-256 of the signed order as it was sent.
The same signed order may come again at any time, also after a restart. A
different signed order under an id the worker has taken, a drain or a
removal, is refused and its reply is not acknowledged.

## Vectors

`fleet/v1/testdata/vectors.json` holds one of each message and document,
made at a fixed time from four Ed25519 keys whose seeds are in the file:
`root` (32 bytes of `0x01`), `identity` (`0x02`), `placement` (`0x03`) and
`worker` (`0x07`). `contexts` gives the bytes signed before each kind's
payload, in hex. An implementation that reads every document under the
right key and writes every message byte for byte speaks this version.
