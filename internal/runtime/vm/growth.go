package vm

import (
	"context"
	"errors"
	"fmt"
	"math"
	"net/http"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/cloudfield-ai/cloudfield/internal/guest"
)

// Until the guest confirms its new limit, the unit needs room for the
// larger VM even across a lost reply and a server restart.
type memoryGrowth struct {
	TargetMiB   int64  `json:"target_mib"`
	OnlineBytes uint64 `json:"online_bytes"`
}

func (l launch) virtioMem() bool {
	method, _ := argField(l.Args, "--memory", "hotplug_method")
	return method == "virtio-mem"
}

// requested and actual can differ while the virtio-mem driver plugs blocks.
func (c chAPI) memory(ctx context.Context, base, desired int64) (requested, actual int64, err error) {
	var info struct {
		State  string `json:"state"`
		Actual int64  `json:"memory_actual_size"`
		Config struct {
			Memory struct {
				Size      int64  `json:"size"`
				Method    string `json:"hotplug_method"`
				Room      int64  `json:"hotplug_size"`
				Added     int64  `json:"hotplugged_size"`
				Hugepages bool   `json:"hugepages"`
			} `json:"memory"`
		} `json:"config"`
	}
	if err := c.call(ctx, http.MethodGet, "vm.info", nil, &info); err != nil {
		return 0, 0, err
	}
	m := info.Config.Memory
	if info.State != "Running" || m.Method != "VirtioMem" || m.Hugepages || m.Size != base ||
		m.Room < desired-base || m.Added < 0 || m.Added > desired-base || info.Actual < base || info.Actual > base+m.Added {
		return 0, 0, fmt.Errorf("cloud-hypervisor vm.info: state %q, memory %+v, actual %d cannot grow to %d bytes", info.State, m, info.Actual, desired)
	}
	return base + m.Added, info.Actual, nil
}

