package scheduler

import (
	"context"
	"errors"
	"fmt"
	"io/fs"
	"log/slog"
	"os"
	"path/filepath"
	"reflect"
	"time"

	"github.com/cloudfield-ai/cloudfield/internal/domain"
	"github.com/cloudfield-ai/cloudfield/internal/runtime"
)

// AssistantReadyWindow is how long a ready assistant container is kept
// after the member's assistant last started.
const AssistantReadyWindow = 5 * time.Minute

// readyAssistant is a started assistant container that no exec has run in,
// created under key from spec, kept until until.
type readyAssistant struct {
	key   string
	id    runtime.ID
	spec  runtime.Spec
	until time.Time
	timer *time.Timer
}

func assistantNextCreationKey(member domain.MemberID) string {
	return "assistant-next:" + string(member)
}

// assistantKeys are the two keys the member's assistant containers take
// turns with: the ready container is created under the one the running
// container does not hold.
func assistantKeys(member domain.MemberID) [2]string {
	return [2]string{assistantCreationKey(member), assistantNextCreationKey(member)}
}

// assistantReadyRecord names the key of the member's ready container, written
// before it is created, so a server that stops without releasing it removes
// it at its next start. No container mounts the file.
func assistantReadyRecord(root string, member domain.MemberID) string {
	return filepath.Join(root, string(member), "ready")
}

// assistantStartRecord names the container a start took, from before the
// start can fail until its exec runs or the container is gone, so a server
// that could not remove it, or stopped first, removes it at its next start.
// It names the container's id: a later container under the same key is not
// the one to remove.
func assistantStartRecord(root string, member domain.MemberID) string {
	return filepath.Join(root, string(member), "starting")
}

// recordStartingAssistant writes cid to the start record whole, through a
// rename, so the record never names part of an id.
func (s *Scheduler) recordStartingAssistant(member domain.MemberID, cid runtime.ID) error {
	record := assistantStartRecord(s.cfg.AssistantDir, member)
	if err := os.WriteFile(record+".new", []byte(cid), 0o600); err != nil {
		return fmt.Errorf("scheduler: record the starting assistant container: %w", err)
	}
	if err := os.Rename(record+".new", record); err != nil {
		return fmt.Errorf("scheduler: record the starting assistant container: %w", err)
	}
	return nil
}

// dropStartingAssistant destroys cid, the container a start took, and
// then the start record; a failed destroy keeps the record.
func (s *Scheduler) dropStartingAssistant(ctx context.Context, member domain.MemberID, cid runtime.ID) error {
	var err error
	if workers := s.workerAssistants(); workers != nil {
		err = workers.RemoveWorkerAssistant(ctx, member, cid)
	} else {
		err = s.destroyTerminalContainer(ctx, cid)
	}
	if err != nil {
		return fmt.Errorf("scheduler: destroy the assistant container: %w", err)
	}
	return removeRecord(assistantStartRecord(s.cfg.AssistantDir, member))
}

func (s *Scheduler) readyAssistant(member domain.MemberID) *readyAssistant {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.assistantReady[member]
}

func (s *Scheduler) setReadyAssistant(member domain.MemberID, r *readyAssistant) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if r == nil {
		delete(s.assistantReady, member)
		return
	}
	if s.assistantReady == nil {
		s.assistantReady = make(map[domain.MemberID]*readyAssistant)
	}
	s.assistantReady[member] = r
}

