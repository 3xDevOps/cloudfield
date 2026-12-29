package disk

import (
	"fmt"
	"strings"

	"github.com/cloudfield-ai/cloudfield/internal/domain"
)

// UsageBytes partitions a single de-duplicated walk, before the dashboard
// truncates the list. A shared base stays with the server even when a
// session has a hard link to it. A capped tree contributes the bytes
// measured before the cap and makes the reading partial.
func UsageBytes(dataDir string, sessions map[domain.RunID]bool) (controller, sandboxes uint64, partial bool, err error) {
	return usageBytes(components(dataDir), sessions)
}

func usageBytes(u Usage, sessions map[domain.RunID]bool) (controller, sandboxes uint64, partial bool, err error) {
	// A file removed after the directory listing no longer contributes
	// bytes. Keep the original warnings for other inventory consumers.
	if len(u.Warnings) > u.cappedWarnings+u.vanishedWarnings {
		return 0, 0, false, fmt.Errorf("disk: usage: %s", strings.Join(u.Warnings, ", "))
	}
	for _, e := range u.Entries {
		key := domain.RunID(e.Key)
		switch e.Kind {
		case "checkout":
			key, _ = domain.ParentRun(key)
		case "scratch", "vm", "vm-db", "vm-state":
		default:
			key = ""
		}
		if sessions[key] {
			sandboxes += e.Bytes
		} else {
			controller += e.Bytes
		}
	}
	return controller, sandboxes, u.cappedWarnings > 0, nil
}
