# The fleet link

A fleet service admits machines to a pool of workers and tells each when to
stop taking work. Package `fleet/v1` holds what the two say to each other.
The worker dials the service, never the other way. In these pages, the
local fleet is the service in `internal/localfleet`. Its host link
authenticates the worker independently of the join token.

## The connection

HTTPS with TLS 1.3. The worker is given the service's URL,
`https://host[:port]`, and a pin: `sha256:` and the unpadded base64url
SHA-256 of the DER SubjectPublicKeyInfo of the service's own certificate.

- The worker accepts a connection only when the first certificate the
  service presents has the pinned key. It consults no certificate
  authority and no name, and checks the pin before it writes a request.
- It follows no redirect and uses no proxy.
- Join and report use JSON `POST` requests and JSON replies. A request is at most
  65536 bytes and a reply at most 1048576.
- Bytes travel as unpadded base64url, a SHA-256 as lowercase hex, and a
  time as UTC to the second, `2027-01-15T08:00:00Z`.

Join and report errors use `{"error":<code>,"reason":<text>}`. For reports:

| Status | `error` | The worker |
| --- | --- | --- |
| 400 | `malformed` | Shows the reason and resumes the reporting loop |
| 403 | `denied` | Shows the reason and waits 5 minutes, or 15 seconds over the host link |
| 409 | `conflict` | Reports again with its next sequence number |
| 503 | `retry` | Resumes normal reporting |

## Signed documents

The following [signed documents](signed-documents.md) use the same envelope,
size limits and reading order. The operator's root certifies service keys.
Workers sign their own joins and reports.

| Kind | Signed by | Payload, in order |
| --- | --- | --- |
| `key-certificate` | The root | `version`, `operator`, `purpose`, `cell_id`, `seq`, `public_key`, `issued_at`, `not_after` |
| `floor` | The root | `version`, `operator`, `purpose`, `cell_id`, `min_seq` |
| `machine-certificate` | An identity key | `version`, `operator`, `cell_id`, `worker_id`, `public_key`, `classes`, `issued_at`, `not_after` |
| `deny-list` | An identity key | `version`, `operator`, `cell_id`, `seq`, `issued_at`, `controllers`, `workers`, `teams` |
| `machine-order`, `action` `drain` | A placement key | `version`, `operator`, `cell_id`, `worker_id`, `order_id`, `action`, `issued_at`, `not_after`, `deadline` |
| `machine-order`, `action` `remove-team` | A placement key | `version`, `operator`, `cell_id`, `worker_id`, `order_id`, `action`, `team_id`, `epoch`, `withdrawal_seq`, `issued_at`, `not_after` |
| `machine-order`, `action` `retire-held-vm` | A placement key | `version`, `operator`, `cell_id`, `worker_id`, `order_id`, `action`, `team_id`, `epoch`, `withdrawal_seq`, `session`, `generation`, `create_id`, `admission_epoch`, `current_controller`, `actor`, `issued_at`, `not_after` |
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

For a new document, check the certified key against the root, its
validity window (30 seconds of clock tolerance), purpose floor, operator
and, except for `limits`, cell. Reject out-of-scope key certificates on
join or reload. A report reply with an out-of-scope certificate or floor
cannot be acknowledged. Stored floors retain a minimum sequence per
purpose. Reload checks the purpose.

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
  supplier's signature over those bytes. On EC2, `AWSIdentity` decodes
  the base64 signature at `/latest/dynamic/instance-identity/signature`.
  The join test uses RSA PKCS #1 v1.5 with SHA-256. Encode the document
  and decoded signature in unpadded base64url for the request.
- `proof` is a `worker-join` signed with the worker's key. Its
  `credential_sha256` is the SHA-256 of the token's bytes or of the
  document's bytes. It shows that whoever presents the credential holds
  the key. A proof alone admits nothing. The local fleet token is a
  placeholder.

The answer:

```json
{"worker_id":"<id>","operator_anchor":"<root key>","key_certificates":["<key-certificate>"],"machine_certificate":"<machine-certificate>","settings":{"profile":"shared","targets":["192.0.2.10:8443"],"max_rtt_us":3000,"build_sha256":"<hex>","min_microcode":{"GenuineIntel-6-143-8":721421827}}}
```

