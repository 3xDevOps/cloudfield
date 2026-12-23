//go:build linux

package acpkeeper

import (
	"os"
	"strconv"
)

// EnterAgentCgroup moves the processes pids to the cgroup a session VM's
// helper keeps for the agent, beside that of every other session process.
// The helper ranks what is there behind the agent's commands and moves those
// out.
func EnterAgentCgroup(pids ...int) error {
	for _, pid := range pids {
		if err := os.WriteFile("/sys/fs/cgroup/session/agent/cgroup.procs", []byte(strconv.Itoa(pid)), 0); err != nil {
			return err
		}
	}
	return nil
}
