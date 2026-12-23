package scheduler

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"log/slog"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/3xDevOps/cloudfield/internal/domain"
	"github.com/3xDevOps/cloudfield/internal/harness"
	"github.com/3xDevOps/cloudfield/internal/memberhome"
	"github.com/3xDevOps/cloudfield/internal/protocol"
	"github.com/3xDevOps/cloudfield/internal/ptyhost"
	"github.com/3xDevOps/cloudfield/internal/runtime"
	"github.com/3xDevOps/cloudfield/internal/store"
)

// loginSignInOpenWithin is how long a sign-in agent.login.add reserved
// waits for its terminal; loginSignInProvision bounds starting its
// container; loginSignInTimeout is how long the sign-in may then run;
// loginSignInKept is how long its result waits to be collected.
const (
	loginSignInOpenWithin = protocol.AgentLoginSignInOpenWithin
	loginSignInProvision  = protocol.AgentLoginSignInProvision
	loginSignInTimeout    = protocol.AgentLoginSignInTimeout
	loginSignInKept       = 10 * time.Minute
)

// ErrNoAddedLogins refuses an added login on a server or for an agent that
// keeps none.
var ErrNoAddedLogins = errors.New("added logins require Claude Code or the shipped Codex agent. Codex also requires Docker with writable directory mounts and shared locks. Otherwise use the default login")

// ErrNoConsoleSignIn refuses a Console sign-in of an agent whose profile has
// no ConsoleLoginCommand.
var ErrNoConsoleSignIn = errors.New("no Anthropic Console sign-in")

// ErrNoStartLogin refuses a launch that names no login when none of the
// launcher's own logins serves without being named.
var ErrNoStartLogin = errors.New("none of your logins starts a session unless you name it")

// loginSignIn is the sign-in of one new login. done closes once ended is
// set, with login or err.
type loginSignIn struct {
	member domain.MemberID
	agent  string
	id     domain.LoginID
	name   string
	// shared: the add chose the login on for shares.
	shared bool
	// replaces is the added login this sign-in signs in again, read only
	// when it succeeds: everything the sign-in makes and removes is id's.
	// domain.DefaultLogin makes it a sign-in of the default login
	// (signsInDefault), and previous the login file the member's home held
	// when it was reserved.
	replaces domain.LoginID
	previous []byte
	// homeGone removes a default sign-in's home before the sign-in reads
	// as ended, so the member's next one cannot lose its own.
	homeGone sync.Once
	// ownsHome: it began to clear the member's sign-in home for its own.
	// Until then that home is what an earlier sign-in left.
	ownsHome bool
	// console: it runs the profile's ConsoleLoginCommand.
	console bool
	apiKey  bool
	// onWorker: a worker was asked to start it, so only the worker's own
	// answer says it is gone.
	onWorker bool
	// started: its terminal opened; created: this attempt made the login's
	// directory, which only it may remove; cancelled: why it was ended from
	// outside, so it must not provision further nor add a login.
	started   bool
	created   bool
	cancelled error
	ended     bool
	endsAt    time.Time
	timer     *time.Timer
	holder    *terminalSupervision
	done      chan struct{}
	login     domain.AgentLogin
	err       error
	// left is what its end could not remove.
	left  error
	added func(domain.AgentLogin)
}

var errMemberGone = errors.New("the member was removed or merged; nothing was added")

func loginSignInCreationKey(id domain.LoginID) string { return "login-signin-" + string(id) }

// addedLoginProfile is the profile member's sessions on account run agent
// with, when it can carry an added login.
func (s *Scheduler) addedLoginProfile(ctx context.Context, member, account domain.MemberID, agent string) (harness.Profile, error) {
	if s.cfg.Logins == nil || agent != "claude" && agent != "codex" {
		return harness.Profile{}, ErrNoAddedLogins
	}
	if agent == "codex" {
		if member != account {
			return harness.Profile{}, errors.New("only the owner can use a named Codex login")
		}
		if err := s.codexLoginRuntime(ctx); err != nil {
			return harness.Profile{}, err
		}
	}
	profile, _, err := s.launchProfile(ctx, member, account, agent)
	if err != nil {
		return harness.Profile{}, err
	}
	return profile, carriesAddedLogin(profile)
}

// carriesAddedLogin refuses a profile with no place for an added login: an
// agent definition that names its own executable has no account
// configuration to copy and no sign-in command.
func carriesAddedLogin(profile harness.Profile) error {
	if profile.Name == "codex" && profile.LoginCommand != "" {
		return nil
	}
	if profile.AccountConfig == nil || profile.LoginCommand == "" {
		return fmt.Errorf("%w: this server runs %s from its --agent-definitions entry, whose executable leaves no place for an added login; use the default login, or the server's operator removes executable from that entry, or the entry, to use added logins", ErrNoAddedLogins, profile.Name)
	}
	return nil
}

