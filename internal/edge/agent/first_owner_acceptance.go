package edgeagent

import (
	"fmt"
	"os"
	"syscall"

	edgeproto "github.com/cloudfield-ai/cloudfield/internal/edge/proto"
)

// A transfer or a later claim replaces the whole account file. Even a
// transfer back to the same principal cannot recreate the original mark.
type ownerRecord struct {
	edgeproto.Account
	ProvisioningSHA256 string `json:"provisioning_sha256,omitempty"`
}

func (s *State) ownerRecord() (*ownerRecord, error) {
	name, err := s.ownerName()
	if err != nil || name == "" {
		return nil, err
	}
	var record ownerRecord
	ok, err := s.read(name, &record)
	if err != nil || !ok {
		return nil, err
	}
	return &record, nil
}

// OriginalFirstOwner never finishes a partial claim or creates a lock file.
func (s *State) OriginalFirstOwner(statementID, digest string, principal edgeproto.Principal) (bool, error) {
	f, err := os.Open(s.path(lockFile))
	if err != nil {
		return false, fmt.Errorf("edgeagent: open state lock: %w", err)
	}
	defer func() { _ = f.Close() }()
	if err = syscall.Flock(int(f.Fd()), syscall.LOCK_SH|syscall.LOCK_NB); err != nil {
		return false, fmt.Errorf("edgeagent: read state lock: %w", err)
	}
	use, ok, err := s.FirstOwnerUse()
	if err != nil || !ok || !use.Taken || use.StatementID != statementID || use.Owner != principal ||
		digest == "" || use.ProvisioningSHA256 != digest {
		return false, err
	}
	owner, err := s.ownerRecord()
	return owner != nil && owner.ProvisioningSHA256 == digest && edgeproto.AccountPrincipal(owner.Account) == principal, err
}
