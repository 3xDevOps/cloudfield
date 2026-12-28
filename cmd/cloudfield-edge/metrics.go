package main

import (
	"cmp"
	"context"
	"encoding/json"
	"flag"
	"fmt"
	"io"
	"maps"
	"net"
	"net/http"
	"os"
	"regexp"
	"slices"
	"strings"
	"sync/atomic"
	"text/tabwriter"
	"time"

	edgeproto "github.com/3xDevOps/cloudfield/internal/edge/proto"
	"github.com/3xDevOps/cloudfield/internal/edge/relay"
	edge "github.com/3xDevOps/cloudfield/internal/edge/service"
	"github.com/3xDevOps/cloudfield/internal/version"
)

// metricsHandler serves the relay's counters in the Prometheus text
// format, /healthz for cloudfield-edge healthcheck and /readyz for
// cloudfield-edge healthcheck --ready.
func metricsHandler(svc *edge.Service, rl *relay.Relay, listener *listenerState) http.Handler {
	return probeHandler(func(ctx context.Context, wasReady bool) readyReport {
		m := rl.Metrics()
		rep := readiness(ctx, svc.Ping, m.Draining, listener.check(), wasReady)
		rep.Servers = &readyServers{Claimed: m.Servers, Unclaimed: m.UnclaimedServers}
		rep.Relays = m.Regionals
		return rep
	}, func(w io.Writer) {
		writeMetrics(w, rl.Metrics(), svc.GitHubErrors(), svc.DeviceLogins(), svc.RetiredRequests())
	})
}

// probeHandler serves /healthz, /readyz with the report ready makes, and
// /metrics with what write writes.
func probeHandler(ready func(ctx context.Context, wasReady bool) readyReport, write func(io.Writer)) http.Handler {
	mux := http.NewServeMux()
	var wasReady atomic.Bool
	mux.HandleFunc("GET /healthz", func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "text/plain; charset=utf-8")
		_, _ = io.WriteString(w, "ok\n")
	})
	mux.HandleFunc("GET /readyz", func(w http.ResponseWriter, r *http.Request) {
		rep := ready(r.Context(), wasReady.Load())
		code := http.StatusOK
		if rep.Status == statusReady {
			wasReady.Store(true)
		} else {
			code = http.StatusServiceUnavailable
		}
		w.Header().Set("Content-Type", "application/json")
		w.Header().Set("Cache-Control", "no-store")
		w.WriteHeader(code)
		_ = json.NewEncoder(w).Encode(rep)
	})
	mux.HandleFunc("GET /metrics", func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "text/plain; version=0.0.4; charset=utf-8")
		var b strings.Builder
		write(&b)
		_, _ = io.WriteString(w, b.String()+oldMetricName.ReplaceAllString(b.String(), "${1}cloudfield_edge_"))
	})
	return mux
}

// oldMetricName is the cloudfield_edge_ that starts a series name. /metrics
// writes every series a second time under cloudfield_edge_, with the same
// help, labels and value, so operators move their alerts before the old
// names stop.
var oldMetricName = regexp.MustCompile(`(?m)^(# (?:HELP|TYPE) )?cloudfield_edge_`)

// listenerState is the public listener's check: "ok" while it serves,
// then why it stopped.
type listenerState struct{ stopped atomic.Pointer[string] }

func (l *listenerState) check() string {
	if s := l.stopped.Load(); s != nil {
		return *s
	}
	return checkOK
}

func (l *listenerState) serve(name string, srv *http.Server, ln net.Listener) error {
	err := serveHTTP(name, srv, ln)
	reason := "closed"
	if err != nil {
		reason = err.Error()
	}
	l.stopped.Store(&reason)
	return err
}

const (
	checkOK        = "ok"
	statusReady    = "ready"
	statusStarting = "starting"
	statusUnready  = "unready"
	statusDraining = "draining"
	// dbCheckTimeout bounds the database check of one /readyz.
	dbCheckTimeout = time.Second
)

