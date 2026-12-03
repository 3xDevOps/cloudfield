//go:build edgescale

// Command edgescale measures what the Cloudfield edge costs per unit of
// load, on this machine only. It is research code: the build tag keeps it
// out of the repository's build, vet, lint and tests. README.md beside it
// says how to run it.
package main

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"time"
)

var commands = map[string]func(args []string) error{
	"edge":     edgeChild,
	"regional": regionalChild,
	"idle":     cmdIdle,
	"splice":   cmdSplice,
	"cpu":      cmdCPU,
	"setup":    cmdSetup,
	"enroll":   cmdEnroll,
	"storm":    cmdStorm,
	"db":       cmdDB,
	"relay":    cmdRegional,
}

func main() {
	if len(os.Args) < 2 || commands[os.Args[1]] == nil {
		fmt.Fprintln(os.Stderr, "usage: edgescale <edge|regional|idle|splice|cpu|setup|enroll|storm|db|relay> [flags]")
		os.Exit(2)
	}
	if err := commands[os.Args[1]](os.Args[2:]); err != nil {
		fmt.Fprintln(os.Stderr, "edgescale:", err)
		os.Exit(1)
	}
}

// out is one command's raw output: JSON lines in <dir>/<name>.jsonl, each
// also printed.
type out struct {
	f *os.File
}

func newOut(dir, name string) (*out, error) {
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return nil, err
	}
	f, err := os.OpenFile(filepath.Join(dir, name+".jsonl"), os.O_CREATE|os.O_WRONLY|os.O_APPEND, 0o644)
	if err != nil {
		return nil, err
	}
	o := &out{f: f}
	o.rec("env", env())
	return o, nil
}

func (o *out) rec(kind string, v any) {
	// stat is the machine's CPU line: user nice system idle iowait irq softirq
	// steal, in ticks since boot. Two records give the steal between them.
	line, err := json.Marshal(map[string]any{"kind": kind, "at": time.Now().UTC().Format(time.RFC3339), "stat": firstLine("/proc/stat"), "v": v})
	if err != nil {
		panic(err)
	}
	_, _ = o.f.Write(append(line, '\n'))
	fmt.Println(string(line))
}

func env() map[string]any {
	return map[string]any{
		"nproc":      runtime.NumCPU(),
		"go":         runtime.Version(),
		"gomaxprocs": runtime.GOMAXPROCS(0),
		"kernel":     firstLine("/proc/sys/kernel/osrelease"),
		"loadavg":    firstLine("/proc/loadavg"),
		"args":       strings.Join(os.Args[1:], " "),
	}
}

func firstLine(path string) string {
	data, err := os.ReadFile(path)
	if err != nil {
		return err.Error()
	}
	line, _, _ := strings.Cut(string(data), "\n")
	return line
}
