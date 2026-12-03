package spike

import (
	"context"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"syscall"
	"time"

	"github.com/3xDevOps/cloudfield/internal/guest"
)

// usage is this process's CPU time and peak RSS.
func usage() (cpu time.Duration, maxRSSKiB int64) {
	var ru syscall.Rusage
	_ = syscall.Getrusage(syscall.RUSAGE_SELF, &ru)
	return time.Duration(ru.Utime.Nano() + ru.Stime.Nano()), ru.Maxrss
}

// b5Command: b5-launch-git <vm>, b5-git <vm> <base> <MiB>, b5-term <vm>
// <seconds>, b6-spawn <vm> <dir> <argv...>.
func (d *daemon) b5Command(ctx context.Context, w io.Writer, name string, rest []string) error {
	if len(rest) == 0 {
		return fmt.Errorf("%s <vm> ...", name)
	}
	vm := rest[0]
	switch name {
	case "b5-launch-git":
		start := time.Now()
		_, res, _, err := d.p.Do(ctx, vm, "create-git", callOpts{spec: vmSpec(vm, 2048, 2, false)})
		if err == nil && res.Status != StatusDone {
			err = fmt.Errorf("create-git: %s", res.Err)
		}
		if err != nil {
			return err
		}
		base := res.Note
		_, res, _, err = d.p.Do(ctx, vm, "boot", callOpts{})
		if err == nil && res.Status != StatusDone {
			err = fmt.Errorf("boot: %s", res.Err)
		}
		if err != nil {
			return err
		}
		printJSON(w, map[string]any{"vm": vm, "base": base, "ms": ms(time.Since(start))})
		return nil
	case "b5-git":
		if len(rest) < 3 {
			return fmt.Errorf("b5-git <vm> <base> <MiB>")
		}
		return d.b5Git(ctx, w, vm, rest[1], rest[2])
	case "b5-term":
		secs := 30
		if len(rest) > 1 {
			secs, _ = strconv.Atoi(rest[1])
		}
		return d.b5Term(ctx, w, vm, time.Duration(secs)*time.Second)
	case "b6-spawn":
		if len(rest) < 3 {
			return fmt.Errorf("b6-spawn <vm> <dir> <argv...>")
		}
		c, err := d.client(vm)
		if err != nil {
			return err
		}
		defer func() { _ = c.Close() }()
		start := time.Now()
		p, err := c.Spawn(ctx, guest.ProcessSpec{ID: "spawn-" + newID(), Argv: rest[2:], Env: benchEnv, Dir: rest[1], Lossless: true})
		spawned := time.Since(start)
		code := -1
		if err == nil {
			_ = p.CloseStdin(ctx)
			code, err = p.Wait(ctx)
		}
		printJSON(w, map[string]any{"vm": vm, "dir": rest[1], "argv": rest[2:], "spawn_ms": ms(spawned), "total_ms": ms(time.Since(start)), "exit": code, "error": errString(err)})
		return nil
	}
	return fmt.Errorf("unknown command %q", name)
}

