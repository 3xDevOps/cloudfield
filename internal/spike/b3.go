package spike

import (
	"context"
	"encoding/json"
	"flag"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"time"

	"github.com/3xDevOps/cloudfield/internal/guest"
)

// B3Run is one cut or kill at one point of one operation.
type B3Run struct {
	Op      string  `json:"op"`
	Mode    string  `json:"mode"` // cut, kill
	PointMS float64 `json:"point_ms"`
	VM      string  `json:"vm"`
	// What the host's journal said, through the call's answers: each send
	// of the same call and what came back.
	Attempts []Attempt `json:"attempts"`
	// What the primary did after: its judgement and calls.
	Recovery []string `json:"recovery"`
	// The end state and the checks.
	Final    *VMInfo  `json:"final,omitempty"`
	VMsSeen  int      `json:"vms_with_this_key"`
	Checks   []string `json:"checks"`
	Pass     bool     `json:"pass"`
	Problems []string `json:"problems,omitempty"`
	TookMS   float64  `json:"took_ms"`
}

// b3 is `ctl b3 -op boot|create|save|restore -mode cut|kill -points a,b,..`.
// Points are fractions of a clean run's host time of the operation,
// measured first on its own VM.
func (d *daemon) b3(ctx context.Context, w io.Writer, args []string) error {
	fs := flag.NewFlagSet("b3", flag.ContinueOnError)
	fs.SetOutput(w)
	op := fs.String("op", "boot", "create, boot, save, restore")
	mode := fs.String("mode", "cut", "cut, kill")
	points := fs.String("points", "0.02,0.2,0.4,0.6,0.8,0.98", "fractions of the clean operation's host time")
	cutFor := fs.Duration("cut-for", 3*time.Second, "how long a cut lasts")
	if err := fs.Parse(args); err != nil {
		return err
	}
	out, err := os.OpenFile(filepath.Join(d.out, "b3.jsonl"), os.O_CREATE|os.O_WRONLY|os.O_APPEND, 0o644)
	if err != nil {
		return err
	}
	defer func() { _ = out.Close() }()

	base, err := d.b3Clean(ctx, *op)
	if err != nil {
		return fmt.Errorf("clean %s: %w", *op, err)
	}
	fmt.Fprintf(w, "clean %s: host %.0f ms\n", *op, base)
	for _, text := range strings.Split(*points, ",") {
		frac, err := strconv.ParseFloat(text, 64)
		if err != nil {
			return err
		}
		r := d.b3Run(ctx, *op, *mode, frac*base, *cutFor)
		data, _ := json.Marshal(r)
		_, _ = out.Write(append(data, '\n'))
		fmt.Fprintf(w, "%s %s at %.0f ms: pass=%t problems=%v recovery=%v\n", r.Op, r.Mode, r.PointMS, r.Pass, r.Problems, r.Recovery)
	}
	return nil
}

const markerScript = `echo "$1" > /dev/shm/marker; nohup sleep 1000000 >/dev/null 2>&1 & echo $! > /dev/shm/pid; sync`

// b3Setup brings a new VM to the state before op and, for save and
// restore, leaves a marker in its memory: a file on tmpfs and a process.
func (d *daemon) b3Setup(ctx context.Context, op string) (key, marker string, err error) {
	key = "b3-" + newID()
	marker = newID()
	if op == "create" {
		return key, marker, nil
	}
	if op == "boot" {
		_, res, _, err := d.p.Do(ctx, key, "create", callOpts{spec: vmSpec(key, 0, 0, false)})
		if err == nil && res.Status != StatusDone {
			err = fmt.Errorf("create: %s", res.Err)
		}
		return key, marker, err
	}
	if _, err = d.launch(ctx, key, 0, 0, false); err != nil {
		return key, marker, err
	}
	if out, code, err := d.exec(ctx, key, strings.ReplaceAll(markerScript, "$1", marker)); err != nil || code != 0 {
		return key, marker, fmt.Errorf("marker: %d %v %s", code, err, out)
	}
	if op == "restore" {
		_, res, _, err := d.p.Do(ctx, key, "save", callOpts{})
		if err == nil && res.Status != StatusDone {
			err = fmt.Errorf("save: %s", res.Err)
		}
		return key, marker, err
	}
	return key, marker, nil
}

