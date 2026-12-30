package scheduler

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"log/slog"
	"maps"
	"os"
	"path"
	"path/filepath"
	"slices"
	"strings"
	"time"

	"github.com/cloudfield-ai/cloudfield/internal/domain"
	"github.com/cloudfield-ai/cloudfield/internal/fallback"
	"github.com/cloudfield-ai/cloudfield/internal/harness"
	"github.com/cloudfield-ai/cloudfield/internal/memberhome"
	"github.com/cloudfield-ai/cloudfield/internal/permissions"
	"github.com/cloudfield-ai/cloudfield/internal/quota"
	"github.com/cloudfield-ai/cloudfield/internal/runtime"
)

// addedLoginMounts covers the default Codex directory or Claude Code's
// three stores: the subscription sign-in file, the
// Anthropic profile directory, and a copy of the member's configuration
// without the account keys. A
// sign-in's copy is scratch in the login's directory, and Claude Code's
// backups of it stay there too, out of the member's home.
func (s *Scheduler) addedLoginMounts(run *domain.Run, launcher domain.MemberID, profile harness.Profile, home string, env map[string]string, purpose EnvironmentPurpose, isolated bool) ([]runtime.Mount, error) {
	if s.cfg.Logins == nil {
		return nil, fmt.Errorf("scheduler: %w", ErrNoAddedLogins)
	}
	if err := carriesAddedLogin(profile); err != nil {
		return nil, fmt.Errorf("scheduler: %w", err)
	}
	defer s.LockLogins(run.AccountMemberID)()
	dir, err := s.cfg.Logins.Path(run.AccountMemberID, profile.Name, run.AccountLogin)
	if err != nil {
		return nil, err
	}
	if info, statErr := os.Lstat(dir); statErr != nil || !info.IsDir() {
		return nil, fmt.Errorf("scheduler: login %s has no directory on this server; it was removed", run.AccountLogin)
	}
	if profile.Name == "codex" {
		if launcher != run.AccountMemberID || isolated {
			return nil, errors.New("a named Codex login requires its owner's Default or Root session")
		}
		if err = s.checkCodexPlan(run, env, purpose); err != nil {
			return nil, err
		}
		if err = s.cfg.Homes.PrepareLoginMountpoint(launcher, memberhome.CodexHome, true); err != nil {
			return nil, err
		}
		target := path.Join(home, memberhome.CodexHome)
		env["CODEX_HOME"] = target
		kind := runtime.MountCodexLogin
		if purpose == EnvironmentPurposeLogin {
			kind = runtime.MountCodexSignIn
		}
		return []runtime.Mount{{HostPath: dir, Subpath: memberhome.CodexHome, ContainerPath: target, Kind: kind}}, nil
	}
	member := launcher
	// A session's login is mounted by what its files hold now, which must
	// still be what it signed in as: a session could plant another kind of
	// sign-in in a directory it could write.
	console, subscription := false, false
	if purpose != EnvironmentPurposeLogin {
		recorded, idErr := s.cfg.Logins.Identity(run.AccountMemberID, profile.Name, run.AccountLogin)
		if idErr != nil {
			return nil, idErr
		}
		shape, shapeErr := s.cfg.Logins.Inspect(run.AccountMemberID, profile.Name, run.AccountLogin)
		if shapeErr != nil {
			return nil, shapeErr
		}
		switch shape.Kind {
		case recorded.Kind:
		case "":
			return nil, fmt.Errorf("scheduler: %w: login %s: %s", ErrSignedOut, run.AccountLogin, noSignInNow)
		default:
			return nil, fmt.Errorf("scheduler: login %s no longer holds the %s sign-in it was added with; its owner uses Sign in again on the Agents page, or removes it and adds it again", run.AccountLogin, recorded.Kind)
		}
		// Checked again on the variables this plan sets and the home's
		// settings: one added after the launch was admitted would pay instead
		// of the login.
		if payer := s.payer(env, launcher, profile.Name, run.Mode); payer != "" {
			return nil, EnvironmentPays(run.AccountLogin, payer)
		}
		if shape.Kind == memberhome.LoginAPIKey {
			key, keyErr := s.cfg.Logins.APIKey(run.AccountMemberID, run.AccountLogin)
			if keyErr != nil {
				return nil, fmt.Errorf("scheduler: %w", keyErr)
			}
			env[claudeAPIKey] = key
			profile = approvingAPIKey(profile, key)
		}
		// Empty, not absent: an image's own ENV would fill an absent one.
		for _, key := range append(slices.Clone(profile.EnvPassthrough), SignInKeys(profile.Name, run.Mode)...) {
			if _, set := env[key]; !set {
				env[key] = ""
			}
		}
		console, subscription = shape.Kind == memberhome.LoginConsole, shape.Kind == memberhome.LoginSubscription
		if isolated && console {
			return nil, errors.New("scheduler: an Isolated session cannot use a Console login: it is a whole directory the session could change for later sessions; launch it at Default, or on another login")
		}
	}
	paths, err := profile.LoginPaths()
	if err != nil || len(paths) != 1 {
		return nil, fmt.Errorf("scheduler: %s has no single login file to mount an added login over", profile.Name)
	}
	if err = s.cfg.Homes.PrepareLoginMountpoint(member, paths[0], false); err != nil {
		return nil, fmt.Errorf("scheduler: %w", err)
	}
	if err = s.cfg.Homes.PrepareLoginMountpoint(member, memberhome.AnthropicProfileDir, true); err != nil {
		return nil, fmt.Errorf("scheduler: %w", err)
	}
	// Subpath mounts: the runtime checks each one's inode in the container
	// before the agent starts, so a dropped mount fails the launch instead of
	// signing the agent in with the default login under this one's name.
	// A store the login does not use is read-only, so nothing can plant
	// a sign-in of the other kind there.
	sign := purpose == EnvironmentPurposeLogin
	mounts := []runtime.Mount{
		s.pinned(runtime.Mount{HostPath: dir, Subpath: memberhome.LoginCredentials, ContainerPath: path.Join(home, paths[0]), ReadOnly: !sign && !subscription}),
		{HostPath: dir, Subpath: memberhome.LoginAnthropic, ContainerPath: path.Join(home, memberhome.AnthropicProfileDir), ReadOnly: !sign && !console},
	}
	configDir := filepath.Join(s.accountConfigRoot(), string(run.ID))
	if purpose == EnvironmentPurposeLogin {
		configDir = dir
		backups := path.Join(profile.AccountConfig.Dir, memberhome.LoginBackups)
		if err = os.Mkdir(filepath.Join(dir, memberhome.LoginBackups), 0o700); err != nil && !errors.Is(err, os.ErrExist) {
			return nil, fmt.Errorf("scheduler: %w", err)
		}
		if err = s.cfg.Homes.PrepareLoginMountpoint(member, backups, true); err != nil {
			return nil, fmt.Errorf("scheduler: %w", err)
		}
		mounts = append(mounts, runtime.Mount{HostPath: dir, Subpath: memberhome.LoginBackups, ContainerPath: path.Join(home, backups)})
	}
	config, err := s.accountConfigMounts(configDir, member, profile, home, true, s.cfg.ScopedSessions && purpose == EnvironmentPurposeLogin)
	if err != nil {
		return nil, err
	}
	if purpose != EnvironmentPurposeLogin {
		if err = writeFileIn(configDir, accountConfigVolume, nil); err != nil {
			return nil, fmt.Errorf("scheduler: mark the session's account config volume: %w", err)
		}
	}
	for i, m := range config {
		if !m.ReadOnly {
			config[i].HostPath, config[i].Subpath = filepath.Dir(m.HostPath), filepath.Base(m.HostPath)
		}
	}
	env[profile.AccountConfig.Env] = path.Join(home, profile.AccountConfig.Dir)
	env["ANTHROPIC_CONFIG_DIR"] = path.Join(home, memberhome.AnthropicProfileDir)
	// The login's own profile is its directory's active one; a workspace
	// variable or image ENV naming another would sign Claude Code in with
	// none. Claude Code reads an empty one as unset.
	env["ANTHROPIC_PROFILE"] = ""
	return append(mounts, config...), nil
}

