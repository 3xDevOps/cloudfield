package main

import (
	"bytes"
	"flag"
	"io"
	"log/slog"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"testing"

	"github.com/cloudfield-ai/cloudfield/internal/server"
	"github.com/cloudfield-ai/cloudfield/internal/serversetup"
)

func TestSessionSizesConfig(t *testing.T) {
	fs := flag.NewFlagSet("serve", flag.ContinueOnError)
	o := serveFlags(fs)
	if o.sessionSizes != "" {
		t.Fatal("expected sizes to be off by default")
	}
	if err := fs.Set("session-sizes", "mem-16,mem-32"); err != nil {
		t.Fatal(err)
	}
	for _, invalid := range []string{"mem-0", "mem-8,mem-8", "large"} {
		if err := fs.Set("session-sizes", invalid); err == nil || o.sessionSizes != "mem-16,mem-32" {
			t.Fatalf("setting %q left sizes %q, error %v", invalid, o.sessionSizes, err)
		}
	}
}

func TestApplyConfigFilePrecedence(t *testing.T) {
	path := filepath.Join(t.TempDir(), "server.conf")
	if err := serversetup.WriteConfig(path, map[string]string{"addr": ":2300", "min-free-disk": "9090", "durable-commits": "true"}); err != nil {
		t.Fatal(err)
	}
	fs := flag.NewFlagSet("serve", flag.ContinueOnError)
	o := serveFlags(fs)
	if *o.durableCommits {
		t.Fatal("durable-commits enabled by default")
	}
	if err := fs.Parse([]string{"-addr", ":2400"}); err != nil {
		t.Fatal(err)
	}
	_, from, err := applyConfigFile(fs, path, false)
	if err != nil {
		t.Fatal(err)
	}
	if *o.addr != ":2400" {
		t.Errorf("addr = %q, want the explicit flag to win", *o.addr)
	}
	if !*o.durableCommits {
		t.Fatal("durable-commits ignored in config file")
	}
	if *o.minFreeDisk != 9090 {
		t.Errorf("min-free-disk = %d, want the config file value 9090", *o.minFreeDisk)
	}
	if !strings.Contains(from, path) {
		t.Errorf("startup suffix = %q, want it to name %s", from, path)
	}
}

// The shipped unit passes --config with the default path, so a fresh
// install that has never written a config file must still start: serve
// treats that one path as optional.
func TestApplyConfigFileMissingOptionalPathIsSilent(t *testing.T) {
	fs := flag.NewFlagSet("serve", flag.ContinueOnError)
	o := serveFlags(fs)
	if err := fs.Parse(nil); err != nil {
		t.Fatal(err)
	}
	_, from, err := applyConfigFile(fs, filepath.Join(t.TempDir(), "absent.conf"), true)
	if err != nil {
		t.Fatalf("a missing config at the default path must not fail: %v", err)
	}
	if from != "" {
		t.Errorf("startup suffix = %q, want empty when no config applied", from)
	}
	if *o.addr != server.DefaultAddr {
		t.Errorf("addr = %q, want the flag default", *o.addr)
	}
}

func TestApplyConfigFileMissingRequiredPathFails(t *testing.T) {
	fs := flag.NewFlagSet("serve", flag.ContinueOnError)
	serveFlags(fs)
	if err := fs.Parse(nil); err != nil {
		t.Fatal(err)
	}
	_, _, err := applyConfigFile(fs, filepath.Join(t.TempDir(), "absent.conf"), false)
	if err == nil {
		t.Fatal("a config path the operator named that does not exist must be an error")
	}
}

func TestConfigSetValidatesKeyAgainstServeFlags(t *testing.T) {
	path := filepath.Join(t.TempDir(), "server.conf")
	var out bytes.Buffer
	err := configSet(&out, path, "min-free-disc", "9090")
	if err == nil {
		t.Fatal("want an error for an option that does not exist")
	}
	if !strings.Contains(err.Error(), "min-free-disc") || !strings.Contains(err.Error(), "min-free-disk") {
		t.Errorf("error = %v, want it to name the typo and list the real options", err)
	}
	if err := configSet(&out, path, "min-free-disk", "not-a-number"); err == nil {
		t.Fatal("want an error for a value the flag rejects")
	}
}