// signInCommand is the argv of profile's sign-in: its Anthropic Console one
// when console is set.
func signInCommand(profile harness.Profile, console bool) ([]string, error) {
	if !console {
		return strings.Fields(profile.LoginCommand), nil
	}
	if profile.ConsoleLoginCommand == "" {
		return nil, fmt.Errorf("%w for %s on this server; sign in without console", ErrNoConsoleSignIn, profile.Name)
	}
	return strings.Fields(profile.ConsoleLoginCommand), nil
}

// refuseConsole refuses a Console sign-in of agent member's sessions have no
// Console sign-in command for.
func (s *Scheduler) refuseConsole(ctx context.Context, member domain.MemberID, agent string, console bool) error {
	if !console {
		return nil
	}
	profile, err := s.addedLoginProfile(ctx, member, member, agent)
	if err != nil {
		return err
	}
	_, err = signInCommand(profile, console)
	return err
}

// AddedLoginsRefusal is why no added login of agent can start member's own
// sessions on this server, in words a person reads; empty when one can.
func (s *Scheduler) AddedLoginsRefusal(ctx context.Context, member domain.MemberID, agent string) string {
	if err := cmp.Or(s.refuseOnWorkers(agent, "", false), s.refuseAddedLogins(ctx, member, agent)); err != nil {
		return err.Error()
	}
	return ""
}

// refuseAddedLogins refuses a sign-in no added login of agent could start
// member's own sessions after.
func (s *Scheduler) refuseAddedLogins(ctx context.Context, member domain.MemberID, agent string) error {
	if _, err := s.addedLoginProfile(ctx, member, member, agent); err != nil {
		return err
	}
	return nil
}

// BeginLoginSignIn reserves a new login of agent named name for member and
// returns its id; the terminal opened with that id runs the sign-in. A
// member runs one sign-in at a time. The login is added on for shares when
// shared is true, unless it is billed per use. console runs the agent's
// Anthropic Console sign-in. added, when set, is called with the login once
// the sign-in adds it.
func (s *Scheduler) BeginLoginSignIn(ctx context.Context, member domain.MemberID, agent, name string, shared, console bool, added func(domain.AgentLogin)) (domain.LoginID, error) {
	if err := s.refuseAddedLogins(ctx, member, agent); err != nil {
		return "", err
	}
	if agent == "codex" && (shared || console) {
		return "", errors.New("named Codex logins are private and do not support Console")
	}
	if err := s.refuseConsole(ctx, member, agent, console); err != nil {
		return "", err
	}
	if err := s.checkNewLoginName(ctx, member, agent, name); err != nil {
		return "", err
	}
	return s.beginLoginSignIn(&loginSignIn{member: member, agent: agent, name: name, shared: shared, console: console, added: added})
}

func (s *Scheduler) checkNewLoginName(ctx context.Context, member domain.MemberID, agent, name string) error {
	if err := domain.ValidateLoginName(name); err != nil {
		return err
	}
	logins, err := s.cfg.Store.ListAgentLogins(ctx, member, agent)
	if err != nil {
		return err
	}
	for _, l := range logins {
		if l.Name == name {
			if agent == "codex" {
				return codexLoginNameTaken(name)
			}
			return &loginError{store.ErrConflict, fmt.Sprintf("you already have a login named %q; choose another name", name)}
		}
	}
	return nil
}

// BeginLoginReplace reserves a sign-in that signs member's added login
// replaces of agent in again, as BeginLoginSignIn does a new one. The
// sign-in runs under an id of its own; when it succeeds its files replace
// the login's, which keeps its id, name, place and switches. console runs
// the agent's Anthropic Console sign-in. replaced, when set, is called with
// the login once that happened.
func (s *Scheduler) BeginLoginReplace(ctx context.Context, member domain.MemberID, agent string, replaces domain.LoginID, console bool, replaced func(domain.AgentLogin)) (domain.LoginID, error) {
	if replaces == domain.DefaultLogin && s.cfg.ScopedSessions {
		return s.beginDefaultSignIn(ctx, member, agent, console, replaced)
	}
	if err := s.refuseAddedLogins(ctx, member, agent); err != nil {
		return "", err
	}
	logins, err := s.cfg.Store.ListAgentLogins(ctx, member, agent)
	if err != nil {
		return "", err
	}
	i := slices.IndexFunc(logins, func(l domain.AgentLogin) bool { return l.ID == replaces && l.ID.Added() })
	if i < 0 {
		return "", &loginError{store.ErrNotFound, fmt.Sprintf("you have no login %q", replaces)}
	}
	if agent == "codex" {
		if err = s.codexReplaceReady(ctx, member, replaces, memberhome.LoginSubscription); err != nil {
			return "", err
		}
	}
	if console, err = s.replaceConsole(member, agent, logins[i], console); err != nil {
		return "", err
	}
	if err := s.refuseConsole(ctx, member, agent, console); err != nil {
		return "", err
	}
	return s.beginLoginSignIn(&loginSignIn{member: member, agent: agent, name: logins[i].Name, replaces: replaces, console: console, added: replaced})
}

