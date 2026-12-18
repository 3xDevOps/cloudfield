package scheduler

import (
	"context"
	"errors"
	"fmt"
	"path/filepath"

	"github.com/3xDevOps/cloudfield/internal/domain"
	"github.com/3xDevOps/cloudfield/internal/harness"
	"github.com/3xDevOps/cloudfield/internal/memberhome"
	"github.com/3xDevOps/cloudfield/internal/signinfile"
	"github.com/3xDevOps/cloudfield/internal/store"
)

// defaultSignInLimit bounds the login file read before a sign-in of the
// default login replaces it.
const defaultSignInLimit = 1 << 20

// signsInDefault says the sign-in is of the member's default login: with
// scoped sessions it runs in a sandbox of its own that holds nothing of
// the member's home but the agent's program, makes no login directory,
// and what it saved in its own home then replaces the login in the
// member's.
func (sign *loginSignIn) signsInDefault() bool { return sign.replaces == domain.DefaultLogin }

// creationKey names the sign-in's sandbox. No directory outlives a
// sign-in of the default login to find its sandbox by, so its key is the
// member's: their next one, or the scratch sweep, removes a sandbox a
// server that stopped left.
func (sign *loginSignIn) creationKey() string {
	if sign.signsInDefault() {
		return defaultSignInCreationKey(sign.member)
	}
	return loginSignInCreationKey(sign.id)
}

func defaultSignInCreationKey(member domain.MemberID) string {
	return "login-signin-default-" + string(member)
}

// DefaultSignIn says where member signs in the default login of agent
// with scoped sessions: in a sandbox of its own, or nowhere, with the
// reason. Without scoped sessions it is neither, and the sign-in runs in
// the member's terminal.
func (s *Scheduler) DefaultSignIn(ctx context.Context, member domain.MemberID, agent string) (sandbox bool, refusal string) {
	if !s.cfg.ScopedSessions {
		return false, ""
	}
	if _, err := s.defaultSignInProfile(ctx, member, agent); err != nil {
		return false, err.Error()
	}
	return true, ""
}

// defaultSignInProfile is the profile a sign-in of member's default login
// of agent runs. Only the shipped Claude Code and Codex have one: every
// other agent signs in from a terminal, and a scoped terminal holds no
// login.
func (s *Scheduler) defaultSignInProfile(ctx context.Context, member domain.MemberID, agent string) (harness.Profile, error) {
	refuse := func(why string) (harness.Profile, error) {
		return harness.Profile{}, &loginError{store.ErrConflict, fmt.Sprintf("this server runs scoped sessions, which cannot sign %s in: %s", agent, why)}
	}
	if agent != "claude" && agent != "codex" {
		return refuse("its sign-in would run in your terminal, which holds no agent login on this server; only Claude Code and Codex sign in here")
	}
	profile, _, err := s.launchProfile(ctx, member, member, agent)
	if err != nil {
		return harness.Profile{}, err
	}
	if _, overridden := s.harnesses[agent]; overridden || profile.LoginCommand == "" {
		return refuse("the server runs it from its --agent-definitions entry, which has no sign-in Cloudfield can run in a sandbox")
	}
	return profile, nil
}

// beginDefaultSignIn reserves a sign-in of member's default login of
// agent, as BeginLoginSignIn does one of a new login. replaced, when set,
// is called once the member's home holds the new login.
func (s *Scheduler) beginDefaultSignIn(ctx context.Context, member domain.MemberID, agent string, console bool, replaced func(domain.AgentLogin)) (domain.LoginID, error) {
	if !s.cfg.ScopedSessions {
		return "", &loginError{store.ErrConflict, fmt.Sprintf("the default login is the one in your home; sign it in again with cloudfield agent login %s", agent)}
	}
	if console {
		return "", &loginError{store.ErrConflict, fmt.Sprintf("this server runs scoped sessions, which keep no Anthropic Console sign-in as a default login; add it as a login of its own: cloudfield agent login %s --as <name> --console", agent)}
	}
	if _, err := s.defaultSignInProfile(ctx, member, agent); err != nil {
		return "", err
	}
	previous, err := s.cfg.Homes.ReadExistingCredential(member, defaultSignInFile(agent), defaultSignInLimit)
	if err != nil {
		return "", err
	}
	return s.beginLoginSignIn(&loginSignIn{member: member, agent: agent, name: string(domain.DefaultLogin), replaces: domain.DefaultLogin, previous: previous, added: replaced})
}

func defaultSignInFile(agent string) string {
	if agent == "codex" {
		return signinfile.CodexFile
	}
	return signinfile.ClaudeFile
}

// settleDefaultSignIn makes what sign's command saved in its own home the
// member's default login. It refuses a sign-in that saved none, a Console
// one, and a login that changed in the member's home while it ran. Its
// sandbox is gone by now, so nothing writes that home any more.
func (s *Scheduler) settleDefaultSignIn(sign *loginSignIn) (domain.AgentLogin, error) {
	profile, ok := harness.Lookup(sign.agent)
	if !ok {
		return domain.AgentLogin{}, fmt.Errorf("scheduler: no agent %q", sign.agent)
	}
	var accountKeys []string
	if profile.AccountConfig != nil {
		accountKeys = profile.AccountConfig.Keys
	}
	signedIn, err := memberhome.ReadDefaultSignIn(filepath.Join(s.scratchRoot(), signInScratchTag+string(sign.member)), sign.agent, accountKeys)
	if err != nil {
		return domain.AgentLogin{}, fmt.Errorf("the sign-in's login could not be read, so your default login is unchanged: %w", err)
	}
	switch kind := signedIn.Identity.Kind; {
	case kind == "":
		return domain.AgentLogin{}, fmt.Errorf("the sign-in ended before %s saved a login; your default login is unchanged", sign.agent)
	case sign.agent == "claude" && kind != memberhome.LoginSubscription:
		return domain.AgentLogin{}, fmt.Errorf("the sign-in saved an Anthropic Console sign-in, which this server does not keep as a default login; your default login is unchanged. Add it as a login of its own: cloudfield agent login %s --as <name> --console", sign.agent)
	}
	defer s.LockLogins(sign.member)()
	err = s.cfg.Homes.SaveDefaultSignIn(sign.member, sign.agent, sign.previous, signedIn, accountKeys)
	if errors.Is(err, memberhome.ErrConfigConflict) {
		return domain.AgentLogin{}, errors.New("your default login changed in your home while you signed in, so it was not replaced; check it, then sign in again")
	}
	if err != nil {
		return domain.AgentLogin{}, err
	}
	return domain.AgentLogin{MemberID: sign.member, Agent: sign.agent, ID: domain.DefaultLogin, Name: string(domain.DefaultLogin), Automatic: true, Shared: true}, nil
}