// An idle open session's sandbox goes after 48 hours unless the operator
// sets run-release-after, where 0 keeps every sandbox.
func TestRunReleaseAfterIsTwoDaysUntilSet(t *testing.T) {
	path := filepath.Join(t.TempDir(), "server.conf")
	var out bytes.Buffer
	if err := configSet(&out, path, "run-release-after", "0"); err != nil {
		t.Fatal(err)
	}
	if want := "run-release-after = 0 (was unset, meaning 48h0m0s)"; !strings.Contains(out.String(), want) {
		t.Errorf("config set printed %q, want %q", out.String(), want)
	}
	fs := flag.NewFlagSet("serve", flag.ContinueOnError)
	o := serveFlags(fs)
	if err := fs.Parse(nil); err != nil {
		t.Fatal(err)
	}
	if _, _, err := applyConfigFile(fs, path, false); err != nil || *o.runReleaseAfter != 0 {
		t.Fatalf("serve read run-release-after %v, %v; want the config's 0", *o.runReleaseAfter, err)
	}
}

// --config may follow the key and value, and a value such as -1 is never
// read as a flag.
func TestConfigSetTakesConfigAfterTheKey(t *testing.T) {
	path := filepath.Join(t.TempDir(), "server.conf")
	for _, args := range [][]string{
		{"set", "addr", ":2300", "--config", path},
		{"set", "min-free-disk", "-1", "--config", path},
		{"set", "--config", path, "run-pids", "7"},
	} {
		if err := configCmd(args); err != nil {
			t.Fatalf("config %v: %v", args, err)
		}
	}
	values, err := serversetup.Load(path)
	if err != nil {
		t.Fatal(err)
	}
	if values["addr"] != ":2300" || values["min-free-disk"] != "-1" || values["run-pids"] != "7" {
		t.Errorf("config holds %v, want addr :2300, min-free-disk -1 and run-pids 7", values)
	}
}

// Emptying edge-url first says what ends without the edge and how to come
// back, then writes; emptying it again says nothing more.
func TestConfigSetEdgeURLOffWarnsFirst(t *testing.T) {
	path := filepath.Join(t.TempDir(), "server.conf")
	if err := serversetup.WriteConfig(path, map[string]string{"edge-url": "https://edge.example.com"}); err != nil {
		t.Fatal(err)
	}
	set := func() string {
		t.Helper()
		r, w, err := os.Pipe()
		if err != nil {
			t.Fatal(err)
		}
		stdout := os.Stdout
		os.Stdout = w
		err = configCmd([]string{"set", "edge-url", "", "--config", path})
		os.Stdout = stdout
		_ = w.Close()
		if err != nil {
			t.Fatalf("config set edge-url \"\": %v", err)
		}
		var out bytes.Buffer
		if _, err = out.ReadFrom(r); err != nil {
			t.Fatal(err)
		}
		return out.String()
	}
	want := "without an edge nothing vouches for this server's devices, so their direct and tailnet access ends within 24 hours " +
		"of each one's last connection through the edge; tailnet logins and the server's console keep working\n" +
		"to come back, run:\n  cloudfield-server config set" + configFlag(path) + " edge-url https://edge.example.com\n  systemctl restart cloudfield-server\n" +
		path + ": edge-url =  (was https://edge.example.com)\napply it with:\n  systemctl restart cloudfield-server\n"
	if got := set(); got != want {
		t.Errorf("config set edge-url \"\" printed:\n%s\nwant:\n%s", got, want)
	}
	if got := set(); strings.Contains(got, "without an edge") {
		t.Errorf("config set edge-url \"\" with no edge printed:\n%s", got)
	}
}

// Turning VMs on names the step that installs what they need, against the
// same config file.
func TestConfigSetSessionRuntimeVMNamesVMInstall(t *testing.T) {
	path := filepath.Join(t.TempDir(), "server.conf")
	var out bytes.Buffer
	if err := configSet(&out, path, "session-runtime", "vm"); err != nil {
		t.Fatal(err)
	}
	if want := "apply it with:\n  cloudfield-server vm install --config " + path + " && systemctl restart cloudfield-server\n"; !strings.HasSuffix(out.String(), want) {
		t.Errorf("config set session-runtime vm printed:\n%s\nwant it to end with:\n%s", out.String(), want)
	}
}

