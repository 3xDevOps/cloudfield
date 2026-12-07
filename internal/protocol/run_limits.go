package protocol

// MethodServerRunLimits reads the server-wide run limits, or with any field
// set changes them; changing them is admin only. A limit applies to runs
// launched afterwards, and a run's own RunLaunchParams.Limits overrides it.
const MethodServerRunLimits = "server.run_limits"

// RunLimits caps a run's container. Zero is unset: a per-run field follows
// the server limit, and a server field follows the server's automatic value.
type RunLimits struct {
	CPUs        float64 `json:"cpus,omitempty"`
	MemoryBytes int64   `json:"memory_bytes,omitempty"`
	Pids        int64   `json:"pids,omitempty"`
}

// ServerRunLimitsParams: a nil field keeps its value.
type ServerRunLimitsParams struct {
	CPUs        *float64 `json:"cpus,omitempty"`
	MemoryBytes *int64   `json:"memory_bytes,omitempty"`
	Pids        *int64   `json:"pids,omitempty"`
}

// ServerRunLimits is the result of MethodServerRunLimits. Default is what a
// field gets when Limits leaves it unset: the server's flag or automatic
// value. Effective is what a run with no override gets, Limits over Default.
type ServerRunLimits struct {
	Limits    RunLimits `json:"limits"`
	Default   RunLimits `json:"default"`
	Effective RunLimits `json:"effective"`
}

// MethodServerLiveSessionLimit reads max_live_sessions_per_member, or with
// the field set changes it. Both are super admin only.
const MethodServerLiveSessionLimit = "server.live_session_limit"

// ServerLiveSessionLimitParams: a nil field keeps its value; 0 is no limit.
type ServerLiveSessionLimitParams struct {
	MaxLiveSessionsPerMember *int `json:"max_live_sessions_per_member,omitempty"`
}

// ServerLiveSessionLimit is the result of MethodServerLiveSessionLimit.
// MostLive is how many live sessions, subsessions included, the member
// with the most owns now.
type ServerLiveSessionLimit struct {
	MaxLiveSessionsPerMember int `json:"max_live_sessions_per_member"`
	MostLive                 int `json:"most_live"`
}
