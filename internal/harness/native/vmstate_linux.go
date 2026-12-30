package native

import (
	"bytes"
	"context"
	"encoding/binary"
	"errors"
	"io"
	"os"
	"strings"

	"github.com/lunixbochs/struc"
	"github.com/masahiro331/go-ext4-filesystem/ext4"
)

const (
	ext4RootInode = 2
	ext4Regular   = 1
	ext4Directory = 2
)

// ReadVM exposes a disposable copy of the Codex database on a stopped,
// immutable raw state disk. The caller retains the disk.
func ReadVM(ctx context.Context, disk *os.File, consume func(*os.Root) error) (err error) {
	if cancelErr := ctx.Err(); cancelErr != nil {
		return cancelErr
	}
	if disk == nil || consume == nil {
		return errCodex
	}
	info, err := disk.Stat()
	if err != nil {
		return err
	}
	if !info.Mode().IsRegular() {
		return errCodex
	}
	image := vmStateImage{ctx: ctx, disk: disk, metadata: 1 << 20}
	if err = image.open(info.Size()); err != nil {
		return err
	}
	root, err := image.directory(ext4RootInode)
	if err != nil {
		return err
	}
	dir := root["0"]
	if dir.Inode <= ext4RootInode || dir.Flags != ext4Directory {
		return errCodex
	}
	files, err := image.directory(dir.Inode)
	if err != nil {
		return err
	}
	if files[codexState].Inode == 0 || (files[codexState+"-wal"].Inode == 0) != (files[codexState+"-shm"].Inode == 0) {
		return errCodex
	}
	tmp, err := os.MkdirTemp("", ".sqlite-")
	if err != nil {
		return err
	}
	defer func() { err = errors.Join(err, os.RemoveAll(tmp)) }()
	remaining := int64(maxHistory)
	for name, entry := range files {
		if !strings.HasPrefix(name, "state_") {
			continue
		}
		switch name {
		case codexState, codexState + "-wal", codexState + "-shm":
		default:
			return errCodex
		}
		if entry.Flags != ext4Regular {
			return errCodex
		}
		data, readErr := image.read(entry.Inode, false, remaining)
		if readErr != nil {
			return readErr
		}
		if name == codexState && len(data) == 0 {
			return errCodex
		}
		remaining -= int64(len(data))
		if err = writeProfileFile(ctx, tmp, name, bytes.NewReader(data)); err != nil {
			return err
		}
	}
	if err = ctx.Err(); err != nil {
		return err
	}
	db, err := os.OpenRoot(tmp)
	if err != nil {
		return err
	}
	defer func() { err = errors.Join(err, db.Close()) }()
	return consume(db)
}

type vmStateImage struct {
	ctx      context.Context
	disk     *os.File
	metadata int
	fs       *ext4.FileSystem
	sb       ext4.Superblock
}

// Bound the descriptor and extent tree reads independently of file sizes.
func (v *vmStateImage) ReadAt(p []byte, off int64) (int, error) {
	if err := v.ctx.Err(); err != nil {
		return 0, err
	}
	if len(p) > v.metadata {
		return 0, errCodex
	}
	v.metadata -= len(p)
	return v.disk.ReadAt(p, off)
}

func (v *vmStateImage) open(size int64) error {
	sb := &v.sb
	if err := binary.Read(io.NewSectionReader(v, ext4.GroupZeroPadding, ext4.SuperBlockSize), binary.LittleEndian, sb); err != nil {
		return err
	}
	// Check dimensions before NewFS allocates the group table. Reject disks
	// requiring journal recovery and layouts outside the state image format.
	const supported = ext4.FEATURE_INCOMPAT_FILETYPE | ext4.FEATURE_INCOMPAT_EXTENTS |
		ext4.FEATURE_INCOMPAT_64BIT | ext4.FEATURE_INCOMPAT_FLEX_BG | ext4.FEATURE_INCOMPAT_CSUM_SEED
	if sb.State != 1 || sb.FeatureIncompat&^supported != 0 || !sb.FeatureIncompatFiletype() || !sb.FeatureIncompatExtents() ||
		sb.LogBlockSize > 2 || sb.BlockPerGroup == 0 || sb.InodePerGroup == 0 || int(sb.InodeSize) != binary.Size(ext4.Inode{}) {
		return errCodex
	}
	bs := sb.GetBlockSize()
	if size%bs != 0 || sb.GetBlockCount() != size/bs || size/bs > 1<<32-1 || int64(sb.FirstDataBlock) != 1024/bs ||
		sb.GetGroupDescriptorTableCount() > 4096 || sb.FeatureInCompat64bit() && sb.DescSize != 64 {
		return errCodex
	}
	var err error
	v.fs, err = ext4.NewFS(*io.NewSectionReader(v, 0, size), nil)
	return err
}

