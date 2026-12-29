package events

import (
	"encoding/json"
	"slices"

	"github.com/cloudfield-ai/cloudfield/internal/domain"
)

// TypeRunOverlap reports the conflict radar's current view for one run:
// which other active runs are touching the same files. It is a warning
// signal - no consumer may block, queue, or lock on it.
const TypeRunOverlap Type = "run.overlap"

// OverlapSampleFiles is the most shared paths a run.overlap event or a
// run.overlaps answer names per peer. The count beside them is exact.
const OverlapSampleFiles = 3

// OverlapPeer is one other run touching files the envelope's run also
// touches: the first OverlapSampleFiles shared paths in path order, and how
// many there are.
type OverlapPeer struct {
	RunID     domain.RunID `json:"run_id"`
	Files     []string     `json:"files"`
	FileCount int          `json:"file_count,omitempty"`
}

// OverlapPayload is the envelope run's whole overlap set at the moment it
// changed. An empty With means the run's overlaps cleared - the other run
// finished, or one of them reverted the shared file. FileCount is the
// number of distinct files the run shares with its peers, absent from a
// set scoped to a reader who cannot reach all of them.
type OverlapPayload struct {
	With      []OverlapPeer `json:"with,omitempty"`
	FileCount int           `json:"file_count,omitempty"`
}

func (OverlapPayload) EventType() Type { return TypeRunOverlap }

// UnmarshalJSON reads an event stored before file counts, which lists every
// shared path of every peer, as the summary stored since. What a reader of
// the log is handed is then bounded whenever the event was written.
func (p *OverlapPayload) UnmarshalJSON(data []byte) error {
	type stored OverlapPayload
	var s stored
	if err := json.Unmarshal(data, &s); err != nil {
		return err
	}
	*p = OverlapPayload(s)
	if p.FileCount != 0 || slices.ContainsFunc(p.With, func(peer OverlapPeer) bool { return peer.FileCount != 0 }) {
		return nil
	}
	shared := make(map[string]struct{})
	for i := range p.With {
		peer := &p.With[i]
		for _, f := range peer.Files {
			shared[f] = struct{}{}
		}
		peer.FileCount = len(peer.Files)
		peer.Files = slices.Clone(peer.Files[:min(len(peer.Files), OverlapSampleFiles)])
	}
	p.FileCount = len(shared)
	return nil
}

// ScopedTo leaves out the peers a reader cannot fully reach, so they still
// get the set's other changes, an emptied set included. The distinct count
// covers every peer, so with one left out it is no longer known and is
// left out too: the kept peers' own counts stay exact.
func (p OverlapPayload) ScopedTo(reaches func(domain.RunID) bool) Payload {
	kept := OverlapPayload{FileCount: p.FileCount}
	for _, peer := range p.With {
		if reaches(peer.RunID) {
			kept.With = append(kept.With, peer)
		}
	}
	if len(kept.With) < len(p.With) {
		kept.FileCount = 0
	}
	return kept
}

func init() { registerPayload[OverlapPayload](TypeRunOverlap) }
