package protocol

// MethodRunOverlaps lists the conflict radar's cross-run file overlaps.
// It is a View-level read: no capability, no target.
const MethodRunOverlaps = "run.overlaps"

// RunOverlapsParams are the params of run.overlaps. With none it answers
// every run's overlaps, each peer with its first shared paths and their
// count. RunID and PeerRunID together name one pair, whose answer lists
// every shared path.
type RunOverlapsParams struct {
	RunID     string `json:"run_id,omitempty"`
	PeerRunID string `json:"peer_run_id,omitempty"`
}

// OverlapPeer is one other active run touching files a run also touches,
// with the member who owns it (for member-colored attribution). Files are
// the shared paths in path order, at most events.OverlapSampleFiles of them
// unless the request named the pair; FileCount counts them all.
type OverlapPeer struct {
	RunID     string   `json:"run_id"`
	MemberID  string   `json:"member_id"`
	Files     []string `json:"files"`
	FileCount int      `json:"file_count"`
}

// Overlap is one run's whole overlap set. Every overlapping pair is
// reported from both sides, so a client can key overlaps by RunID alone.
// FileCount is the number of distinct files the run shares with the peers
// listed.
type Overlap struct {
	RunID     string        `json:"run_id"`
	FileCount int           `json:"file_count"`
	With      []OverlapPeer `json:"with"`
}

// RunOverlapsResult is the result of run.overlaps. Runs with no overlap
// are absent.
type RunOverlapsResult struct {
	Overlaps []Overlap `json:"overlaps"`
}
