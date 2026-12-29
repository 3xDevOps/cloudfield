package fleetlink

import (
	"bytes"
	"context"
	"errors"
	"testing"
	"time"

	"github.com/cloudfield-ai/cloudfield/internal/disk"
	"github.com/cloudfield-ai/cloudfield/internal/teamkey"
	"github.com/cloudfield-ai/cloudfield/internal/workersample"
)

type sampleInventory []workersample.Session

func (v sampleInventory) Sessions(context.Context) ([]workersample.Session, error) {
	return v, nil
}

func TestServeSendsOnlyTheMeasuredFieldsOfEachTeam(t *testing.T) {
	v, dir := newFakeViewer(t)
	const a, b teamkey.Key = "taaaaaaaaaaaa", "tbbbbbbbbbbbb"
	session := func(team teamkey.Key, memory, helpers uint64) workersample.Session {
		return workersample.Session{
			Team: team, ID: "r123", Generation: 1, State: workersample.Paused,
			ReadUsage: func(context.Context) (workersample.Usage, error) {
				return workersample.Usage{MemoryBytes: &memory, Helpers: &helpers}, nil
			},
		}
	}
	sampler, err := workersample.New(testWorker, workersample.Sources{
		Inventory:     sampleInventory{session(b, 200, 2), session(a, 100, 0)},
		AssignedTeams: func() []teamkey.Key { return []teamkey.Key{a, b} },
		Slice: func(teamkey.Key) (workersample.SliceReading, error) {
			return workersample.SliceReading{MemoryBytes: 300}, nil
		},
		Disk: func(_ context.Context, key teamkey.Key, _ *disk.FileSet) (uint64, error) {
			if key == b {
				return 0, errors.New("read /private/fixture: incomplete")
			}
			return 0, nil
		},
		Machine: workersample.Machine("/proc", dir),
	})
	if err != nil {
		t.Fatal(err)
	}
	opts := Options{
		Machine:  testMachine(t, dir, time.Millisecond),
		VMs:      func(context.Context) (int, error) { return 2, nil },
		Released: func() error { return nil },
		Capacity: func() (int, uint64, uint64) { return 4, 8 << 30, 1 << 40 },
		Observer: sampler,
	}
	ctx, cancel := context.WithCancel(t.Context())
	done := make(chan error, 1)
	go func() { done <- Serve(ctx, dir, opts) }()
	t.Cleanup(func() {
		cancel()
		if err := <-done; err != nil {
			t.Errorf("Serve: %v", err)
		}
	})
	v.subscription(0).demand(t, 'a', 1, nil)
	post := v.posted(0)
	if bytes.Contains(post.raw, []byte("private")) || post.proof.SampleSHA256 != digestOf(post.raw) {
		t.Fatalf("unexpected sample or digest: %s", post.raw)
	}
	teams := post.sample.Teams
	if len(teams) != 2 || teams[0].TeamID != a.String() || teams[1].TeamID != b.String() ||
		teams[0].Slice.DiskBytes == nil || *teams[0].Slice.DiskBytes != 0 || teams[1].Slice.DiskBytes != nil {
		t.Fatalf("expected measured zero and an absent disk reading: %s", post.raw)
	}
	for i, team := range teams {
		if len(team.VMs) != 1 {
			t.Fatalf("expected one VM per team: %s", post.raw)
		}
		vm := team.VMs[0]
		if vm.VMID != "r123" || vm.State != "paused" || vm.Helpers == nil || *vm.Helpers != uint64(i*2) ||
			vm.Use.MemoryBytes == nil || *vm.Use.MemoryBytes != uint64((i+1)*100) {
			t.Fatalf("unexpected VM reading for %s: %s", team.TeamID, post.raw)
		}
	}
}
