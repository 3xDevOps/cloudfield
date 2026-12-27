package hostproto

import (
	"fmt"
	"net"
	"os"
	"regexp"
	"strconv"
)

// dialHost is a host name or an IP address: the join command a person
// copies names it unquoted.
var dialHost = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9.:-]*$`)

// CheckJoinAddress refuses an address a new machine could not dial.
func CheckJoinAddress(address string) error {
	host, port, err := net.SplitHostPort(address)
	n, portErr := strconv.Atoi(port)
	if err != nil || portErr != nil || n < 1 || n > 65535 || !dialHost.MatchString(host) {
		return fmt.Errorf("address %q: want the host:port the new machine dials, such as server.example:2222", address)
	}
	return nil
}

// DefaultJoinAddress is this machine's name with the port of listen, the
// server's SSH listen address.
func DefaultJoinAddress(listen string) (string, error) {
	_, port, err := net.SplitHostPort(listen)
	if err != nil {
		return "", fmt.Errorf("addr %q: %w", listen, err)
	}
	name, err := os.Hostname()
	if err != nil {
		return "", fmt.Errorf("read this machine's name; give the address the new machine dials instead: %w", err)
	}
	return net.JoinHostPort(name, port), nil
}
