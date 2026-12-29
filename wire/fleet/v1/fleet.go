// Package fleetv1 is version 1 of what a worker and the fleet service that
// admits it to a pool say to each other: the join, the reports and the
// signed documents the service answers with. docs/fleet.md describes it.
package fleetv1

import (
	"regexp"

	"github.com/cloudfield-ai/cloudfield/wire/signed"
)

var workerIDPattern = regexp.MustCompile(`^[a-z0-9][a-z0-9-]{0,62}$`)

// ValidWorkerID reports whether id is a worker name the join accepts.
func ValidWorkerID(id string) bool { return workerIDPattern.MatchString(id) }

// The paths a worker posts to on its fleet service.
const (
	JoinPath   = "/v1/worker/join"
	ReportPath = "/v1/worker/report"
)

// MaxRequest bounds what a worker posts and MaxReply what it reads back:
// a reply may carry several signed documents of up to 64 KiB each.
const (
	MaxRequest = 64 << 10
	MaxReply   = 1 << 20
)

// Version is the version of every message and payload here.
const Version = 1

// MaxRoundTripMicros is the furthest, as a round trip in microseconds, a
// worker may be from the machines it serves.
const MaxRoundTripMicros = 3000

// The purposes a key certificate gives a key.
const (
	PurposeIdentity  = "identity"
	PurposePlacement = "placement"
	// PurposeLimits keys sign limits and settings. They serve every cell
	// of their operator, so their certificates and floors have an empty
	// cell_id, and those of every other purpose name a cell.
	PurposeLimits = "limits"
)

// The actions of a machine order. The action decides the payload:
// MachineOrder for ActionDrain, RemoveTeamOrder for ActionRemoveTeam.
const (
	ActionDrain      = "drain"
	ActionRemoveTeam = "remove-team"
)

// The states a worker reports.
const (
	StateTesting  = "testing"
	StateReady    = "ready"
	StateRefused  = "refused"
	StateDraining = "draining"
	StateDrained  = "drained"
)

// The reasons a worker reports with StateRefused, besides the names of the
// host checks, and with StateDraining while VMs remain. A report carries a
// code and never an address or an error's text.
const (
	ReasonKVM                   = "kvm"
	ReasonClock                 = "clock"
	ReasonBuild                 = "build"
	ReasonControllerRTT         = "controller_rtt"
	ReasonControllerUnreachable = "controller_unreachable"
	ReasonSessionsActive        = "sessions_active"
	// ReasonReceiptMissing is a drain with no VM left on a worker that
	// cannot show every VM it held was released by its controller.
	ReasonReceiptMissing = "receipt_missing"
	// ReasonSessionImage is a worker under the own profile, in
	// StateTesting, that does not hold Settings.SessionImage yet.
	ReasonSessionImage = "session_image"
)

// JoinRequest presents a worker's key with one proof that the machine was
// expected: a join token, or the supplier's signed identity document for
// the instance, both as the worker received them.
type JoinRequest struct {
	Version           int    `json:"version"`
	PublicKey         string `json:"public_key"`
	Token             string `json:"token,omitempty"`
	IdentityDocument  string `json:"identity_document,omitempty"`
	IdentitySignature string `json:"identity_signature,omitempty"`
	// Proof is a worker-join signed with the key, which shows that whoever
	// presents the proof holds the key.
	Proof string `json:"proof"`
}

// WorkerJoin is the payload of a join's proof. CredentialSHA256 is the
// SHA-256, in lowercase hex, of the token's bytes or of the identity
// document's.
type WorkerJoin struct {
	Version          int         `json:"version"`
	PublicKey        string      `json:"public_key"`
	CredentialSHA256 string      `json:"credential_sha256"`
	IssuedAt         signed.Time `json:"issued_at"`
}

// JoinReply is what a joined worker keeps: its id, the operator's root
// key, the key certificates under it, its machine certificate and what its
// self-test holds it to.
type JoinReply struct {
	WorkerID           string   `json:"worker_id"`
	OperatorAnchor     string   `json:"operator_anchor"`
	KeyCertificates    []string `json:"key_certificates"`
	MachineCertificate string   `json:"machine_certificate"`
	Settings           Settings `json:"settings"`
}

// Settings are one worker's self-test parameters.
type Settings struct {
	Profile string `json:"profile"`
	// Targets are the host:port addresses the worker must be near.
	Targets []string `json:"targets"`
	// MaxRTTMicros lowers the round-trip limit below MaxRoundTripMicros.
	MaxRTTMicros int64 `json:"max_rtt_us"`
	// BuildSHA256 is the SHA-256 of the binary the worker must run, in hex.
	BuildSHA256 string `json:"build_sha256"`
	// MinMicrocode is the lowest microcode revision the worker may run,
	// by CPU as "<vendor>-<family>-<model>-<stepping>". A CPU that is not
	// listed fails.
	MinMicrocode map[string]uint32 `json:"min_microcode"`
	// Release is the tag of the release BuildSHA256 is the binary of, from
	// which a worker under the own profile installs it. It is empty when
	// the binary is of no release.
	Release string `json:"release,omitempty"`
	// BrowserImage is the image a worker under the own profile runs its
	// sessions' headless browsers from, empty for the one its build names.
	BrowserImage string `json:"browser_image,omitempty"`
	// SessionImage is the image sessions start from. A worker under the
	// own profile holds it before it reports that it is ready.
	SessionImage string `json:"session_image,omitempty"`
}

// ReportRequest carries a report beside the id that names the key it is
// signed with.
type ReportRequest struct {
	WorkerID string `json:"worker_id"`
	Report   string `json:"report"`
}

