package helper

import (
	"bufio"
	"bytes"
	"context"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"sync/atomic"
	"time"

	"github.com/cloudfield-ai/cloudfield/internal/guest"
	"github.com/cloudfield-ai/cloudfield/internal/guest/guestpb"
	"github.com/cloudfield-ai/cloudfield/internal/sysstats"
)

// sessionCgroup is the cgroup whose pids.max is the session's process
// limit. Processes start in its procs child: cgroup v2 lets only a leaf hold
// processes once dockerd puts its containers beside it.
type sessionCgroup struct {
	dir       string
	procs     *os.File
	limit     atomic.Int64
	memoryMax atomic.Uint64
	growth    *memoryGrowth
	// helpers is set in a guest that runs helpers beside the session, in
	// the helpers child.
	helpers bool
}

// sessionCgroupParent is the cgroup dockerd puts nested containers under.
const sessionCgroupParent = "/session"

// sessionReserve is kept from the session on top of what was in use or held
// free when the helper started: the helper serves the file service, and
// with no memory left the session's page faults through it would thrash
// instead of ending in an OOM kill.
const sessionReserve = 48 << 20

// gitReserve is kept from the session too when the VM has checkouts, for
// the git service's anonymous memory, which its cgroup's cap does not keep
// from the helper's reserve; a VM keeps at most a sixteenth of its memory
// for it.
const gitReserve = 96 << 20

// newSessionCgroup gives the session the memory limit the server sized the
// VM for, but never the helper's reserve, nor with git the git service's,
// beyond what was in use or held free; 0 means all the rest. With helpers
// it makes their cgroup too, so the process limit finds it whenever it is
// set.
func newSessionCgroup(root, meminfoPath string, cfg guest.Config) (*sessionCgroup, error) {
	if err := os.WriteFile(filepath.Join(root, "cgroup.subtree_control"), []byte("+pids +memory"), 0); err != nil {
		return nil, fmt.Errorf("enable the pids and memory controllers: %w", err)
	}
	dir := filepath.Join(root, sessionCgroupParent)
	procs := filepath.Join(dir, "procs")
	if err := os.MkdirAll(procs, 0o755); err != nil {
		return nil, err
	}
	c := &sessionCgroup{dir: dir, helpers: cfg.Helpers}
	if err := c.setBootMemory(meminfoPath, cfg); err != nil {
		return nil, err
	}
	if err := newAgentCgroup(dir); err != nil {
		return nil, fmt.Errorf("create the agent's cgroup: %w", err)
	}
	if cfg.Helpers {
		if err := os.Mkdir(filepath.Join(dir, "helpers"), 0o755); err != nil {
			return nil, fmt.Errorf("create the helpers' cgroup: %w", err)
		}
	}
	var err error
	c.procs, err = os.Open(procs)
	if err != nil {
		return nil, err
	}
	return c, nil
}

func (c *sessionCgroup) setBootMemory(meminfoPath string, cfg guest.Config) error {
	meminfo, err := readCounters(meminfoPath, 1024)
	if err != nil {
		return err
	}
	reserve := uint64(sessionReserve)
	if len(cfg.Checkouts) > 0 {
		reserve += min(gitReserve, meminfo["MemTotal"]/16)
	}
	available := meminfo["MemAvailable"]
	if available <= reserve {
		return fmt.Errorf("cap the session's memory: %d MiB is available and %d MiB stays outside the session", available>>20, reserve>>20)
	}
	memoryMax := available - reserve
	if cfg.MemoryLimit > 0 {
		memoryMax = min(memoryMax, cfg.MemoryLimit)
	}
	c.memoryMax.Store(memoryMax)
	if cfg.MemoryCeiling > 0 {
		if memoryMax != cfg.MemoryLimit || meminfo["MemTotal"] <= memoryMax {
			return fmt.Errorf("memory growth needs the full boot limit of %d bytes, can give %d with %d online", cfg.MemoryLimit, memoryMax, meminfo["MemTotal"])
		}
		c.growth = &memoryGrowth{ceiling: cfg.MemoryCeiling, reserve: meminfo["MemTotal"] - memoryMax, meminfo: meminfoPath}
	}
	if err = os.WriteFile(filepath.Join(c.dir, "memory.max"), []byte(strconv.FormatUint(memoryMax, 10)), 0); err != nil {
		return fmt.Errorf("cap the session's memory: %w", err)
	}
	return nil
}

// agentMemoryMin is the most memory of the agent's cgroup that the session's
// own limit never reclaims: what a long-running Claude Code and its adapter
// hold.
const agentMemoryMin = 512 << 20

