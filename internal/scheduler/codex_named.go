package scheduler

import (
	"context"
	"errors"
	"fmt"
	"path"
	"time"

	"github.com/3xDevOps/cloudfield/internal/domain"
	"github.com/3xDevOps/cloudfield/internal/harness"
	"github.com/3xDevOps/cloudfield/internal/memberhome"
	"github.com/3xDevOps/cloudfield/internal/runtime"
	"github.com/3xDevOps/cloudfield/internal/store"
)

type codexHomeRuntime interface {
	subpathAPIChecker
	CheckCodexHome(context.Context, runtime.ID, string, string) error
}

func (s *Scheduler) codexLoginRuntime(ctx context.Context) error {
	rt, ok := s.cfg.Runtime.(codexHomeRuntime)
	_, custom := s.harnesses["codex"]
	if !ok || custom || s.sessionVMs() || s.cfg.Homes == nil || s.cfg.Logins == nil {
		return ErrNoAddedLogins
	}
	return rt.CheckSubpathAPI(ctx)
}

func (s *Scheduler) codexReplaceReady(ctx context.Context, member domain.MemberID, id domain.LoginID, kind string) error {
	identity, err := s.cfg.Logins.Identity(member, "codex", id)
	if err != nil {
		return err
	}
	if identity.Kind != kind {
		return &loginError{store.ErrConflict, "replace a named Codex login with the same sign-in method"}
	}
	account := domain.Account{Member: member, Login: id}
	if _, err = s.cfg.Logins.CodexConfig(account); err != nil {
		return err
	}
	used, err := s.LoginInUse(ctx, account, "codex")
	if err != nil {
		return err
	}
	if len(used) != 0 {
		return &loginError{store.ErrConflict, fmt.Sprintf("Codex login %s is in use by a session. End those sessions before replacing it. To list active session IDs, run cloudfield agent logins codex --json", id)}
	}
	return nil
}

func (s *Scheduler) SignInCodexKey(ctx context.Context, member domain.MemberID, name string, replace domain.LoginID, key string) (domain.AgentLogin, error) {
	if err := s.refuseAddedLogins(ctx, member, "codex"); err != nil {
		return domain.AgentLogin{}, err
	}
	if replace.Added() {
		if err := s.codexReplaceReady(ctx, member, replace, memberhome.LoginAPIKey); err != nil {
			return domain.AgentLogin{}, err
		}
	} else if err := s.checkNewLoginName(ctx, member, "codex", name); err != nil {
		return domain.AgentLogin{}, err
	}
	sign := &loginSignIn{member: member, agent: "codex", name: name, replaces: replace, apiKey: true}
	id, err := s.beginLoginSignIn(sign)
	if err != nil {
		return domain.AgentLogin{}, err
	}
	_, err = s.startSignInContainer(ctx, sign, 0, 0, key)
	cleanup, cancel := context.WithTimeout(context.WithoutCancel(ctx), time.Minute)
	defer cancel()
	err = errors.Join(err, s.cleanUpSignIn(cleanup, sign))
	if err == nil {
		err = s.signInGoes(ctx, sign)
	}
	if err == nil {
		var data []byte
		data, err = s.cfg.Logins.ReadCredential(member, "codex", id, 128<<10)
		if err == nil {
			err = verifyCodexKey(data, key)
		}
	}
	var login domain.AgentLogin
	if err == nil {
		login, err = s.settleLoginSignIn(ctx, sign)
	}
	s.endLoginSignIn(sign, login, err)
	return login, err
}

func (sign *loginSignIn) codexDeviceCommand() string {
	command := "cloudfield agent login codex --as " + sign.name
	if sign.replaces.Added() {
		command += " --replace"
	}
	return command
}

func (s *Scheduler) settleCodex(ctx context.Context, sign *loginSignIn, identity memberhome.LoginIdentity) (domain.AgentLogin, error) {
	kind := memberhome.LoginSubscription
	if sign.apiKey {
		kind = memberhome.LoginAPIKey
	} else if identity.Kind == "" {
		return domain.AgentLogin{}, fmt.Errorf("the Codex device sign-in ended without saving a login in auth.json. Retry with %s", sign.codexDeviceCommand())
	}
	if identity.Kind != kind {
		return domain.AgentLogin{}, errors.New("the login in Codex auth.json does not match the requested sign-in method")
	}
	defer s.LockLogins(sign.member)()
	if _, err := s.cfg.Logins.CodexConfig(domain.Account{Member: sign.member, Login: sign.id}); err != nil {
		return domain.AgentLogin{}, err
	}
	if sign.replaces.Added() {
		rows, err := s.cfg.Store.ListAgentLogins(ctx, sign.member, "codex")
		if err != nil {
			return domain.AgentLogin{}, err
		}
		login, recorded, err := s.replaceable(sign, identity, rows)
		if err != nil {
			return domain.AgentLogin{}, err
		}
		if !sign.apiKey && recorded != identity {
			return domain.AgentLogin{}, errors.New("this is a different ChatGPT account, add it under another name")
		}
		if err = s.codexReplaceReady(ctx, sign.member, login.ID, kind); err != nil {
			return domain.AgentLogin{}, err
		}
		if err = s.RemoveLoginVolume(ctx, sign.member, "codex", login.ID); err != nil {
			return domain.AgentLogin{}, err
		}
		if err = s.cfg.Logins.ReplaceCodex(sign.member, sign.id, login.ID, identity); err != nil {
			return domain.AgentLogin{}, err
		}
		return login, nil
	}
	if err := s.cfg.Logins.Settle(sign.member, "codex", sign.id, identity); err != nil {
		return domain.AgentLogin{}, err
	}
	login, err := s.cfg.Store.AddAgentLogin(ctx, domain.AgentLogin{MemberID: sign.member, Agent: "codex", ID: sign.id, Name: sign.name, CreatedAt: time.Now().UTC()}, "")
	if errors.Is(err, store.ErrConflict) {
		return domain.AgentLogin{}, codexLoginNameTaken(sign.name)
	}
	return login, err
}

