package main

import (
	"cmp"
	"context"
	"crypto/ed25519"
	"crypto/tls"
	"encoding/base64"
	"flag"
	"fmt"
	"io"
	"log/slog"
	"net"
	"net/http"
	"os"
	"os/signal"
	"path/filepath"
	"slices"
	"strings"
	"syscall"
	"time"

	"filippo.io/edwards25519"
	"golang.org/x/crypto/acme"

	edgeproto "github.com/3xDevOps/cloudfield/internal/edge/proto"
	"github.com/3xDevOps/cloudfield/internal/edge/regional"
	"github.com/3xDevOps/cloudfield/internal/envname"
)

// relayOptions is the configuration of aether-edge relay. As for serve,
// every option is a flag whose default comes from an AETHER_EDGE_*
// environment variable.
type relayOptions struct {
	listen        string
	devListen     string
	metricsListen string
	dataDir       string
	acmeEmail     string
	acmeDirectory string
	// origin is the relay's own origin, written as edgeproto.CanonicalOrigin
	// writes it, which every pass names.
	origin string
	// edgeKeys are the public keys of the edge whose passes the relay
	// takes: one, or two while the edge changes its key.
	edgeKeys []ed25519.PublicKey
}

// refusedSettings are settings of aether-edge serve that a regional relay
// refuses rather than ignores, by group with the reason it gives. A relay
// origin copied from the edge's environment would be the edge's own.
var refusedSettings = []struct {
	names []string
	why   string
}{
	{[]string{
		"AETHER_EDGE_SIGNIN_ORIGIN", "AETHER_EDGE_RELAY_ORIGIN", "AETHER_EDGE_ORIGIN_PAIRS",
		"AETHER_EDGE_GITHUB_CLIENT_ID", "AETHER_EDGE_GITHUB_CLIENT_SECRET", "AETHER_EDGE_GITHUB_CLIENT_SECRET_FILE",
		"AETHER_EDGE_REVIEWER_ACCOUNT_FILE", "AETHER_EDGE_REGIONAL_RELAYS",
	}, "it configures the edge's sign-in service, aether-edge serve, and a regional relay holds none of its settings or secrets"},
	{[]string{"AETHER_EDGE_PROXY_LISTEN", "AETHER_EDGE_TRUSTED_PROXIES"},
		"a regional relay ends TLS itself with nothing in front of it, since it limits connections by client address"},
	{[]string{"AETHER_EDGE_EGRESS_BUDGET"}, "a regional relay has no egress budget of its own"},
}

// parseRelayOptions reads each variable through getenv under its
// CLOUDFIELD_ name, else its AETHER_ name, and names a refused setting by
// the name it is set under.
func parseRelayOptions(args []string, getenv func(string) string) (relayOptions, error) {
	env := func(name string) string { return envname.Get(getenv, name) }
	var o relayOptions
	fs := flag.NewFlagSet("aether-edge relay", flag.ContinueOnError)
	fs.StringVar(&o.listen, "listen", cmp.Or(env("AETHER_EDGE_LISTEN"), ":443"),
		"public TLS listener, with a certificate for the host of --regional-origin")
	fs.StringVar(&o.devListen, "dev-listen", env("AETHER_EDGE_DEV_LISTEN"),
		"development mode: serve plain HTTP on this loopback address instead of --listen, without certificates")
	fs.StringVar(&o.metricsListen, "metrics-listen", metricsListenDefault(env),
		"loopback address that serves /metrics, /healthz and /readyz")
	fs.StringVar(&o.dataDir, "data", dataDirDefault(env),
		"data directory: the ACME cache")
	fs.StringVar(&o.acmeEmail, "acme-email", env("AETHER_EDGE_ACME_EMAIL"),
		"contact email for the ACME account")
	fs.StringVar(&o.acmeDirectory, "acme-directory", cmp.Or(env("AETHER_EDGE_ACME_DIRECTORY"), acme.LetsEncryptURL),
		"ACME directory URL")
	origin := fs.String("regional-origin", env("AETHER_EDGE_REGIONAL_ORIGIN"),
		"this relay's public URL, https://host[:port], which the edge names in every pass")
	keys := fs.String("public-key", env("AETHER_EDGE_PUBLIC_KEY"),
		"the edge's public key: the key field of GET https://<edge relay host>/v1/edge; while the edge changes its key, "+
			"its two keys separated by a comma, the one that field answers first")
	if err := fs.Parse(args); err != nil {
		return relayOptions{}, err
	}
	if fs.NArg() != 0 {
		return relayOptions{}, fmt.Errorf("unexpected argument %q", fs.Arg(0))
	}
	for _, refused := range refusedSettings {
		for _, old := range refused.names {
			for _, name := range []string{envname.New(old), old} {
				if getenv(name) != "" {
					return relayOptions{}, fmt.Errorf("%s is set: %s; remove it from this host's environment", name, refused.why)
				}
			}
		}
	}
	if err := checkLoopback("--metrics-listen", o.metricsListen); err != nil {
		return relayOptions{}, err
	}
	scheme := "https://"
	if o.devListen != "" {
		if err := checkLoopback("--dev-listen", o.devListen); err != nil {
			return relayOptions{}, err
		}
		scheme = "http://"
	}
	if *origin == "" {
		return relayOptions{}, fmt.Errorf("--regional-origin must be %shost[:port], not \"\"; set it or AETHER_EDGE_REGIONAL_ORIGIN", scheme)
	}
	if err := checkOrigin("--regional-origin", *origin, scheme); err != nil {
		return relayOptions{}, err
	}
	o.origin = edgeproto.CanonicalOrigin(*origin)
	listed := strings.Split(*keys, ",")
	if len(listed) > 2 {
		return relayOptions{}, fmt.Errorf("--public-key holds %d keys; set it or AETHER_EDGE_PUBLIC_KEY to one key, or two separated by a comma", len(listed))
	}
	// Base64 decoding skips CR and LF, which a single key has always been
	// allowed to carry.
	if len(listed) == 2 && strings.ContainsAny(*keys, "\r\n") {
		return relayOptions{}, fmt.Errorf("--public-key %q holds a line break; set it or AETHER_EDGE_PUBLIC_KEY to two keys separated by a comma alone, on one line", *keys)
	}
	for _, key := range listed {
		raw, err := base64.StdEncoding.DecodeString(key)
		var a *edwards25519.Point
		if err == nil {
			a, err = new(edwards25519.Point).SetBytes(raw)
		}
		// An edge's key is a multiple of the base point, never of small order;
		// under a point of small order, passes forged without any key verify.
		if err != nil || a.MultByCofactor(a).Equal(edwards25519.NewIdentityPoint()) == 1 {
			return relayOptions{}, fmt.Errorf("--public-key %q is not an Ed25519 public key in base64; set it or AETHER_EDGE_PUBLIC_KEY "+
				"to the key field that GET https://<edge relay host>/v1/edge answers", key)
		}
		if slices.ContainsFunc(o.edgeKeys, func(k ed25519.PublicKey) bool { return k.Equal(ed25519.PublicKey(raw)) }) {
			return relayOptions{}, fmt.Errorf("--public-key names the key %s twice; set it or AETHER_EDGE_PUBLIC_KEY to one key, or two different keys",
				edgeproto.EdgeKeyFingerprint(raw))
		}
		o.edgeKeys = append(o.edgeKeys, raw)
	}
	return o, nil
}

