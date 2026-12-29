package gitengine

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"math"
	"os/exec"
	"path/filepath"
	"strconv"
	"sync/atomic"

	"github.com/cloudfield-ai/cloudfield/internal/shellquote"
)

// defaultPushBound bounds the pack one member push sends a workspace
// repository. The repository's own boundKey replaces it, and 0 there lifts
// the bound, as it does for git. It is read from the workspace repository
// alone, which no session can write.
const (
	defaultPushBound int64 = 2 << 30
	boundKey               = "receive.maxInputSize"
)

// packTooLargeMarker is how git's index-pack and unpack-objects refuse a pack
// over --max-input-size or receive.maxInputSize.
const packTooLargeMarker = "pack exceeds maximum allowed size"

func describeSize(n int64, whole bool) string {
	if whole {
		return fmt.Sprintf("%d bytes", n)
	}
	return fmt.Sprintf("at least %d bytes", n)
}

// workspaceBound is repo's boundKey, def when the repository sets none.
// A file the repository's config includes counts, as for git.
func (e *Engine) workspaceBound(ctx context.Context, repo string, def int64) (int64, error) {
	out, err := e.git(ctx, repo, "config", "--local", "--includes", "--type=int", "--get", boundKey)
	var exit *exec.ExitError
	if errors.As(err, &exit) && exit.ExitCode() == 1 {
		return def, nil
	}
	if err != nil {
		return 0, fmt.Errorf("gitengine: read %s of %s: %w", boundKey, repo, err)
	}
	n, err := strconv.ParseInt(out, 10, 64)
	if err != nil || n < 0 {
		return 0, fmt.Errorf("gitengine: %s of %s is %q, not a byte count", boundKey, repo, out)
	}
	if n == 0 {
		return math.MaxInt64, nil
	}
	return n, nil
}

func describeBound(n int64) string {
	switch {
	case n%(1<<30) == 0:
		return fmt.Sprintf("%d bytes (%d GiB)", n, n>>30)
	case n%(1<<20) == 0:
		return fmt.Sprintf("%d bytes (%d MiB)", n, n>>20)
	}
	return fmt.Sprintf("%d bytes", n)
}

// raiseBoundCommand is the command that raises repo's bound to a value the
// operator picks.
func raiseBoundCommand(repo string) string {
	return setBoundCommand(repo, "<bytes>")
}

// setBoundCommand sets repo's bound to value, naming repo absolutely, as a
// server started with a relative data directory keeps it relative, and as
// one shell argument.
func setBoundCommand(repo, value string) string {
	if abs, err := filepath.Abs(repo); err == nil {
		repo = abs
	}
	return "sudo git -C " + shellquote.Quote(repo) + " config " + boundKey + " " + value
}

// readableSize is n bytes in MiB, or in KiB under one MiB, to a tenth
// unless whole.
func readableSize(n int64) string {
	unit, name := int64(1<<20), "MiB"
	if n < unit {
		unit, name = 1<<10, "KiB"
	}
	if n%unit == 0 {
		return fmt.Sprintf("%d %s", n/unit, name)
	}
	return fmt.Sprintf("%.1f %s", float64(n)/float64(unit), name)
}

// pushRefusal is what a member whose push of a size-byte pack git refused at
// bound reads after git's own "pack exceeds maximum allowed size".
func pushRefusal(repo string, bound, size int64, whole bool) string {
	return fmt.Sprintf("cloudfield: this push's pack is %s, over %s, the bound on what one push sends to this workspace. To raise it, an operator runs on the server:\n  %s\n",
		describeSize(size, whole), describeBound(bound), raiseBoundCommand(repo))
}

// refusalWatch passes git's output on and records whether git refused a pack
// at the bound. Each stream has its own watch, sharing seen.
type refusalWatch struct {
	w    io.Writer
	tail []byte
	seen *atomic.Bool
}

func (r *refusalWatch) Write(p []byte) (int, error) {
	if !r.seen.Load() {
		joined := append(r.tail, p...)
		if bytes.Contains(joined, []byte(packTooLargeMarker)) {
			r.seen.Store(true)
		}
		r.tail = append([]byte(nil), joined[max(0, len(joined)-len(packTooLargeMarker)+1):]...)
	}
	return r.w.Write(p)
}
