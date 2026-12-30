package draft

import (
	"fmt"
	"os"
	"runtime"
	"syscall"

	"golang.org/x/sys/unix"
)

// CollectInventory requires an independently sealed private tree with stable
// mounts and accurate SEEK_DATA/SEEK_HOLE reporting throughout the walk.
// Read-only access alone cannot establish snapshot identity or immutability.
func CollectInventory(root *os.File) (Inventory, error) {
	dir, err := openEntry(root, ".", unix.O_DIRECTORY)
	if err != nil {
		return Inventory{}, err
	}
	defer func() { _ = dir.Close() }()
	var stat unix.Statfs_t
	if err = unix.Fstatfs(int(dir.Fd()), &stat); err != nil {
		return Inventory{}, fmt.Errorf("read root flags: %w", err)
	}
	if stat.Flags&unix.ST_RDONLY == 0 {
		return Inventory{}, errInvalid
	}
	mount, _, err := entryInfo(dir, ".")
	if err != nil {
		return Inventory{}, err
	}
	inv := Inventory{RootMount: mount}
	return inv.finish(inv.walk(dir, "", make(linkRanges)))
}

type inventoryOversizeError struct {
	Total int64
	mount uint64
}

func (*inventoryOversizeError) Error() string { return errOversize.Error() }
func (*inventoryOversizeError) Unwrap() error { return errOversize }

func (inv *Inventory) finish(walkErr error) (Inventory, error) {
	if walkErr != nil {
		return Inventory{}, walkErr
	}
	total, err := inv.measureFiles()
	if err == errOversize {
		return Inventory{}, &inventoryOversizeError{Total: total, mount: inv.RootMount}
	}
	if err != nil {
		return Inventory{}, err
	}
	return *inv, nil
}

// Collected binds the outcome of CollectInventory to an independently
// authorized seal. Only a complete measurement can reject an edit for size.
func (s Seal) Collected(inv Inventory, err error) (Snapshot, error) {
	if !s.validIdentity(s.Owner, s.Draft, s.Generation) || s.Files != nil {
		return Snapshot{}, errInvalid
	}
	if err != nil {
		if over, ok := err.(*inventoryOversizeError); ok && over.mount == s.RootMount {
			return Snapshot{}, &snapshotRejection{errOversize, s.Owner, s.Draft, s.Generation, over.Total}
		}
		return Snapshot{}, err
	}
	if inv.RootMount != s.RootMount {
		return Snapshot{}, errInvalid
	}
	s.Files = inv.Files
	return NewSnapshot(s)
}

func openEntry(parent *os.File, name string, flags uint64) (*os.File, error) {
	defer runtime.KeepAlive(parent)
	fd, err := unix.Openat2(int(parent.Fd()), name, &unix.OpenHow{
		Flags:   flags | unix.O_RDONLY | unix.O_CLOEXEC | unix.O_NOFOLLOW | unix.O_NONBLOCK | unix.O_NOCTTY,
		Resolve: unix.RESOLVE_BENEATH | unix.RESOLVE_NO_SYMLINKS | unix.RESOLVE_NO_XDEV,
	})
	if err != nil {
		return nil, fmt.Errorf("open inventory entry: %w", err)
	}
	return os.NewFile(uintptr(fd), name), nil
}

func entryInfo(parent *os.File, name string) (uint64, uint16, error) {
	var st unix.Statx_t
	const mask = unix.STATX_MNT_ID | unix.STATX_TYPE
	if err := unix.Statx(int(parent.Fd()), name, unix.AT_SYMLINK_NOFOLLOW|unix.AT_NO_AUTOMOUNT, mask, &st); err != nil {
		return 0, 0, fmt.Errorf("read inventory entry: %w", err)
	}
	if st.Mask&mask != mask || st.Mnt_id == 0 {
		return 0, 0, errInvalid
	}
	return st.Mnt_id, st.Mode & unix.S_IFMT, nil
}

type fileID struct {
	device, inode uint64
}

type linkRanges map[fileID][]FileRange

func (inv *Inventory) walk(dir *os.File, prefix string, links linkRanges) error {
	names, err := dir.Readdirnames(-1)
	if err != nil {
		return fmt.Errorf("list inventory: %w", err)
	}
	for _, name := range names {
		mount, kind, err := entryInfo(dir, name)
		if err != nil {
			return err
		}
		if mount != inv.RootMount {
			return errInvalid
		}
		var flags uint64
		switch kind {
		case unix.S_IFDIR:
			flags = unix.O_DIRECTORY
		case unix.S_IFREG:
		default:
			continue
		}
		f, err := openEntry(dir, name, flags)
		if err != nil {
			return err
		}
		path := prefix + name
		if kind == unix.S_IFDIR {
			err = inv.walk(f, path+"/", links)
		} else {
			err = inv.record(f, path, links)
		}
		closeErr := f.Close()
		if err != nil {
			return err
		}
		if closeErr != nil {
			return closeErr
		}
	}
	return nil
}

// Linux stat uses different widths for device and link counts across architectures.
func statUint64[T uint32 | uint64](n T) uint64 { return uint64(n) }

func (inv *Inventory) record(f *os.File, path string, links linkRanges) error {
	fd := int(f.Fd())
	info, err := f.Stat()
	if err != nil {
		return err
	}
	st := info.Sys().(*syscall.Stat_t)
	file := SealedFile{
		Path: path, Mount: inv.RootMount, Device: statUint64(st.Dev), Inode: st.Ino,
		Links: statUint64(st.Nlink), Size: st.Size, Mode: info.Mode(),
	}
	id := fileID{file.Device, file.Inode}
	ranges, ok := links[id]
	if !ok {
		ranges, err = fileRanges(file.Size, func(off int64, whence int) (int64, error) { return unix.Seek(fd, off, whence) })
		if err != nil {
			return err
		}
		if file.Links > 1 {
			links[id] = ranges
		}
	}
	file.Ranges = ranges
	inv.Files = append(inv.Files, file)
	return nil
}

func fileRanges(size int64, seek func(int64, int) (int64, error)) ([]FileRange, error) {
	var ranges []FileRange
	for off := int64(0); off < size; {
		data, err := seek(off, unix.SEEK_DATA)
		if err == unix.ENXIO {
			data = size
		} else if err != nil {
			return nil, fmt.Errorf("seek data: %w", err)
		} else if data >= size {
			return nil, errInvalid
		}
		hole, err := seek(off, unix.SEEK_HOLE)
		if err != nil {
			return nil, fmt.Errorf("seek hole: %w", err)
		}
		switch {
		case data == off && hole > off && hole <= size:
			ranges = append(ranges, FileRange{off, hole, "data"})
			off = hole
		case hole == off && data > off:
			ranges = append(ranges, FileRange{off, data, "hole"})
			off = data
		default:
			return nil, errInvalid
		}
	}
	return ranges, nil
}
