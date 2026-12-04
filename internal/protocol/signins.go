package protocol

import "github.com/3xDevOps/cloudfield/internal/portable"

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
// export failed, which did not hold the file back.
type MemberSignInsExportResult struct {
	Inventory     string             `json:"inventory"`
	Content       []byte             `json:"content_base64,omitempty"`
	Size          int                `json:"size,omitempty"`
	SHA256        string             `json:"sha256,omitempty"`
	SignIns       []MemberSignIn     `json:"sign_ins"`
	LeftOut       []portable.LeftOut `json:"left_out"`
	NeverIncluded []string           `json:"never_included"`
	SlackError    string             `json:"slack_error,omitempty"`
}
