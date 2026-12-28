// Package desktop carries the Electron shell sources so `cloudfield gui build`
// can package the desktop app on the user's machine without a checkout.
package desktop

import (
	"bytes"
	"cmp"
	"embed"
	"io/fs"
	"slices"

	"github.com/3xDevOps/cloudfield/images/browser"
)

//go:embed main.js cli-binding.js deep-link.js editor-link.js notify.js sidecar-exit.js user-data.js zoom.js preload.js preview.js preview-page.js package.json package-lock.json electron-builder.yml build/icon.ico build/icons
var shell embed.FS

// Source unpacks the companion inspector alongside the shell rather than
// depending on a sibling checkout in the user's build cache.
var Source source

type source struct{}

func (source) Open(name string) (fs.File, error) {
	if name == "inspect.mjs" {
		return browser.Inspection.Open(name)
	}
	return shell.Open(name)
}

func (source) ReadFile(name string) ([]byte, error) {
	if name == "inspect.mjs" {
		return browser.Inspection.ReadFile(name)
	}
	data, err := shell.ReadFile(name)
	if name == "electron-builder.yml" {
		data = bytes.Replace(data, []byte("../images/browser"), []byte("."), 1)
	}
	return data, err
}

func (source) ReadDir(name string) ([]fs.DirEntry, error) {
	entries, err := shell.ReadDir(name)
	if err != nil || name != "." {
		return entries, err
	}
	shared, err := browser.Inspection.ReadDir(name)
	entries = append(entries, shared...)
	slices.SortFunc(entries, func(a, b fs.DirEntry) int { return cmp.Compare(a.Name(), b.Name()) })
	return entries, err
}
