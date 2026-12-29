// Package resourcesv1 defines a worker's on-demand resource observations.
// The worker signs its subscription and a digest of each observation.
// The service decides who may request one. See docs/resources.md.
package resourcesv1

import (
	"encoding/json"

	"github.com/cloudfield-ai/cloudfield/wire/signed"
)

const (
	Version             = 1
	DemandPath          = "/v1/worker/resource-demand"
	SamplePath          = "/v1/worker/resource-sample"
	MaxSubscribeRequest = 64 << 10
	MaxDemandLine       = 8192
	MaxSampleRequest    = 1 << 20
	CPUWindowMS         = 60000
)

type SubscribeRequest struct {
	WorkerID string `json:"worker_id"`
	Proof    string `json:"proof"`
}

type SubscribeProof struct {
	Version           int         `json:"version"`
	Operator          string      `json:"operator"`
	CellID            string      `json:"cell_id"`
	WorkerID          string      `json:"worker_id"`
	CertificateSHA256 string      `json:"certificate_sha256"`
	SubscriptionID    string      `json:"subscription_id"`
	IssuedAt          signed.Time `json:"issued_at"`
}

// Demand names one observation. Overlapping viewers share a demand ID,
// while each observation gets its own challenge.
type Demand struct {
	Version        int         `json:"version"`
	WorkerID       string      `json:"worker_id"`
	SubscriptionID string      `json:"subscription_id"`
	DemandID       string      `json:"demand_id"`
	Challenge      string      `json:"challenge"`
	IssuedAt       signed.Time `json:"issued_at"`
	NotAfter       signed.Time `json:"not_after"`
}

type SampleRequest struct {
	WorkerID string `json:"worker_id"`
	Proof    string `json:"proof"`
	// SampleSHA256 covers these exact bytes, before decoding Sample.
	Sample json.RawMessage `json:"sample"`
}

type SampleProof struct {
	Version           int         `json:"version"`
	Operator          string      `json:"operator"`
	CellID            string      `json:"cell_id"`
	WorkerID          string      `json:"worker_id"`
	CertificateSHA256 string      `json:"certificate_sha256"`
	SubscriptionID    string      `json:"subscription_id"`
	DemandID          string      `json:"demand_id"`
	Challenge         string      `json:"challenge"`
	SampleSHA256      string      `json:"sample_sha256"`
	IssuedAt          signed.Time `json:"issued_at"`
}

type Sample struct {
	Version     int         `json:"version"`
	WorkerID    string      `json:"worker_id"`
	SampledAt   signed.Time `json:"sampled_at"`
	CPUWindowMS int         `json:"cpu_window_ms"`
	Machine     Amount      `json:"machine"`
	Reserve     Amount      `json:"reserve"`
	Free        Amount      `json:"free"`
	Teams       []Team      `json:"teams"`
}

type Team struct {
	TeamID string `json:"team_id"`
	// Slice includes its VMs. Do not add their use to it.
	Slice Amount `json:"slice"`
	VMs   []VM   `json:"vms"`
}

type VM struct {
	VMID    string  `json:"vm_id"`
	State   string  `json:"state"`
	Helpers *uint64 `json:"helpers,omitempty"`
	Use     Amount  `json:"use"`
}

// Amount omits missing readings. A pointer to zero means a measured zero.
type Amount struct {
	CPUMillicores *uint64 `json:"cpu_millicores,omitempty"`
	MemoryBytes   *uint64 `json:"memory_bytes,omitempty"`
	DiskBytes     *uint64 `json:"disk_bytes,omitempty"`
}
