package scheduler

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"io/fs"
	"log/slog"
	"os"
	"slices"

	"github.com/3xDevOps/cloudfield/internal/domain"
	"github.com/3xDevOps/cloudfield/internal/memberhome"
)

// LockLogins holds member's added logins still until the returned func is
// called: no sign-in adds or replaces one, no removal deletes one, and no
// session's mounts of one are built meanwhile.
func (s *Scheduler) LockLogins(member domain.MemberID) (unlock func()) {
	lock := s.memberLock(&s.loginLocks, member)
	lock.Lock()
	return lock.Unlock
}

// replaceable returns the login sign signs in again, from logins read under
// LockLogins, and what it recorded: it must still be there, and identity
// must be of its kind and, when it recorded an email and organisation, of
// its account.
func (s *Scheduler) replaceable(sign *loginSignIn, identity memberhome.LoginIdentity, logins []domain.AgentLogin) (domain.AgentLogin, memberhome.LoginIdentity, error) {
	removed := fmt.Errorf("login %s was removed while you signed in; nothing was added", sign.name)
	i := slices.IndexFunc(logins, func(l domain.AgentLogin) bool { return l.ID == sign.replaces })
	if i < 0 {
		return domain.AgentLogin{}, memberhome.LoginIdentity{}, removed
	}
	login := logins[i]
	dir, err := s.cfg.Logins.Path(sign.member, sign.agent, login.ID)
	if err != nil {
		return domain.AgentLogin{}, memberhome.LoginIdentity{}, err
	}
	if info, statErr := os.Lstat(dir); errors.Is(statErr, fs.ErrNotExist) || (statErr == nil && !info.IsDir()) {
		return domain.AgentLogin{}, memberhome.LoginIdentity{}, removed
	}
	recorded, err := s.cfg.Logins.Identity(sign.member, sign.agent, login.ID)
	if err != nil {
		return domain.AgentLogin{}, memberhome.LoginIdentity{}, fmt.Errorf("your login %q could not be read to check this sign-in is its account, so it was not signed in again: %w", login.Name, err)
	}
	if identity.Kind != recorded.Kind {
		return domain.AgentLogin{}, memberhome.LoginIdentity{}, fmt.Errorf("this sign-in is a %s login and your login %q was added as a %s login, so it was not signed in again; add it as a new login", identity.Kind, login.Name, recorded.Kind)
	}
	if recorded.Email != "" && recorded.OrganizationID != "" && !identity.SameAccount(recorded) {
		return domain.AgentLogin{}, memberhome.LoginIdentity{}, fmt.Errorf("this sign-in is %s, not %s, the account your login %q holds, so it was not signed in again; add it as a new login", accountWords(identity), accountWords(recorded), login.Name)
	}
	return login, recorded, nil
}

// accountWords names identity's account as a login's row shows it.
func accountWords(identity memberhome.LoginIdentity) string {
	if identity.Email == "" && identity.OrganizationID == "" && identity.OrganizationName == "" {
		return "an account Claude Code recorded no email or organisation of"
	}
	return cmp.Or(identity.Email, "no email") + " in organisation " + cmp.Or(identity.OrganizationName, identity.OrganizationID, "unknown")
}

// replaceLogin renames sign's files over login's, under LockLogins, or on
// a server that runs sessions as VMs, which read a login by path, makes
// sign's directory the login's, and keeps the row's name, place and switches as they are now, so a change
// made during the sign-in stays. The one exception: a login that recorded
// no account to compare the sign-in with is first turned off for shares, as
// agent.login.share does, so no teammate is moved onto an account its
// owner has not checked.
func (s *Scheduler) replaceLogin(ctx context.Context, sign *loginSignIn, identity, recorded memberhome.LoginIdentity, login domain.AgentLogin) (domain.AgentLogin, error) {
	if login.Shared && (recorded.Email == "" || recorded.OrganizationID == "") {
		if err := s.cfg.Store.SetAgentLoginShared(ctx, sign.member, sign.agent, login.ID, false); err != nil {
			return domain.AgentLogin{}, fmt.Errorf("your login %q could not be turned off for shares, so it was not signed in again: %w", login.Name, err)
		}
		s.RevokeLogin(domain.Account{Member: sign.member, Login: login.ID})
		login.Shared = false
	}
	if err := s.cfg.Logins.Settle(sign.member, sign.agent, sign.id, identity); err != nil {
		return domain.AgentLogin{}, err
	}
	renewed, err := s.cfg.Logins.Renewed(sign.member, sign.agent, login.ID)
	if err != nil {
		return domain.AgentLogin{}, fmt.Errorf("your login %q could not be signed in again: %w", login.Name, err)
	}
	// A VM that outlived a switch to containers still serves a renewed
	// directory, so nothing is ever renamed into one.
	if s.sessionVMs() || renewed {
		if err := s.cfg.Logins.Renew(sign.member, sign.agent, sign.id, login.ID); err != nil {
			return domain.AgentLogin{}, fmt.Errorf("your login %q could not be signed in again: %w", login.Name, err)
		}
	} else {
		if err := s.cfg.Logins.Replace(sign.member, sign.agent, sign.id, login.ID); err != nil {
			return domain.AgentLogin{}, fmt.Errorf("your login %q could not be signed in again: %w", login.Name, err)
		}
		err := s.RemoveLoginVolume(ctx, sign.member, sign.agent, sign.id)
		if err == nil {
			err = s.cfg.Logins.Remove(sign.member, sign.agent, sign.id)
		}
		if err != nil {
			slog.Warn("scheduler: remove the directory of a sign-in that replaced a login", "login", sign.id, "error", err)
		}
	}
	if err := s.dropKept(ctx, sign.member, sign.agent, login.ID); err != nil {
		slog.Warn("scheduler: remove what a login signed in again kept", "login", login.ID, "error", err)
	}
	return login, nil
}

// dropKept removes the profile directories a sign-in again kept beside
// member's login id, and the directories Renew superseded, once no session
// may mount them: none on the login, kept or sleeping ones included. Before
// recovery has found every session it keeps them; the reconcile after
// recovery tries again.
func (s *Scheduler) dropKept(ctx context.Context, member domain.MemberID, agent string, id domain.LoginID) error {
	select {
	case <-s.recoveryReady:
	default:
		return nil
	}
	kept, err := s.cfg.Logins.Kept(member, agent, id)
	if err != nil {
		return err
	}
	superseded, err := s.cfg.Logins.Superseded(member, agent, id)
	if err != nil || (!kept && !superseded) {
		return err
	}
	inUse, err := s.LoginInUse(ctx, domain.Account{Member: member, Login: id}, agent)
	if err != nil || len(inUse) > 0 {
		return err
	}
	if err := s.cfg.Logins.RemoveKept(member, agent, id); err != nil {
		return err
	}
	return s.cfg.Logins.RemoveSuperseded(member, agent, id)
}
