package main

import (
	"bufio"
	"io"
	"net"
	"os"
	"path/filepath"
	"syscall"
	"testing"
	"time"
)

func TestEgressForwardPipesToTheSocketAndExitsOnTerm(t *testing.T) {
	dir, err := os.MkdirTemp("", "fw")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.RemoveAll(dir) })
	sock := filepath.Join(dir, "egress.sock")
	ln, err := net.Listen("unix", sock)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = ln.Close() }()
	go func() {
		for {
			c, acceptErr := ln.Accept()
			if acceptErr != nil {
				return
			}
			go func() {
				defer func() { _ = c.Close() }()
				line, _ := bufio.NewReader(c).ReadString('\n')
				_, _ = io.WriteString(c, "socket got "+line)
			}()
		}
	}()
	probe, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	addr := probe.Addr().String()
	_ = probe.Close()

	exited := make(chan error, 1)
	go func() { exited <- egressForward([]string{"--listen", addr, "--socket", sock}) }()
	var conn net.Conn
	for deadline := time.Now().Add(5 * time.Second); ; {
		if conn, err = net.Dial("tcp", addr); err == nil {
			break
		}
		if time.Now().After(deadline) {
			t.Fatalf("the forwarder never listened: %v", err)
		}
		time.Sleep(10 * time.Millisecond)
	}
	if _, err = io.WriteString(conn, "CONNECT x\n"); err != nil {
		t.Fatal(err)
	}
	got, err := io.ReadAll(conn)
	if err != nil || string(got) != "socket got CONNECT x\n" {
		t.Fatalf("through the forwarder = %q, %v", got, err)
	}
	_ = conn.Close()

	if err = syscall.Kill(os.Getpid(), syscall.SIGTERM); err != nil {
		t.Fatal(err)
	}
	select {
	case err = <-exited:
		if err != nil {
			t.Fatalf("after SIGTERM the forwarder returned %v, want nil", err)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("the forwarder did not exit on SIGTERM")
	}
}