// Read the selected inode directly. The path API follows symbolic links,
// hides the link count and expands every extent before checking file size.
func (v *vmStateImage) read(number uint32, dir bool, limit int64) ([]byte, error) {
	sb := &v.sb
	if number == 0 || number > sb.InodeCount {
		return nil, errCodex
	}
	bs := sb.GetBlockSize()
	group, index := (number-1)/sb.InodePerGroup, (number-1)%sb.InodePerGroup
	if group >= sb.GetGroupDescriptorTableCount() {
		return nil, errCodex
	}
	var gd ext4.GroupDescriptor
	var descriptor any = &gd.GroupDescriptor32
	if sb.FeatureInCompat64bit() {
		descriptor = &gd
	}
	length := int64(binary.Size(descriptor))
	off := int64(sb.FirstDataBlock+1)*bs + int64(group)*length
	if err := binary.Read(io.NewSectionReader(v, off, length), binary.LittleEndian, descriptor); err != nil {
		return nil, err
	}
	table := gd.GetInodeTableLoc(sb.FeatureInCompat64bit())
	if table <= 0 || table >= sb.GetBlockCount() {
		return nil, errCodex
	}
	off = table*bs + int64(index)*int64(sb.InodeSize)
	var in ext4.Inode
	if err := binary.Read(io.NewSectionReader(v, off, int64(sb.InodeSize)), binary.LittleEndian, &in); err != nil {
		return nil, err
	}
	size := in.GetSize()
	if size < 0 || size > limit || !in.UsesExtents() || in.Dtime != 0 ||
		dir && (!in.IsDir() || in.LinksCount < 2 || size == 0 || size%bs != 0) ||
		!dir && (!in.IsRegular() || in.LinksCount != 1) {
		return nil, errCodex
	}
	extents, err := v.fs.Extents(&in)
	if err != nil {
		return nil, err
	}
	data := make([]byte, size)
	var end int64
	for _, e := range extents {
		if cancelErr := v.ctx.Err(); cancelErr != nil {
			return nil, cancelErr
		}
		start := int64(e.Block) * bs
		count := int64(e.GetLen())
		physical := int64(e.StartHi)<<32 | int64(e.StartLo)
		if start < end || count == 0 || physical == 0 || physical+count > sb.GetBlockCount() ||
			start+count*bs > size+bs-1 || dir && (start != end || e.IsUninitialized()) {
			return nil, errCodex
		}
		end = min(start+count*bs, size)
		if !e.IsUninitialized() {
			if _, err = v.disk.ReadAt(data[start:end], physical*bs); err != nil {
				return nil, err
			}
		}
	}
	if dir && end != size {
		return nil, errCodex
	}
	return data, nil
}

func (v *vmStateImage) directory(number uint32) (map[string]ext4.DirectoryEntry2, error) {
	data, err := v.read(number, true, 64<<10)
	if err != nil {
		return nil, err
	}
	entries := make(map[string]ext4.DirectoryEntry2)
	bs := v.sb.GetBlockSize()
	for len(data) != 0 {
		block := data[:bs]
		data = data[bs:]
		for len(block) != 0 {
			var e ext4.DirectoryEntry2
			if err := struc.Unpack(bytes.NewReader(block), &e); err != nil {
				return nil, err
			}
			if e.RecLen%4 != 0 || int(e.RecLen) < 8+int(e.NameLen) || int(e.RecLen) > len(block) {
				return nil, errCodex
			}
			block = block[e.RecLen:]
			if e.Inode != 0 {
				if e.Name == "" || strings.ContainsAny(e.Name, "/\x00") || entries[e.Name].Inode != 0 {
					return nil, errCodex
				}
				entries[e.Name] = e
			}
		}
	}
	if entries["."].Inode != number || entries[".."].Inode != ext4RootInode {
		return nil, errCodex
	}
	return entries, nil
}
