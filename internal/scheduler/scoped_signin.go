package scheduler

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"time"

	"github.com/3xDevOps/cloudfield/internal/domain"
	"github.com/3xDevOps/cloudfield/internal/harness"
	"github.com/3xDevOps/cloudfield/internal/memberhome"
	"github.com/3xDevOps/cloudfield/internal/ptyhost"
	"github.com/3xDevOps/cloudfield/internal/runtime"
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

// WorkerSignIns is a WorkerSessions that also runs the sign-ins of
// members' default Claude Code logins, each in a VM of its own on a
// worker. A server whose WorkerSessions is one runs no sign-in in a
// sandbox of its own, and refuses every other kind.
type WorkerSignIns interface {
	// StartSignIn creates and starts the VM of member's sign-in attempt
	// from spec, and answers its ID once it runs. The VM is gone by
	// expires, whatever becomes of this server. After an error the VM may
	// exist until RemoveSignIn says otherwise.
	StartSignIn(ctx context.Context, member domain.MemberID, attempt domain.LoginID, spec runtime.Spec, expires time.Time) (runtime.ID, error)
	// RemoveSignIn removes attempt's VM and answers nil only once it is
	// confirmed gone, or that there is none. It may be called while
	// StartSignIn of that attempt runs, and is then called again after.
	// An empty attempt is every VM of creationKey, asked only while no
	// attempt under that key runs or can start.
	RemoveSignIn(ctx context.Context, member domain.MemberID, attempt domain.LoginID, creationKey string) error
}

// workerSignIns is nil on a server that runs its sign-ins itself.
func (s *Scheduler) workerSignIns() WorkerSignIns {
	workers, _ := s.cfg.WorkerSessions.(WorkerSignIns)
	return workers
}

// refuseOnWorkers refuses, on a server whose sign-ins run on workers, each
// one but a subscription sign-in of the default Claude Code login.
// replaces is the login signed in again, empty for a new one.
func (s *Scheduler) refuseOnWorkers(agent string, replaces domain.LoginID, console bool) error {
	switch {
	case s.workerSignIns() == nil:
		return nil
	case !s.cfg.ScopedSessions:
		return &loginError{store.ErrConflict, "this server runs sign-ins on its workers, which needs scoped sessions, and they are off"}
	case agent != "claude" || replaces != domain.DefaultLogin || console:
		return &loginError{store.ErrConflict, "scoped_sign_in: This server supports sign-in only for the default Claude Code login, with a Claude subscription."}
	}
	return nil
}

// startSignInSandbox creates and starts sign's sandbox from spec, on a
// worker where the server's sign-ins run on them. A sign-in cancelled
// before a worker was asked never asks one.
func (s *Scheduler) startSignInSandbox(ctx context.Context, sign *loginSignIn, spec runtime.Spec) (runtime.ID, error) {
	workers := s.workerSignIns()
	if workers == nil {
		cid, err := s.createContainer(ctx, spec)
		if err != nil {
			return "", err
		}
		return cid, s.cfg.Runtime.Start(ctx, cid)
	}
	s.mu.Lock()
	cancelled, expires := sign.cancelled, sign.endsAt
	sign.onWorker = cancelled == nil
	s.mu.Unlock()
	if cancelled != nil {
		return "", cancelled
	}
	spec.Env = sessionEnv(spec.Env)
	id, err := workers.StartSignIn(ctx, sign.member, sign.id, spec, expires)
	if err != nil {
		return "", fmt.Errorf("start it on a worker: %w", err)
	}
	return id, nil
}

// removeSignIn removes sign's sandbox. On a worker it names the attempt,
// so a late removal never reaches the member's next one.
func (s *Scheduler) removeSignIn(ctx context.Context, sign *loginSignIn) error {
	workers := s.workerSignIns()
	if workers == nil {
		return s.removeByCreationKey(ctx, sign.creationKey())
	}
	s.mu.Lock()
	asked := sign.onWorker
	s.mu.Unlock()
	if !asked {
		return nil
	}
	return removeOnWorker(ctx, workers, sign.member, sign.id, sign.creationKey())
}

func removeOnWorker(ctx context.Context, workers WorkerSignIns, member domain.MemberID, attempt domain.LoginID, key string) error {
	ctx, cancel := cleanupContext(ctx)
	defer cancel()
	if err := workers.RemoveSignIn(ctx, member, attempt, key); err != nil {
		return fmt.Errorf("scheduler: remove sign-in %s from its worker: %w", key, err)
	}
	return nil
}

// clearForDefaultSignIn removes what an earlier sign-in of the member's
// default login left, before sign makes anything. On workers, sign's own
// removal says nothing of that one, so a failure is kept in left: the
// member's emptied home then stays for the scratch sweep.
func (s *Scheduler) clearForDefaultSignIn(ctx context.Context, sign *loginSignIn) error {
	s.mu.Lock()
	sign.ownsHome = true
	s.mu.Unlock()
	if err := os.MkdirAll(s.scratchRoot(), 0o755); err != nil {
		return fmt.Errorf("scheduler: create the scratch root: %w", err)
	}
	err := s.removeLeftDefaultSignIn(ctx, sign.member)
	if err != nil && s.workerSignIns() != nil {
		s.mu.Lock()
		sign.left = errors.Join(sign.left, err)
		s.mu.Unlock()
	}
	return err
}

