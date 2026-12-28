// Package coordtransport contains the shared wire-v3 client and the
// run-mounted coordination paths used by the CLI, MCP bridge, and lifecycle
// reporter.
package coordtransport

import (
	"github.com/3xDevOps/cloudfield/internal/devexec"
)

const (
	// MountDir is the read-only coordination directory mounted in a run.
	MountDir = "/run/cloudfield"
	// CloudfieldMountDir is the same directory under the new product name.
	// Docker containers made since it was added have it, and so does a
	// session VM whose helper binds it; a container an older server made
	// and a VM still running an older server's helper have only MountDir,
	// so programs in a session read MountDir.
	CloudfieldMountDir = "/run/cloudfield"
	// SocketName is the v3 coordination socket inside a run's directory.
	// Every wire version has its own name so a stale bridge cannot parse a
	// newer status or message shape.
	SocketName = "coord3.sock"
	// AssistantMountDir is the read-only directory holding the assistant tool
	// socket in a member's environment terminal.
	AssistantMountDir = "/run/cloudfield-assistant"
	// SigningMountDir is the read-only directory holding the member's commit
	// signing agent in their runs and environment terminal.
	SigningMountDir = "/run/cloudfield-signing"
	// SigningSocketPath is the SSH_AUTH_SOCK every such container gets.
	SigningSocketPath = SigningMountDir + "/agent.sock"
	// BinaryPath is the staged server binary path. It serves the MCP entry
	// point and harness lifecycle hooks.
	BinaryPath = "/opt/cloudfield/cloudfield-server"
	// CloudfieldBinaryPath is the same binary under the new product name.
	// A container made by an older server has only BinaryPath.
	CloudfieldBinaryPath = "/opt/cloudfield/cloudfield-server"
	// CLIPath is the staged coordination CLI path.
	CLIPath = "/usr/local/bin/cloudfield-internal"
	// CloudfieldCLIPath is the same CLI under the new product name. A
	// container made by an older server has only CLIPath, so the server
	// runs this path only where it finds that its own mount put it there,
	// and member homes, shared across server versions, keep files that
	// call CLIPath.
	CloudfieldCLIPath = "/usr/local/bin/cloudfield-internal"
	// SudoPath mounts the same binary as the sudo shim of Default and
	// Isolated runs, ahead of the image's /usr/bin/sudo on PATH.
	SudoPath = "/usr/local/bin/sudo"
	// SocketPath is the run's v3 coordination socket inside a container.
	SocketPath      = MountDir + "/" + SocketName
	NextCommandName = "next-command"
	// SupervisorName is argument 3 of the shell that runs a session's main
	// terminal, after "-c" and its script.
	SupervisorName = "cloudfield-run-supervisor"
	// InstructionArgName holds the value of a Standard agent's instruction
	// argument, which its next-command script reads as it runs.
	InstructionArgName = "instruction-arg"
	// ContextName holds the context pack last given to the session, in
	// full, where its workspace's knowledge switch is on.
	ContextName = "context.md"
	// RunIDEnv holds the run's ID in its container.
	RunIDEnv = "CLOUDFIELD_RUN_ID"
	// EnhancedEnv is "1" in an enhanced run's container. The server wakes
	// such an agent itself, so inbox hooks the agent loads stay silent.
	EnhancedEnv = "CLOUDFIELD_ENHANCED"
	// ManagedHooksEnv is "1" when the run's launch loads Cloudfield's inbox
	// integration itself, so the agent must not install a manual copy.
	ManagedHooksEnv = "CLOUDFIELD_MANAGED_HOOKS"
	// BackgroundEnv is "1" in a Background run's container, whose agent
	// has no human to ask.
	BackgroundEnv = "CLOUDFIELD_BACKGROUND"
	// WakeEnv is "1" in a Standard run whose idle agent is resumed when mail
	// arrives: by a native integration the launch loads, by Codex's
	// app-server or by a line typed into its terminal.
	WakeEnv = "CLOUDFIELD_IDLE_WAKE"
	// RoleCardEnv is "1" where the launch carries the agent's role card in
	// context it keeps through compaction, so hooks and the MCP bridge do
	// not repeat it.
	RoleCardEnv = "CLOUDFIELD_ROLE_CARD"
	// AssistantAccessEnv is "1" in the assistant's bridge while the
	// server's assistant-access option is on, so it lists the reads behind
	// it.
	AssistantAccessEnv = "CLOUDFIELD_ASSISTANT_ACCESS"
	// AssistantActionsEnv is "1" in the assistant's bridge while the
	// server's assistant-actions option is on, so it lists the actions
	// behind it.
	AssistantActionsEnv = "CLOUDFIELD_ASSISTANT_ACTIONS"
	// AssistantImagesEnv is "1" in the assistant's bridge, beside
	// AssistantAccessEnv, for an agent that passes a tool's image content
	// to its model, so a capture is shown as a picture, not as text.
	AssistantImagesEnv = "CLOUDFIELD_ASSISTANT_IMAGES"
	// HarnessEnv names the run's harness in its container.
	HarnessEnv = "CLOUDFIELD_HARNESS"
	// SubsessionEnv is "1" in the container of a run another run started.
	// Only there does the status reporter send the agent's last message
	// with a turn end.
	SubsessionEnv = "CLOUDFIELD_SUBSESSION"

	WorkspaceIDEnv       = "CLOUDFIELD_WORKSPACE_ID"
	AccountMemberEnv     = "CLOUDFIELD_ACCOUNT_MEMBER_ID"
	CacheDirEnv          = "CLOUDFIELD_CACHE_DIR"
	ManagedNativeWakeEnv = "CLOUDFIELD_MANAGED_NATIVE_WAKE"
)

// NewNameReadEnv are the SessionEnv variables whose readers take the
// CLOUDFIELD_ name first, so the server empties that name wherever it
// builds a session's environment.
var NewNameReadEnv = [...]string{RunIDEnv, EnhancedEnv, ManagedHooksEnv, BackgroundEnv, WakeEnv, RoleCardEnv, HarnessEnv, SubsessionEnv}

// SessionEnv are the variables the server sets for its own programs in a
// session or an exec in it, the whole list. Neither name of one reaches a
// session from a workspace's variables or secrets.
var SessionEnv = append(NewNameReadEnv[:], WorkspaceIDEnv, AccountMemberEnv, CacheDirEnv, ManagedNativeWakeEnv, devexec.ControlGroupEnv)

// ServerBinaryTargets is every path at which a session's sandbox has the
// server's binary: the binary and the coordination CLI under both names,
// and the sudo shim unless the session runs sudo as root.
func ServerBinaryTargets(root bool) []string {
	targets := []string{BinaryPath, CloudfieldBinaryPath, CLIPath, CloudfieldCLIPath}
	if !root {
		targets = append(targets, SudoPath)
	}
	return targets
}