// b3Clean times op on a VM of its own, twice, and keeps the second: the
// first after a restart of the agent also warms its caches.
func (d *daemon) b3Clean(ctx context.Context, op string) (float64, error) {
	if _, err := d.b3Clean1(ctx, op); err != nil {
		return 0, err
	}
	return d.b3Clean1(ctx, op)
}

func (d *daemon) b3Clean1(ctx context.Context, op string) (float64, error) {
	key, _, err := d.b3Setup(ctx, op)
	defer d.b3Destroy(ctx, key)
	if err != nil {
		return 0, err
	}
	o := callOpts{}
	if op == "create" {
		o.spec = vmSpec(key, 0, 0, false)
	}
	_, res, _, err := d.p.Do(ctx, key, op, o)
	if err == nil && res.Status != StatusDone {
		err = fmt.Errorf("%s: %s", res.Status, res.Err)
	}
	return res.HostMS, err
}

func (d *daemon) b3Destroy(ctx context.Context, key string) {
	d.p.closeTunnel(key)
	_, _, _, _ = d.p.Do(ctx, key, "destroy", callOpts{})
}

func (d *daemon) state(ctx context.Context, key string) (*VMInfo, int, error) {
	_, res, _, err := d.p.Do(ctx, "", "list", callOpts{})
	if err != nil {
		return nil, 0, err
	}
	var found *VMInfo
	n := 0
	for i, v := range res.VMs {
		if v.Key == key {
			n++
			found = &res.VMs[i]
		}
	}
	return found, n, nil
}