// protectAgentMemory keeps what the agent holds from reclaim at the
// session's limit. The file cache of a command stays charged to the cgroup
// it was read in after the command left or ended, and is not protected.
func protectAgentMemory(agent string) error {
	stat, err := readCounters(filepath.Join(agent, "memory.stat"), 1)
	if err != nil {
		return err
	}
	held := stat["anon"] + stat["file_mapped"] + stat["kernel"]
	return os.WriteFile(filepath.Join(agent, "memory.min"), []byte(strconv.FormatUint(min(held, agentMemoryMin), 10)), 0)
}

// agentPids are the processes and threads the agent's cgroup may hold on top
// of the session's process limit. commandPids is more room there, for the
// commands that rankAgent has not moved to procs yet, and is the leaf's own
// limit.
const (
	agentPids   = 256
	commandPids = 1024
)

// newAgentCgroup creates the agent leaf beside procs in the session cgroup
// dir. The session's user puts a Standard agent there itself
// (acpkeeper.EnterAgentCgroup): the kernel asks for write access to
// cgroup.procs of the destination and of the common ancestor.
func newAgentCgroup(dir string) error {
	agent := filepath.Join(dir, "agent")
	if err := os.Mkdir(agent, 0o755); err != nil {
		return err
	}
	if err := os.WriteFile(filepath.Join(dir, "cgroup.subtree_control"), []byte("+pids +memory"), 0); err != nil {
		return err
	}
	if err := os.WriteFile(filepath.Join(agent, "pids.max"), []byte(strconv.Itoa(commandPids)), 0); err != nil {
		return err
	}
	for _, d := range []string{dir, agent} {
		if err := os.Chmod(filepath.Join(d, "cgroup.procs"), 0o666); err != nil {
			return err
		}
	}
	return nil
}

// gitCgroupDir holds the git service and every git it runs: beside the
// session, so the session's memory cap and a pause leave it alone.
const gitCgroupDir = "/git"

const gitMemoryMax = 256 << 20

func newGitCgroup(root string) (*os.File, error) {
	dir := filepath.Join(root, gitCgroupDir)
	if err := os.Mkdir(dir, 0o755); err != nil {
		return nil, err
	}
	if err := os.WriteFile(filepath.Join(dir, "memory.max"), []byte(strconv.Itoa(gitMemoryMax)), 0); err != nil {
		return nil, fmt.Errorf("cap the git service's memory: %w", err)
	}
	return os.Open(dir)
}

// setLimit sets the session's process limit; 0 is unlimited. The limit is
// procs's, and all helpers together get the same again, their agents
// included. The session's is the sum of both, commandPids and agentPids, so
// processes that fill procs and the helpers leave the agent room to start
// one.
func (c *sessionCgroup) setLimit(limit int64) error {
	work, session := "max", "max"
	caps := map[string]string{}
	if limit > 0 {
		work, session = strconv.FormatInt(limit, 10), strconv.FormatInt(c.total(limit), 10)
	}
	caps["pids.max"], caps["procs/pids.max"] = session, work
	if c.helpers {
		caps["helpers/pids.max"] = work
	}
	for name, value := range caps {
		if err := os.WriteFile(filepath.Join(c.dir, name), []byte(value), 0); err != nil {
			return fmt.Errorf("set the process limit: %w", err)
		}
	}
	c.limit.Store(max(limit, 0))
	return nil
}

func (c *sessionCgroup) total(limit int64) int64 {
	if c.helpers {
		limit *= 2
	}
	return limit + commandPids + agentPids
}

// makeAgentRoom raises the session's process limit by what procs holds above
// its own: the kernel lets a process move into a full cgroup, so a command
// that forked without end in the agent's leaf can fill the agent's room from
// procs. With a command still in the leaf it would only feed the command.
func (c *sessionCgroup) makeAgentRoom() error {
	limit := c.limit.Load()
	if limit == 0 {
		return nil
	}
	data, err := os.ReadFile(filepath.Join(c.dir, "procs/pids.current"))
	if err != nil {
		return err
	}
	held, err := strconv.ParseInt(strings.TrimSpace(string(data)), 10, 64)
	if err != nil {
		return err
	}
	return os.WriteFile(filepath.Join(c.dir, "pids.max"), []byte(strconv.FormatInt(c.total(limit)+max(held-limit, 0), 10)), 0)
}

// freeze sets the session's cgroup.freeze and waits until cgroup.events
// reports it: the kernel freezes and thaws processes asynchronously, and a
// task in a killable wait, such as a slow home request, holds a freeze up.
// A freeze that does not complete is thawed back, as runc does, so a failed
// pause leaves the session running.
func (c *sessionCgroup) freeze(ctx context.Context, frozen bool) error {
	return freezeCgroup(ctx, c.dir, frozen)
}

