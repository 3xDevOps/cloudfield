package harness

import (
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"testing"
)

// npm itself decides whether a launcher another installer left in
// ~/.local/bin is replaced, so this runs the real npm. The stand-in only
// swaps the package for a local one, to need no network.
func TestNPMInstallReplacesAnotherInstallersLauncher(t *testing.T) {
	if runtime.GOOS != "linux" {
		t.Skip("installs run in Linux containers")
	}
	npm, err := exec.LookPath("npm")
	if err != nil {
		t.Skip("the install commands run npm")
	}
	installs := map[string]string{}
	for _, p := range Profiles() {
		if p.NPMPackage != "" {
			installs[p.TUIArgs[0]] = p.InstallScript
		}
		if p.ACPInstall != nil {
			installs[p.ACPInstall.Binary] = p.ACPInstall.installLine()
		}
	}
	for exe, script := range installs {
		t.Run(exe, func(t *testing.T) {
			t.Parallel()
			home := t.TempDir()
			write := func(rel, body string) {
				t.Helper()
				file := filepath.Join(home, rel)
				if err := os.MkdirAll(filepath.Dir(file), 0o755); err != nil {
					t.Fatal(err)
				}
				if err := os.WriteFile(file, []byte(body), 0o755); err != nil {
					t.Fatal(err)
				}
			}
			write("tar/package/package.json", `{"name":"stand-in","version":"1.0.0","bin":{"`+exe+`":"cli"}}`)
			write("tar/package/cli", "#!/bin/sh\necho npm\n")
			if out, err := exec.CommandContext(t.Context(), "tar", "-czf", filepath.Join(home, "stand-in.tgz"), "-C", filepath.Join(home, "tar"), "package").CombinedOutput(); err != nil {
				t.Fatalf("tar: %v\n%s", err, out)
			}
			write("stubs/npm", `#!/bin/sh
for package; do :; done
for arg; do shift; [ "$arg" = "$package" ] && arg="$HOME/stand-in.tgz"; set -- "$@" "$arg"; done
exec "$NPM" "$@"
`)
			write("vendor/"+exe, "#!/bin/sh\necho vendor\n")
			launcher := filepath.Join(home, ".local", "bin", exe)
			if err := os.MkdirAll(filepath.Dir(launcher), 0o755); err != nil {
				t.Fatal(err)
			}
			if err := os.Symlink(filepath.Join(home, "vendor", exe), launcher); err != nil {
				t.Fatal(err)
			}
			install := exec.CommandContext(t.Context(), "/bin/sh", "-c", script)
			install.Env = []string{"HOME=" + home, "NPM=" + npm, "npm_config_offline=true",
				"PATH=" + filepath.Join(home, "stubs") + ":" + os.Getenv("PATH")}
			want := "npm\n"
			if exe == "opencode" {
				want = "vendor\n" // it can be OpenCode 2, and the package is OpenCode 1
			}
			if out, err := install.CombinedOutput(); (err == nil) != (want == "npm\n") {
				t.Fatalf("%s: %v\n%s", script, err, out)
			}
			if out, err := exec.CommandContext(t.Context(), launcher).CombinedOutput(); err != nil || string(out) != want {
				t.Fatalf("%s runs %q, %v; want %q", exe, out, err, want)
			}
			if _, err := os.Stat(filepath.Join(home, "vendor", exe)); err != nil {
				t.Fatalf("the other installer's own file is gone: %v", err)
			}
		})
	}
}
