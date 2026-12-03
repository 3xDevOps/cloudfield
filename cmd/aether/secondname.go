package main

import (
	"bytes"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"runtime"

	"github.com/3xDevOps/cloudfield/internal/cli"
	"github.com/3xDevOps/cloudfield/internal/selfupdate"
)

var linkSecondNames = selfupdate.Link

// linkSecondName gives this CLI its cloudfield name when it is missing, as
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
	if got, rerr := os.ReadFile(told); rerr == nil && bytes.Equal(got, []byte(dir)) {
		return
	}
	if os.MkdirAll(config, 0o700) != nil || os.WriteFile(told, []byte(dir), 0o600) != nil {
		return
	}
	_, _ = fmt.Fprintln(w, "warning:", err)
}