func freezeCgroup(ctx context.Context, dir string, frozen bool) error {
	value := "0"
	if frozen {
		value = "1"
	}
	control := filepath.Join(dir, "cgroup.freeze")
	if err := os.WriteFile(control, []byte(value), 0); err != nil {
		return err
	}
	for {
		events, err := os.ReadFile(filepath.Join(dir, "cgroup.events"))
		if err == nil && slices.Contains(strings.Split(string(events), "\n"), "frozen "+value) {
			return nil
		}
		if err == nil {
			select {
			case <-ctx.Done():
				err = ctx.Err()
			case <-time.After(10 * time.Millisecond):
				continue
			}
		}
		if frozen {
			err = errors.Join(err, os.WriteFile(control, []byte("0"), 0))
		}
		return err
	}
}

// readStats counts CPU for the whole VM, and memory for the session
// cgroup, whose limit the session's OOM kills happen at; without it, for
// the whole VM, as what the kernel could not hand back without reclaim.
func readStats(cgroup *sessionCgroup) (*guestpb.StatsReply, error) {
	meminfo, err := readCounters("/proc/meminfo", 1024)
	if err != nil {
		return nil, err
	}
	vmstat, err := readCounters("/proc/vmstat", 1)
	if err != nil {
		return nil, err
	}
	cpu, err := cpuNanos()
	if err != nil {
		return nil, err
	}
	// The development browser's kills at its own cap are not the session's.
	browser, err := readCounters(browserCgroup+"/memory.events", 1)
	if err != nil && !errors.Is(err, fs.ErrNotExist) {
		return nil, err
	}
	stats := &guestpb.StatsReply{
		CpuUsageNanos:    cpu,
		MemoryLimitBytes: meminfo["MemTotal"],
		MemoryBytes:      meminfo["MemTotal"] - min(meminfo["MemAvailable"], meminfo["MemTotal"]),
	}
	kills := vmstat["oom_kill"]
	if cgroup != nil {
		// The git service's own kills are not the session's.
		events, err := readCounters(filepath.Join(cgroup.dir, "memory.events"), 1)
		if err != nil {
			return nil, err
		}
		kills = events["oom_kill"]
		data, err := os.ReadFile(filepath.Join(cgroup.dir, "pids.current"))
		if err != nil {
			return nil, err
		}
		if stats.Pids, err = strconv.ParseUint(strings.TrimSpace(string(data)), 10, 64); err != nil {
			return nil, fmt.Errorf("pids.current: %w", err)
		}
		if stats.MemoryBytes, err = sysstats.CgroupWorkingSet(cgroup.dir); err != nil {
			return nil, err
		}
		stats.MemoryLimitBytes = cgroup.memoryMax.Load()
		stats.PidsLimit = uint64(cgroup.limit.Load())
	}
	stats.OomKills = kills - min(browser["oom_kill"], kills)
	return stats, nil
}

// readCounters reads "name value [unit]" lines, scaling each value.
func readCounters(name string, scale uint64) (map[string]uint64, error) {
	data, err := os.ReadFile(name)
	if err != nil {
		return nil, err
	}
	counters := map[string]uint64{}
	scanner := bufio.NewScanner(bytes.NewReader(data))
	for scanner.Scan() {
		fields := strings.Fields(scanner.Text())
		if len(fields) < 2 {
			continue
		}
		if v, err := strconv.ParseUint(fields[1], 10, 64); err == nil {
			counters[strings.TrimSuffix(fields[0], ":")] = v * scale
		}
	}
	return counters, scanner.Err()
}

// cpuNanos is the time every CPU spent outside idle and I/O wait. /proc/stat
// counts in USER_HZ, which is 100 on every Linux architecture.
func cpuNanos() (uint64, error) {
	data, err := os.ReadFile("/proc/stat")
	if err != nil {
		return 0, err
	}
	line, _, _ := strings.Cut(string(data), "\n")
	fields := strings.Fields(line)
	if len(fields) < 8 || fields[0] != "cpu" {
		return 0, fmt.Errorf("/proc/stat starts with %q", line)
	}
	var ticks uint64
	// user nice system idle iowait irq softirq: everything but idle and iowait.
	for i, f := range fields[1:8] {
		if i == 3 || i == 4 {
			continue
		}
		v, err := strconv.ParseUint(f, 10, 64)
		if err != nil {
			return 0, fmt.Errorf("/proc/stat: %w", err)
		}
		ticks += v
	}
	return ticks * 1e7, nil
}
