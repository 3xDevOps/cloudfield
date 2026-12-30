package vm

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/cloudfield-ai/cloudfield/internal/guest"
)

const growthFrom, growthTarget = 16 << 30, 20 << 30

func TestGrowthReservationIncludesGuestOverhead(t *testing.T) {
	var r *Runtime
	delta := r.HostMemory(growthTarget) - r.HostMemory(growthFrom)
	if delta <= growthTarget-growthFrom || delta != (guestMiB(growthTarget>>20)-guestMiB(growthFrom>>20))<<20 {
		t.Fatalf("host reservation increase = %d MiB, session increase = %d MiB", delta>>20, (growthTarget-growthFrom)>>20)
	}
}

// Only this test boot gives a VM a ceiling. Pass the onlining policy to
// Linux before the helper's arguments, which must come last.
type growthBoot struct {
	units
	ceiling uint64
}

func (u growthBoot) Start(ctx context.Context, name string, argv, properties []string) error {
	dir := argv[len(argv)-1]
	l, err := readLaunch(dir)
	if err != nil {
		return err
	}
	if i := slices.Index(l.Args, "--cmdline"); i >= 0 {
		cfg, err := guest.ParseCmdline(l.Args[i+1])
		if err != nil {
			return err
		}
		cfg.MemoryCeiling = u.ceiling
		base, _, _ := strings.Cut(l.Args[i+1], " cloudfield.")
		l.Args[i+1], err = cfg.KernelArgs(base + " memhp_default_state=online")
		if err != nil {
			return err
		}
		room := guestMiB(int64(u.ceiling>>20)) - guestMiB(int64(cfg.MemoryLimit>>20))
		j := slices.Index(l.Args, "--memory")
		l.Args[j+1] += fmt.Sprintf(",hotplug_method=virtio-mem,hotplug_size=%dM", room)
		data, err := json.Marshal(l)
		if err != nil {
			return err
		}
		if err = writeFileAtomic(dir, filepath.Join(dir, launchFile), data); err != nil {
			return err
		}
	}
	return u.units.Start(ctx, name, argv, properties)
}

type fakeMemory struct {
	version, method            string
	base, room, added, plugged int64
	resize                     func(int64) error
}

func (m *fakeMemory) reply(state, endpoint string, body []byte, w http.ResponseWriter, r *http.Request) bool {
	switch endpoint {
	case "vmm.ping":
		_, _ = fmt.Fprintf(w, `{"version":%q}`, m.version)
	case "vm.info":
		_, _ = fmt.Fprintf(w, `{"state":%q,"config":{"memory":{"size":%d,"hotplug_method":%q,"hotplug_size":%d,"hotplugged_size":%d}},"memory_actual_size":%d}`,
			state, m.base, m.method, m.room, m.added, m.base+m.plugged)
		// Report the request before the guest driver plugs the blocks.
		m.plugged = m.added
	case "vm.resize":
		var req map[string]int64
		if r.Method != http.MethodPut || json.Unmarshal(body, &req) != nil || len(req) != 1 || req["desired_ram"] != m.base+m.room {
			http.Error(w, "unexpected resize request", http.StatusBadRequest)
		} else if err := m.resize(req["desired_ram"]); err != nil {
			http.Error(w, err.Error(), http.StatusGatewayTimeout)
		} else {
			w.WriteHeader(http.StatusNoContent)
		}
	default:
		return false
	}
	return true
}

func (g *fakeHelper) SessionMemory(ctx context.Context, from, target uint64) (guest.SessionMemory, error) {
	if g.memory == nil {
		return guest.SessionMemory{}, errors.ErrUnsupported
	}
	return g.memory(ctx, from, target)
}

