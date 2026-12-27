package protocol

import "time"

// The host methods. A host is a machine that runs session VMs for this
// server; docs/plans/2026-11-27-multi-machine.md describes them.
const (
	// MethodHostList lists every host not removed, for any member.
	MethodHostList = "host.list"
	// MethodHostSet sets a host's name, mode or session cap; super admin.
	MethodHostSet = "host.set"
	// MethodHostRemove removes a host and closes its connections; super
	// admin.
	MethodHostRemove = "host.remove"
	// MethodHostWorkspaceSet allows a host one workspace or withdraws
	// that; super admin.
	MethodHostWorkspaceSet = "host.workspace.set"
	// MethodHostMemberSet lets a host serve the caller's own home or
	// withdraws that.
	MethodHostMemberSet = "host.member.set"
	// MethodHostJoinCode makes a join code, replacing any earlier one;
	// super admin.
	MethodHostJoinCode = "host.join_code"
	// MethodRunStartElsewhere starts a session whose machine is gone on
	// another one, from its last saved work.
	MethodRunStartElsewhere = "run.start_elsewhere"
)

// FeatureMachines marks a server whose run.launch takes machine_id. A
// server without it drops the field and runs the session itself.
const FeatureMachines = "machines"

// FeatureMachineManagement marks servers that allow changes to joined machines.
const FeatureMachineManagement = "machine-management"

// HostRemoveSaveTimeout bounds the final saves before removing a machine.
const HostRemoveSaveTimeout = 2 * time.Minute

// RunMachineServer is RunLaunchParams.MachineID for this server itself.
const RunMachineServer = "server"

// The values of RunMachine.State.
const (
	RunMachineConnected   = "connected"
	RunMachineUnreachable = "unreachable"
	// RunMachineLost is a machine a person removed or declared gone: the
	// session can start elsewhere.
	RunMachineLost = "lost"
)

// RunMachine is the joined machine a session runs on.
type RunMachine struct {
	ID    string     `json:"id"`
	Name  string     `json:"name"`
	State string     `json:"state"`
	Since *time.Time `json:"since,omitempty"`
	// SavedAt is when the session's work on that machine was last saved to
	// this server, absent before the first save.
	SavedAt *time.Time `json:"saved_at,omitempty"`
	// SaveError is why the newest save failed, in one sentence, absent once
	// one succeeds: SavedAt then stays at the last good one.
	SaveError string `json:"save_error,omitempty"`
}

// HostJoinCodeParams are the params of host.join_code. Address is what the
// machine dials; empty takes the server's own answer.
type HostJoinCodeParams struct {
	Address string `json:"address,omitempty"`
}

// HostJoinCodeResult is the only time the code is shown.
type HostJoinCodeResult struct {
	Code      string    `json:"code"`
	Address   string    `json:"address"`
	ExpiresAt time.Time `json:"expires_at"`
	// MachinesOff is as in HostListResult: the code still joins a machine.
	MachinesOff string `json:"machines_off,omitempty"`
}

// RunStartElsewhereParams are the params of run.start_elsewhere.
type RunStartElsewhereParams struct {
	RunID string `json:"run_id"`
}

// The values of Host.Link.
const (
	HostLinkConnected   = "connected"
	HostLinkUnreachable = "unreachable"
	HostLinkNever       = "never"
)