// PrepareAssistantContainer keeps one container ready for the member's next
// assistant start, until AssistantReadyWindow after the last call. It holds
// no exec and nothing of any earlier container but the mounts every
// assistant container has.
func (s *Scheduler) PrepareAssistantContainer(ctx context.Context, member domain.MemberID) error {
	// A worker reserves a fresh VM for the current launch only.
	if s.workerAssistants() != nil {
		return nil
	}
	lock := s.assistantLock(member)
	lock.Lock()
	defer lock.Unlock()
	if r := s.readyAssistant(member); r != nil {
		r.until = time.Now().Add(AssistantReadyWindow)
		r.timer.Reset(AssistantReadyWindow)
		return nil
	}
	if _, err := s.cfg.Store.GetMember(ctx, member); err != nil {
		return fmt.Errorf("scheduler: the assistant's member: %w", err)
	}
	key := ""
	for _, k := range assistantKeys(member) {
		_, err := s.cfg.Runtime.FindByCreationKey(ctx, k)
		if errors.Is(err, runtime.ErrNotFound) {
			key = k
			break
		}
		if err != nil {
			return fmt.Errorf("scheduler: find container %s: %w", k, err)
		}
	}
	if key == "" {
		return errors.New("scheduler: both assistant containers exist; the next start replaces them")
	}
	release, err := s.tryReserveCapacity(ctx, &memoryClaim{bytes: startupMemoryBytes, op: opStart})
	if err != nil {
		return fmt.Errorf("scheduler: prepare the assistant container: %w", err)
	}
	defer release()
	record := assistantReadyRecord(s.cfg.AssistantDir, member)
	if err = os.WriteFile(record, []byte(key), 0o600); err != nil {
		return fmt.Errorf("scheduler: record the ready assistant container: %w", err)
	}
	cid, spec, err := s.createAssistantContainer(ctx, member, key)
	if err != nil {
		return errors.Join(err, removeRecord(record))
	}
	r := &readyAssistant{key: key, id: cid, spec: spec, until: time.Now().Add(AssistantReadyWindow)}
	r.timer = time.AfterFunc(AssistantReadyWindow, func() { s.expireReadyAssistant(member, r) })
	s.setReadyAssistant(member, r)
	return nil
}

func (s *Scheduler) expireReadyAssistant(member domain.MemberID, r *readyAssistant) {
	lock := s.assistantLock(member)
	lock.Lock()
	defer lock.Unlock()
	// A prepare that waited for the lock as the timer fired moved until.
	if s.readyAssistant(member) != r || time.Now().Before(r.until) {
		return
	}
	ctx, cancel := context.WithTimeout(context.Background(), terminalCleanupTimeout)
	defer cancel()
	if err := s.releaseReadyAssistant(ctx, member); err != nil {
		slog.Warn("scheduler: release the ready assistant container; the server's next start removes it", "member", member, "error", err)
	}
}

// takeAssistantContainer starts the member's assistant in the ready
// container, or in a new one when none is ready or readyUsable refuses the
// ready one. For starting, the container is in the start record before the
// call returns it. Callers hold assistantLock and removed the running
// container.
func (s *Scheduler) takeAssistantContainer(ctx context.Context, member domain.MemberID, starting bool) (runtime.ID, error) {
	if r := s.readyAssistant(member); r != nil {
		spec, err := s.assistantContainerPlan(ctx, member, r.key)
		if err != nil {
			return "", err
		}
		if s.readyUsable(ctx, r, spec) {
			r.timer.Stop()
			s.setReadyAssistant(member, nil)
			ready := assistantReadyRecord(s.cfg.AssistantDir, member)
			if starting {
				err = s.recordStartingAssistant(member, r.id)
			}
			if err == nil {
				err = removeRecord(ready)
			}
			if err != nil {
				if destroyErr := s.destroyTerminalContainer(ctx, r.id); destroyErr != nil {
					return "", errors.Join(err, destroyErr)
				}
				return "", errors.Join(err, removeRecord(ready), removeRecord(assistantStartRecord(s.cfg.AssistantDir, member)))
			}
			return r.id, nil
		}
		if err = s.releaseReadyAssistant(ctx, member); err != nil {
			return "", err
		}
	}
	cid, _, err := s.createAssistantContainer(ctx, member, assistantCreationKey(member))
	if err != nil || !starting {
		return cid, err
	}
	if err = s.recordStartingAssistant(member, cid); err != nil {
		return "", errors.Join(err, s.dropStartingAssistant(ctx, member, cid))
	}
	return cid, nil
}

// imageIDResolver is implemented by *runtime.Docker and the VM runtime.
type imageIDResolver interface {
	ImageID(ctx context.Context, ref string) (string, error)
}

// readyUsable reports whether r still runs, was made from spec, and from the
// image spec.Image names now: a tag moved after r was made, or an image id
// the runtime cannot tell, makes the start create a new container.
func (s *Scheduler) readyUsable(ctx context.Context, r *readyAssistant, spec runtime.Spec) bool {
	resolver, ok := s.cfg.Runtime.(imageIDResolver)
	if !ok || !reflect.DeepEqual(spec, r.spec) {
		return false
	}
	info, err := s.cfg.Runtime.Inspect(ctx, r.id)
	if err != nil || info.Exited || info.ImageID == "" {
		return false
	}
	current, err := resolver.ImageID(ctx, spec.Image)
	return err == nil && current == info.ImageID
}

