package ptyhost

import (
	"strings"

	"github.com/cloudfield-ai/cloudfield/internal/domain"
)

// SessionKey identifies a persistent PTY session independently of its owner.
type SessionKey string

// RunSession returns the key for an agent run's PTY session.
func RunSession(run domain.RunID) SessionKey { return SessionKey(run) }

// TerminalSession returns the key for a member terminal tab.
func TerminalSession(member domain.MemberID, tab string) SessionKey {
	return SessionKey("terminal:" + string(member) + ":" + tab)
}

// RunShellSession returns the key for a shell tab inside a run container.
func RunShellSession(run domain.RunID, tab string) SessionKey {
	return SessionKey("run-shell:" + string(run) + ":" + tab)
}

// AssistantLoginSession returns the key for agent's sign-in in a member's
// assistant container.
func AssistantLoginSession(member domain.MemberID, agent string) SessionKey {
	return SessionKey("assistant-login:" + string(member) + ":" + agent)
}

// LoginSignInSession returns the key for the sign-in of a member's new login.
func LoginSignInSession(member domain.MemberID, login domain.LoginID) SessionKey {
	return SessionKey("login-signin:" + string(member) + ":" + string(login))
}

// signInTab reports whether k is a member terminal tab named as the
// dashboard and the CLI name the tab a default login's sign-in runs in.
func (k SessionKey) signInTab() bool {
	rest, ok := strings.CutPrefix(string(k), "terminal:")
	return ok && strings.HasPrefix(rest[strings.LastIndex(rest, ":")+1:], "login-")
}

// Run returns the run ID when k identifies an agent run session.
func (k SessionKey) Run() (domain.RunID, bool) {
	if strings.HasPrefix(string(k), "terminal:") || strings.HasPrefix(string(k), "run-shell:") || strings.HasPrefix(string(k), "assistant-login:") ||
		strings.HasPrefix(string(k), "login-signin:") {
		return "", false
	}
	return domain.RunID(k), true
}

// RunShell returns the run and tab when k is a shell tab inside a run
// container.
func (k SessionKey) RunShell() (run domain.RunID, tab string, ok bool) {
	rest, ok := strings.CutPrefix(string(k), "run-shell:")
	id, tab, cut := strings.Cut(rest, ":")
	return domain.RunID(id), tab, ok && cut
}

// seedsReplay reports whether a restarted session should replay the prior
// transcript tail: agent runs and member terminals survive restarts, while
// a run-shell tab or a sign-in is always a fresh process whose old
// scrollback would mislead.
func (k SessionKey) seedsReplay() bool {
	return !strings.HasPrefix(string(k), "run-shell:") && !strings.HasPrefix(string(k), "assistant-login:") && !strings.HasPrefix(string(k), "login-signin:")
}
