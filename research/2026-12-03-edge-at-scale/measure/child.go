//go:build edgescale

package main

import (
	"bufio"
	"context"
	"crypto/ecdsa"
	"crypto/ed25519"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/tls"
	"crypto/x509"
	"crypto/x509/pkix"
	"encoding/base64"
	"encoding/json"
	"flag"
	"fmt"
	"log/slog"
	"math/big"
	"net"
	"net/http"
	"os"
	"os/exec"
	"os/signal"
	"runtime"
	"strconv"
	"strings"
	"syscall"
	"time"

	"github.com/3xDevOps/cloudfield/internal/edge/regional"
	"github.com/3xDevOps/cloudfield/internal/edge/relay"
	edge "github.com/3xDevOps/cloudfield/internal/edge/service"
)

// Stats is what a child process reports about itself. Heap* and Stack*
// are runtime.MemStats; RSS* are /proc/self/status; CPU is getrusage.
type Stats struct {
	PID          int
	Goroutines   int
	HeapAlloc    uint64
	HeapInuse    uint64
	HeapSys      uint64
	HeapIdle     uint64
	HeapReleased uint64
	StackInuse   uint64
	Sys          uint64
	NumGC        uint32
	RSS          uint64
	RSSAnon      uint64
	VmHWM        uint64
	UserNS       int64
	SysNS        int64
	FDs          int
	Threads      int
	Servers      int
	Splices      int
	Waiting      int
	BytesRelayed uint64
}

func selfStats(gc bool) Stats {
	if gc {
		runtime.GC()
		runtime.GC()
	}
	var m runtime.MemStats
	runtime.ReadMemStats(&m)
	s := Stats{
		PID: os.Getpid(), Goroutines: runtime.NumGoroutine(),
		HeapAlloc: m.HeapAlloc, HeapInuse: m.HeapInuse, HeapSys: m.HeapSys, HeapIdle: m.HeapIdle, HeapReleased: m.HeapReleased,
		StackInuse: m.StackInuse, Sys: m.Sys, NumGC: m.NumGC,
	}
	status, _ := os.ReadFile("/proc/self/status")
	for _, line := range strings.Split(string(status), "\n") {
		k, v, ok := strings.Cut(line, ":")
		if !ok {
			continue
		}
		n, _ := strconv.ParseUint(strings.TrimSpace(strings.TrimSuffix(strings.TrimSpace(v), "kB")), 10, 64)
		switch k {
		case "VmRSS":
			s.RSS = n << 10
		case "RssAnon":
			s.RSSAnon = n << 10
		case "VmHWM":
			s.VmHWM = n << 10
		case "Threads":
			s.Threads = int(n)
		}
	}
	var ru syscall.Rusage
	_ = syscall.Getrusage(syscall.RUSAGE_SELF, &ru)
	s.UserNS = ru.Utime.Nano()
	s.SysNS = ru.Stime.Nano()
	if fds, err := os.ReadDir("/proc/self/fd"); err == nil {
		s.FDs = len(fds)
	}
	return s
}

func raiseNoFile() uint64 {
	var lim syscall.Rlimit
	if err := syscall.Getrlimit(syscall.RLIMIT_NOFILE, &lim); err != nil {
		return 0
	}
	lim.Cur = lim.Max
	_ = syscall.Setrlimit(syscall.RLIMIT_NOFILE, &lim)
	_ = syscall.Getrlimit(syscall.RLIMIT_NOFILE, &lim)
	return lim.Cur
}

// selfSigned is a certificate for the loopback names, with the key type
// autocert orders by default (ECDSA P-256).
func selfSigned() (*tls.Config, error) {
	key, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		return nil, err
	}
	tmpl := &x509.Certificate{
		SerialNumber: big.NewInt(1), Subject: pkix.Name{CommonName: "edgescale"},
		NotBefore: time.Now().Add(-time.Hour), NotAfter: time.Now().Add(24 * time.Hour),
		DNSNames: []string{"localhost"}, IPAddresses: []net.IP{net.ParseIP("127.0.0.1")},
		KeyUsage: x509.KeyUsageDigitalSignature, ExtKeyUsage: []x509.ExtKeyUsage{x509.ExtKeyUsageServerAuth},
	}
	der, err := x509.CreateCertificate(rand.Reader, tmpl, tmpl, &key.PublicKey, key)
	if err != nil {
		return nil, err
	}
	return &tls.Config{
		Certificates: []tls.Certificate{{Certificate: [][]byte{der}, PrivateKey: key}},
		MinVersion:   tls.VersionTLS12, NextProtos: []string{"http/1.1"},
	}, nil
}