// Report is the payload of a worker-report, signed with the worker's key.
type Report struct {
	Version            int         `json:"version"`
	WorkerID           string      `json:"worker_id"`
	MachineCertificate string      `json:"machine_certificate"`
	Seq                uint64      `json:"seq"`
	IssuedAt           signed.Time `json:"issued_at"`
	State              string      `json:"state"`
	Reason             string      `json:"reason"`
	Cores              int         `json:"cores"`
	MemoryBytes        uint64      `json:"memory_bytes"`
	DiskBytes          uint64      `json:"disk_bytes"`
	MaxRTTMicros       int64       `json:"max_rtt_us"`
	BuildSHA256        string      `json:"build_sha256"`
	// VMs counts the session VMs on the machine.
	VMs int `json:"vms"`
	// OrderID is the drain order being served, and empty outside one.
	OrderID string `json:"order_id"`
	// AckSeq is the sequence of the last report whose whole reply the
	// worker checked, applied and wrote down, and 0 before the first.
	AckSeq uint64 `json:"ack_seq"`
	// StaleLimits are the ids, sorted and each once, of the teams this
	// worker serves under limits that are out of date. It is left out
	// when there are none, and changes nothing about the worker's state.
	StaleLimits []string `json:"stale_limits,omitempty"`
	// StaleLimitsOverflow is true when StaleLimits leaves out teams that
	// did not fit the report, also when none fitted. Such a report is
	// partial and never clears the last complete list.
	StaleLimitsOverflow bool `json:"stale_limits_overflow,omitempty"`
}

// ReportReply answers a report with what the service holds for the worker.
type ReportReply struct {
	// Orders are machine orders.
	Orders    []string   `json:"orders,omitempty"`
	Documents []Document `json:"documents,omitempty"`
	// MachineCertificate renews the worker's certificate.
	MachineCertificate string `json:"machine_certificate,omitempty"`
	// Settings replace the join's. Only a worker under the own profile
	// takes them, and only for that profile.
	Settings *Settings `json:"settings,omitempty"`
}

// Document is a signed document with its kind beside it, so that a reader
// picks the key to check it with before it parses the payload.
type Document struct {
	Kind     signed.Kind `json:"kind"`
	Envelope string      `json:"envelope"`
}

// ErrorBody is the body of every reply that is not 200.
type ErrorBody struct {
	Error  string `json:"error"`
	Reason string `json:"reason"`
}

// KeyCertificate is the root's statement that a key serves one purpose in
// one cell.
type KeyCertificate struct {
	Version   int         `json:"version"`
	Operator  string      `json:"operator"`
	Purpose   string      `json:"purpose"`
	CellID    string      `json:"cell_id"`
	Seq       uint64      `json:"seq"`
	PublicKey string      `json:"public_key"`
	IssuedAt  signed.Time `json:"issued_at"`
	NotAfter  signed.Time `json:"not_after"`
}

// Floor is the root's statement that keys of a purpose in a cell below
// MinSeq are revoked.
type Floor struct {
	Version  int    `json:"version"`
	Operator string `json:"operator"`
	Purpose  string `json:"purpose"`
	CellID   string `json:"cell_id"`
	MinSeq   uint64 `json:"min_seq"`
}

// MachineCertificate is an identity key's statement that a key is a worker
// of a cell.
type MachineCertificate struct {
	Version   int         `json:"version"`
	Operator  string      `json:"operator"`
	CellID    string      `json:"cell_id"`
	WorkerID  string      `json:"worker_id"`
	PublicKey string      `json:"public_key"`
	Classes   []string    `json:"classes"`
	IssuedAt  signed.Time `json:"issued_at"`
	NotAfter  signed.Time `json:"not_after"`
}

// MachineOrder is a placement key's order to one worker.
type MachineOrder struct {
	Version  int         `json:"version"`
	Operator string      `json:"operator"`
	CellID   string      `json:"cell_id"`
	WorkerID string      `json:"worker_id"`
	OrderID  string      `json:"order_id"`
	Action   string      `json:"action"`
	IssuedAt signed.Time `json:"issued_at"`
	NotAfter signed.Time `json:"not_after"`
	// Deadline is when what a drain has not emptied is stopped.
	Deadline signed.Time `json:"deadline"`
}

// RemoveTeamOrder is a placement key's order to one worker to drop a team
// for good, after the team's assignment to the worker was withdrawn at
// Epoch and WithdrawalSeq.
type RemoveTeamOrder struct {
	Version       int         `json:"version"`
	Operator      string      `json:"operator"`
	CellID        string      `json:"cell_id"`
	WorkerID      string      `json:"worker_id"`
	OrderID       string      `json:"order_id"`
	Action        string      `json:"action"`
	TeamID        string      `json:"team_id"`
	Epoch         uint64      `json:"epoch"`
	WithdrawalSeq uint64      `json:"withdrawal_seq"`
	IssuedAt      signed.Time `json:"issued_at"`
	NotAfter      signed.Time `json:"not_after"`
}

// DenyList is the whole of what a cell no longer trusts: each list
// replaces the one before it.
type DenyList struct {
	Version     int         `json:"version"`
	Operator    string      `json:"operator"`
	CellID      string      `json:"cell_id"`
	Seq         uint64      `json:"seq"`
	IssuedAt    signed.Time `json:"issued_at"`
	Controllers []string    `json:"controllers"`
	Workers     []string    `json:"workers"`
	Teams       []string    `json:"teams"`
}
