//go:build edgescale

package main

import (
	"os"
	"runtime/pprof"
	"time"
)

// With EDGESCALE_CPUPROFILE=<file> set, a child writes a CPU profile of its
// first EDGESCALE_CPUPROFILE_SECONDS (default 30) to that file.
func init() {
	path := os.Getenv("EDGESCALE_CPUPROFILE")
	if path == "" || len(os.Args) < 2 || (os.Args[1] != "edge" && os.Args[1] != "regional") {
		return
	}
	f, err := os.Create(path)
	if err != nil {
		panic(err)
	}
	if err = pprof.StartCPUProfile(f); err != nil {
		panic(err)
	}
	d, err := time.ParseDuration(os.Getenv("EDGESCALE_CPUPROFILE_SECONDS") + "s")
	if err != nil {
		d = 30 * time.Second
	}
	time.AfterFunc(d, func() {
		pprof.StopCPUProfile()
		_ = f.Close()
	})
}