// webServer has the settings of webServer in cmd/aether-edge/main.go.
func webServer(h http.Handler) *http.Server {
	return &http.Server{Handler: h, ReadHeaderTimeout: 10 * time.Second, IdleTimeout: 2 * time.Minute, MaxHeaderBytes: 64 << 10,
		ErrorLog: slog.NewLogLogger(slog.Default().Handler(), slog.LevelWarn)}
}

func serveStats(addr string, extra func(*Stats)) (net.Listener, error) {
	ln, err := net.Listen("tcp", addr)
	if err != nil {
		return nil, err
	}
	mux := http.NewServeMux()
	mux.HandleFunc("/stats", func(w http.ResponseWriter, r *http.Request) {
		s := selfStats(r.URL.Query().Get("gc") == "1")
		extra(&s)
		_ = json.NewEncoder(w).Encode(s)
	})
	go func() { _ = http.Serve(ln, mux) }()
	return ln, nil
}

// edgeChild runs an edge the way `aether-edge serve` does
// (cmd/aether-edge/main.go serve): edge.New, relay.New, svc.Handler. Plain
// is the --dev-listen path; -tls is the default path's
// tls.NewListener(rl.Listener(ln), ...) with a self-signed certificate in
// place of ACME.
func edgeChild(args []string) error {
	fs := flag.NewFlagSet("edge", flag.ExitOnError)
	data := fs.String("data", "", "data directory")
	listen := fs.String("listen", "127.0.0.1:0", "edge listener")
	statsAddr := fs.String("stats", "127.0.0.1:0", "stats listener")
	useTLS := fs.Bool("tls", false, "serve TLS as the default listener does")
	record := fs.Bool("record", false, "record origins, as aether-edge serve does with --retiring-pairs: every enrollment then changes its row")
	_ = fs.Parse(args)
	raiseNoFile()
	ln, err := net.Listen("tcp", *listen)
	if err != nil {
		return err
	}
	_, port, _ := net.SplitHostPort(ln.Addr().String())
	scheme := "http"
	if *useTLS {
		scheme = "https"
	}
	svc, err := edge.New(edge.Config{
		DataDir: *data, SigninOrigin: scheme + "://localhost:" + port, RelayOrigin: scheme + "://127.0.0.1:" + port,
		GitHub: &edge.OAuthApp{ClientID: "edgescale", ClientSecret: "unused", AuthURL: "http://127.0.0.1:1/authorize",
			TokenURL: "http://127.0.0.1:1/token", APIURL: "http://127.0.0.1:1"},
		RecordOrigins: *record,
	})
	if err != nil {
		return err
	}
	rl, err := relay.New(context.Background(), svc.RelayConfig(0))
	if err != nil {
		return err
	}
	svc.SetLink(rl)
	web := webServer(svc.Handler())
	serveLn := ln
	if *useTLS {
		cfg, err := selfSigned()
		if err != nil {
			return err
		}
		serveLn = tls.NewListener(rl.Listener(ln), cfg)
	}
	sl, err := serveStats(*statsAddr, func(s *Stats) {
		m := rl.Metrics()
		s.Servers, s.Splices, s.BytesRelayed = m.Servers, m.Splices, m.BytesRelayed
	})
	if err != nil {
		return err
	}
	if err = svc.StartRecording(context.Background()); err != nil {
		return err
	}
	go func() { _ = web.Serve(serveLn) }()
	fmt.Printf("READY %s %s\n", ln.Addr(), sl.Addr())
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	<-ctx.Done()
	sctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	defer cancel()
	err = rl.Shutdown(sctx)
	_ = web.Close()
	return joinErr(err, svc.Close())
}

func joinErr(a, b error) error {
	if a != nil {
		return a
	}
	return b
}

