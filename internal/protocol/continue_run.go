package protocol

const (
	// FeatureContinueRun is advertised by a server whose run.launch takes
	// continue_run_id and that answers run.continue.brief.
	FeatureContinueRun = "continue-run"
	// MethodRunContinueBrief answers the task a session continuing run_id in
	// another agent starts with, built from what the server stored.
	MethodRunContinueBrief = "run.continue.brief"
)

type RunContinueBriefResult struct {
	Task string `json:"task"`
}
