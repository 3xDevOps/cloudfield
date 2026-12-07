package main

import (
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strings"

	"github.com/3xDevOps/cloudfield/internal/cli"
	"github.com/3xDevOps/cloudfield/internal/selfupdate"
)

var linkSecondNames = selfupdate.Link

// linkSecondName gives this CLI its cloudfield and cfd names when missing, as
// an update does: an install that an updater from before the second names
// brought here has only the real file. Where this user may not write the
// directory it prints the command that makes the link, once per directory,
// remembered beside config.json. Only a start a person watches says it and
// uses up that once: the desktop app, an agent's MCP client and the daemon
// start the CLI with nobody reading its errors.
func linkSecondName(w io.Writer, watched bool) {
	self, err := os.Executable()
	if err != nil {
		return
	}
	if self, err = filepath.EvalSymlinks(self); err != nil {
		return
	}
	dir := filepath.Dir(self)
	err = linkSecondNames(dir)
	if !watched || !errors.Is(err, fs.ErrPermission) || runtime.GOOS == "windows" {
		return
	}
	config, cerr := cli.Dir()
	if cerr != nil {
		return
	}
	told := filepath.Join(config, "second-name-hint")
	// A directory a release before cfd told is a line of its own, so it is
	// told once more.
	key := dir + " cfd"
	got, _ := os.ReadFile(told)
	if slices.Contains(strings.Split(string(got), "\n"), key) {
		return
	}
	if os.MkdirAll(config, 0o700) != nil {
		return
	}
	f, err2 := os.OpenFile(told, os.O_APPEND|os.O_CREATE|os.O_WRONLY, 0o600)
	if err2 != nil {
		return
	}
	_, err2 = f.WriteString(key + "\n")
	if cerr = f.Close(); err2 != nil || cerr != nil {
		return
	}
	_, _ = fmt.Fprintln(w, "warning:", err)
}
