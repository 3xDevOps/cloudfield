package server

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"os"
	"path/filepath"
	"time"

	"github.com/cloudfield-ai/cloudfield/internal/disk"
	"github.com/cloudfield-ai/cloudfield/internal/domain"
	"github.com/cloudfield-ai/cloudfield/internal/guest"
	"github.com/cloudfield-ai/cloudfield/internal/memberhome"
	"github.com/cloudfield-ai/cloudfield/internal/runtime"
	"github.com/cloudfield-ai/cloudfield/internal/runtime/vm"
	"github.com/cloudfield-ai/cloudfield/internal/scheduler"
	"github.com/cloudfield-ai/cloudfield/internal/serversetup"
	"github.com/cloudfield-ai/cloudfield/internal/vmimage"
)

// gitCheckouts is the git engine of s, which s makes after its VM runtime.
type gitCheckouts struct{ s *Server }

func (c gitCheckouts) VMCheckoutDisk(ctx context.Context, path, target string, uid, gid int) (string, guest.Checkout, bool, error) {
	return c.s.git.VMCheckoutDisk(ctx, path, target, uid, gid)
}

func (c gitCheckouts) VMCheckout(key domain.RunID, uid, gid int) (guest.Checkout, bool, error) {
	return c.s.git.VMCheckout(key, uid, gid)
}

func (c gitCheckouts) InstallVMCheckoutHead(ctx context.Context, key domain.RunID, g *guest.Git) error {
	return c.s.git.InstallVMCheckoutHead(ctx, key, g)
}

func (c gitCheckouts) CheckoutReset(key domain.RunID, reset guest.Reset) error {
	return c.s.git.CheckoutReset(key, reset)
}

func (c gitCheckouts) RestoreVMCheckoutCarry(ctx context.Context, key domain.RunID, g *guest.Git) error {
	return c.s.git.RestoreVMCheckoutCarry(ctx, key, g)
}

// DefaultVMKernel is where the guest kernel a release ships is installed.
const DefaultVMKernel = "/usr/local/lib/cloudfield/vmlinux"

// newVMRuntime runs sessions in VMs whose monitor is this binary's
// vm-monitor subcommand and whose in-VM helper is this binary too. Their
// checkouts live on disks of their own, which checkouts makes. members are
// this server's: their containers left in Docker are retired. ledger is the
// data filesystem's, in which the image store books what it writes. hosts,
// when set, is the machines that run the VMs of the sessions it names.
func newVMRuntime(ctx context.Context, dataDir, serverBinary, kernel, browserImage string, minFreeDisk int64, ledger *disk.Ledger, members []string, docker *runtime.Docker, checkouts vm.CheckoutDisks, helpers bool, hosts vm.Hosts) (*vm.Runtime, *vmimage.Store, error) {
	if os.Geteuid() != 0 {
		return nil, nil, errors.New("server: session-runtime vm needs the server to run as root: it starts each VM in a systemd unit and sets up its network")
	}
	exe := serverBinary
	if exe == "" {
		var err error
		if exe, err = os.Executable(); err != nil {
			return nil, nil, fmt.Errorf("server: find the server binary for session VMs: %w", err)
		}
	}
	images, err := vmimage.Open(filepath.Join(dataDir, "vm", "images"), kernel, docker, ledger)
	if err != nil {
		return nil, nil, fmt.Errorf("server: open the VM image store: %w", err)
	}
	changed, err := vm.AllowGuestHugePages(vm.HugePagesDir)
	for _, c := range changed {
		slog.Info("session VMs: changed a huge page setting of the host", "setting", c)
	}
	if err != nil {
		slog.Warn("session VMs: guest memory may stay on 4 KiB pages, which makes a VM slower to boot", "error", err)
	}
	rt, err := vm.New(vm.Config{
		Docker: docker, DataDir: dataDir, Images: images,
		Monitor: []string{exe, vm.MonitorCommand}, Helper: exe, CheckoutDisks: checkouts, BrowserImage: browserImage,
		ProgramUnit: memberhome.ProgramUnit, MinFreeDisk: minFreeDisk,
		HostCheck:   func() error { return serversetup.CheckReflink(dataDir) },
		PinnedLogin: scheduler.PinnedLogin(filepath.Join(dataDir, "homes"), filepath.Join(dataDir, "logins")),
		Helpers:     helpers,
		Hosts:       hosts,
	})
	if err != nil {
		return nil, nil, err
	}
	ctx, cancel := context.WithTimeout(ctx, dockerCleanupTimeout)
	defer cancel()
	rt.RetireDockerContainers(ctx, members)
	return rt, images, nil
}

// dockerCleanupTimeout bounds retiring the Docker containers VMs replace.
const dockerCleanupTimeout = 2 * time.Minute
