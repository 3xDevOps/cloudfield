package native

import (
	"bytes"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"os"
	"path"
	"strings"
	"unicode/utf8"

	"github.com/cloudfield-ai/cloudfield/internal/artifact"
	"github.com/cloudfield-ai/cloudfield/internal/domain"
)

var errManifest = errors.New("invalid frozen session manifest")

type Scope struct {
	Run                                     domain.RunID
	Team, Worker                            string
	ControllerRevision, Attempt, Generation int64
	Wake                                    uint64
	Image                                   artifact.Digest
	Adapter                                 string
	Schema                                  int
	Mode, NativeID, CWD                     string
	ACPHistory                              artifact.Digest
}

type File struct {
	Path   string
	Size   int64
	Digest artifact.Digest
}

type Manifest struct {
	Version int
	Scope   Scope
	Files   []File
}

// Frozen holds canonical manifest bytes and only the content selected by the adapter.
type Frozen struct {
	Record  []byte
	Objects map[artifact.Digest][]byte
}

func (s Scope) supported() bool {
	for _, v := range []string{string(s.Run), s.Team, s.Worker, s.CWD} {
		if strings.TrimSpace(v) == "" || !utf8.ValidString(v) || strings.ContainsRune(v, 0) {
			return false
		}
	}
	return s.ControllerRevision > 0 && s.Attempt > 0 && s.Generation > 0 &&
		s.Image != (artifact.Digest{}) && s.Adapter == "pi" && s.Schema == 3 &&
		(s.Mode == "tui" || s.Mode == "acp" && s.ACPHistory != (artifact.Digest{}))
}

// Capture reads a stopped private home. Persist the returned digest separately
// with the controller's frozen generation before releasing the source.
func Capture(home *os.Root, s Scope) (Frozen, artifact.Digest, error) {
	if !s.supported() {
		return Frozen{}, artifact.Digest{}, errManifest
	}
	h, err := CapturePi(home, s.NativeID, s.CWD)
	if err != nil {
		return Frozen{}, artifact.Digest{}, err
	}
	dir, err := piDir(s.NativeID, s.CWD)
	if err != nil {
		return Frozen{}, artifact.Digest{}, err
	}
	d := artifact.Digest(sha256.Sum256(h.Data))
	record, err := json.Marshal(Manifest{Version: 1, Scope: s, Files: []File{{Path: path.Join(dir, h.Name), Size: int64(len(h.Data)), Digest: d}}})
	if err != nil {
		return Frozen{}, artifact.Digest{}, err
	}
	return Frozen{record, map[artifact.Digest][]byte{d: h.Data}}, sha256.Sum256(record), nil
}

// Restore requires the scope and digest from trusted controller state and a fresh private home.
// ACP history is referenced independently and never written into the native home.
func (f Frozen) Restore(home *os.Root, want Scope, pin artifact.Digest) error {
	if !want.supported() || sha256.Sum256(f.Record) != pin {
		return errManifest
	}
	var m Manifest
	if json.Unmarshal(f.Record, &m) != nil || m.Version != 1 || m.Scope != want || len(m.Files) != 1 || len(f.Objects) != 1 {
		return errManifest
	}
	canonical, err := json.Marshal(m)
	if err != nil || !bytes.Equal(canonical, f.Record) {
		return errManifest
	}
	file := m.Files[0]
	dir, err := piDir(want.NativeID, want.CWD)
	if err != nil || file.Path != path.Join(dir, path.Base(file.Path)) {
		return errManifest
	}
	data, ok := f.Objects[file.Digest]
	if !ok || int64(len(data)) != file.Size || file.Size > maxHistory {
		return errManifest
	}
	h := PiHistory{Name: path.Base(file.Path), Data: data}
	return h.RestorePi(home, want.NativeID, want.CWD, file.Digest)
}
