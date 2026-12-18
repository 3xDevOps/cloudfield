package scheduler

import (
	"fmt"
	"testing"
	"testing/fstest"
)

// smtHost is a host of cores cores with two threads each: CPU n and CPU
// n+cores share a core. allowed is the server's affinity list.
func smtHost(cores int, allowed string) fstest.MapFS {
	host := fstest.MapFS{"proc/self/status": {Data: []byte("Name:\tserver\nCpus_allowed:\tffffffff\nCpus_allowed_list:\t" + allowed + "\n")}}
	for cpu := range 2 * cores {
		core := cpu % cores
		host[fmt.Sprintf("sys/devices/system/cpu/cpu%d/topology/thread_siblings_list", cpu)] = &fstest.MapFile{Data: fmt.Appendf(nil, "%d,%d\n", core, core+cores)}
	}
	return host
}

func TestPhysicalCoresCountsTwoThreadsOfACoreOnce(t *testing.T) {
	t.Parallel()
	for _, c := range []struct {
		name    string
		host    fstest.MapFS
		want    int
		counted bool
	}{
		{"16 cores, 32 threads, all allowed", smtHost(16, "0-31"), 16, true},
		{"both threads of 8 cores allowed", smtHost(16, "0-7,16-23"), 8, true},
		{"one thread of each of 8 cores allowed", smtHost(16, "0-7"), 8, true},
		{"a single CPU allowed", smtHost(16, "5"), 1, true},
		{"CPUs past those the host has are not counted", smtHost(2, "0-63"), 2, true},
		{"no topology in sysfs", fstest.MapFS{"proc/self/status": {Data: []byte("Cpus_allowed_list:\t0-3\n")}}, 0, false},
		{"no affinity list", fstest.MapFS{"proc/self/status": {Data: []byte("Name:\tserver\n")}}, 0, false},
		{"no /proc", fstest.MapFS{}, 0, false},
	} {
		if got, counted := physicalCores(c.host); got != c.want || counted != c.counted {
			t.Errorf("%s: physicalCores = %d, %t; want %d, %t", c.name, got, counted, c.want, c.counted)
		}
	}
}