func TestConfigSetPreservesOtherKeys(t *testing.T) {
	path := filepath.Join(t.TempDir(), "server.conf")
	if err := serversetup.WriteConfig(path, map[string]string{"addr": ":2300", "data-dir": "/srv/cloudfield"}); err != nil {
		t.Fatal(err)
	}
	var out bytes.Buffer
	if err := configSet(&out, path, "min-free-disk", "9090"); err != nil {
		t.Fatal(err)
	}
	values, err := serversetup.Load(path)
	if err != nil {
		t.Fatal(err)
	}
	want := map[string]string{"addr": ":2300", "data-dir": "/srv/cloudfield", "min-free-disk": "9090"}
	for k, v := range want {
		if values[k] != v {
			t.Errorf("%s = %q, want %q", k, values[k], v)
		}
	}
	if !strings.Contains(out.String(), serversetup.RestartCommand()) {
		t.Errorf("output = %q, want the restart reminder", out.String())
	}
}

func TestConfigShowMarksConfiguredOptions(t *testing.T) {
	path := filepath.Join(t.TempDir(), "server.conf")
	if err := serversetup.WriteConfig(path, map[string]string{"addr": ":2300"}); err != nil {
		t.Fatal(err)
	}
	var out bytes.Buffer
	if err := configShow(&out, path); err != nil {
		t.Fatal(err)
	}
	got := out.String()
	if !strings.Contains(got, path) {
		t.Errorf("output does not name the file:\n%s", got)
	}
	for _, want := range []string{"addr", ":2300", "config", "data-dir", "default"} {
		if !strings.Contains(got, want) {
			t.Errorf("output missing %q:\n%s", want, got)
		}
	}
}

func TestConfigShowWithNoFileSaysSo(t *testing.T) {
	var out bytes.Buffer
	if err := configShow(&out, filepath.Join(t.TempDir(), "absent.conf")); err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(out.String(), "no config file") {
		t.Errorf("output = %q, want it to say there is no config file", out.String())
	}
}

func TestBrowserImageConfigRoundTripAndPrecedence(t *testing.T) {
	t.Setenv("CLOUDFIELD_BROWSER_IMAGE", "registry.example/browser:environment")
	path := filepath.Join(t.TempDir(), "server.conf")
	const configured = "registry.example/browser@sha256:0123456789abcdef0123456789abcdef0123456789abcdef0123456789abcdef"
	var out bytes.Buffer
	if err := configSet(&out, path, "browser-image", configured); err != nil {
		t.Fatal(err)
	}
	for _, tc := range []struct {
		name   string
		config bool
		args   []string
		want   string
	}{
		{name: "environment", want: "registry.example/browser:environment"},
		{name: "persisted digest overrides environment", config: true, want: configured},
		{name: "flag overrides config", config: true, args: []string{"--browser-image", "registry.example/browser:explicit"}, want: "registry.example/browser:explicit"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			fs := flag.NewFlagSet("serve", flag.ContinueOnError)
			options := serveFlags(fs)
			if err := fs.Parse(tc.args); err != nil {
				t.Fatal(err)
			}
			if tc.config {
				if _, _, err := applyConfigFile(fs, path, false); err != nil {
					t.Fatal(err)
				}
			}
			if *options.browserImage != tc.want {
				t.Fatalf("browser image = %q, want %q", *options.browserImage, tc.want)
			}
		})
	}
}

func TestWriteAndReportWritesTheUnitAndConfig(t *testing.T) {
	dir := t.TempDir()
	unitPath := filepath.Join(dir, "cloudfield-server.service")
	configPath := filepath.Join(dir, "server.conf")
	var out bytes.Buffer
	if err := writeAndReport(&out, unitPath, configPath, map[string]string{"addr": ":2300"}, false); err != nil {
		t.Fatal(err)
	}
	got := out.String()
	for _, want := range []string{unitPath, configPath} {
		if !strings.Contains(got, want) {
			t.Errorf("output missing %q:\n%s", want, got)
		}
	}
	unit, err := os.ReadFile(unitPath)
	if err != nil {
		t.Fatal(err)
	}
	if string(unit) != serversetup.DefaultUnit() {
		t.Error("installed unit differs from DefaultUnit()")
	}
	values, err := serversetup.Load(configPath)
	if err != nil {
		t.Fatal(err)
	}
	if values["addr"] != ":2300" {
		t.Errorf("addr = %q, want :2300", values["addr"])
	}
}

