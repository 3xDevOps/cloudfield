package draft

import (
	"errors"
	"io/fs"
	"math"
	"slices"
	"strings"

	"github.com/cloudfield-ai/cloudfield/internal/vmimage"
)

// The trusted reader supplies every regular file from one immutable root
// without following symlinks. Complete requires successful traversal, including
// mount checks, and exact logical data and hole boundaries through EOF.
// Verified binds the entire inventory and root mount to this snapshot.
type Seal struct {
	Owner
	Draft, Digest      string
	Generation         int64
	Version            int
	Complete, Verified bool
	RootMount          uint64
	Files              []SealedFile
}

type SealedFile struct {
	Path                 string
	Mount                uint64
	Device, Inode, Links uint64
	Size                 int64
	Mode                 fs.FileMode
	Ranges               []FileRange
}

// End is exclusive. Kind is "data" or "hole".
type FileRange struct {
	Start, End int64
	Kind       string
}

var (
	errInvalid  = errors.New("invalid draft snapshot")
	errOversize = errors.New("draft exceeds size limit")
)

type Snapshot struct {
	Seal
	Total int64
}

type snapshotRejection struct {
	error
	owner             Owner
	draft             string
	generation, total int64
}

func (r *snapshotRejection) Unwrap() error { return r.error }

// NewSnapshot reports a completed measurement separately from a source read error.
// A Source can return its result directly to finish the edit, even on rejection.
func NewSnapshot(seal Seal) (Snapshot, error) {
	total, err := seal.measure(seal.Owner, seal.Draft, seal.Generation)
	if err != nil {
		return Snapshot{}, &snapshotRejection{err, seal.Owner, seal.Draft, seal.Generation, total}
	}
	return Snapshot{Seal: seal, Total: total}, nil
}

// ValidateImport checks trusted local evidence against the selected publication.
func ValidateImport(pin Result, s Snapshot) error {
	if pin.Version != 1 || pin.Status != "pinned" || pin.Digest != s.Digest {
		return errInvalid
	}
	total, err := s.validate(pin.Owner, pin.Draft, pin.Generation)
	if err != nil {
		return err
	}
	if total != pin.Total {
		return errInvalid
	}
	return nil
}

func (s Snapshot) validate(owner Owner, draft string, generation int64) (int64, error) {
	total, err := s.measure(owner, draft, generation)
	if err == nil && total != s.Total {
		return 0, errInvalid
	}
	return total, err
}

func (s Seal) validIdentity(owner Owner, draft string, generation int64) bool {
	return s.Version == 1 && s.Complete && s.Verified && s.RootMount != 0 && vmimage.ValidDigest(s.Digest) &&
		owner.Cluster != "" && owner.Team != "" && owner.Member != "" && owner == s.Owner &&
		draft != "" && draft == s.Draft && generation > 0 && generation == s.Generation
}

func (s Seal) measure(owner Owner, draft string, generation int64) (int64, error) {
	if !s.validIdentity(owner, draft, generation) {
		return 0, errInvalid
	}
	return (Inventory{RootMount: s.RootMount, Files: s.Files}).measureFiles()
}

type Inventory struct {
	RootMount uint64
	Files     []SealedFile
}

func (s Inventory) measureFiles() (int64, error) {
	paths := make(map[string]bool)
	files := make(map[uint64]SealedFile)
	links := make(map[uint64]uint64)
	var total int64
	for _, f := range s.Files {
		if !fs.ValidPath(f.Path) || f.Path == "." || strings.ContainsRune(f.Path, 0) || paths[f.Path] ||
			f.Mount != s.RootMount || !f.Mode.IsRegular() ||
			f.Inode == 0 || f.Links == 0 || f.Size < 0 || f.Device != s.Files[0].Device {
			return 0, errInvalid
		}
		paths[f.Path] = true
		links[f.Inode]++
		if prev, ok := files[f.Inode]; ok {
			if prev.Size != f.Size || prev.Links != f.Links || prev.Mode != f.Mode || !slices.Equal(prev.Ranges, f.Ranges) {
				return 0, errInvalid
			}
			continue
		}
		files[f.Inode] = f
		var offset int64
		for _, r := range f.Ranges {
			if r.Start != offset || r.End <= offset || r.End > f.Size {
				return 0, errInvalid
			}
			n := r.End - offset
			switch r.Kind {
			case "data":
				if n > math.MaxInt64-total {
					return 0, errInvalid
				}
				total += n
			case "hole":
			default:
				return 0, errInvalid
			}
			offset = r.End
		}
		if offset != f.Size {
			return 0, errInvalid
		}
	}
	for ino, f := range files {
		if links[ino] != f.Links {
			return 0, errInvalid
		}
	}
	if total == 0 {
		return 0, errInvalid
	}
	if total > limit {
		return total, errOversize
	}
	return total, nil
}
