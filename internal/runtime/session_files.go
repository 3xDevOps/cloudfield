package runtime

import "fmt"

// What every session's sandbox holds on whichever machine makes it, so a
// machine that makes one for another names the same paths and bytes.
const (
	// SessionScratch is where a session finds scratch space of its own.
	SessionScratch = "/tmp"
	// SessionCache is where a session finds its caches.
	SessionCache = "/cloudfield-cache"
	// SessionSettingsTarget is the server's file in the directory whose
	// files Claude Code merges over its managed settings on Linux, in
	// alphabetical order. No user or project settings file overrides
	// them, and a mount of the one file leaves an image's own in place.
	SessionSettingsTarget = "/etc/claude-code/managed-settings.d/cloudfield.json"
	// ConversationKeepDays keeps Claude Code's own cleanup from deleting
	// a conversation a session may still resume. Claude Code has no
	// maximum and refuses 0; this is the long retention its documentation
	// suggests.
	ConversationKeepDays = 3650
)

// SessionSettings is what the file at SessionSettingsTarget holds.
func SessionSettings() []byte {
	return fmt.Appendf(nil, `{"cleanupPeriodDays":%d}`, ConversationKeepDays)
}
