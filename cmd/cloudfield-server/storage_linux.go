package main

import (
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"syscall"

	"github.com/cloudfield-ai/cloudfield/internal/selfupdate"
	"github.com/cloudfield-ai/cloudfield/internal/server"
	"github.com/cloudfield-ai/cloudfield/internal/serversetup"
	"golang.org/x/term"
)

func prepareServerStorage(ctx context.Context, w io.Writer, dataDir string, opts vmInstall) error {
	switch opts.storage {
	case "", "auto", "existing", "file":
	default:
		if !strings.HasPrefix(opts.storage, "/dev/") {
			return errors.New("--data-storage needs auto, existing, file or /dev/DISK")
		}
	}
	storage := serversetup.DataOptions{Mode: opts.storage, SizeGiB: opts.sizeGiB}
	// Redirected stdin must not turn a terminal install into unattended formatting.
	tty, err := os.OpenFile("/dev/tty", os.O_RDWR|syscall.O_NONBLOCK, 0)
	if err == nil {
		defer func() { _ = tty.Close() }()
		storage.Input = tty
		w = tty
	} else if !errors.Is(err, syscall.ENXIO) && !errors.Is(err, os.ErrNotExist) {
		return err
	} else if term.IsTerminal(int(os.Stdin.Fd())) {
		return errors.New("cannot open the terminal to confirm storage")
	}
	return storage.Prepare(ctx, w, dataDir, runSystemctl, func() error {
		if !opts.start {
			return nil
		}
		if err := ensureServerPackages(ctx, w, storage.Input); err != nil {
			return err
		}
		self, err := os.Executable()
		if err != nil {
			return err
		}
		const dst = "/usr/local/bin/cloudfield-server"
		if strings.HasPrefix(self, "/usr/local/bin/.cloudfield-server.install.") {
			if err := os.Rename(self, dst); err != nil {
				return err
			}
			return selfupdate.Link(filepath.Dir(dst))
		}
		return nil
	})
}

func ensureServerPackages(ctx context.Context, w io.Writer, input io.Reader) error {
	var missing []string
	for _, tool := range []serversetup.VMTool{
		{Program: "git", Package: "git"},
		{Program: "ssh-keygen", Package: "openssh-client"},
		{Program: "dockerd", Package: "docker.io"},
	} {
		if _, err := exec.LookPath(tool.Program); err != nil {
			missing = append(missing, tool.Package)
		}
	}
	for _, tool := range serversetup.MissingVMTools() {
		missing = append(missing, tool.Package)
	}
	if len(missing) > 0 {
		_, _ = fmt.Fprintf(w, "Cloudfield needs %s.\n", strings.Join(missing, ", "))
		if input != nil {
			if err := serversetup.ConfirmStorage(ctx, w, input, "Install the missing packages and start Docker for Cloudfield?"); err != nil {
				return err
			}
		}
		if err := serversetup.InstallPackages(ctx, missing); err != nil {
			return err
		}
	}
	if _, err := runSystemctl(ctx, "start", "docker.service"); err != nil {
		return err
	}
	if !checkDocker(w) {
		return errors.New("start Docker before installing the VM server")
	}
	return nil
}

func startInstalledVMServer(w io.Writer, addr, dataDir string) error {
	dial, err := serverDialAddress(addr)
	if err != nil {
		return err
	}
	ctx := context.Background()
	if _, err = runSystemctl(ctx, "daemon-reload"); err != nil {
		return err
	}
	previous := unitPID()
	if _, err = runSystemctl(ctx, "enable", "--now", serversetup.ServiceName); err != nil {
		return err
	}
	if err = waitForServer(dial, server.StorePath(dataDir), "", "install"); err != nil {
		return err
	}
	if previous != "" && previous != "0" && unitPID() == previous {
		_, _ = fmt.Fprintln(w, "The server was already running, so use sudo systemctl restart cloudfield-server when you are ready to load the installed binary.")
	}
	_, err = fmt.Fprintln(w, "Done: the server is running.")
	return err
}

func removeDataMount(args []string) error {
	if len(args) != 0 {
		return errors.New(named("usage: cloudfield-server remove-data-mount"))
	}
	if err := requireRoot(); err != nil {
		return err
	}
	return serversetup.RemoveDataMount(context.Background(), runSystemctl, func() error {
		if !term.IsTerminal(int(os.Stdin.Fd())) || !term.IsTerminal(int(os.Stdout.Fd())) {
			return errors.New("deleting the data file requires a terminal")
		}
		err := serversetup.ConfirmStorage(context.Background(), os.Stdout, os.Stdin, "Delete /var/lib/cloudfield.xfs and all server data inside it?")
		if errors.Is(err, serversetup.ErrInstallDeclined) {
			return errors.New("kept the data file and mount")
		}
		return err
	})
}
