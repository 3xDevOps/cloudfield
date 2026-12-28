package scheduler

import (
	"path/filepath"
	"sync"

	"github.com/cloudfield-ai/cloudfield/internal/runtime"
)

// claudeSettingsPath is where Claude Code reads managed settings on Linux.
// No user or project settings file overrides them.
const claudeSettingsPath = "/etc/claude-code"

// claudeSettingsFile is the name the server keeps the file of
// runtime.SessionSettingsTarget under.
const claudeSettingsFile = "cloudfield.json"

const claudeCleanupPeriodDays = runtime.ConversationKeepDays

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
	if err := writeAssistantPolicy(dir, map[string][]byte{claudeSettingsFile: runtime.SessionSettings()}); err != nil {
		return runtime.Mount{}, err
	}
	return runtime.Mount{
		HostPath: filepath.Join(dir, claudeSettingsFile), ContainerPath: runtime.SessionSettingsTarget,
		ReadOnly: true, Kind: runtime.MountRootFile,
	}, nil
}
