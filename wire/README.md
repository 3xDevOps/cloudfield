# Cloudfield wire protocols

This Go module, `github.com/cloudfield-ai/cloudfield/wire`, holds the protocols a
Cloudfield controller and its workers speak, so that either side can be
written without the other's code. A controller is the Cloudfield server that
people use. A worker is a machine that runs VMs for it.

The module is under the licence of the repository around it. It imports
nothing from that repository, and `module_test.go` fails when it does, or
when it gains a dependency outside the list in that file.

| Package | What it is | Described in |
| --- | --- | --- |
| `signed` | The envelope every signed document travels in | [docs/signed-documents.md](docs/signed-documents.md) |
| `limits/v1` | The limits one team shares | [docs/limits.md](docs/limits.md) |
| `placement/v1` | The placement grant, which lets a worker create one thing, and the placement lease and create statement that stand in for it | [docs/signed-documents.md](docs/signed-documents.md#the-placement-grant) |
| `usage/v1` | A worker's signed state interval for one session attempt | [docs/signed-documents.md](docs/signed-documents.md#the-usage-record) |
| `delivery/v1` | The part of a reservation a worker delivered to one session | [docs/signed-documents.md](docs/signed-documents.md#the-delivery-record) |
| `inventory/v1` | What a worker tells its fleet service it holds | [docs/worker-inventory.md](docs/worker-inventory.md) |
| `link/v1` | The link a worker keeps to its controller | [docs/worker-link.md](docs/worker-link.md) |
| `worker/v1` | The calls that make and end a VM on a worker, and run processes in it | [docs/worker-link.md](docs/worker-link.md#vms), [docs/guest-calls.md](docs/guest-calls.md) |
| `fleet/v1` | What a worker and the fleet service that admits it say to each other | [docs/fleet.md](docs/fleet.md) |
| `admission/v1` | The signed snapshot a controller reads of the workers that serve its team | [docs/controller-snapshot.md](docs/controller-snapshot.md) |
| `resources/v1` | On-demand observations from a worker | [docs/resources.md](docs/resources.md) |
| `helper/v1` | The calls the reference worker makes to the helper in a VM to run a program | [docs/helper-calls.md](docs/helper-calls.md) |
| `strict` | The check that refuses a message with an unknown field | [Rules for every protocol](#rules-for-every-protocol) |
| `conformance` | The tests a worker passes | [Testing a worker](#testing-a-worker) |

## Rules for every protocol

- A receiver refuses a request that carries a field or an enum value it does
  not know: every request field decides what the receiver does. `strict.Check`
  is that check. A caller skips reply fields it does not know.
- The messages of `link/v1` and `helper/v1` are the exception. They were in
  use before this module, and a reader skips a field it does not know.
- No field name or number is used twice, in a message or after a field is
  removed.
- Each side says the newest version it speaks and the oldest it accepts. A
  release accepts the version before its own.
- A signed document is refused when it carries a field its reader does not
  know.

## Vectors

Each package pins bytes that another implementation must read and write the
same:

- `usage/v1/testdata/record.json` holds a record, its envelope and the envelope's
  SHA-256. The test key has a seed of 32 bytes of `0x01`.
- `delivery/v1/testdata/record.json` pins the payload for a helper with
  749,999,999 nanoseconds of execution in a one-second window.
- `resources/v1/testdata/vectors.json` pins the subscription, demand line,
  exact sample bytes and signed request.
- `worker/v1/testdata/vectors.json`: every message as JSON and as its
  encoding.
- `link/v1/link_test.go`: every message and its encoding.
- `limits/v1/testdata/vectors.json`: the four ceilings and a hold, signed
  with the Ed25519 key whose seed is 32 bytes of `0x01`.
- `fleet/v1/testdata/vectors.json`: every message, and every signed
  document with the seed of the key that signed it.
- `admission/v1/testdata/snapshot.json` holds three controller snapshots:
  each payload, its envelope and the envelope's SHA-256. The identity key
  has a seed of 32 bytes of `0x01`.
- `placement/v1/testdata/lease.json` holds two leases and a create statement
  under a lease and under a serve order: each payload, its envelope and the
  envelope's SHA-256. The placement key has a seed of 32 bytes of `0x01`
  and the controller's key one of 32 bytes of `0x02`.
- `inventory/v1/testdata/vectors.json`: each signed payload, its envelope and
  the envelope's SHA-256. The worker's key has a seed of 32 bytes of `0x03`.
  `snapshot.json` and `batch.json` beside it are the bytes of a snapshot and
  of a batch of events, and the tests pin the digests of their headers.
- `signed/signed_test.go` and `placement/v1/grant_test.go`: an envelope and
  a grant signed with the Ed25519 key whose seed is 32 bytes of `0x01`.

## Testing a worker

`conformance.Run` takes a worker as a controller reaches it and runs every
case against it:

```go
conformance.Run(t, conformance.Peer{
	Conn:  func(t testing.TB) grpc.ClientConnInterface { /* wait for the link */ },
	Cut:   func(t testing.TB) { /* drop the link */ },
	Image: "registry.example/tools/base@sha256:<64 hex digits>",
	Team:  "tlocal",
	Key:   placementKey, // the worker trusts its public half
	Worker: "host1", Controller: "srv1", Epoch: 2,
})
```

The image needs `/bin/sh`, `cat` and `sleep`.

## Generated code

`*.pb.go` is generated from the `.proto` beside it by buf v1.75.0 with
protoc-gen-go v1.36.11 and protoc-gen-go-grpc v1.6.2. `make proto` at the
repository root regenerates it, and `make test-wire` there runs this
module's tests.
