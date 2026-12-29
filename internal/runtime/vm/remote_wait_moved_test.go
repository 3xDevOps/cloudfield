package vm

import (
	"context"
	"errors"
	"testing"
	"time"

	"google.golang.org/protobuf/proto"

	"github.com/cloudfield-ai/cloudfield/internal/domain"
	"github.com/cloudfield-ai/cloudfield/internal/hostproto/hostpb"
	"github.com/cloudfield-ai/cloudfield/internal/runtime"
)

// listing is fakeHosts whose lists are copies, as a machine's answers are,
// so a test changes a VM while a wait reads the last list of it.
type listing struct {
	*fakeHosts
	// during runs once, after the next list was read from its machine and
	// before it is answered.
	during func()
}

func (l *listing) List(_ context.Context, host domain.HostID) (*hostpb.ListReply, error) {
	l.mu.Lock()
	if l.listFails > 0 {
		l.listFails--
		l.mu.Unlock()
		return nil, errors.New("the machine is unreachable")
	}
	reply := &hostpb.ListReply{}
	if host == l.host {
		for _, v := range l.vms {
			reply.Vms = append(reply.Vms, proto.CloneOf(v))
		}
	}
	during := l.during
	l.during = nil
	l.mu.Unlock()
	if during != nil {
		during()
	}
	return reply, nil
}

// waiting is a wait on run-a's VM, on machine-1 at generation 3 in its
// second boot, that has seen that boot.
func waiting(t *testing.T) (*listing, <-chan error, func() runtime.ExitStatus) {
	t.Helper()
	h := newHarness(t)
	hosts := &listing{fakeHosts: newFakeHosts("run-a")}
	r := &Runtime{vms: h.engine, remote: mustRemote(t, hosts)}
	id, err := r.Create(t.Context(), sessionSpec("run-a"))
	if err != nil {
		t.Fatal(err)
	}
	if err = r.Start(t.Context(), id); err != nil {
		t.Fatal(err)
	}
	hosts.mu.Lock()
	hosts.vms["run-a"].Boots = 2
	hosts.mu.Unlock()
	if _, err = r.Inspect(t.Context(), id); err != nil {
		t.Fatal(err)
	}
	done := make(chan error, 1)
	var status runtime.ExitStatus
	ctx, cancel := context.WithTimeout(t.Context(), 8*remoteWaitPoll)
	t.Cleanup(cancel)
	go func() {
		st, waitErr := r.Wait(ctx, id)
		status = st
		done <- waitErr
	}()
	return hosts, done, func() runtime.ExitStatus { return status }
}

// stillWaiting fails the test if the wait ends before the VM that took
// over was listed, and then has that VM exit with 7: the wait ends with it.
func stillWaiting(t *testing.T, hosts *listing, done <-chan error, status func() runtime.ExitStatus) {
	t.Helper()
	select {
	case err := <-done:
		t.Fatalf("the wait ended with %+v, %v while the VM that took over runs", status(), err)
	case <-time.After(2*remoteWaitPoll + remoteWaitPoll/2):
	}
	hosts.exit(7)
	if err := <-done; err != nil || status().Code != 7 {
		t.Fatalf("the wait once the VM that took over exited = %+v, %v; want exit 7", status(), err)
	}
}

// A wait that saw its VM's second boot goes on, through a link that was
// lost, as a wait on the VM that took over on another machine: that VM's
// first boot is no later boot of the one it replaced.
func TestAWaitGoesOnWithTheVMThatTookOver(t *testing.T) {
	hosts, done, status := waiting(t)
	time.Sleep(remoteWaitPoll / 4)
	hosts.mu.Lock()
	hosts.listFails = 1
	hosts.vms["run-a"].Boots = 1
	hosts.mu.Unlock()
	hosts.move("machine-2", 4)
	stillWaiting(t, hosts, done, status)
}

// A list of the machine a VM left, answered after the VM that took over
// was named, says nothing of that VM: the wait does not take it for gone.
func TestAListOfTheMachineAVMLeftDoesNotEndItsWait(t *testing.T) {
	hosts, done, status := waiting(t)
	hosts.mu.Lock()
	hosts.during = func() { hosts.move("machine-2", 4) }
	hosts.mu.Unlock()
	stillWaiting(t, hosts, done, status)
}