// claudeAPIKey is the variable a session on an API key login gets the key
// in: Claude Code writes a key it is given in its configuration to that
// file's backups in the home, and one from the environment to no file.
const claudeAPIKey = "ANTHROPIC_API_KEY"

// approvingAPIKey is profile with key approved in the session's copy of the
// configuration: Claude Code asks before it uses a key from the environment,
// and knows an approved one by its last 20 characters.
func approvingAPIKey(profile harness.Profile, key string) harness.Profile {
	file := profile.AccountConfig.File
	state := maps.Clone(profile.BorrowedState[file])
	if state == nil {
		state = map[string]any{}
	}
	state["customApiKeyResponses"] = map[string][]string{"approved": {key[max(0, len(key)-20):]}}
	profile.BorrowedState = maps.Clone(profile.BorrowedState)
	if profile.BorrowedState == nil {
		profile.BorrowedState = map[string]map[string]any{}
	}
	profile.BorrowedState[file] = state
	return profile
}

// addedLoginPath reports whether host is where an added login's subpath
// mounts come from, and whose ownership pass hands them over: owner's, for
// a directory of owner's logins, or the session's own, empty, for its copy
// of the configuration. Only what such a mount exposes is handed to the
// container's user, never the directory around it.
func (s *Scheduler) addedLoginPath(host string) (owner domain.MemberID, ok bool) {
	if rel, err := filepath.Rel(s.accountConfigRoot(), host); err == nil && rel != "." && filepath.IsLocal(rel) {
		return "", true
	}
	root := loginsRoot(s.cfg.Logins)
	if rel, err := filepath.Rel(root, host); root != "" && err == nil && rel != "." && filepath.IsLocal(rel) {
		first, _, _ := strings.Cut(filepath.ToSlash(rel), "/")
		return domain.MemberID(first), true
	}
	return "", false
}

