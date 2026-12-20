// Package protocol is the client/server wire surface: JSON-RPC 2.0 framed as
// NDJSON. The CLI imports it, so it depends only on the standard library and
// internal/domain.
package protocol

import (
	"encoding/json"
	"errors"
	"fmt"
	"time"
)

const (
	// Version is the protocol version reported by server.info; the CLI
	// refuses to talk to a server with a different one.
	Version = "3"

	// SubsystemControl is the JSON-RPC control channel.
	SubsystemControl = "aether-control"
	// SubsystemEvents is the event stream channel.
	SubsystemEvents = "aether-events"
	// SubsystemAttach is the raw PTY attach channel.
	SubsystemAttach = "aether-attach"
	// SubsystemSync carries one mutagen remote endpoint stream into a run
	// worktree.
	SubsystemSync = "aether-sync"
	// SubsystemTerminal is the per-member terminal control and PTY channel.
	SubsystemTerminal = "aether-terminal"
)

// MaxLineBytes is the maximum length of one NDJSON line, framing included.
// 96 MiB covers base64 encoding and framing for a 64 MiB config import request.
const MaxLineBytes = 96 << 20

// Control-channel method names.
const (
	MethodServerInfo            = "server.info"
	MethodWorkspaceList         = "workspace.list"
	MethodWorkspaceGet          = "workspace.get"
	MethodMemberList            = "member.list"
	MethodMemberRemove          = "member.remove"
	MethodMemberColor           = "member.color"
	MethodMemberRename          = "member.rename"
	MethodMemberGit             = "member.git"
	MethodMemberRole            = "member.role"
	MethodAccountList           = "account.list"
	MethodAccountShare          = "account.share"
	MethodAccountRevoke         = "account.revoke"
	MethodWorkspaceAdd          = "workspace.add"
	MethodWorkspaceDelete       = "workspace.delete"
	MethodWorkspaceAccessList   = "workspace.access.list"
	MethodWorkspaceAccessGrant  = "workspace.access.grant"
	MethodWorkspaceAccessRevoke = "workspace.access.revoke"
	MethodWorkspaceOwnerSet     = "workspace.owner.set"
	MethodRunLaunch             = "run.launch"
	MethodRunList               = "run.list"
	MethodRunGet                = "run.get"
	MethodRunConsole            = "run.console"
	MethodRunKill               = "run.kill"
	MethodRunRelease            = "run.release"
	MethodRunDelete             = "run.delete"
	MethodRunPause              = "run.pause"
	MethodRunResume             = "run.resume"
	MethodRunWake               = "run.wake"
	MethodRunInject             = "run.inject"
	MethodRunClose              = "run.close"
	MethodRunRelaunch           = "run.relaunch"
	MethodRunHandoff            = "run.handoff"
	MethodRunPull               = "run.pull"
	MethodTerminalStatus        = "terminal.status"
	MethodTerminalStop          = "terminal.stop"
	// MethodTerminalExec runs one command in the caller's environment
	// terminal and answers when it ends or TerminalExecTimeout passes.
	MethodTerminalExec = "terminal.exec"
	// MethodTerminalImage stores an image in the target member home and
	// returns the absolute path visible inside its container. An empty run
	// ID targets the caller's environment terminal.
	MethodTerminalImage = "terminal.image"
	// MethodTerminalFile is terminal.image for any file: it keeps the
	// sanitised original name in a generated directory.
	MethodTerminalFile = "terminal.file"
	// MethodEnvSave snapshots the caller's running environment terminal.
	MethodEnvSave = "env.save"
	// MethodEnvReset stops the caller's environment terminal and returns it to the standard image.
	MethodEnvReset = "env.reset"
	// MethodEnvDraft drafts an environment recipe from what the caller's
	// environment terminal holds, and writes it unless one exists.
	MethodEnvDraft = "env.draft"
	// MethodGitHubConnect finishes the GitHub login the caller started
	// with gh auth login in their environment terminal.
	MethodGitHubConnect = "github.connect"
	// MethodGitHubProbe reports the gh in the caller's environment
	// terminal, before they are told to log in with it.
	MethodGitHubProbe = "github.probe"
)

// MethodTerminalHistory reads a bounded page of normalized run output.
const MethodTerminalHistory = "terminal.history"

