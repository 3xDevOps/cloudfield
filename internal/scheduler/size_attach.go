package scheduler

import (
	"cmp"
	"context"
	"slices"
	"strconv"
	"sync"
	"time"

	"github.com/3xDevOps/cloudfield/internal/domain"
	"github.com/3xDevOps/cloudfield/internal/ptyhost"
)

// sizeTies is what ties each member to each session through this server
// since it started: the connections they hold into it and the shell tabs
// they typed in.
type sizeTies struct {
	mu   sync.Mutex
	runs map[domain.RunID]map[domain.MemberID]*sizeTie
}

type sizeTie struct {
	ssh int
	// forwards counts the member's open forwards by port.
	forwards map[uint32]int
	// tabs is when the member last typed in each shell tab.
	tabs map[string]time.Time
}

func (t *sizeTies) tieLocked(run domain.RunID, member domain.MemberID) *sizeTie {
	if t.runs == nil {
		t.runs = map[domain.RunID]map[domain.MemberID]*sizeTie{}
	}
	if t.runs[run] == nil {
		t.runs[run] = map[domain.MemberID]*sizeTie{}
	}
	tie := t.runs[run][member]
	if tie == nil {
		tie = &sizeTie{forwards: map[uint32]int{}, tabs: map[string]time.Time{}}
		t.runs[run][member] = tie
	}
	return tie
}

// AttachMember records a connection member holds into run's sandbox until
// detach: a forward of port, or with port 0 an SSH connection.
func (s *Scheduler) AttachMember(run domain.RunID, member domain.MemberID, port uint32) (detach func()) {
	s.ties.mu.Lock()
	tie := s.ties.tieLocked(run, member)
	if port == 0 {
		tie.ssh++
	} else {
		tie.forwards[port]++
	}
	s.ties.mu.Unlock()
	return sync.OnceFunc(func() {
		s.ties.mu.Lock()
		defer s.ties.mu.Unlock()
		if port == 0 {
			tie.ssh--
		} else if tie.forwards[port]--; tie.forwards[port] == 0 {
			delete(tie.forwards, port)
		}
	})
}

// NoteShellInput records that member typed in run's shell tab.
func (s *Scheduler) NoteShellInput(run domain.RunID, tab string, member domain.MemberID) {
	s.ties.mu.Lock()
	s.ties.tieLocked(run, member).tabs[tab] = s.cfg.Now()
	s.ties.mu.Unlock()
}

// forgetTies drops what tied members to run, whose sandbox is gone.
func (s *Scheduler) forgetTies(run domain.RunID) {
	s.ties.mu.Lock()
	delete(s.ties.runs, run)
	s.ties.mu.Unlock()
}

// sizeAttachments reads what ties each member to run now, and names each
// connection a restart would end, in a stable order. A shell tab a member
// typed in counts as theirs while it is open. name gives a member's
// display name.
func (s *Scheduler) sizeAttachments(run domain.RunID, name func(domain.MemberID) string) (attachments []sizeAttachment, connections []string) {
	open := map[string]bool{}
	prefix := string(ptyhost.RunShellSession(run, ""))
	for _, key := range s.cfg.PTY.ActiveSessions(prefix) {
		open[string(key)[len(prefix):]] = true
	}
	var controller domain.MemberID
	if s.cfg.Control != nil {
		if lease, held := s.cfg.Control.Status(string(run)); held {
			controller = lease.MemberID
		}
	}
	s.ties.mu.Lock()
	defer s.ties.mu.Unlock()
	members := make([]domain.MemberID, 0, len(s.ties.runs[run])+1)
	for member := range s.ties.runs[run] {
		members = append(members, member)
	}
	if controller != "" && !slices.Contains(members, controller) {
		members = append(members, controller)
	}
	slices.Sort(members)
	for _, member := range members {
		a := sizeAttachment{member: member, control: member == controller}
		if tie := s.ties.runs[run][member]; tie != nil {
			a.ssh, a.forward = tie.ssh > 0, len(tie.forwards) > 0
			for tab, at := range tie.tabs {
				if !open[tab] {
					delete(tie.tabs, tab)
					continue
				}
				a.shellProcess = true
				if at.After(a.lastInput) {
					a.lastInput = at
				}
			}
			if a.ssh {
				connections = append(connections, name(member)+"'s SSH connection")
			}
			ports := make([]uint32, 0, len(tie.forwards))
			for port := range tie.forwards {
				ports = append(ports, port)
			}
			slices.SortFunc(ports, func(a, b uint32) int { return cmp.Compare(a, b) })
			for _, port := range ports {
				connections = append(connections, name(member)+"'s forward of port "+strconv.FormatUint(uint64(port), 10))
			}
		}
		attachments = append(attachments, a)
	}
	return attachments, connections
}

// memberNames gives display names from the store, and the member's id when
// the read fails.
func (s *Scheduler) memberNames(ctx context.Context) func(domain.MemberID) string {
	return func(member domain.MemberID) string {
		m, err := s.cfg.Store.GetMember(ctx, member)
		if err != nil || m.DisplayName == "" {
			return string(member)
		}
		return m.DisplayName
	}
}