func loginsRoot(l *memberhome.Logins) string {
	if l == nil {
		return ""
	}
	return l.Root()
}

// AddedLoginProblem is why an added login cannot sign its agent in, read
// from its own files; empty when it can. It is one of a fixed set of
// sentences and never carries what the files hold.
func AddedLoginProblem(logins *memberhome.Logins, account domain.Account, agent string) (string, error) {
	identity, err := logins.Inspect(account.Member, agent, account.Login)
	if err != nil {
		return "", err
	}
	if agent == "codex" {
		recorded, err := logins.Identity(account.Member, agent, account.Login)
		if err != nil {
			return "", err
		}
		if identity.Kind == "" {
			return noSignInNow, nil
		}
		if identity != recorded {
			return "the named Codex login changed account or billing method", nil
		}
	}
	switch identity.Kind {
	case memberhome.LoginConsole, memberhome.LoginAPIKey:
		return "", nil
	case memberhome.LoginSubscription:
		data, err := logins.ReadCredential(account.Member, agent, account.Login, 1<<20)
		if err != nil {
			return "", err
		}
		return quota.LoginProblem(agent, data, time.Now()), nil
	}
	return noSignInNow, nil
}

// noSignInNow is why a login whose files hold no sign-in cannot serve: a
// session on it may be rewriting its file in place as it refreshes, or the
// login was signed out.
const noSignInNow = "it holds no sign-in right now; a session on it may be refreshing it, so launch again; a login that stays so was signed out"