func codexLoginNameTaken(name string) error {
	return &loginError{store.ErrConflict, fmt.Sprintf("you already have a Codex login named %q. Choose another name or use --replace with the same sign-in method", name)}
}

// loginError is a store error kind worded for the person, without the
// store's words.
type loginError struct {
	kind error
	text string
}

func (e *loginError) Error() string { return e.text }

func (e *loginError) Is(target error) bool { return target == e.kind }

// codexLoginKeys are the variables that would sign Codex in apart from
// its named login.
var codexLoginKeys = []string{"CODEX_HOME", "CODEX_API_KEY", "OPENAI_API_KEY", "OPENAI_BASE_URL", "CODEX_SQLITE_HOME", "CODEX_AUTH_JSON", "CODEX_REFRESH_TOKEN_URL_OVERRIDE", "CODEX_LOGIN_BASE_URL"}

func codexConflict(env map[string]string) string {
	for _, key := range codexLoginKeys {
		if env[key] != "" {
			return key + " conflicts with the named Codex login"
		}
	}
	return ""
}

func (s *Scheduler) checkCodexPlan(run *domain.Run, env map[string]string, purpose EnvironmentPurpose) error {
	if conflict := codexConflict(env); conflict != "" {
		return EnvironmentPays(run.AccountLogin, conflict)
	}
	if _, err := s.cfg.Logins.CodexConfig(run.Account()); err != nil {
		return err
	}
	if purpose == EnvironmentPurposeLogin {
		return nil
	}
	problem, err := AddedLoginProblem(s.cfg.Logins, run.Account(), "codex")
	if err != nil {
		return err
	}
	if problem != "" {
		return fmt.Errorf("%w: %s", ErrSignedOut, problem)
	}
	return nil
}

func (s *Scheduler) checkCodexSelection(ctx context.Context, member domain.MemberID, account domain.Account, workspace domain.WorkspaceID, permission domain.Permission, except domain.RunID) error {
	if err := s.checkCodexSource(ctx, member, account, permission); err != nil {
		return err
	}
	if err := s.checkCodexWorkspace(ctx, workspace, account.Login); err != nil {
		return err
	}
	return s.codexAvailable(ctx, account, except)
}

// Changes to workspace variables apply when building the next container.
// A surviving container is checked against its own environment and mount.
func (s *Scheduler) checkCodexWorkspace(ctx context.Context, workspace domain.WorkspaceID, login domain.LoginID) error {
	profile, _ := harness.Lookup("codex")
	env, err := s.workspaceVariables(ctx, workspace, profile)
	if err != nil {
		return err
	}
	if conflict := codexConflict(env); conflict != "" {
		return EnvironmentPays(login, conflict)
	}
	return nil
}

func (s *Scheduler) checkCodexSource(ctx context.Context, member domain.MemberID, account domain.Account, permission domain.Permission) error {
	if member != account.Member || permission != "" && permission != domain.PermissionDefault && permission != domain.PermissionRoot {
		return errors.New("a named Codex login requires its owner's Default or Root session")
	}
	if err := s.checkAddedLogin(ctx, member, account, "codex", false); err != nil {
		return err
	}
	_, err := s.cfg.Logins.CodexConfig(account)
	return err
}

func (s *Scheduler) checkCodexReuse(ctx context.Context, run *domain.Run) error {
	if run.MemberID != run.HomeMember() {
		return errors.New("a named Codex login requires its owner's home")
	}
	if err := s.checkCodexSource(ctx, run.MemberID, run.Account(), run.Permission); err != nil {
		return err
	}
	return s.codexAvailable(ctx, run.Account(), run.ID)
}

// Codex locks the commit of refreshed tokens, not their redemption.
func (s *Scheduler) codexAvailable(ctx context.Context, account domain.Account, except domain.RunID) error {
	identity, err := s.cfg.Logins.Identity(account.Member, "codex", account.Login)
	if err != nil || identity.PerUse() {
		return err
	}
	used, err := s.LoginInUse(ctx, account, "codex")
	if err != nil {
		return err
	}
	delete(used, except)
	if len(used) > 0 {
		return &loginError{store.ErrConflict, fmt.Sprintf("named ChatGPT login %s is in use. Concurrent sessions could refresh it twice. Use a different login for a separate session", account.Login)}
	}
	return nil
}

func (s *Scheduler) checkMountedCodex(ctx context.Context, run *domain.Run, cid runtime.ID, home string) error {
	if run.Harness != "codex" || !run.AccountLogin.Added() {
		return nil
	}
	if run.MemberID != run.HomeMember() || home == "" {
		return errors.New("a named Codex login requires its owner's home")
	}
	if err := s.checkCodexSource(ctx, run.MemberID, run.Account(), run.Permission); err != nil {
		return err
	}
	dir, err := s.cfg.Logins.Path(run.AccountMember(), "codex", run.AccountLogin)
	if err != nil {
		return err
	}
	return s.cfg.Runtime.(codexHomeRuntime).CheckCodexHome(ctx, cid, dir, path.Join(home, memberhome.CodexHome))
}
