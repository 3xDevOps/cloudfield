package artifact

import (
	"errors"
	"fmt"
	"time"

	"github.com/cloudfield-ai/cloudfield/internal/domain"
)

// Receipt is the controller's acknowledgement of a durable manifest.
// Only the state receipt describes a disk shared by the whole session.
type Receipt struct {
	Run        domain.RunID
	Generation int64
	Wake       uint64
	Checkout   domain.RunID
	Kind       string
	Manifest   Digest
	Size       int64
	At         time.Time
	Clean      bool
	Disk       Digest
}

// VerifyDelete checks authenticated receipts against the worker's own
// inventory. The caller must hold the wake lock through removal. A zero
// disk digest means the session has no state disk.
func VerifyDelete(run domain.RunID, generation int64, wake uint64, disk Digest, checkouts []domain.RunID, receipts []Receipt) error {
	if run == "" || generation < 0 || wake == 0 || len(receipts) == 0 {
		return errors.New("artifact: incomplete deletion proof")
	}
	const (
		tree = 1 << iota
		carry
		park
	)
	proofs := make(map[domain.RunID]int, len(checkouts))
	for _, key := range checkouts {
		if _, duplicate := proofs[key]; key == "" || duplicate {
			return errors.New("artifact: invalid checkout inventory")
		}
		proofs[key] = 0
	}
	state := false
	seen := make(map[Digest]bool, len(receipts))
	for _, r := range receipts {
		if r.Run != run || r.Generation != generation || r.Wake != wake {
			return errors.New("artifact: receipt does not match the current sandbox")
		}
		if r.At.IsZero() || r.Size < 0 || r.Manifest == (Digest{}) || seen[r.Manifest] {
			return errors.New("artifact: invalid or repeated manifest receipt")
		}
		seen[r.Manifest] = true
		if r.Kind == "state" {
			if state || r.Checkout != "" || disk == (Digest{}) || r.Disk != disk || r.Size == 0 {
				return errors.New("artifact: state receipt does not match disk")
			}
			state = true
			continue
		}
		set, ok := proofs[r.Checkout]
		if !ok || r.Disk != (Digest{}) {
			return errors.New("artifact: unexpected checkout receipt")
		}
		var bit int
		switch r.Kind {
		case "tree":
			bit = tree
		case "carry":
			bit = carry
		case "park":
			if r.Size == 0 {
				return errors.New("artifact: empty park")
			}
			bit = park
		default:
			return errors.New("artifact: unknown receipt kind")
		}
		if set&bit != 0 {
			return errors.New("artifact: repeated checkout receipt")
		}
		proofs[r.Checkout] = set | bit
	}
	if disk != (Digest{}) && !state {
		return errors.New("artifact: missing state receipt")
	}
	for key, set := range proofs {
		if set != park && set != tree|carry {
			return fmt.Errorf("artifact: incomplete or conflicting receipts for checkout %s", key)
		}
	}
	return nil
}