// readyReport is the body of /readyz. GitHub and ACME are not checked: an
// edge that cannot reach them still relays every enrolled server.
type readyReport struct {
	Status   string `json:"status"`
	Version  string `json:"version"`
	Protocol struct {
		Version    int `json:"version"`
		MinVersion int `json:"min_version"`
	} `json:"protocol"`
	Checks struct {
		// DB is absent on a regional relay, which has no database.
		DB       string `json:"db,omitempty"`
		Listener string `json:"listener"`
		Draining bool   `json:"draining"`
	} `json:"checks"`
	// Servers is absent on a regional relay, which enrolls none.
	Servers *readyServers `json:"servers,omitempty"`
	// Relays is the edge's regional relays, absent when it lists none.
	// Their state never makes the edge unready.
	Relays []relay.Regional `json:"relays,omitempty"`
}

type readyServers struct {
	Claimed   int `json:"claimed"`
	Unclaimed int `json:"unclaimed"`
}

// readiness reports a failing check as starting until the process was
// first ready, and as unready after. ping checks the database, and is nil
// on a regional relay.
func readiness(ctx context.Context, ping func(context.Context) error, draining bool, listener string, wasReady bool) readyReport {
	var rep readyReport
	rep.Version = version.Version
	rep.Protocol.Version, rep.Protocol.MinVersion = edgeproto.Version, edgeproto.MinVersion
	rep.Checks.Draining, rep.Checks.Listener = draining, listener
	var dbErr error
	if ping != nil {
		pingCtx, cancel := context.WithTimeout(ctx, dbCheckTimeout)
		defer cancel()
		rep.Checks.DB = checkOK
		if dbErr = ping(pingCtx); dbErr != nil {
			rep.Checks.DB = dbErr.Error()
		}
	}
	switch {
	case draining:
		rep.Status = statusDraining
	case dbErr == nil && rep.Checks.Listener == checkOK:
		rep.Status = statusReady
	case wasReady:
		rep.Status = statusUnready
	default:
		rep.Status = statusStarting
	}
	return rep
}

// healthcheck asks the edge on this machine for /healthz, or /readyz with
// --ready, on its metrics listener. That listener is loopback only and
// answers in every listen mode without a certificate, a host name or a
// forwarded address.
func healthcheck(args []string, getenv func(string) string, stdout io.Writer) error {
	fs := flag.NewFlagSet(commandName+" healthcheck", flag.ContinueOnError)
	addr := fs.String("metrics-listen", metricsListenDefault(getenv), "the --metrics-listen of the edge to check")
	ready := fs.Bool("ready", false, "check readiness (/readyz) instead of liveness (/healthz)")
	asJSON := fs.Bool("json", false, "print the /readyz report; implies --ready")
	if err := fs.Parse(args); err != nil {
		return err
	}
	if fs.NArg() != 0 {
		return fmt.Errorf("unexpected argument %q", fs.Arg(0))
	}
	*ready = *ready || *asJSON
	if err := checkLoopback("--metrics-listen", *addr); err != nil {
		return err
	}
	path := "/healthz"
	if *ready {
		path = "/readyz"
	}
	status, body, err := getMetrics(*addr, path)
	if err != nil {
		return fmt.Errorf("healthcheck: %w", err)
	}
	if !*ready {
		if status != http.StatusOK {
			return fmt.Errorf("healthcheck: GET http://%s%s answered %d %s", *addr, path, status, http.StatusText(status))
		}
		return nil
	}
	var rep readyReport
	if err := json.Unmarshal(body, &rep); err != nil {
		return fmt.Errorf("healthcheck: GET http://%s%s answered %d %s: %w", *addr, path, status, http.StatusText(status), err)
	}
	if *asJSON {
		if _, err := stdout.Write(body); err != nil {
			return err
		}
	}
	if status == http.StatusOK {
		return nil
	}
	var failing []string
	if rep.Checks.Draining {
		failing = append(failing, "draining: the edge is stopping")
	}
	if rep.Checks.DB != "" && rep.Checks.DB != checkOK {
		failing = append(failing, "db: "+rep.Checks.DB)
	}
	if rep.Checks.Listener != checkOK {
		failing = append(failing, "listener: "+rep.Checks.Listener)
	}
	return fmt.Errorf("healthcheck: edge is not ready (%s): %s", rep.Status, strings.Join(failing, "; "))
}

