// Command spike-fsbench times file operations in a directory, for the
// several-machines spike (B6, speed): run in a VM on its home, served on
// the VM's machine or across the link. It drops the guest's caches before
// each kind of operation, so each reaches the file service. Throwaway.
package main

import (
	"encoding/json"
	"flag"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"time"
)

type dist struct {
	N   int     `json:"n"`
	P50 float64 `json:"p50_ms"`
	P90 float64 `json:"p90_ms"`
	P99 float64 `json:"p99_ms"`
	Max float64 `json:"max_ms"`
}

func summarize(v []float64) dist {
	s := slices.Clone(v)
	slices.Sort(s)
	at := func(p float64) float64 { return s[min(len(s)-1, int(p*float64(len(s))))] }
	return dist{N: len(s), P50: at(0.5), P90: at(0.9), P99: at(0.99), Max: s[len(s)-1]}
}

func ms(d time.Duration) float64 { return float64(d.Microseconds()) / 1000 }

func dropCaches() {
	_ = os.WriteFile("/proc/sys/vm/drop_caches", []byte("3"), 0)
	time.Sleep(1100 * time.Millisecond) // past the home client's 1 s attribute cache
}

func main() {
	dir := flag.String("dir", "", "directory to work in (default a new one under $HOME)")
	n := flag.Int("n", 200, "operations of each kind")
	flag.Parse()
	if *dir == "" {
		*dir = filepath.Join(os.Getenv("HOME"), "fsbench-"+strconv.FormatInt(time.Now().UnixNano(), 36))
	}
	if err := run(*dir, *n); err != nil {
		fmt.Fprintln(os.Stderr, "spike-fsbench:", err)
		os.Exit(1)
	}
}

func run(dir string, n int) error {
	if err := os.MkdirAll(filepath.Join(dir, "many"), 0o755); err != nil {
		return err
	}
	defer func() { _ = os.RemoveAll(dir) }()
	block := make([]byte, 4096)
	name := func(i int) string { return filepath.Join(dir, "f"+strconv.Itoa(i)) }
	setup := time.Now()
	for i := range n {
		if err := os.WriteFile(name(i), block, 0o644); err != nil {
			return err
		}
	}
	for i := range 1000 {
		if err := os.WriteFile(filepath.Join(dir, "many", "e"+strconv.Itoa(i)), nil, 0o644); err != nil {
			return err
		}
	}
	setupMS := ms(time.Since(setup))
	out := map[string]any{"setup_create_ms": setupMS, "setup_files": n + 1000}

	timeEach := func(op func(i int) error) ([]float64, error) {
		dropCaches()
		var t []float64
		for i := range n {
			start := time.Now()
			if err := op(i); err != nil {
				return nil, err
			}
			t = append(t, ms(time.Since(start)))
		}
		return t, nil
	}
	stat, err := timeEach(func(i int) error { _, err := os.Stat(name(i)); return err })
	if err != nil {
		return err
	}
	open, err := timeEach(func(i int) error {
		f, err := os.Open(name(i))
		if err == nil {
			err = f.Close()
		}
		return err
	})
	if err != nil {
		return err
	}
	var read, write, fsync []float64
	dropCaches()
	for i := range n {
		f, err := os.Open(name(i))
		if err != nil {
			return err
		}
		start := time.Now()
		if _, err = f.ReadAt(block, 0); err != nil {
			return err
		}
		read = append(read, ms(time.Since(start)))
		_ = f.Close()
	}
	for i := range n {
		f, err := os.OpenFile(name(i), os.O_WRONLY, 0)
		if err != nil {
			return err
		}
		start := time.Now()
		if _, err = f.WriteAt(block, 4096); err != nil {
			return err
		}
		write = append(write, ms(time.Since(start)))
		start = time.Now()
		if err = f.Sync(); err != nil {
			return err
		}
		fsync = append(fsync, ms(time.Since(start)))
		_ = f.Close()
	}
	var readdir []float64
	for range 20 {
		dropCaches()
		start := time.Now()
		entries, err := os.ReadDir(filepath.Join(dir, "many"))
		if err != nil {
			return err
		}
		if len(entries) != 1000 {
			return fmt.Errorf("readdir: %d entries", len(entries))
		}
		readdir = append(readdir, ms(time.Since(start)))
	}
	out["stat"], out["open_close"], out["read_4k"], out["write_4k"], out["fsync"], out["readdir_1000"] =
		summarize(stat), summarize(open), summarize(read), summarize(write), summarize(fsync), summarize(readdir)
	data, _ := json.MarshalIndent(out, "", "  ")
	fmt.Println(string(data))
	return nil
}
