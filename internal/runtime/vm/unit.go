package vm

import (
	"bytes"
	"cmp"
	"context"
	"errors"
	"fmt"
	"os/exec"
	"slices"
	"strconv"
	"strings"

	"github.com/cloudfield-ai/cloudfield/internal/runtime"
)

type unitState struct {
	Active  bool
	MainPID int
}

// units runs each VM's monitor in its own transient systemd unit, outside
// the server's process tree, so a VM outlives a server restart or update.
type units interface {
	Start(ctx context.Context, name string, argv, properties []string) error
	Stop(ctx context.Context, name string) error
	State(ctx context.Context, name string) (unitState, error)
	SetProperty(ctx context.Context, name, property string) error
	Property(ctx context.Context, name, property string) (string, error)
	ManagerVersion(ctx context.Context) (int, error)
}

func unitName(key string) string { return "cloudfield-vm-" + key + ".service" }

// SystemdUnits starts transient units in the sessions' slice with
// systemd-run; the omp auth broker runs in them too.
type SystemdUnits struct{}

// Start uses --collect so a unit that failed does not keep its name from
// the next Start. A unit whose properties name no slice runs in the
// sessions' slice.
func (SystemdUnits) Start(ctx context.Context, name string, argv, properties []string) error {
	return systemctl(ctx, "systemd-run", runArgs(name, argv, properties)...)
}

func runArgs(name string, argv, properties []string) []string {
	args := []string{"--unit=" + name, "--collect", "--quiet"}
	if !slices.ContainsFunc(properties, func(p string) bool { return strings.HasPrefix(p, "Slice=") }) {
		args = append(args, "--slice="+runtime.SessionSlice)
	}
	for _, p := range properties {
		args = append(args, "--property="+p)
	}
	return append(append(args, "--"), argv...)
}

// Stop treats a unit systemd no longer knows as stopped.
func (SystemdUnits) Stop(ctx context.Context, name string) error {
	err := systemctl(ctx, "systemctl", "stop", name)
	var exit *exec.ExitError
	if errors.As(err, &exit) && exit.ExitCode() == 5 {
		return nil
	}
	return err
}

// State counts a unit as active while it starts, runs or reloads, so a VM
// whose monitor is still composing its share is not mistaken for gone.
func (SystemdUnits) State(ctx context.Context, name string) (unitState, error) {
	out, err := exec.CommandContext(ctx, "systemctl", "show", "--property=ActiveState,MainPID", name).Output()
	if err != nil {
		// A command killed for its context reports the signal, not the
		// context.
		return unitState{}, fmt.Errorf("vm runtime: systemctl show %s: %w", name, cmp.Or(ctx.Err(), err))
	}
	var st unitState
	for line := range strings.SplitSeq(string(out), "\n") {
		key, value, _ := strings.Cut(line, "=")
		switch key {
		case "ActiveState":
			st.Active = value == "active" || value == "activating" || value == "reloading"
		case "MainPID":
			st.MainPID, _ = strconv.Atoi(value)
		}
	}
	return st, nil
}

// SetProperty changes a setting of a running unit for as long as that unit
// lasts. systemd holds the value itself, so when it applies the unit's
// settings again it writes this one, not the one the unit started with.
func (SystemdUnits) SetProperty(ctx context.Context, name, property string) error {
	return systemctl(ctx, "systemctl", "set-property", "--runtime", name, property)
}

// Property is the value systemd holds for one setting of a unit.
func (SystemdUnits) Property(ctx context.Context, name, property string) (string, error) {
	out, err := exec.CommandContext(ctx, "systemctl", "show", "--property="+property, "--value", name).Output()
	if err != nil {
		return "", fmt.Errorf("vm runtime: systemctl show --property=%s %s: %w", property, name, cmp.Or(ctx.Err(), err))
	}
	return strings.TrimSpace(string(out)), nil
}

// ManagerVersion is the release of the running systemd, which may lag the
// installed systemctl until the manager re-executes.
func (SystemdUnits) ManagerVersion(ctx context.Context) (int, error) {
	var stderr bytes.Buffer
	cmd := exec.CommandContext(ctx, "systemctl", "show", "--property=Version", "--value")
	cmd.Stderr = &stderr
	out, err := cmd.Output()
	if err != nil {
		return 0, fmt.Errorf("vm runtime: systemctl show --property=Version --value: %w: %s", cmp.Or(ctx.Err(), err), strings.TrimSpace(stderr.String()))
	}
	return managerVersion(string(out))
}

func systemctl(ctx context.Context, name string, args ...string) error {
	var stderr bytes.Buffer
	cmd := exec.CommandContext(ctx, name, args...)
	cmd.Stderr = &stderr
	if err := cmd.Run(); err != nil {
		return fmt.Errorf("vm runtime: %s %s: %w: %s", name, strings.Join(args, " "), err, strings.TrimSpace(stderr.String()))
	}
	return nil
}