// Custom agent (harness) onboarding methods.
const (
	MethodAgentRegister = "agent.register"
	MethodAgentList     = "agent.list"
	// MethodAgentInstall answers when the install command ends or
	// AgentInstallTimeout passes, whichever is first.
	MethodAgentInstall = "agent.install"
	MethodAgentModels  = "agent.models"
	// MethodAgentRemove deletes a shipped agent's ~/.local/bin links, or a
	// member agent's definition, in the caller's own environment.
	MethodAgentRemove = "agent.remove"
)

// AgentInstallTimeout bounds one agent.install.
const AgentInstallTimeout = 10 * time.Minute

// EnvSaveCheckTimeout bounds the check env.save runs on the committed image.
const EnvSaveCheckTimeout = 10 * time.Minute

// AssistantStartTimeout bounds starting the assistant, which on a first start
// installs its agent; assistant.start and assistant.prompt wait for it.
const AssistantStartTimeout = 10 * time.Minute

const TerminalExecTimeout = 10 * time.Minute

// Permission-model methods.
const (
	// MethodWorkspaceSettings updates workspace settings (admin only).
	MethodWorkspaceSettings = "workspace.settings"
	// MethodWorkspaceOrigin sets the upstream git URL run checkouts push to.
	MethodWorkspaceOrigin = "workspace.origin"
	// MethodRunProtect toggles a run's protected flag (owner or admin).
	MethodRunProtect = "run.protect"
	// MethodRunAdopt brings a session its owner received by handoff under
	// their grants (the owner, in person; never a connector or the
	// assistant).
	MethodRunAdopt = "run.adopt"
	// MethodRunArchive hides or restores a finished run; its data is
	// untouched (same gate as run.delete: Kill).
	MethodRunArchive = "run.archive"
	// MethodRunRepublish publishes the unpublished branches of a session
	// with no sandbox again now, as the hourly retry does, and answers them
	// after the try
	// (Kill-gated, like run.close; no connector, assistant or agent may
	// call it).
	MethodRunRepublish = "run.republish"
	// MethodRunDiscard deletes the checkouts the server keeps for a session
	// with no sandbox, and the unpublished work only they hold; params are
	// RunIDParams. It is refused while a sandbox exists, starts or ends
	// (Kill-gated, like run.republish).
	MethodRunDiscard = "run.discard"
	// MethodRunSeen records that the caller opened a run: it clears
	// finish_unopened, and outcome_unseen too when the caller owns the run.
	MethodRunSeen = "run.seen"
	// MethodRunReview records what the owner did with a reported success:
	// complete accepts it, closing a live run as completed; later puts it
	// off; not-yet withdraws it from review until the agent reports success
	// again (Kill-gated, like run.close).
	MethodRunReview = "run.review"
	// MethodRunConversation opens the conversation of a live session that
	// has none open: retry restores the one the session records, new starts
	// another in its place. Neither touches the sandbox (Steer-gated, like
	// run.resume; no connector may call it).
	MethodRunConversation = "run.conversation"
	// MethodSyncConflict notifies both affected members via the event feed
	// (Steer-gated, like the sync bridge).
	MethodSyncConflict = "sync.conflict"
)

// Workspace mirror administration methods (admin only).
const (
	MethodWorkspaceMirrorStatus    = "workspace.mirror.status"
	MethodWorkspaceMirrorConfigure = "workspace.mirror.configure"
	MethodWorkspaceMirrorRefresh   = "workspace.mirror.refresh"
	MethodWorkspaceMirrorAdopt     = "workspace.mirror.adopt"
	MethodWorkspaceMirrorDisable   = "workspace.mirror.disable"
	MethodWorkspaceMirrorWarm      = "workspace.mirror.warm"
)

// JSON-RPC 2.0 error codes.
const (
	CodeParse          = -32700
	CodeInvalidRequest = -32600
	CodeMethodNotFound = -32601
	CodeInvalidParams  = -32602
	CodeInternal       = -32603

	CodeNotFound     = -32000 // unknown run/workspace/member
	CodeDenied       = -32001 // write-gate / permission denial
	CodeInvalidState = -32002 // invalid lifecycle transition, conflict-free misuse
	CodeConflict     = -32003 // store conflict / in-use
	CodeUnavailable  = -32004 // run has no live PTY session / agent gone
	// CodeUpgradeRequired refuses a client older than the server's release;
	// see UpgradeRequired.
	CodeUpgradeRequired = -32005
	// CodeStopUnconfirmed fails a daily.drive terminal stop whose process
	// was not seen to end, and nothing else, so its audit rows stand apart.
	CodeStopUnconfirmed = -32006
)

