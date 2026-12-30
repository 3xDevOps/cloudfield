package helper

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"strconv"
	"testing"

	"github.com/cloudfield-ai/cloudfield/internal/guest"
	"github.com/cloudfield-ai/cloudfield/internal/guest/guestpb"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"
)

func memoryFixture(t *testing.T, ceiling uint64) *service {
	t.Helper()
	c := &sessionCgroup{dir: t.TempDir()}
	if err := os.WriteFile(filepath.Join(c.dir, "memory.max"), nil, 0o600); err != nil {
		t.Fatal(err)
	}
	info := filepath.Join(c.dir, "meminfo")
	setGuestRAM(t, info, (16<<30)+(512<<20))
	if err := c.setBootMemory(info, guest.Config{
		MemoryLimit: 16 << 30, MemoryCeiling: ceiling, Checkouts: []guest.CheckoutMount{{Key: "repo"}},
	}); err != nil {
		t.Fatal(err)
	}
	return newService(testProcs, c, "boot", "")
}

func setGuestRAM(t *testing.T, path string, total uint64) {
	t.Helper()
	data := fmt.Sprintf("MemTotal: %d kB\nMemAvailable: %d kB\n", total>>10, total>>10-256*1024)
	if err := os.WriteFile(path, []byte(data), 0o600); err != nil {
		t.Fatal(err)
	}
}

func TestSessionMemoryRequiresHostOptIn(t *testing.T) {
	s := memoryFixture(t, 0)
	for _, req := range []*guestpb.SessionMemoryRequest{{}, {FromBytes: 16 << 30, TargetBytes: 20 << 30}} {
		if _, err := s.SessionMemory(t.Context(), req); status.Code(err) != codes.FailedPrecondition {
			t.Errorf("ordinary boot accepted %v: %v", req, err)
		}
	}
}

func TestSessionMemoryNeedsTheFullInitialLimit(t *testing.T) {
	c := &sessionCgroup{dir: t.TempDir()}
	info := filepath.Join(c.dir, "meminfo")
	setGuestRAM(t, info, 16<<30)
	cfg := guest.Config{MemoryLimit: 16 << 30, MemoryCeiling: 20 << 30}
	if err := c.setBootMemory(info, cfg); err == nil || c.growth != nil {
		t.Fatalf("boot accepted growth with less than the initial limit: %v", err)
	}
	cfg.MemoryCeiling = 0
	if err := c.setBootMemory(info, cfg); err != nil {
		t.Fatal(err)
	}
	if got, want := c.memoryMax.Load(), uint64(16<<30-256<<20-sessionReserve); got != want {
		t.Fatalf("ordinary boot limit %d, want %d", got, want)
	}
}

func TestSessionMemoryPreservesBootReserve(t *testing.T) {
	const old, target, reserve = 16 << 30, 20 << 30, 512 << 20
	s := memoryFixture(t, target)
	c := s.cgroup
	ctx := t.Context()
	before, err := s.SessionMemory(ctx, &guestpb.SessionMemoryRequest{})
	if err != nil || before.LimitBytes != old || before.OnlineBytes != old+reserve {
		t.Fatalf("before growth: %v, %v", before, err)
	}
	req := &guestpb.SessionMemoryRequest{FromBytes: old, TargetBytes: target}
	setGuestRAM(t, c.growth.meminfo, target+reserve-1024)
	if _, err = s.SessionMemory(ctx, req); status.Code(err) != codes.FailedPrecondition {
		t.Fatalf("accepted a partial increase: %v", err)
	}
	setGuestRAM(t, c.growth.meminfo, target+reserve+1<<20)
	for _, invalid := range []*guestpb.SessionMemoryRequest{
		{TargetBytes: target}, {FromBytes: old}, {FromBytes: old, TargetBytes: old},
		{FromBytes: old, TargetBytes: old - 1<<20}, {FromBytes: old, TargetBytes: target - 1},
		{FromBytes: old, TargetBytes: target + 1<<20}, {FromBytes: old - 1<<30, TargetBytes: target},
	} {
		if _, err = s.SessionMemory(ctx, invalid); err == nil {
			t.Errorf("accepted %v", invalid)
		}
	}
	canceled, cancel := context.WithCancel(ctx)
	cancel()
	if _, err = s.SessionMemory(canceled, req); status.Code(err) != codes.Canceled {
		t.Errorf("canceled request: %v", err)
	}
	check := func(want uint64) {
		t.Helper()
		data, readErr := os.ReadFile(filepath.Join(c.dir, "memory.max"))
		if readErr != nil || string(data) != strconv.FormatUint(want, 10) || c.memoryMax.Load() != want {
			t.Fatalf("memory.max %q, %v, stats limit %d, want %d", data, readErr, c.memoryMax.Load(), want)
		}
	}
	check(old)
	setGuestRAM(t, c.growth.meminfo, target+reserve)
	for range 2 {
		reply, growErr := s.SessionMemory(ctx, req)
		if growErr != nil || reply.LimitBytes != target || reply.OnlineBytes != target+reserve {
			t.Fatalf("raise memory: %v, %v", reply, growErr)
		}
		check(target)
	}
	setGuestRAM(t, c.growth.meminfo, target)
	if _, err = s.SessionMemory(ctx, req); status.Code(err) != codes.FailedPrecondition {
		t.Errorf("retry ignored missing reserve: %v", err)
	}
	check(target)
}

func TestSessionMemoryReconcilesOnlyAPendingWrite(t *testing.T) {
	const old, target = 16 << 30, 20 << 30
	s := memoryFixture(t, target)
	c := s.cgroup
	setGuestRAM(t, c.growth.meminfo, target+512<<20)
	file := filepath.Join(c.dir, "memory.max")
	query := &guestpb.SessionMemoryRequest{}
	for _, data := range []string{"max", "0", strconv.FormatUint(target, 10)} {
		if err := os.WriteFile(file, []byte(data), 0o600); err != nil {
			t.Fatal(err)
		}
		if _, err := s.SessionMemory(t.Context(), query); err == nil || c.memoryMax.Load() != old {
			t.Errorf("adopted unexpected memory.max %q: %v", data, err)
		}
	}
	// The kernel applied the host's request, then its readback failed.
	c.growth.pending = target
	if err := os.Remove(c.growth.meminfo); err != nil {
		t.Fatal(err)
	}
	if _, err := s.SessionMemory(t.Context(), query); err == nil || c.memoryMax.Load() != old {
		t.Fatalf("used an unverified write: %v", err)
	}
	setGuestRAM(t, c.growth.meminfo, target+512<<20)
	after, err := s.SessionMemory(t.Context(), query)
	if err != nil || after.LimitBytes != target || c.memoryMax.Load() != target || c.growth.pending != 0 {
		t.Errorf("readback after a lost reply: %v, %v, stats limit %d", after, err, c.memoryMax.Load())
	}
}

func TestSessionMemoryRejectsACompetingIncrease(t *testing.T) {
	s := memoryFixture(t, 24<<30)
	setGuestRAM(t, s.cgroup.growth.meminfo, 25<<30)
	done := make(chan error, 2)
	for _, target := range []uint64{20 << 30, 24 << 30} {
		go func() {
			_, err := s.SessionMemory(t.Context(), &guestpb.SessionMemoryRequest{FromBytes: 16 << 30, TargetBytes: target})
			done <- err
		}()
	}
	first, second := <-done, <-done
	if first != nil {
		first, second = second, first
	}
	if first != nil || status.Code(second) != codes.FailedPrecondition {
		t.Fatalf("two increases from the same limit: %v, %v", first, second)
	}
}
