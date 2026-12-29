package protocol

import (
	"time"

	"github.com/cloudfield-ai/cloudfield/internal/portable"
)

// MethodMemberSignInsImport adds the Claude Code sign-ins of a file made by
// member.signins.export as the caller's own added logins, and saves its
// Linear key when the caller has none; it writes nothing in the home. Only
// the member in person may call it, as the export.
const MethodMemberSignInsImport = "member.signins.import"

// MemberSignInsImportParams carries the sign-ins file, at most 1 MiB, and
// its passphrase, which the server never stores, logs or returns. DryRun
// reports what would happen and adds nothing; a write must carry the Plan
// its preview returned.
type MemberSignInsImportParams struct {
	Content    []byte `json:"content_base64"`
	Passphrase string `json:"passphrase"`
	DryRun     bool   `json:"dry_run,omitempty"`
	Plan       string `json:"plan,omitempty"`
}

// What a sign-ins import does with a sign-in: add it as a new Claude Code
// login or as the Linear key, skip it, or, after an add was tried, fail.
const (
	SignInAdd    = "add"
	SignInSkip   = "skip"
	SignInFailed = "failed"
)

// MemberSignInImport is one sign-in of the file and what the import does
// with it. Login is as in MemberSignIn, or for Claude Code the name of the
// added login; Account is what the file says of its account, which
// nothing proves.
type MemberSignInImport struct {
	Agent   string `json:"agent"`
	Login   string `json:"login"`
	Kind    string `json:"kind"`
	Account string `json:"account,omitempty"`
	Moves   bool   `json:"moves,omitempty"`
	Outcome string `json:"outcome"`
	Reason  string `json:"reason,omitempty"`
}

// MemberSignInsImportResult is every sign-in of the file. Plan is the
// digest of what the preview would do. SlackError is why the Slack notice
// of the import failed and PanelError why the assistant panel's did, neither of
// which held it back.
type MemberSignInsImportResult struct {
	SHA256     string               `json:"sha256"`
	Plan       string               `json:"plan"`
	ExportedAt time.Time            `json:"exported_at"`
	Format     int                  `json:"format"`
	SignIns    []MemberSignInImport `json:"sign_ins"`
	SlackError string               `json:"slack_error,omitempty"`
	PanelError string               `json:"panel_error,omitempty"`
	// SignInAgain names the agents of the file whose sign-ins are left out
	// to be signed in again here.
	SignInAgain []string `json:"sign_in_again,omitempty"`
}

// MethodMemberSignInsExport builds the caller's sign-ins file, encrypted
// with a passphrase. Only the member in person may call it: no connector,
// session or assistant.
const MethodMemberSignInsExport = "member.signins.export"

// MemberSignInsExportParams carries the passphrase the file is encrypted
// with, of at least 15 characters; the server never stores, logs or
// returns it. DryRun lists what the file would hold and needs none.
// Inventory is the dry run's: an export whose sign-ins no longer match it
// is refused with CodeConflict.
type MemberSignInsExportParams struct {
	Passphrase string `json:"passphrase,omitempty"`
	DryRun     bool   `json:"dry_run,omitempty"`
	Inventory  string `json:"inventory,omitempty"`
}

// MemberSignIn is one sign-in of the file. Agent is claude, codex, github
// or linear; Login is "default" for the one in the home, an added Claude
// Code login's name, or the GitHub user. Account is what the server
// recorded about it, such as the plan and email, never proof of whose it
// is. Moves marks a login the vendor replaces at each refresh, which works
// on one server at a time. Dropped counts the fields of its file left out.
type MemberSignIn struct {
	Agent   string `json:"agent"`
	Login   string `json:"login"`
	Kind    string `json:"kind"`
	Account string `json:"account,omitempty"`
	Moves   bool   `json:"moves,omitempty"`
	Dropped int    `json:"dropped,omitempty"`
}

// MemberSignInsExportResult is the ASCII-armored age file, its SHA-256 and
// what it holds: SignIns, the sign-ins LeftOut and why, and what it never
// includes. Inventory is a digest of the sign-ins listed, with the names
// of the fields each carries. SlackError is why the Slack notice of the
// export failed and PanelError why the assistant panel's did, neither of which
// held the file back.
type MemberSignInsExportResult struct {
	Inventory     string             `json:"inventory"`
	Content       []byte             `json:"content_base64,omitempty"`
	Size          int                `json:"size,omitempty"`
	SHA256        string             `json:"sha256,omitempty"`
	SignIns       []MemberSignIn     `json:"sign_ins"`
	LeftOut       []portable.LeftOut `json:"left_out"`
	NeverIncluded []string           `json:"never_included"`
	SlackError    string             `json:"slack_error,omitempty"`
	PanelError    string             `json:"panel_error,omitempty"`
}