func growthVM(t *testing.T, key string) (*harness, *fakeMemory) {
	t.Helper()
	h := newHarness(t)
	h.engine.units = growthBoot{units: h.units, ceiling: growthTarget}
	spec := sessionSpec(key)
	spec.MemoryLimitBytes = growthFrom
	h.createStarted(key, spec)
	if err := h.units.SetProperty(t.Context(), unitName(key), fmt.Sprintf("MemoryMax=%d", unitMemoryMiB(mustLoad(t, h.engine, key))<<20)); err != nil {
		t.Fatal(err)
	}
	v := h.units.vmm(key)
	m := &fakeMemory{version: "55.0.0", method: "VirtioMem", base: guestMiB(growthFrom>>20) << 20, room: 4224 << 20}
	m.resize = func(desired int64) error {
		rec, err := h.engine.load(key)
		if err != nil {
			return err
		}
		cap, err := os.ReadFile(h.engine.memoryMaxFile(key))
		if err != nil {
			return err
		}
		if rec.Growth == nil || rec.Growth.TargetMiB != growthTarget>>20 || string(cap) != fmt.Sprint(desired+unitOverheadMiB<<20) {
			return errors.New("monitor called before recording and raising the unit limit")
		}
		m.added = desired - m.base
		return nil
	}
	v.mu.Lock()
	v.memory = m
	v.mu.Unlock()
	limit := uint64(growthFrom)
	h.guest(key).memory = func(_ context.Context, from, target uint64) (guest.SessionMemory, error) {
		v.mu.Lock()
		defer v.mu.Unlock()
		if target != 0 {
			if m.plugged != m.room || from != growthFrom || target != growthTarget {
				return guest.SessionMemory{}, errors.New("premature or unexpected guest limit change")
			}
			limit = target
		}
		return guest.SessionMemory{LimitBytes: limit, OnlineBytes: uint64(m.base+m.plugged) - (256 << 20)}, nil
	}
	return h, m
}

func TestGrowthKeepsTheGuestAndItsSwapThroughPause(t *testing.T) {
	const key = "run-growth"
	h, _ := growthVM(t, key)
	ctx := t.Context()
	g := h.guest(key)
	main := g.Process(guest.MainID)
	if keep, err := h.engine.growMemory(ctx, key, growthFrom, growthTarget); err != nil || !keep {
		t.Fatalf("growth = %t, %v", keep, err)
	}
	if err := h.engine.save(ctx, key); err == nil || !strings.Contains(err.Error(), "virtio-mem") {
		t.Fatalf("file-backed save of a grown VM = %v", err)
	}
	if calls := h.units.vmm(key).called(); slices.Contains(calls, "vm.pause") || slices.Contains(calls, "vm.snapshot") {
		t.Fatalf("save touched the guest: %v", calls)
	}
	if err := h.engine.pause(ctx, key); err != nil || !h.engine.halted(ctx, key) {
		t.Fatalf("pause = %v", err)
	}
	if err := h.engine.resume(ctx, key); err != nil {
		t.Fatal(err)
	}
	rec := mustLoad(t, h.engine, key)
	if rec.Growth != nil || rec.MemoryMiB != growthTarget>>20 || rec.SwapMiB != growthFrom>>20 ||
		rec.Boots != 1 || len(g.boots) != 1 || g.Process(guest.MainID) != main {
		t.Fatalf("after wake: memory %d MiB, swap sized for %d MiB, boots %d", rec.MemoryMiB, rec.SwapMiB, rec.Boots)
	}
	cap, err := os.ReadFile(h.engine.memoryMaxFile(key))
	if err != nil || string(cap) != fmt.Sprint(unitMemoryMiB(rec)<<20) {
		t.Fatalf("after resume: memory.max %q, %v", cap, err)
	}
}

func TestGrowthRefusesIncompatibleBootsBeforeMutation(t *testing.T) {
	const key = "run-fixed"
	h := newHarness(t)
	spec := sessionSpec(key)
	spec.MemoryLimitBytes = growthFrom
	h.createStarted(key, spec)
	check := func(h *harness, want string) {
		t.Helper()
		if keep, err := h.engine.growMemory(t.Context(), key, growthFrom, growthTarget); err == nil || keep || !strings.Contains(err.Error(), want) {
			t.Fatalf("growth = %t, %v, want refusal with %q before mutation", keep, err, want)
		}
		if rec := mustLoad(t, h.engine, key); rec.Growth != nil || rec.MemoryMiB != growthFrom>>20 || slices.Contains(h.units.vmm(key).called(), "vm.resize") {
			t.Fatal("a refused increase changed the VM")
		}
	}
	check(h, "virtio-mem boot")
	h, m := growthVM(t, key)
	v := h.units.vmm(key)
	for _, tc := range []struct {
		version, method string
		room            int64
		want            string
	}{
		{"54.1.0", "VirtioMem", 4224 << 20, "unsupported cloud-hypervisor"},
		{"55.0.0", "Acpi", 4224 << 20, "vm.info"},
		{"55.0.0", "VirtioMem", 4 << 30, "vm.info"},
		{"55.0.0", "VirtioMem", 4224 << 20, errors.ErrUnsupported.Error()},
	} {
		v.mu.Lock()
		m.version, m.method, m.room = tc.version, tc.method, tc.room
		v.mu.Unlock()
		if tc.want == errors.ErrUnsupported.Error() {
			h.guest(key).memory = nil
		}
		check(h, tc.want)
	}
}

