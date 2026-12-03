package scheduler

import (
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/3xDevOps/cloudfield/internal/runtime"
)

const detectedSources = `@@ apt-source ubuntu.sources
Types: deb
URIs: http://archive.ubuntu.com/ubuntu/
Suites: noble
Components: main
Signed-By: /usr/share/keyrings/ubuntu-archive-keyring.gpg

@@ apt-source example.list
# from the vendor's instructions
deb [arch=amd64 signed-by=/etc/apt/keyrings/example.gpg] https://packages.example.com/apt stable main

@@ apt-source inline.sources
Types: deb
URIs: https://repo.example.org/deb
Suites: stable
Components: main
Signed-By:
 -----BEGIN PGP PUBLIC KEY BLOCK-----
 .
 mQINBGTESTONLY
 -----END PGP PUBLIC KEY BLOCK-----

`

const detectedNPM = `@@ npm
/home/test/.local/lib
/home/test/.local/lib/node_modules/@agentclientprotocol/claude-agent-acp
/home/test/.local/lib/node_modules/@openai/codex
/home/test/.local/lib/node_modules/typescript
@@ npm-image
/usr/local/share/fnm/node-versions/v24.20.0/installation/lib
/usr/local/share/fnm/node-versions/v24.20.0/installation/lib/node_modules/corepack
/usr/local/share/fnm/node-versions/v24.20.0/installation/lib/node_modules/npm
/usr/local/share/fnm/node-versions/v24.20.0/installation/lib/node_modules/@example/cli
/usr/local/share/fnm/node-versions/v24.20.0/installation/lib/node_modules/typescript
`

var draftTime = time.Date(2026, 12, 3, 10, 0, 0, 0, time.UTC)

func TestDraftRecipeWithTheStandardImagesBaseline(t *testing.T) {
	detected := "@@ apt-manual\nbash\ncurl\nexample-cli\njq\npostgresql-client\n" +
		"@@ base-apt-manual\nbash\ncurl\njq\n" +
		"@@ base-apt-sources\nubuntu.sources\n" +
		detectedSources + detectedNPM +
		"@@ trees\n0\t/opt/aether\n12\t/opt/aether/aether-server\n285000\t/usr/local/vendor-cli\n120000\t/usr/local/vendor-cli/v2\n0\t/usr/local/bin/aether-internal\n0\t/usr/local/bin/vendor\n"
	got := draftRecipe(detected, "ghcr.io/3xdevops/aether-standard:v0.11.0 (sha256:0123)", draftTime)
	want := `#!/bin/sh
set -e
# Drafted by Cloudfield on 2026-12-03 10:00 UTC from the standard image ghcr.io/3xdevops/aether-standard:v0.11.0 (sha256:0123).
# It holds only what Cloudfield detected: anything installed another way is missing.

# apt sources the standard image does not have.
# /etc/apt/sources.list.d/example.list
#   deb [arch=amd64 signed-by=/etc/apt/keyrings/example.gpg] https://packages.example.com/apt stable main
# TODO: fetch the signing key /etc/apt/keyrings/example.gpg with the vendor's documented command.
printf '%s\n' 'deb [arch=amd64 signed-by=/etc/apt/keyrings/example.gpg] https://packages.example.com/apt stable main' | sudo tee /etc/apt/sources.list.d/example.list >/dev/null
# /etc/apt/sources.list.d/inline.sources
#   Types: deb
#   URIs: https://repo.example.org/deb
#   Suites: stable
#   Components: main
# TODO: fetch the signing key this source needs with the vendor's documented command.
printf '%s\n' 'Types: deb' 'URIs: https://repo.example.org/deb' 'Suites: stable' 'Components: main' | sudo tee /etc/apt/sources.list.d/inline.sources >/dev/null

sudo apt-get update
sudo apt-get install -y example-cli postgresql-client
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

func TestDraftEnvironmentNamesTheStandardImageItStartedFrom(t *testing.T) {
	t.Parallel()
	e := newTestEnv(t, nil)
	e.rt.execHandler = func(_ runtime.ID, argv []string) (int, string, error) {
		if slices.Contains(argv, draftDetectionScript) {
			return 0, "@@ apt-manual\nbash\nexample-cli\n@@ base-apt-manual\nbash\n@@ base-apt-sources\n@@ trees\n", nil
		}
		return 0, "", nil
	}
	draft := func(want string) {
		t.Helper()
		got, err := e.sched.DraftEnvironment(t.Context(), e.member.ID)
		if err != nil || !strings.Contains(got, want) || !strings.Contains(got, "sudo apt-get install -y example-cli\n") {
			t.Fatalf("DraftEnvironment = %q, %v, want it to name %q", got, err, want)
		}
	}
	draft("from the standard image busybox:1.36 (id-of-busybox:1.36).")

	saved, err := e.sched.SaveEnvironment(t.Context(), e.member.ID)
	if err != nil {
		t.Fatalf("SaveEnvironment: %v", err)
	}
	if err = e.sched.StopTerminal(t.Context(), e.member.ID); err != nil {
		t.Fatalf("StopTerminal: %v", err)
	}
	e.destroyStoppedTerminal(t)
	draft("from the standard image busybox:1.36 (id-of-busybox:1.36).")

	e.rt.mu.Lock()
	e.rt.imageLabels[saved] = map[string]string{previousImageLabel: ""}
	e.rt.mu.Unlock()
	draft("from an unknown standard image")
}

func TestDraftRecipeWithoutABaselineListsNoPackagesOrTrees(t *testing.T) {
	detected := "@@ apt-manual\nbash\ncurl\nexample-cli\n@@ base-apt-manual\n@@ base-apt-sources\n" + detectedSources + detectedNPM
	got := draftRecipe(detected, "", draftTime)
	for _, want := range []string{
		"#!/bin/sh\nset -e\n",
		"from an unknown standard image",
		"anything installed another way is missing",
		"apt sources found here. The standard image lists none of its own",
		"# /etc/apt/sources.list.d/ubuntu.sources\n",
		"#   deb [arch=amd64 signed-by=/etc/apt/keyrings/example.gpg]",
		"# apt packages: unknown.",
		"\nnpm install -g typescript\n",
		"\nsudo npm install -g @example/cli\n",
		"# Files under /usr/local and /opt that no apt package owns: not determined",
	} {
		if !strings.Contains(got, want) {
			t.Errorf("draft lacks %q:\n%s", want, got)
		}
	}
	for _, refused := range []string{"apt-get", "example-cli", "sudo tee", "PGP", "TESTONLY"} {
		if strings.Contains(got, refused) {
			t.Errorf("draft without a baseline holds %q:\n%s", refused, got)
		}
	}
}