// replaceConsole is whether signing login in again runs the Console
// sign-in: the kind login recorded decides, since a client that predates
// console sends none, and asked is used only when the kind is unknown. A
// Console sign-in asked for a subscription login is refused.
func (s *Scheduler) replaceConsole(member domain.MemberID, agent string, login domain.AgentLogin, asked bool) (bool, error) {
	recorded, err := s.cfg.Logins.Identity(member, agent, login.ID)
	if err != nil {
		return asked, nil
	}
	switch recorded.Kind {
	case memberhome.LoginConsole:
		return true, nil
	case memberhome.LoginSubscription:
		if asked {
			return false, fmt.Errorf("%w: your login %q is a subscription login, so it signs in again with a subscription; add an Anthropic Console login as a new login", ErrNoConsoleSignIn, login.Name)
		}
	}
	return asked, nil
}

func (s *Scheduler) beginLoginSignIn(sign *loginSignIn) (domain.LoginID, error) {
	if err := s.refuseOnWorkers(sign.agent, sign.replaces, sign.console); err != nil {
		return "", err
	}
	id, err := store.NewLoginID()
	if err != nil {
		return "", err
	}
	member := sign.member
	sign.id, sign.done, sign.endsAt = id, make(chan struct{}), time.Now().Add(loginSignInOpenWithin)
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.signInSweeps[member] {
		return "", &loginError{store.ErrConflict, "what an earlier sign-in left is being removed; sign in again in a moment"}
	}
	for _, other := range s.loginSignIns {
		if other.member == member && !other.ended {
			if other.apiKey {
				return "", &loginError{store.ErrConflict, "a Codex API key sign-in is in progress. Wait for it to finish, then check cloudfield agent logins codex"}
			}
			if sign.apiKey || other.agent != sign.agent {
				return "", &loginError{store.ErrConflict, fmt.Sprintf("finish the pending sign-in with cloudfield agent login %s --attach %s", other.agent, other.id)}
			}
			return "", &loginError{store.ErrConflict, fmt.Sprintf("the sign-in of login %q (%s) is still running; finish it first", other.name, other.id)}
		}
	}
	if s.loginSignIns == nil {
		s.loginSignIns = make(map[domain.LoginID]*loginSignIn)
	}
	s.loginSignIns[id] = sign
	if sign.apiKey {
		sign.started = true
		sign.holder = &terminalSupervision{member: member}
		return id, nil
	}
	sign.timer = time.AfterFunc(loginSignInOpenWithin, func() {
		s.mu.Lock()
		unopened := !sign.started
		sign.started = true
		s.mu.Unlock()
		if unopened {
			s.endLoginSignIn(sign, domain.AgentLogin{}, errors.New("the sign-in terminal was not opened in time; nothing was added"))
		}
	})
	return id, nil
}

// signInOf returns member's sign-in id; another member's reads as unknown.
// Caller holds s.mu.
func (s *Scheduler) signInOf(member domain.MemberID, id domain.LoginID) (*loginSignIn, error) {
	sign := s.loginSignIns[id]
	if sign == nil || sign.member != member {
		return nil, &loginError{store.ErrNotFound, fmt.Sprintf("no sign-in of login %s is running; check the login id the sign-in printed when it started", id)}
	}
	return sign, nil
}

// StartLoginSignIn runs the sign-in member reserved as id: it creates the
// login's directory and a container of its own that mounts the member's
// home with the new login over the default one, and runs the agent's own
// sign-in command there on a PTY session it returns. A terminal opened
// again while the sign-in runs reattaches to it. When the command ends the
// container goes, and the login is added when the agent saved one.
func (s *Scheduler) StartLoginSignIn(ctx context.Context, member domain.MemberID, id domain.LoginID, cols, rows uint) (ptyhost.SessionKey, error) {
	key := ptyhost.LoginSignInSession(member, id)
	s.mu.Lock()
	sign, err := s.signInOf(member, id)
	switch {
	case err != nil:
	case sign.apiKey:
		err = errors.New("an API key sign-in has no terminal")
	case sign.ended:
		err = &loginError{store.ErrConflict, fmt.Sprintf("the sign-in of login %s has ended; add the login again", id)}
	case sign.started && slices.Contains(s.cfg.PTY.ActiveSessions(string(key)), key):
		s.mu.Unlock()
		return key, nil
	case sign.started:
		err = &loginError{store.ErrConflict, fmt.Sprintf("the sign-in of login %s is starting; open its terminal again in a moment", id)}
	}
	if err != nil {
		s.mu.Unlock()
		return "", err
	}
	sign.started = true
	sign.timer.Stop()
	sign.endsAt = time.Now().Add(loginSignInProvision + loginSignInTimeout)
	sign.holder = &terminalSupervision{member: member}
	s.mu.Unlock()
	att, err := s.startSignInContainer(ctx, sign, cols, rows, "")
	if err == nil {
		ending := &endingAttachment{Attachment: att, end: func() { go s.finishLoginSignIn(sign) }}
		if err = s.cfg.PTY.StartSession(ctx, key, ending); err != nil {
			_ = att.Close()
		}
	}
	if err != nil {
		err = fmt.Errorf("scheduler: start the sign-in of login %s: %w", id, err)
		s.endLoginSignIn(sign, domain.AgentLogin{}, errors.Join(err, s.cleanUpSignIn(context.WithoutCancel(ctx), sign)))
		return "", err
	}
	s.mu.Lock()
	sign.endsAt = time.Now().Add(loginSignInTimeout)
	sign.timer = time.AfterFunc(loginSignInTimeout, func() {
		if removeErr := s.removeSignIn(context.Background(), sign); removeErr != nil {
			slog.Warn("scheduler: end a sign-in that ran too long", "login", id, "error", removeErr)
		}
	})
	s.mu.Unlock()
	return key, nil
}