func TestGrowthLostReplyRetainsReservationUntilReconciled(t *testing.T) {
	const key = "run-retry"
	for _, lost := range []string{"monitor", "guest"} {
		t.Run(lost, func(t *testing.T) {
			h, m := growthVM(t, key)
			ctx := t.Context()
			if lost == "monitor" {
				v := h.units.vmm(key)
				v.mu.Lock()
				resize := m.resize
				m.resize = func(desired int64) error {
					return errors.Join(resize(desired), errors.New("monitor reply lost"))
				}
				v.mu.Unlock()
			} else {
				g := h.guest(key)
				memory := g.memory
				g.memory = func(ctx context.Context, from, target uint64) (guest.SessionMemory, error) {
					mem, err := memory(ctx, from, target)
					if target != 0 {
						g.memory = memory
						return mem, errors.New("guest reply lost")
					}
					return mem, err
				}
			}
			if keep, err := h.engine.growMemory(ctx, key, growthFrom, growthTarget); !keep || err == nil || !strings.Contains(err.Error(), "reply lost") {
				t.Fatalf("lost reply = %t, %v", keep, err)
			}
			e := h.newEngine(h.engine.cfg.DataDir)
			rec := mustLoad(t, e, key)
			if rec.Growth == nil || rec.MemoryMiB != growthFrom>>20 || unitMemoryMiB(rec) != guestMiB(growthTarget>>20)+unitOverheadMiB {
				t.Fatal("restart lost the pending reservation or confirmed an unverified limit")
			}
			if err := e.save(ctx, key); err == nil || !strings.Contains(err.Error(), "unconfirmed") {
				t.Fatalf("save with a pending increase = %v", err)
			}
			if keep, err := e.growMemory(ctx, key, 12<<30, growthTarget); !keep || err == nil {
				t.Fatalf("retry with a stale starting size = %t, %v", keep, err)
			}
			if keep, err := e.growMemory(ctx, key, growthFrom, 18<<30); !keep || err == nil {
				t.Fatalf("retry with a different target = %t, %v", keep, err)
			}
			if keep, err := e.growMemory(ctx, key, growthFrom, growthTarget); !keep || err != nil {
				t.Fatalf("retry = %t, %v", keep, err)
			}
			if rec = mustLoad(t, e, key); rec.Growth != nil || rec.MemoryMiB != growthTarget>>20 {
				t.Fatal("the retry did not commit the confirmed limit")
			}
			if calls := h.units.vmm(key).called(); strings.Count(strings.Join(calls, " "), "vm.resize") != 1 {
				t.Fatalf("retry resized twice: %v", calls)
			}
		})
	}
}

type unconfirmedMemoryUnit struct{ units }

func (unconfirmedMemoryUnit) SetProperty(context.Context, string, string) error { return nil }

func TestGrowthRequiresUnitMonitorAndGuestReadback(t *testing.T) {
	const key = "run-readback"
	for _, failed := range []string{"unit", "monitor", "online", "limit"} {
		t.Run(failed, func(t *testing.T) {
			h, m := growthVM(t, key)
			ctx, cancel := context.WithCancel(t.Context())
			defer cancel()
			v := h.units.vmm(key)
			switch failed {
			case "unit":
				h.engine.units = unconfirmedMemoryUnit{h.units}
			case "monitor":
				v.mu.Lock()
				m.resize = func(int64) error { return nil }
				v.mu.Unlock()
			}
			g := h.guest(key)
			memory := g.memory
			writes := 0
			g.memory = func(ctx context.Context, from, target uint64) (guest.SessionMemory, error) {
				mem, err := memory(ctx, from, target)
				if failed == "online" && mem.OnlineBytes > growthTarget {
					mem.OnlineBytes = growthTarget
					cancel()
				}
				if target != 0 {
					writes++
					mem.LimitBytes = growthFrom
				}
				return mem, err
			}
			if keep, err := h.engine.growMemory(ctx, key, growthFrom, growthTarget); err == nil || !keep {
				t.Fatalf("unconfirmed %s = %t, %v", failed, keep, err)
			}
			if failed == "unit" && slices.Contains(v.called(), "vm.resize") {
				t.Fatal("monitor resized before the unit limit was confirmed")
			}
			if failed == "limit" && writes != 1 || failed != "limit" && writes != 0 {
				t.Fatalf("unconfirmed %s: guest writes %d", failed, writes)
			}
			if rec := mustLoad(t, h.engine, key); rec.Growth == nil || rec.MemoryMiB != growthFrom>>20 {
				t.Fatal("unconfirmed increase lost the reservation or reported success")
			}
		})
	}
}
