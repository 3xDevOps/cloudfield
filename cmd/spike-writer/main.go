// Command spike-writer stands in for an agent refreshing its login, for the
// several-machines spike (B6, Refresh): it increments a counter in a JSON
// file the way one agent writes its login, as track A's A3 traced it:
//
//	claude    mkdir a lock directory beside the file; temp file O_EXCL,
//	          write, fsync, rename; rmdir the lock
//	codex     flock(LOCK_EX) on a lock file beside it; temp file O_EXCL,
//	          write, fsync, rename
//	opencode  no lock; open without O_TRUNC, write, ftruncate
//
// With -read it instead reads the file every 2 ms and counts reads that are
// not valid JSON. Throwaway.
package main

import (
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"syscall"
	"time"
)

type login struct {
	N    int    `json:"n"`
	By   string `json:"by"`
	Note string `json:"note"`
}

type result struct {
	Mode         string   `json:"mode"`
	ID           string   `json:"id"`
	Done         int      `json:"done"`
	Seconds      float64  `json:"seconds"`
	Errors       int      `json:"errors"`
	FirstErrors  []string `json:"first_errors,omitempty"`
	InvalidReads int      `json:"invalid_reads"`
	ReadErrors   int      `json:"read_errors"`
	Reads        int      `json:"reads"`
	MaxLockMS    float64  `json:"max_lock_wait_ms"`
	Stuck        bool     `json:"stuck_on_lock"`
}

func main() {
	mode := flag.String("mode", "claude", "claude, codex or opencode")
	file := flag.String("file", "", "the login file")
	id := flag.String("id", "", "this writer's name")
	n := flag.Int("n", 200, "increments")
	read := flag.Duration("read", 0, "read for this long instead of writing")
	flag.Parse()
	r := result{Mode: *mode, ID: *id}
	if *read > 0 {
		for end := time.Now().Add(*read); time.Now().Before(end); time.Sleep(2 * time.Millisecond) {
			if _, err := load(*file); errors.Is(err, errInvalid) {
				r.InvalidReads++
				r.note(err)
			} else if err != nil && !errors.Is(err, os.ErrNotExist) {
				r.ReadErrors++
				r.note(err)
			}
			r.Reads++
		}
	} else {
		r = write(r, *file, *n)
	}
	data, _ := json.Marshal(r)
	fmt.Println(string(data))
}

var errInvalid = errors.New("not valid JSON")

func load(file string) (login, error) {
	var l login
	data, err := os.ReadFile(file)
	if err != nil {
		return l, err
	}
	if err = json.Unmarshal(data, &l); err != nil {
		return l, fmt.Errorf("%w: %q", errInvalid, data)
	}
	return l, nil
}

func (r *result) note(err error) {
	if len(r.FirstErrors) < 5 {
		r.FirstErrors = append(r.FirstErrors, err.Error())
	}
}

func (r *result) fail(err error) {
	r.Errors++
	r.note(err)
	time.Sleep(50 * time.Millisecond)
}

func write(r result, file string, n int) result {
	start := time.Now()
	dir := filepath.Dir(file)
	for r.Done < n {
		t := time.Now()
		unlock, err := lock(r.Mode, file)
		if err != nil {
			r.Stuck = strings.Contains(err.Error(), "stuck")
			r.fail(err)
			if r.Stuck {
				break
			}
			continue
		}
		r.MaxLockMS = max(r.MaxLockMS, float64(time.Since(t).Microseconds())/1000)
		l, err := load(file)
		if errors.Is(err, errInvalid) {
			r.InvalidReads++
			r.note(err)
		} else if err != nil && !errors.Is(err, os.ErrNotExist) {
			unlock()
			r.fail(err)
			continue
		}
		// Notes of varying length, so an in-place rewrite of a shorter
		// login leaves the old one's tail.
		next := login{N: l.N + 1, By: r.ID, Note: strings.Repeat("x", (l.N*7)%40)}
		data, _ := json.Marshal(next)
		if r.Mode == "opencode" {
			err = inPlace(file, data)
		} else {
			err = replace(dir, file, data)
		}
		unlock()
		if err != nil {
			r.fail(err)
			continue
		}
		r.Done++
	}
	r.Seconds = time.Since(start).Seconds()
	return r
}

func lock(mode, file string) (func(), error) {
	switch mode {
	case "claude":
		dir := file + ".lock"
		for end := time.Now().Add(30 * time.Second); ; time.Sleep(5 * time.Millisecond) {
			err := os.Mkdir(dir, 0o700)
			if err == nil {
				return func() { _ = os.Remove(dir) }, nil
			}
			if !errors.Is(err, os.ErrExist) {
				return nil, err
			}
			if time.Now().After(end) {
				return nil, fmt.Errorf("stuck: %s held for 30 s", dir)
			}
		}
	case "codex":
		f, err := os.OpenFile(filepath.Join(filepath.Dir(file), "auth.lock"), os.O_CREATE|os.O_RDWR, 0o600)
		if err != nil {
			return nil, err
		}
		if err = syscall.Flock(int(f.Fd()), syscall.LOCK_EX); err != nil {
			_ = f.Close()
			return nil, err
		}
		return func() { _ = syscall.Flock(int(f.Fd()), syscall.LOCK_UN); _ = f.Close() }, nil
	}
	return func() {}, nil
}

func replace(dir, file string, data []byte) error {
	tmp := filepath.Join(dir, filepath.Base(file)+".tmp."+strconv.FormatInt(time.Now().UnixNano(), 36))
	f, err := os.OpenFile(tmp, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0o600)
	if err != nil {
		return err
	}
	_, err = f.Write(data)
	if err == nil {
		err = f.Sync()
	}
	if cerr := f.Close(); err == nil {
		err = cerr
	}
	if err == nil {
		err = os.Rename(tmp, file)
	}
	if err != nil {
		_ = os.Remove(tmp)
	}
	return err
}

func inPlace(file string, data []byte) error {
	f, err := os.OpenFile(file, os.O_CREATE|os.O_WRONLY, 0o600)
	if err != nil {
		return err
	}
	_, err = f.Write(data)
	if err == nil {
		err = f.Truncate(int64(len(data)))
	}
	if cerr := f.Close(); err == nil {
		err = cerr
	}
	return err
}
