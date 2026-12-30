package localops

import (
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"

	"github.com/cloudfield-ai/cloudfield/internal/selfupdate"
)

// ErrNoPrebuiltDesktop reports a release that publishes no prebuilt desktop
// app for this machine, which is every release before the zip existed.
var ErrNoPrebuiltDesktop = errors.New("no prebuilt desktop app")

// maxDesktopTree bounds what a desktop zip may expand to. The unpacked
// Windows app is around 250 MB.
const maxDesktopTree = 1 << 30

// desktopExe is the executable a Windows desktop app carries at its root,
// named by electron-builder.yml's win.executableName.
const desktopExe = "cloudfield-desktop.exe"

// desktopDownloadPattern names a desktop app download in the build
// directory.
const desktopDownloadPattern = ".cloudfield-desktop-*.zip"

// DownloadDesktop fetches tag's signed manifest from baseURL and downloads
// the prebuilt desktop app for goarch into dir, verified against
// the size and sha256 the manifest lists. The caller holds
// LockDesktopBuild on dir and removes the returned zip. A release whose
// manifest lists no such app is ErrNoPrebuiltDesktop.
func DownloadDesktop(ctx context.Context, baseURL, tag, goos, goarch, dir string, out io.Writer) (string, error) {
	m, err := selfupdate.FetchManifestFrom(ctx, baseURL, tag)
	if err != nil {
		return "", fmt.Errorf("localops: %w", err)
	}
	name := selfupdate.DesktopAssetName(goos, goarch)
	want, ok := m.Assets[name]
	if !ok {
		return "", fmt.Errorf("%w: release %s does not publish %s", ErrNoPrebuiltDesktop, tag, name)
	}
	// A build killed mid-download never ran its cleanup. Under the lock no
	// other download is in flight, so every such zip is a leftover.
	stale, _ := filepath.Glob(filepath.Join(dir, desktopDownloadPattern))
	for _, old := range stale {
		if err = os.Remove(old); err != nil {
			return "", fmt.Errorf("localops: remove an interrupted download: %w", err)
		}
	}
	f, err := os.CreateTemp(dir, desktopDownloadPattern)
	if err != nil {
		return "", fmt.Errorf("localops: stage the desktop app download in %s: %w", dir, err)
	}
	_, _ = fmt.Fprintf(out, "downloading %s%s\n", m.AssetURL(name), megabytes(want.Size))
	_, err = m.Download(ctx, name, f, out)
	if closeErr := f.Close(); err == nil {
		err = closeErr
	}
	if err != nil {
		_ = os.Remove(f.Name())
		return "", fmt.Errorf("localops: %w", err)
	}
	_, _ = fmt.Fprintf(out, "  verified against the signed %s\n", selfupdate.ManifestName)
	return f.Name(), nil
}

// DesktopFromZip extracts the contents of a packaged app into staging.
func DesktopFromZip(goos, archive string) DesktopSource {
	return func(dir string) error {
		if err := os.MkdirAll(dir, 0o755); err != nil {
			return fmt.Errorf("localops: create %s: %w", dir, err)
		}
		root, err := os.OpenRoot(dir)
		if err != nil {
			return fmt.Errorf("localops: %w", err)
		}
		defer func() { _ = root.Close() }()
		if err = extractZip(archive, root, maxDesktopTree, goos == "darwin"); err != nil {
			return fmt.Errorf("localops: extract %s: %w", archive, err)
		}
		exe := DesktopAppExe(goos, "")
		if goos == "darwin" {
			exe = "Contents/MacOS/Cloudfield"
		}
		if info, err := root.Lstat(exe); err != nil || !info.Mode().IsRegular() || (goos != "windows" && info.Mode()&0111 == 0) {
			return fmt.Errorf("localops: %s has no %s at its root or it is not executable", archive, exe)
		}
		return nil
	}
}
