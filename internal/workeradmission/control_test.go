package workeradmission

import (
	"context"
	"errors"
	"testing"
	"time"
)

// source is a Source over the stand-in reader, which confirms every answer
// unless unconfirmed is set.
type source struct {
	*reader
	unconfirmed error
}

func (s *source) Dial(ctx context.Context) (Exchange, error) { return s.dial(ctx) }
func (s *source) Open(envelope string, now time.Time) (*View, error) {
	return s.open(envelope, now)
}
func (s *source) Confirm(context.Context, Answer) error { return s.unconfirmed }
func (s *source) Watch(ctx context.Context)             { <-ctx.Done() }

// controlled is a Control of a cell's controller over a stand-in reader
// that holds one view assigning w1 and w9, kept in dir across restarts.
type controlled struct {
	c       *cell
	dir     string
	source  *source
	reports Reports
	*Control[*conn]
}

func (c *cell) control(dir string) *controlled {
	c.t.Helper()
	k := &trusted{c: c}
	x := &controlled{c: c, dir: dir, source: &source{reader: &reader{peer: pinned, views: map[string]*View{
		"view-7-12": {Scope: c.scope, Head: h712, IssuedAt: t0, ExpiresAt: t0.Add(MaxLife), Complete: true, Workers: []Entry{k.row("w1"), k.row("w9")}},
	}}}}
	x.source.say = x.source.current("view-7-12")
	x.start()
	return x
}

func (x *controlled) config() ControlConfig {
	return ControlConfig{
		Anchor: public(x.c.root), Scope: x.c.scope, HostKey: public(x.c.host), Reader: pinned, Dir: x.dir,
		Source: func(r Reports) (Source, error) {
			x.reports = r
			return x.source, nil
		},
		Failed: func(error) {}, Every: time.Hour, Timeout: time.Minute, Rand: &counter{}, Now: func() time.Time { return t0 },
	}
}

// start makes the Control anew, as a restart of the controller does.
func (x *controlled) start() {
	x.c.t.Helper()
	ctl, err := NewControl[*conn](x.config())
	if err != nil {
		x.c.t.Fatal(err)
	}
	x.Control = ctl
}

func (x *controlled) read() error { return x.refresher.Refresh(context.Background()) }

func (x *controlled) presents(worker string) Presented {
	return (&trusted{c: x.c}).presents(testKey(1), worker, 11)
}

// A link opens only once the evidence its certificates are checked with
// verified and a read the source confirmed installed a view. What a
// source reports afterwards holds new links, and ends those a deny list
// names, before the report returns.
func TestAControlAdmitsOnlyOnVerifiedEvidenceAndAConfirmedRead(t *testing.T) {
	c := newCell(t)
	x := c.control(t.TempDir())
	on := &conn{}
	_, err := x.Open(x.presents("w1"), on, on.shut)
	wantErr(t, err, ErrEvidence)
	if doc, certErr := x.TeamCertificate(t0); doc != "" || certErr == nil {
		t.Fatalf("with no evidence a worker is shown %q, %v", doc, certErr)
	}

	if err = x.reports.Evidence(c.evidence(testKey(1), 1, 1, 1)); err != nil {
		t.Fatal(err)
	}
	_, err = x.Open(x.presents("w1"), on, on.shut)
	wantErr(t, err, ErrNoLiveRead)

	x.source.unconfirmed = errors.New("the evidence beside the view was not taken whole")
	wantErr(t, x.read(), ErrChangePending)
	_, err = x.Open(x.presents("w1"), on, on.shut)
	wantErr(t, err, ErrNoLiveRead)

	x.source.unconfirmed = nil
	if err = x.read(); err != nil {
		t.Fatal(err)
	}
	link, err := x.Open(x.presents("w1"), on, on.shut)
	if err != nil || link.Conn != on || link.Worker != "w1" {
		t.Fatalf("Open after a confirmed read = %+v, %v", link, err)
	}
	if doc, certErr := x.TeamCertificate(t0); doc != c.team(testKey(1), 3) || certErr != nil {
		t.Fatalf("a worker is shown %q, %v", doc, certErr)
	}

	// A signalled change holds new links until a read begun after it, and
	// leaves the link that is open for what its worker holds.
	x.reports.Changed()
	other := &conn{}
	_, err = x.Open(x.presents("w9"), other, other.shut)
	wantErr(t, err, ErrChangePending)
	if _, _, err = x.ForResident(c.scope, "w1"); err != nil || on.shuts != 0 {
		t.Fatalf("the open link after a signalled change: %v, shut %d times", err, on.shuts)
	}
	if err = x.read(); err != nil {
		t.Fatal(err)
	}
	if _, err = x.Open(x.presents("w9"), other, other.shut); err != nil {
		t.Fatal(err)
	}

	// A deny list that names w1 ends its link before the report returns.
	if err = x.reports.Evidence(c.evidence(testKey(1), 1, 1, 2, "w1")); err != nil {
		t.Fatal(err)
	}
	if on.shuts != 1 || other.shuts != 0 {
		t.Fatalf("after w1 was denied its link was shut %d times and w9's %d", on.shuts, other.shuts)
	}
	x.Close(link)
	if on.shuts != 1 {
		t.Fatalf("closing a link that had ended shut it again: %d times", on.shuts)
	}

	// A restart keeps the denial and is closed until it read again.
	x.start()
	_, err = x.Open(x.presents("w9"), other, other.shut)
	wantErr(t, err, ErrNoLiveRead)
	if err = x.read(); err != nil {
		t.Fatal(err)
	}
	_, err = x.Open(x.presents("w1"), on, on.shut)
	wantErr(t, err, ErrDenied)
	if _, err = x.Open(x.presents("w9"), other, other.shut); err != nil {
		t.Fatal(err)
	}
}

