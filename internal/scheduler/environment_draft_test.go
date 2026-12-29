package scheduler

import (
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/cloudfield-ai/cloudfield/internal/runtime"
)

var draftTime = time.Date(2026, 12, 3, 10, 0, 0, 0, time.UTC)

// framed is detection output as the script prints it: name, then lines,
// pairs at a time; a name ending in "!" is a section that failed.
func framed(marker string, sections ...string) string {
	var b strings.Builder
	for i := 0; i < len(sections); i += 2 {
		name, status := strings.TrimSuffix(sections[i], "!"), "0"
		if strings.HasSuffix(sections[i], "!") {
			status = "1"
		}
		b.WriteString(marker + " begin " + name + "\n" + sections[i+1] + "\n" + marker + " end " + name + " " + status + "\n")
	}
	return b.String()
}

func TestDraftRecipeWithTheStandardImagesBaseline(t *testing.T) {
	d := detection{sections: map[string][]string{
		"apt-manual":       {"bash", "example-cli", "postgresql-client", "-oAPT::Update::Pre-Invoke=x"},
		"base-apt-manual":  {"bash"},
		"base-apt-sources": {"aaa  sources.list", "bbb  sources.list.d/ubuntu.sources"},
		"apt-sources":      {"aaa  sources.list", "ccc  sources.list.d/ubuntu.sources", "ddd  sources.list.d/example.list", "eee  sources.list.d/old.list.save", "fff  sources.list.d/-o x.list"},
		"npm":              {"d typescript", "d typescript/lib", "d @openai", "d @openai/codex", "d @agentclientprotocol/claude-agent-acp", "l mytool"},
		"npm-image":        {"d npm", "d corepack", "d @example", "d @example/cli", "d typescript"},
		"trees":            {"0\t/opt/cloudfield", "12\t/opt/cloudfield/cloudfield-server", "285000\t/usr/local/vendor-cli", "120000\t/usr/local/vendor-cli/v2", "0\t/usr/local/bin/cloudfield-internal", "0\t/usr/local/bin/vendor"},
	}}
	got := draftRecipe(d, "the standard image ghcr.io/cloudfield-ai/cloudfield-standard:v0.11.0 (sha256:0123)", "", draftTime)
	want := `#!/bin/sh
set -e
# Drafted by Cloudfield on 2026-12-03 10:00 UTC from the standard image ghcr.io/cloudfield-ai/cloudfield-standard:v0.11.0 (sha256:0123).
# It holds only what Cloudfield detected: anything installed another way is missing.

# not listed, unexpected name: "sources.list.d/-o x.list"
# TODO: add the apt source in /etc/apt/sources.list.d/example.list by hand before the install line; Cloudfield does not copy a source.
# TODO: /etc/apt/sources.list.d/ubuntu.sources differs from the standard image's; add the sources you put in it by hand before the install line.
# not listed, unexpected name: "-oAPT::Update::Pre-Invoke=x"
sudo apt-get update
sudo apt-get install -y example-cli postgresql-client
# TODO: mytool is linked into the npm prefix (npm link); install it by hand.
npm install -g typescript
sudo npm install -g @example/cli

# Under /usr/local and /opt, owned by no apt package and not in the standard image. No command here reinstalls them; add the installer you used.
#   /usr/local/bin/vendor (0 KiB)
#   /usr/local/vendor-cli (278.3 MiB)
`
	if got != want {
		t.Fatalf("draft:\n%s\nwant:\n%s", got, want)
	}
}

