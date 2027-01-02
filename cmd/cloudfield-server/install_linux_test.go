//go:build linux

package main

import (
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"syscall"
	"testing"
	"time"

	edgeagent "github.com/cloudfield-ai/cloudfield/internal/edge/agent"
	"github.com/cloudfield-ai/cloudfield/internal/serversetup"
	"golang.org/x/sys/unix"
)

// openPTY opens a pseudo-terminal: what is written to slave is read from
// master.
func openPTY(t *testing.T) (master, slave *os.File) {
	t.Helper()
	fd, err := unix.Open("/dev/ptmx", unix.O_RDWR|unix.O_NOCTTY|unix.O_CLOEXEC|unix.O_NONBLOCK, 0)
	if err != nil {
		t.Fatal(err)
	}
	master = os.NewFile(uintptr(fd), "/dev/ptmx")
	t.Cleanup(func() { _ = master.Close() })
	ptn, err := unix.IoctlGetInt(fd, unix.TIOCGPTN)
	if err != nil {
		t.Fatal(err)
	}
	if err = unix.IoctlSetPointerInt(fd, unix.TIOCSPTLCK, 0); err != nil {
		t.Fatal(err)
	}
	slave, err = os.OpenFile(fmt.Sprintf("/dev/pts/%d", ptn), os.O_RDWR|unix.O_NOCTTY, 0)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = slave.Close() })
	return master, slave
}

// readPTY closes slave and returns everything written to it.
func readPTY(t *testing.T, master, slave *os.File) string {
	t.Helper()
	_ = slave.Close()
	if err := master.SetReadDeadline(time.Now().Add(10 * time.Second)); err != nil {
		t.Fatal(err)
	}
	var got strings.Builder
	var buf [512]byte
	for {
		n, err := master.Read(buf[:])
		got.Write(buf[:n])
		if errors.Is(err, syscall.EIO) {
			return got.String()
		}
		if err != nil {
			t.Fatalf("read the terminal: %v; got %q", err, got.String())
		}
	}
}

func TestNextStepsAreBoldOrangeOnATerminal(t *testing.T) {
	const orange = "\x1b[1m\x1b[38;2;245;130;49m"
	for _, tc := range []struct {
		noColor, term string
		want          bool
	}{{"", "xterm-256color", true}, {"1", "xterm-256color", false}, {"", "dumb", false}} {
		noColor, want := tc.noColor, tc.want
		t.Setenv("NO_COLOR", noColor)
		t.Setenv("TERM", tc.term)
		master, slave := openPTY(t)
		if err := printNextSteps(slave, serversetup.DefaultConfigPath, optionsOf(t, map[string]string{"addr": ":2222"}), true, true); err != nil {
			t.Fatal(err)
		}
		got := readPTY(t, master, slave)
		if strings.Contains(got, orange+"cloudfield link --claim <code>\x1b[0m") != want ||
			strings.Contains(got, "\x1b[32mDone:\x1b[0m") != want ||
			strings.Contains(got, "\x1b") != want {
			t.Errorf("NO_COLOR=%q TERM=%q: want bold orange commands and a green Done: %v, got %q", noColor, tc.term, want, got)
		}
	}
}

// The connection row is green while connected and yellow otherwise, and
// starts in the same column as the plain rows.
func TestEdgeStatusColorsTheConnectionOnATerminal(t *testing.T) {
	t.Setenv("NO_COLOR", "")
	t.Setenv("TERM", "xterm-256color")
	now := time.Now()
	since := now.Add(-time.Hour)
	at := since.Local().Format(time.DateTime)
	for _, tt := range []struct {
		status edgeagent.Status
		want   string
		err    error
	}{
		{edgeagent.Status{Connected: true, Since: since, PID: os.Getpid(), Heartbeat: now},
			"\nconnection  \x1b[32mconnected since " + at + "; the edge last answered 0s ago\x1b[0m\r\n", nil},
		{edgeagent.Status{Error: "server stopped", Since: since},
			"\nconnection  \x1b[33mdisconnected since " + at + ": server stopped\x1b[0m\r\n", errNotConnected},
	} {
		dir := t.TempDir()
		if _, err := serverID(dir); err != nil {
			t.Fatal(err)
		}
		data, err := json.Marshal(tt.status)
		if err != nil {
			t.Fatal(err)
		}
		if err := os.MkdirAll(edgeagent.StateDir(dir), 0o700); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(edgeagent.StateDir(dir), "status.json"), data, 0o600); err != nil {
			t.Fatal(err)
		}
		master, slave := openPTY(t)
		if err := edgeStatus(slave, dir, edgeagent.DefaultURL, serversetup.DefaultConfigPath, false, false, now); err != tt.err {
			t.Fatalf("status = %v, want %v", err, tt.err)
		}
		got := readPTY(t, master, slave)
		if !strings.Contains(got, tt.want) || strings.Count(got, "\x1b") != 2 {
			t.Errorf("want only the connection row colored, as %q; got %q", tt.want, got)
		}
	}
}