// getMetrics GETs path from the metrics listener at addr and returns the
// answer's status and body.
func getMetrics(addr, path string) (int, []byte, error) {
	client := &http.Client{Timeout: 5 * time.Second}
	resp, err := client.Get("http://" + addr + path)
	if err != nil {
		return 0, nil, fmt.Errorf("no edge answers on %s: %w; when serve or relay was given --metrics-listen, give this command the same address or set CLOUDFIELD_EDGE_METRICS_LISTEN for both", addr, err)
	}
	defer resp.Body.Close() //nolint:errcheck // read-only
	body, err := io.ReadAll(io.LimitReader(resp.Body, 64<<10))
	if err != nil {
		return 0, nil, fmt.Errorf("GET http://%s%s: %w", addr, path, err)
	}
	return resp.StatusCode, body, nil
}

const relaysUsage = `usage: %s relays list [--metrics-listen <addr>] [--json]

Lists the regional relays of the edge on this machine, from its /readyz:
each one's state as the edge last probed it, with the reason when it is
down, the servers that chose it and the connections it carries.
`

func relays(args []string, getenv func(string) string, stdout io.Writer) error {
	if len(args) == 0 || args[0] != "list" {
		_, _ = fmt.Fprintf(os.Stderr, relaysUsage, commandName)
		return errUsage
	}
	fs := flag.NewFlagSet(commandName+" relays list", flag.ContinueOnError)
	addr := fs.String("metrics-listen", metricsListenDefault(getenv), "the --metrics-listen of the edge")
	asJSON := fs.Bool("json", false, "print the list as JSON")
	if err := fs.Parse(args[1:]); err != nil {
		return err
	}
	if fs.NArg() != 0 {
		return fmt.Errorf("unexpected argument %q", fs.Arg(0))
	}
	if err := checkLoopback("--metrics-listen", *addr); err != nil {
		return err
	}
	_, body, err := getMetrics(*addr, "/readyz")
	if err != nil {
		return fmt.Errorf("relays: %w", err)
	}
	var rep readyReport
	if err = json.Unmarshal(body, &rep); err != nil {
		return fmt.Errorf("relays: GET http://%s/readyz: %w", *addr, err)
	}
	if rep.Servers == nil {
		return fmt.Errorf("relays: %s is the metrics listener of a regional relay; run %s relays list on the edge's host", *addr, commandName)
	}
	if *asJSON {
		if rep.Relays == nil {
			rep.Relays = []relay.Regional{}
		}
		return json.NewEncoder(stdout).Encode(rep.Relays)
	}
	if len(rep.Relays) == 0 {
		_, err = fmt.Fprintln(stdout, "this edge lists no regional relays; list them in --regional-relays (CLOUDFIELD_EDGE_REGIONAL_RELAYS) and restart it")
		return err
	}
	w := tabwriter.NewWriter(stdout, 0, 0, 2, ' ', 0)
	fmt.Fprintln(w, "REGIONAL RELAY\tSTATE\tSERVERS\tCONNECTIONS\tREASON") //nolint:errcheck // Flush reports it
	for _, g := range rep.Relays {
		fmt.Fprintf(w, "%s\t%s\t%d\t%d\t%s\n", g.Origin, g.State, g.Servers, g.Connections, printable(g.Reason)) //nolint:errcheck // Flush reports it
	}
	return w.Flush()
}