func TestDraftRecipeWithoutABaselineListsNoPackagesOrTrees(t *testing.T) {
	d := detection{sections: map[string][]string{
		"apt-manual":  {"bash", "example-cli"},
		"apt-sources": {"aaa  sources.list.d/ubuntu.sources", "ddd  sources.list.d/example.list"},
		"npm":         {"d typescript"},
	}, failed: []string{"base-apt-manual", "base-apt-sources"}}
	got := draftRecipe(d, "an unknown standard image (this environment's saved image predates Cloudfield recording it)", "", draftTime)
	for _, want := range []string{
		"#!/bin/sh\nset -e\n",
		"from an unknown standard image",
		"anything installed another way is missing",
		"# TODO: /etc/apt/sources.list.d/example.list: the standard image lists no sources to compare with.",
		"# TODO: /etc/apt/sources.list.d/ubuntu.sources: the standard image lists no sources to compare with.",
		"# apt packages: unknown.",
		"\nnpm install -g typescript\n",
		"# Files under /usr/local and /opt that no apt package owns: not determined",
	} {
		if !strings.Contains(got, want) {
			t.Errorf("draft lacks %q:\n%s", want, got)
		}
	}
	for _, refused := range []string{"apt-get", "example-cli", "Could not read"} {
		if strings.Contains(got, refused) {
			t.Errorf("draft without a baseline holds %q:\n%s", refused, got)
		}
	}
}

func TestDraftRecipeSaysWhatItCouldNotRead(t *testing.T) {
	d := detection{sections: map[string][]string{"base-apt-manual": {"bash"}, "apt-sources": nil, "npm": nil}, failed: []string{"apt-manual", "npm-image", "trees"}}
	got := draftRecipe(d, "the standard image busybox:1.36", "", draftTime)
	for _, want := range []string{
		"# Could not read the apt packages; none are listed.\n",
		"# Could not read the npm packages in the image's Node; none are listed.\n",
		"# Could not read the paths under /usr/local and /opt; none are listed.\n",
	} {
		if !strings.Contains(got, want) {
			t.Errorf("draft lacks %q:\n%s", want, got)
		}
	}
	if strings.Contains(got, "apt-get") {
		t.Errorf("draft lists packages it could not read:\n%s", got)
	}
}

func TestDraftQuotesATreePathATerminalWouldInterpret(t *testing.T) {
	d := detection{sections: map[string][]string{"base-apt-manual": {"bash"}, "trees": {
		"4\t/opt/hide\x1b[3A\x1b[2K",
		"4\t/opt/over\rwrite",
		"4\t/opt/\u202eevil",
		"4\t/opt/\u2066iso\u2069",
		"4\t/opt/bad\xffutf8",
		"8\t/opt/vendor",
	}}}
	got := draftRecipe(d, "the standard image busybox:1.36", "", draftTime)
	for _, raw := range []string{"\x1b", "\r", "\u202e", "\u2066", "\u2069", "\xff"} {
		if strings.Contains(got, raw) {
			t.Errorf("draft holds %q raw:\n%s", raw, got)
		}
	}
	for _, want := range []string{
		`# not listed, unexpected name: "/opt/hide\x1b[3A\x1b[2K"`,
		`# not listed, unexpected name: "/opt/over\rwrite"`,
		`# not listed, unexpected name: "/opt/\u202eevil"`,
		`# not listed, unexpected name: "/opt/\u2066iso\u2069"`,
		`# not listed, unexpected name: "/opt/bad\xffutf8"`,
		"#   /opt/vendor (8 KiB)\n",
	} {
		if !strings.Contains(got, want) {
			t.Errorf("draft lacks %q:\n%s", want, got)
		}
	}
}

func TestParseDetectionRefusesOutputNotFramedByTheScript(t *testing.T) {
	const m = "MARK"
	d, err := parseDetection("\n"+framed(m, "apt-manual", "bash\n\n"+m+"x not a frame", "npm-image!", "")+"\n", m)
	if err != nil || !slices.Equal(d.sections["apt-manual"], []string{"bash", m + "x not a frame"}) || !slices.Equal(d.failed, []string{"npm-image"}) {
		t.Fatalf("parseDetection = %+v, %v", d, err)
	}
	for _, out := range []string{
		"a login banner\n" + framed(m, "apt-manual", "bash"),
		m + " begin apt-manual\nbash\n",
		m + " begin apt-manual\n" + m + " begin npm\n",
		m + " end apt-manual 0\n",
		m + " begin apt-source\nfrom a source file\n",
		m + "\n",
		m + " \n",
		framed(m, "npm", "", "npm", ""),
	} {
		if d, err := parseDetection(out, m); err == nil {
			t.Errorf("parseDetection(%q) = %+v, want an error", out, d)
		}
	}
}

