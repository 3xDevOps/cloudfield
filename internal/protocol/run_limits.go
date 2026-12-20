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

// FeatureAwakeSettings marks a server started with the awake-settings
// option, which serves MethodServerAwakeSettings and MethodServerAwake.
const FeatureAwakeSettings = "awake-settings"

// MethodServerAwakeSettings reads the settings for sessions awake at once,
// or with Settings set replaces them. Both are super admin only.
const MethodServerAwakeSettings = "server.awake_settings"

// AwakeSettings are the settings for sessions awake at once. 0 in a field
// keeps what the server does without the setting.
type AwakeSettings struct {
	// MaxAwakeSessions is the most sessions, leads and helpers alike, awake
	// at once; a start past it waits. 0 is no limit.
	MaxAwakeSessions int `json:"max_awake_sessions"`
	// MaxWaitingStarts is how many launches one member may have waiting.
	MaxWaitingStarts int `json:"max_waiting_starts"`
	// StartWaitSeconds is how long a start waits before it ends.
	StartWaitSeconds int64 `json:"start_wait_seconds"`
	// CPUFloor is the physical cores kept for each awake session, and
	// HostCPUReserve the cores left to the host: a start that would leave the awake
	// sessions less than the floor each waits for room.
	CPUFloor       float64 `json:"cpu_floor"`
	HostCPUReserve float64 `json:"host_cpu_reserve"`
	// SessionSliceWeight is the CPU weight, 1 to 10000, of the slice every
	// session runs in.
	SessionSliceWeight int `json:"session_slice_weight"`
	// MaxSpares is the most spare sessions the server keeps.
	MaxSpares int `json:"max_spares"`
	// StartBrakes limits how many new sessions start in a minute, an hour
	// and a day: a start for a person may pass a limit up to twice over
	// and waits up to four times over, an unattended one waits at it.
	StartBrakes bool `json:"start_brakes"`
}

// ServerAwakeSettingsParams: nil Settings reads.
type ServerAwakeSettingsParams struct {
	Settings *AwakeSettings `json:"settings,omitempty"`
}

// ServerAwakeSettings is the result of MethodServerAwakeSettings. Effective
// is Settings under the operator's policy, where the server has one, with
// each 0 that has a default replaced by it. Defaults is what Effective
// would be with nothing stored: what clearing a setting leaves in force.
// Managed says the operator owns
// the settings, so a set is refused. StartLimits are what start_brakes
// allows, on or off, under the settings in force. Awake is how
// many sessions are awake now. Cores is what the CPU floor divides: the
// physical cores the server may run on, or with CoresAreThreads its logical
// CPUs, where the host's cores could not be counted.
type ServerAwakeSettings struct {
	Settings        AwakeSettings `json:"settings"`
	Effective       AwakeSettings `json:"effective"`
	Defaults        AwakeSettings `json:"defaults"`
	Awake           int           `json:"awake"`
	Cores           int           `json:"cores"`
	CoresAreThreads bool          `json:"cores_are_threads,omitempty"`
	Managed         bool          `json:"managed,omitempty"`
	StartLimits     StartLimits   `json:"start_limits"`
}

// StartLimits are the most new sessions that may begin in each window
// before start_brakes holds an unattended one.
type StartLimits struct {
	Minute int `json:"minute"`
	Hour   int `json:"hour"`
	Day    int `json:"day"`
}

// MethodServerAwake lists the sessions awake now, for a member whose start
// waits for one of them to sleep.
const MethodServerAwake = "server.awake"

// ServerAwake is the result of MethodServerAwake. Holding are the awake
// sessions the caller may read, the one awake longest first; the rest are
// counted in Others by owner. Limit is 0 with no limit.
type ServerAwake struct {
	Awake   int           `json:"awake"`
	Limit   int           `json:"limit"`
	Holding []AwakeHolder `json:"holding"`
	Others  []AwakeOthers `json:"others"`
}

// AwakeHolder is an awake session the caller may read. Working says a turn,
// a request or an operation keeps it awake; one that is not working sleeps
// by itself when a start waits. MayPause says the caller may pause it with
// run.pause, which frees its awake session until it is resumed.
type AwakeHolder struct {
	RunID    string `json:"run_id"`
	Title    string `json:"title"`
	Owner    string `json:"owner"`
	Working  bool   `json:"working"`
	MayPause bool   `json:"may_pause"`
}

// AwakeOthers counts the awake sessions of one owner the caller may not
// read.
type AwakeOthers struct {
	Owner string `json:"owner"`
	Count int    `json:"count"`
}