// growMemory requires the caller to have reserved the target's full host
// memory. A true return keeps that reservation even on error. A retry of
// the same increase finishes one interrupted after its record was written.
func (e *engine) growMemory(ctx context.Context, key string, from, target int64) (bool, error) {
	ctx, cancel := context.WithTimeout(ctx, chAPITimeout)
	defer cancel()
	unlock, err := e.lockCtx(ctx, key)
	if err != nil {
		return true, err
	}
	defer unlock()
	rec, err := e.load(key)
	if err != nil {
		return true, err
	}
	pending := rec.Growth != nil
	if from <= 0 || target <= from || target%(1<<20) != 0 || from%(1<<20) != 0 ||
		guestMiB(target>>20)+unitOverheadMiB > math.MaxInt64>>20 {
		return pending, fmt.Errorf("vm runtime: invalid memory increase from %d to %d bytes", from, target)
	}
	if rec.MemoryMiB != from>>20 || pending && rec.Growth.TargetMiB != target>>20 {
		return pending || rec.MemoryMiB > from>>20, fmt.Errorf("vm runtime: VM %s at %d MiB cannot grow from %d to %d bytes", key, rec.MemoryMiB, from, target)
	}
	up, err := e.running(ctx, key)
	if err != nil {
		return pending, err
	}
	if !up || !rec.session() || rec.Saved || rec.Exited || rec.CaptureMain || rec.Frozen || e.frozen(key) || e.rebooted(key) ||
		len(rec.HelperEnv) != 0 || len(rec.HelperAddr) != 0 {
		return pending, errors.New("vm runtime: memory growth requires a running, unshared session VM")
	}
	l, err := readLaunch(e.dir(key))
	if err != nil {
		return pending, err
	}
	i := slices.Index(l.Args, "--cmdline")
	if !l.virtioMem() || len(l.Shares) > 0 || i < 0 || i+1 >= len(l.Args) {
		return pending, errors.New("vm runtime: memory growth requires a virtio-mem boot without virtio-fs shares")
	}
	line, _, _ := strings.Cut(l.Args[i+1], " -- ")
	if !slices.Contains(strings.Fields(line), "memhp_default_state=online") {
		return pending, errors.New("vm runtime: guest boot lacks memhp_default_state=online")
	}
	cfg, err := guest.ParseCmdline(line)
	if err != nil {
		return pending, err
	}
	if cfg.MemoryCeiling < uint64(target) || cfg.MemoryLimit > uint64(from) || cfg.MemoryLimit == 0 {
		return pending, fmt.Errorf("vm runtime: VM %s booted with a memory limit of %d and ceiling of %d bytes", key, cfg.MemoryLimit, cfg.MemoryCeiling)
	}
	base := guestMiB(int64(cfg.MemoryLimit>>20)) << 20
	before, desired := guestMiB(rec.MemoryMiB)<<20, guestMiB(target>>20)<<20
	if (desired-base)%(2<<20) != 0 {
		return pending, errors.New("vm runtime: virtio-mem requires whole 2 MiB blocks")
	}
	api := newCHAPI(e.path(key, apiSocket))
	var ping struct {
		Version string `json:"version"`
	}
	if err = api.call(ctx, http.MethodGet, "vmm.ping", nil, &ping); err != nil {
		return pending, err
	}
	if ping.Version != "55.0.0" {
		return pending, fmt.Errorf("vm runtime: unsupported cloud-hypervisor version %q for memory growth", ping.Version)
	}
	requested, actual, err := api.memory(ctx, base, desired)
	if err != nil {
		return pending, err
	}
	resuming := pending && requested == desired && actual >= before
	if !resuming && (requested != before || actual != before) {
		return pending, fmt.Errorf("vm runtime: expected %d bytes of RAM, monitor requested %d and plugged %d", before, requested, actual)
	}
	h, err := e.helper(key)
	if err != nil {
		return pending, err
	}
	mem, err := h.SessionMemory(ctx, 0, 0)
	if err != nil {
		return pending, err
	}
	if mem.LimitBytes != uint64(from) && (!resuming || mem.LimitBytes != uint64(target)) ||
		mem.OnlineBytes < mem.LimitBytes || mem.OnlineBytes > uint64(requested) {
		return pending, fmt.Errorf("vm runtime: guest limit %d and online RAM %d disagree with the VM", mem.LimitBytes, mem.OnlineBytes)
	}
	capPath := filepath.Join(e.cgroup(key), "memory.max")
	cap, err := os.ReadFile(capPath)
	if err != nil {
		return pending, err
	}
	want := strconv.FormatInt(unitMemoryMiB(&record{MemoryMiB: target >> 20})<<20, 10)
	old := strconv.FormatInt(unitMemoryMiB(&record{MemoryMiB: rec.MemoryMiB})<<20, 10)
	if got := strings.TrimSpace(string(cap)); got != old && (!pending || got != want) {
		return pending, fmt.Errorf("vm runtime: unexpected unit memory.max %q before growth", got)
	}
	if !pending {
		rec.Growth = &memoryGrowth{TargetMiB: target >> 20, OnlineBytes: mem.OnlineBytes}
		if err = e.store(rec); err != nil {
			return false, err
		}
	}
	if err = syncDir(filepath.Dir(e.recordPath(key))); err != nil {
		return true, fmt.Errorf("vm runtime: sync memory growth: %w", err)
	}
	if err = e.units.SetProperty(ctx, unitName(key), "MemoryMax="+want); err != nil {
		return true, err
	}
	cap, err = os.ReadFile(capPath)
	if err != nil {
		return true, err
	}
	if strings.TrimSpace(string(cap)) != want {
		return true, fmt.Errorf("vm runtime: unit memory.max is %q, want %s", cap, want)
	}
	if requested == before {
		if err = api.call(ctx, http.MethodPut, "vm.resize", map[string]int64{"desired_ram": desired}, nil); err != nil {
			return true, err
		}
	}
	minOnline := rec.Growth.OnlineBytes + uint64(target-from)
	for {
		requested, actual, err = api.memory(ctx, base, desired)
		if err != nil {
			return true, err
		}
		if requested != desired {
			return true, fmt.Errorf("vm runtime: monitor requested %d bytes, want %d", requested, desired)
		}
		if actual == desired {
			mem, err = h.SessionMemory(ctx, 0, 0)
			if err != nil {
				return true, err
			}
			if mem.OnlineBytes >= minOnline && mem.OnlineBytes <= uint64(desired) {
				break
			}
		}
		select {
		case <-ctx.Done():
			return true, fmt.Errorf("vm runtime: waiting for %d bytes of RAM, %d plugged and %d online: %w", desired, actual, mem.OnlineBytes, ctx.Err())
		case <-time.After(helperRedial):
		}
	}
	mem, err = h.SessionMemory(ctx, uint64(from), uint64(target))
	if err != nil {
		return true, err
	}
	if mem.LimitBytes != uint64(target) || mem.OnlineBytes < minOnline || mem.OnlineBytes > uint64(desired) || e.rebooted(key) {
		return true, fmt.Errorf("vm runtime: guest did not confirm %d bytes, limit %d and online RAM %d", target, mem.LimitBytes, mem.OnlineBytes)
	}
	if rec.SwapMiB == 0 {
		rec.SwapMiB = rec.MemoryMiB
	}
	rec.MemoryMiB, rec.Growth = target>>20, nil
	return true, e.store(rec)
}
