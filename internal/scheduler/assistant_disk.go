package scheduler

import (
	"fmt"
	"math"
	"strings"
	"time"

	"github.com/cloudfield-ai/cloudfield/internal/disk"
	"github.com/cloudfield-ai/cloudfield/internal/domain"
	"github.com/cloudfield-ai/cloudfield/internal/protocol"
)

// assistantDiskLimit is the most a member's Assistant conversation files
// and history may take before new turns are refused.
const assistantDiskLimit = 2 << 30

const (
	assistantDiskOver      = "scheduler: your Assistant's files take %s, over their %s limit (conversation files %s, history %s, measured %s UTC). New turns start again below it: New conversation deletes the conversation files; Delete history deletes the history"
	assistantDiskUncounted = "scheduler: your Assistant's files are too many to measure (more than %d files and folders, or nested more than %d deep); New conversation deletes the conversation files"
)

// AssistantFilesError refuses an Assistant start at the limit on its
// files; its text, with the measured sizes, is for the member only.
type AssistantFilesError struct{ Text string }

func (e *AssistantFilesError) Error() string { return e.Text }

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
// when an adapter or a one-off ends or a conversation is reset, with the
// sandbox option on.
func (s *Scheduler) MeasureAssistantDisk(member domain.MemberID) error {
	if !s.cfg.AssistantSandbox {
		return nil
	}
	lock := s.assistantLock(member)
	lock.Lock()
	defer lock.Unlock()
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
		return &AssistantFilesError{fmt.Sprintf(assistantDiskUncounted, disk.SessionEntries, disk.SessionDepth)}
	case d.Bytes >= d.LimitBytes:
		return &AssistantFilesError{fmt.Sprintf(assistantDiskOver, protocol.DiskSize(d.Bytes), protocol.DiskSize(d.LimitBytes),
			protocol.DiskSize(d.Parts.Home), protocol.DiskSize(d.Parts.History), assistantDiskTime(&d))}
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
// parts of its layout and keeps the measure. The history is items.jsonl and
// history/; one-off logs count only in the whole directory. A walk past the
// caps keeps the whole directory at least at its last measure, and a
// failed walk drops the kept measure. Sums hold at math.MaxInt64. The
// caller holds the member's assistantLock.
func (s *Scheduler) measureAssistantDisk(member domain.MemberID) (protocol.AssistantDisk, error) {
	at := s.cfg.Now().UTC()
	sizes, uncounted, err := disk.MeasureTree(s.cfg.AssistantDir, string(member))
	if err != nil {
		s.mu.Lock()
		delete(s.assistantDisks, member)
		s.mu.Unlock()
		return protocol.AssistantDisk{}, fmt.Errorf("scheduler: measure your Assistant's files: %w", err)
	}
	d := protocol.AssistantDisk{LimitBytes: assistantDiskLimit, Uncounted: uncounted, MeasuredAt: at.Format(time.RFC3339)}
	for name, n := range sizes {
		part := &d.Parts.Other
		switch {
		case name == "home":
			part = &d.Parts.Home
		case name == "items.jsonl", name == "history", strings.HasPrefix(name, "items.jsonl.ended-"):
			part = &d.Parts.History
		case name == "install":
			part = &d.Parts.Install
		case name == vmDatabasesDirName:
			part = &d.Parts.VMDatabases
		}
		*part = addCapped(*part, n)
		d.TotalBytes = addCapped(d.TotalBytes, n)
	}
	d.Bytes = addCapped(d.Parts.Home, d.Parts.History)
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.assistantDisks == nil {
		s.assistantDisks = make(map[domain.MemberID]protocol.AssistantDisk)
	}
	if last, ok := s.assistantDisks[member]; ok && uncounted {
		d.TotalBytes = max(d.TotalBytes, last.TotalBytes)
	}
	s.assistantDisks[member] = d
	return d, nil
}

// addCapped adds two sizes, holding at math.MaxInt64.
func addCapped(a, b int64) int64 {
	if a > math.MaxInt64-b {
		return math.MaxInt64
	}
	return a + b
}
