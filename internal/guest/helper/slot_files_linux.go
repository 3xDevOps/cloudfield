package helper

import (
	"context"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"slices"

	"github.com/cloudfield-ai/cloudfield/internal/coordtransport"
	"github.com/cloudfield-ai/cloudfield/internal/guest"
	"github.com/cloudfield-ai/cloudfield/internal/guest/guestpb"
)

// setFiles makes files the files of the slot's session directory. The
// record changes first, so a boot places the slot with them. A slot that
// is frozen or quiesced takes them too: no process starts for it.
func (t *slots) setFiles(ctx context.Context, ref *guestpb.HelperRef, files []*guestpb.HelperFile) error {
	s, err := t.lock(ref)
	if err != nil {
		return err
	}
	defer s.op.Unlock()
	if s.state == slotRemoving {
		return fmt.Errorf("%w: helper %s is being removed", errPaused, s.rec.Run)
	}
	// A caller that gave up sends the directory again, and this call must
	// not come after that one.
	if err = ctx.Err(); err != nil {
		return err
	}
	var set []slotFile
	size := 0
	for _, f := range s.rec.Files {
		if filepath.Dir(f.Path) != coordtransport.MountDir {
			set = append(set, f)
			size += len(f.Data)
		}
	}
	for _, f := range files {
		path := f.GetPath()
		if slotPath(path) != nil || filepath.Dir(path) != coordtransport.MountDir ||
			slices.ContainsFunc(s.rec.Sockets, func(socket guest.Socket) bool { return socket.Path == path }) {
			return fmt.Errorf("%w: file %q", errInvalid, path)
		}
		if size += len(f.GetData()); size > slotFilesMax {
			return fmt.Errorf("%w: the helper's files are over %d bytes", errInvalid, slotFilesMax)
		}
		set = append(set, slotFile{Path: path, Data: f.GetData()})
	}
	rec := s.recorded(s.state)
	rec.Files = set
	if err = writeSlotRecord(t.records, rec); err != nil {
		return err
	}
	s.rec.Files = set
	return t.system.files(t, s)
}

// writeSlotFiles writes the files of the slot's session directory where
// the slot's processes read them. A slot that is not placed has no such
// directory yet, and its placement writes what the record holds.
func writeSlotFiles(t *slots, s *slot) error {
	if s.forwards == nil {
		return nil
	}
	files := map[string][]byte{}
	for _, f := range s.rec.Files {
		if filepath.Dir(f.Path) == coordtransport.MountDir {
			files[filepath.Base(f.Path)] = f.Data
		}
	}
	return setDirFiles(filepath.Dir(t.localSocket(s, coordtransport.SocketPath)), files)
}

// setDirFiles makes files, by name, the regular files of dir. Each is
// written whole beside its name and renamed over it, as a process that has
// the directory mounted may be reading it, and a regular file not among
// them is removed. Sockets and directories stay.
func setDirFiles(dir string, files map[string][]byte) error {
	for name, data := range files {
		tmp, err := os.CreateTemp(dir, ".set-*")
		if err != nil {
			return err
		}
		_, err = tmp.Write(data)
		if err == nil {
			err = tmp.Chmod(0o644)
		}
		if closeErr := tmp.Close(); err == nil {
			err = closeErr
		}
		if err == nil {
			err = os.Rename(tmp.Name(), filepath.Join(dir, name))
		}
		if err != nil {
			_ = os.Remove(tmp.Name())
			return err
		}
	}
	entries, err := os.ReadDir(dir)
	if err != nil {
		return err
	}
	for _, entry := range entries {
		if _, set := files[entry.Name()]; set || !entry.Type().IsRegular() {
			continue
		}
		if err = os.Remove(filepath.Join(dir, entry.Name())); err != nil && !errors.Is(err, fs.ErrNotExist) {
			return err
		}
	}
	return nil
}

func (s *service) SetHelperFiles(ctx context.Context, req *guestpb.SetHelperFilesRequest) (*guestpb.SetHelperFilesReply, error) {
	t, err := s.helperCall()
	if err == nil {
		err = t.setFiles(ctx, req.GetHelper(), req.GetFiles())
	}
	if err != nil {
		return nil, rpcError(err)
	}
	return &guestpb.SetHelperFilesReply{}, nil
}
