package home

import (
	"log/slog"
	"sync"
	"syscall"
	"time"

	"golang.org/x/sys/unix"

	"github.com/cloudfield-ai/cloudfield/internal/disk"
)

// spaceAge is how long one reading of the data filesystem answers every
// write.
const spaceAge = time.Second

// space keeps a VM from taking the data filesystem below its reserve
// through the files it is served. Below the reserve a file takes no new
// space, except that one the VM cut short may again reach as many bytes as
// it held on disk before the first cut, so a file emptied and written anew,
// as an agent refreshing its login does, is not left empty. That bound is
// each file's own and is set once, so no run of cuts and writes, by one VM
// or several, holds more than the files did.
type space struct {
	reserve Reserve
	measure func(path string) (disk.Usage, error)

	mu    sync.Mutex
	read  time.Time
	short syscall.Errno
	held  map[uint64]int64
}

// low is 0 while the data filesystem has its reserve free, and else what a
// write that takes new space fails with: ENOSPC, or the error of a reading
// that failed.
func (sp *space) low() syscall.Errno {
	if sp.reserve.MinFree < 0 {
		return 0
	}
	sp.mu.Lock()
	defer sp.mu.Unlock()
	if now := time.Now(); sp.read.IsZero() || now.Sub(sp.read) >= spaceAge {
		sp.read = now
		fs, err := sp.measure(sp.reserve.Dir)
		switch {
		case err != nil:
			if errno := errnoOf(err); errno != sp.short {
				slog.Warn("home: files take no new space until the data filesystem's free space can be read", "error", err)
				sp.short = errno
			}
		case fs.FreeBytes < disk.Reserve(fs.TotalBytes, sp.reserve.MinFree):
			sp.short = unix.ENOSPC
		default:
			sp.short = 0
			clear(sp.held)
		}
	}
	return sp.short
}

// write is what a write of n bytes at off must fail with instead of
// reaching fd's file. Below the reserve that is a write that appends, or
// has a part past the file's end or in a hole, unless the file, were it
// then full to its end, would hold no more than before its first cut.
func (sp *space) write(fd int, off, n int64) syscall.Errno {
	low := sp.low()
	if low == 0 || n == 0 {
		return 0
	}
	st, errno := statFD(fd)
	if errno != 0 {
		return errno
	}
	flags, err := unix.FcntlInt(uintptr(fd), unix.F_GETFL, 0)
	if err != nil {
		return errnoOf(err)
	}
	size := int64(st.Size)
	if flags&unix.O_APPEND != 0 {
		off = size
	}
	if end := off + n; end > size {
		size = end
	} else if hole, err := unix.Seek(fd, off, unix.SEEK_HOLE); err == nil && hole >= end {
		return 0
	}
	sp.mu.Lock()
	defer sp.mu.Unlock()
	if size > sp.held[nodeID(&st)] {
		return low
	}
	return 0
}

// truncate sets the size of fd's file. Below the reserve the first cut
// records the bytes the file held on disk, and a file is lengthened only up
// to those.
func (sp *space) truncate(fd int, size int64) syscall.Errno {
	if low := sp.low(); low != 0 {
		st, held, errno := sp.cut(fd, size)
		if errno != 0 {
			return errno
		}
		if size > max(int64(st.Size), held) {
			return low
		}
	}
	return errnoOf(unix.Ftruncate(fd, size))
}

// cut returns fd's file's attributes and the bytes it held on disk before
// its first cut, recording them when a cut to size is that first cut.
func (sp *space) cut(fd int, size int64) (unix.Statx_t, int64, syscall.Errno) {
	st, errno := statFD(fd)
	if errno != 0 {
		return st, 0, errno
	}
	id := nodeID(&st)
	sp.mu.Lock()
	defer sp.mu.Unlock()
	if _, cut := sp.held[id]; !cut && size < int64(st.Size) {
		sp.held[id] = int64(st.Blocks) * 512
	}
	return st, sp.held[id], 0
}

// cutWrite is what a WriteCut of n bytes to fd's file must fail with: what
// a write of n bytes at 0 would fail with after a truncate to zero.
func (sp *space) cutWrite(fd int, n int64) syscall.Errno {
	low := sp.low()
	if low == 0 {
		return 0
	}
	_, held, errno := sp.cut(fd, 0)
	if errno == 0 && n > held {
		return low
	}
	return errno
}

// avail is how many free blocks of st's filesystem, the one holding root, a
// VM can fill: on the data filesystem, those above the reserve.
func (sp *space) avail(root int, st *unix.Statfs_t) (uint64, syscall.Errno) {
	if sp.reserve.MinFree < 0 {
		return st.Bavail, 0
	}
	same, err := disk.SameFilesystem(procPath(root), sp.reserve.Dir)
	if err != nil || !same {
		return st.Bavail, errnoOf(err)
	}
	reserve := disk.Reserve(st.Blocks*uint64(st.Bsize), sp.reserve.MinFree) / uint64(st.Bsize)
	return st.Bavail - min(st.Bavail, reserve), 0
}
