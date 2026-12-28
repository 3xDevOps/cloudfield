package gitengine

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"time"
)

// A launch can wait 24 hours before admission. Keep the whole UTC day
// of captures and two full days after it, allowing another day for the
// request and provisioning. Once provisioned, the session's backup holds
// the commit. Ref names, unlike loose ref mtimes, survive git pack-refs.
const (
	sourcePinRoot   = "refs/cloudfield/launch/"
	sourcePinMarker = "cloudfield-launch-pins"
	sourcePinDays   = 3 * 24 * time.Hour
)

// The marker lets the hourly retention pass skip Git entirely until the
// oldest batch expires. Never truncate it on a subsequent fetch.
func markSourcePins(repo string) error {
	f, err := os.OpenFile(filepath.Join(repo, sourcePinMarker), os.O_CREATE|os.O_WRONLY, 0o600)
	if err != nil {
		return err
	}
	return f.Close()
}

func sourcePinsDue(repo string, now time.Time) (bool, error) {
	info, err := os.Stat(filepath.Join(repo, sourcePinMarker))
	if errors.Is(err, os.ErrNotExist) {
		return false, nil
	}
	if err != nil {
		return false, err
	}
	return !now.Before(info.ModTime().UTC().Truncate(24 * time.Hour).Add(sourcePinDays)), nil
}

// expireSourcePins runs under the workspace prune lock, excluding fetches.
func (e *Engine) expireSourcePins(ctx context.Context, repo string, now time.Time) error {
	if due, err := sourcePinsDue(repo, now); err != nil || !due {
		return err
	}
	refs, err := e.git(ctx, repo, "for-each-ref", "--format=%(refname)", sourcePinRoot)
	if err != nil {
		return err
	}
	cutoff := now.UTC().Add(-sourcePinDays).Format(time.DateOnly)
	var expired []string
	var next time.Time
	for line := range strings.Lines(refs) {
		ref := strings.TrimSuffix(line, "\n")
		day, _, _ := strings.Cut(strings.TrimPrefix(ref, sourcePinRoot), "/")
		if day > cutoff {
			// for-each-ref orders the batches by date.
			next, err = time.Parse(time.DateOnly, day)
			if err != nil {
				return err
			}
			break
		}
		expired = append(expired, ref)
	}
	if len(expired) != 0 {
		// Leave a retry pending if the subsequent gc fails.
		if err = os.WriteFile(filepath.Join(repo, evidencePrunePending), nil, 0o600); err != nil {
			return err
		}
		if err = e.deleteMirrorRefs(ctx, repo, expired...); err != nil {
			return err
		}
	}
	marker := filepath.Join(repo, sourcePinMarker)
	if next.IsZero() {
		return os.Remove(marker)
	}
	return os.Chtimes(marker, next, next)
}
