package protocol

// RunInterruptParams is run.interrupt's params. Turn, when set, is the
// turn_started_at of the turn the call stops, as run.get read it: the call
// is refused while another turn, or none, is current.
type RunInterruptParams struct {
	RunID string `json:"run_id"`
	Turn  string `json:"turn,omitempty"`
}
