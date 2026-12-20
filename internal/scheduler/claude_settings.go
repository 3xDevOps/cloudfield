package scheduler

import (
	"fmt"
	"path"
	"path/filepath"
	"sync"

	"github.com/3xDevOps/cloudfield/internal/runtime"
)

// claudeSettingsPath is where Claude Code reads managed settings on Linux.
// No user or project settings file overrides them.
const claudeSettingsPath = "/etc/claude-code"

// claudeSettingsFile is the server's file in the directory beside
// managed-settings.json whose files Claude Code merges over it, in
// alphabetical order. A mount of the one file leaves an image's own managed
// settings in place.
const claudeSettingsFile = "cloudfield.json"

// claudeCleanupPeriodDays keeps Claude Code's own cleanup from deleting a
// conversation a session may still resume. Claude Code has no maximum and
// refuses 0; this is the long retention its documentation suggests.
const claudeCleanupPeriodDays = 3650

var claudeSessionSettings = fmt.Appendf(nil, `{"cleanupPeriodDays":%d}`, claudeCleanupPeriodDays)

// claudeSettingsMu serializes writes: plans are built in parallel, and
// writeAssistantPolicy replaces a file through one temporary name.
var claudeSettingsMu sync.Mutex

func (s *Scheduler) claudeSettingsRoot() string {
	return filepath.Join(s.cfg.StateDir, "claude-code")
}

// claudeSettingsMount writes the managed settings file and returns its
// mount for a container that mounts a member's home.
func (s *Scheduler) claudeSettingsMount() (runtime.Mount, error) {
	dir := s.claudeSettingsRoot()
	claudeSettingsMu.Lock()
	defer claudeSettingsMu.Unlock()
	if err := writeAssistantPolicy(dir, map[string][]byte{claudeSettingsFile: claudeSessionSettings}); err != nil {
		return runtime.Mount{}, err
	}
	return runtime.Mount{
		HostPath: filepath.Join(dir, claudeSettingsFile), ContainerPath: path.Join(claudeSettingsPath, "managed-settings.d", claudeSettingsFile),
		ReadOnly: true, Kind: runtime.MountRootFile,
	}, nil
}
