package sharedhost

import (
	"fmt"
	"path/filepath"
	"regexp"
	"strings"

	"github.com/cloudfield-ai/cloudfield/internal/disk"
	"github.com/cloudfield-ai/cloudfield/internal/teamkey"
	"github.com/cloudfield-ai/cloudfield/internal/teamslice"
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
	return disk.FilesHolding(root, values, skip)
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
