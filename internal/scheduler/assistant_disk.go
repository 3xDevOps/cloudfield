package scheduler

import (
	"fmt"
	"strings"
	"time"

	"github.com/3xDevOps/cloudfield/internal/disk"
	"github.com/3xDevOps/cloudfield/internal/domain"
	"github.com/3xDevOps/cloudfield/internal/protocol"
)

// assistantDiskLimit is the most a member's Assistant conversation files
// and history may take before new turns are refused.
const assistantDiskLimit = 2 << 30

const (
	assistantDiskOver      = "scheduler: your Assistant's files take %s, over their %s limit (conversation files %s, history %s, measured %s UTC). New turns start again below it: New conversation deletes the conversation files; Delete history deletes the history"
	assistantDiskUncounted = "scheduler: your Assistant's files are too many to measure (more than %d files and folders, or nested more than %d deep); New conversation deletes the conversation files"
)

// AssistantDisk is the last measure of the member's Assistant directory;
// nil before the first one, which the sandbox option off never takes.
func (s *Scheduler) AssistantDisk(member domain.MemberID) *protocol.AssistantDisk {
	s.mu.Lock()
	defer s.mu.Unlock()
	d, ok := s.assistantDisks[member]
	if !ok {
		return nil
	}
	return &d
}

// MeasureAssistantDisk measures the member's Assistant directory again, as
// when a one-off ends, with the sandbox option on.
func (s *Scheduler) MeasureAssistantDisk(member domain.MemberID) error {
	lock := s.assistantLock(member)
	lock.Lock()
	defer lock.Unlock()
	return s.remeasureAssistantDisk(member)
}

// remeasureAssistantDisk measures the member's Assistant directory with the
// sandbox option on. The caller holds the member's assistantLock.
func (s *Scheduler) remeasureAssistantDisk(member domain.MemberID) error {
	if !s.cfg.AssistantSandbox {
		return nil
	}
	_, err := s.measureAssistantDisk(member)
	return err
}

// checkAssistantDisk refuses a start other than a sign-in, with the
// sandbox option on, when the member's conversation files and history are
// at or over assistantDiskLimit, or too many to measure. It runs after the
// start cleaned the home, so it counts only what the start keeps, and
// refuses only on the measure it takes. The caller holds the member's
// assistantLock.
func (s *Scheduler) checkAssistantDisk(member domain.MemberID, signIn string) error {
	if !s.cfg.AssistantSandbox || signIn != "" {
		return nil
	}
	d, err := s.measureAssistantDisk(member)
	switch {
	case err != nil:
		return err
	case d.Uncounted:
		return fmt.Errorf(assistantDiskUncounted, disk.SessionEntries, disk.SessionDepth)
	case d.Bytes >= d.LimitBytes:
		return fmt.Errorf(assistantDiskOver, protocol.DiskSize(d.Bytes), protocol.DiskSize(d.LimitBytes),
			protocol.DiskSize(d.Parts.Home), protocol.DiskSize(d.Parts.History), assistantDiskTime(&d))
	}
	return nil
}

func assistantDiskTime(d *protocol.AssistantDisk) string {
	at, err := time.Parse(time.RFC3339, d.MeasuredAt)
	if err != nil {
		return d.MeasuredAt
	}
	return at.Format(time.DateTime)
}

// measureAssistantDisk measures the member's Assistant directory by the
// parts of its layout and keeps the measure. The caller holds the
// member's assistantLock.
func (s *Scheduler) measureAssistantDisk(member domain.MemberID) (protocol.AssistantDisk, error) {
	at := s.cfg.Now().UTC()
	sizes, uncounted, err := disk.MeasureTree(s.cfg.AssistantDir, string(member))
	if err != nil {
		return protocol.AssistantDisk{}, fmt.Errorf("scheduler: measure your Assistant's files: %w", err)
	}
	d := protocol.AssistantDisk{LimitBytes: assistantDiskLimit, Uncounted: uncounted, MeasuredAt: at.Format(time.RFC3339)}
	for name, n := range sizes {
		switch {
		case name == "home":
			d.Parts.Home += n
		case name == "history" || name == "one-offs" || strings.HasPrefix(name, "items.jsonl"):
			d.Parts.History += n
		case name == "install":
			d.Parts.Install += n
		case name == vmDatabasesDirName:
			d.Parts.VMDatabases += n
		default:
			d.Parts.Other += n
		}
		d.TotalBytes += n
	}
	d.Bytes = d.Parts.Home + d.Parts.History
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.assistantDisks == nil {
		s.assistantDisks = make(map[domain.MemberID]protocol.AssistantDisk)
	}
	s.assistantDisks[member] = d
	return d, nil
}
