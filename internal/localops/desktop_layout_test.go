package localops

import (
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"

	"gopkg.in/yaml.v3"

	"github.com/cloudfield-ai/cloudfield/desktop"
)

func TestDesktopLayoutWindowsNamesTheApp(t *testing.T) {
	local := t.TempDir()
	programs := t.TempDir()
	t.Setenv("LOCALAPPDATA", local)
	setWindowsProgramsResolver(t, func() (string, error) { return programs, nil })
	app, err := desktopLayout("windows", "")
	if err != nil {
		t.Fatal(err)
	}
	if want := filepath.Join(local, "Programs", "Cloudfield Desktop"); app.App != want {
		t.Errorf("App = %q, want %q", app.App, want)
	}
	if want := filepath.Join(programs, "Cloudfield.lnk"); app.Launcher != want {
		t.Errorf("Launcher = %q, want %q", app.Launcher, want)
	}
}

func TestBuiltDesktopAppFindsTheBundle(t *testing.T) {
	dist := t.TempDir()
	want := filepath.Join(dist, "mac-arm64", "Cloudfield.app")
	if err := os.MkdirAll(want, 0o755); err != nil {
		t.Fatal(err)
	}
	if got, err := builtDesktopApp("darwin", dist); err != nil || got != want {
		t.Fatalf("builtDesktopApp = %q, %v; want %q", got, err, want)
	}
}

// startAppExe runs a copy of this test binary as the app's executable at
// exe, the way the desktop starts it, until the test ends. A copy of the
// system's sleep is no stand-in: uutils coreutils, Ubuntu's since 25.10, is
// one binary that picks the utility from argv[0] and exits at once under any
// other name.
func startAppExe(t *testing.T, exe string) {
	t.Helper()
	self, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	raw, err := os.ReadFile(self)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(filepath.Dir(exe), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(exe, raw, 0o755); err != nil {
		t.Fatal(err)
	}
	cmd := exec.Command(exe, "-test.run=^TestHelperAppProcess$")
	cmd.Env = append(os.Environ(), "LOCALOPS_HELPER_APP=1")
	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = cmd.Process.Kill(); _ = cmd.Wait() })
}

// TestHelperAppProcess is the app process startAppExe runs; it does nothing
// in a normal test run.
func TestHelperAppProcess(t *testing.T) {
	if os.Getenv("LOCALOPS_HELPER_APP") == "" {
		t.Skip("runs only as startAppExe's app process")
	}
	time.Sleep(time.Minute)
}

func TestDesktopAppRunning(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("DesktopAppRunning answers false on windows")
	}
	if _, err := exec.LookPath("pgrep"); err != nil {
		t.Skip("no pgrep")
	}
	const name = "Cloudfield"
	bundle := filepath.Join(t.TempDir(), name+".app")
	if DesktopAppRunning("darwin", bundle) {
		t.Fatalf("darwin %s reported running before it started", name)
	}
	startAppExe(t, filepath.Join(bundle, "Contents", "MacOS", name))
	if !waitFor(func() bool { return DesktopAppRunning("darwin", bundle) }) {
		t.Errorf("darwin %s running = false", name)
	}
	if runtime.GOOS != "linux" {
		return
	}
	dir := filepath.Join(t.TempDir(), strings.ToLower(name), "desktop")
	startAppExe(t, filepath.Join(dir, "cloudfield-desktop"))
	if !waitFor(func() bool { return DesktopAppRunning("linux", dir) }) {
		t.Errorf("linux %s running = false", name)
	}
}

func waitFor(cond func() bool) bool {
	for deadline := time.Now().Add(5 * time.Second); time.Now().Before(deadline); time.Sleep(20 * time.Millisecond) {
		if cond() {
			return true
		}
	}
	return false
}

// The linux launcher file, the name Electron registers as the link handler
// (package.json desktopName, which extraMetadata sets) and the executable
// the launcher runs all come from electron-builder.yml, so a rename that
// changes package.json's name or the productName cannot split them.
func TestLinuxLauncherFollowsElectronBuilder(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("linux layout uses unix permissions")
	}
	raw, err := desktop.Source.ReadFile("electron-builder.yml")
	if err != nil {
		t.Fatal(err)
	}
	var cfg struct {
		ExtraMetadata map[string]string `yaml:"extraMetadata"`
		Linux         map[string]any    `yaml:"linux"`
	}
	if err = yaml.Unmarshal(raw, &cfg); err != nil {
		t.Fatal(err)
	}
	desktopName := cfg.ExtraMetadata["desktopName"]
	executable, _ := cfg.Linux["executableName"].(string)
	if desktopName == "" || executable == "" {
		t.Fatalf("electron-builder.yml sets desktopName %q and linux.executableName %q; it must set both", desktopName, executable)
	}
	home := t.TempDir()
	t.Setenv("XDG_DATA_HOME", "")
	built := t.TempDir()
	if err = os.WriteFile(filepath.Join(built, executable), []byte("#!/bin/sh\n"), 0o755); err != nil {
		t.Fatal(err)
	}
	app, err := InstallDesktop("linux", home, DesktopFrom(built), "/opt/cloudfield/cloudfield", nil)
	if err != nil {
		t.Fatal(err)
	}
	if got := filepath.Base(app.Launcher); got != desktopName {
		t.Errorf("%s: launcher = %q, want desktopName %q", builder.ProductName, got, desktopName)
	}
	entry, err := os.ReadFile(app.Launcher)
	if err != nil {
		t.Fatal(err)
	}
	if strings.Count(string(entry), "x-scheme-handler/") != 1 || !strings.Contains(string(entry), "MimeType=x-scheme-handler/cloudfield;\n") {
		t.Fatalf("unexpected link handlers: %s", entry)
	}
	if want := "Exec=\"" + filepath.Join(app.App, executable+".sh") + "\" "; !strings.Contains(string(entry), want) {
		t.Errorf("%s: launcher lacks %q:\n%s", builder.ProductName, want, entry)
	}
}

func TestDesktopAppExePerOS(t *testing.T) {
	for _, tc := range []struct{ goos, app, want string }{
		{"darwin", "/Applications/Cloudfield.app", "/Applications/Cloudfield.app/Contents/MacOS/Cloudfield"},
		{"linux", "/home/u/.local/share/cloudfield/desktop", "/home/u/.local/share/cloudfield/desktop/cloudfield-desktop"},
		{"windows", "/l/Programs/Cloudfield Desktop", "/l/Programs/Cloudfield Desktop/cloudfield-desktop.exe"},
	} {
		if got := DesktopAppExe(tc.goos, filepath.FromSlash(tc.app)); got != filepath.FromSlash(tc.want) {
			t.Errorf("%s %s = %q, want %q", tc.goos, tc.app, got, tc.want)
		}
	}
}
