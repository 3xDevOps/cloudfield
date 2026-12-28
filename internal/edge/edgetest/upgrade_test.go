//go:build edgeupgrade

package edgetest

import (
	"bufio"
	"bytes"
	"crypto/ecdsa"
	"crypto/ed25519"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/x509"
	"crypto/x509/pkix"
	"encoding/base64"
	"encoding/json"
	"encoding/pem"
	"errors"
	"fmt"
	"io"
	"math/big"
	"net"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/3xDevOps/cloudfield/internal/domain"
	edgeproto "github.com/3xDevOps/cloudfield/internal/edge/proto"
	"github.com/3xDevOps/cloudfield/internal/protocol"
	"github.com/3xDevOps/cloudfield/internal/selfupdate"
)

// Base images the test pulls, pinned like every image this repository runs.
const (
	registryImage = "registry:3@sha256:ddf754342cfc8acc51a56d5d0ab6af06826461864460636d8bd5c546dab2a7b8"
	nginxImage    = "nginx:1.29-alpine@sha256:5616878291a2eed594aee8db4dade5878cf7edcb475e59193904b198d9b830de"
)

// This tree's test builds are stable releases v99.0.<n> at build
// qualifyBuild+n, above any release, so the updater never refuses one as
// a downgrade.
const (
	qualifyVersion = "v99.0."
	qualifyBuild   = 9000000
)

// qualifyKey signs the manifests of this tree's test builds, which trust
// it beside the release keys, so their own release-check verifies the
// signed channel and build the fake GitHub serves.
var qualifyKey = ed25519.NewKeyFromSeed(bytes.Repeat([]byte{0x71}, ed25519.SeedSize))

// switchWait bounds how long servers take to reconnect after a switch.
const switchWait = 2 * time.Minute

// edgeImage is one cloudfield-edge image in the test registry.
type edgeImage struct {
	version string
	digest  string
	// schema and floor are what its version --json reports.
	schema, floor int
	// build is the build it was built with, 0 for none.
	build int
}

// migrationStep is a migration a test build appends to the edge store's.
type migrationStep struct {
	floor int
	sql   string
}

// qualify is the host of TestEdgeUpgrade: a registry, a proxy network
// with a proxy container, the Compose directory of
// packaging/edge/compose.yaml and the updater's environment.
type qualify struct {
	t        *testing.T
	root     string
	work     string
	docker   string
	registry string
	network  string
	// front is the proxy's published address for the edge.
	front  string
	dir    string
	env    []string
	github *fakeGitHub
	h      *harness
	// fingerprint is the edge key's, which every release must keep.
	fingerprint string
	// releases holds each release's signed digest and, for this tree's
	// builds, manifest; signed names those builds by digest. Both are
	// shared by every starting point, like the registry.
	releases, signed string

	// fetches counts the requests for each release's manifest, and
	// withdrawn holds releases whose manifests the fake GitHub answers 404
	// for.
	mu        sync.Mutex
	fetches   map[string]int
	withdrawn map[string]bool
}

// qualifyTLS is one certificate for the edge's two origins, the regional
// relay's and GitHub's two hosts, trusted by the edge, the updater's curl
// and this process, which reads its roots once, so every starting point
// shares it.
type qualifyTLS struct {
	cert, key []byte
	ca        string
}

// TestEdgeUpgrade qualifies an edge upgrade against real containers, as
// docs/testing.md, "Edge upgrade qualification", describes: from each
// release a channel's hosts run, with accounts and claimed servers, to
// this tree beside a regional relay, and from the first of them on through
// a failed release, a release that migrates and fails, an additive
// migration and a rollback onto the migrated database, an update and a
// rollback of the relay, and the previous release's server on the new
// edge.
func TestEdgeUpgrade(t *testing.T) {
	if os.Geteuid() != 0 {
		t.Fatal("TestEdgeUpgrade needs root: the edge's data directory belongs to uid 65532 (sudo make test-edge-upgrade)")
	}
	root := strings.TrimSpace(mustOutput(t, "git", "rev-parse", "--show-toplevel"))
	starts := startingPoints(t, root, os.Getenv("EDGE_QUALIFY_CHANNEL"))
	work := t.TempDir()
	cert, key := selfSigned(t, "localhost", "127.0.0.1", "github.com", "api.github.com", relayHost)
	tls := qualifyTLS{cert: cert, key: key, ca: filepath.Join(work, "ca.pem")}
	if err := os.WriteFile(tls.ca, cert, 0o444); err != nil {
		t.Fatal(err)
	}
	t.Setenv("SSL_CERT_FILE", tls.ca)
	lab := newLab(t, root)
	imgs := lab.thisTree()
	for i, s := range starts {
		if !t.Run(s.tag, func(t *testing.T) { qualifyFrom(t, tls, lab, imgs, s, i == 0) }) {
			return
		}
	}
}

// builds are this tree's test releases: a is this tree, f fails its
// migration, mf raises the floor and then fails, and m migrates.
type builds struct{ a, f, mf, m edgeImage }