func (d *daemon) b3Run(ctx context.Context, op, mode string, point float64, cutFor time.Duration) B3Run {
	r := B3Run{Op: op, Mode: mode, PointMS: point}
	start := time.Now()
	defer func() { r.TookMS = ms(time.Since(start)) }()
	problem := func(format string, a ...any) { r.Problems = append(r.Problems, fmt.Sprintf(format, a...)) }
	key, marker, err := d.b3Setup(ctx, op)
	r.VM = key
	defer d.b3Destroy(ctx, key)
	if err != nil {
		problem("setup: %v", err)
		return r
	}
	o := callOpts{ctl: d.ctl, watch: op == "restore" || op == "save"}
	if op == "create" {
		o.spec = vmSpec(key, 0, 0, false)
	}
	if mode == "kill" {
		o.killAfter = max(point, 0.1)
	} else {
		o.cutAfter, o.cutFor = time.Duration(max(point, 0.1)*float64(time.Millisecond)), cutFor
	}
	callCtx, cancel := context.WithTimeout(ctx, 5*time.Minute)
	_, res, attempts, err := d.p.Do(callCtx, key, op, o)
	cancel()
	r.Attempts = attempts
	if err != nil {
		problem("no answer in 5 minutes: %v", err)
		return r
	}
	// After a cut, wait out the cut; after a kill that landed after the
	// answer, wait for the agent to come back. Then the reattach has run.
	sent := attempts[0].At
	at, _ := time.Parse(time.RFC3339Nano, sent)
	if mode == "cut" {
		time.Sleep(time.Until(at.Add(o.cutAfter + cutFor + 2*time.Second)))
	} else {
		time.Sleep(time.Until(at.Add(time.Duration(o.killAfter*float64(time.Millisecond)) + 4*time.Second)))
	}
	// The host thaws only on the primary's word; a killed agent came back
	// with the group frozen. Reattach as the link-up does.
	if err := d.reattach(ctx, io.Discard); err != nil {
		problem("reattach: %v", err)
	}
	r.Recovery = append(r.Recovery, fmt.Sprintf("answer: %s repeat=%t %s", res.Status, res.Repeat, res.Err))
	again := func(name string) {
		ro := callOpts{}
		if name == "create" {
			ro.spec = vmSpec(key, 0, 0, false)
		}
		_, rr, _, err := d.p.Do(ctx, key, name, ro)
		r.Recovery = append(r.Recovery, fmt.Sprintf("%s again: %s %s %v", name, rr.Status, rr.Err, errString(err)))
	}
	if res.Status != StatusDone {
		info, _, err := d.state(ctx, key)
		if err != nil {
			problem("state: %v", err)
			return r
		}
		if info != nil && info.State != nil {
			r.Recovery = append(r.Recovery, fmt.Sprintf("inspect: booted=%t exited=%t saved=%t active=%t frozen=%t snapshot=%t",
				info.State.Booted, info.State.Exited, info.State.Saved, info.State.Active, info.State.Frozen, info.Snapshot))
		} else {
			r.Recovery = append(r.Recovery, "inspect: no such VM")
		}
		switch op {
		case "create":
			// A create cut short can leave the VM's directory with no
			// record: list does not show it, and a create of the same key
			// fails with "already exists". Destroy removes it.
			if info == nil {
				again("destroy")
				again("create")
			}
		case "boot":
			// The guest may have booted without the main process: boot
			// again, which on a running unit only finishes the boot.
			again("boot")
		case "save":
			if info == nil || info.State == nil || !info.State.Saved || !info.Snapshot {
				again("save")
			}
		case "restore":
			if info != nil && info.State != nil && info.State.Saved {
				again("restore")
			}
		}
	}
	info, n, err := d.state(ctx, key)
	r.Final, r.VMsSeen = info, n
	if err != nil || info == nil || info.State == nil {
		problem("final state: %v (found %t)", err, info != nil)
		return r
	}
	if n != 1 {
		problem("%d VMs with this key", n)
	}
	st := info.State
	switch op {
	case "create":
		r.Checks = append(r.Checks, fmt.Sprintf("exists, booted=%t", st.Booted))
		// Proves the created VM is whole: it boots.
		_, br, _, err := d.p.Do(ctx, key, "boot", callOpts{})
		if err != nil || br.Status != StatusDone {
			problem("boot after create: %s %s %v", br.Status, br.Err, err)
		}
	case "boot":
		if _, err := d.ping(ctx, key, 10*time.Second); err != nil {
			problem("helper does not answer: %v", err)
		} else if _, code, err := d.exec(ctx, key, "true"); err != nil || code != 0 {
			problem("exec true: %d %v", code, err)
		} else if st, err := d.mainState(ctx, key); err != nil || !st.Running {
			problem("main process: %+v %v", st, err)
		} else {
			r.Checks = append(r.Checks, "helper answers, true runs, the main process runs")
		}
	case "save":
		if !st.Saved || !info.Snapshot {
			problem("not saved: saved=%t snapshot=%t", st.Saved, info.Snapshot)
		} else {
			r.Checks = append(r.Checks, "saved, snapshot on disk")
			// The saved memory is whole: it restores with the marker.
			_, rr, _, err := d.p.Do(ctx, key, "restore", callOpts{})
			if err != nil || rr.Status != StatusDone {
				problem("restore after save: %s %s %v", rr.Status, rr.Err, err)
			} else {
				d.b3Marker(ctx, &r, key, marker)
			}
		}
	case "restore":
		if st.Saved || !st.Active {
			problem("not running: saved=%t active=%t", st.Saved, st.Active)
		} else {
			d.b3Marker(ctx, &r, key, marker)
		}
	}
	r.Pass = len(r.Problems) == 0
	return r
}

type mainStatus struct {
	Running  bool
	Exited   bool
	ExitCode int
}

// mainState asks the helper about the session's main process.
func (d *daemon) mainState(ctx context.Context, key string) (mainStatus, error) {
	c, err := d.client(key)
	if err != nil {
		return mainStatus{}, err
	}
	defer func() { _ = c.Close() }()
	ctx, cancel := context.WithTimeout(ctx, 10*time.Second)
	defer cancel()
	st, err := c.Process(guest.MainID).Status(ctx)
	if err != nil {
		return mainStatus{}, err
	}
	return mainStatus{Running: !st.Exited, Exited: st.Exited, ExitCode: st.ExitCode}, nil
}

// b3Marker checks the memory the VM came back with is the one saved: the
// tmpfs file and the process are still there.
func (d *daemon) b3Marker(ctx context.Context, r *B3Run, key, marker string) {
	out, code, err := d.exec(ctx, key, `cat /dev/shm/marker; kill -0 "$(cat /dev/shm/pid)" && echo alive`)
	got := strings.TrimSpace(string(out))
	if err != nil || code != 0 || !strings.Contains(got, marker) || !strings.Contains(got, "alive") {
		r.Problems = append(r.Problems, fmt.Sprintf("memory not the saved one: %q exit %d %v", got, code, err))
		return
	}
	r.Checks = append(r.Checks, "marker file and process survived")
}