// Evidence that is refused in part still restricts: the deny list beside
// a team certificate of another epoch is in force, its links are
// reviewed, and the report says what was refused.
func TestAControlKeepsWhatRestrictsOfRefusedEvidence(t *testing.T) {
	c := newCell(t)
	x := c.control(t.TempDir())
	if err := x.reports.Evidence(c.evidence(testKey(1), 1, 1, 1)); err != nil {
		t.Fatal(err)
	}
	if err := x.read(); err != nil {
		t.Fatal(err)
	}
	on := &conn{}
	if _, err := x.Open(x.presents("w1"), on, on.shut); err != nil {
		t.Fatal(err)
	}
	e := c.evidence(testKey(1), 1, 1, 2, "w1")
	e.TeamCertificate = c.team(testKey(1), 4)
	wantErr(t, x.reports.Evidence(e), ErrScope)
	if on.shuts != 1 {
		t.Fatalf("the denied worker's link was shut %d times", on.shuts)
	}
}

func TestNewControlRefusesWhatLacksAPart(t *testing.T) {
	c := newCell(t)
	whole := (&controlled{c: c, dir: t.TempDir(), source: &source{reader: &reader{peer: pinned}}}).config()
	if _, err := NewControl[*conn](whole); err != nil {
		t.Fatal(err)
	}
	for name, edit := range map[string]func(*ControlConfig){
		"no source":         func(cfg *ControlConfig) { cfg.Source = nil },
		"a source not made": func(cfg *ControlConfig) { cfg.Source = func(Reports) (Source, error) { return nil, nil } },
		"a source that fails": func(cfg *ControlConfig) {
			cfg.Source = func(Reports) (Source, error) { return nil, errors.New("no contract") }
		},
		"no directory":      func(cfg *ControlConfig) { cfg.Dir = "" },
		"no anchor":         func(cfg *ControlConfig) { cfg.Anchor = nil },
		"no pinned reader":  func(cfg *ControlConfig) { cfg.Reader = "" },
		"no clock":          func(cfg *ControlConfig) { cfg.Now = nil },
		"no randomness":     func(cfg *ControlConfig) { cfg.Rand = nil },
		"no interval":       func(cfg *ControlConfig) { cfg.Every = 0 },
		"no timeout":        func(cfg *ControlConfig) { cfg.Timeout = 0 },
		"no failure report": func(cfg *ControlConfig) { cfg.Failed = nil },
	} {
		cfg := whole
		edit(&cfg)
		if _, err := NewControl[*conn](cfg); err == nil {
			t.Errorf("NewControl with %s made a control", name)
		}
	}
}
