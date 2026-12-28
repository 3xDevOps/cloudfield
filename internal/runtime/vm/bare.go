package vm

import (
	"context"
	"errors"
	"fmt"
	"reflect"
	"strings"
	"time"

	"github.com/cloudfield-ai/cloudfield/internal/runtime"
	"github.com/cloudfield-ai/cloudfield/internal/vmkind"
)

// BareSpec is all a bare VM is made from.
type BareSpec struct {
	// Image names its image by digest: name@sha256:<hex>.
	Image       string
	CPUMillis   int64
	MemoryBytes int64
	// EndsAt is the latest the VM ends, whatever else happens.
	EndsAt time.Time
	// Lifetime, when set, ends the VM that long after its first boot if
	// that is before EndsAt.
	Lifetime time.Duration
}

// bareMain keeps a bare VM up for the processes its caller starts: it has
// no work of its own.
var bareMain = []string{"/bin/sh", "-c", "while :; do sleep 3600; done"}

func bareSpec(key string, s BareSpec) runtime.Spec {
	return runtime.Spec{
		Image: s.Image, Command: bareMain, CreationKey: key,
		CPULimit: float64(s.CPUMillis) / 1000, MemoryLimitBytes: s.MemoryBytes,
	}
}

// CreateBare makes a bare VM named key: the image and nothing else, so no
// disk beside it and no swap. Start boots it.
func (h *Host) CreateBare(ctx context.Context, key string, s BareSpec) error {
	if err := h.e.cfg.HostCheck(); err != nil {
		return err
	}
	_, err := h.e.create(ctx, key, bareSpec(key, s), options{Kind: vmkind.Bare, Offline: true, NoSwap: true, EndsAt: s.EndsAt, Lifetime: s.Lifetime})
	return err
}

// checkBare refuses a bare VM that would have anything but its image: a
// spec with any field set beyond the ones bareSpec sets, so a field added
// to runtime.Spec later is refused too, a network, or no end.
func checkBare(key string, spec runtime.Spec, opts options, now time.Time) error {
	want := bareSpec(key, BareSpec{Image: spec.Image, MemoryBytes: spec.MemoryLimitBytes})
	want.CPULimit = spec.CPULimit
	switch {
	case !reflect.DeepEqual(spec, want):
		return errors.New("a bare VM has an image, a CPU limit and a memory limit: no mounts, environment, user, checkout, program, script or socket")
	case !strings.Contains(spec.Image, "@sha256:"):
		return fmt.Errorf("a bare VM names its image by digest, and %q does not", spec.Image)
	case spec.CPULimit <= 0:
		return errors.New("a bare VM has a CPU limit")
	case !reflect.DeepEqual(opts, options{Kind: vmkind.Bare, Offline: true, NoSwap: true, EndsAt: opts.EndsAt, Lifetime: opts.Lifetime}):
		return errors.New("a bare VM has no network, swap, browser, served socket or directory made for it")
	case !opts.EndsAt.After(now):
		return errors.New("a bare VM has an end, after now")
	}
	return nil
}

// lifetimeLeft is how long systemd lets rec's VM run from now: its fixed
// lifetime, or what is left until its end, in whole milliseconds. A VM
// whose end has passed does not start.
func lifetimeLeft(rec *record, now time.Time) (time.Duration, error) {
	if rec.EndsAt.IsZero() {
		return rec.Lifetime, nil
	}
	left := rec.EndsAt.Sub(now).Truncate(time.Millisecond)
	if left <= 0 {
		return 0, fmt.Errorf("vm runtime: VM %s ended at %s", rec.Key, rec.EndsAt.UTC().Format(time.RFC3339))
	}
	return left, nil
}