func (s *Scheduler) startSignInContainer(ctx context.Context, sign *loginSignIn, cols, rows uint, key string) (runtime.Attachment, error) {
	if !sign.apiKey {
		ctx = context.WithoutCancel(ctx)
	}
	ctx, cancel := context.WithTimeout(ctx, loginSignInProvision)
	defer cancel()
	var profile harness.Profile
	var err error
	if sign.signsInDefault() {
		profile, err = s.defaultSignInProfile(ctx, sign.member, sign.agent)
	} else {
		profile, err = s.addedLoginProfile(ctx, sign.member, sign.member, sign.agent)
	}
	if err != nil {
		return nil, err
	}
	argv, err := signInCommand(profile, sign.console)
	if err != nil {
		return nil, err
	}
	member, err := s.cfg.Store.GetMember(ctx, sign.member)
	if err != nil {
		return nil, err
	}
	release, err := s.reserveCapacity(ctx)
	if err != nil {
		return nil, err
	}
	defer release()
	run := &domain.Run{MemberID: member.ID, AccountMemberID: member.ID, Harness: sign.agent}
	if !sign.signsInDefault() {
		if _, err = s.cfg.Logins.Add(sign.member, sign.agent, sign.id); err != nil {
			return nil, err
		}
		s.mu.Lock()
		sign.created = true
		s.mu.Unlock()
		run.AccountLogin = sign.id
	}
	// A removal that finished while the directory was made must not leave a
	// home or login recreated for a member who is gone.
	if err = s.signInGoes(ctx, sign); err != nil {
		return nil, err
	}
	// The plan makes the sign-in's home where an earlier one's was.
	if sign.signsInDefault() {
		if err = s.clearForDefaultSignIn(ctx, sign); err != nil {
			return nil, err
		}
	}
	plan, err := s.BuildEnvironmentPlan(ctx, run, nil, member, profile, EnvironmentPurposeLogin)
	if err != nil {
		return nil, err
	}
	if err = s.reserveTerminalUser(ctx, sign.holder, plan.User); err != nil {
		return nil, err
	}
	s.mu.Lock()
	if sign.holder.userReservation != nil {
		sign.holder.userReservation.owner = "the sign-in of login " + string(sign.id)
	}
	s.mu.Unlock()
	if err = s.applyRunOwnership(nil, &domain.Run{}, member.ID, plan.Mounts, plan.User); err != nil {
		return nil, err
	}
	limits, err := s.runLimits(ctx, nil)
	if err != nil {
		return nil, err
	}
	if err = s.signInGoes(ctx, sign); err != nil {
		return nil, err
	}
	if sign.apiKey {
		// Docker's managed stdin pipe runs through the CLI. A sign-in
		// needs the binary alone and has no coordination socket.
		c := s.coordinationSeam()
		if c == nil {
			return nil, errors.New("the server cannot stage the Codex API key sign-in helper")
		}
		_, bin, stageErr := c.stage()
		if stageErr != nil {
			return nil, fmt.Errorf("stage the Codex API key sign-in helper: %w", stageErr)
		}
		mounts := cliMounts(bin)
		if err = checkCoordinationMounts(mounts); err != nil {
			return nil, err
		}
		plan.Mounts = append(plan.Mounts, mounts...)
	}
	cid, err := s.startSignInSandbox(ctx, sign, runtime.Spec{
		Name:             "login-" + string(sign.id),
		Image:            plan.Image,
		Env:              plan.Env,
		WorkingDir:       plan.Home,
		Command:          assistantIdle,
		Mounts:           plan.Mounts,
		User:             plan.User,
		CreationKey:      sign.creationKey(),
		CPULimit:         limits.CPUs,
		MemoryLimitBytes: limits.MemoryBytes,
		PidsLimit:        limits.Pids,
	})
	if err != nil {
		return nil, err
	}
	if err = s.signInGoes(ctx, sign); err != nil {
		return nil, err
	}
	if sign.apiKey {
		managed, ok := s.cfg.Runtime.(runtime.ManagedExecRuntime)
		if !ok {
			return nil, ErrNoAddedLogins
		}
		command, err := managed.StartExecPipe(ctx, cid, runtime.ExecSpec{Argv: []string{"codex", "login", "--with-api-key"}, WorkingDir: plan.Home, CreationKey: "key-" + string(sign.id)})
		if err != nil {
			return nil, errors.New("could not start codex login --with-api-key")
		}
		return nil, runCodexLogin(ctx, command, key)
	}
	return s.cfg.Runtime.ExecTTY(ctx, cid, argv, plan.Home, cols, rows)
}

