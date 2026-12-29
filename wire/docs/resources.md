# Worker resource observations

The local fleet (`internal/localfleet`) has no resource routes. Receiver rules
are requirements for services that offer them. The worker initiates both
requests over the [fleet connection](fleet.md#the-connection) with the
same key pin and redirect refusal. These two routes have their own
message sizes, response codes and stream lifetime. They are opt-in and
independent of readiness reports. Observations confer no permission to
view a worker or change its policy.

Use compact JSON in the field order in [resources/v1](../resources/v1/resources.go).
Use UTC times to the second with a trailing `Z`. Reject unknown and duplicate
fields, nulls and trailing data. Encode identifiers for subscriptions,
demand periods and challenges from 32 fresh random bytes each in unpadded
base64url. Encode SHA-256 digests in lowercase hex.

## Subscribe

POST `SubscribeRequest` to `/v1/worker/resource-demand` (64 KiB maximum).
Generate a fresh subscription ID on every connection. The worker signs
`SubscribeProof` with its enrolled key as `worker-resource-subscribe`.
Both proofs here use the ordinary 8192-byte [envelope](signed-documents.md).
Hash the exact current machine certificate string for `certificate_sha256`.

Use the outer worker ID only to look up the enrolled key. Verify the
signature before decoding the proof. Match the operator, cell, certificate
digest and worker to the current enrolment. Reject a denied or removed
worker. Accept an issue time within 30 seconds of the receiver's clock.
Before returning 200, record the subscription ID once and retain it through
30 seconds after its issue time, even across restarts.

Return `application/x-ndjson` and flush the headers. Send one `Demand` plus
a newline (8192 bytes total at most) per observation. Only an authorized
viewer starts demand. Share one demand ID across overlapping viewers.
Send an immediate challenge and another every five seconds while demand
continues. Stop after 20 seconds without a valid viewer refresh. Worker
traffic never renews demand. There is no sampling while idle.

## Return one observation

POST `SampleRequest` to `/v1/worker/resource-sample` (1 MiB maximum).
Sign `SampleProof` as `worker-resource-sample`. Hash the exact bytes of
the embedded `sample` object without surrounding whitespace. Check the
proof, enrolment and digest before interpreting those bytes. Require the
same worker, subscription, demand and single-use challenge. Recheck
authorization before issuing a challenge and before accepting its answer.
Return 204 on success.

A challenge expires after at most five seconds, at demand expiry or when
the stream closes, whichever comes first. The receiver must be strictly
before `not_after` with no clock allowance. Cancel outstanding work on
disconnection or authorization loss. Reconnect after certificate rotation.

Include a team only while the worker holds a current verified assignment
with retained limits for it. An assigned team may have no VMs. A retained
VM alone never adds a team. Omit teams on the worker's latest deny list
before signing. The receiver must reject the entire sample with 403 if
any team is denied or lacks an eligible assignment.

Use `[]` for empty lists. Scope session VM IDs to their team. States are
`awake`, `paused` and `stopped`. Exclude the parent from helper counts.
Omit unavailable readings and keep measured zeros. Report CPU in millicores
over 60000 ms, omitting it until a complete window exists and resetting
the baseline on idle gaps or VM replacement. Report memory and disk
footprints in bytes. Include paused memory. A team's slice includes its
VMs. Measure the machine, reserve and free amounts separately.

Omit denied and withdrawn teams and their VMs from the team list.
Machine reserve includes the remaining resource use of teams excluded
at the time of measurement. A change in the observed team set starts
a new reserve CPU window.

Do not cache responses. Before streaming or for a failed sample request,
send an empty body and 400 for malformed data, 403 for a denied worker
or team, 409 for a stale or replayed request, 413 for oversize or 503
for unavailability. Treat a challenge withdrawn on loss of viewer access
as stale. Keep the subscription open after a sample 409. Close an active
stream on a stream error. Never send diagnostic text.

[The vectors](../resources/v1/testdata/vectors.json) use test Ed25519 seeds
of 32 repeated bytes, `0x02` for the identity key and `0x07` for the worker.
