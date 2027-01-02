package main

import (
	"context"
	"errors"
	"flag"
	"io"
	"maps"
	"net"
	"os"
	"path/filepath"
	"strings"
	"syscall"
	"testing"
	"time"

	"github.com/cloudfield-ai/cloudfield/internal/serversetup"
)

func TestStorageInstallFlagsDoNotReachServe(t *testing.T) {
	fs := flag.NewFlagSet("install", flag.ContinueOnError)
	for _, name := range []string{"data-storage", "data-file-size-gib", "start", "session-runtime"} {
		fs.String(name, "", "")
	}
	if err := fs.Parse([]string{"--data-storage", "file", "--data-file-size-gib", "80", "--start=true", "--session-runtime", "vm"}); err != nil {
		t.Fatal(err)
	}
	if values := installValues(fs); !maps.Equal(values, map[string]string{"session-runtime": "vm"}) {
		t.Fatalf("install would persist %v", values)
	}
}

func TestStorageRefusesInvalidInstallation(t *testing.T) {
	for _, args := range [][]string{
		{"--session-runtime", "docker", "--data-storage", "file"},
		{"--session-runtime", "vm", "--config", "/tmp/other", "--data-storage", "auto"},
		{"--session-runtime", "vm", "--data-storage", "/dev/sdb", "--data-file-size-gib", "64"},
		{"--session-runtime", "vm", "--data-storage", "file", "--data-file-size-gib", "-1"},
		{"--session-runtime", "vm", "--data-storage", "file", "extra"},
	} {
		if err := install(args); err == nil || !strings.Contains(err.Error(), "need") && !strings.Contains(err.Error(), "unexpected argument") {
			t.Errorf("install %q: %v", args, err)
		}
	}
	if err := prepareServerStorage(t.Context(), io.Discard, t.TempDir(), vmInstall{storage: "disk"}); err == nil {
		t.Fatal("accepted ambiguous disk choice")
	}
}

func TestStorageCancelPrompt(t *testing.T) {
	master, slave := openPTY(t)
	tty, err := os.OpenFile(slave.Name(), os.O_RDWR|syscall.O_NONBLOCK|syscall.O_NOCTTY, 0)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = tty.Close() }()
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	done := make(chan error, 1)
	go func() {
		done <- serversetup.ConfirmStorage(ctx, tty, tty, "Install?")
	}()
	if err = master.SetReadDeadline(time.Now().Add(5 * time.Second)); err != nil {
		t.Fatal(err)
	}
	if _, err = io.ReadFull(master, make([]byte, len("Install? [y/N] "))); err != nil {
		t.Fatal(err)
	}
	cancel()
	select {
	case err = <-done:
		if !errors.Is(err, context.Canceled) {
			t.Fatal(err)
		}
	case <-time.After(3 * time.Second):
		t.Fatal("still waiting for input after cancellation")
	}
}

func TestStorageRerunKeepsActiveProcess(t *testing.T) {
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = ln.Close() }()
	dir := t.TempDir()
	stub := `#!/bin/sh
case "$1" in
  show) echo 42 ;;
  is-active) echo active ;;
  daemon-reload|enable) ;;
  *) exit 1 ;;
esac
`
	if err = os.WriteFile(filepath.Join(dir, "systemctl"), []byte(stub), 0700); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PATH", dir)
	var out strings.Builder
	if err = startInstalledVMServer(&out, ln.Addr().String(), dir); err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(out.String(), "already running") || !strings.Contains(out.String(), "sudo systemctl restart cloudfield-server") {
		t.Fatalf("no notice about existing process: %q", out.String())
	}
}

func TestStoragePromptIgnoresEarlyYes(t *testing.T) {
	master, slave := openPTY(t)
	if _, err := master.Write([]byte("yes\n")); err != nil {
		t.Fatal(err)
	}
	if err := master.SetReadDeadline(time.Now().Add(5 * time.Second)); err != nil {
		t.Fatal(err)
	}
	// Wait for the line discipline to echo the pretyped answer.
	echo := make([]byte, len("yes\r\n"))
	if _, err := io.ReadFull(master, echo); err != nil || string(echo) != "yes\r\n" {
		t.Fatalf("early answer: %q, %v", echo, err)
	}
	done := make(chan error, 1)
	go func() {
		done <- serversetup.ConfirmStorage(t.Context(), slave, slave, "Format?")
	}()
	if _, err := io.ReadFull(master, make([]byte, len("Format? [y/N] "))); err != nil {
		t.Fatal(err)
	}
	if _, err := master.Write([]byte("no\n")); err != nil {
		t.Fatal(err)
	}
	select {
	case err := <-done:
		if !errors.Is(err, serversetup.ErrInstallDeclined) {
			t.Fatalf("expected decline after prompt, got %v", err)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("did not read the reply")
	}
}