func TestWriteAndReportSaysWhenItKeepsAConfig(t *testing.T) {
	dir := t.TempDir()
	configPath := filepath.Join(dir, "server.conf")
	if err := serversetup.WriteConfig(configPath, map[string]string{"addr": ":2300"}); err != nil {
		t.Fatal(err)
	}
	var out bytes.Buffer
	err := writeAndReport(&out, filepath.Join(dir, "cloudfield-server.service"), configPath,
		map[string]string{"addr": ":9999"}, false)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(out.String(), "--force") {
		t.Errorf("output must say why the config was kept:\n%s", out.String())
	}
}

// A config written for a server that kept sandboxes and checkouts after a
// session ended still starts this one, which says the two keys do nothing.
func TestTheRetentionKeysStartWithANote(t *testing.T) {
	path := filepath.Join(t.TempDir(), "server.conf")
	if err := os.WriteFile(path, []byte("checkout-ttl = 72h\nrun-container-ttl = -1s\naddr = :2300\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	fs := flag.NewFlagSet("serve", flag.ContinueOnError)
	o := serveFlags(fs)
	if err := fs.Parse(nil); err != nil {
		t.Fatal(err)
	}
	if _, _, err := applyConfigFile(fs, path, false); err != nil {
		t.Fatalf("serve refused the config: %v", err)
	}
	if *o.addr != ":2300" {
		t.Errorf("addr = %q, want the config's :2300", *o.addr)
	}
	var out bytes.Buffer
	if err := configShow(&out, path); err != nil {
		t.Fatal(err)
	}
	for _, key := range []string{"checkout-ttl", "run-container-ttl"} {
		if want := `note: "` + key + `" is no longer an option and is ignored`; !strings.Contains(out.String(), want) {
			t.Errorf("config show printed:\n%s\nwant %q", out.String(), want)
		}
	}
}

// A unit whose command line still passes the two retention options starts
// this server too: each form is ignored with the config file's notice, and
// the flags around it apply.
func TestTheRetentionFlagsStartWithANote(t *testing.T) {
	var logged bytes.Buffer
	defer slog.SetDefault(slog.Default())
	slog.SetDefault(slog.New(slog.NewTextHandler(&logged, nil)))
	path := filepath.Join(t.TempDir(), "server.conf")
	if err := os.WriteFile(path, []byte("checkout-ttl = 72h\nmin-free-disk = 9090\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	for _, args := range [][]string{
		{"--checkout-ttl", "72h", "--addr", ":2300", "--run-container-ttl", "-1s", "--tailnet-sign-in=false"},
		{"--checkout-ttl=72h", "--run-container-ttl=-1s", "--addr=:2300", "--tailnet-sign-in=false"},
	} {
		logged.Reset()
		fs := flag.NewFlagSet("serve", flag.ContinueOnError)
		o := serveFlags(fs)
		serversetup.IgnoreRetired(fs)
		if err := fs.Parse(args); err != nil {
			t.Fatalf("serve %q: %v", args, err)
		}
		if _, _, err := applyConfigFile(fs, path, false); err != nil {
			t.Fatalf("serve %q refused the config: %v", args, err)
		}
		if *o.addr != ":2300" || *o.tailnetSignIn || *o.minFreeDisk != 9090 || fs.NArg() != 0 {
			t.Errorf("serve %q: addr %q, tailnet-sign-in %v, min-free-disk %d, arguments left %q; want the other flags and the config applied",
				args, *o.addr, *o.tailnetSignIn, *o.minFreeDisk, fs.Args())
		}
		for _, want := range []string{
			`msg="serve: option no longer exists and is ignored" option=checkout-ttl`,
			`msg="serve: option no longer exists and is ignored" option=run-container-ttl`,
			`msg="config: option no longer exists and is ignored" option=checkout-ttl file=` + path,
		} {
			if !strings.Contains(logged.String(), want) {
				t.Errorf("serve %q logged:\n%s\nwant %q", args, logged.String(), want)
			}
		}
	}
}

// A v0.10.0 unit that passes the sign-in options starts this server, so its
// first start after an update gets as far as the trial that can roll it back.
// Requiring a key on the tailnet stays a no to tailnet sign-in.
func TestTheRetiredSignInFlagsStart(t *testing.T) {
	path := filepath.Join(t.TempDir(), "server.conf")
	if err := os.WriteFile(path, nil, 0o600); err != nil {
		t.Fatal(err)
	}
	for _, tc := range []struct {
		args   []string
		signIn bool
	}{
		{[]string{"--tailnet-auto-join", "--edge-access", "account", "--addr", ":2300"}, true},
		{[]string{"--tailnet-require-key", "--addr", ":2300"}, false},
		{[]string{"--tailnet-require-key=true", "--edge-access=approved-devices", "--addr=:2300"}, false},
		{[]string{"--tailnet-require-key=false", "--tailnet-auto-join=false", "--addr=:2300"}, true},
	} {
		fs := flag.NewFlagSet("serve", flag.ContinueOnError)
		o := serveFlags(fs)
		serversetup.IgnoreRetired(fs)
		if err := fs.Parse(tc.args); err != nil {
			t.Fatalf("serve %q: %v", tc.args, err)
		}
		if _, _, err := applyConfigFile(fs, path, true); err != nil {
			t.Fatalf("serve %q: %v", tc.args, err)
		}
		if *o.addr != ":2300" || *o.tailnetSignIn != tc.signIn || fs.NArg() != 0 {
			t.Errorf("serve %q: addr %q, tailnet-sign-in %v, arguments left %q; want tailnet-sign-in %v",
				tc.args, *o.addr, *o.tailnetSignIn, fs.Args(), tc.signIn)
		}
		// An update reads the unit's options, and its VM step takes them.
		o, _, rest, err := loadOptions("vm install", append([]string{"--config", path}, tc.args...), nil)
		if err != nil || *o.tailnetSignIn != tc.signIn || len(rest) != 0 {
			t.Errorf("vm install %q: %v, arguments left %q; want tailnet-sign-in %v", tc.args, err, rest, tc.signIn)
		}
	}
}

// install writes the flags it was given and nothing else, so options left
// alone keep tracking the binary's defaults across upgrades.
func TestInstallRecordsOnlyNamedOptions(t *testing.T) {
	fs := flag.NewFlagSet("install", flag.ContinueOnError)
	_ = fs.String("config", serversetup.DefaultConfigPath, "options file")
	_ = fs.String("unit", serversetup.UnitPath, "unit file")
	_ = fs.Bool("force", false, "overwrite")
	_ = fs.Bool("sysbox", true, "install Sysbox")
	serveFlags(fs)
	if err := fs.Parse([]string{"-sysbox=false", "-config", "/tmp/x.conf", "-addr", ":2300", "-tailnet-sign-in=false", "-browser-image", "registry.example/browser:v1"}); err != nil {
		t.Fatal(err)
	}
	values := installValues(fs)
	want := map[string]string{"addr": ":2300", "tailnet-sign-in": "false", "browser-image": "registry.example/browser:v1"}
	if len(values) != len(want) {
		t.Fatalf("values = %v, want only the named serve options %v", values, want)
	}
	for k, v := range want {
		if values[k] != v {
			t.Errorf("%s = %q, want %q", k, values[k], v)
		}
	}
}

// ServiceDefaults keys must be real serve options, or a fresh install would
// write a config file the server then refuses to start on.
func TestServiceDefaultsApplyToRealServeFlags(t *testing.T) {
	fs := flag.NewFlagSet("serve", flag.ContinueOnError)
	o := serveFlags(fs)
	if err := fs.Parse(nil); err != nil {
		t.Fatal(err)
	}
	retired, err := serversetup.Apply(fs, serversetup.ServiceDefaults())
	if err != nil {
		t.Fatalf("ServiceDefaults is not accepted by serve: %v", err)
	}
	if len(retired) != 0 {
		t.Errorf("ServiceDefaults seeds retired options %v", retired)
	}
	if *o.addr != ":2222" || *o.dataDir != "/var/lib/cloudfield" {
		t.Errorf("addr=%q data-dir=%q, want the packaged unit's values", *o.addr, *o.dataDir)
	}
}

// fakeEditor writes a script that appends body to the file it is handed,
// and returns an EDITOR value that invokes it WITH AN ARGUMENT. Editors are
// routinely configured that way ("code --wait", "emacs -nw"), which only
// works if EDITOR is split into words rather than treated as one filename.
func fakeEditor(t *testing.T, body string) string {
	t.Helper()
	script := filepath.Join(t.TempDir(), "editor.sh")
	// $1 because the wrapper is invoked as "editor.sh --wait <path>".
	content := "#!/bin/sh\nprintf '%s\\n' " + body + " > \"$2\"\n"
	if err := os.WriteFile(script, []byte(content), 0o755); err != nil {
		t.Fatal(err)
	}
	return script + " --wait"
}

func TestConfigEditRunsAnEditorCarryingArguments(t *testing.T) {
	path := filepath.Join(t.TempDir(), "server.conf")
	t.Setenv("EDITOR", fakeEditor(t, "'addr = :2401'"))
	var out bytes.Buffer
	if err := configEdit(&out, path); err != nil {
		t.Fatalf("configEdit: %v", err)
	}
	values, err := serversetup.Load(path)
	if err != nil {
		t.Fatal(err)
	}
	if values["addr"] != ":2401" {
		t.Errorf("addr = %q, want the value the editor wrote", values["addr"])
	}
}

// A crashed or cancelled editor must surface, not be mistaken for success.
func TestConfigEditReportsAFailingEditor(t *testing.T) {
	path := filepath.Join(t.TempDir(), "server.conf")
	t.Setenv("EDITOR", "false")
	var out bytes.Buffer
	if err := configEdit(&out, path); err == nil {
		t.Fatal("configEdit ignored a nonzero editor exit")
	}
}

// The post-edit reparse is what stops a typo reaching the next restart.
func TestConfigEditRejectsAnEditThatBreaksTheFile(t *testing.T) {
	path := filepath.Join(t.TempDir(), "server.conf")
	t.Setenv("EDITOR", fakeEditor(t, "'min-free-disc = 9'"))
	var out bytes.Buffer
	err := configEdit(&out, path)
	if err == nil || !strings.Contains(err.Error(), "min-free-disc") {
		t.Fatalf("err = %v, want it to name the unknown key", err)
	}
}

func TestServeFlagsReadCloudfieldVariables(t *testing.T) {
	t.Setenv("CLOUDFIELD_BROWSER_IMAGE", "example/browser:1")
	t.Setenv("CLOUDFIELD_AGENT_DEFINITIONS", `{"example":{}}`)
	o := serveFlags(flag.NewFlagSet("serve", flag.ContinueOnError))
	if *o.browserImage != "example/browser:1" || *o.agentDefinitions != `{"example":{}}` {
		t.Errorf("browser %q, definitions %q", *o.browserImage, *o.agentDefinitions)
	}
}

// TestAssistantCarryAnswersOptionDefaultsOff: carried answers start off,
// and the flag and the config-file key both turn them on.
func TestAssistantCarryAnswersOptionDefaultsOff(t *testing.T) {
	fs := flag.NewFlagSet("serve", flag.ContinueOnError)
	o := serveFlags(fs)
	if err := fs.Parse(nil); err != nil {
		t.Fatal(err)
	}
	if *o.assistantCarry {
		t.Fatal("assistant-carry-answers defaults on")
	}
	path := filepath.Join(t.TempDir(), "server.conf")
	if err := serversetup.WriteConfig(path, map[string]string{"assistant-carry-answers": "true"}); err != nil {
		t.Fatal(err)
	}
	fs = flag.NewFlagSet("serve", flag.ContinueOnError)
	o = serveFlags(fs)
	if err := fs.Parse(nil); err != nil {
		t.Fatal(err)
	}
	if _, _, err := applyConfigFile(fs, path, false); err != nil {
		t.Fatal(err)
	}
	if !*o.assistantCarry {
		t.Fatal("assistant-carry-answers from the config file is off")
	}
}

func TestResourceMapOptionDefaultsOff(t *testing.T) {
	fs := flag.NewFlagSet("serve", flag.ContinueOnError)
	o := serveFlags(fs)
	if *o.resourceMap {
		t.Fatal("resource-map defaults on")
	}
	path := filepath.Join(t.TempDir(), "server.conf")
	if err := serversetup.WriteConfig(path, map[string]string{"resource-map": "true"}); err != nil {
		t.Fatal(err)
	}
	if _, _, err := applyConfigFile(fs, path, false); err != nil {
		t.Fatal(err)
	}
	if !*o.resourceMap {
		t.Fatal("resource-map from the config file is off")
	}
}

// A server that ran without a config file before sessions defaulted to VMs
// stays on Docker; a new one, and one already on VMs, does not.
func TestAServerWithoutAConfigFileKeepsItsRuntime(t *testing.T) {
	absent := filepath.Join(t.TempDir(), "absent.conf")
	for name, tc := range map[string]struct {
		files []string
		args  []string
		want  string
	}{
		"new":                  {nil, nil, "vm"},
		"older":                {[]string{"cloudfield.db"}, nil, "docker"},
		"already on VMs":       {[]string{"cloudfield.db", "vm/images/tags.json"}, nil, "vm"},
		"older, asked for VMs": {[]string{"cloudfield.db"}, []string{"-session-runtime", "vm"}, "vm"},
	} {
		t.Run(name, func(t *testing.T) {
			dataDir := t.TempDir()
			for _, file := range tc.files {
				path := filepath.Join(dataDir, file)
				if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
					t.Fatal(err)
				}
				if err := os.WriteFile(path, nil, 0o600); err != nil {
					t.Fatal(err)
				}
			}
			fs := flag.NewFlagSet("serve", flag.ContinueOnError)
			o := serveFlags(fs)
			if err := fs.Parse(append([]string{"-data-dir", dataDir}, tc.args...)); err != nil {
				t.Fatal(err)
			}
			if _, _, err := applyConfigFile(fs, absent, true); err != nil {
				t.Fatal(err)
			}
			if *o.sessionRuntime != tc.want {
				t.Errorf("session-runtime = %s, want %s", *o.sessionRuntime, tc.want)
			}
		})
	}
}

// The first write of a config file on such a server records Docker, and no
// install moves it: the file is what every later start reads.
func TestAnOlderServerWithoutAConfigFileKeepsDockerWhenOneIsWritten(t *testing.T) {
	root := t.TempDir()
	hostRoot = root
	t.Cleanup(func() { hostRoot = "/" })
	dataDir := filepath.Join(root, server.DefaultDataDir)
	if err := os.MkdirAll(dataDir, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dataDir, "cloudfield.db"), nil, 0o600); err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(root, "server.conf")

	var shown bytes.Buffer
	if err := configShow(&shown, path); err != nil {
		t.Fatal(err)
	}
	if !regexp.MustCompile(`(?m)^session-runtime +docker +default$`).MatchString(shown.String()) {
		t.Errorf("config show without a file:\n%s\nwant session-runtime docker", shown.String())
	}
	options, _, err := installedOptions(path, nil, false)
	if err != nil || options.Lookup("session-runtime").Value.String() != "docker" {
		t.Errorf("install would write %v, %v; want docker", options.Lookup("session-runtime").Value, err)
	}
	values := map[string]string{}
	if err = keepOlderRuntime(path, values, false); err != nil || values["session-runtime"] != "docker" {
		t.Errorf("install keeps %v, %v; want docker", values, err)
	}
	if err = keepOlderRuntime(path, map[string]string{"session-runtime": "vm"}, false); err == nil || !strings.Contains(err.Error(), "runs sessions in containers") {
		t.Errorf("install for VMs = %v, want a refusal", err)
	}

	if err = configSet(io.Discard, path, "addr", ":2300"); err != nil {
		t.Fatal(err)
	}
	written, err := serversetup.Load(path)
	if err != nil || written["session-runtime"] != "docker" || written["addr"] != ":2300" {
		t.Errorf("config set addr wrote %v, %v; want the runtime recorded as docker", written, err)
	}
	if err = configSet(io.Discard, path, "session-runtime", "vm"); err != nil {
		t.Fatal(err)
	}
	if written, err = serversetup.Load(path); err != nil || written["session-runtime"] != "vm" {
		t.Errorf("config set session-runtime vm wrote %v, %v", written, err)
	}
}
