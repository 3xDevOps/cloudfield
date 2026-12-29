package api

import (
	"context"
	"errors"

	"github.com/cloudfield-ai/cloudfield/internal/domain"
)

// Service answers each member from their own saved key. A call that needs
// a key returns ErrNotConnected when the member has saved none.
type Service struct {
	Keys   *Keys
	Client *Client
}

// Status reports the member's connection. Linear refusing the saved key
// is an error, not a disconnection: the member sees why and replaces it.
func (s *Service) Status(ctx context.Context, member domain.MemberID) (Status, error) {
	key, err := s.Keys.Get(member)
	if errors.Is(err, ErrNotConnected) {
		return Status{}, nil
	}
	if err != nil {
		return Status{}, err
	}
	return s.Client.Viewer(ctx, key)
}

// Connect saves key only after Linear accepts it.
func (s *Service) Connect(ctx context.Context, member domain.MemberID, key string) (Status, error) {
	status, err := s.Client.Viewer(ctx, key)
	if err != nil {
		return Status{}, err
	}
	if err := s.Keys.Put(member, key); err != nil {
		return Status{}, err
	}
	return status, nil
}

// SaveIfNone saves key without asking Linear, only while member has no
// key, and returns ErrConnected when member has one.
func (s *Service) SaveIfNone(member domain.MemberID, key string) error {
	return s.Keys.PutIfNone(member, key)
}

// Key returns member's saved key, or ErrNotConnected.
func (s *Service) Key(member domain.MemberID) (string, error) { return s.Keys.Get(member) }

func (s *Service) Disconnect(member domain.MemberID) error {
	if err := s.Keys.Delete(member); err != nil && !errors.Is(err, ErrNotConnected) {
		return err
	}
	return nil
}

// DisconnectKey deletes member's key only while it is still key, and
// returns ErrKeyChanged while another key is saved.
func (s *Service) DisconnectKey(member domain.MemberID, key string) error {
	if err := s.Keys.DeleteIfUnchanged(member, key); err != nil && !errors.Is(err, ErrNotConnected) {
		return err
	}
	return nil
}

func (s *Service) Teams(ctx context.Context, member domain.MemberID) ([]Team, error) {
	key, err := s.Keys.Get(member)
	if err != nil {
		return nil, err
	}
	return s.Client.Teams(ctx, key)
}

func (s *Service) Issues(ctx context.Context, member domain.MemberID, f IssuesFilter) ([]Issue, error) {
	key, err := s.Keys.Get(member)
	if err != nil {
		return nil, err
	}
	return s.Client.Issues(ctx, key, f)
}

func (s *Service) Issue(ctx context.Context, member domain.MemberID, identifier string) (Issue, error) {
	key, err := s.Keys.Get(member)
	if err != nil {
		return Issue{}, err
	}
	return s.Client.Issue(ctx, key, identifier)
}
