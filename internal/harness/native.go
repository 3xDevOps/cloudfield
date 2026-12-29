package harness

import (
	"fmt"
	"path"
	"slices"

	"github.com/cloudfield-ai/cloudfield/internal/coordhooks"
	"github.com/cloudfield-ai/cloudfield/internal/coordtransport"
)

// NativeLaunch is one run's server-owned native mailbox integration. It is
// separate from lifecycle status reporting and never changes persistent config.
type NativeLaunch struct {
	Files    map[string][]byte
	Args     []string
	Env      map[string]string
	Wrapper  []string
	Reporter Reporter
	// DiscoveryFiles maps native package IDs to flat staged entrypoint files.
	// The scheduler gives each package a run-unique, read-only discovery path.
	DiscoveryFiles map[string]string
	ReplacesStatus bool
	// IdleWake is Capabilities.IdleWake for a launch that loaded the
	// integration, that attached the terminal to the agent's app-server, or
	// whose wake is typed (Capabilities.TypedWake).
	IdleWake bool
}

// Command preserves the original argument boundaries, including prompts that
// contain shell syntax. The OpenCode V2 wrapper additionally requests a private
// server with --standalone before exec, keeping its lifetime within this run.
func (n NativeLaunch) Command(argv []string) []string {
	argv = append(argv, n.Args...)
	if len(n.Wrapper) == 0 {
		return argv
	}
	return append(slices.Clone(n.Wrapper), argv...)
}

// PrepareNativeLaunch is called only for coordinated Standard runs. The
// registry capability, not the profile name alone, authorizes loading.
// Every launch that loads managed files or arguments also gets the
// CLOUDFIELD_MANAGED_HOOKS marker.
func (p Profile) PrepareNativeLaunch(dir string, argv []string, env map[string]string) (NativeLaunch, error) {
	native, err := p.nativeLaunch(dir, argv, env)
	native.IdleWake = p.Capabilities.TypedWake
	if err != nil || len(native.Files) == 0 && len(native.Args) == 0 {
		return native, err
	}
	if native.Env == nil {
		native.Env = make(map[string]string)
	}
	native.Env[coordtransport.ManagedHooksEnv] = "1"
	native.IdleWake = p.Capabilities.IdleWake
	return native, nil
}

func (p Profile) nativeLaunch(dir string, argv []string, env map[string]string) (NativeLaunch, error) {
	if p.Capabilities.Hooks != HooksManaged || dir == "" || len(argv) == 0 {
		return NativeLaunch{}, nil
	}
	switch p.Name {
	case "omp", "pi":
		for _, arg := range argv[1:] {
			if arg == "--" {
				break
			}
			if arg == "--no-extensions" || arg == "-ne" {
				return NativeLaunch{}, nil
			}
		}
		body, err := coordhooks.Files.ReadFile(p.Name + ".ts")
		if err != nil {
			return NativeLaunch{}, fmt.Errorf("read %s native coordination asset: %w", p.Name, err)
		}
		extension := path.Join(dir, "cloudfield.ts")
		if p.Name == "omp" {
			// OMP's explicit-file path bypasses disabledExtensions, whereas
			// its directory loader filters extension-module:cloudfield normally.
			extension = dir
		}
		return NativeLaunch{
			Files: map[string][]byte{"cloudfield.ts": body},
			Args:  []string{"-e", extension},
			Env:   map[string]string{coordtransport.ManagedNativeWakeEnv: path.Join(dir, "cloudfield.ts")},
		}, nil
	case "claude":
		return claudeNativeLaunch(dir)
	case "copilot":
		hooks, err := coordhooks.Files.ReadFile("copilot.json")
		if err != nil {
			return NativeLaunch{}, fmt.Errorf("read copilot native coordination asset: %w", err)
		}
		return NativeLaunch{
			Files: map[string][]byte{
				"plugin.json":        []byte(`{"name":"cloudfield-inbox","hooks":"copilot-hooks.json"}` + "\n"),
				"copilot-hooks.json": hooks,
			},
			Args: []string{"--plugin-dir", dir},
		}, nil
	case "opencode":
		return prepareOpenCodeNativeLaunch(dir, env)
	default:
		return NativeLaunch{}, nil
	}
}
