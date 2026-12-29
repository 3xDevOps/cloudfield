package protocol

// MethodSystemResourceMap reads what each session VM holds of the team's
// CPU, memory and disk. A server started without -resource-map does not
// serve it.
const MethodSystemResourceMap = "system.resource_map"

// FeatureResourceMap marks a server started with -resource-map.
const FeatureResourceMap = "resource-map"

// ResourceMapResult is the team's session VMs as the caller may see them.
// IntervalMS is how often to read again while the map is open.
type ResourceMapResult struct {
	AtMS       int64                `json:"at_ms"`
	IntervalMS int64                `json:"interval_ms"`
	CPU        ResourceMapTotal     `json:"cpu"`
	Memory     ResourceMapTotal     `json:"memory"`
	Disk       ResourceMapTotal     `json:"disk"`
	Sessions   []ResourceMapSession `json:"sessions"`
}

// ResourceMapTotal is one resource over every session VM, also those the
// caller is shown without a title: cores for CPU, bytes for memory and
// disk. Limit is omitted when the team has no limit. Unavailable counts
// the VMs with no reading, which Used leaves out. Free requires a limit
// and a reading from every VM.
type ResourceMapTotal struct {
	Limit       *float64 `json:"limit,omitempty"`
	Used        float64  `json:"used"`
	Free        *float64 `json:"free,omitempty"`
	Unavailable int      `json:"unavailable,omitempty"`
}

// ResourceMapAmount is a reading, or why there is none: "not_measured"
// (no reading yet), "no_reading" (this server's session runtime reports
// none) or "read_failed". A missing reading is never sent as zero.
type ResourceMapAmount struct {
	Value       *float64 `json:"value,omitempty"`
	Unavailable string   `json:"unavailable,omitempty"`
}

// ResourceMapSession is one block. Kind is "session" (a session the caller
// may see), "hidden" (one they may not: its size, and its owner where the
// caller sees that member), "spare" (a spare session VM, to a super admin)
// or "other" (the sum of what the caller is shown no entry for). Only a
// "session" has a run, title, workspace, state, marks and parts.
type ResourceMapSession struct {
	Kind        string            `json:"kind"`
	RunID       string            `json:"run_id,omitempty"`
	Title       string            `json:"title,omitempty"`
	WorkspaceID string            `json:"workspace_id,omitempty"`
	OwnerID     string            `json:"owner_id,omitempty"`
	State       string            `json:"state,omitempty"`
	Held        bool              `json:"held,omitempty"`
	Frozen      bool              `json:"frozen,omitempty"`
	CPU         ResourceMapAmount `json:"cpu"`
	Memory      ResourceMapAmount `json:"memory"`
	Disk        ResourceMapAmount `json:"disk"`
	Parts       []ResourceMapPart `json:"parts,omitempty"`
}

// ResourceMapPart is what one process group uses of its session VM. Kind
// is "parent" (the session's own agent), "helper" (a sub session in the
// VM; RunID and Title are omitted for one the caller may not see) or
// "shared" (what the VM holds that no group accounts for).
type ResourceMapPart struct {
	Kind   string            `json:"kind"`
	RunID  string            `json:"run_id,omitempty"`
	Title  string            `json:"title,omitempty"`
	CPU    ResourceMapAmount `json:"cpu"`
	Memory ResourceMapAmount `json:"memory"`
	Disk   ResourceMapAmount `json:"disk"`
}
