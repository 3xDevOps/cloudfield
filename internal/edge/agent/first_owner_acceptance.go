package edgeagent

import (
	"fmt"
	"os"
	"syscall"

	edgeproto "github.com/3xDevOps/cloudfield/internal/edge/proto"
)

// A transfer or a later claim replaces the whole account file. Even a
// transfer back to the same principal cannot recreate the original mark.
type originalOwner struct {
	edgeproto.Account
	ProvisioningSHA256 string `json:"provisioning_sha256,omitempty"`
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
	name, err := s.ownerName()
	if err != nil || name == "" {
		return false, err
	}
	var owner originalOwner
	ok, err = s.read(name, &owner)
	return ok && owner.ProvisioningSHA256 == digest && edgeproto.AccountPrincipal(owner.Account) == principal, err
}