// loginRefusal is why a session in member's home, Isolated or not, may not
// run on login unless its owner names it, its automatic switch apart: it is
// not open to member, cannot sign in, or cannot be mounted. It is empty
// when the login is eligible. It reads member homes, login directories and
// the store only, and leaves where the agent's installation comes from to
// the caller.
func (s *Scheduler) loginRefusal(ctx context.Context, member domain.MemberID, login domain.Account, harnessName string, isolated bool) (string, error) {
	if err := s.operatorLogin(member, login, harnessName); err != nil {
		return err.Error(), nil
	}
	if login.Login.Added() {
		return s.addedLoginRefusal(ctx, member, login, harnessName, isolated)
	}
	if s.cfg.Homes == nil {
		return "", nil
	}
	profile, _, err := s.launchProfile(ctx, member, login.Member, harnessName)
	if err != nil {
		return "", err
	}
	if problem, blocks, loginErr := s.LoginProblem(member, login.Member, harnessName, profile); loginErr == nil && blocks {
		return problem, nil
	}
	// Beside added logins, a default login that cannot sign in would start
	// the agent signed out while another login could serve.
	if added, err := s.keepsAddedLogin(ctx, harnessName, login.Member); err != nil || !added {
		return "", err
	}
	return s.defaultSignInProblem(login.Member, harnessName, profile)
}

// keepsAddedLogin reports whether any of members keeps an added login of
// agent.
func (s *Scheduler) keepsAddedLogin(ctx context.Context, agent string, members ...domain.MemberID) (bool, error) {
	if agent == "codex" {
		return false, nil
	}
	for _, member := range members {
		logins, err := s.cfg.Store.ListAgentLogins(ctx, member, agent)
		if err != nil {
			return false, err
		}
		if slices.ContainsFunc(logins, func(l domain.AgentLogin) bool { return l.ID.Added() }) {
			return true, nil
		}
	}
	return false, nil
}

// defaultSignInProblem is why member's default login of agent, which
// profile describes, cannot sign it in; empty when it can. It holds no
// sign-in at all: no login file Cloudfield reads, and no apiKeyHelper or
// variable that signs agent in set in ~/.claude/settings.json. Or its
// subscription sign-in file is signed out, which Claude Code sends all the
// same, ahead of a Console sign-in beside it. Files it cannot read are an
// errLoginUnread.
func (s *Scheduler) defaultSignInProblem(member domain.MemberID, agent string, profile harness.Profile) (string, error) {
	identity, err := s.cfg.Homes.DefaultIdentity(member, agent)
	if err != nil && identity.Kind != memberhome.LoginSubscription {
		return "", fmt.Errorf("%w: %w", errLoginUnread, err)
	}
	var problem string
	switch identity.Kind {
	case "":
		problem = "it holds no sign-in"
	case memberhome.LoginSubscription:
		problem, _ = s.signInFileProblem(member, agent, profile)
	}
	if problem == "" {
		return "", nil
	}
	key, err := s.settingsSignIn(member, agent, nil)
	if err != nil {
		return "", fmt.Errorf("%w: %w", errLoginUnread, err)
	}
	if key != "" {
		return "", nil
	}
	return problem, nil
}

// errLoginUnread marks a default login whose files cannot be read to tell
// whether it signs in. A launch that names no login starts on it in its
// place, counting its usage unknown.
var errLoginUnread = errors.New("its files cannot be read")

// addedLoginRefusal is loginRefusal for an added login: it must still
// exist, have mounts the
// session can take and the runtime can verify, and sign in.
func (s *Scheduler) addedLoginRefusal(ctx context.Context, member domain.MemberID, account domain.Account, agent string, isolated bool) (string, error) {
	if _, err := s.addedLoginProfile(ctx, member, account.Member, agent); err != nil {
		return err.Error(), nil
	}
	logins, err := s.cfg.Store.ListAgentLogins(ctx, account.Member, agent)
	if err != nil {
		return "", err
	}
	i := slices.IndexFunc(logins, func(l domain.AgentLogin) bool { return l.ID == account.Login })
	if i < 0 {
		return "it is not open to you", nil
	}
	if refusal, err := s.addedLoginUnmountable(account, agent, isolated); err != nil || refusal != "" {
		return refusal, err
	}
	return AddedLoginProblem(s.cfg.Logins, account, agent)
}

