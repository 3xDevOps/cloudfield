package native

import (
	"bufio"
	"bytes"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"io"
	"maps"
	"os"
	"path"
	"slices"
	"strings"
	"unicode/utf8"

	"github.com/cloudfield-ai/cloudfield/internal/acphost"
	"github.com/cloudfield-ai/cloudfield/internal/artifact"
	"github.com/cloudfield-ai/cloudfield/internal/domain"
)

var errManifest = errors.New("invalid frozen session manifest")

type Scope struct {
	CodexHome                               string `json:",omitempty"`
	CodexVM                                 bool   `json:",omitempty"`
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
	switch s.Adapter {
	case "pi":
		if s.Schema != 3 {
			return false
		}
	case "claude":
		if s.Schema != 1 {
			return false
		}
	case "codex":
		if s.Schema != 5 || !path.IsAbs(s.CodexHome) || path.Clean(s.CodexHome) != s.CodexHome || !utf8.ValidString(s.CodexHome) || strings.ContainsRune(s.CodexHome, 0) {
			return false
		}
	default:
		return false
	}
	if s.Adapter != "codex" && (s.CodexHome != "" || s.CodexVM) {
		return false
	}
	return s.ControllerRevision > 0 && s.Attempt > 0 && s.Generation > 0 &&
		s.Image != (artifact.Digest{}) &&
		(s.Mode == "tui" || s.Mode == "acp" && s.ACPHistory != (artifact.Digest{}))
}

// Capture reads a stopped private home. Persist the returned digest separately
// with the controller's frozen generation before releasing the source.
func Capture(home *os.Root, s Scope) (Frozen, artifact.Digest, error) {
	if !s.supported() {
		return Frozen{}, artifact.Digest{}, errManifest
	}
	files := map[string][]byte{}
	switch s.Adapter {
	case "claude":
		h, err := CaptureClaude(home, s.NativeID, s.CWD)
		if err != nil {
			return Frozen{}, artifact.Digest{}, err
		}
		files = h
	case "codex":
		data, err := (Codex{s.NativeID, s.CWD, s.CodexHome, s.CodexVM}).Capture(home)
		if err != nil {
			return Frozen{}, artifact.Digest{}, err
		}
		files["threads.json"] = data
	case "pi":
		h, err := CapturePi(home, s.NativeID, s.CWD)
		if err != nil {
			return Frozen{}, artifact.Digest{}, err
		}
		dir, err := piDir(s.NativeID, s.CWD)
		if err != nil {
			return Frozen{}, artifact.Digest{}, err
		}
		files[path.Join(dir, h.Name)] = h.Data
	}
	m := Manifest{Version: 1, Scope: s}
	objects := make(map[artifact.Digest][]byte)
	for _, name := range slices.Sorted(maps.Keys(files)) {
		data := files[name]
		d := artifact.Digest(sha256.Sum256(data))
		objects[d] = data
		m.Files = append(m.Files, File{name, int64(len(data)), d})
	}
	record, err := json.Marshal(m)
	if err != nil {
		return Frozen{}, artifact.Digest{}, err
	}
	return Frozen{record, objects}, sha256.Sum256(record), nil
}

// Verify checks the stored objects and the independent controller log against
// a trusted frozen generation. Pass the sealed log at that generation, never
// a live tail. A native-only session with no history reference takes nil.
func (f Frozen) Verify(want Scope, pin artifact.Digest, history io.Reader) error {
	if _, _, err := f.verifiedFiles(want, pin); err != nil {
		return err
	}
	if want.ACPHistory == (artifact.Digest{}) {
		if history != nil {
			return errManifest
		}
		return nil
	}
	if history == nil {
		return errManifest
	}
	h := sha256.New()
	r := bufio.NewReaderSize(io.TeeReader(history, h), acphost.MaxItemBytes+1)
	var seq int64
	for {
		line, err := r.ReadSlice('\n')
		if err == io.EOF {
			if len(line) != 0 || seq == 0 || !bytes.Equal(h.Sum(nil), want.ACPHistory[:]) {
				return errManifest
			}
			return nil
		}
		if err != nil {
			return err
		}
		var item acphost.Item
		if json.Unmarshal(line, &item) != nil || item.Seq != seq+1 || item.Kind == "" {
			return errManifest
		}
		seq = item.Seq
	}
}

func (f Frozen) verifiedFiles(want Scope, pin artifact.Digest) (ClaudeHistory, File, error) {
	if !want.supported() || sha256.Sum256(f.Record) != pin {
		return nil, File{}, errManifest
	}
	var m Manifest
	if json.Unmarshal(f.Record, &m) != nil || m.Version != 1 || m.Scope != want || len(m.Files) == 0 || len(m.Files) > 1024 || want.Adapter != "claude" && len(m.Files) != 1 {
		return nil, File{}, errManifest
	}
	canonical, err := json.Marshal(m)
	if err != nil || !bytes.Equal(canonical, f.Record) {
		return nil, File{}, errManifest
	}
	files := ClaudeHistory{}
	used := map[artifact.Digest]bool{}
	prev := ""
	for _, file := range m.Files {
		data, ok := f.Objects[file.Digest]
		if !ok || file.Path <= prev || int64(len(data)) != file.Size || sha256.Sum256(data) != file.Digest {
			return nil, File{}, errManifest
		}
		files[file.Path] = data
		used[file.Digest] = true
		prev = file.Path
	}
	if len(used) != len(f.Objects) {
		return nil, File{}, errManifest
	}
	return files, m.Files[0], nil
}

// Restore requires the scope and digest from trusted controller state and a fresh private home.
// ACP history is referenced independently and never written into the native home.
func (f Frozen) Restore(home *os.Root, want Scope, pin artifact.Digest) error {
	files, file, err := f.verifiedFiles(want, pin)
	if err != nil {
		return err
	}
	switch want.Adapter {
	case "claude":
		return files.RestoreClaude(home, want.NativeID, want.CWD, files.Digest())
	case "codex":
		if file.Path != "threads.json" {
			return errManifest
		}
		return (Codex{want.NativeID, want.CWD, want.CodexHome, want.CodexVM}).Restore(home, files[file.Path], file.Digest)
	case "pi":
		dir, err := piDir(want.NativeID, want.CWD)
		if err != nil || file.Path != path.Join(dir, path.Base(file.Path)) {
			return errManifest
		}
		return (PiHistory{Name: path.Base(file.Path), Data: files[file.Path]}).RestorePi(home, want.NativeID, want.CWD, file.Digest)
	}
	return errManifest
}
