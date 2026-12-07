package serverupdate

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"strings"
	"time"

	"github.com/3xDevOps/cloudfield/internal/disk"
	"github.com/3xDevOps/cloudfield/internal/selfupdate"
	"github.com/3xDevOps/cloudfield/internal/store"
	"github.com/3xDevOps/cloudfield/internal/version"
)

// ErrDowngrade is returned for a target older than the running release
// without allow_downgrade.
var ErrDowngrade = errors.New("refusing to downgrade")

// ErrPreflight is returned when the target release is not complete enough
// for a server to move to it: clients could not follow.
var ErrPreflight = errors.New("release preflight failed")

// clientAssets are what every client installs from. A server only moves
// to a release once all of them are published, because a server that is
// ahead of its clients makes them update before they can work. A release
// publishes each under this name, its aether-* name, or both: clients from
// before the rename and the io.aether.android app fetch the aether-* one.
var clientAssets = []string{
	"cloudfield-linux-amd64", "cloudfield-linux-arm64",
	"cloudfield-darwin-amd64", "cloudfield-darwin-arm64",
	"cloudfield-windows-amd64.exe", "cloudfield-windows-arm64.exe",
	"cloudfield-android.apk",
}

// Releases is the signed release feed: the newest release's manifest, and
// one tag's. The default is the repository Config.Checker reads.
type Releases interface {
	Latest(ctx context.Context) (selfupdate.Manifest, error)
	Fetch(ctx context.Context, tag string) (selfupdate.Manifest, error)
}

// repository is the release feed of the repository the checker reads.
type repository string

func (r repository) Latest(ctx context.Context) (selfupdate.Manifest, error) {
	return selfupdate.LatestManifestFrom(ctx, string(r))
}

func (r repository) Fetch(ctx context.Context, tag string) (selfupdate.Manifest, error) {
	return selfupdate.FetchManifestFrom(ctx, string(r), tag)
}

// feed is releases, or the repository at baseURL when there is none.
func feed(releases Releases, baseURL string) Releases {
	if releases != nil {
		return releases
	}
	return repository(baseURL)
}

// Plan is what moving an installation to a release needs: where it lives
// and where releases come from. The server fills it from its own state;
// `aether-server update` fills it from the config file.
type Plan struct {
	// Releases is the signed release feed. Nil reads the repository at
	// BaseURL.
	Releases Releases
	BaseURL  string
	// Self is the aether-server binary to replace, symlinks resolved.
	Self     string
	StateDir string
	// Database is the store's file, snapshotted before a release that
	// migrates it. Empty skips the snapshot.
	Database string
	// Ledger is the data filesystem's, in which the snapshot is booked
	// before a binary is replaced. Nil books nothing.
	Ledger *disk.Ledger
	// Schema reads the database's current schema version.
	Schema      func(context.Context) (int, error)
	Now         func() time.Time
	RequestedBy string
	// Rule is the automatic-updates setting applying an update the server
	// scheduled itself, "" for a member's.
	Rule string
}

func (s *Service) plan(pending store.PendingServerUpdate) Plan {
	return Plan{
		Releases:    s.cfg.Releases,
		BaseURL:     s.cfg.Checker.BaseURL(),
		Self:        s.self,
		StateDir:    s.cfg.StateDir,
		Database:    s.cfg.Database,
		Ledger:      s.cfg.Ledger,
		Schema:      s.cfg.Store.SchemaVersion,
		Now:         s.cfg.Now,
		RequestedBy: string(pending.RequestedBy),
	}
}

// anonymous asks for release assets the way a client without credentials
// does.
var anonymous = &http.Client{Timeout: 30 * time.Second, CheckRedirect: selfupdate.HTTPSOnly}

// preflight decides whether this server may move to tag, before anything
// is downloaded: the release's signed manifest, the direction, the
// database schema, and every client asset as an anonymous client sees it.
func preflight(ctx context.Context, p Plan, tag string, allowDowngrade bool) (selfupdate.Manifest, error) {
	if tag == version.Version {
		return selfupdate.Manifest{}, fmt.Errorf("%w: this server already runs %s", ErrPreflight, tag)
	}
	m, err := feed(p.Releases, p.BaseURL).Fetch(ctx, tag)
	if err != nil {
		return m, fmt.Errorf("%w: %w", ErrPreflight, retryable{err})
	}
	if older := selfupdate.Downgrade(selfupdate.Running(), m.Release()); older != nil && !allowDowngrade {
		return m, fmt.Errorf("%w: %w; pass --allow-downgrade (allow_downgrade) to install it anyway", ErrDowngrade, older)
	}
	schema, err := p.Schema(ctx)
	if err != nil {
		return m, err
	}
	if m.StoreSchema < schema {
		return m, fmt.Errorf("%w: this database is at schema %d and %s only knows schema %d; it could not open it",
			ErrDowngrade, schema, tag, m.StoreSchema)
	}
	for _, name := range clientAssets {
		listed := false
		for _, n := range []string{name, "aether-" + strings.TrimPrefix(name, "cloudfield-")} {
			asset, ok := m.Assets[n]
			if !ok {
				continue
			}
			listed = true
			url := m.AssetURL(n)
			if err := probeAsset(ctx, url, asset.Size); err != nil {
				return m, fmt.Errorf("%w: %s (%s): %w", ErrPreflight, n, url, err)
			}
		}
		if !listed {
			return m, fmt.Errorf("%w: %s does not publish %s", ErrPreflight, tag, name)
		}
	}
	return m, nil
}

// probeRetryDelay is the wait before probeAsset asks again after a
// failure of the network or the release host.
var probeRetryDelay = time.Second

// probeAsset checks that url answers an anonymous request with 200 and
// the manifest's size, asking twice when the first answer is a failure of
// the network or the host.
func probeAsset(ctx context.Context, url string, size int64) error {
	err := probeOnce(ctx, url, size)
	if !errors.As(err, new(retryable)) {
		return err
	}
	select {
	case <-ctx.Done():
		return err
	case <-time.After(probeRetryDelay):
	}
	return probeOnce(ctx, url, size)
}

// probeOnce asks HEAD first; a host that refuses HEAD gets a GET whose
// body is never read. Both ask for the uncompressed body, whose length is
// what the manifest records.
func probeOnce(ctx context.Context, url string, size int64) error {
	var last error
	for _, method := range []string{http.MethodHead, http.MethodGet} {
		req, err := http.NewRequestWithContext(ctx, method, url, nil)
		if err != nil {
			return err
		}
		req.Header.Set("Accept-Encoding", "identity")
		resp, err := anonymous.Do(req)
		if err != nil {
			if selfupdate.Transient(err) {
				return retryable{err}
			}
			return err
		}
		_ = resp.Body.Close()
		switch {
		case resp.StatusCode == http.StatusMethodNotAllowed && method == http.MethodHead:
			last = fmt.Errorf("HEAD answered %s", resp.Status)
			continue
		case resp.StatusCode >= http.StatusInternalServerError || resp.StatusCode == http.StatusTooManyRequests:
			return retryable{fmt.Errorf("%s answered %s", method, resp.Status)}
		case resp.StatusCode != http.StatusOK:
			return fmt.Errorf("%s answered %s", method, resp.Status)
		case resp.ContentLength != size:
			return fmt.Errorf("Content-Length is %d, the manifest says %d", resp.ContentLength, size)
		}
		return nil
	}
	return last
}