// releaseReadyAssistant destroys the member's ready container. Callers hold
// assistantLock. A failure keeps the record, so the server's next start
// removes it.
func (s *Scheduler) releaseReadyAssistant(ctx context.Context, member domain.MemberID) error {
	r := s.readyAssistant(member)
	if r == nil {
		return nil
	}
	r.timer.Stop()
	s.setReadyAssistant(member, nil)
	if err := s.destroyTerminalContainer(ctx, r.id); err != nil {
		return fmt.Errorf("scheduler: destroy the ready assistant container: %w", err)
	}
	return removeRecord(assistantReadyRecord(s.cfg.AssistantDir, member))
}

// StopAssistantContainers destroys the member's assistant containers, the
// one the assistant ran in, the ready one and an adapter install's, as when
// they turn the assistant off. Their home, and with it the conversation,
// stays. The install's goes first, outside the lock: an install holds the
// lock for as long as it runs, and losing its container ends it. A failed
// removal does not skip the others. The removals take at most the time ctx
// had left when this was called.
func (s *Scheduler) StopAssistantContainers(ctx context.Context, member domain.MemberID) error {
	budget := terminalCleanupTimeout
	if d, ok := ctx.Deadline(); ok {
		budget = min(budget, max(time.Until(d), 0))
	}
	install := s.removeByCreationKey(ctx, assistantInstallCreationKey(member))
	lock := s.assistantLock(member)
	lock.Lock()
	defer lock.Unlock()
	// Waiting for the lock through an install must not spend the removals'
	// time: they get what the caller had left when it called, at most
	// terminalCleanupTimeout.
	ctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), budget)
	defer cancel()
	return errors.Join(install, s.releaseReadyAssistant(ctx, member), s.removeAssistantContainer(ctx, member),
		s.removeByCreationKey(ctx, assistantInstallCreationKey(member)))
}

// ReleaseReadyAssistantContainers destroys every member's ready assistant
// container, those an earlier server process recorded included, and each
// container a start record names.
func (s *Scheduler) ReleaseReadyAssistantContainers(ctx context.Context) error {
	if s.cfg.AssistantDir == "" {
		return nil
	}
	entries, err := os.ReadDir(s.cfg.AssistantDir)
	if errors.Is(err, fs.ErrNotExist) {
		return nil
	}
	if err != nil {
		return fmt.Errorf("scheduler: list the assistant directories: %w", err)
	}
	var errs []error
	for _, entry := range entries {
		if entry.IsDir() {
			errs = append(errs, s.releaseRecordedAssistant(ctx, domain.MemberID(entry.Name())))
		}
	}
	return errors.Join(errs...)
}

func (s *Scheduler) releaseRecordedAssistant(ctx context.Context, member domain.MemberID) error {
	lock := s.assistantLock(member)
	lock.Lock()
	defer lock.Unlock()
	return errors.Join(s.releaseRecordedReady(ctx, member), s.releaseRecordedStart(ctx, member))
}

func (s *Scheduler) releaseRecordedReady(ctx context.Context, member domain.MemberID) error {
	if err := s.releaseReadyAssistant(ctx, member); err != nil {
		return err
	}
	record := assistantReadyRecord(s.cfg.AssistantDir, member)
	key, err := os.ReadFile(record)
	if errors.Is(err, fs.ErrNotExist) {
		return nil
	}
	if err != nil {
		return fmt.Errorf("scheduler: read the ready assistant container's record: %w", err)
	}
	if err = s.removeByCreationKey(ctx, string(key)); err != nil {
		return err
	}
	return removeRecord(record)
}

func (s *Scheduler) releaseRecordedStart(ctx context.Context, member domain.MemberID) error {
	id, err := os.ReadFile(assistantStartRecord(s.cfg.AssistantDir, member))
	if errors.Is(err, fs.ErrNotExist) {
		return nil
	}
	if err != nil {
		return fmt.Errorf("scheduler: read the starting assistant container's record: %w", err)
	}
	return s.dropStartingAssistant(ctx, member, runtime.ID(id))
}

func removeRecord(path string) error {
	if err := os.Remove(path); err != nil && !errors.Is(err, fs.ErrNotExist) {
		return fmt.Errorf("scheduler: remove the assistant container's record: %w", err)
	}
	return nil
}
