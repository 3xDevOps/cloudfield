package main

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"io"
	"net"
	"os"
	"os/signal"
	"syscall"
)

// egressForward is the Assistant sandbox's main process: it listens on
// loopback and pipes each connection to the server's proxy socket, the
// sandbox's only way out. It exits on SIGTERM.
func egressForward(args []string) error {
	ctx, stop := signal.NotifyContext(context.Background(), syscall.SIGTERM, os.Interrupt)
	defer stop()
	fs := flag.NewFlagSet("egress-forward", flag.ContinueOnError)
	listen := fs.String("listen", "", "loopback address to listen on")
	socket := fs.String("socket", "", "the proxy's unix socket")
	if err := fs.Parse(args); err != nil {
		return err
	}
	if *listen == "" || *socket == "" {
		return errors.New("usage: cloudfield-server egress-forward --listen <addr> --socket <path>")
	}
	ln, err := net.Listen("tcp", *listen)
	if err != nil {
		return fmt.Errorf("egress-forward: %w", err)
	}
	go func() {
		<-ctx.Done()
		_ = ln.Close()
	}()
	for {
		conn, err := ln.Accept()
		if err != nil {
			if ctx.Err() != nil {
				return nil
			}
			return fmt.Errorf("egress-forward: %w", err)
		}
		go forwardConn(conn, *socket)
	}
}

func forwardConn(conn net.Conn, socket string) {
	defer func() { _ = conn.Close() }()
	upstream, err := net.Dial("unix", socket)
	if err != nil {
		_, _ = fmt.Fprintf(os.Stderr, "egress-forward: %v\n", err)
		return
	}
	defer func() { _ = upstream.Close() }()
	go func() {
		_, _ = io.Copy(upstream, conn)
		_ = upstream.(*net.UnixConn).CloseWrite()
	}()
	_, _ = io.Copy(conn, upstream)
}
