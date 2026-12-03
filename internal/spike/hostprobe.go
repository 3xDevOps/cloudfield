package spike

import (
	"context"
	"flag"
	"fmt"
	"path/filepath"
	"time"

	"github.com/3xDevOps/cloudfield/internal/guest"
)

// probeMain is `spike-host probe`: does a VM's helper answer a ping, asked
// on this machine's own vsock socket, within the timeout.
func probeMain(args []string) error {
	fs := flag.NewFlagSet("probe", flag.ExitOnError)
	dir := fs.String("dir", "/var/lib/aether/spike-host", "the agent's data directory")
	vmKey := fs.String("vm", "", "VM")
	timeout := fs.Duration("timeout", 3*time.Second, "how long to wait for the answer")
	_ = fs.Parse(args)
	c, err := guest.Dial(filepath.Join(*dir, "vm", *vmKey, "vsock.sock"))
	if err != nil {
		return err
	}
	defer func() { _ = c.Close() }()
	ctx, cancel := context.WithTimeout(context.Background(), *timeout)
	defer cancel()
	start := time.Now()
	if _, err = c.Ping(ctx); err != nil {
		fmt.Printf("{\"vm\":%q,\"answered\":false,\"waited_ms\":%.0f}\n", *vmKey, ms(time.Since(start)))
		return nil
	}
	fmt.Printf("{\"vm\":%q,\"answered\":true,\"ms\":%.1f}\n", *vmKey, ms(time.Since(start)))
	return nil
}
