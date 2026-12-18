// Package workercheck holds what a worker checks before it answers a
// controller: who the controller is, which team it speaks for, whether a
// create was granted, and which sessions a call may reach. It also holds
// the fence that freezes one team when its controller goes silent, and the
// per-team rate limits. Nothing here starts a VM or opens a connection.
package workercheck

import (
	"errors"
	"time"
)

// The kinds of signed document a worker reads.
const (
	KindTeamCertificate = "team-certificate"
	KindServeOrder      = "serve-order"
	KindDenyList        = "deny-list"
	KindPlacementGrant  = "placement-grant"
	KindMachineOrder    = "machine-order"
	KindCreateStatement = "lease-create"
)

// ClockSkew is allowed at both ends of a document's validity.
const ClockSkew = 30 * time.Second

// Longest lives of the documents that have one.
const (
	CertificateLife = 24 * time.Hour
	GrantLife       = 60 * time.Second
)

// TeamCertificate says the controller named Controller, showing HostKey,
// speaks for Team in Cell at Epoch.
type TeamCertificate struct {
	Cell       string    `json:"cell"`
	Team       string    `json:"team"`
	Controller string    `json:"controller"`
	HostKey    []byte    `json:"host_key"`
	Epoch      uint64    `json:"epoch"`
	IssuedAt   time.Time `json:"issued_at"`
	NotAfter   time.Time `json:"not_after"`
}

// ServeOrder tells Worker to serve Team from Epoch on. The order with the
// highest Seq for a team replaces the others.
type ServeOrder struct {
	Cell    string `json:"cell"`
	Worker  string `json:"worker"`
	Team    string `json:"team"`
	Address string `json:"address"`
	Epoch   uint64 `json:"epoch"`
	Seq     uint64 `json:"seq"`
}

// DenyList names what is no longer trusted. The list with the highest
// Serial replaces the others.
type DenyList struct {
	Cell        string   `json:"cell"`
	Serial      uint64   `json:"serial"`
	Controllers []string `json:"controllers"`
	Machines    []string `json:"machines"`
	Teams       []string `json:"teams"`
}

// Shape is the size of one VM. In a limit, zero means no limit.
type Shape struct {
	VCPUs       int64 `json:"vcpus"`
	MemoryBytes int64 `json:"memory_bytes"`
	DiskBytes   int64 `json:"disk_bytes"`
}

// PlacementGrant allows one create of Generation of Session for Team at
// Epoch on Worker, started by CreateBy.
type PlacementGrant struct {
	ID         string    `json:"id"`
	Cell       string    `json:"cell"`
	Worker     string    `json:"worker"`
	Team       string    `json:"team"`
	Epoch      uint64    `json:"epoch"`
	Session    string    `json:"session"`
	Generation uint64    `json:"generation"`
	Kind       string    `json:"kind"`
	Class      string    `json:"class"`
	Shape      Shape     `json:"shape"`
	IssuedAt   time.Time `json:"issued_at"`
	CreateBy   time.Time `json:"create_by"`
}

// CreateStatement is a controller's own signed word, under its host key,
// that it creates Generation of Session on Worker under the serve order
// numbered OrderSeq. It stands in for a placement grant only on a worker
// set to take it.
type CreateStatement struct {
	ID         string    `json:"id"`
	Cell       string    `json:"cell"`
	Worker     string    `json:"worker"`
	Team       string    `json:"team"`
	Epoch      uint64    `json:"epoch"`
	OrderSeq   uint64    `json:"order_seq"`
	Session    string    `json:"session"`
	Generation uint64    `json:"generation"`
	Kind       string    `json:"kind"`
	Class      string    `json:"class"`
	Shape      Shape     `json:"shape"`
	IssuedAt   time.Time `json:"issued_at"`
	CreateBy   time.Time `json:"create_by"`
}

// The orders a machine takes.
const (
	OrderDrain      = "drain"
	OrderPatch      = "patch"
	OrderRemoveTeam = "remove-team"
)

// MachineOrder is one order to Worker. Team is set for OrderRemoveTeam.
type MachineOrder struct {
	ID       string    `json:"id"`
	Cell     string    `json:"cell"`
	Worker   string    `json:"worker"`
	Order    string    `json:"order"`
	Team     string    `json:"team,omitempty"`
	IssuedAt time.Time `json:"issued_at"`
	NotAfter time.Time `json:"not_after"`
}

// Refusals. Each is wrapped with detail; test with errors.Is.
var (
	ErrDocument      = errors.New("the signed document does not verify")
	ErrScope         = errors.New("the document is for another cell or machine")
	ErrHostKey       = errors.New("the certificate is for another host key")
	ErrNotYetValid   = errors.New("the document is not yet valid")
	ErrExpired       = errors.New("the document expired")
	ErrDenied        = errors.New("denied by the operator")
	ErrStaleEpoch    = errors.New("the epoch is not the team's current one")
	ErrNotServed     = errors.New("this machine has no order to serve the team")
	ErrNotFleetLink  = errors.New("taken only on the fleet link")
	ErrStale         = errors.New("a newer document is already held")
	ErrLinkClosed    = errors.New("the link is closed")
	ErrOtherTeam     = errors.New("the grant is for another team")
	ErrOverLimits    = errors.New("the shape is over the team's limits")
	ErrGrantUsed     = errors.New("the grant was already used")
	ErrGeneration    = errors.New("the session already has this generation or a later one")
	ErrNoSuchSession = errors.New("no such session")
	ErrNoStatements  = errors.New("this machine takes a create only with a placement grant")
)
