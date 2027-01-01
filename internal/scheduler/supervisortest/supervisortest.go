// Package supervisortest lets a fake runtime read the command a sandbox's
// supervisor runs.
package supervisortest

import (
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"

	"github.com/cloudfield-ai/cloudfield/internal/coordtransport"
	"github.com/cloudfield-ai/cloudfield/internal/runtime"
)

// Inline is command with the supervisor's script and the agent's
// arguments read back, as a shell reads them, from the session directory spec
// mounts.
func Inline(spec runtime.Spec, command []string) ([]string, error) {
	if len(command) != 4 || command[3] != coordtransport.SupervisorName || !strings.HasSuffix(command[2], "\nsupervise") {
		return command, nil
	}
	i := slices.IndexFunc(spec.Mounts, func(m runtime.Mount) bool { return m.ContainerPath == coordtransport.MountDir })
	if i < 0 {
		return nil, errors.New("the supervisor's file is in no mount")
	}
	file, err := os.ReadFile(filepath.Join(spec.Mounts[i].HostPath, coordtransport.SupervisorFileName))
	if err != nil {
		return nil, err
	}
	set, script, _ := strings.Cut(strings.TrimPrefix(string(file), "supervise() {\n"), "\nnext_file=")
	args, err := exec.Command("/bin/sh", "-c", set+"\n"+`[ "$#" = 0 ] || printf '%s\0' "$@"`).Output()
	if err != nil {
		return nil, err
	}
	command = []string{"/bin/sh", "-c", "next_file=" + strings.TrimSuffix(script, "\n}\n"), coordtransport.SupervisorName}
	if len(args) > 0 {
		command = append(command, strings.Split(strings.TrimSuffix(string(args), "\x00"), "\x00")...)
	}
	return command, nil
}