// runDetection runs the real script with /etc/apt at apt and the baseline
// at baseline, apt-mark replaced by aptMark.
func runDetection(t *testing.T, apt, baseline, aptMark string, replace ...string) string {
	t.Helper()
	if _, err := exec.LookPath("sha256sum"); err != nil {
		t.Skip("the detection script needs GNU coreutils and findutils")
	}
	stubs := t.TempDir()
	if err := os.WriteFile(filepath.Join(stubs, "apt-mark"), []byte("#!/bin/sh\n"+aptMark+"\n"), 0o755); err != nil {
		t.Fatal(err)
	}
	script := strings.NewReplacer(append([]string{"a=/etc/apt", "a=" + apt, "b=/usr/share/cloudfield/baseline", "b=" + baseline}, replace...)...).Replace(draftDetectionScript)
	cmd := exec.Command("/bin/sh", "-c", script, "sh", "MARK")
	cmd.Env = []string{"PATH=" + stubs + ":/usr/bin:/bin", "HOME=" + t.TempDir()}
	out, err := cmd.Output()
	if err != nil {
		t.Fatalf("detection: %v", err)
	}
	return string(out)
}

func writeFiles(t *testing.T, dir string, files map[string]string) {
	t.Helper()
	for name, content := range files {
		p := filepath.Join(dir, name)
		if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(p, []byte(content), 0o644); err != nil {
			t.Fatal(err)
		}
	}
}

func TestDraftNeverCopiesAnAptSource(t *testing.T) {
	apt, baseline := t.TempDir(), t.TempDir()
	writeFiles(t, apt, map[string]string{
		"sources.list":                "# empty\n",
		"sources.list.d/private.list": "deb [signed-by=/etc/apt/keyrings/private.gpg] https://tok3n-in-url:@apt.example.com/ stable main # tok3n-in-comment\n",
	})
	writeFiles(t, baseline, map[string]string{"apt-manual": "bash\n", "apt-sources": ""})
	out := runDetection(t, apt, baseline, "printf 'bash\\nexample-cli\\n'")
	d, err := parseDetection(out, "MARK")
	if err != nil {
		t.Fatalf("parseDetection: %v\n%s", err, out)
	}
	draft := draftRecipe(d, "the standard image busybox:1.36", "", draftTime)
	for _, text := range []string{out, draft} {
		if strings.Contains(text, "tok3n") || strings.Contains(text, "apt.example.com") {
			t.Fatalf("a source's content reached the output:\n%s", text)
		}
	}
	if !strings.Contains(draft, "# TODO: add the apt source in /etc/apt/sources.list.d/private.list by hand") || !strings.Contains(draft, "sudo apt-get install -y example-cli\n") {
		t.Fatalf("draft:\n%s", draft)
	}
}

func TestDraftListsATreeItCanOnlyPartlyRead(t *testing.T) {
	if os.Geteuid() == 0 {
		t.Skip("root reads a directory whatever its mode")
	}
	apt, baseline, root := t.TempDir(), t.TempDir(), t.TempDir()
	writeFiles(t, apt, map[string]string{"sources.list": ""})
	if err := os.Mkdir(filepath.Join(apt, "sources.list.d"), 0o755); err != nil {
		t.Fatal(err)
	}
	writeFiles(t, baseline, map[string]string{"apt-manual": "bash\n", "apt-sources": "", "paths": ""})
	writeFiles(t, root, map[string]string{"opt/vendor/bin/tool": "x", "opt/sealed/lib/x": "x"})
	locked := []string{filepath.Join(root, "opt/vendor/bin"), filepath.Join(root, "opt/sealed")}
	for _, dir := range locked {
		if err := os.Chmod(dir, 0); err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { _ = os.Chmod(dir, 0o755) })
	}
	out := runDetection(t, apt, baseline, "true", "find /usr/local /opt", "find "+root+"/opt")
	d, err := parseDetection(out, "MARK")
	if err != nil {
		t.Fatalf("parseDetection: %v\n%s", err, out)
	}
	draft := draftRecipe(d, "the standard image busybox:1.36", "", draftTime)
	for _, want := range []string{"#   " + root + "/opt/vendor (", "#   " + root + "/opt/sealed ("} {
		if !strings.Contains(draft, want) {
			t.Errorf("draft lacks %q:\n%s", want, draft)
		}
	}
	if strings.Contains(draft, "Could not read the paths") {
		t.Errorf("draft says a partly read tree could not be read:\n%s", draft)
	}
}