// relayCmd runs a regional relay until SIGTERM or SIGINT, then drains it.
func relayCmd(args []string) error {
	o, err := parseRelayOptions(args, os.Getenv)
	if err != nil {
		return err
	}
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	// Before checkDataDir: on a copy of the edge's volume its chown or chmod
	// advice would come first and not help. A lookup that fails otherwise,
	// as in a directory this user cannot enter, is checkDataDir's to report.
	for _, name := range []string{"edge.db", keyFile} {
		if _, err = os.Lstat(filepath.Join(o.dataDir, name)); err == nil {
			return fmt.Errorf("data directory %s holds %s, a file of the edge's sign-in service, aether-edge serve; a regional relay "+
				"holds no database or signing key: give it a data directory of its own (--data, AETHER_EDGE_DATA)", o.dataDir, name)
		}
	}
	if err = checkDataDir(o.dataDir); err != nil {
		return err
	}

	rl := regional.New(regional.Config{Origin: o.origin, EdgeKeys: o.edgeKeys})
	web := webServer(options{}, rl.Handler())
	var listener listenerState
	metrics := &http.Server{Handler: regionalMetricsHandler(rl, &listener), ReadHeaderTimeout: 10 * time.Second}
	errc := make(chan error, 2)
	metricsLn, err := net.Listen("tcp", o.metricsListen)
	if err != nil {
		return fmt.Errorf("metrics listener: %w", err)
	}
	var public net.Listener
	var serveRelay func() error
	if o.devListen != "" {
		var ln net.Listener
		if ln, err = listenDev(o.devListen); err != nil {
			return err
		}
		serveRelay = func() error { return listener.serve("relay", web, ln) }
	} else {
		tlsConfig, _ := acmeTLS(o.dataDir, o.acmeEmail, o.acmeDirectory, []string{host(o.origin)})
		if public, err = listenPublic(o.listen); err != nil {
			return err
		}
		serveRelay = func() error { return listener.serve("relay", web, tls.NewListener(rl.Listener(public), tlsConfig)) }
	}
	go func() { errc <- serveRelay() }()
	go func() { errc <- serveHTTP("metrics", metrics, metricsLn) }()
	var fps []string
	for _, k := range o.edgeKeys {
		fps = append(fps, edgeproto.EdgeKeyFingerprint(k))
	}
	slog.Info("aether-edge: serving", "regional", o.origin, "edge_key", strings.Join(fps, ","), "metrics", metricsLn.Addr())
	return waitAndDrain(ctx, stop, errc, func(drainCtx context.Context) error {
		rl.Shutdown(drainCtx)
		return nil
	}, public, web, metrics)
}

// regionalMetricsHandler serves a regional relay's counters, /healthz and
// /readyz as metricsHandler does an edge's.
func regionalMetricsHandler(rl *regional.Relay, listener *listenerState) http.Handler {
	return probeHandler(func(ctx context.Context, wasReady bool) readyReport {
		return readiness(ctx, nil, rl.Metrics().Draining, listener.check(), wasReady)
	}, func(w io.Writer) { writeRegionalMetrics(w, rl.Metrics()) })
}

func writeRegionalMetrics(w io.Writer, m regional.Metrics) {
	draining := 0
	if m.Draining {
		draining = 1
	}
	_, _ = fmt.Fprintf(w, `# HELP aether_edge_splices Relayed connections with both ends attached.
# TYPE aether_edge_splices gauge
aether_edge_splices %d
# HELP aether_edge_regional_waiting Sides of a connection at this regional relay waiting for the other side.
# TYPE aether_edge_regional_waiting gauge
aether_edge_regional_waiting %d
# HELP aether_edge_relayed_bytes_total Bytes relayed since the relay started.
# TYPE aether_edge_relayed_bytes_total counter
aether_edge_relayed_bytes_total %d
# HELP aether_edge_draining 1 once the relay is stopping.
# TYPE aether_edge_draining gauge
aether_edge_draining %d
`, m.Splices, m.Waiting, m.BytesRelayed, draining)
	writeRefusals(w, "Refused connections by reason.", m.Refusals)
}
