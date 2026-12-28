package selfupdate

import (
	"bytes"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"sync"
)

// CommandName returns the short name only when it runs this binary.
func CommandName(self string) string {
	if RunsAs(self, "cfd") {
		return "cfd"
	}
	return "cloudfield"
}

// ServerCommandName is CommandName for the server.
func ServerCommandName(self string) string {
	if RunsAs(self, "cfd-server") {
		return "cfd-server"
	}
	return "cloudfield-server"
}

// ServerCommand is ServerCommandName of the running binary, as the first
// call in the process finds it.
var ServerCommand = sync.OnceValue(func() string {
	self, err := os.Executable()
	if err == nil {
		self, err = filepath.EvalSymlinks(self)
	}
	if err != nil {
		return "cloudfield-server"
	}
	return ServerCommandName(self)
})

// RunsAs checks whether the shell finds this binary or its short name.
func RunsAs(self, name string) bool {
	found, err := exec.LookPath(name)
	// A Unix shell runs a name a relative PATH entry reaches, which
	// LookPath reports with ErrDot.
	if err != nil && (runtime.GOOS == "windows" || !errors.Is(err, exec.ErrDot)) {
		return false
	}
	base := filepath.Base(self)
	if base == name || runtime.GOOS == "windows" && base == name+".exe" {
		return sameFile(found, self)
	}
	link := filepath.Join(filepath.Dir(self), name)
	if runtime.GOOS == "windows" {
		link += ".cmd"
		got, err := os.ReadFile(link)
		if err != nil || !bytes.Equal(got, []byte("@\"%~dp0"+base+"\" %*\r\n")) {
			return false
		}
	} else if !linksTo(link, self) {
		return false
	}
	return sameFile(found, link)
}

func sameFile(a, b string) bool {
	ia, err := os.Stat(a)
	if err != nil {
		return false
	}
	ib, err := os.Stat(b)
	return err == nil && os.SameFile(ia, ib)
}
