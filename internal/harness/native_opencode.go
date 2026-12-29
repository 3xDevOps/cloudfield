package harness

import (
	"encoding/json"
	"fmt"
	"path"
	"strings"

	"github.com/cloudfield-ai/cloudfield/internal/agentstatus"
	"github.com/cloudfield-ai/cloudfield/internal/coordhooks"
	"github.com/cloudfield-ai/cloudfield/internal/jsonc"
)

const openCodeNativeLauncherName = "opencode-native-launch.sh"

// V1 discovers project plugins only up to the worktree root; V2 discovers
// ancestor directories through /. These V2 packages therefore participate in
// native discovery before user plugin enablement/removal directives, instead
// of overriding those directives with a highest-priority inline declaration.
const OpenCodeNativeDiscoveryRoot = "/.opencode/plugins"

const openCodeNativeLauncher = `#!/bin/sh
set -eu
coord_dir=$1
shift
version=$("$1" --version)
# OpenCode 1 prints 1.19.6; OpenCode 2 prints opencode v2.4.5.
number=${version##* }
case "${number#v}" in
  1.*)
    OPENCODE_CONFIG_CONTENT=$(cat "$coord_dir/opencode-native-v1.json")
    export OPENCODE_CONFIG_CONTENT
    ;;
  2.*)
    # Own this session's server; never reuse the member home's detached service.
    # Until the configured model is listed, the terminal starts a session on
    # the first model it lists, of any provider; a session it resumes keeps
    # its own model.
    resume=
    for arg do
      case $arg in
        --session | --session=* | -s | --continue | -c) resume=--resume ;;
      esac
    done
    status=0
    config=$(cloudfield-internal hook opencode-config $resume) || status=$?
    case $status in
      0) ;;
      3)
        printf 'OpenCode has no default model: set ` + "`model`" + ` in ` + "`~/.config/opencode/opencode.json`" + ` or choose one in Cloudfield\n' >&2
        exit 64
        ;;
      *) exit 64 ;;
    esac
    OPENCODE_CONFIG_CONTENT=$config
    export OPENCODE_CONFIG_CONTENT
    # The terminal client refuses --model; the model is in the config instead.
    executable=$1
    shift
    skip=
    for arg do
      shift
      if [ -n "$skip" ]; then
        skip=
        continue
      fi
      case $arg in
        --model) skip=1 ;;
        --model=*) ;;
        *) set -- "$@" "$arg" ;;
      esac
    done
    set -- "$executable" --standalone "$@"
    ;;
  *)
    printf 'Cloudfield: managed OpenCode coordination supports major versions 1 and 2; found %s. Use a custom harness definition for another major version.\n' "$version" >&2
    exit 64
    ;;
esac
exec "$@"
`

func prepareOpenCodeNativeLaunch(dir string, env map[string]string) (NativeLaunch, error) {
	// Do not introduce another route around the member's native plugin opt-out.
	if value := env["OPENCODE_PURE"]; value == "1" || strings.EqualFold(value, "true") {
		return NativeLaunch{ReplacesStatus: true}, nil
	}
	config := make(map[string]json.RawMessage)
	if input := env["OPENCODE_CONFIG_CONTENT"]; input != "" {
		if err := json.Unmarshal(jsonc.Normalize([]byte(input)), &config); err != nil || config == nil {
			return NativeLaunch{}, fmt.Errorf("managed OpenCode coordination requires a JSON or JSONC object in OPENCODE_CONFIG_CONTENT")
		}
	}
	// Keep user entries and every unrelated field. Native OpenCode merges this
	// overlay with its own files; Cloudfield never edits any of those files.
	for key, files := range map[string][]string{
		"plugin":       {"file://" + path.Join(dir, agentstatus.OpenCodePluginName), "file://" + path.Join(dir, "opencode-v1.js")},
		"instructions": {path.Join(dir, InstructionsFileName)},
	} {
		var entries []json.RawMessage
		if input, ok := config[key]; ok {
			if err := json.Unmarshal(input, &entries); err != nil || entries == nil {
				return NativeLaunch{}, fmt.Errorf("managed OpenCode coordination requires a %s array in OPENCODE_CONFIG_CONTENT", key)
			}
		}
		for _, file := range files {
			encoded, err := json.Marshal(file)
			if err != nil {
				return NativeLaunch{}, err
			}
			entries = append(entries, encoded)
		}
		encoded, err := json.Marshal(entries)
		if err != nil {
			return NativeLaunch{}, err
		}
		config[key] = encoded
	}
	configBytes, err := json.Marshal(config)
	if err != nil {
		return NativeLaunch{}, err
	}
	files := map[string][]byte{
		openCodeNativeLauncherName:       []byte(openCodeNativeLauncher),
		"opencode-native-v1.json":        configBytes,
		agentstatus.OpenCodePluginName:   agentstatus.OpenCodePlugin,
		agentstatus.OpenCodeV2PluginName: agentstatus.OpenCodeV2Plugin,
	}
	for _, name := range []string{"opencode-v1.js", "opencode-v2.js"} {
		body, err := coordhooks.Files.ReadFile(name)
		if err != nil {
			return NativeLaunch{}, fmt.Errorf("read %s native coordination asset: %w", name, err)
		}
		files[name] = body
	}
	return NativeLaunch{
		Files:          files,
		Wrapper:        []string{"/bin/sh", path.Join(dir, openCodeNativeLauncherName), dir},
		ReplacesStatus: true,
		Reporter:       ReporterFull,
		DiscoveryFiles: map[string]string{
			"cloudfield-mailbox": "opencode-v2.js",
			"cloudfield-status":  agentstatus.OpenCodeV2PluginName,
		},
	}, nil
}