`worker_id` is 1 to 63 of `a-z 0-9 -` and starts with a letter or digit.
The worker keeps the root key and
refuses the answer unless the machine certificate is signed by a certified
identity key, names `worker_id` and the worker's own key, and passes the
time check with 30 seconds of tolerance. The certificate's operator and cell are the
worker's.

`settings` are what this one worker tests itself against. They are not
signed and are trusted as far as the pinned connection:

| Field | Meaning |
| --- | --- |
| `profile` | What the machine is for: `shared`, `control` or `own`. A worker that does not know the value applies every host check |
| `targets` | The `host:port` addresses the worker must be near, at most 8 |
| `max_rtt_us` | Round-trip limit in microseconds. Zero or a value above 3000 selects 3000. No limit under `own` |
| `build_sha256` | The SHA-256 of the binary the worker must be running |
| `min_microcode` | Minimum revision per `<vendor>-<family>-<model>-<stepping>`. An unlisted CPU fails the check, which `own` does not enforce |
| `release` | Under `own`, the release tag for `build_sha256`, omitted for unreleased builds. Automatic installation depends on local update policy and manifest checks |
| `browser_image` | Under `own`: the image the sessions' headless browsers run from. Left out where it is the one the worker's build names |
| `session_image` | Session base image. Under `own`, preparation can keep the worker in `testing` with reason `session_image` after local checks pass |

Under `own` the machine works for one team that owns it. Such a worker
holds a round trip to no limit, and `targets` may be empty.

## The report

`POST /v1/worker/report`

```json
{"worker_id":"<id>","report":"<worker-report>"}
```

The outer `worker_id` names the key for verifying the report. The local
fleet uses the authenticated connection key and checks both IDs against
the connection. The payload, in order:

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
| `max_rtt_us` | Worst target's upper median, rounded up to microseconds. The reference worker sends zero when unmeasured or draining |
| `build_sha256` | The SHA-256 of the running binary |
| `vms` | Number of session VMs |
| `order_id` | The drain order being served, or empty |
| `ack_seq` | The `seq` of the last report whose whole reply the worker checked, applied and wrote to disk. 0 before the first |
| `stale_limits` | Sorted, unique team IDs under stale limits. Omitted when empty. Without overflow, an omitted list means no stale teams. Independent of state |
| `stale_limits_overflow` | `true` when teams were dropped for size, even if none fit. Otherwise omitted. A partial list never clears the last complete list |

Report at startup and every 15 seconds even if nothing changes. Reassess
after each report. Report a new drain or a change of state, reason or
order ID immediately. After a denial, wait the full denial interval above
even if the state changes.

| State | Meaning |
| --- | --- |
| `testing` | Checks are pending, or checks passed but the session image is still being prepared (`session_image`) |
| `ready` | Every check passed |
| `refused` | A check failed; `reason` names the first |
| `draining` | No new VM. `sessions_active` while sessions remain or the mark or count is uncertain. `receipt_missing` if empty without release evidence |
| `drained` | Draining, holds none, and can show that |

A report carries a code and numbers, never an address, a path or an
error's text. The codes for `refused`: `hyperthreading`,
`nested-virtualization`, `page-merging`, `swap`, `mitigations`,
`microcode`, `disk-encryption`, `kvm`, `clock`, `build`, `controller_rtt`
(a target exceeds the enforced limit) and `controller_unreachable`
(a failed sample, more than eight targets or no target outside `own`).

For each target, sort 60 TCP connection times and take the 31st. The
worst target counts.

The local fleet requires a `ready` report at most 45 seconds old, the
expected build, an assigned machine and a working link. It records the
report before sending the HTTP response. It relies on the worker for
host checks.

### The reply

```json
{"orders":["<machine-order>"],"documents":[{"kind":"key-certificate","envelope":"<key-certificate>"}],"machine_certificate":"<machine-certificate>"}
```

Every member is optional. A worker under the `own` profile also takes
`settings`, in the form the join has them: they replace the ones it holds,
and must name the profile `own` too. Otherwise the worker refuses the
settings and withholds acknowledgement. Other changes can still apply.