// Request is one JSON-RPC 2.0 request. Clients send requests only, every
// one carrying an ID; there are no batches and no client notifications.
type Request struct {
	JSONRPC string          `json:"jsonrpc"`
	ID      json.RawMessage `json:"id"`
	Method  string          `json:"method"`
	Params  json.RawMessage `json:"params,omitempty"`
}

// Response is one JSON-RPC 2.0 response; exactly one of Result and Error
// is set.
type Response struct {
	JSONRPC string          `json:"jsonrpc"`
	ID      json.RawMessage `json:"id"`
	Result  json.RawMessage `json:"result,omitempty"`
	Error   *Error          `json:"error,omitempty"`
}

// Error is the JSON-RPC error object. Data lets callers act on a refusal
// without parsing Message.
type Error struct {
	Code    int             `json:"code"`
	Message string          `json:"message"`
	Data    json.RawMessage `json:"data,omitempty"`
}

func (e *Error) Error() string {
	return fmt.Sprintf("rpc error %d: %s", e.Code, e.Message)
}

// ReasonData is the Data of an error that names its reason.
func ReasonData(reason string) json.RawMessage {
	data, _ := json.Marshal(map[string]string{"reason": reason})
	return data
}

// Reason is the reason e's Data names, empty when it names none.
func (e *Error) Reason() string {
	var data struct {
		Reason string `json:"reason"`
	}
	_ = json.Unmarshal(e.Data, &data)
	return data.Reason
}

// UpdateCommand updates a CLI to the newest release.
const UpdateCommand = "aether update"

// CloudfieldUpdateCommand is UpdateCommand under the name clients from
// v0.8.7-beta.15 on install beside aether. A refusal naming it also names
// UpdateCommand: an older updater, or install.sh before v0.9.0-beta.3,
// leaves such a client with only aether.
const CloudfieldUpdateCommand = "cloudfield update"

// UpgradeRequiredData is the Data of a CodeUpgradeRequired error.
// ClientVersion is empty for a client whose SSH banner names no version.
type UpgradeRequiredData struct {
	ClientVersion    string `json:"client_version"`
	ServerVersion    string `json:"server_version"`
	MinClientVersion string `json:"min_client_version"`
	Command          string `json:"command"`
}

// UpgradeRequired is the refusal a server gives a client older than
// minClientVersion. Clients from before this code print Message verbatim,
// so it names the fix on its own, down to the old Android app's file;
// command is the one that client has. Data.Command stays UpdateCommand,
// the one command every client has.
func UpgradeRequired(clientVersion, serverVersion, minClientVersion, command string) *Error {
	fallback := ""
	if command == CloudfieldUpdateCommand {
		fallback = "if `cloudfield` is not found, run `" + UpdateCommand + "`; "
	}
	return upgradeRequired(clientVersion, serverVersion, minClientVersion,
		"run `"+command+"` ("+fallback+"desktop or Android: Update in the app; an Android app without it: install the latest aether-android.apk)")
}

// SelfUpgradeRequired is the refusal a client of this release words about
// itself: command is the one proven to run it, and every app that runs this
// code has Update.
func SelfUpgradeRequired(clientVersion, serverVersion, minClientVersion, command string) *Error {
	return upgradeRequired(clientVersion, serverVersion, minClientVersion,
		"run `"+command+"` (desktop or Android: Update in the app)")
}

func upgradeRequired(clientVersion, serverVersion, minClientVersion, fix string) *Error {
	client := clientVersion
	if client == "" {
		client = "older than " + minClientVersion
	}
	data, _ := json.Marshal(UpgradeRequiredData{
		ClientVersion:    clientVersion,
		ServerVersion:    serverVersion,
		MinClientVersion: minClientVersion,
		Command:          UpdateCommand,
	})
	return &Error{
		Code:    CodeUpgradeRequired,
		Message: fmt.Sprintf("this client is %s and the server runs %s; update this client first: %s, then retry", client, serverVersion, fix),
		Data:    data,
	}
}

// IsUpgradeRequired reports whether err is a CodeUpgradeRequired refusal,
// which retrying cannot fix.
func IsUpgradeRequired(err error) bool {
	var perr *Error
	return errors.As(err, &perr) && perr.Code == CodeUpgradeRequired
}