func TestDraftSaysAFailedProbeCouldNotBeRead(t *testing.T) {
	apt, baseline := t.TempDir(), t.TempDir()
	writeFiles(t, baseline, map[string]string{"apt-manual": "bash\n", "apt-sources": ""})
	out := runDetection(t, apt, baseline, "echo 'E: dpkg status unreadable' >&2; exit 100")
	d, err := parseDetection(out, "MARK")
	if err != nil {
		t.Fatalf("parseDetection: %v\n%s", err, out)
	}
	draft := draftRecipe(d, "the standard image busybox:1.36", "", draftTime)
	if !strings.Contains(draft, "# Could not read the apt packages; none are listed.\n") || !strings.Contains(draft, "# Could not read the apt sources; none are listed.\n") || strings.Contains(draft, "apt-get") {
		t.Fatalf("draft after failed probes:\n%s", draft)
	}
}

func TestDraftEnvironmentNamesTheStandardImageItStartedFrom(t *testing.T) {
	t.Parallel()
	e := newTestEnv(t, nil)
	e.rt.execHandler = func(_ runtime.ID, argv []string) (int, string, error) {
		if slices.Contains(argv, draftDetectionScript) {
			if argv[0] != "/usr/bin/env" || slices.Contains(argv, "-l") || slices.Contains(argv, "-lc") {
				t.Errorf("detection argv = %q, want a plain sh under a fixed PATH", argv[:4])
			}
			return 0, framed(argv[len(argv)-1], "apt-manual", "bash\nexample-cli", "base-apt-manual", "bash", "trees", ""), nil
		}
		return 0, "", nil
	}
	draft := func(want ...string) {
		t.Helper()
		got, err := e.sched.DraftEnvironment(t.Context(), e.member.ID)
		if err != nil || !strings.Contains(got, "sudo apt-get install -y example-cli\n") {
			t.Fatalf("DraftEnvironment = %q, %v", got, err)
		}
		for _, w := range want {
			if !strings.Contains(got, w) {
				t.Fatalf("DraftEnvironment = %q, want it to hold %q", got, w)
			}
		}
	}
	draft("from the standard image busybox:1.36 (id-of-busybox:1.36).")

	saved, err := e.sched.SaveEnvironment(t.Context(), e.member.ID)
	if err != nil {
		t.Fatalf("SaveEnvironment: %v", err)
	}
	reopen := func() {
		t.Helper()
		if stopErr := e.sched.StopTerminal(t.Context(), e.member.ID); stopErr != nil {
			t.Fatalf("StopTerminal: %v", stopErr)
		}
		e.destroyStoppedTerminal(t)
	}
	reopen()
	draft("from the standard image busybox:1.36 (id-of-busybox:1.36).")

	e.rt.mu.Lock()
	e.rt.imageLabels[saved] = map[string]string{previousImageLabel: ""}
	e.rt.mu.Unlock()
	draft("from an unknown standard image")

	e.sched.mu.Lock()
	e.sched.unstartableImages[saved] = "value too large for defined data type"
	e.sched.mu.Unlock()
	reopen()
	draft("# Your saved image " + saved + " cannot start (value too large for defined data type), so this environment runs busybox:1.36, and this draft describes that one.\n")

	e.rt.mu.Lock()
	e.rt.execHandler = func(runtime.ID, []string) (int, string, error) { return 2, "", nil }
	e.rt.execStderr = "sh: \x1b]0;title\x07\x1b[2Kfailed\r"
	e.rt.mu.Unlock()
	_, err = e.sched.DraftEnvironment(t.Context(), e.member.ID)
	if err == nil || strings.ContainsAny(err.Error(), "\x1b\x07\r") || !strings.Contains(err.Error(), `\x1b]0;title\a\x1b[2Kfailed`) {
		t.Fatalf("DraftEnvironment after a failed detection = %v, want its stderr quoted", err)
	}
}