// addedLoginUnmountable is why a session, Isolated or not, cannot mount
// account's added login: its files no longer hold the kind of sign-in it
// was added with, or it is a Console login's directory an Isolated session
// could change for later sessions. Empty when it can.
func (s *Scheduler) addedLoginUnmountable(account domain.Account, agent string, isolated bool) (string, error) {
	shape, err := s.cfg.Logins.Inspect(account.Member, agent, account.Login)
	if err != nil {
		return "", err
	}
	recorded, err := s.cfg.Logins.Identity(account.Member, agent, account.Login)
	if err != nil {
		return "", err
	}
	switch {
	case isolated && agent == "codex":
		return "an Isolated session cannot use a named Codex login", nil
	case shape.Kind != "" && shape.Kind != recorded.Kind:
		return fmt.Sprintf("it no longer holds the %s sign-in it was added with; its owner uses Sign in again on the Agents page, or removes it and adds it again", recorded.Kind), nil
	case isolated && shape.Kind == memberhome.LoginConsole:
		return "an Isolated session cannot use a Console login: it is a whole directory the session could change for later sessions; launch it at Default, or on another login", nil
	}
	return "", nil
}

// checkAddedLogin refuses a launch in member's home, Isolated or not, on an
// added login that member may not use, that the session cannot mount or
// that cannot sign its agent in.
func (s *Scheduler) checkAddedLogin(ctx context.Context, member domain.MemberID, account domain.Account, agent string, isolated bool) error {
	if _, err := s.addedLoginProfile(ctx, member, account.Member, agent); err != nil {
		return fmt.Errorf("scheduler: %w", err)
	}
	logins, err := s.cfg.Store.ListAgentLogins(ctx, account.Member, agent)
	if err != nil {
		return err
	}
	i := slices.IndexFunc(logins, func(l domain.AgentLogin) bool { return l.ID == account.Login })
	if i < 0 {
		return fmt.Errorf("%w: login %s of this account is not available to you", permissions.ErrDenied, account.Login)
	}
	refusal, err := s.addedLoginUnmountable(account, agent, isolated)
	if err != nil {
		return err
	}
	if refusal != "" {
		return fmt.Errorf("scheduler: login %s: %s", account.Login, refusal)
	}
	problem, err := AddedLoginProblem(s.cfg.Logins, account, agent)
	if err != nil {
		return err
	}
	if problem != "" {
		return fmt.Errorf("scheduler: %w: login %s: %s; %s", ErrSignedOut, logins[i].Name, problem, s.readdSteps(account, agent, logins[i].Name))
	}
	return nil
}

// addedLoginName is the name of account's added login of agent, or its id
// when the name cannot be read.
func (s *Scheduler) addedLoginName(ctx context.Context, account domain.Account, agent string) string {
	logins, err := s.cfg.Store.ListAgentLogins(ctx, account.Member, agent)
	if i := slices.IndexFunc(logins, func(l domain.AgentLogin) bool { return l.ID == account.Login }); err == nil && i >= 0 {
		return logins[i].Name
	}
	return string(account.Login)
}

// LoginPayer is what signs agent in, in mode, in a session in home's home in
// workspace, whatever added login it mounts: a workspace or server
// variable, or home's ~/.claude/settings.json. Empty when nothing does.
func (s *Scheduler) LoginPayer(ctx context.Context, workspace domain.WorkspaceID, home domain.MemberID, agent string, mode domain.LaunchMode) (string, error) {
	profile, ok := harness.Lookup(agent)
	if !ok || workspace == "" {
		return "", nil
	}
	return s.loginPayer(ctx, workspace, home, agent, profile, mode)
}

