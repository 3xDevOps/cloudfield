package spike

import (
	"context"
	"fmt"
	"io"
)

func homeServeMain(args []string) error { return fmt.Errorf("homeserve: not built yet") }

func (d *daemon) homeCommand(ctx context.Context, w io.Writer, name string, rest []string) error {
	return fmt.Errorf("%s: not built yet", name)
}
