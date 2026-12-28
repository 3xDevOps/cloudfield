package scheduler

import (
	"errors"
	"fmt"
	"slices"
	"strings"
	"testing"

	"github.com/cloudfield-ai/cloudfield/internal/domain"
	"github.com/cloudfield-ai/cloudfield/internal/events"
	"github.com/cloudfield-ai/cloudfield/internal/guest"
	"github.com/cloudfield-ai/cloudfield/internal/protocol"
)

// heldEnvironments is the machines that hold each saved environment.
type heldEnvironments map[string][]string

func (h heldEnvironments) Holding(image string, machines []string) []string {
	return slices.DeleteFunc(slices.Clone(machines), func(m string) bool { return !slices.Contains(h[image], m) })
}

// A session that starts from a saved environment goes only to a machine that
// holds a copy, and stays here without a word until one does.
func TestASavedEnvironmentGoesOnlyWhereACopyIs(t *testing.T) {
	t.Parallel()
	const image = "cloudfield/member-one:1"
	held := heldEnvironments{}
	machines := &fakeMachines{}
	e := newTestEnv(t, func(c *Config) {
		c.WorkerSessions, c.Machines, c.Environments = &fakeWorkerSessions{}, machines, held
	})
	h := joinMachine(t, e, domain.HostOn)
	machines.answer = string(h.ID)
	member := *e.member
	member.Image = image
	choose := func(pin string) (domain.HostID, error) {
		return e.sched.chooseMachine(t.Context(), e.ws, &member, e.member.ID, "run-0000000001", withLimits(domain.LaunchOptions{Machine: pin}))
	}
	if machine, err := choose(""); err != nil || machine != "" || len(machines.needs) != 0 {
		t.Fatalf("without a copy = %q, %v, asked %v; want this server", machine, err, machines.needs)
	}
	var refusal *protocol.Error
	if _, err := choose(string(h.ID)); !errors.As(err, &refusal) || !strings.Contains(refusal.Message, "machine rack has no copy of your saved environment yet") {
		t.Fatalf("pinned without a copy: %v; want a refusal that says so", err)
	}
	held[image] = []string{string(h.ID)}
	for _, pin := range []string{"", string(h.ID)} {
		if machine, err := choose(pin); err != nil || machine != h.ID {
			t.Fatalf("with a copy, pin %q = %q, %v; want %s", pin, machine, err, h.ID)
		}
	}
	// One that does not start is passed over, as the launch itself does: the
	// session starts from the standard image, which needs no copy.
	delete(held, image)
	e.sched.mu.Lock()
	e.sched.unstartableImages[image] = "it does not boot"
	e.sched.mu.Unlock()
	if machine, err := choose(string(h.ID)); err != nil || machine != h.ID {
		t.Fatalf("pinned with an environment that does not start = %q, %v; want %s", machine, err, h.ID)
	}
	if err := e.db.UpdateMemberImage(t.Context(), e.member.ID, image); err != nil {
		t.Fatal(err)
	}
	if used, err := e.sched.EnvironmentInUse(t.Context(), e.member.ID); err != nil || used != "" {
		t.Fatalf("the environment in use = %q, %v; want the standard image", used, err)
	}
}

// The note of a session closed after its machine switched its VM off names
// the machine as people do. Any other failure keeps its own reason.
func TestACloseOfAVMItsMachineSwitchedOffSaysWhatIsKept(t *testing.T) {
	t.Parallel()
	e, _, h := newMachineEnv(t, domain.HostOn)
	run, err := e.launchLimited(t, domain.LaunchOptions{})
	if err != nil {
		t.Fatal(err)
	}
	sub := e.subscribe(t)
	e.sched.mu.Lock()
	entry := e.sched.runs[run.ID]
	e.sched.mu.Unlock()
	for _, c := range []struct {
		err  error
		want string
	}{
		{fmt.Errorf("capture on %s: %w", h.ID, guest.ErrVMNotRunning),
			"rack had switched this session's VM off, so its uncommitted files were not committed; they are kept, and Resume brings them back."},
		{errors.New("no space left"), "Cloudfield could not boot this session's VM before removing it, so it keeps the session's checkout: no space left. " +
			"Resume starts a new sandbox with that checkout, and Discard deletes it."},
	} {
		e.sched.noBoot(t.Context(), entry, &captureBootFailure{c.err})
		for {
			got := waitTimelineEvent(t, sub, run.ID, events.TimelineNote).Payload.(events.TimelinePayload).Message
			if got == c.want {
				break
			}
			if strings.Contains(got, "switched") || strings.Contains(got, "could not boot") {
				t.Fatalf("the note = %q, want %q", got, c.want)
			}
		}
	}
}