// newLab starts the registry every starting point pushes to, and the
// directories of the releases built into it.
func newLab(t *testing.T, root string) *qualify {
	lab := &qualify{t: t, root: root, work: t.TempDir()}
	var err error
	if lab.docker, err = exec.LookPath("docker"); err != nil {
		t.Fatal(err)
	}
	registry := fmt.Sprintf("cloudfield-edge-qualify-%d-registry", os.Getpid())
	lab.dockerRun("run", "-d", "--name", registry, "-p", "127.0.0.1::5000", registryImage)
	t.Cleanup(func() { _, _ = lab.run(lab.docker, "rm", "-f", "-v", registry) })
	lab.registry = lab.dockerRun("port", registry, "5000/tcp")
	t.Cleanup(func() {
		ids, _ := lab.run(lab.docker, "image", "ls", "-q", lab.registry+"/cloudfield-edge")
		for _, id := range strings.Fields(ids) {
			_, _ = lab.run(lab.docker, "image", "rm", "-f", id)
		}
	})
	lab.releases, lab.signed = filepath.Join(lab.work, "releases"), filepath.Join(lab.work, "signed")
	lab.mkdir(lab.releases, 0o755)
	lab.mkdir(lab.signed, 0o755)
	return lab
}

// thisTree builds and signs this tree's test releases once for every
// starting point.
func (q *qualify) thisTree() builds {
	q.t.Helper()
	a := q.signedBuild(1, q.patched(qualifyVersion+"1"), "")
	failing := "INSERT INTO qualify_missing VALUES (1)"
	return builds{
		a: a,
		f: q.signedBuild(2, q.patched(qualifyVersion+"2", migrationStep{a.schema + 1, failing}), a.version),
		mf: q.signedBuild(3, q.patched(qualifyVersion+"3",
			migrationStep{a.schema + 1, "CREATE TABLE qualify_raised (id INTEGER PRIMARY KEY)"},
			migrationStep{a.schema + 2, failing}), a.version),
		m: q.signedBuild(4, q.patched(qualifyVersion+"4",
			migrationStep{a.floor, "CREATE TABLE qualify_additive (id INTEGER PRIMARY KEY)"}), a.version),
	}
}

// qualifyFrom updates an edge from prev to this tree. With full it then
// goes through the failing, migrating and rollback releases.
func qualifyFrom(t *testing.T, tls qualifyTLS, lab *qualify, imgs builds, prev start, full bool) {
	q := newQualify(t, tls, lab)
	a, f, mf, m := imgs.a, imgs.f, imgs.mf, imgs.m
	prevTag := prev.tag
	worktree := filepath.Join(q.work, "previous")
	q.git("worktree", "add", "--detach", worktree, prevTag)
	t.Cleanup(func() { _, _ = q.run("git", "-C", q.root, "worktree", "remove", "--force", worktree) })
	peer := make(chan string, 1)
	go func() { peer <- q.buildPreviousServer(worktree) }()

	prevImg := q.build(prevTag, worktree, prev.build)

	q.setDigest(prevImg.digest)
	q.compose("up", "-d", "--wait", "cloudfield-edge")
	info := q.edgeInfo()
	q.fingerprint = info.Fingerprint
	t.Logf("%s runs with edge key %s", prevTag, q.fingerprint)
	q.h = &harness{t: t, github: q.github, signinURL: q.originFor("localhost"), relayURL: q.originFor("127.0.0.1")}
	clients := q.h.login(alice, bob)
	servers := []*serverNode{q.h.newServer(), q.h.newServer()}
	for i, s := range servers {
		q.claim(clients[i], s.id, s.claimCode(t, time.Now()))
	}
	q.requireData(prevImg, clients, servers)

	q.promote(a)
	// Started before the edge takes a, whose first probe then finds it up.
	regionalRelay := q.startRelay(tls, a, info.Key)
	q.update(0, "now running "+a.version)
	q.requireData(a, clients, servers)
	regionalRelay.require(a)
	if !full {
		q.previousServer(<-peer, worktree, clients[0])
		return
	}

	// From here the running release is this tree's, whose release-check
	// verifies the signed manifests the fake GitHub serves.
	q.promote(f)
	out := q.update(1, "rolled back to "+a.version+" after "+f.version+" failed")
	if strings.Contains(out, "restoring") {
		t.Fatalf("%s left the database at schema %d; the rollback restored it anyway", f.version, a.schema)
	}
	q.requireFetched(f.version)
	q.requireKept(a.version, f.version)
	q.requireFailed(f)
	q.requireData(a, clients, servers)
	q.requireSchema(a.schema)
	q.update(0, "skipping "+f.digest+", which failed before")

	// GitHub no longer serves the running release's manifest, as after
	// pruning; the updater orders by the copy it kept.
	q.withdraw(a.version)
	asked := q.fetched(a.version)
	q.promote(mf)
	q.update(1, "restoring /var/lib/cloudfield-edge/backups/pre-update-"+mf.version+"-")
	q.requireFetched(mf.version)
	q.requireFailed(mf)
	q.requireData(a, clients, servers)
	q.requireSchema(a.schema)

	before := q.backups(fmt.Sprintf("edge-v%d-v%d-*.db", a.schema, a.schema+1))
	q.promote(m)
	// The relay switches first, as its timer runs before the edge's;
	// require needs the edge restarted since.
	out = regionalRelay.update(0, "now running "+m.version)
	if strings.Contains(out, "backed up") {
		t.Fatalf("the regional relay's update backed up a database")
	}
	q.update(0, "now running "+m.version)
	after := q.backups(fmt.Sprintf("edge-v%d-v%d-*.db", a.schema, a.schema+1))
	if len(after) == 0 || slices.Contains(before, after[len(after)-1]) {
		t.Fatalf("%s migrated without a pre-migration backup: data/backups has %v, had %v", m.version, after, before)
	}
	if len(q.backups("pre-update-"+m.version+"-*.db")) != 1 {
		t.Fatalf("no updater backup pre-update-%s-*.db in data/backups", m.version)
	}
	q.requireData(m, clients, servers)
	q.requireSchema(a.schema + 1)
	regionalRelay.require(m)

	q.previousServer(<-peer, worktree, clients[0])

	regionalRelay.update(0, "now running "+a.version, "--rollback")
	out = q.update(0, "now running "+a.version, "--rollback")
	if strings.Contains(out, "restoring") {
		t.Fatalf("the rollback restored a backup, but %s runs on the additive schema %d", a.version, a.schema+1)
	}
	q.requireFailed(m)
	q.requireData(a, clients, servers)
	q.requireSchema(a.schema + 1)
	regionalRelay.require(a)
	if n := q.fetched(a.version) - asked; n != 0 {
		t.Fatalf("%s's manifest was requested %d times after GitHub stopped serving it; the updater must read its kept copy", a.version, n)
	}
}

