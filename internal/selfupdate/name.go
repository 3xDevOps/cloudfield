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

// CommandName is the name a message gives for the command that runs the
// binary at self, a path with its symlinks resolved: "cfd", else
// "cloudfield", where RunsAs proves that name, else "cloudfield".
func CommandName(self string) string {
	for _, name := range []string{"cfd", "cloudfield"} {
		if RunsAs(self, name) {
			return name
		}
	}
	return "cloudfield"
}

// ServerCommandName is the name a message gives for the server command
// that runs the binary at self, a path with its symlinks resolved:
// "cfd-server" where RunsAs proves it, else "cloudfield-server", which
// the installer, every update and every start under systemd link.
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

// RunsAs reports whether name, as a shell finds it, runs the binary at
// self through the name Link made beside it. Another program of that
// name, beside self or earlier on PATH, is not ours, and a link no PATH
// entry reaches does not run from a shell, so a message never points a
// person at either.
func RunsAs(self, name string) bool {
	dir := filepath.Dir(self)
	link := filepath.Join(dir, name)
	if runtime.GOOS == "windows" {
		link = filepath.Join(dir, name+".cmd")
		got, err := os.ReadFile(link)
		if err != nil || !bytes.Equal(got, []byte("@\"%~dp0"+filepath.Base(self)+"\" %*\r\n")) {
			return false
		}
	} else if !linksTo(link, self) {
		return false
	}
	found, err := exec.LookPath(name)
	// A Unix shell runs a name a relative PATH entry reaches, which
	// LookPath reports with ErrDot.
	if err != nil && (runtime.GOOS == "windows" || !errors.Is(err, exec.ErrDot)) || !sameFile(found, link) {
		return false
	}
	return true
}

func sameFile(a, b string) bool {
	ia, err := os.Stat(a)
	if err != nil {
		return false
	}
	ib, err := os.Stat(b)
	return err == nil && os.SameFile(ia, ib)
}