// b5Git commits a change of the given size in the VM's checkout and fetches
// its objects across the link with the git service's Objects call, as the
// primary does for a snapshot, into a pack file on the primary's disk.
func (d *daemon) b5Git(ctx context.Context, w io.Writer, vm, base, mib string) error {
	c, err := d.client(vm)
	if err != nil {
		return err
	}
	defer func() { _ = c.Close() }()
	script := `cd /workspace && head -c ` + mib + `M /dev/urandom > big.bin && git add big.bin && git -c user.name=Spike -c user.email=spike@localhost commit -qm big && git rev-parse HEAD`
	p, err := c.Spawn(ctx, guest.ProcessSpec{ID: "commit-" + newID(), Argv: []string{"/bin/sh", "-c", script}, Env: append(benchEnv[:1:1], "HOME=/tmp"), User: "1000:1000", Dir: "/workspace", Lossless: true})
	if err != nil {
		return err
	}
	att := p.Attach(true)
	out, _ := io.ReadAll(io.MultiReader(att.Stdout()))
	_ = att.Close()
	if code, err := p.Wait(ctx); err != nil || code != 0 {
		return fmt.Errorf("commit exit %d: %v: %s", code, err, out)
	}
	path, err := d.p.Tunnel(vm)
	if err != nil {
		return err
	}
	g, err := guest.DialGit(path)
	if err != nil {
		return err
	}
	defer func() { _ = g.Close() }()
	head, err := g.Head(ctx, vm)
	if err != nil {
		return err
	}
	dir := filepath.Join(d.p.dir, "packs")
	if err = os.MkdirAll(dir, 0o700); err != nil {
		return err
	}
	file := filepath.Join(dir, vm+".pack")
	f, err := os.Create(file)
	if err != nil {
		return err
	}
	defer func() { _ = f.Close(); _ = os.Remove(file) }()
	cpu0, _ := usage()
	start := time.Now()
	if err = g.Objects(ctx, vm, []string{head}, []string{base}, f, 4<<30); err != nil {
		return err
	}
	took := time.Since(start)
	_ = f.Sync()
	cpu1, rss := usage()
	info, _ := f.Stat()
	// The server feeds the stream to git index-pack; time that apart.
	repo := filepath.Join(dir, "repo.git")
	if _, err := os.Stat(repo); err != nil {
		if out, err := exec.Command("git", "init", "--quiet", "--bare", repo).CombinedOutput(); err != nil {
			return fmt.Errorf("git init: %w: %s", err, out)
		}
	}
	idx := exec.Command("git", "--git-dir", repo, "index-pack", "--strict", file)
	istart := time.Now()
	iout, ierr := idx.CombinedOutput()
	var icpu float64
	if idx.ProcessState != nil {
		ru := idx.ProcessState.SysUsage().(*syscall.Rusage)
		icpu = float64(ru.Utime.Nano()+ru.Stime.Nano()) / 1e9
	}
	_ = os.Remove(strings.TrimSuffix(file, ".pack") + ".idx")
	printJSON(w, map[string]any{"vm": vm, "change_mib": mib, "head": strings.TrimSpace(head), "pack_bytes": info.Size(), "seconds": took.Seconds(),
		"mib_per_s": float64(info.Size()) / (1 << 20) / took.Seconds(), "primary_cpu_s": (cpu1 - cpu0).Seconds(), "primary_peak_rss_kib": rss,
		"index_pack_s": time.Since(istart).Seconds(), "index_pack_cpu_s": icpu, "index_pack_error": errString(ierr), "index_pack_out": strings.TrimSpace(string(iout))})
	return nil
}

// b5Term reads a lossy terminal printing as fast as it can for length, as
// the primary reads a busy session's terminal, and reports the bytes and
// this process's CPU time.
func (d *daemon) b5Term(ctx context.Context, w io.Writer, vm string, length time.Duration) error {
	c, err := d.client(vm)
	if err != nil {
		return err
	}
	defer func() { _ = c.Close() }()
	p, att, r, err := terminal(ctx, c, "exec yes", false, false)
	if err != nil {
		return err
	}
	cpu0, _ := usage()
	start := time.Now()
	done := time.AfterFunc(length, func() { _ = att.Close() })
	defer done.Stop()
	n, _ := io.Copy(io.Discard, r)
	took := time.Since(start)
	cpu1, rss := usage()
	_ = p.Signal(context.Background(), syscall.SIGKILL)
	printJSON(w, map[string]any{"vm": vm, "seconds": took.Seconds(), "bytes": n, "mib_per_s": float64(n) / (1 << 20) / took.Seconds(),
		"primary_cpu_s": (cpu1 - cpu0).Seconds(), "primary_peak_rss_kib": rss})
	return nil
}
