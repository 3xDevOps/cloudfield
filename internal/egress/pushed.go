package egress

import (
	"context"
	"fmt"
	"slices"
	"sync"
	"time"

	"github.com/cloudfield-ai/cloudfield/internal/domain"
)

// List is one session's egress list as its primary pushed it to a host.
// Version orders the lists of a workspace: the primary gives every push a
// larger one than the last.
type List struct {
	WorkspaceID domain.WorkspaceID
	Isolated    bool
	Hosts       []string
	Generation  int64
	Version     int64

	outages int
}

// Pushed is the proxy's Store on a host: it answers from the lists the
// primary pushed, since a host has no database. While the link to the
// primary has been down longer than the proxy's recheck interval it answers
// no session, so new connections are refused; open ones keep the list they
// were checked against. After such an outage a session's list counts again
// only once the primary pushes it again, since it may have changed.
type Pushed struct {
	now func() time.Time

	mu         sync.Mutex
	runs       map[domain.RunID]List
	workspaces map[domain.WorkspaceID]List
	downSince  time.Time
	// outages counts the outages longer than the recheck interval.
	outages int
}

// NewPushed starts with the link down: no list is confirmed until the
// primary pushes it over a live link.
func NewPushed() *Pushed {
	return &Pushed{now: time.Now, runs: map[domain.RunID]List{}, workspaces: map[domain.WorkspaceID]List{}, downSince: time.Now()}
}

func (p *Pushed) LinkUp() {
	p.mu.Lock()
	if !p.downSince.IsZero() && p.now().Sub(p.downSince) > recheckInterval {
		p.outages++
	}
	p.downSince = time.Time{}
	p.mu.Unlock()
}

func (p *Pushed) LinkDown() {
	p.mu.Lock()
	if p.downSince.IsZero() {
		p.downSince = p.now()
	}
	p.mu.Unlock()
}

// Set keeps l unless the session already has a list from a later VM
// generation or a later version. A non-isolated list is also its
// workspace's list, for every session of the workspace on this host.
func (p *Pushed) Set(run domain.RunID, l List) error {
	p.mu.Lock()
	defer p.mu.Unlock()
	if old, ok := p.runs[run]; ok {
		if l.Generation < old.Generation {
			return fmt.Errorf("egress list of session %s is for VM generation %d, older than %d", run, l.Generation, old.Generation)
		}
		if l.Generation == old.Generation && l.Version < old.Version {
			return fmt.Errorf("egress list of session %s has version %d, older than %d", run, l.Version, old.Version)
		}
	}
	l.outages = p.outages
	l.Hosts = slices.Clone(l.Hosts)
	if l.Hosts == nil {
		l.Hosts = []string{}
	}
	p.runs[run] = l
	if ws, ok := p.workspaces[l.WorkspaceID]; !ok || !l.Isolated && l.Version >= ws.Version {
		if l.Isolated {
			l.Hosts, l.Version = []string{}, 0
		}
		p.workspaces[l.WorkspaceID] = l
	}
	return nil
}

// Remove forgets a session whose VM is gone, and its workspace's list once
// no session of the workspace is left.
func (p *Pushed) Remove(run domain.RunID) {
	p.mu.Lock()
	defer p.mu.Unlock()
	l, ok := p.runs[run]
	if !ok {
		return
	}
	delete(p.runs, run)
	for _, other := range p.runs {
		if other.WorkspaceID == l.WorkspaceID {
			return
		}
	}
	delete(p.workspaces, l.WorkspaceID)
}

func (p *Pushed) GetRun(_ context.Context, id domain.RunID) (*domain.Run, error) {
	p.mu.Lock()
	defer p.mu.Unlock()
	if !p.downSince.IsZero() {
		if down := p.now().Sub(p.downSince); down > recheckInterval {
			return nil, fmt.Errorf("this machine has not reached its primary for %s, so it cannot confirm the session's egress list", down.Round(time.Second))
		}
	}
	l, ok := p.runs[id]
	if !ok {
		return nil, fmt.Errorf("the primary has pushed no egress list for session %s to this machine", id)
	}
	if l.outages < p.outages {
		return nil, fmt.Errorf("the primary has not pushed the egress list of session %s again since this machine reached it after an outage", id)
	}
	run := &domain.Run{ID: id, WorkspaceID: l.WorkspaceID}
	if l.Isolated {
		run.Permission = domain.PermissionIsolated
	}
	return run, nil
}

func (p *Pushed) GetWorkspace(_ context.Context, id domain.WorkspaceID) (*domain.Workspace, error) {
	p.mu.Lock()
	defer p.mu.Unlock()
	l, ok := p.workspaces[id]
	if !ok {
		return nil, fmt.Errorf("the primary has pushed no egress list for workspace %s to this machine", id)
	}
	ws := &domain.Workspace{ID: id}
	ws.Environment.Egress = domain.EgressPolicy{On: true, Hosts: slices.Clone(l.Hosts)}
	return ws, nil
}