func newQualify(t *testing.T, tls qualifyTLS, lab *qualify) *qualify {
	q := &qualify{t: t, work: t.TempDir(), github: newFakeGitHub(t), fetches: map[string]int{}, withdrawn: map[string]bool{},
		docker: lab.docker, root: lab.root, registry: lab.registry, releases: lab.releases, signed: lab.signed}
	// The updater execs into the container by its fixed name, so the test
	// edge cannot run beside a real one.
	if id := q.dockerRun("ps", "-aq", "--filter", "name=^cloudfield-edge$"); id != "" {
		t.Fatalf("a container named cloudfield-edge already exists (%s); TestEdgeUpgrade runs its own edge under that name. Run it on a host without an edge, or remove that container: docker rm -f cloudfield-edge", id)
	}

	q.network = fmt.Sprintf("cloudfield-edge-qualify-%d", os.Getpid())
	q.dockerRun("network", "create", q.network)
	t.Cleanup(func() { _, _ = q.run(q.docker, "network", "rm", q.network) })
	gateway := q.dockerRun("network", "inspect", "--format", "{{(index .IPAM.Config 0).Gateway}}", q.network)

	// The edge reaches GitHub at fixed URLs: the proxy answers for
	// github.com and api.github.com and forwards to the fake on the host's
	// address on the network.
	ln, err := net.Listen("tcp", net.JoinHostPort(gateway, "0"))
	if err != nil {
		t.Fatal(err)
	}
	gh := &http.Server{ReadHeaderTimeout: 10 * time.Second, Handler: http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/login/oauth/access_token" {
			r.URL.Path = "/token"
		}
		if rest, ok := strings.CutPrefix(r.URL.Path, "/"+selfupdate.Repo+"/releases/download/"); ok {
			q.serveRelease(w, rest)
			return
		}
		q.github.srv.Config.Handler.ServeHTTP(w, r)
	})}
	go func() { _ = gh.Serve(ln) }()
	t.Cleanup(func() { _ = gh.Close() })

	proxyDir := filepath.Join(q.work, "proxy")
	q.mkdir(proxyDir, 0o755)
	cert, ca := tls.cert, tls.ca
	q.write(filepath.Join(proxyDir, "cert.pem"), cert, 0o444)
	q.write(filepath.Join(proxyDir, "key.pem"), tls.key, 0o400)
	conf, err := os.ReadFile(filepath.Join("testdata", "upgrade", "nginx.conf"))
	if err != nil {
		t.Fatal(err)
	}
	q.write(filepath.Join(proxyDir, "nginx.conf"), bytes.ReplaceAll(conf, []byte("@FAKE_GITHUB@"), []byte(ln.Addr().String())), 0o444)
	proxy := q.network + "-proxy"
	q.dockerRun("run", "-d", "--name", proxy, "--network", q.network,
		"--network-alias", "github.com", "--network-alias", "api.github.com",
		"-p", "127.0.0.1::8443", "-v", proxyDir+":/etc/qualify:ro",
		"-v", filepath.Join(proxyDir, "nginx.conf")+":/etc/nginx/nginx.conf:ro", nginxImage)
	t.Cleanup(func() { _, _ = q.run(q.docker, "rm", "-f", proxy) })
	q.front = q.dockerRun("port", proxy, "8443/tcp")
	proxyIP := q.dockerRun("inspect", "--format", "{{(index .NetworkSettings.Networks \""+q.network+"\").IPAddress}}", proxy)
	_, port, _ := net.SplitHostPort(q.front)

	// packaging/edge/compose.yaml as an operator deploys it, with what
	// differs here in compose.override.yaml, which Compose merges in.
	q.dir = filepath.Join(q.work, "cloudfield-edge")
	q.mkdir(q.dir, 0o755)
	compose, err := os.ReadFile(filepath.Join(q.root, "packaging", "edge", "compose.yaml"))
	if err != nil {
		t.Fatal(err)
	}
	// An edge configured with the CLOUDFIELD_EDGE_ names must survive the update.
	compose = bytes.ReplaceAll(compose, []byte("CLOUDFIELD_EDGE_"), []byte("CLOUDFIELD_EDGE_"))
	q.write(filepath.Join(q.dir, "compose.yaml"), compose, 0o644)
	q.write(filepath.Join(q.dir, "compose.override.yaml"), fmt.Appendf(nil, `name: %s
services:
  cloudfield-edge:
    image: %s/cloudfield-edge@${CLOUDFIELD_EDGE_DIGEST:?set CLOUDFIELD_EDGE_DIGEST=sha256:<digest> in .env}
    environment:
      CLOUDFIELD_EDGE_SIGNIN_ORIGIN: https://localhost:%s
      CLOUDFIELD_EDGE_RELAY_ORIGIN: https://127.0.0.1:%s
      CLOUDFIELD_EDGE_TRUSTED_PROXIES: %s/32
      CLOUDFIELD_EDGE_GITHUB_CLIENT_ID: fake-client-id
      CLOUDFIELD_EDGE_REGIONAL_RELAYS: %s
      SSL_CERT_FILE: /run/qualify/ca.pem
    volumes:
      - ./ca.pem:/run/qualify/ca.pem:ro
    networks:
      proxy:
        aliases: [edge.qualify.test]
networks:
  proxy:
    name: %s
    external: true
`, q.network, q.registry, port, port, proxyIP, relayOrigin, q.network), 0o644)
	q.write(filepath.Join(q.dir, "ca.pem"), cert, 0o444)
	q.write(filepath.Join(q.dir, "github-client-secret"), []byte("fake-client-secret\n"), 0o400)
	q.mkdir(filepath.Join(q.dir, "data"), 0o700)
	for _, p := range []string{"data", "github-client-secret"} {
		if err := os.Chown(filepath.Join(q.dir, p), 65532, 65532); err != nil {
			t.Fatal(err)
		}
	}
	t.Cleanup(func() {
		_, _ = q.run(q.docker, "compose", "--project-directory", q.dir, "--env-file", filepath.Join(q.dir, ".env"), "down", "-v")
	})

	bin := filepath.Join(q.work, "bin")
	q.mkdir(bin, 0o755)
	for _, stub := range []string{"docker", "cosign"} {
		data, err := os.ReadFile(filepath.Join("testdata", "upgrade", stub))
		if err != nil {
			t.Fatal(err)
		}
		q.write(filepath.Join(bin, stub), data, 0o755)
	}
	promoted := filepath.Join(q.work, "promoted")
	q.mkdir(promoted, 0o755)
	config := filepath.Join(q.work, "cloudfield-edge-update.env")
	q.write(config, fmt.Appendf(nil, `CLOUDFIELD_EDGE_UPDATE_RELAY_URL=https://%s
CLOUDFIELD_EDGE_UPDATE_COMPOSE_DIR=%s
CLOUDFIELD_EDGE_UPDATE_STATE=%s
CLOUDFIELD_EDGE_UPDATE_PUBLIC_WAIT=60
`, q.front, q.dir, filepath.Join(q.work, "state")), 0o644)
	t.Cleanup(func() {
		if t.Failed() {
			for _, c := range []string{"cloudfield-edge", proxy} {
				out, _ := q.run(q.docker, "logs", "--tail", "100", c)
				t.Logf("docker logs %s:\n%s", c, out)
			}
		}
	})
	q.env = append(os.Environ(), "PATH="+bin+string(os.PathListSeparator)+os.Getenv("PATH"),
		"CLOUDFIELD_EDGE_UPDATE_CONFIG="+config, "CURL_CA_BUNDLE="+ca, "QUALIFY_DOCKER="+q.docker,
		"QUALIFY_IMAGE="+q.registry+"/cloudfield-edge", "QUALIFY_RELEASES="+q.releases, "QUALIFY_PROMOTED="+promoted,
		"QUALIFY_SIGNED="+q.signed, "QUALIFY_NETWORK="+q.network, "QUALIFY_CA="+ca)
	return q
}

