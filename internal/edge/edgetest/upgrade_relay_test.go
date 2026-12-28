//go:build edgeupgrade

package edgetest

import (
	"bytes"
	"context"
	"crypto/ed25519"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"slices"
	"time"

	edgeproto "github.com/3xDevOps/cloudfield/internal/edge/proto"
	"github.com/3xDevOps/cloudfield/internal/edge/relay"
)

// relayHost is the regional relay's name on the test network, which the
// test's certificate names, and relayOrigin is what the edge lists.
const (
	relayHost   = "relay.qualify.test"
	relayOrigin = "https://" + relayHost + ":8443"
)

// qualifyRelay is a regional relay beside the test's edge, run from
// packaging/edge/compose.relay.yaml and updated by its own updater.
type qualifyRelay struct {
	q         *qualify
	container string
	key       ed25519.PublicKey
	env       []string
}

// startRelay installs a regional relay on img for the edge key key as
// docs/edge.md describes: pin the digest, check it with the updater, and
// start it. Its certificate is the test's, put in its ACME cache.
func (q *qualify) startRelay(tls qualifyTLS, img edgeImage, key ed25519.PublicKey) *qualifyRelay {
	q.t.Helper()
	r := &qualifyRelay{q: q, container: q.network + "-relay", key: key}
	dir := filepath.Join(q.work, "relay")
	q.mkdir(dir, 0o755)
	compose, err := os.ReadFile(filepath.Join(q.root, "packaging", "edge", "compose.relay.yaml"))
	if err != nil {
		q.t.Fatal(err)
	}
	// An edge configured with the CLOUDFIELD_EDGE_ names must survive the update.
	compose = bytes.ReplaceAll(compose, []byte("CLOUDFIELD_EDGE_"), []byte("CLOUDFIELD_EDGE_"))
	q.write(filepath.Join(dir, "compose.yaml"), compose, 0o644)
	// The edge reaches the relay on the test network, so it publishes no
	// port. The updater execs into the edge's container by its fixed name,
	// so the relay's has another, which the docker stub maps to.
	q.write(filepath.Join(dir, "compose.override.yaml"), fmt.Appendf(nil, `name: %s
services:
  cloudfield-edge:
    image: %s/cloudfield-edge@${CLOUDFIELD_EDGE_DIGEST:?set CLOUDFIELD_EDGE_DIGEST=sha256:<digest> in .env}
    container_name: %s
    environment:
      CLOUDFIELD_EDGE_REGIONAL_ORIGIN: %s
      CLOUDFIELD_EDGE_PUBLIC_KEY: %s
      CLOUDFIELD_EDGE_ACME_EMAIL: qualify@example.com
      # Nothing to order from: the certificate is the test's.
      CLOUDFIELD_EDGE_ACME_DIRECTORY: https://127.0.0.1:1/directory
    ports: !reset []
    networks:
      qualify:
        aliases: [%s]
networks:
  qualify:
    name: %s
    external: true
`, r.container, q.registry, r.container, relayOrigin, base64.StdEncoding.EncodeToString(key), relayHost, q.network), 0o644)
	acme := filepath.Join(dir, "data", "acme")
	q.mkdir(filepath.Dir(acme), 0o700)
	q.mkdir(acme, 0o700)
	q.write(filepath.Join(acme, relayHost), slices.Concat(tls.key, tls.cert), 0o600)
	for _, p := range []string{filepath.Dir(acme), acme, filepath.Join(acme, relayHost)} {
		if err := os.Chown(p, 65532, 65532); err != nil {
			q.t.Fatal(err)
		}
	}
	envFile := filepath.Join(dir, ".env")
	q.write(envFile, []byte("CLOUDFIELD_EDGE_DIGEST="+img.digest+"\n"), 0o644)
	config := filepath.Join(q.work, "relay-update.env")
	q.write(config, fmt.Appendf(nil, "CLOUDFIELD_EDGE_UPDATE_COMPOSE_DIR=%s\nCLOUDFIELD_EDGE_UPDATE_STATE=%s\n",
		dir, filepath.Join(q.work, "relay-state")), 0o644)
	r.env = slices.Concat(q.env, []string{"CLOUDFIELD_EDGE_UPDATE_CONFIG=" + config, "QUALIFY_CONTAINER=" + r.container})
	t := q.t
	t.Cleanup(func() {
		if t.Failed() {
			out, _ := q.run(q.docker, "logs", "--tail", "100", r.container)
			t.Logf("docker logs %s:\n%s", r.container, out)
		}
		_, _ = q.run(q.docker, "compose", "--project-directory", dir, "--env-file", envFile, "down", "-v")
	})
	r.update(0, "verified the running "+img.version, "--check")
	q.dockerRun("compose", "--project-directory", dir, "--env-file", envFile, "up", "-d", "--wait")
	return r
}

// update runs the relay's updater as qualify.update runs the edge's.
func (r *qualifyRelay) update(code int, want string, args ...string) string {
	r.q.t.Helper()
	return r.q.runUpdater(r.env, code, want, args...)
}

// require checks that the relay serves img's release at relayOrigin with
// the edge's key, and that the edge finds it up. relays list shows the
// edge's latest probe, sent every 20 seconds, so the edge must have
// started since the relay last switched.
func (r *qualifyRelay) require(img edgeImage) {
	q := r.q
	q.t.Helper()
	ip := q.dockerRun("inspect", "--format", "{{(index .NetworkSettings.Networks \""+q.network+"\").IPAddress}}", r.container)
	var dialer net.Dialer
	client := &http.Client{Timeout: 10 * time.Second, Transport: &http.Transport{
		DisableKeepAlives: true,
		DialContext: func(ctx context.Context, network, _ string) (net.Conn, error) {
			return dialer.DialContext(ctx, network, net.JoinHostPort(ip, "8443"))
		},
	}}
	resp, err := client.Get(relayOrigin + edgeproto.PathRegionalInfo)
	if err != nil {
		q.t.Fatal(err)
	}
	defer resp.Body.Close() //nolint:errcheck // decoded
	var info edgeproto.RegionalInfo
	if err := json.NewDecoder(resp.Body).Decode(&info); err != nil || info.Release != img.version {
		q.t.Fatalf("GET %s%s: %s %+v %v, want release %s", relayOrigin, edgeproto.PathRegionalInfo, resp.Status, info, err, img.version)
	}
	if err := info.Check(relayOrigin, r.key); err != nil {
		q.t.Fatalf("the regional relay on %s: %v", img.version, err)
	}
	deadline := time.Now().Add(switchWait)
	for {
		var relays []relay.Regional
		out := q.edge("relays", "list", "--json")
		if err := json.Unmarshal([]byte(out), &relays); err == nil && len(relays) == 1 && relays[0].State == relay.RegionalUp {
			return
		}
		if time.Now().After(deadline) {
			q.t.Fatalf("the edge does not find the regional relay up after %s: relays list --json = %s", switchWait, out)
		}
		time.Sleep(time.Second)
	}
}
