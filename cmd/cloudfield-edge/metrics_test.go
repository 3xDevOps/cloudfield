package main

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/3xDevOps/cloudfield/internal/edge/relay"
	edge "github.com/3xDevOps/cloudfield/internal/edge/service"
)

// TestReadiness follows /readyz and healthcheck --ready through a life:
// starting while a check fails before the edge was ready, ready, unready
// when a check fails after, draining once shutdown starts, and the
// database's own error once it is closed.
func TestReadiness(t *testing.T) {
	svc, err := edge.New(edge.Config{
		DataDir: t.TempDir(), SigninOrigin: "http://localhost:8080", RelayOrigin: "http://127.0.0.1:8080",
		GitHub: &edge.OAuthApp{ClientID: "fake-client-id", ClientSecret: fakeSecret},
	})
	if err != nil {
		t.Fatal(err)
	}
	rl, err := relay.New(context.Background(), svc.RelayConfig(0))
	if err != nil {
		t.Fatal(err)
	}
	svc.SetLink(rl)
	var listener listenerState
	srv := httptest.NewServer(metricsHandler(svc, rl, &listener))
	defer srv.Close()
	addr := strings.TrimPrefix(srv.URL, "http://")
	check := func() (readyReport, int, error) {
		t.Helper()
		resp, getErr := http.Get(srv.URL + "/readyz")
		if getErr != nil {
			t.Fatal(getErr)
		}
		defer resp.Body.Close() //nolint:errcheck // read-only
		var rep readyReport
		if decodeErr := json.NewDecoder(resp.Body).Decode(&rep); decodeErr != nil {
			t.Fatal(decodeErr)
		}
		var out bytes.Buffer
		return rep, resp.StatusCode, healthcheck([]string{"--ready", "--metrics-listen", addr}, func(string) string { return "" }, &out)
	}

	reason := "accept tcp: use of closed network connection"
	listener.stopped.Store(&reason)
	rep, code, err := check()
	if code != http.StatusServiceUnavailable || rep.Status != statusStarting || rep.Checks.Listener != reason ||
		err == nil || !strings.Contains(err.Error(), "edge is not ready (starting): listener: "+reason) {
		t.Fatalf("edge never ready: %d %+v, healthcheck --ready: %v", code, rep, err)
	}
	listener.stopped.Store(nil)
	rep, code, err = check()
	if code != http.StatusOK || rep.Status != statusReady || rep.Checks.DB != checkOK || rep.Protocol.Version == 0 || err != nil {
		t.Fatalf("running edge: %d %+v, healthcheck --ready: %v", code, rep, err)
	}
	listener.stopped.Store(&reason)
	if rep, code, _ = check(); code != http.StatusServiceUnavailable || rep.Status != statusUnready {
		t.Fatalf("listener stopped after the edge was ready: %d %+v", code, rep)
	}
	listener.stopped.Store(nil)
	var out bytes.Buffer
	if err = healthcheck([]string{"--json", "--metrics-listen", addr}, func(string) string { return "" }, &out); err != nil || !strings.Contains(out.String(), `"status":"ready"`) {
		t.Fatalf("healthcheck --json: %v\n%s", err, out.String())
	}

	if err = rl.Shutdown(context.Background()); err != nil {
		t.Fatal(err)
	}
	rep, code, err = check()
	if code != http.StatusServiceUnavailable || rep.Status != statusDraining || !rep.Checks.Draining ||
		err == nil || !strings.Contains(err.Error(), "edge is not ready (draining): draining") {
		t.Fatalf("draining edge: %d %+v, healthcheck --ready: %v", code, rep, err)
	}
	if err = healthcheck([]string{"--metrics-listen", addr}, func(string) string { return "" }, &out); err != nil {
		t.Fatalf("liveness of a draining edge: %v", err)
	}

	if err = svc.Close(); err != nil {
		t.Fatal(err)
	}
	rep, _, err = check()
	if !strings.Contains(rep.Checks.DB, "database is closed") || err == nil || !strings.Contains(err.Error(), "db: "+rep.Checks.DB) {
		t.Fatalf("closed database: %+v, healthcheck --ready: %v", rep, err)
	}
	if rep = readiness(t.Context(), func(context.Context) error { return errors.New("") }, false, checkOK, true); rep.Status != statusUnready {
		t.Fatalf("a database check that failed with an empty error: %+v", rep)
	}
}

