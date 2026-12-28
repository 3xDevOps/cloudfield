package helper

import (
	"context"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/cloudfield-ai/cloudfield/internal/acpkeeper"
	"github.com/cloudfield-ai/cloudfield/internal/codexapp"
	"github.com/cloudfield-ai/cloudfield/internal/coordtransport"
	"github.com/cloudfield-ai/cloudfield/internal/devexec"
)

// agentSweep is how long a new command can hold the agent's place.
const agentSweep = 250 * time.Millisecond

// agentOOMScoreAdj ranks the agent behind every process at the default
// score when the kernel picks an out-of-memory victim, unless the agent
// holds half the session's memory and swap more than that process.
const agentOOMScoreAdj = -500

// rankAgent keeps the agent leaf of the session cgroup dir to the agent's
// own processes, at agentOOMScoreAdj, until ctx ends. What the agent starts
// inherits both, and goes to procs at the default score. It calls settled
// after each pass that found the agent alone.
func rankAgent(ctx context.Context, dir string, settled func()) {
	for {
		alone := true
		members, _ := os.ReadFile(filepath.Join(dir, "agent", "cgroup.procs"))
		for _, pid := range strings.Fields(string(members)) {
			// It fails for a process that ended, which needs no rank but
			// may have left a child after the list was read.
			agents, err := rankMember(dir, pid)
			alone = alone && agents && err == nil
		}
		// Without the agent's figures its last protection stays.
		_ = protectAgentMemory(filepath.Join(dir, "agent"))
		if alone {
			settled()
		}
		select {
		case <-ctx.Done():
			return
		case <-time.After(agentSweep):
		}
	}
}

// rankMember reports whether process pid is the agent's.
func rankMember(dir, pid string) (bool, error) {
	agents, err := isAgents("/proc", pid)
	if err != nil {
		return false, err
	}
	file := filepath.Join("/proc", pid, "oom_score_adj")
	if agents {
		return true, os.WriteFile(file, []byte(strconv.Itoa(agentOOMScoreAdj)), 0)
	}
	data, err := os.ReadFile(file)
	if err != nil {
		return false, err
	}
	score, err := strconv.Atoi(strings.TrimSpace(string(data)))
	if err != nil {
		return false, err
	}
	// An agent may raise the score of its commands itself.
	if score < 0 {
		if err = os.WriteFile(file, []byte("0"), 0); err != nil {
			return false, err
		}
	}
	return false, os.WriteFile(filepath.Join(dir, "procs", "cgroup.procs"), []byte(pid), 0)
}

var shells = []string{"sh", "bash", "dash", "zsh", "fish"}

// isAgents reports whether process pid of the agent's cgroup is the agent's
// own, one of the programs that host it included, and not a command it
// started.
func isAgents(proc, pid string) (bool, error) {
	p, err := readAgentProcess(proc, pid)
	if err != nil {
		return false, err
	}
	if p.host() != "" || p.helps() {
		return true, nil
	}
	parent, err := readAgentProcess(proc, p.parent)
	if err != nil {
		return false, err
	}
	if host := parent.host(); host != "" {
		// dev-exec adopts what a command that ended left running.
		return host != devexec.Command, nil
	}
	if filepath.Base(parent.exe) == "node" {
		// A shell replaces itself with the last command it runs, which
		// still leads the session that the shell was started in.
		if p.session == pid || slices.Contains(shells, filepath.Base(p.exe)) {
			return false, nil
		}
	} else if p.exe != parent.exe {
		return false, nil
	}
	return isAgents(proc, p.parent)
}

type agentProcess struct {
	parent, session, exe string
	args                 []string
}

func readAgentProcess(proc, pid string) (agentProcess, error) {
	dir := filepath.Join(proc, pid)
	stat, err := os.ReadFile(filepath.Join(dir, "stat"))
	if err != nil {
		return agentProcess{}, err
	}
	// The command name may itself contain ")", so parse after the last.
	fields := strings.Fields(string(stat[strings.LastIndexByte(string(stat), ')')+1:]))
	exe, err := os.Readlink(filepath.Join(dir, "exe"))
	if err != nil {
		return agentProcess{}, err
	}
	cmdline, err := os.ReadFile(filepath.Join(dir, "cmdline"))
	if err != nil {
		return agentProcess{}, err
	}
	return agentProcess{
		parent: fields[1], session: fields[3],
		// The kernel marks a program that an update replaced.
		exe:  strings.TrimSuffix(exe, " (deleted)"),
		args: strings.Split(string(cmdline), "\x00"),
	}, nil
}

// host names which of Cloudfield's programs that host an agent p is, empty
// for none.
func (p agentProcess) host() string {
	if len(p.args) > 3 && p.args[3] == coordtransport.SupervisorName {
		return p.args[3]
	}
	hosts := []string{devexec.Command, acpkeeper.Command, codexapp.Command}
	if len(p.args) > 1 && slices.Contains(coordtransport.ServerBinaryTargets(false), p.args[0]) && slices.Contains(hosts, p.args[1]) {
		return p.args[1]
	}
	return ""
}

// helps reports whether p is a program of an agent's own that its parent
// does not tell from a command: Codex hands each of its commands to the
// first, and omp's daemon outlives the process that started it.
func (p agentProcess) helps() bool {
	return filepath.Base(p.exe) == "codex-code-mode-host" || len(p.args) > 1 && p.args[1] == "__omp_worker_daemon"
}
