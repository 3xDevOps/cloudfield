package server

import (
	"errors"
	"net"
	"net/netip"
	"syscall"
	"testing"
)

// reserveAddr picks a loopback port the server child can bind. The child
// only reports the address it was asked for, so the test has to choose it -
// and it has to be the same one across a restart. The port stays bound until
// the test ends by a socket that sets SO_REUSEADDR and never listens: Linux
// then gives the port to no other socket from its ephemeral range, while the
// child's listener, which sets SO_REUSEADDR as every Go listener does, can
// still bind it.
func reserveAddr(t *testing.T) string {
	t.Helper()
	fd, err := syscall.Socket(syscall.AF_INET, syscall.SOCK_STREAM|syscall.SOCK_CLOEXEC, 0)
	if err != nil {
		t.Fatalf("reserve a port: %v", err)
	}
	t.Cleanup(func() { _ = syscall.Close(fd) })
	if err = syscall.SetsockoptInt(fd, syscall.SOL_SOCKET, syscall.SO_REUSEADDR, 1); err != nil {
		t.Fatalf("reserve a port: %v", err)
	}
	if err = syscall.Bind(fd, &syscall.SockaddrInet4{Addr: [4]byte{127, 0, 0, 1}}); err != nil {
		t.Fatalf("reserve a port: %v", err)
	}
	sa, err := syscall.Getsockname(fd)
	if err != nil {
		t.Fatalf("reserve a port: %v", err)
	}
	return netip.AddrPortFrom(netip.AddrFrom4([4]byte{127, 0, 0, 1}), uint16(sa.(*syscall.SockaddrInet4).Port)).String()
}

func TestReserveAddrHoldsThePortBetweenServerStarts(t *testing.T) {
	t.Parallel()
	addr := reserveAddr(t)
	port := netip.MustParseAddrPort(addr).Port()
	for range 2 {
		ln, err := net.Listen("tcp", addr)
		if err != nil {
			t.Fatalf("the server's listen on the reserved address: %v", err)
		}
		if err = ln.Close(); err != nil {
			t.Fatal(err)
		}
		fd, err := syscall.Socket(syscall.AF_INET, syscall.SOCK_STREAM|syscall.SOCK_CLOEXEC, 0)
		if err != nil {
			t.Fatal(err)
		}
		err = syscall.Bind(fd, &syscall.SockaddrInet4{Port: int(port), Addr: [4]byte{127, 0, 0, 1}})
		_ = syscall.Close(fd)
		if !errors.Is(err, syscall.EADDRINUSE) {
			t.Fatalf("another socket's bind of %s with no server running = %v, want %v", addr, err, syscall.EADDRINUSE)
		}
	}
}
