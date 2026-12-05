package scheduler

import (
	"context"
	"errors"
	"fmt"
	"io/fs"
	"time"

	"github.com/3xDevOps/cloudfield/internal/domain"
	"github.com/3xDevOps/cloudfield/internal/memberhome"
	"github.com/3xDevOps/cloudfield/internal/store"
)

// ErrLoginKept is ImportLogin's refusal of a login the member already
// has, by name or by account: an imported login is only ever added.
var ErrLoginKept = errors.New("an imported login is only ever added, never written over one you have")

// ImportLogin adds a login of agent named name to member's from a sign-ins
// file, as a sign-in adds one: credentials becomes its sign-in file, its
// kind is read from those bytes and must be a subscription, and recorded,
// the account the file says it is, is what it records. It arrives off for
// shares and last in the order. A login of that name, or one recorded as
// the same account, refuses it with ErrLoginKept. With dryRun it only
// checks those.
func (s *Scheduler) ImportLogin(ctx context.Context, member domain.MemberID, agent, name string, credentials []byte, recorded memberhome.LoginIdentity, dryRun bool) (domain.AgentLogin, error) {
	if err := s.refuseAddedLogins(ctx, member, agent); err != nil {
		return domain.AgentLogin{}, err
	}
	if err := domain.ValidateLoginName(name); err != nil {
		return domain.AgentLogin{}, err
	}
	defer s.LockLogins(member)()
	logins, err := s.cfg.Store.ListAgentLogins(ctx, member, agent)
	if err != nil {
		return domain.AgentLogin{}, err
	}
	for _, l := range logins {
		if l.Name == name {
			return domain.AgentLogin{}, fmt.Errorf("you have a login named %q: %w", name, ErrLoginKept)
		}
	}
	if recorded.Email != "" && recorded.OrganizationID != "" {
		def, defErr := s.cfg.Homes.DefaultIdentity(member, agent)
		if defErr != nil {
			return domain.AgentLogin{}, fmt.Errorf("your default login could not be read to check this is another account: %w", defErr)
		}
		if def.Kind != "" && recorded.SameAccount(def) {
			return domain.AgentLogin{}, fmt.Errorf("your default login is the account the file says this one is: %w", ErrLoginKept)
		}
		for _, l := range logins {
			if !l.ID.Added() {
				continue
			}
			other, idErr := s.cfg.Logins.Identity(member, agent, l.ID)
			if errors.Is(idErr, fs.ErrNotExist) {
				continue
			}
			if idErr != nil {
				return domain.AgentLogin{}, fmt.Errorf("your login %q could not be read to check this is another account: %w", l.Name, idErr)
			}
			if recorded.SameAccount(other) {
				return domain.AgentLogin{}, fmt.Errorf("your login %q is the account the file says this one is: %w", l.Name, ErrLoginKept)
			}
		}
	}
	if dryRun {
		return domain.AgentLogin{}, nil
	}
	id, err := store.NewLoginID()
	if err != nil {
		return domain.AgentLogin{}, err
	}
	s.mu.Lock()
	if s.loginImports == nil {
		s.loginImports = make(map[domain.LoginID]bool)
	}
	s.loginImports[id] = true
	s.mu.Unlock()
	defer func() {
		s.mu.Lock()
		delete(s.loginImports, id)
		s.mu.Unlock()
	}()
	if _, err = s.cfg.Logins.Add(member, agent, id); err != nil {
		return domain.AgentLogin{}, err
	}
	login, err := s.settleImport(ctx, member, agent, id, name, credentials, recorded)
	if err != nil {
		return domain.AgentLogin{}, errors.Join(err, s.cfg.Logins.Remove(member, agent, id))
	}
	return login, nil
}

func (s *Scheduler) settleImport(ctx context.Context, member domain.MemberID, agent string, id domain.LoginID, name string, credentials []byte, recorded memberhome.LoginIdentity) (domain.AgentLogin, error) {
	if err := s.cfg.Logins.WriteCredential(member, agent, id, credentials); err != nil {
		return domain.AgentLogin{}, err
	}
	identity, err := s.cfg.Logins.Inspect(member, agent, id)
	if err != nil {
		return domain.AgentLogin{}, err
	}
	if identity.Kind != memberhome.LoginSubscription {
		return domain.AgentLogin{}, errors.New("it does not read as a subscription sign-in; nothing was added")
	}
	identity.Email, identity.OrganizationID, identity.OrganizationName = recorded.Email, recorded.OrganizationID, recorded.OrganizationName
	if err = s.cfg.Logins.Settle(member, agent, id, identity); err != nil {
		return domain.AgentLogin{}, err
	}
	login, err := s.cfg.Store.AddAgentLogin(ctx, domain.AgentLogin{MemberID: member, Agent: agent, ID: id, Name: name, CreatedAt: time.Now().UTC()}, "")
	switch {
	case errors.Is(err, store.ErrConflict):
		return domain.AgentLogin{}, fmt.Errorf("the name %q was taken meanwhile; nothing was added", name)
	case errors.Is(err, store.ErrNotFound):
		return domain.AgentLogin{}, errors.New("the member was removed or merged meanwhile; nothing was added")
	}
	return login, err
}

// WithTerminalStatus runs fn with the status of member's environment
// terminal, holding the terminal lock, so no terminal starts or registers
// until fn returns.
func (s *Scheduler) WithTerminalStatus(ctx context.Context, member domain.MemberID, fn func(domain.TerminalStatus) error) error {
	lock := s.terminalLock(member)
	lock.Lock()
	defer lock.Unlock()
	status, err := s.TerminalStatus(ctx, member)
	if err != nil {
		return err
	}
	return fn(status)
}