func (q *qualify) run(name string, args ...string) (string, error) {
	out, err := exec.Command(name, args...).CombinedOutput()
	if err != nil {
		return string(out), fmt.Errorf("%s %s: %w\n%s", name, strings.Join(args, " "), err, out)
	}
	return strings.TrimSpace(string(out)), nil
}

func (q *qualify) mustRun(name string, args ...string) string {
	q.t.Helper()
	out, err := q.run(name, args...)
	if err != nil {
		q.t.Fatal(err)
	}
	return out
}

func (q *qualify) dockerRun(args ...string) string {
	q.t.Helper()
	return q.mustRun(q.docker, args...)
}

func (q *qualify) git(args ...string) string {
	q.t.Helper()
	return q.mustRun("git", append([]string{"-C", q.root}, args...)...)
}

func (q *qualify) compose(args ...string) {
	q.t.Helper()
	q.dockerRun(append([]string{"compose", "--project-directory", q.dir, "--env-file", filepath.Join(q.dir, ".env")}, args...)...)
}

func (q *qualify) write(path string, data []byte, mode os.FileMode) {
	q.t.Helper()
	if err := os.WriteFile(path, data, mode); err != nil {
		q.t.Fatal(err)
	}
	if err := os.Chmod(path, mode); err != nil {
		q.t.Fatal(err)
	}
}