// Host is one host as host.list shows it to the caller.
type Host struct {
	ID   string `json:"id"`
	Name string `json:"name"`
	// Fingerprint is the SHA256 fingerprint of the host's key, to compare
	// with the one the host printed when it joined.
	Fingerprint string `json:"fingerprint"`
	// Mode is joined, named, on or off. A machine that is off keeps its
	// sessions and takes no new one: it is draining while Sessions is above
	// zero.
	Mode string `json:"mode"`
	// Sessions is how many sessions have their VM on the machine.
	Sessions int `json:"sessions"`
	// Environments is how many saved environments the machine is to have a
	// copy of, and EnvironmentsCopied how many of them it has. A session
	// that starts from another runs on the main server.
	Environments       int    `json:"environments,omitempty"`
	EnvironmentsCopied int    `json:"environments_copied,omitempty"`
	SessionCap         int    `json:"session_cap"`
	Release            string `json:"release,omitempty"`
	Protocol           int    `json:"protocol,omitempty"`
	// TakesNone is why a host that is on or named takes no new session now,
	// a sentence to show as it is, and absent while it takes one.
	TakesNone string `json:"takes_none,omitempty"`
	// Link is connected while a heartbeat was answered within the grace
	// period, unreachable since LinkSince otherwise, and never for a host
	// that has not connected since the server started.
	Link string `json:"link"`
	// SessionLinkDown is true when heartbeats arrive but the link serving sessions is down.
	SessionLinkDown bool       `json:"session_link_down,omitempty"`
	LinkSince       *time.Time `json:"link_since,omitempty"`
	RoundTripMillis float64    `json:"round_trip_ms,omitempty"`
	// NeedsUpdate says the host's protocol is accepted and its release is
	// older than the server's.
	NeedsUpdate bool `json:"needs_update,omitempty"`
	// Refusal is the last reason the server refused a connection of this
	// host, and RefusalAt when.
	Refusal   string     `json:"refusal,omitempty"`
	RefusalAt *time.Time `json:"refusal_at,omitempty"`
	// SecondConnectionAt is when another machine last connected with this
	// host's key while the host was connected.
	SecondConnectionAt *time.Time `json:"second_connection_at,omitempty"`
	// Report is absent when the last one is older than the grace period.
	Report   *HostReport `json:"report,omitempty"`
	ReportAt *time.Time  `json:"report_at,omitempty"`
	JoinedAt time.Time   `json:"joined_at"`
	// HomeAllowed says the caller lets this host serve their home.
	HomeAllowed bool `json:"home_allowed"`
	// Workspaces are the workspaces the host is allowed; a super admin
	// only.
	Workspaces []string `json:"workspaces,omitempty"`
}

// HostReport is what a host last measured of itself: hostpb.MachineReport
// under the same names.
type HostReport struct {
	MemTotalBytes     uint64  `json:"mem_total_bytes"`
	MemAvailableBytes uint64  `json:"mem_available_bytes"`
	MemFloorBytes     uint64  `json:"mem_floor_bytes"`
	StallAvg60        float64 `json:"stall_avg60"`
	StallMeasured     bool    `json:"stall_measured"`
	DiskTotalBytes    uint64  `json:"disk_total_bytes"`
	DiskFreeBytes     uint64  `json:"disk_free_bytes"`
	DiskFloorBytes    uint64  `json:"disk_floor_bytes"`
	CPUCount          int     `json:"cpu_count"`
	Load1             float64 `json:"load1"`
	VMsAwake          int     `json:"vms_awake"`
	VMsPaused         int     `json:"vms_paused"`
	VMsFrozen         int     `json:"vms_frozen"`
	VMsSaved          int     `json:"vms_saved"`
	KVM               bool    `json:"kvm"`
	// VMHostError is why the machine cannot run session VMs, if it cannot.
	VMHostError string `json:"vm_host_error,omitempty"`
}

// HostListResult is the result of host.list.
type HostListResult struct {
	Hosts []Host `json:"hosts"`
	// ServerName is what a person calls this server beside its hosts. A
	// server with no host leaves it out.
	ServerName string `json:"server_name,omitempty"`
	// MachinesOff is why no session runs on any host of this server, and
	// what turns that on; absent when sessions can.
	MachinesOff string `json:"machines_off,omitempty"`
}

// HostSetParams are the params of host.set; an absent field stays. Mode is
// named, on or off. The result is the Host.
type HostSetParams struct {
	HostID     string  `json:"host_id"`
	Name       *string `json:"name,omitempty"`
	Mode       *string `json:"mode,omitempty"`
	SessionCap *int    `json:"session_cap,omitempty"`
}

// HostRemoveParams are the params of host.remove.
type HostRemoveParams struct {
	HostID string `json:"host_id"`
	// Force removes a host although the newest work of its sessions could
	// not be saved.
	Force bool `json:"force,omitempty"`
	// PoweredOff confirms the machine is off and its old VMs will not resume.
	PoweredOff bool `json:"powered_off,omitempty"`
}

// ErrorReasonUnsavedSessions is the data.reason of the -32002 host.remove
// answers while the newest work of the host's sessions cannot be saved. Its
// message names them.
const ErrorReasonUnsavedSessions = "unsaved_sessions"

// ErrorReasonMachineRunning requires a separate confirmation of power-off.
const ErrorReasonMachineRunning = "machine_running"

// HostWorkspaceSetParams are the params of host.workspace.set.
type HostWorkspaceSetParams struct {
	HostID      string `json:"host_id"`
	WorkspaceID string `json:"workspace_id"`
	Allowed     bool   `json:"allowed"`
}

// HostMemberSetParams are the params of host.member.set, which acts on the
// caller's own home.
type HostMemberSetParams struct {
	HostID  string `json:"host_id"`
	Allowed bool   `json:"allowed"`
}
