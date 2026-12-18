package disk

import (
	"fmt"
	"strings"

	"github.com/3xDevOps/cloudfield/internal/domain"
)

// UsageBytes partitions a single de-duplicated walk, before the dashboard
// truncates the list. A shared base stays with the server even when a
// session has a hard link to it.
func UsageBytes(dataDir string, sessions map[domain.RunID]bool) (controller, sandboxes uint64, err error) {
	u := components(dataDir)
	if len(u.Warnings) > 0 {
		return 0, 0, fmt.Errorf("disk: usage: %s", strings.Join(u.Warnings, ", "))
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
	return controller, sandboxes, nil
}