func (q *qualify) mkdir(path string, mode os.FileMode) {
	q.t.Helper()
	if err := os.Mkdir(path, mode); err != nil {
		q.t.Fatal(err)
	}
}

// build builds images/edge/Dockerfile in context as version at build,
// labelled as a release labels it, and pushes it. Release version signs
// its digest.
func (q *qualify) build(version, context string, build int) edgeImage {
	q.t.Helper()
	ref := q.registry + "/cloudfield-edge:" + version
	start := time.Now()
	q.dockerRun("build", "-q", "-f", filepath.Join(context, "images", "edge", "Dockerfile"),
		"--build-arg", "VERSION="+version, "--build-arg", "COMMIT=qualify", "--build-arg", fmt.Sprintf("RELEASE_BUILD=%d", build),
		"--label", "org.opencontainers.image.version="+version, "-t", ref, context)
	q.dockerRun("push", "-q", ref)
	img := edgeImage{version: version, digest: q.manifestDigest(version), build: build}
	q.write(filepath.Join(q.releases, version), []byte(img.digest), 0o644)
	var v struct {
		StoreSchema      int `json:"store_schema"`
		StoreCompatFloor int `json:"store_compat_floor"`
	}
	out := q.dockerRun("run", "--rm", "--network", "none", ref, "version", "--json")
	if err := json.Unmarshal([]byte(out), &v); err != nil {
		q.t.Fatalf("%s: version --json = %s: %v", version, out, err)
	}
	img.schema, img.floor = v.StoreSchema, v.StoreCompatFloor
	q.t.Logf("built %s@%s in %s (schema %d, compat floor %d)", version, img.digest, time.Since(start).Round(time.Second), img.schema, img.floor)
	return img
}

// patched copies what images/edge/Dockerfile builds from into a new
// context, with steps appended to the edge store's migrations and
// qualifyKey trusted beside the release keys.
func (q *qualify) patched(name string, steps ...migrationStep) string {
	q.t.Helper()
	dir := filepath.Join(q.work, "src-"+name)
	for _, p := range []string{"cmd/cloudfield-edge", "internal", "wire", "images/edge"} {
		if err := os.CopyFS(filepath.Join(dir, p), os.DirFS(filepath.Join(q.root, p))); err != nil {
			q.t.Fatal(err)
		}
	}
	q.mkdir(filepath.Join(dir, "scripts"), 0o755)
	for _, p := range []string{"go.mod", "go.sum", "LICENSE", "NOTICE", "scripts/go-notices.sh"} {
		data, err := os.ReadFile(filepath.Join(q.root, p))
		if err != nil {
			q.t.Fatal(err)
		}
		q.write(filepath.Join(dir, p), data, 0o644)
	}
	var src strings.Builder
	src.WriteString("package edgestore\n\nfunc init() {\n\tmigrations = append(migrations,\n")
	for _, s := range steps {
		fmt.Fprintf(&src, "\t\tmigration{floor: %d, sql: %q},\n", s.floor, s.sql)
	}
	src.WriteString("\t)\n}\n")
	q.write(filepath.Join(dir, "internal", "edge", "store", "qualify_migrations.go"), []byte(src.String()), 0o644)
	key := base64.StdEncoding.EncodeToString(qualifyKey.Public().(ed25519.PublicKey))
	q.write(filepath.Join(dir, "internal", "selfupdate", "qualify_keys.go"), fmt.Appendf(nil,
		"package selfupdate\n\nfunc init() { releaseKeys = append(releaseKeys, mustDecodeKeys(%q)...) }\n", key), 0o644)
	return dir
}