// StartLogin chooses the first eligible personal login when none was named.
func (s *Scheduler) StartLogin(ctx context.Context, workspace domain.WorkspaceID, member, account domain.MemberID, harness string, mode domain.LaunchMode, permission domain.Permission) (domain.LoginID, error) {
	if member != account {
		return "", errForeignAccount
	}
	if harness == "codex" {
		return "", nil
	}
	logins, err := s.cfg.Store.ListAgentLogins(ctx, account, harness)
	if err != nil || len(logins) == 0 {
		return "", err
	}
	// A variable or a setting that signs the agent in pays whatever the
	// login: such a launch chooses between no logins.
	if payer, payerErr := s.LoginPayer(ctx, workspace, member, harness, mode); payerErr != nil || payer != "" {
		return "", payerErr
	}
	var refused []string
	for _, l := range logins {
		if !l.Automatic {
			refused = append(refused, l.Name+" is automatic off")
			continue
		}
		login := domain.Account{Member: account, Login: loginOf(l.ID)}
		refusal, refusalErr := s.loginRefusal(ctx, member, login, harness, permission == domain.PermissionIsolated)
		if errors.Is(refusalErr, errLoginUnread) {
			return login.Login, nil
		}
		if refusalErr != nil {
			refusal = refusalErr.Error()
		}
		if refusal == "" {
			return login.Login, nil
		}
		refused = append(refused, l.Name+": "+refusal)
	}
	return "", fmt.Errorf("%w: %s; name one with cloudfield session --agent %s --login <name>, or let Cloudfield choose it with cloudfield agent logins auto <name> on", ErrNoStartLogin, strings.Join(refused, "; "), harness)
}

// ChildLogin is the login a subsession of owner starts from on account.
func (s *Scheduler) ChildLogin(ctx context.Context, workspace domain.WorkspaceID, owner, account domain.MemberID, inherited domain.LoginID, harness string, mode domain.LaunchMode, permission domain.Permission) (domain.LoginID, error) {
	if owner != account {
		return "", errForeignAccount
	}
	if harness == "codex" {
		if !inherited.Added() {
			return "", nil
		}
		if err := s.checkCodexSelection(ctx, owner, domain.Account{Member: account, Login: inherited}, workspace, permission, ""); err != nil {
			return "", err
		}
		return inherited, nil
	}
	if inherited == "" {
		return s.StartLogin(ctx, workspace, owner, account, harness, mode, permission)
	}
	return loginOf(inherited), nil
}

type LoginPlanLimitError struct {
	login  string
	window quota.Window
}

func (e *LoginPlanLimitError) Error() string {
	if e.login == "" {
		return "Session not started. The selected Claude login is at its plan limit. Wait for the reset. The login owner can change “Start new sessions at the plan limit” in Agents."
	}
	allowance := "5-hour"
	if e.window.ID == "seven_day" {
		allowance = "weekly"
	}
	var reset string
	if e.window.ResetsAt != nil {
		reset = " It resets at " + e.window.ResetsAt.UTC().Format("2 Jan 2006 15:04:05 MST") + "."
	}
	return fmt.Sprintf("Session not started. The %s login has used %.0f%% of its %s allowance.%s Wait for the reset, turn on “Start new sessions at the plan limit”, or choose this login by name for one session without a template. This may spend usage credits.", e.login, e.window.UsedPercent, allowance, reset)
}

// Check the chosen login after selection. Refusing a login here cannot
// move the session to another one.
func (s *Scheduler) checkClaudePlanLimit(ctx context.Context, workspace domain.WorkspaceID, login domain.Account, profile harness.Profile, mode domain.LaunchMode, owner bool) error {
	services := s.subscriptionServices()
	if services == nil || services.Usage == nil {
		return nil
	}
	id := cmp.Or(login.Login, domain.DefaultLogin)
	if on, err := s.cfg.Store.AgentLoginUseAtLimit(ctx, login.Member, "claude", id); err != nil || on {
		return err
	}
	window := fallback.ClaudePlanLimit(ctx, services.Usage, login)
	if window == nil {
		return nil
	}
	if !id.Added() {
		if payer, err := s.loginPayer(ctx, workspace, login.Member, "claude", profile, mode); err != nil || payer != "" {
			return err
		}
	}
	// Queued, scheduled and subsession failures can reach other people or agents.
	if !owner {
		return &LoginPlanLimitError{}
	}
	name := string(domain.DefaultLogin)
	if id.Added() {
		name = s.addedLoginName(ctx, login, "claude")
	}
	return &LoginPlanLimitError{login: name, window: *window}
}