// sweepDefaultSignIn removes what a sign-in of member's default login that
// outlived its server left, and last its home. On workers it skips a
// member with a sign-in and lets none be reserved until it is done, as
// removeLeftDefaultSignIn there takes any VM under the member's key.
func (s *Scheduler) sweepDefaultSignIn(ctx context.Context, member domain.MemberID) error {
	name := signInScratchTag + string(member)
	if s.workerSignIns() != nil {
		// The home of an added login's sign-in is named for the login. It
		// ran on this server, and the logins reconcile removes its sandbox.
		if strings.HasPrefix(string(member), "lgn-") {
			s.removeScratch(name)
			return nil
		}
		if !s.holdSignIns(member) {
			return nil
		}
		defer func() {
			s.mu.Lock()
			delete(s.signInSweeps, member)
			s.mu.Unlock()
		}()
	}
	if err := s.removeLeftDefaultSignIn(ctx, member); err != nil {
		return err
	}
	s.removeScratch(name)
	return nil
}

// holdSignIns keeps member from reserving a sign-in until the caller
// deletes them from signInSweeps, unless one is reserved or running or
// another sweep holds them.
func (s *Scheduler) holdSignIns(member domain.MemberID) bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.signInSweeps[member] {
		return false
	}
	for _, sign := range s.loginSignIns {
		if sign.member == member && !sign.ended {
			return false
		}
	}
	if s.signInSweeps == nil {
		s.signInSweeps = make(map[domain.MemberID]bool)
	}
	s.signInSweeps[member] = true
	return true
}

// removeLeftDefaultSignIn removes what a server that stopped during a
// sign-in of member's default login left: its sandbox, and each sign-in
// transcript of theirs that no session, no sign-in this server knows and
// no login directory answers for. A directory's is the logins
// reconcile's to remove.
func (s *Scheduler) removeLeftDefaultSignIn(ctx context.Context, member domain.MemberID) error {
	key := defaultSignInCreationKey(member)
	var err error
	if workers := s.workerSignIns(); workers != nil {
		err = removeOnWorker(ctx, workers, member, "", key)
	} else {
		err = s.removeByCreationKey(ctx, key)
	}
	if err != nil {
		return err
	}
	if s.cfg.PTY == nil || s.cfg.Logins == nil {
		return nil
	}
	left, err := s.cfg.PTY.LeftSignInTranscripts(member)
	if err != nil {
		return err
	}
	stored, err := s.cfg.Logins.List(member)
	if err != nil {
		return err
	}
	for _, id := range left {
		s.mu.Lock()
		_, known := s.loginSignIns[id]
		s.mu.Unlock()
		if known || slices.ContainsFunc(stored, func(l memberhome.StoredLogin) bool { return l.ID == id }) {
			continue
		}
		if err = s.cfg.PTY.RemoveSessionTranscript(ctx, ptyhost.LoginSignInSession(member, id)); err != nil {
			return err
		}
	}
	return nil
}

// DefaultSignIn says where member signs in the default login of agent
// with scoped sessions: in a sandbox of its own, or nowhere, with the
// reason. Without scoped sessions it is neither, and the sign-in runs in
// the member's terminal.
func (s *Scheduler) DefaultSignIn(ctx context.Context, member domain.MemberID, agent string) (sandbox bool, refusal string) {
	if err := s.refuseOnWorkers(agent, domain.DefaultLogin, false); err != nil {
		return false, err.Error()
	}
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
	if agent != "claude" && agent != "codex" {
		return harness.Profile{}, &loginError{store.ErrConflict, "scoped_sign_in: This server supports sign-in only for Claude Code and Codex."}
	}
	profile, _, err := s.launchProfile(ctx, member, member, agent)
	if err != nil {
		return harness.Profile{}, err
	}
	if _, overridden := s.harnesses[agent]; overridden || profile.LoginCommand == "" {
		return harness.Profile{}, &loginError{store.ErrConflict, fmt.Sprintf("this server runs scoped sessions, which cannot sign %s in: the server runs it from its --agent-definitions entry, which has no sign-in Cloudfield can run in a sandbox", agent)}
	}
	return profile, nil
}

// beginDefaultSignIn reserves, on a server with scoped sessions, a
// sign-in of member's default login of agent, as BeginLoginSignIn does
// one of a new login. replaced, when set, is called once the member's
// home holds the new login.
func (s *Scheduler) beginDefaultSignIn(ctx context.Context, member domain.MemberID, agent string, console bool, replaced func(domain.AgentLogin)) (domain.LoginID, error) {
	if err := s.refuseOnWorkers(agent, domain.DefaultLogin, console); err != nil {
		return "", err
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
	case kind != memberhome.LoginSubscription && s.workerSignIns() != nil:
		return domain.AgentLogin{}, errors.New("the sign-in saved an Anthropic Console sign-in, which this server does not keep; your default login is unchanged. Sign in again with a Claude subscription")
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
	return domain.AgentLogin{MemberID: sign.member, Agent: sign.agent, ID: domain.DefaultLogin, Name: string(domain.DefaultLogin), Automatic: true, Shared: true, UsageLimit: domain.NoUsageLimit}, nil
}
