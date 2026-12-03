package spike

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net"
	"os"
)

// ctlMain is `spike-primary ctl [--sock path] <command> [args]`: it sends
// one command to `spike-primary serve` and copies the answer to stdout.
func ctlMain(args []string) error {
	sock := "/var/lib/aether/spike-primary/ctl.sock"
	if len(args) > 1 && args[0] == "--sock" {
		sock, args = args[1], args[2:]
	}
	if len(args) == 0 {
		return fmt.Errorf("usage: spike-primary ctl <command> [args]")
	}
	c, err := net.Dial("unix", sock)
	if err != nil {
		return err
	}
	defer func() { _ = c.Close() }()
	data, _ := json.Marshal(ctlRequest{Args: args})
	if _, err = c.Write(append(data, '\n')); err != nil {
		return err
	}
	_, err = io.Copy(os.Stdout, c)
	return err
}

// command2 holds the commands of the later questions.
func (d *daemon) command2(ctx context.Context, w io.Writer, name string, rest []string, home bool) error {
	switch name {
	case "home-start", "home-stop", "home-drop", "home-bench", "agent-turn", "git-bench":
		return d.homeCommand(ctx, w, name, rest)
	}
	return fmt.Errorf("unknown command %q", name)
}