// signInGoes refuses to provision further a sign-in that was cancelled, or
// whose member is gone.
func (s *Scheduler) signInGoes(ctx context.Context, sign *loginSignIn) error {
	s.mu.Lock()
	cancelled := sign.cancelled
	s.mu.Unlock()
	if cancelled != nil {
		return cancelled
	}
	if _, err := s.cfg.Store.GetMember(ctx, sign.member); err != nil {
		return fmt.Errorf("the member was removed or merged; nothing was added: %w", err)
	}
	return nil
}

// cleanUpSignIn removes a sign-in's container, retrying a failed removal,
// and only once it is gone releases the member's container user and the
// sign-in's transcript. While the container may live or the transcript
// stays, nothing is added and its directory stays: the next start finds
// both by it.
func (s *Scheduler) cleanUpSignIn(ctx context.Context, sign *loginSignIn) error {
	var err error
retry:
	for wait := time.Second; ; wait *= 2 {
		if err = s.removeSignIn(ctx, sign); err == nil || wait > 4*time.Second {
			break
		}
		select {
		case <-time.After(wait):
		case <-ctx.Done():
			err = errors.Join(err, ctx.Err())
			break retry
		}
	}
	if err != nil {
		err = fmt.Errorf("its container could not be removed, so nothing was added; the server removes it at its next start: %w", err)
	} else {
		s.releaseTerminalReservation(sign.holder)
		// A sign-in of the default login keeps its home until it is
		// settled, and endLoginSignIn removes it.
		if s.cfg.ScopedSessions && !sign.signsInDefault() {
			s.removeScratch(signInScratchTag + string(sign.id))
		}
		if err = s.cfg.PTY.RemoveSessionTranscript(ctx, ptyhost.LoginSignInSession(sign.member, sign.id)); err != nil {
			err = fmt.Errorf("its terminal transcript could not be removed, so nothing was added; the server removes it at its next start: %w", err)
		}
	}
	if err != nil {
		s.mu.Lock()
		sign.created = false
		sign.left = errors.Join(sign.left, err)
		s.mu.Unlock()
	}
	return err
}

// finishLoginSignIn runs once the sign-in command ended: it removes the
// container, then adds the login the agent saved or removes its directory.
func (s *Scheduler) finishLoginSignIn(sign *loginSignIn) {
	ctx, cancel := context.WithTimeout(context.Background(), time.Minute)
	defer cancel()
	s.mu.Lock()
	sign.timer.Stop()
	s.mu.Unlock()
	if err := s.cleanUpSignIn(ctx, sign); err != nil {
		s.endLoginSignIn(sign, domain.AgentLogin{}, err)
		return
	}
	s.mu.Lock()
	cancelled, ended := sign.cancelled, sign.ended
	s.mu.Unlock()
	// Once it ended, its home may be the member's next sign-in's.
	if cancelled != nil || ended {
		s.endLoginSignIn(sign, domain.AgentLogin{}, cancelled)
		return
	}
	login, err := s.settleLoginSignIn(ctx, sign)
	s.endLoginSignIn(sign, login, err)
}

// endLoginSignIn records the sign-in's first result, removing a failed
// login's directory when this attempt created it, and forgets the sign-in
// once the result has waited long enough to be collected.
func (s *Scheduler) endLoginSignIn(sign *loginSignIn, login domain.AgentLogin, err error) {
	if sign.signsInDefault() {
		sign.homeGone.Do(func() {
			s.mu.Lock()
			owns := sign.ownsHome
			s.mu.Unlock()
			if !owns {
				return
			}
			name := signInScratchTag + string(sign.member)
			s.removeScratch(name)
			s.mu.Lock()
			left := sign.left
			s.mu.Unlock()
			if left == nil {
				return
			}
			// Its sandbox or transcript is still there, and no login
			// directory names them: the emptied home stays for the
			// scratch sweep to find them by.
			if mkErr := os.Mkdir(filepath.Join(s.scratchRoot(), name), 0o700); mkErr != nil {
				slog.Warn("scheduler: keep the home of a sign-in that left its transcript", "member", sign.member, "error", mkErr)
			}
		})
	}
	s.mu.Lock()
	ended, created := sign.ended, sign.created
	sign.ended = true
	s.mu.Unlock()
	if ended {
		return
	}
	// A directory whose container, transcript or volume stays is left for
	// the next start's reconcile, which finds them through it.
	if err != nil && created {
		if removeErr := s.removeSignInLeftovers(context.Background(), sign.member, sign.agent, sign.id); removeErr != nil {
			slog.Warn("scheduler: remove a login that was not added", "login", sign.id, "error", removeErr)
			s.mu.Lock()
			sign.left = errors.Join(sign.left, fmt.Errorf("its login directory could not be removed; the server removes it at its next start: %w", removeErr))
			s.mu.Unlock()
		}
	}
	if err == nil && sign.added != nil {
		sign.added(login)
	}
	s.mu.Lock()
	sign.login, sign.err = login, err
	close(sign.done)
	s.mu.Unlock()
	// A merge that committed while the login was added gave its row to the
	// survivor and left the directory, which its reconcile skipped then.
	// Close cancels this reconcile and waits for it, so nothing of the
	// sign-in works on the store once Close has returned.
	s.mu.Lock()
	reconcile := err == nil && s.superCtx.Err() == nil
	if reconcile {
		s.wg.Add(1)
	}
	s.mu.Unlock()
	if reconcile {
		defer s.wg.Done()
		ctx, cancel := context.WithTimeout(s.superCtx, time.Minute)
		defer cancel()
		if reconcileErr := s.ReconcileLogins(ctx, sign.member); reconcileErr != nil && s.superCtx.Err() == nil {
			slog.Warn("scheduler: reconcile the logins of a finished sign-in", "login", sign.id, "error", reconcileErr)
		}
	}
	time.AfterFunc(loginSignInKept, func() {
		s.mu.Lock()
		if s.loginSignIns[sign.id] == sign {
			delete(s.loginSignIns, sign.id)
		}
		s.mu.Unlock()
	})
}