const manifestTypes = "application/vnd.oci.image.index.v1+json, application/vnd.docker.distribution.manifest.list.v2+json, " +
	"application/vnd.oci.image.manifest.v1+json, application/vnd.docker.distribution.manifest.v2+json"

func (q *qualify) manifest(tag string) (body []byte, mediaType, digest string) {
	q.t.Helper()
	req, err := http.NewRequest(http.MethodGet, "http://"+q.registry+"/v2/cloudfield-edge/manifests/"+tag, nil)
	if err != nil {
		q.t.Fatal(err)
	}
	req.Header.Set("Accept", manifestTypes)
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		q.t.Fatal(err)
	}
	defer resp.Body.Close() //nolint:errcheck // read in full
	body, err = io.ReadAll(resp.Body)
	if err != nil || resp.StatusCode != http.StatusOK {
		q.t.Fatalf("GET manifest %s: %s %v\n%s", tag, resp.Status, err, body)
	}
	return body, resp.Header.Get("Content-Type"), resp.Header.Get("Docker-Content-Digest")
}

func (q *qualify) manifestDigest(tag string) string {
	_, _, d := q.manifest(tag)
	return d
}

// promote moves stable to img's digest byte for byte, as promote-edge.yml
// does, and records the attestation it signs.
func (q *qualify) promote(img edgeImage) {
	q.t.Helper()
	body, mediaType, _ := q.manifest(img.version)
	req, err := http.NewRequest(http.MethodPut, "http://"+q.registry+"/v2/cloudfield-edge/manifests/stable", bytes.NewReader(body))
	if err != nil {
		q.t.Fatal(err)
	}
	req.Header.Set("Content-Type", mediaType)
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		q.t.Fatal(err)
	}
	_ = resp.Body.Close()
	if resp.StatusCode != http.StatusCreated {
		q.t.Fatalf("PUT stable: %s", resp.Status)
	}
	if got := q.manifestDigest("stable"); got != img.digest {
		q.t.Fatalf("stable is %s after promoting %s", got, img.digest)
	}
	q.write(filepath.Join(q.work, "promoted", img.digest), []byte(img.version), 0o644)
}

func (q *qualify) setDigest(digest string) {
	q.write(filepath.Join(q.dir, ".env"), []byte("CLOUDFIELD_EDGE_DIGEST="+digest+"\n"), 0o644)
}

// update runs scripts/edge-update.sh for the edge with args and wants exit
// status code and want in its output.
func (q *qualify) update(code int, want string, args ...string) string {
	q.t.Helper()
	return q.runUpdater(q.env, code, want, args...)
}

// runUpdater runs scripts/edge-update.sh in env with args and wants exit
// status code and want in its output.
func (q *qualify) runUpdater(env []string, code int, want string, args ...string) string {
	q.t.Helper()
	cmd := exec.Command("sh", append([]string{filepath.Join(q.root, "scripts", "edge-update.sh")}, args...)...)
	cmd.Env = env
	start := time.Now()
	out, err := cmd.CombinedOutput()
	got := 0
	var exit *exec.ExitError
	switch {
	case errors.As(err, &exit):
		got = exit.ExitCode()
	case err != nil:
		q.t.Fatal(err)
	}
	q.t.Logf("cloudfield-edge-update %s: exit %d in %s\n%s", strings.Join(args, " "), got, time.Since(start).Round(time.Second), out)
	if got != code || !strings.Contains(string(out), want) {
		q.t.Fatalf("cloudfield-edge-update %s: exit %d, want %d with %q", strings.Join(args, " "), got, code, want)
	}
	return string(out)
}

func (q *qualify) edge(args ...string) string {
	q.t.Helper()
	return q.dockerRun(append([]string{"exec", "cloudfield-edge", "cloudfield-edge"}, args...)...)
}

func (q *qualify) originFor(host string) string {
	_, port, _ := net.SplitHostPort(q.front)
	return "https://" + host + ":" + port
}

// edgeInfo is what /v1/edge serves through the proxy.
func (q *qualify) edgeInfo() edgeproto.EdgeInfo {
	q.t.Helper()
	req, err := http.NewRequest(http.MethodGet, q.originFor("127.0.0.1")+"/v1/edge", nil)
	if err != nil {
		q.t.Fatal(err)
	}
	req.Header.Set(edgeproto.HeaderVersion, "1")
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		q.t.Fatal(err)
	}
	defer resp.Body.Close() //nolint:errcheck // decoded
	var info edgeproto.EdgeInfo
	if err := json.NewDecoder(resp.Body).Decode(&info); err != nil || info.Fingerprint == "" {
		q.t.Fatalf("GET /v1/edge: %s %v", resp.Status, err)
	}
	return info
}

// claim makes c the owner of the server id with its claim code.
func (q *qualify) claim(c *client, id, code string) {
	q.t.Helper()
	res, err := q.h.claim(c, code)
	if err != nil || res.Config.ServerID != id || res.Info.Member.Role != string(domain.RoleSuperAdmin) {
		q.t.Fatalf("%s claims %s: %+v %v", c.user.Login, id, res.Info.Member, err)
	}
}

