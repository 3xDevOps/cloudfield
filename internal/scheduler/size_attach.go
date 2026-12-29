package scheduler

import (
	"slices"
	"strconv"
	"sync"
	"time"

	"github.com/cloudfield-ai/cloudfield/internal/control"
	"github.com/cloudfield-ai/cloudfield/internal/domain"
	"github.com/cloudfield-ai/cloudfield/internal/ptyhost"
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
	if len(s.cfg.Sizes) == 0 || member == "" {
		return func() {}
	}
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
	if len(s.cfg.Sizes) == 0 || member == "" {
		return
	}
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
// typed in counts as theirs while it is open.
func (s *Scheduler) sizeAttachments(run domain.RunID) (attachments []sizeAttachment, connections []string, tracked int, err error) {
	open := map[string]bool{}
	prefix := string(ptyhost.RunShellSession(run, ""))
	for _, key := range s.cfg.PTY.ActiveSessions(prefix) {
		open[string(key)[len(prefix):]] = true
	}
	var controller domain.MemberID
	if s.cfg.Control != nil {
		// The final check runs under the lifecycle lock. A control
		// action can itself be waiting for this session to wake.
		err = s.cfg.Control.TryAdmitSnapshot(string(run), func(lease control.Snapshot, held bool) error {
			if held {
				controller = lease.MemberID
			}
			return nil
		})
		if err != nil {
			return nil, nil, 0, err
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
			tracked += tie.ssh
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
				connections = append(connections, "SSH connection")
			}
			ports := make([]uint32, 0, len(tie.forwards))
			for port, n := range tie.forwards {
				tracked += n
				ports = append(ports, port)
			}
			slices.Sort(ports)
			for _, port := range ports {
				connections = append(connections, "Forward of port "+strconv.FormatUint(uint64(port), 10))
			}
		}
		attachments = append(attachments, a)
	}
	return attachments, connections, tracked, nil
}

func (s *Scheduler) addSizeController(run domain.RunID, surface control.Surface, attached *[]sizeAttachment) {
	if s.cfg.Control != nil {
		if lease, held := s.cfg.Control.SurfaceStatus(string(run), surface); held && lease.Principal.MemberID != "" {
			*attached = append(*attached, sizeAttachment{member: lease.Principal.MemberID, control: true})
		}
	}
}