func TestMetricsPerOrigin(t *testing.T) {
	var out bytes.Buffer
	writeMetrics(&out, relay.Metrics{
		ServersByOrigin: map[string]int{"https://edge.example.test": 2, "https://edge.example.net": 0},
		ConnectorRequests: map[relay.ConnectorKey]uint64{
			{Origin: "https://edge.example.test", Protocol: 5}: 3, {Origin: "https://edge.example.net", Protocol: 0}: 1,
		},
	}, 0, map[string]uint64{"https://auth.example.test": 4}, nil)
	if strings.Contains(out.String(), "cloudfield_edge_retired_requests_total") {
		t.Errorf("metrics without a retired pair name cloudfield_edge_retired_requests_total:\n%s", out.String())
	}
	for _, line := range []string{
		`cloudfield_edge_servers_by_origin{origin="https://edge.example.net"} 0`,
		`cloudfield_edge_servers_by_origin{origin="https://edge.example.test"} 2`,
		`cloudfield_edge_device_logins_total{origin="https://auth.example.test"} 4`,
		`cloudfield_edge_connector_requests_total{origin="https://edge.example.net",protocol="0"} 1`,
		`cloudfield_edge_connector_requests_total{origin="https://edge.example.test",protocol="5"} 3`,
	} {
		if !strings.Contains(out.String(), line+"\n") {
			t.Errorf("metrics lack %s:\n%s", line, out.String())
		}
	}
}

func TestMetricsRetired(t *testing.T) {
	var out bytes.Buffer
	writeMetrics(&out, relay.Metrics{}, 0, nil, []edge.RetiredRequest{
		{Origin: "https://auth.example.test", Kind: edge.RetiredBrowser, Count: 2},
		{Origin: "https://edge.example.test", Kind: edge.RetiredServer, Count: 1},
	})
	want := `# HELP cloudfield_edge_retired_requests_total Requests since the edge started to a host of a retired pair, by that host's origin and the kind of path: server, client, connector or browser.
# TYPE cloudfield_edge_retired_requests_total counter
cloudfield_edge_retired_requests_total{origin="https://auth.example.test",kind="browser"} 2
cloudfield_edge_retired_requests_total{origin="https://edge.example.test",kind="server"} 1
`
	if !strings.HasSuffix(out.String(), want) {
		t.Errorf("metrics end with:\n%s\nwant\n%s", out.String(), want)
	}
}

// TestMetricsUnderBothNames: /metrics writes every series as written, then
// again under cloudfield_edge_; a label value keeps what it holds.
func TestMetricsUnderBothNames(t *testing.T) {
	const written = `# HELP cloudfield_edge_refusals_total Refused connections by reason.
# TYPE cloudfield_edge_refusals_total counter
cloudfield_edge_refusals_total{reason="cloudfield_edge_x"} 2
`
	srv := httptest.NewServer(probeHandler(nil, func(w io.Writer) { _, _ = io.WriteString(w, written) }))
	defer srv.Close()
	resp, err := http.Get(srv.URL + "/metrics")
	if err != nil {
		t.Fatal(err)
	}
	body, err := io.ReadAll(resp.Body)
	_ = resp.Body.Close()
	want := written + `# HELP cloudfield_edge_refusals_total Refused connections by reason.
# TYPE cloudfield_edge_refusals_total counter
cloudfield_edge_refusals_total{reason="cloudfield_edge_x"} 2
`
	if err != nil || string(body) != want {
		t.Errorf("/metrics: %v\n%s\nwant\n%s", err, body, want)
	}
}

