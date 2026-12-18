package sharedhost

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"sync"

	"github.com/3xDevOps/cloudfield/internal/selfupdate"
	"github.com/3xDevOps/cloudfield/internal/teamkey"
)

// HoldTable is a table of its own, so replacing it touches no other
// rule. It drops every packet to or from the tap of a held VM.
const HoldTable = "aether_vm_hold"

// VMRef names one VM by its team and session.
type VMRef struct {
	Team    teamkey.Key `json:"team"`
	Session string      `json:"session"`
}

var tapName = regexp.MustCompile(`^[a-zA-Z0-9]{1,15}$`)

// NetHolds cuts single VMs off the network and keeps the list of them in
// <data-dir>/host/net-holds.json, so a restart of the agent holds the
// same VMs. A hold names a VM, never a tap: the tap is looked up each
// time the rules are written, so a tap that passes to another VM does not
// carry a hold with it.
type NetHolds struct {
	path string
	// tap is the machine's own record of which tap a VM has now.
	tap func(VMRef) (string, bool)
	// command runs nft; tests replace it.
	command func(ctx context.Context, stdin, name string, args ...string) error

	mu   sync.Mutex
	held []VMRef
}

// NewNetHolds reads the holds kept under dataDir. It writes no rule:
// the caller runs Apply once the machine's VMs are known.
func NewNetHolds(dataDir string, tap func(VMRef) (string, bool)) (*NetHolds, error) {
	h := &NetHolds{path: filepath.Join(dataDir, "host", "net-holds.json"), tap: tap, command: runCommand}
	b, err := os.ReadFile(h.path)
	if errors.Is(err, fs.ErrNotExist) {
		return h, nil
	}
	if err != nil {
		return nil, fmt.Errorf("shared host: %w", err)
	}
	if err := json.Unmarshal(b, &h.held); err != nil {
		return nil, fmt.Errorf("shared host: read %s: %w", h.path, err)
	}
	for _, vm := range h.held {
		if !vm.Team.Valid() {
			return nil, fmt.Errorf("shared host: %s holds a VM of team %q, which is no team key", h.path, vm.Team)
		}
	}
	return h, nil
}

// Hold cuts vm off the network until Release. The hold is written down
// before the rules change: when the rules cannot be written the error
// says so, the hold stays, and the next Apply tries again.
func (h *NetHolds) Hold(ctx context.Context, vm VMRef) error {
	if !vm.Team.Valid() || vm.Session == "" {
		return fmt.Errorf("shared host: hold: %+v names no VM", vm)
	}
	h.mu.Lock()
	defer h.mu.Unlock()
	if !slices.Contains(h.held, vm) {
		if err := h.save(append(slices.Clone(h.held), vm)); err != nil {
			return err
		}
	}
	return h.apply(ctx)
}

// Release lifts the hold on vm, and is no error when there is none.
func (h *NetHolds) Release(ctx context.Context, vm VMRef) error {
	h.mu.Lock()
	defer h.mu.Unlock()
	if i := slices.Index(h.held, vm); i >= 0 {
		if err := h.save(slices.Delete(slices.Clone(h.held), i, i+1)); err != nil {
			return err
		}
	}
	return h.apply(ctx)
}

// Apply writes the rules for the VMs held now. The caller runs it when
// the agent starts and whenever a VM gets or loses its tap.
func (h *NetHolds) Apply(ctx context.Context) error {
	h.mu.Lock()
	defer h.mu.Unlock()
	return h.apply(ctx)
}

// Held lists the VMs held.
func (h *NetHolds) Held() []VMRef {
	h.mu.Lock()
	defer h.mu.Unlock()
	return slices.Clone(h.held)
}

func (h *NetHolds) save(held []VMRef) error {
	b, err := json.Marshal(held)
	if err != nil {
		return err
	}
	if err := os.MkdirAll(filepath.Dir(h.path), 0o700); err != nil {
		return fmt.Errorf("shared host: %w", err)
	}
	if err := selfupdate.WriteFileAtomic(h.path, append(b, '\n')); err != nil {
		return fmt.Errorf("shared host: %w", err)
	}
	h.held = held
	return nil
}

// apply replaces the table in one transaction. The caller holds mu.
func (h *NetHolds) apply(ctx context.Context) error {
	var taps []string
	for _, vm := range h.held {
		tap, ok := h.tap(vm)
		if !ok {
			continue
		}
		if !tapName.MatchString(tap) {
			return fmt.Errorf("shared host: hold: %q is no tap name", tap)
		}
		taps = append(taps, `"`+tap+`"`)
	}
	rules := "table inet " + HoldTable + "\ndelete table inet " + HoldTable + "\n"
	if len(taps) > 0 {
		set := "{ " + strings.Join(taps, ", ") + " }"
		rules += fmt.Sprintf(`table inet %[1]s {
	chain prerouting { type filter hook prerouting priority -400; iifname %[2]s drop; }
	chain forward { type filter hook forward priority -400; iifname %[2]s drop; oifname %[2]s drop; }
	chain output { type filter hook output priority -400; oifname %[2]s drop; }
}
`, HoldTable, set)
	}
	if err := h.command(ctx, rules, "nft", "-f", "-"); err != nil {
		return fmt.Errorf("shared host: hold: %w", err)
	}
	return nil
}

func runCommand(ctx context.Context, stdin, name string, args ...string) error {
	var stderr bytes.Buffer
	cmd := exec.CommandContext(ctx, name, args...)
	cmd.Stdin = strings.NewReader(stdin)
	cmd.Stderr = &stderr
	if err := cmd.Run(); err != nil {
		return fmt.Errorf("%s %s: %w: %s", name, strings.Join(args, " "), err, strings.TrimSpace(stderr.String()))
	}
	return nil
}
