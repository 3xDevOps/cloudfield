package sharedhost

import (
	"bytes"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"regexp"
	"strings"

	"github.com/3xDevOps/cloudfield/internal/teamkey"
	"github.com/3xDevOps/cloudfield/internal/teamslice"
)

// StageDir is where team key's staged content lives under dataDir: the
// Dir of a stager of its own. Nothing a team stages is in a place another
// team's calls name.
func StageDir(dataDir string, key teamkey.Key) (string, error) {
	dir, err := teamslice.Dir(dataDir, key)
	if err != nil {
		return "", err
	}
	return filepath.Join(dir, "stage"), nil
}

var sha256Digest = regexp.MustCompile(`^sha256:[0-9a-f]{64}$`)

// ByDigest refuses a create that names its image or one of its staged
// disks by anything but the digest of its bytes: a tag or a path can be
// made to mean other bytes later.
func ByDigest(image string, staged []string) error {
	for _, name := range append([]string{image}, staged...) {
		if !sha256Digest.MatchString(name) {
			return fmt.Errorf("shared host: %q is not a sha256 digest", name)
		}
	}
	return nil
}

// FindSecret lists the files under root that hold one of values, by path
// relative to root. skip names what is not searched, such as a VM's own
// disk images, where a secret may rest. It follows no link and reads
// regular files only.
func FindSecret(root string, values [][]byte, skip func(rel string) bool) ([]string, error) {
	longest := 0
	for _, v := range values {
		if len(v) == 0 {
			return nil, errors.New("shared host: an empty value is in every file")
		}
		longest = max(longest, len(v))
	}
	var found []string
	err := filepath.WalkDir(root, func(path string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		rel, err := filepath.Rel(root, path)
		if err != nil {
			return err
		}
		if rel != "." && skip(rel) {
			if d.IsDir() {
				return fs.SkipDir
			}
			return nil
		}
		if !d.Type().IsRegular() {
			return nil
		}
		holds, err := fileHolds(path, values, longest)
		if err != nil {
			return err
		}
		if holds {
			found = append(found, rel)
		}
		return nil
	})
	if err != nil {
		return nil, fmt.Errorf("shared host: search %s: %w", root, err)
	}
	return found, nil
}

// fileHolds reads path in blocks that overlap by the longest value, so
// one that spans two blocks is still found.
func fileHolds(path string, values [][]byte, longest int) (bool, error) {
	file, err := os.Open(path)
	if err != nil {
		return false, err
	}
	defer func() { _ = file.Close() }()
	block := make([]byte, 0, 1<<20+longest)
	for {
		n, err := file.Read(block[len(block):cap(block)])
		block = block[:len(block)+n]
		for _, v := range values {
			if bytes.Contains(block, v) {
				return true, nil
			}
		}
		if err == io.EOF {
			return false, nil
		}
		if err != nil {
			return false, err
		}
		keep := min(len(block), longest-1)
		block = append(block[:0], block[len(block)-keep:]...)
	}
}

// KeyAtRest refuses a machine whose /etc/crypttab, given as crypttab,
// unlocks a device with a key kept on the machine. Whoever boots such a
// machine from other media can unlock it too; a key that is served to the
// running machine and never written is gone with a reboot.
func KeyAtRest(crypttab string) error {
	for line := range strings.Lines(crypttab) {
		fields := strings.Fields(line)
		if len(fields) == 0 || strings.HasPrefix(fields[0], "#") {
			continue
		}
		// With no third field the device is unlocked by a typed passphrase.
		if len(fields) >= 3 && fields[2] != "none" && fields[2] != "-" {
			return fmt.Errorf("shared host: crypttab unlocks %s with a key on this machine", fields[0])
		}
	}
	return nil
}
