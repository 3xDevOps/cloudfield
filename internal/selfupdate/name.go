package selfupdate

import (
	"bytes"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
)

// CommandName is the name a message gives for the command that runs the
// binary at self, a path with its symlinks resolved: "cloudfield" when the
// cloudfield that runs from a shell is the one Link made beside it, else
// "aether". Another program named cloudfield, beside self or earlier on
// PATH, is not ours, and a link no PATH entry reaches does not run from a
// shell, so a message never points a person at either.
func CommandName(self string) string {
	dir := filepath.Dir(self)
	link := filepath.Join(dir, "cloudfield")
	if runtime.GOOS == "windows" {
		link = filepath.Join(dir, "cloudfield.cmd")
		got, err := os.ReadFile(link)
		if err != nil || !bytes.Equal(got, []byte("@\"%~dp0"+filepath.Base(self)+"\" %*\r\n")) {
			return "aether"
		}
	} else if !linksTo(link, self) {
		return "aether"
	}
	found, err := exec.LookPath("cloudfield")
	// A Unix shell runs a cloudfield a relative PATH entry reaches, which
	// LookPath reports with ErrDot.
	if err != nil && (runtime.GOOS == "windows" || !errors.Is(err, exec.ErrDot)) || !sameFile(found, link) {
		return "aether"
	}
	return "cloudfield"
}

func sameFile(a, b string) bool {
	ia, err := os.Stat(a)
	if err != nil {
		return false
	}
	ib, err := os.Stat(b)
	return err == nil && os.SameFile(ia, ib)
}
