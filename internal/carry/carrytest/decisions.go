package carrytest

import (
	"context"
	"sync"

	"github.com/cloudfield-ai/cloudfield/internal/carry"
	"github.com/cloudfield-ai/cloudfield/internal/domain"
)

// Decisions is an in-memory record of the Assistant's decisions.
type Decisions struct {
	mu   sync.Mutex
	list []carry.Decision
}

// Record adds d as the member's newest decision.
func (r *Decisions) Record(d carry.Decision) {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.list = append(r.list, d)
}

// Newest is the member's newest n decisions in ws, newest first.
func (r *Decisions) Newest(_ context.Context, member domain.MemberID, ws domain.WorkspaceID, n int) ([]carry.Decision, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	var out []carry.Decision
	for i := len(r.list) - 1; i >= 0 && len(out) < n; i-- {
		d := r.list[i]
		if d.Facts.Common.Member == member && (ws == "" || d.Facts.Common.Workspace == ws) {
			out = append(out, d)
		}
	}
	return out, nil
}
