package guest

import "google.golang.org/grpc"

// DialConn returns the connection of Dial without its client, for a caller
// with its own messages for the helper's calls.
func DialConn(vsockPath string) (*grpc.ClientConn, error) {
	return dialWith(vsockDialer(vsockPath, APIPort))
}
