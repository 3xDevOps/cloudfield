package vm

import (
	"bytes"
	"encoding/binary"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"regexp"
	"strconv"
	"time"
)

// consoleLogBytes bounds console.log. The output before it is kept in
// console.log.1, so a VM holds at most twice this of its serial console,
// whatever its guest writes.
const consoleLogBytes = 1 << 20

// consoleLogFile writes a VM's serial console to its file, which it starts
// again once the file holds consoleLogBytes, keeping the full one as
// path.1.
type consoleLogFile struct {
	path string
	f    *os.File
	size int64
	// The guest prints no timestamps. Track recent OOM victims when the
	// lines arrive, not by the log's mtime: unrelated output can refresh
	// that long after a PID has been reused.
	head    [80]byte
	used    int
	victims *os.File
	next    int64
}

func openConsoleLog(path string) (*consoleLogFile, error) {
	if err := os.Remove(path + ".1"); err != nil && !errors.Is(err, fs.ErrNotExist) {
		return nil, fmt.Errorf("vm monitor: %w", err)
	}
	c := &consoleLogFile{path: path}
	return c, c.rotate()
}

// Write drops p when the file cannot be started again, and tries again at
// the next write, so capture resumes once the host has room.
func (c *consoleLogFile) Write(p []byte) (int, error) {
	if c.f == nil || c.size > 0 && c.size+int64(len(p)) > consoleLogBytes {
		if err := c.rotate(); err != nil {
			return 0, err
		}
	}
	n, err := c.f.Write(p)
	c.size += int64(n)
	c.observeKills(p[:n])
	return n, err
}

var oomVictim = regexp.MustCompile(`^(?:Memory cgroup out|Out) of memory: Killed process ([1-9][0-9]{0,6}) \(`)

// Keep just the pid and arrival time of the last few kills. The evidence
// itself lives only in the console, whose rotations can split a line.
const (
	victimSize  = 16 // arrival time in Unix seconds and guest PID, each a uint64
	victimBytes = 16 * victimSize
)

func (c *consoleLogFile) observeKills(p []byte) {
	for len(p) > 0 {
		part, rest, complete := bytes.Cut(p, []byte{'\n'})
		c.used += copy(c.head[c.used:], part)
		if !complete {
			return
		}
		head := c.head[:c.used]
		c.used, p = 0, rest
		if !bytes.Contains(head, []byte("Killed process")) {
			continue
		}
		match := oomVictim.FindSubmatch(head)
		if match == nil {
			continue
		}
		if c.victims == nil {
			c.victims, _ = os.OpenFile(c.path+".oom", os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0o600)
			if c.victims == nil {
				return
			}
		}
		pid, _ := strconv.ParseUint(string(match[1]), 10, 32)
		var row [victimSize]byte
		binary.LittleEndian.PutUint64(row[:8], uint64(time.Now().Unix()))
		binary.LittleEndian.PutUint64(row[8:], pid)
		_, _ = c.victims.WriteAt(row[:], c.next)
		c.next = (c.next + victimSize) % victimBytes
	}
}

func recentVictim(data []byte, pid int, now time.Time) bool {
	for len(data) >= victimSize {
		age := now.Unix() - int64(binary.LittleEndian.Uint64(data[:8]))
		if age >= 0 && age <= 30 && binary.LittleEndian.Uint64(data[8:16]) == uint64(pid) {
			return true
		}
		data = data[victimSize:]
	}
	return false
}

// rotate keeps the full file as path.1 and starts path again. Once the old
// file is closed, a failed rename leaves the next try to truncate path.
func (c *consoleLogFile) rotate() error {
	if c.f != nil {
		err := errors.Join(c.f.Close(), os.Rename(c.path, c.path+".1"))
		c.f = nil
		if err != nil {
			return fmt.Errorf("vm monitor: rotate %s: %w", c.path, err)
		}
	}
	f, err := os.OpenFile(c.path, os.O_WRONLY|os.O_CREATE|os.O_TRUNC, 0o600)
	if err != nil {
		return fmt.Errorf("vm monitor: %w", err)
	}
	c.f, c.size = f, 0
	return nil
}
