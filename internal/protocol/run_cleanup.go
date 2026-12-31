package protocol

import "time"

const (
	// Only servers advertising session-cleanup can accept a removal.
	MethodRunCleanupDelete       = "run.cleanup.delete"
	FeatureSessionCleanupPreview = "session-cleanup-preview"
	MethodRunCleanupList         = "run.cleanup.list"
	MethodRunCleanupEstimate     = "run.cleanup.estimate"
)

type RunCleanupSession struct {
	ID         string    `json:"id"`
	Title      string    `json:"title"`
	LastUsed   time.Time `json:"last_used"`
	HeldReason string    `json:"held_reason,omitempty"`
}

type RunCleanupList struct {
	Revision string              `json:"revision"`
	Sessions []RunCleanupSession `json:"sessions"`
}

type RunCleanupEstimateParams struct {
	Revision    string   `json:"revision"`
	IDs         []string `json:"ids,omitempty"`
	TargetBytes int64    `json:"target_bytes,omitempty"`
}

type RunCleanupEstimate struct {
	IDs              []string `json:"ids"`
	ReclaimableBytes int64    `json:"reclaimable_bytes"`
}