// LoginPerUse reports whether login of agent, in a session in home's home,
// is billed per use: a Console login, or, once home keeps login rows, home's
// own default login kept as an API key or a Console profile or signed in by
// ~/.claude/settings.json other than with a subscription token, which Claude
// Code prefers to its login file.
func (s *Scheduler) LoginPerUse(ctx context.Context, home domain.MemberID, login domain.Account, agent string) (bool, error) {
	// Keep the existing session billing mark for homes without login rows.
	if !login.Login.Added() && login.Member == home && agent == "claude" && s.cfg.Homes != nil {
		if rows, err := s.cfg.Store.ListAgentLogins(ctx, home, agent); err != nil || len(rows) == 0 {
			return false, err
		}
	}
	perUse, _, err := s.loginBilling(ctx, home, login, agent)
	return perUse, err
}

// LoginUsageUnknown reports whether usage cannot be determined for a login.
func (s *Scheduler) LoginUsageUnknown(ctx context.Context, home domain.MemberID, login domain.Account, agent string) (bool, error) {
	perUse, unread, err := s.loginBilling(ctx, home, login, agent)
	return perUse || unread, err
}

// loginBilling is LoginPerUse, and whether login is a default login whose
// kind cannot be read.
func (s *Scheduler) loginBilling(ctx context.Context, home domain.MemberID, login domain.Account, agent string) (perUse, unread bool, err error) {
	if login.Member != home {
		return false, false, errForeignAccount
	}
	if login.Login.Added() {
		identity, err := s.cfg.Logins.Identity(login.Member, agent, login.Login)
		if err != nil {
			return false, false, fmt.Errorf("scheduler: whether the login is billed per use: %w", err)
		}
		return identity.PerUse(), false, nil
	}
	if agent == "codex" || login.Member != home || s.cfg.Homes == nil {
		return false, false, nil
	}
	if agent != "claude" {
		if keeps, err := s.cfg.Store.ListAgentLogins(ctx, login.Member, agent); err != nil || len(keeps) == 0 {
			return false, false, err
		}
	}
	if settings, settingsErr := s.cfg.Homes.ClaudeSettings(home); settingsErr == nil && agent == "claude" {
		// A subscription's own token, as `claude setup-token` makes it.
		env := maps.Clone(settings.Env)
		delete(env, "CLAUDE_CODE_OAUTH_TOKEN")
		if settings.APIKeyHelper || signingKey(env, agent, "") != "" {
			return true, false, nil
		}
	}
	identity, idErr := s.cfg.Homes.DefaultIdentity(login.Member, agent)
	return identity.PerUse(), idErr != nil && identity.Kind == "", nil
}

func loginOf(id domain.LoginID) domain.LoginID {
	if id.Added() {
		return id
	}
	return ""
}

