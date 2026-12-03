package spike

import (
	"context"
	"flag"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"time"

	"github.com/3xDevOps/cloudfield/internal/guest"
	"github.com/3xDevOps/cloudfield/internal/runtime"
	"github.com/3xDevOps/cloudfield/internal/runtime/vm"
)

// refreshLocalMain is B6 Refresh's control, "Local, as today": the engine in
// this process on one machine, no link, and the home served by the VM's own
// monitor (the engine's home share, as main serves a member home). For each
// writer mode, one VM with two writers, and two VMs whose homes are the same
// host directory with one writer each, as b6-refresh.sh does across the
// link, without the cut (there is no link to cut).
func refreshLocalMain(args []string) error {
	fs := flag.NewFlagSet("refresh-local", flag.ExitOnError)
	dir := fs.String("dir", "/var/lib/aether/spike-local", "data directory; VMs go under <dir>/vm")
	kernel := fs.String("kernel", "", "guest kernel")
	server := fs.String("server", "", "aether-server built from this tree")
	writer := fs.String("writer", "/var/lib/aether/spike-bin/spike-writer", "the stand-in writer")
	modes := fs.String("modes", "claude,codex,opencode", "writer modes")
	n := fs.Int("n", 300, "updates per writer")
	_ = fs.Parse(args)
	eng, err := vm.NewSpike(*dir, *kernel, *server)
	if err != nil {
		return err
	}
	m := localMachine{eng, installStepCapture()}
	ctx := context.Background()
	for _, mode := range strings.Split(*modes, ",") {
		for _, two := range []bool{false, true} {
			if err := refreshCase(ctx, m, *dir, *writer, mode, two, *n); err != nil {
				fmt.Printf("error: %v\n", err)
			}
		}
	}
	return nil
}

func refreshCase(ctx context.Context, m localMachine, dir, writer, mode string, two bool, n int) error {
	ts := time.Now().Unix()
	name := "one-vm"
	keys := []string{fmt.Sprintf("b6l-%s-a-%d", mode, ts)}
	if two {
		name = "two-vm"
		keys = append(keys, fmt.Sprintf("b6l-%s-b-%d", mode, ts))
	}
	fmt.Printf("=== %s %s, %d each, home served locally\n", mode, name, n)
	home := filepath.Join(dir, "homes", fmt.Sprintf("%s-%d", mode, ts))
	if err := os.MkdirAll(filepath.Join(home, "login"), 0o755); err != nil {
		return err
	}
	defer func() { _ = os.RemoveAll(home) }()
	if out, err := exec.Command("cp", writer, filepath.Join(home, "spike-writer")).CombinedOutput(); err != nil {
		return fmt.Errorf("cp: %w: %s", err, out)
	}
	var clients []*guest.Client
	defer func() {
		for _, c := range clients {
			_ = c.Close()
		}
		for _, k := range keys {
			_, _, _ = m.op(ctx, k, "destroy", nil)
		}
	}()
	for _, k := range keys {
		spec := benchSpec(k)
		spec.Mounts = []runtime.Mount{{HostPath: home, ContainerPath: "/root"}}
		if _, _, err := m.op(ctx, k, "create", spec); err != nil {
			return err
		}
		if _, _, err := m.op(ctx, k, "boot", nil); err != nil {
			return err
		}
		c, err := guest.Dial(m.eng.VsockPath(k))
		if err != nil {
			return err
		}
		clients = append(clients, c)
	}
	start := func(c *guest.Client, id string) error {
		script := fmt.Sprintf("setsid nohup /root/spike-writer -mode %[1]s -file /root/login/auth.json -id %[2]s -n %[3]d >/tmp/w-%[2]s.out 2>&1 </dev/null & "+
			"setsid nohup /root/spike-writer -mode %[1]s -file /root/login/auth.json -id r%[2]s -read 25s >/tmp/r-%[2]s.out 2>&1 </dev/null & echo started %[2]s", mode, id, n)
		out, _, err := runScript(ctx, c, script)
		fmt.Print(string(out))
		return err
	}
	cb := clients[len(clients)-1]
	if err := start(clients[0], "A"); err != nil {
		return err
	}
	if err := start(cb, "B"); err != nil {
		return err
	}
	wait := func(c *guest.Client, file string) {
		for range 90 {
			out, _, _ := runScript(ctx, c, "cat "+file+" 2>/dev/null")
			if s := strings.TrimSpace(string(out)); strings.HasPrefix(s, "{") {
				fmt.Println(s)
				return
			}
			time.Sleep(2 * time.Second)
		}
		fmt.Printf("no result in %s after 180 s\n", file)
	}
	wait(clients[0], "/tmp/w-A.out")
	wait(cb, "/tmp/w-B.out")
	wait(clients[0], "/tmp/r-A.out")
	wait(cb, "/tmp/r-B.out")
	final, _ := os.ReadFile(filepath.Join(home, "login", "auth.json"))
	entries, _ := os.ReadDir(filepath.Join(home, "login"))
	var names []string
	for _, e := range entries {
		names = append(names, e.Name())
	}
	fmt.Printf("final on the host: %s %s\n", final, strings.Join(names, " "))
	return nil
}