- `documents` are `key-certificate`, `floor`, `deny-list`, `settings`,
  `serve-order` and `limits`. The kind beside each envelope lets the
  worker pick the key to check it with before it parses anything. This
  package does not define the payload of `settings`, `limits` or
  `serve-order`: a worker checks `settings` and `limits` under the
  `limits` keys in force. Check `serve-order` under the identity keys.
  It assigns a team or withdraws it. Withdrawal blocks new creates but
  leaves existing VMs in place.
- `machine_certificate` renews the worker's certificate. The local fleet
  uses a 24-hour lifetime and normally renews from 12 hours.
- `orders` are machine orders for this worker.

Process optional top-level `settings` first. Regardless of the order in
`documents`, apply key certificates and floors before the deny list,
then signed settings, serve orders and limits. Process the machine
certificate next and orders last.

The local fleet sends current documents with every report reply. Advance
`ack_seq` only after checking and applying the entire reply. Lost or
truncated replies and unreadable or unverifiable documents prevent
acknowledgement.

The reference worker processes `remove-team` and `retire-held-vm` orders
in reply order. It defers both kinds for all teams if it cannot apply
the settings, documents or machine certificate. It also defers them if
any order in the reply fails the initial signature, format, destination
or order ID checks.

If a handler refuses a bound order, the worker skips later orders for
that team and continues with other teams. If the context is canceled
or its deadline passes, the worker skips all remaining team orders.
It does the same if it cannot record an order ID or apply a drain.
Deferring team orders does not defer drains. Any failure withholds
acknowledgement of the whole reply.

## Drain

A `machine-order` with `action` `drain` tells one worker to take no new VM.
The worker refuses an order that is not signed by a certified placement
key, is not for its operator, cell and id, has no `order_id`, has a
`deadline` before its `not_after`, or is first applied outside the
`issued_at` to `not_after` window with 30 seconds of tolerance.

`deadline` is the requested stop time for remaining work. The report
loop records it but does not stop VMs on a timer.

The worker writes the drain to disk, with the order's id and deadline,
before acknowledgement and reassesses immediately. It can report
`drained` directly. A later report or restart does not cancel the mark.
Repeating that order still requires a trusted signature but skips the
order's time window. While the drain stands, the worker refuses a second
drain with another order ID.

The worker reports `drained` when it holds no VM and can show that every
VM it held was released by its controller; an empty machine alone is not
that. Reporting `drained` does not itself remove the machine from the pool.

### Removing a team

A `machine-order` with `action` `remove-team` tells one worker to drop a
team after its assignment was withdrawn at `epoch` and `withdrawal_seq`
and no team VM remains. Later reassignment is possible. The order has
no `deadline`. The worker reads `action`
only once a placement key's signature on the order held, then reads the
payload that action has, and refuses one that is not for its operator,
cell and id, or that lacks `order_id`, `team_id`, a positive `epoch` or
`withdrawal_seq`, or an `issued_at` before its `not_after`.

Apply a removal for the first time only within its `issued_at` to
`not_after` window, allowing 30 seconds of clock tolerance. Repeating
an authenticated, completed removal changes nothing.

### Retiring a held VM

The reference worker also recognizes `retire-held-vm`. This order names
one held VM by team, session, generation and create ID after withdrawal
of the team at a higher epoch. The worker refuses it without a configured
`RetireHeldVM` handler. It binds the order ID before passing the order
to the handler. See `internal/fleetlink/retire.go`.

### Order ids

An `order_id` names one signed order for as long as the worker is in the
fleet, whatever its `action`. Before an order does anything, the worker
writes its id to disk with the SHA-256 of the signed order as it was sent.
The binding survives restarts. Signature checks still apply. A different
signed order under the same ID is refused and prevents acknowledgement.

## Vectors

`fleet/v1/testdata/vectors.json` holds example messages and documents,
made at a fixed time from four Ed25519 keys whose seeds are in the file:
`root` (32 bytes of `0x01`), `identity` (`0x02`), `placement` (`0x03`) and
`worker` (`0x07`). `contexts` gives the bytes signed before each kind's
payload, in hex. The vectors check encoding and signatures.