// LoginInUse lists, with the member who owns each, the sessions of agent a
// removal of an added login or a sign-in again of the default login must
// wait for: those on it that have not ended and hold a sandbox, those a move
// is taking to it, and the subsessions queued or launching with it recorded
// as their login. An open session with no sandbox mounts no login; a build
// claims its sandbox on the row before it mounts one.
// A queued subsession that inherits a default login records it as
// domain.DefaultLogin, not the "" a default-login account holds, so it is
// not listed for the default login. Another agent's sessions on the
// member's default login read other files, so they are not listed. A spare
// is not listed: nobody can see or end one, so listing it would refuse with
// nothing to act on.
// Callers hold the launch authorization mutex, under which launches and
// moves choose their login.
func (s *Scheduler) LoginInUse(ctx context.Context, account domain.Account, agent string) (map[domain.RunID]domain.MemberID, error) {
	// Before recovery has rebuilt the live sessions and read every retained
	// container's record, a retained container on the login could go unseen.
	select {
	case <-s.recoveryReady:
	default:
		return nil, errors.New("the server is still recovering its sessions; try again in a moment")
	}
	if !s.retainedListed.Load() {
		if unread, _ := s.retainedUnread.Load().(string); unread != "" {
			// The record's path names a session, perhaps a teammate's: the
			// operator reads it in the log, the caller only the reason.
			slog.Warn("scheduler: login in use refused on an unread kept session record", "record", unread)
			return nil, errors.New("the server could not read the record of a kept session container, so that container may still mount this login; the server reads its records again every hour, and the server's operator, whose log names the file, repairs or removes it if this persists")
		}
		return nil, errors.New("the server has not yet read the record of every kept session container, so one may still mount this login; try again in a moment")
	}
	runs, err := s.cfg.Store.ListActiveRuns(ctx)
	if err != nil {
		return nil, err
	}
	// Publishing a Codex login by rename also affects the home where a
	// session mounts another account's login, even after a handoff.
	usesLogin := func(r *domain.Run) bool {
		return r.Harness == agent && !r.Spare && (r.Account() == account ||
			agent == "codex" && !r.AccountLogin.Added() && domain.AccountOf(r.HomeMember()) == account)
	}
	inUse := make(map[domain.RunID]domain.MemberID)
	for _, r := range runs {
		if usesLogin(r) && (r.SandboxReleasedAt == nil || agent == "codex" && account.Login.Added()) {
			inUse[r.ID] = r.MemberID
		}
	}
	var moving, held []domain.RunID
	s.mu.Lock()
	for id, entry := range s.runs {
		if entry.switchTarget == agent && entry.account == account {
			inUse[id] = entry.memberID
		}
		if entry.accountSwap != nil && entry.accountSwap.to() == account {
			moving = append(moving, id)
		}
		if entry.containerID != "" {
			held = append(held, id)
		}
	}
	s.mu.Unlock()
	for _, id := range moving {
		r, getErr := s.cfg.Store.GetRun(ctx, id)
		if getErr != nil {
			slog.Warn("scheduler: login in use refused on an unread moving session", "run", id, "err", getErr)
			return nil, errors.New("the server could not read a session moving to this login, so it may soon mount it; try again in a moment, and the server's operator, whose log names the session, looks into it if this persists")
		}
		if r.Harness == agent {
			inUse[id] = r.MemberID
		}
	}
	// A session that ended keeps its container while it may be reopened,
	// still mounting the login.
	for _, id := range held {
		r, getErr := s.cfg.Store.GetRun(ctx, id)
		if getErr != nil {
			// Not named: it may be a teammate's session.
			return nil, fmt.Errorf("a kept session container's session could not be read, so it may still mount this login: %w", getErr)
		}
		if usesLogin(r) {
			inUse[id] = r.MemberID
		}
	}
	if children, ok := s.cfg.Store.(interface {
		ChildrenInState(context.Context, domain.ChildState) ([]*domain.ChildReservation, error)
	}); ok {
		for _, state := range []domain.ChildState{domain.ChildQueued, domain.ChildLaunching} {
			reserved, listErr := children.ChildrenInState(ctx, state)
			if listErr != nil {
				return nil, listErr
			}
			for _, c := range reserved {
				if (domain.Account{Member: c.AccountID, Login: c.AccountLogin}) == account && c.Harness == agent {
					inUse[c.RunID] = c.OwnerID
				}
			}
		}
	}
	return inUse, nil
}

func (s *Scheduler) operatorLogin(member domain.MemberID, account domain.Account, agent string) error {
	if account.Member != member {
		return errForeignAccount
	}
	if !s.cfg.Operator.Current().Settings.KeysOnly(agent, account.Login.Added()) {
		return nil
	}
	var id memberhome.LoginIdentity
	var err error
	if account.Login.Added() && s.cfg.Logins != nil {
		id, err = s.cfg.Logins.Identity(account.Member, agent, account.Login)
	} else if s.cfg.Homes != nil {
		id, err = s.cfg.Homes.DefaultIdentity(account.Member, agent)
	}
	if err != nil {
		return fmt.Errorf("check operator login setting: %w", err)
	}
	if id.Kind == memberhome.LoginSubscription {
		return errors.New("subscription login unavailable: set by your operator")
	}
	return nil
}