// regionalChild runs a regional relay the way `aether-edge relay` does
// (cmd/aether-edge/relay.go relayCmd).
func regionalChild(args []string) error {
	fs := flag.NewFlagSet("regional", flag.ExitOnError)
	listen := fs.String("listen", "127.0.0.1:0", "relay listener")
	statsAddr := fs.String("stats", "127.0.0.1:0", "stats listener")
	key := fs.String("public-key", "", "edge public key, base64")
	useTLS := fs.Bool("tls", false, "serve TLS as the default listener does")
	_ = fs.Parse(args)
	raiseNoFile()
	raw, err := base64.StdEncoding.DecodeString(*key)
	if err != nil {
		return err
	}
	ln, err := net.Listen("tcp", *listen)
	if err != nil {
		return err
	}
	scheme := "http"
	if *useTLS {
		scheme = "https"
	}
	rl := regional.New(regional.Config{Origin: scheme + "://" + ln.Addr().String(), EdgeKeys: []ed25519.PublicKey{raw}})
	web := webServer(rl.Handler())
	serveLn := ln
	if *useTLS {
		cfg, err := selfSigned()
		if err != nil {
			return err
		}
		serveLn = tls.NewListener(rl.Listener(ln), cfg)
	}
	sl, err := serveStats(*statsAddr, func(s *Stats) {
		m := rl.Metrics()
		s.Splices, s.Waiting, s.BytesRelayed = m.Splices, m.Waiting, m.BytesRelayed
	})
	if err != nil {
		return err
	}
	go func() { _ = web.Serve(serveLn) }()
	fmt.Printf("READY %s %s\n", ln.Addr(), sl.Addr())
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	<-ctx.Done()
	sctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	defer cancel()
	rl.Shutdown(sctx)
	return web.Close()
}

// proc is a running child.
type proc struct {
	cmd    *exec.Cmd
	addr   string
	origin string
	stats  string
	tls    bool
	exited chan struct{}
}

type procOpts struct {
	kind   string // "edge" or "regional"
	args   []string
	tls    bool
	procs  int    // GOMAXPROCS of the child, 0 for the default
	cpus   string // taskset -c list, "" for none
	logTo  string
	listen string
}

func startProc(o procOpts) (*proc, error) {
	exe, err := os.Executable()
	if err != nil {
		return nil, err
	}
	args := append([]string{o.kind}, o.args...)
	if o.tls {
		args = append(args, "-tls")
	}
	if o.listen != "" {
		args = append(args, "-listen", o.listen)
	}
	name := exe
	if o.cpus != "" {
		args = append([]string{"-c", o.cpus, exe}, args...)
		name = "taskset"
	}
	cmd := exec.Command(name, args...)
	cmd.Env = os.Environ()
	if o.procs > 0 {
		cmd.Env = append(cmd.Env, "GOMAXPROCS="+strconv.Itoa(o.procs))
	}
	logf, err := os.OpenFile(o.logTo, os.O_CREATE|os.O_WRONLY|os.O_APPEND, 0o644)
	if err != nil {
		return nil, err
	}
	defer logf.Close()
	cmd.Stderr = logf
	stdout, err := cmd.StdoutPipe()
	if err != nil {
		return nil, err
	}
	if err = cmd.Start(); err != nil {
		return nil, err
	}
	p := &proc{cmd: cmd, tls: o.tls, exited: make(chan struct{})}
	sc := bufio.NewScanner(stdout)
	if !sc.Scan() {
		_ = cmd.Wait()
		return nil, fmt.Errorf("%s child exited before READY; see %s", o.kind, o.logTo)
	}
	f := strings.Fields(sc.Text())
	if len(f) != 3 || f[0] != "READY" {
		return nil, fmt.Errorf("%s child said %q", o.kind, sc.Text())
	}
	p.addr, p.stats = f[1], "http://"+f[2]+"/stats"
	scheme := "http://"
	if o.tls {
		scheme = "https://"
	}
	p.origin = scheme + p.addr
	go func() {
		_ = cmd.Wait()
		close(p.exited)
	}()
	return p, nil
}

func (p *proc) Stats(gc bool) Stats {
	url := p.stats
	if gc {
		url += "?gc=1"
	}
	resp, err := http.Get(url)
	if err != nil {
		panic(fmt.Sprintf("child stats: %v", err))
	}
	defer resp.Body.Close()
	var s Stats
	if err := json.NewDecoder(resp.Body).Decode(&s); err != nil {
		panic(fmt.Sprintf("child stats: %v", err))
	}
	return s
}

func (p *proc) Stop(sig syscall.Signal) {
	_ = p.cmd.Process.Signal(sig)
	select {
	case <-p.exited:
	case <-time.After(30 * time.Second):
		_ = p.cmd.Process.Kill()
		<-p.exited
	}
}
