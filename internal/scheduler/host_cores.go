package scheduler

import (
	"fmt"
	"io/fs"
	"os"
	goruntime "runtime"
	"strconv"
	"strings"
)

// HostCores is how many physical cores the server may run on, which the
// CPU floor divides: the CPUs its affinity mask allows, two threads of one
// core counted once. Where Linux does not show the cores, it is the
// logical CPUs, and physical is false.
func HostCores() (cores int, physical bool) {
	if n, ok := physicalCores(os.DirFS("/")); ok {
		return n, true
	}
	return goruntime.NumCPU(), false
}

// hostCores is a variable so tests can set the cores the floor divides.
var hostCores = HostCores

// physicalCores counts the cores of the CPUs /proc/self/status allows, by
// each one's set of sibling threads in sysfs. A CPU with no topology there,
// as one that is offline, is not counted.
func physicalCores(root fs.FS) (int, bool) {
	status, err := fs.ReadFile(root, "proc/self/status")
	if err != nil {
		return 0, false
	}
	var allowed []int
	for line := range strings.SplitSeq(string(status), "\n") {
		if list, ok := strings.CutPrefix(line, "Cpus_allowed_list:"); ok {
			allowed = cpuList(strings.TrimSpace(list))
		}
	}
	cores := map[string]struct{}{}
	for _, cpu := range allowed {
		siblings, err := fs.ReadFile(root, fmt.Sprintf("sys/devices/system/cpu/cpu%d/topology/thread_siblings_list", cpu))
		if err != nil {
			continue
		}
		cores[strings.TrimSpace(string(siblings))] = struct{}{}
	}
	return len(cores), len(cores) > 0
}

// cpuList reads a kernel CPU list such as "0-3,8,10-11"; a part it cannot
// read ends the list.
func cpuList(list string) []int {
	var cpus []int
	for part := range strings.SplitSeq(list, ",") {
		first, last, ranged := strings.Cut(part, "-")
		from, err := strconv.Atoi(first)
		to := from
		if ranged && err == nil {
			to, err = strconv.Atoi(last)
		}
		if err != nil || to < from || to-from > 1<<16 {
			return cpus
		}
		for cpu := from; cpu <= to; cpu++ {
			cpus = append(cpus, cpu)
		}
	}
	return cpus
}
