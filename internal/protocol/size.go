package protocol

// MethodRunSizeRequest asks, as a person who may steer a session, to
// restart the session's sandbox at another size. Its result is a
// RunSizeSetResult.
const MethodRunSizeRequest = "run.size.request"

// FeatureSessionSizes marks a server started with session-sizes, which
// answers run.size.request.
const FeatureSessionSizes = "session-sizes"

// RunSizeRequestParams are the params of run.size.request.
type RunSizeRequestParams struct {
	RunID  string `json:"run_id"`
	Size   string `json:"size"`
	Reason string `json:"reason"`
}
