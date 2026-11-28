//go:build linux

package main

import (
	"bufio"
	"bytes"
	"encoding/binary"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"syscall"
	"time"

	"golang.org/x/sys/unix"
)

// compared is a page-by-page compare of a paused guest's memory with a
// memory file.
type compared struct {
	ran                    bool
	pages, private, differ int
	// allowed is how many differing pages the restore itself explains.
	allowed int
	where   []int64
	took    time.Duration
	err     error
}

func (c compared) String() string {
	if !c.ran {
		return "compare=none"
	}
	return fmt.Sprintf("compare_pages=%d compare_private_pages=%d compare_differ=%d compare_offsets=%v compare_ms=%s compare_err=%v", c.pages, c.private, c.differ, c.where, ms(c.took), c.err)
}

type region struct {
	va, size, off, inode uint64
	file                 bool
}

// guestRAM is the monitor's mappings of guest memory: the saved memory file
// after a copy-on-write restore, otherwise its shared memfd.
func guestRAM(pid int) ([]region, error) {
	f, err := os.Open(fmt.Sprintf("/proc/%d/maps", pid))
	if err != nil {
		return nil, err
	}
	defer func() { _ = f.Close() }()
	var file, memfd []region
	for sc := bufio.NewScanner(f); sc.Scan(); {
		p := strings.Fields(sc.Text())
		if len(p) < 6 {
			continue
		}
		lo, hi, _ := strings.Cut(p[0], "-")
		r := region{}
		r.va, _ = strconv.ParseUint(lo, 16, 64)
		end, _ := strconv.ParseUint(hi, 16, 64)
		r.size = end - r.va
		r.off, _ = strconv.ParseUint(p[2], 16, 64)
		r.inode, _ = strconv.ParseUint(p[4], 10, 64)
		switch {
		case strings.HasSuffix(p[5], "memory-ranges"):
			r.file = true
			file = append(file, r)
		case strings.HasPrefix(p[5], "/memfd:") && r.size >= 64<<20:
			memfd = append(memfd, r)
		}
	}
	if len(file) > 0 {
		return file, nil
	}
	if len(memfd) == 0 {
		return nil, errors.New("the monitor maps no guest memory")
	}
	return memfd, nil
}

func aligned(n int) []byte {
	b, err := unix.Mmap(-1, 0, n, unix.PROT_READ|unix.PROT_WRITE, unix.MAP_PRIVATE|unix.MAP_ANON)
	if err != nil {
		panic(err)
	}
	return b
}

// compare checks target against the memory of the paused guest of monitor
// pid. With base, the file the guest was woken from copy-on-write, a page
// is the monitor's own copy if it has one and base's page otherwise;
// without, the guest's memory is the monitor's shared memfd. Files are read
// past the page cache, which a timed wake must find as the save left it.
func compare(pid int, base, target string, allowed int) (c compared) {
	c.ran, c.allowed = true, allowed
	start := time.Now()
	defer func() { c.took = time.Since(start) }()
	regions, err := guestRAM(pid)
	if err != nil {
		c.err = err
		return c
	}
	open := func(path string) *os.File {
		f, openErr := os.OpenFile(path, os.O_RDONLY|syscall.O_DIRECT, 0)
		if openErr != nil && c.err == nil {
			c.err = openErr
		}
		return f
	}
	tf := open(target)
	defer func() { _ = tf.Close() }()
	var bf, mem, pagemap, memfd *os.File
	if base != "" {
		bf = open(base)
		defer func() { _ = bf.Close() }()
		if mem, err = os.Open(fmt.Sprintf("/proc/%d/mem", pid)); err != nil {
			c.err = err
		}
		defer func() { _ = mem.Close() }()
		if pagemap, err = os.Open(fmt.Sprintf("/proc/%d/pagemap", pid)); err != nil {
			c.err = err
		}
		defer func() { _ = pagemap.Close() }()
	} else {
		fds, _ := filepath.Glob(fmt.Sprintf("/proc/%d/fd/*", pid))
		for _, fd := range fds {
			var st unix.Stat_t
			if unix.Stat(fd, &st) == nil && st.Ino == regions[0].inode {
				if link, _ := os.Readlink(fd); strings.HasPrefix(link, "/memfd:") {
					memfd, err = os.Open(fd)
					break
				}
			}
		}
		if memfd == nil {
			c.err = fmt.Errorf("the monitor's guest memory memfd was not found: %v", err)
		}
		defer func() { _ = memfd.Close() }()
	}
	if c.err != nil {
		return c
	}
	info, _ := tf.Stat()
	var total uint64
	for _, r := range regions {
		total += r.size
	}
	if total != uint64(info.Size()) {
		c.err = fmt.Errorf("guest memory mappings span %d bytes, the memory file %d", total, info.Size())
		return c
	}
	want, got, entries := aligned(chunk), aligned(chunk), make([]byte, chunk/page*8)
	defer func() { _ = unix.Munmap(want); _ = unix.Munmap(got) }()
	for _, r := range regions {
		for done := uint64(0); done < r.size; done += chunk {
			n := int(min(chunk, r.size-done))
			off := int64(r.off + done)
			if _, err = tf.ReadAt(got[:n], off); err != nil {
				c.err = err
				return c
			}
			if base == "" {
				_, err = memfd.ReadAt(want[:n], off)
			} else if _, err = bf.ReadAt(want[:n], off); err == nil {
				if _, err = pagemap.ReadAt(entries[:n/page*8], int64(r.va+done)/page*8); err == nil {
					err = own(mem, entries[:n/page*8], want[:n], int64(r.va+done), &c.private)
				}
			}
			if err != nil {
				c.err = err
				return c
			}
			for p := 0; p < n; p += page {
				c.pages++
				if !bytes.Equal(want[p:p+page], got[p:p+page]) {
					c.differ++
					if len(c.where) < 6 {
						c.where = append(c.where, off+int64(p))
					}
				}
			}
		}
	}
	return c
}

// own overwrites, in want, every page the monitor holds a private copy of
// with that copy: present and not a page of the file, or swapped.
func own(mem *os.File, entries, want []byte, va int64, private *int) error {
	mine := func(i int) bool {
		e := binary.LittleEndian.Uint64(entries[i*8:])
		return e>>63&1 == 1 && e>>61&1 == 0 || e>>62&1 == 1
	}
	for i, n := 0, len(entries)/8; i < n; i++ {
		if !mine(i) {
			continue
		}
		j := i
		for j < n && mine(j) {
			j++
		}
		if _, err := mem.ReadAt(want[i*page:j*page], va+int64(i*page)); err != nil {
			return err
		}
		*private += j - i
		i = j
	}
	return nil
}