// EndLoginSignIns ends member's running sign-ins, before the member is
// removed or merged into another: each one's container goes, and the login
// it would have added is refused once the member is gone.
func (s *Scheduler) EndLoginSignIns(ctx context.Context, member domain.MemberID) error {
	s.mu.Lock()
	var running []*loginSignIn
	for _, sign := range s.loginSignIns {
		if sign.member == member && !sign.ended {
			running = append(running, sign)
		}
	}
	s.mu.Unlock()
	var errs []error
	for _, sign := range running {
		errs = append(errs, s.cancelLoginSignIn(ctx, sign, errMemberGone))
	}
	return errors.Join(errs...)
}

// cancelLoginSignIn ends sign for reason: one whose terminal never opened
// ends here, and a started one's container goes, which ends it.
func (s *Scheduler) cancelLoginSignIn(ctx context.Context, sign *loginSignIn, reason error) error {
	s.mu.Lock()
	started := sign.started
	sign.started, sign.cancelled = true, reason
	s.mu.Unlock()
	if !started {
		s.endLoginSignIn(sign, domain.AgentLogin{}, reason)
		return nil
	}
	return s.removeSignIn(ctx, sign)
}

// CancelLoginSignIn ends member's sign-in id, unless it is ending already,
// and waits for the end. It fails when the sign-in added its login first,
// and names what the end could not remove.
func (s *Scheduler) CancelLoginSignIn(ctx context.Context, member domain.MemberID, agent string, id domain.LoginID) error {
	s.mu.Lock()
	sign, err := s.signInOf(member, id)
	if err == nil && sign.agent != agent {
		err = &loginError{store.ErrNotFound, fmt.Sprintf("no sign-in of a %s login %s", agent, id)}
	}
	ending := err == nil && sign.ended
	s.mu.Unlock()
	if err != nil {
		return err
	}
	if !ending {
		reason := errors.New("the sign-in was cancelled; nothing was added")
		if sign.agent == "codex" && !sign.apiKey && !sign.signsInDefault() {
			reason = fmt.Errorf("the Codex device sign-in was cancelled. Retry with %s", sign.codexDeviceCommand())
		}
		if err := s.cancelLoginSignIn(ctx, sign, reason); err != nil {
			return fmt.Errorf("scheduler: cancel the sign-in of login %s: %w", id, err)
		}
	}
	wait := time.NewTimer(protocol.AgentLoginCancelWait)
	defer wait.Stop()
	select {
	case <-sign.done:
	case <-wait.C:
		return fmt.Errorf("scheduler: the sign-in of login %s was cancelled and is still ending; agent.login.list shows it until it ends", id)
	case <-ctx.Done():
		return ctx.Err()
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	switch {
	case sign.err == nil && sign.replaces != "":
		return &loginError{store.ErrConflict, fmt.Sprintf("the sign-in of login %s finished first and signed your login %q in again", id, sign.login.Name)}
	case sign.err == nil:
		return &loginError{store.ErrConflict, fmt.Sprintf("the sign-in of login %s finished first and added login %q; remove that login to undo it", id, sign.name)}
	case sign.left != nil:
		return fmt.Errorf("scheduler: the sign-in of login %s was cancelled, but %w", id, sign.left)
	}
	return nil
}

// RunningLoginSignIn is member's running sign-in of a login of agent,
// nil when there is none.
func (s *Scheduler) RunningLoginSignIn(member domain.MemberID, agent string) *protocol.AgentLoginSignIn {
	s.mu.Lock()
	defer s.mu.Unlock()
	for _, sign := range s.loginSignIns {
		if sign.member == member && sign.agent == agent && !sign.ended && !sign.apiKey {
			return &protocol.AgentLoginSignIn{LoginID: string(sign.id), Name: sign.name, Replaces: string(sign.replaces), Console: sign.console, EndsAt: sign.endsAt}
		}
	}
	return nil
}

// settleLoginSignIn adds the login the sign-in saved, or replaces the login
// it signs in again. It refuses a Console API key, a login that never
// signed in and one of an account the member already has another login of.
func (s *Scheduler) settleLoginSignIn(ctx context.Context, sign *loginSignIn) (domain.AgentLogin, error) {
	if sign.signsInDefault() {
		return s.settleDefaultSignIn(sign)
	}
	identity, err := s.cfg.Logins.Inspect(sign.member, sign.agent, sign.id)
	if err != nil {
		return domain.AgentLogin{}, err
	}
	if !identity.PerUse() && s.cfg.Operator.Current().Settings.KeysOnly(sign.agent, true, false) {
		return domain.AgentLogin{}, errors.New("added logins set by your operator")
	}
	if sign.agent == "codex" {
		return s.settleCodex(ctx, sign, identity)
	}
	switch identity.Kind {
	case "":
		return domain.AgentLogin{}, errors.New("the sign-in ended before Claude Code saved a login; nothing was added")
	case memberhome.LoginAPIKey:
		return domain.AgentLogin{}, errors.New("the sign-in saved an Anthropic Console API key, which Cloudfield does not keep as an added login: Claude Code copies it into backups in your home, where it would outlive the login. Keep the key as your default login or as a workspace secret (docs/harnesses.md#use-an-api-key); nothing was added")
	}
	defer s.LockLogins(sign.member)()
	logins, err := s.cfg.Store.ListAgentLogins(ctx, sign.member, sign.agent)
	if err != nil {
		return domain.AgentLogin{}, err
	}
	var replaced domain.AgentLogin
	var recorded memberhome.LoginIdentity
	if sign.replaces != "" {
		if replaced, recorded, err = s.replaceable(sign, identity, logins); err != nil {
			return domain.AgentLogin{}, err
		}
	}
	same := func(name string) error {
		if sign.replaces != "" {
			return fmt.Errorf("this sign-in is the account and organisation your login %q is signed in to, so your login %q was not signed in again; sign in to the account it holds", name, replaced.Name)
		}
		return fmt.Errorf("this sign-in is the account and organisation your login %q is signed in to, so it was not added; sign in to another account to add a login", name)
	}
	unread := func(name string, err error) error {
		return fmt.Errorf("your login %q could not be read to check this sign-in is another account, so it was not added: %w", name, err)
	}
	def, err := s.cfg.Homes.DefaultIdentity(sign.member, sign.agent)
	if err != nil {
		return domain.AgentLogin{}, unread(string(domain.DefaultLogin), err)
	}
	if def.Kind != "" && identity.SameAccount(def) {
		return domain.AgentLogin{}, same(string(domain.DefaultLogin))
	}
	for _, l := range logins {
		if !l.ID.Added() || l.ID == sign.replaces {
			continue
		}
		other, otherErr := s.cfg.Logins.Identity(sign.member, sign.agent, l.ID)
		if errors.Is(otherErr, fs.ErrNotExist) {
			// A row whose directory is gone holds no login to duplicate.
			continue
		}
		if otherErr != nil {
			return domain.AgentLogin{}, unread(l.Name, otherErr)
		}
		if identity.SameAccount(other) {
			return domain.AgentLogin{}, same(l.Name)
		}
	}
	if sign.replaces != "" {
		return s.replaceLogin(ctx, sign, identity, recorded, replaced)
	}
	if err = s.cfg.Logins.Settle(sign.member, sign.agent, sign.id, identity); err != nil {
		return domain.AgentLogin{}, err
	}
	login, err := s.cfg.Store.AddAgentLogin(ctx, domain.AgentLogin{
		MemberID: sign.member, Agent: sign.agent, ID: sign.id, Name: sign.name, CreatedAt: time.Now().UTC(),
		// A teammate's session on a login billed per use spends its owner's
		// money, so only the owner puts one in a share.
		Shared: sign.shared && !identity.PerUse(),
	}, s.addedLoginPlace(sign, identity, logins))
	switch {
	case errors.Is(err, store.ErrConflict):
		return domain.AgentLogin{}, fmt.Errorf("the name %q was taken while you signed in; add the login again under another name", sign.name)
	case errors.Is(err, store.ErrNotFound):
		return domain.AgentLogin{}, errors.New("the member was removed or merged while signing in; nothing was added")
	}
	return login, err
}

// addedLoginPlace is the login a new one goes just before: a subscription
// login goes last among the subscription logins, before the first login
// billed per use, and one billed per use goes last of all ("").
func (s *Scheduler) addedLoginPlace(sign *loginSignIn, identity memberhome.LoginIdentity, logins []domain.AgentLogin) domain.LoginID {
	if identity.PerUse() {
		return ""
	}
	if len(logins) == 0 {
		logins = []domain.AgentLogin{{ID: domain.DefaultLogin}}
	}
	for _, l := range logins {
		var other memberhome.LoginIdentity
		var err error
		if l.ID.Added() {
			other, err = s.cfg.Logins.Identity(sign.member, sign.agent, l.ID)
		} else {
			other, err = s.cfg.Homes.DefaultIdentity(sign.member, sign.agent)
		}
		if err == nil && other.PerUse() {
			return l.ID
		}
	}
	return ""
}

// LoginSignInResult waits for member's sign-in id to end and returns the
// login it added, or why it added none.
func (s *Scheduler) LoginSignInResult(ctx context.Context, member domain.MemberID, agent string, id domain.LoginID) (domain.AgentLogin, error) {
	s.mu.Lock()
	sign, err := s.signInOf(member, id)
	if err == nil && sign.agent != agent {
		err = &loginError{store.ErrNotFound, fmt.Sprintf("no sign-in of a %s login %s", agent, id)}
	}
	s.mu.Unlock()
	if err != nil {
		return domain.AgentLogin{}, err
	}
	select {
	case <-sign.done:
	case <-ctx.Done():
		return domain.AgentLogin{}, ctx.Err()
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	return sign.login, sign.err
}

// endingAttachment calls end once, when the process's output ends or the
// attachment closes.
type endingAttachment struct {
	runtime.Attachment
	once sync.Once
	end  func()
}

func (a *endingAttachment) Stdout() io.Reader { return endingReader{a.Attachment.Stdout(), a} }

func (a *endingAttachment) Close() error {
	err := a.Attachment.Close()
	a.once.Do(a.end)
	return err
}

type endingReader struct {
	io.Reader
	a *endingAttachment
}

func (r endingReader) Read(p []byte) (int, error) {
	n, err := r.Reader.Read(p)
	if err != nil {
		r.a.once.Do(r.a.end)
	}
	return n, err
}

// ReconcileLogins makes the login directories match the rows: a directory
// a merge gave another member moves to them, and one with no row, a
// sign-in that ended or that the server stopped during, goes with its
// container, transcript and volume. A directory stays while any of them
// may, so a later reconcile finds them again. What a sign-in again kept
// beside a login goes once no container may mount it.
func (s *Scheduler) ReconcileLogins(ctx context.Context, member domain.MemberID) error {
	if s.cfg.Logins == nil {
		return nil
	}
	stored, err := s.cfg.Logins.List(member)
	if err != nil {
		return err
	}
	var errs []error
	for _, l := range stored {
		s.mu.Lock()
		sign := s.loginSignIns[l.ID]
		running := (sign != nil && !sign.ended) || s.loginImports[l.ID]
		s.mu.Unlock()
		if running {
			continue
		}
		errs = append(errs, s.reconcileLogin(ctx, l))
	}
	return errors.Join(errs...)
}

// reconcileLogin makes login l's directories match its row, under the
// lock a sign-in again holds from reading the rows until Renew has moved a
// directory in and named it, so a reconcile neither takes that directory
// for an old one nor moves the login half renewed.
func (s *Scheduler) reconcileLogin(ctx context.Context, l memberhome.StoredLogin) error {
	defer s.LockLogins(l.Member)()
	owner, err := s.cfg.Store.AgentLoginOwner(ctx, l.Agent, l.ID)
	switch {
	case errors.Is(err, store.ErrNotFound):
		if removeErr := s.removeSignInLeftovers(ctx, l.Member, l.Agent, l.ID); removeErr != nil {
			return fmt.Errorf("login %s: %w", l.ID, removeErr)
		}
		return nil
	case err != nil:
		return fmt.Errorf("login %s: %w", l.ID, err)
	case owner != l.Member:
		// Moved, the directory no longer names the volume of its old
		// path, so it stays until that volume goes.
		if err := s.RemoveLoginVolume(ctx, l.Member, l.Agent, l.ID); err != nil {
			return err
		}
		return s.cfg.Logins.Move(l.Member, owner, l.Agent, l.ID)
	default:
		return s.dropKept(ctx, l.Member, l.Agent, l.ID)
	}
}

// removeSignInLeftovers removes what a sign-in of login id that added no
// login left: its container, its transcript, its volume, and last its
// directory, which stays on any failure so the next reconcile finds the
// rest by it.
func (s *Scheduler) removeSignInLeftovers(ctx context.Context, member domain.MemberID, agent string, id domain.LoginID) error {
	if err := s.removeByCreationKey(ctx, loginSignInCreationKey(id)); err != nil {
		return err
	}
	if s.cfg.PTY != nil {
		if err := s.cfg.PTY.RemoveSessionTranscript(ctx, ptyhost.LoginSignInSession(member, id)); err != nil {
			return err
		}
	}
	if err := s.RemoveLoginVolume(ctx, member, agent, id); err != nil {
		return err
	}
	return s.cfg.Logins.Remove(member, agent, id)
}

// RemoveLoginVolume removes the volume the subpath mounts of member's login
// id of agent come from, which removing their containers leaves; the
// runtime refuses it while a container still uses it.
func (s *Scheduler) RemoveLoginVolume(ctx context.Context, member domain.MemberID, agent string, id domain.LoginID) error {
	remover, ok := s.cfg.Runtime.(subpathVolumeRemover)
	if !ok {
		return nil
	}
	dir, err := s.cfg.Logins.Path(member, agent, id)
	if err != nil {
		return err
	}
	return remover.RemoveSubpathVolume(ctx, dir)
}
