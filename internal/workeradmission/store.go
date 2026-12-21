package workeradmission

import (
	"bytes"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"time"
)

// stateVersion is the format FileStore writes and the only one it reads.
const stateVersion = 1

// FileStore keeps the State in one file that only the controller's user
// reads. A file it cannot read whole is an error, never an empty state: a
// Reader that cannot load starts nothing.
type FileStore struct{ Path string }

type storedScope struct {
	Operator      string `json:"operator"`
	Cell          string `json:"cell"`
	Team          string `json:"team"`
	ControllerKey string `json:"controller_key"`
	Epoch         uint64 `json:"epoch"`
}

type storedHead struct {
	Revision uint64 `json:"revision"`
	Issuance uint64 `json:"issuance"`
	Digest   string `json:"sha256"`
}

type storedEntry struct {
	Worker       string `json:"worker"`
	Action       Action `json:"action"`
	OrderEpoch   uint64 `json:"epoch"`
	OrderSeq     uint64 `json:"seq"`
	OrderRef     string `json:"ref"`
	ResidentOnly bool   `json:"resident_only"`
}

type storedView struct {
	Scope     storedScope   `json:"scope"`
	Head      storedHead    `json:"head"`
	IssuedAt  time.Time     `json:"issued_at"`
	ExpiresAt time.Time     `json:"expires_at"`
	Complete  bool          `json:"complete"`
	Workers   []storedEntry `json:"workers"`
}

type storedState struct {
	Version      int         `json:"version"`
	Scope        storedScope `json:"scope"`
	View         *storedView `json:"view"`
	Bound        storedHead  `json:"bound"`
	BoundScope   storedScope `json:"bound_scope"`
	MinRevision  uint64      `json:"min_revision"`
	NeedLiveRead bool        `json:"need_live_read"`
}

func storeHead(h Head) storedHead {
	return storedHead{Revision: h.Revision, Issuance: h.Issuance, Digest: hex.EncodeToString(h.Digest[:])}
}

func loadHead(s storedHead) (Head, error) {
	h := Head{Revision: s.Revision, Issuance: s.Issuance}
	if len(s.Digest) != hex.EncodedLen(len(h.Digest)) {
		return Head{}, fmt.Errorf("head %d/%d has no SHA-256", s.Revision, s.Issuance)
	}
	if _, err := hex.Decode(h.Digest[:], []byte(s.Digest)); err != nil {
		return Head{}, fmt.Errorf("head %d/%d: %w", s.Revision, s.Issuance, err)
	}
	return h, nil
}

func (f FileStore) Load() (State, bool, error) {
	b, err := os.ReadFile(f.Path)
	if errors.Is(err, fs.ErrNotExist) {
		return State{}, false, nil
	}
	if err != nil {
		return State{}, false, fmt.Errorf("admission state: %w", err)
	}
	var s storedState
	dec := json.NewDecoder(bytes.NewReader(b))
	dec.DisallowUnknownFields()
	if err = dec.Decode(&s); err != nil {
		return State{}, false, fmt.Errorf("admission state %s: %w", f.Path, err)
	}
	if s.Version != stateVersion {
		return State{}, false, fmt.Errorf("admission state %s: version %d, this controller reads %d", f.Path, s.Version, stateVersion)
	}
	st := State{Scope: Scope(s.Scope), BoundScope: Scope(s.BoundScope), MinRevision: s.MinRevision, NeedLiveRead: s.NeedLiveRead}
	if st.Bound, err = loadHead(s.Bound); err != nil {
		return State{}, false, fmt.Errorf("admission state %s: bound %w", f.Path, err)
	}
	if s.View != nil {
		v := &View{Scope: Scope(s.View.Scope), IssuedAt: s.View.IssuedAt, ExpiresAt: s.View.ExpiresAt, Complete: s.View.Complete}
		if v.Head, err = loadHead(s.View.Head); err != nil {
			return State{}, false, fmt.Errorf("admission state %s: view %w", f.Path, err)
		}
		for _, e := range s.View.Workers {
			v.Workers = append(v.Workers, Entry(e))
		}
		st.View = v
	}
	return st, true, nil
}

func (f FileStore) Save(st State) error {
	s := storedState{
		Version: stateVersion, Scope: storedScope(st.Scope), Bound: storeHead(st.Bound), BoundScope: storedScope(st.BoundScope),
		MinRevision: st.MinRevision, NeedLiveRead: st.NeedLiveRead,
	}
	if v := st.View; v != nil {
		s.View = &storedView{Scope: storedScope(v.Scope), Head: storeHead(v.Head), IssuedAt: v.IssuedAt, ExpiresAt: v.ExpiresAt,
			Complete: v.Complete, Workers: []storedEntry{}}
		for _, e := range v.Workers {
			s.View.Workers = append(s.View.Workers, storedEntry(e))
		}
	}
	b, err := json.Marshal(s)
	if err != nil {
		return fmt.Errorf("admission state: %w", err)
	}
	if err = writeDurable(f.Path, b); err != nil {
		return fmt.Errorf("admission state: %w", err)
	}
	return nil
}

// writeDurable replaces the file at path with b, and returns once the new
// file and its directory entry are on disk.
func writeDurable(path string, b []byte) error {
	dir := filepath.Dir(path)
	tmp, err := os.CreateTemp(dir, filepath.Base(path)+".*")
	if err != nil {
		return err
	}
	defer func() { _ = os.Remove(tmp.Name()) }()
	if _, err = tmp.Write(b); err == nil {
		err = tmp.Sync()
	}
	if cerr := tmp.Close(); err == nil {
		err = cerr
	}
	if err == nil {
		err = os.Rename(tmp.Name(), path)
	}
	if err != nil {
		return err
	}
	d, err := os.Open(dir)
	if err != nil {
		return err
	}
	defer func() { _ = d.Close() }()
	return d.Sync()
}