// TestRelaysList reads an edge's regional relays from its /readyz, as
// cloudfield-edge relays list does: a table, the same list as JSON, and a
// line naming the setting when the edge lists none. A relay answering
// as a compromised one might, with a fingerprint of nearly all the probe
// reads, each byte one /readyz escapes to six, gets a reason cut short,
// and leaves relays list and healthcheck --ready working. /metrics
// exports their gauges, and only while the edge lists some.
func TestRelaysList(t *testing.T) {
	gone := httptest.NewServer(nil)
	gone.Close()
	hostile := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		_, _ = io.WriteString(w, `{"fingerprint":"`+strings.Repeat("<", 65000)+`"}`)
	}))
	defer hostile.Close()
	for _, listed := range [][]string{{gone.URL, hostile.URL}, nil} {
		svc, err := edge.New(edge.Config{
			DataDir: t.TempDir(), SigninOrigin: "http://localhost:8080", RelayOrigin: "http://127.0.0.1:8080",
			GitHub: &edge.OAuthApp{ClientID: "fake-client-id", ClientSecret: fakeSecret},
		})
		if err != nil {
			t.Fatal(err)
		}
		cfg := svc.RelayConfig(0)
		cfg.RegionalRelays = listed
		rl, err := relay.New(context.Background(), cfg)
		if err != nil {
			t.Fatal(err)
		}
		svc.SetLink(rl)
		srv := httptest.NewServer(metricsHandler(svc, rl, &listenerState{}))
		t.Cleanup(func() {
			srv.Close()
			_ = rl.Shutdown(context.Background())
			_ = svc.Close()
		})
		addr := strings.TrimPrefix(srv.URL, "http://")
		list := func(args ...string) string {
			t.Helper()
			var out bytes.Buffer
			if listErr := relays(append([]string{"list", "--metrics-listen", addr}, args...), func(string) string { return "" }, &out); listErr != nil {
				t.Fatal(listErr)
			}
			return out.String()
		}
		resp, err := http.Get(srv.URL + "/metrics")
		if err != nil {
			t.Fatal(err)
		}
		metrics, err := io.ReadAll(resp.Body)
		_ = resp.Body.Close()
		if err != nil {
			t.Fatal(err)
		}
		if listed == nil {
			if got := list(); got != "this edge lists no regional relays; list them in --regional-relays (CLOUDFIELD_EDGE_REGIONAL_RELAYS) and restart it\n" {
				t.Errorf("relays list without relays: %q", got)
			}
			if got := list("--json"); got != "[]\n" {
				t.Errorf("relays list --json without relays: %q", got)
			}
			if strings.Contains(string(metrics), "regional_relay") {
				t.Errorf("metrics of an edge without regional relays:\n%s", metrics)
			}
			continue
		}
		for deadline := time.Now().Add(5 * time.Second); strings.Contains(list(), "not probed yet"); {
			if time.Now().After(deadline) {
				t.Fatalf("no probe of %v within 5s:\n%s", listed, list())
			}
			time.Sleep(10 * time.Millisecond)
		}
		lines := strings.Split(strings.TrimSpace(list()), "\n")
		if len(lines) != 3 || strings.Join(strings.Fields(lines[0]), " ") != "REGIONAL RELAY STATE SERVERS CONNECTIONS REASON" ||
			!slices.Equal(strings.Fields(lines[1])[:4], []string{gone.URL, relay.RegionalDown, "0", "0"}) ||
			!slices.Equal(strings.Fields(lines[2])[:4], []string{hostile.URL, relay.RegionalDown, "0", "0"}) {
			t.Errorf("relays list:\n%s", strings.Join(lines, "\n"))
		}
		var got []relay.Regional
		if err := json.Unmarshal([]byte(list("--json")), &got); err != nil || len(got) != 2 || got[0].Origin != gone.URL ||
			got[0].State != relay.RegionalDown || !strings.Contains(got[0].Reason, "connection refused") ||
			!strings.HasPrefix(got[1].Reason, `other edge key: the relay holds "<<<`) || !strings.HasSuffix(got[1].Reason, "<...") {
			t.Errorf("relays list --json: %+v %v", got, err)
		}
		if err := healthcheck([]string{"--ready", "--json", "--metrics-listen", addr}, func(string) string { return "" }, io.Discard); err != nil {
			t.Errorf("healthcheck --ready --json: %v", err)
		}
		for _, line := range []string{
			`cloudfield_edge_regional_relay_up{relay="` + gone.URL + `"} 0`,
			`cloudfield_edge_servers_by_regional_relay{relay="edge"} 0`,
			`cloudfield_edge_servers_by_regional_relay{relay="` + gone.URL + `"} 0`,
		} {
			if !strings.Contains(string(metrics), line+"\n") {
				t.Errorf("metrics lack %s:\n%s", line, metrics)
			}
		}
	}
}

func TestMetricsRegionalRelays(t *testing.T) {
	var out bytes.Buffer
	writeMetrics(&out, relay.Metrics{Servers: 4, UnclaimedServers: 1, Regionals: []relay.Regional{
		{Origin: "https://relay-eu.example.test", State: relay.RegionalUp, Servers: 2, Connections: 3, Handoffs: 40},
		{Origin: "https://relay-us.example.test", State: relay.RegionalDown, Reason: "draining", Servers: 1, Handoffs: 7},
	}}, 0, nil, nil)
	want := `# HELP cloudfield_edge_regional_relay_up 1 when the edge's latest probe found the regional relay up.
# TYPE cloudfield_edge_regional_relay_up gauge
cloudfield_edge_regional_relay_up{relay="https://relay-eu.example.test"} 1
cloudfield_edge_regional_relay_up{relay="https://relay-us.example.test"} 0
# HELP cloudfield_edge_servers_by_regional_relay Servers holding a control channel by the regional relay they chose last, "edge" for none.
# TYPE cloudfield_edge_servers_by_regional_relay gauge
cloudfield_edge_servers_by_regional_relay{relay="edge"} 2
cloudfield_edge_servers_by_regional_relay{relay="https://relay-eu.example.test"} 2
cloudfield_edge_servers_by_regional_relay{relay="https://relay-us.example.test"} 1
# HELP cloudfield_edge_carried_connections Connections the edge handed to the regional relay that have not ended.
# TYPE cloudfield_edge_carried_connections gauge
cloudfield_edge_carried_connections{relay="https://relay-eu.example.test"} 3
cloudfield_edge_carried_connections{relay="https://relay-us.example.test"} 0
# HELP cloudfield_edge_handoffs_total Connections handed to the regional relay since the edge started.
# TYPE cloudfield_edge_handoffs_total counter
cloudfield_edge_handoffs_total{relay="https://relay-eu.example.test"} 40
cloudfield_edge_handoffs_total{relay="https://relay-us.example.test"} 7
`
	if !strings.HasSuffix(out.String(), want) {
		t.Errorf("metrics end with:\n%s\nwant\n%s", out.String(), want)
	}
}