// requireData checks that the edge runs img with the edge key, accounts
// and claimed servers it had, and that each owner reaches their server
// through it.
func (q *qualify) requireData(img edgeImage, clients []*client, servers []*serverNode) {
	q.t.Helper()
	if env, err := os.ReadFile(filepath.Join(q.dir, ".env")); err != nil || !strings.Contains(string(env), img.digest) {
		q.t.Fatalf(".env pins %q, want %s: %v", env, img.digest, err)
	}
	if v := q.edge("version"); !strings.Contains(v, img.version) {
		q.t.Fatalf("the edge reports %q, want %s", v, img.version)
	}
	if fp := q.edgeInfo().Fingerprint; fp != q.fingerprint {
		q.t.Fatalf("%s serves edge key %s, want %s", img.version, fp, q.fingerprint)
	}
	accounts, list := q.edge("accounts", "list"), q.edge("servers", "list")
	for i, c := range clients {
		if !strings.Contains(accounts, fmt.Sprintf("github:%d", c.user.ID)) {
			q.t.Fatalf("%s lost account %s:\n%s", img.version, c.user.Login, accounts)
		}
		if !strings.Contains(list, servers[i].id) {
			q.t.Fatalf("%s lost server %s:\n%s", img.version, servers[i].id, list)
		}
	}
	deadline := time.Now().Add(switchWait)
	for i, c := range clients {
		for {
			ctl, err := q.h.tryControl(c, servers[i])
			if err == nil {
				var info protocol.ServerInfoResult
				if err = ctl.Call(protocol.MethodServerInfo, struct{}{}, &info); err == nil && info.Member.Role != string(domain.RoleSuperAdmin) {
					err = fmt.Errorf("member %+v", info.Member)
				}
			}
			if err == nil {
				break
			}
			if time.Now().After(deadline) {
				q.t.Fatalf("%s does not reach server %s through %s: %v", c.user.Login, servers[i].id, img.version, err)
			}
			time.Sleep(time.Second)
		}
	}
	var rep struct {
		Status  string `json:"status"`
		Servers struct {
			Claimed int `json:"claimed"`
		} `json:"servers"`
	}
	out := q.edge("healthcheck", "--ready", "--json")
	if err := json.Unmarshal([]byte(out), &rep); err != nil || rep.Status != "ready" || rep.Servers.Claimed != len(servers) {
		q.t.Fatalf("%s: healthcheck --ready --json = %s, want ready with %d claimed servers", img.version, out, len(servers))
	}
}

func (q *qualify) requireSchema(want int) {
	q.t.Helper()
	var s struct {
		Schema int `json:"schema"`
	}
	out := q.edge("schema", "--json")
	if err := json.Unmarshal([]byte(out), &s); err != nil || s.Schema != want {
		q.t.Fatalf("schema --json = %s, want schema %d", out, want)
	}
}

func (q *qualify) requireFailed(img edgeImage) {
	q.t.Helper()
	data, err := os.ReadFile(filepath.Join(q.work, "state", "failed"))
	if err != nil || !strings.Contains(string(data), img.digest+" "+img.version+" ") {
		q.t.Fatalf("%s is not in the updater's failed list: %q %v", img.version, data, err)
	}
}

func (q *qualify) backups(pattern string) []string {
	q.t.Helper()
	found, err := filepath.Glob(filepath.Join(q.dir, "data", "backups", pattern))
	if err != nil {
		q.t.Fatal(err)
	}
	return found
}

// buildPreviousServer compiles TestPreviousServer, from the previous
// release's own previous_server_test.go, against that release's edgetest
// package in its worktree, and returns the test binary, or the error.
func (q *qualify) buildPreviousServer(worktree string) string {
	bin := filepath.Join(q.work, "previous-server.test")
	cmd := exec.Command("go", "test", "-c", "-tags", "edgeupgrade", "-o", bin, "./internal/edge/edgetest")
	cmd.Dir = worktree
	out, err := cmd.CombinedOutput()
	if err != nil {
		return fmt.Sprintf("error: go test -c in %s: %v\n%s", worktree, err, out)
	}
	return bin
}