var labelEscaper = strings.NewReplacer(`\`, `\\`, `"`, `\"`, "\n", `\n`)

func writeMetrics(w io.Writer, m relay.Metrics, githubErrors uint64, deviceLogins map[string]uint64, retired []edge.RetiredRequest) {
	throttled, draining := 0, 0
	if m.Throttled {
		throttled = 1
	}
	if m.Draining {
		draining = 1
	}
	_, _ = fmt.Fprintf(w, `# HELP cloudfield_edge_servers Servers holding a control channel.
# TYPE cloudfield_edge_servers gauge
cloudfield_edge_servers{state="claimed"} %d
cloudfield_edge_servers{state="unclaimed"} %d
# HELP cloudfield_edge_splices Relayed connections with both ends attached at the edge.
# TYPE cloudfield_edge_splices gauge
cloudfield_edge_splices %d
# HELP cloudfield_edge_mcp_waiting Connector requests waiting for a connection of their server or for it to enroll again.
# TYPE cloudfield_edge_mcp_waiting gauge
cloudfield_edge_mcp_waiting %d
# HELP cloudfield_edge_relayed_bytes_total Bytes the edge relayed since it started.
# TYPE cloudfield_edge_relayed_bytes_total counter
cloudfield_edge_relayed_bytes_total %d
# HELP cloudfield_edge_egress_month_bytes Bytes the edge and, as its probes found, its regional relays sent this calendar month (UTC).
# TYPE cloudfield_edge_egress_month_bytes gauge
cloudfield_edge_egress_month_bytes %d
# HELP cloudfield_edge_throttled 1 when the monthly egress budget is spent.
# TYPE cloudfield_edge_throttled gauge
cloudfield_edge_throttled %d
# HELP cloudfield_edge_draining 1 once the edge is stopping and draining its servers.
# TYPE cloudfield_edge_draining gauge
cloudfield_edge_draining %d
# HELP cloudfield_edge_github_errors_total Calls to GitHub that failed since the edge started.
# TYPE cloudfield_edge_github_errors_total counter
cloudfield_edge_github_errors_total %d
# HELP cloudfield_edge_servers_by_protocol Servers holding a control channel by negotiated protocol version.
# TYPE cloudfield_edge_servers_by_protocol gauge
`, m.Servers, m.UnclaimedServers, m.Splices, m.MCPWaiting, m.BytesRelayed, m.EgressThisMonth, throttled, draining, githubErrors)
	for _, v := range slices.Sorted(maps.Keys(m.ServersByProtocol)) {
		_, _ = fmt.Fprintf(w, "cloudfield_edge_servers_by_protocol{version=\"%d\"} %d\n", v, m.ServersByProtocol[v])
	}
	writeRefusals(w, "Refused connections and enrollments by reason.", m.Refusals)
	_, _ = fmt.Fprint(w, `# HELP cloudfield_edge_servers_by_origin Servers holding a control channel by the relay origin they enrolled at.
# TYPE cloudfield_edge_servers_by_origin gauge
`)
	for _, o := range slices.Sorted(maps.Keys(m.ServersByOrigin)) {
		_, _ = fmt.Fprintf(w, "cloudfield_edge_servers_by_origin{origin=\"%s\"} %d\n", labelEscaper.Replace(o), m.ServersByOrigin[o])
	}
	_, _ = fmt.Fprint(w, `# HELP cloudfield_edge_device_logins_total Device sign-ins since the edge started by the sign-in origin they completed on.
# TYPE cloudfield_edge_device_logins_total counter
`)
	for _, o := range slices.Sorted(maps.Keys(deviceLogins)) {
		_, _ = fmt.Fprintf(w, "cloudfield_edge_device_logins_total{origin=\"%s\"} %d\n", labelEscaper.Replace(o), deviceLogins[o])
	}
	_, _ = fmt.Fprint(w, `# HELP cloudfield_edge_connector_requests_total Connector requests since the edge started by the relay origin they came in on and the protocol version of the server they were for, 0 when it was not connected.
# TYPE cloudfield_edge_connector_requests_total counter
`)
	keys := slices.SortedFunc(maps.Keys(m.ConnectorRequests), func(a, b relay.ConnectorKey) int {
		return cmp.Or(strings.Compare(a.Origin, b.Origin), cmp.Compare(a.Protocol, b.Protocol))
	})
	for _, k := range keys {
		_, _ = fmt.Fprintf(w, "cloudfield_edge_connector_requests_total{origin=\"%s\",protocol=\"%d\"} %d\n",
			labelEscaper.Replace(k.Origin), k.Protocol, m.ConnectorRequests[k])
	}
	if len(m.Regionals) > 0 {
		_, _ = fmt.Fprint(w, `# HELP cloudfield_edge_regional_relay_up 1 when the edge's latest probe found the regional relay up.
# TYPE cloudfield_edge_regional_relay_up gauge
`)
		onEdge := m.Servers + m.UnclaimedServers
		for _, g := range m.Regionals {
			up := 0
			if g.State == relay.RegionalUp {
				up = 1
			}
			_, _ = fmt.Fprintf(w, "cloudfield_edge_regional_relay_up{relay=\"%s\"} %d\n", labelEscaper.Replace(g.Origin), up)
			onEdge -= g.Servers
		}
		_, _ = fmt.Fprintf(w, `# HELP cloudfield_edge_servers_by_regional_relay Servers holding a control channel by the regional relay they chose last, "edge" for none.
# TYPE cloudfield_edge_servers_by_regional_relay gauge
cloudfield_edge_servers_by_regional_relay{relay="edge"} %d
`, onEdge)
		for _, g := range m.Regionals {
			_, _ = fmt.Fprintf(w, "cloudfield_edge_servers_by_regional_relay{relay=\"%s\"} %d\n", labelEscaper.Replace(g.Origin), g.Servers)
		}
		_, _ = fmt.Fprint(w, `# HELP cloudfield_edge_carried_connections Connections the edge handed to the regional relay that have not ended.
# TYPE cloudfield_edge_carried_connections gauge
`)
		for _, g := range m.Regionals {
			_, _ = fmt.Fprintf(w, "cloudfield_edge_carried_connections{relay=\"%s\"} %d\n", labelEscaper.Replace(g.Origin), g.Connections)
		}
		_, _ = fmt.Fprint(w, `# HELP cloudfield_edge_handoffs_total Connections handed to the regional relay since the edge started.
# TYPE cloudfield_edge_handoffs_total counter
`)
		for _, g := range m.Regionals {
			_, _ = fmt.Fprintf(w, "cloudfield_edge_handoffs_total{relay=\"%s\"} %d\n", labelEscaper.Replace(g.Origin), g.Handoffs)
		}
	}
	if len(retired) == 0 {
		return
	}
	_, _ = fmt.Fprint(w, `# HELP cloudfield_edge_retired_requests_total Requests since the edge started to a host of a retired pair, by that host's origin and the kind of path: server, client, connector or browser.
# TYPE cloudfield_edge_retired_requests_total counter
`)
	for _, r := range retired {
		_, _ = fmt.Fprintf(w, "cloudfield_edge_retired_requests_total{origin=\"%s\",kind=\"%s\"} %d\n", labelEscaper.Replace(r.Origin), r.Kind, r.Count)
	}
}

func writeRefusals(w io.Writer, help string, refusals map[string]uint64) {
	_, _ = fmt.Fprintf(w, `# HELP cloudfield_edge_refusals_total %s
# TYPE cloudfield_edge_refusals_total counter
`, help)
	for _, r := range slices.Sorted(maps.Keys(refusals)) {
		_, _ = fmt.Fprintf(w, "cloudfield_edge_refusals_total{reason=\"%s\"} %d\n", labelEscaper.Replace(r), refusals[r])
	}
}