// previousServer runs the previous release's server against the edge,
// has c claim it and reach it through the edge. A previous release whose
// server does not sign its control messages is refused the claim; c then
// claims and reaches a server of this tree instead.
func (q *qualify) previousServer(bin, worktree string, c *client) {
	q.t.Helper()
	if rest, ok := strings.CutPrefix(bin, "error: "); ok {
		q.t.Fatal(rest)
	}
	cmd := exec.Command(bin, "-test.run", "^TestPreviousServer$", "-test.v")
	cmd.Dir = filepath.Join(worktree, "internal", "edge", "edgetest")
	cmd.Env = append(os.Environ(), "CLOUDFIELD_EDGE_QUALIFY_RELAY="+q.h.relayURL)
	stdin, err := cmd.StdinPipe()
	if err != nil {
		q.t.Fatal(err)
	}
	stdout, err := cmd.StdoutPipe()
	if err != nil {
		q.t.Fatal(err)
	}
	var stderr, log bytes.Buffer
	cmd.Stderr = &stderr
	if err = cmd.Start(); err != nil {
		q.t.Fatal(err)
	}
	waited := false
	enrolled, done := make(chan string, 1), make(chan struct{})
	q.t.Cleanup(func() {
		if !waited {
			_ = cmd.Process.Kill()
			<-done
			_ = cmd.Wait()
		}
	})
	go func() {
		defer close(done)
		sc := bufio.NewScanner(stdout)
		for sc.Scan() {
			if rest, ok := strings.CutPrefix(sc.Text(), "qualify-peer: "); ok {
				enrolled <- rest
			}
			fmt.Fprintln(&log, sc.Text())
		}
	}()
	var id, code string
	select {
	case line := <-enrolled:
		id, code, _ = strings.Cut(line, " ")
	case <-done:
	case <-time.After(switchWait):
	}
	if id == "" {
		_ = cmd.Process.Kill()
		<-done
		_ = cmd.Wait()
		waited = true
		q.t.Fatalf("the previous release's server did not enroll:\n%s%s", &log, &stderr)
	}
	prevID := id
	if !signsControlMessages(worktree) {
		_, err = q.h.claim(c, code)
		wantClaimRefused(q.t, "claim of the previous release's server, which does not sign its control messages", err, edgeproto.RefusalClaimUnsigned)
		s := q.h.newServer()
		// Stopped here: the rollback's data check counts the claimed servers.
		defer s.stop()
		id, code = s.id, s.claimCode(q.t, time.Now())
	}
	q.claim(c, id, code)
	// The server reports its claim to the edge on its control connection,
	// and answers the claim without waiting for the edge to record it.
	eventually(q.t, "the edge records the claim", func() error {
		list := q.edge("servers", "list")
		for line := range strings.Lines(list) {
			if f := strings.Fields(line); len(f) > 1 && f[0] == id && f[1] == "claimed" {
				return nil
			}
		}
		return fmt.Errorf("servers list has no claimed %s:\n%s", id, list)
	})
	ctl := q.h.control(c, &serverNode{id: id})
	if info := call[protocol.ServerInfoResult](q.t, ctl, protocol.MethodServerInfo, struct{}{}); info.Member.Role != string(domain.RoleSuperAdmin) {
		q.t.Fatalf("server.info on the previous release's server = %+v", info.Member)
	}
	_ = stdin.Close()
	<-done
	waited = true
	if err := cmd.Wait(); err != nil {
		q.t.Fatalf("the previous release's server: %v\n%s%s", err, &log, &stderr)
	}
	if id != prevID {
		q.t.Logf("the previous release's server %s enrolled and was refused its claim; this tree's server %s was claimed and relayed", prevID, id)
		return
	}
	q.t.Logf("the previous release's server %s enrolled, was claimed and relayed", id)
}

// signsControlMessages reports whether the release in worktree has a
// server that signs its control messages to the edge, which a claim
// through this tree's edge needs.
func signsControlMessages(worktree string) bool {
	data, err := os.ReadFile(filepath.Join(worktree, "internal", "edge", "agent", "session.go"))
	return err == nil && bytes.Contains(data, []byte("edgeproto.SignServerFrame("))
}

// selfSigned returns a certificate for hosts, its own trust anchor, and
// its key, both PEM.
func selfSigned(t *testing.T, hosts ...string) (cert, key []byte) {
	t.Helper()
	k, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	tmpl := &x509.Certificate{
		SerialNumber:          big.NewInt(1),
		Subject:               pkix.Name{CommonName: "cloudfield edge upgrade test"},
		NotBefore:             time.Now().Add(-time.Hour),
		NotAfter:              time.Now().Add(24 * time.Hour),
		KeyUsage:              x509.KeyUsageDigitalSignature | x509.KeyUsageCertSign,
		ExtKeyUsage:           []x509.ExtKeyUsage{x509.ExtKeyUsageServerAuth},
		BasicConstraintsValid: true,
		IsCA:                  true,
	}
	for _, h := range hosts {
		if ip := net.ParseIP(h); ip != nil {
			tmpl.IPAddresses = append(tmpl.IPAddresses, ip)
		} else {
			tmpl.DNSNames = append(tmpl.DNSNames, h)
		}
	}
	der, err := x509.CreateCertificate(rand.Reader, tmpl, tmpl, &k.PublicKey, k)
	if err != nil {
		t.Fatal(err)
	}
	keyDER, err := x509.MarshalPKCS8PrivateKey(k)
	if err != nil {
		t.Fatal(err)
	}
	return pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: der}), pem.EncodeToMemory(&pem.Block{Type: "PRIVATE KEY", Bytes: keyDER})
}
