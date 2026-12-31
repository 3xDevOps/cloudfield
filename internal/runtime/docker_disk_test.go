package runtime

import (
	"context"
	"errors"
	"io"
	"maps"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"testing"

	"github.com/moby/moby/api/types/build"
	"github.com/moby/moby/api/types/container"
	"github.com/moby/moby/api/types/system"
	"github.com/moby/moby/api/types/volume"
	"github.com/moby/moby/client"
)

func TestDockerStorageSharedLayersAndBindVolumes(t *testing.T) {
	api := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodGet {
			t.Errorf("storage report attempted mutation: %s %s", r.Method, r.URL.Path)
			http.Error(w, "read-only", http.StatusMethodNotAllowed)
			return
		}
		w.Header().Set("Content-Type", "application/json")
		switch {
		case strings.HasSuffix(r.URL.Path, "/system/df"):
			_, _ = io.WriteString(w, `{"LayersSize":100,"Images":[{"Id":"a","Size":100,"SharedSize":100,"Containers":1},{"Id":"b","Size":100,"SharedSize":100,"Containers":0}],"Containers":[{"Id":"c","SizeRw":30,"State":"exited"}],"Volumes":[{"Name":"home","Driver":"local","Options":{"device":"/private/member/home","o":"bind","type":"none"},"UsageData":{"Size":400,"RefCount":0}},{"Name":"data","Driver":"local","UsageData":{"Size":50,"RefCount":0}}],"BuildCache":[{"ID":"shared","Size":100,"Shared":true},{"ID":"unique","Size":20,"Shared":false}]}`)
		case strings.HasSuffix(r.URL.Path, "/info"):
			_, _ = io.WriteString(w, `{"DockerRootDir":"/private/docker"}`)
		default:
			t.Errorf("unexpected request: %s", r.URL.Path)
			http.NotFound(w, r)
		}
	}))
	defer api.Close()
	cli, err := client.New(client.WithHost("tcp://"+api.Listener.Addr().String()), client.WithAPIVersion("1.51"))
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = cli.Close() }()
	u := (&Docker{cli: cli}).StorageUsage(t.Context(), t.TempDir())
	if u.ImagesBytes == nil || *u.ImagesBytes != 100 || u.BuildCacheBytes == nil || *u.BuildCacheBytes != 20 || u.ContainersBytes == nil || *u.ContainersBytes != 30 || u.VolumesBytes == nil || *u.VolumesBytes != 50 || u.ReclaimableBytes == nil || *u.ReclaimableBytes != 100 {
		t.Fatalf("shared layers or home bind were double counted: %+v", u)
	}
	if u.TotalBytes != nil || u.SharedFilesystem != nil || !strings.Contains(u.Error, "remote daemon") || strings.Contains(u.Error, "/private") {
		t.Fatalf("remote daemon filesystem was guessed or leaked: %+v", u)
	}
}

func TestDockerStorageUnknownVolumeIsNotZero(t *testing.T) {
	u := dockerCategoryUsage(client.DiskUsageResult{Volumes: client.VolumesDiskUsage{TotalCount: 1, Items: []volume.Volume{{Driver: "local"}}}})
	if u.VolumesBytes != nil || u.ReclaimableBytes != nil || u.Error == "" {
		t.Fatalf("unknown volume usage treated as known: %+v", u)
	}
}

func TestDockerStorageUnavailableHasNoInventedTotals(t *testing.T) {
	cli, err := client.New(client.WithHost("unix://"+t.TempDir()+"/absent.sock"), client.WithAPIVersion("1.51"))
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = cli.Close() }()
	u := (&Docker{cli: cli}).StorageUsage(t.Context(), t.TempDir())
	if u.ImagesBytes != nil || u.VolumesBytes != nil || u.UsedBytes != nil || u.ReclaimableBytes != nil || !strings.Contains(u.Error, "connection failed") {
		t.Fatalf("unavailable daemon: %+v", u)
	}
}

func TestDockerStorageExclusiveBuildCacheAcrossAPIs(t *testing.T) {
	for _, total := range []int64{20, 120} {
		usage := client.DiskUsageResult{}
		usage.BuildCache.TotalSize = total
		usage.BuildCache.TotalCount = 2
		usage.BuildCache.Reclaimable = 120
		usage.BuildCache.Items = []build.CacheRecord{{Shared: true, Size: 100}, {Size: 20}}
		got := dockerCategoryUsage(usage)
		if got.BuildCacheBytes == nil || *got.BuildCacheBytes != 20 || got.ReclaimableBytes == nil || *got.ReclaimableBytes != 20 {
			t.Fatalf("aggregate %d double-counted shared cache: %+v", total, got)
		}
		usage.BuildCache.TotalCount = 3
		if got := dockerCategoryUsage(usage); got.BuildCacheBytes != nil || got.ReclaimableBytes != nil || got.Error == "" {
			t.Fatalf("incomplete records yielded known cache: %+v", got)
		}
		usage.BuildCache.TotalCount = 2
		usage.BuildCache.Items[1].Size = -1
		if got := dockerCategoryUsage(usage); got.BuildCacheBytes != nil || got.ReclaimableBytes != nil || got.Error == "" {
			t.Fatalf("unknown size yielded known cache: %+v", got)
		}
	}
}

func TestDockerFilesystemRequiresVerifiedLocalLayerStore(t *testing.T) {
	root := t.TempDir()
	if err := os.WriteFile(filepath.Join(root, "engine-id"), []byte("local-engine\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	layers := filepath.Join(root, "overlay2")
	if err := os.Mkdir(layers, 0o700); err != nil {
		t.Fatal(err)
	}
	info := system.Info{ID: "local-engine", DockerRootDir: root, Driver: "overlay2"}
	if got, err := dockerFilesystemRoots(t.Context(), "unix:///daemon.sock", info); err != nil || len(got) != 2 || got[0].path != root || got[1].path != layers {
		t.Fatalf("verified classic store: %v, %v", got, err)
	}
	for _, tc := range []struct {
		name string
		host string
		info system.Info
	}{
		{"forwarded", "unix:///daemon.sock", system.Info{ID: "remote-engine", DockerRootDir: root, Driver: "overlay2"}},
		{"containerd", "unix:///daemon.sock", system.Info{ID: info.ID, DockerRootDir: root, Driver: "overlay2", DriverStatus: [][2]string{{"driver-type", "io.containerd.snapshotter.v1"}}}},
		{"unverified driver", "unix:///daemon.sock", system.Info{ID: info.ID, DockerRootDir: root, Driver: "overlayfs"}},
		{"tcp", "tcp://daemon:2375", info},
		{"missing identity", "unix:///daemon.sock", system.Info{ID: info.ID, DockerRootDir: t.TempDir(), Driver: "overlay2"}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			if got, err := dockerFilesystemRoots(t.Context(), tc.host, tc.info); err == nil || got != nil {
				t.Fatalf("unverified filesystem accepted: %v, %v", got, err)
			}
		})
	}
}

func TestDockerStorageErrorsRetainCausesWithoutPrivateValues(t *testing.T) {
	for _, tc := range []struct {
		err  error
		want string
	}{
		{&os.PathError{Op: "open", Path: "/private/member/credential", Err: os.ErrPermission}, "permission denied"},
		{errors.New("Get \"https://alice:password@example.test/private?token=secret\": permission denied"), "permission denied"},
		{errors.New("API unsupported: client version 1.51 is too old; minimum supported API version is 1.52"), "minimum supported API version is 1.52"},
		{errors.New("daemon failure: dial unix /private/member/daemon.sock: connect: connection refused"), "connection refused"},
		{errors.New("daemon failure: open /private/member/credential: input/output error"), "input"},
		{errors.New("authorization denied for volume 'private-volume'"), "authorization denied"},
	} {
		got := dockerStorageError("disk usage", tc.err)
		if !strings.Contains(got, tc.want) {
			t.Errorf("lost actual error %q: %s", tc.want, got)
		}
		for _, secret := range []string{"alice", "password", "example.test", "token=", "secret", "/private", "credential", "daemon.sock", "private-volume"} {
			if strings.Contains(got, secret) {
				t.Errorf("error leaked %q: %s", secret, got)
			}
		}
	}
}

func TestContainerSizesKeepKnownWritableLayersByCreationKey(t *testing.T) {
	got := containerSizes([]container.Summary{
		{Labels: map[string]string{labelCreationKey: "run-1"}, SizeRw: 47 << 30, SizeRootFs: 49 << 30},
		{Labels: map[string]string{labelCreationKey: "terminal:member-1"}},
		{Labels: map[string]string{labelCreationKey: "run-2"}, SizeRw: -1},
		{Labels: map[string]string{"other": "label"}, SizeRw: 9},
	})
	want := map[string]uint64{"run-1": 47 << 30, "terminal:member-1": 0}
	if !maps.Equal(got, want) {
		t.Fatalf("container sizes = %v, want %v", got, want)
	}
}

func TestDockerStorageRereadsUsageThatRacedAContainerRemoval(t *testing.T) {
	const (
		measured  = `{"LayersSize":100,"Images":[],"Containers":[{"Id":"c","SizeRw":30,"State":"exited"}],"Volumes":[],"BuildCache":[]}`
		negative  = `{"LayersSize":100,"Images":[],"Containers":[{"Id":"c","SizeRw":30,"State":"exited"},{"Id":"gone","SizeRw":-1,"State":"removing"}],"Volumes":[],"BuildCache":[]}`
		vanished  = `{"message":"failed to retrieve container list: rw layer snapshot not found for container 0123abcd"}`
		initKey   = `{"message":"failed to calculate image disk usage: NotFound: snapshot 0123abcd-init-key does not exist: not found"}`
		layerGone = `{"message":"failed to calculate image disk usage: NotFound: snapshot does not exist: not found"}`
		imageGone = `{"message":"failed to calculate image disk usage: NotFound: content digest sha256:80b48d6e89ec1a5096b45493c2df87104b0d7dea45c120c38e1a6a008a08e30f: not found"}`
		listGone  = `{"message":"failed to retrieve image list: rpc error: code = NotFound desc = content digest sha256:291d87ec0a6b3e1f9c2d4a5b6c7d8e9f00112233445566778899aabbccddeeff: not found"}`
		otherFail = `{"message":"failed to retrieve container list: database is locked"}`
	)
	for _, tc := range []struct {
		name        string
		answers     []string
		reads       int32
		containers  bool
		images      bool
		wantError   string
		cancelFirst bool
	}{
		{"vanished snapshot then success", []string{vanished, measured}, 2, true, true, "", false},
		{"vanished init snapshot then success", []string{initKey, measured}, 2, true, true, "", false},
		{"vanished layer snapshot then success", []string{layerGone, measured}, 2, true, true, "", false},
		{"removed image content then success", []string{imageGone, measured}, 2, true, true, "", false},
		{"removed image in the list then success", []string{listGone, measured}, 2, true, true, "", false},
		{"negative size then success", []string{negative, measured}, 2, true, true, "", false},
		{"vanished snapshot every time", []string{vanished, vanished, vanished, measured}, dockerUsageReads, false, false, "rw layer snapshot not found for container 0123abcd", false},
		{"negative size every time", []string{negative, negative, negative, measured}, dockerUsageReads, false, true, "unknown category sizes", false},
		{"negative size then other error", []string{negative, otherFail, measured}, 2, false, true, "database is locked", false},
		{"other error", []string{otherFail, measured}, 1, false, false, "database is locked", false},
		{"limit ends during the retry", []string{vanished, "cancel"}, 2, false, false, "rw layer snapshot not found for container 0123abcd", false},
		{"limit ends during the pause", []string{vanished, measured}, 1, false, false, "rw layer snapshot not found for container 0123abcd", true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			ctx, cancel := context.WithCancel(t.Context())
			defer cancel()
			var reads atomic.Int32
			api := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				w.Header().Set("Content-Type", "application/json")
				switch {
				case strings.HasSuffix(r.URL.Path, "/system/df"):
					answer := tc.answers[reads.Add(1)-1]
					if answer == "cancel" {
						cancel()
						<-r.Context().Done()
						return
					}
					if strings.Contains(answer, `"message"`) {
						w.WriteHeader(http.StatusInternalServerError)
					}
					_, _ = io.WriteString(w, answer)
				case strings.HasSuffix(r.URL.Path, "/info"):
					_, _ = io.WriteString(w, `{"DockerRootDir":"/private/docker"}`)
				default:
					http.NotFound(w, r)
				}
			}))
			defer api.Close()
			// The client closes a response body only after it has decoded the
			// reading, so the limit ends between the first reading and the pause.
			transport := cancelOnFirstClose{cancel: cancel, enabled: tc.cancelFirst}
			cli, err := client.New(
				client.WithHost("tcp://"+api.Listener.Addr().String()),
				client.WithHTTPClient(&http.Client{Transport: &transport}),
				client.WithAPIVersion("1.51"),
			)
			if err != nil {
				t.Fatal(err)
			}
			defer func() { _ = cli.Close() }()
			u := (&Docker{cli: cli}).StorageUsage(ctx, t.TempDir())
			if got := reads.Load(); got != tc.reads {
				t.Fatalf("usage read %d times, want %d", got, tc.reads)
			}
			if got := u.ContainersBytes != nil && *u.ContainersBytes == 30; got != tc.containers {
				t.Fatalf("containers measured = %v, want %v: %+v", got, tc.containers, u)
			}
			if got := u.ImagesBytes != nil && *u.ImagesBytes == 100; got != tc.images {
				t.Fatalf("images measured = %v, want %v: %+v", got, tc.images, u)
			}
			if tc.wantError == "" && strings.Contains(u.Error, "disk usage") || !strings.Contains(u.Error, tc.wantError) {
				t.Fatalf("error = %q, want %q", u.Error, tc.wantError)
			}
		})
	}
}

func TestContainerSizesRereadsListThatRacedAContainerRemoval(t *testing.T) {
	const (
		measured  = `[{"Id":"c","SizeRw":30,"State":"exited","Labels":{"` + labelCreationKey + `":"k1"}}]`
		vanished  = `{"message":"rw layer snapshot not found for container 0123abcd"}`
		otherFail = `{"message":"failed to retrieve container list: database is locked"}`
	)
	for _, tc := range []struct {
		name      string
		answers   []string
		reads     int32
		measured  bool
		wantError string
	}{
		{"vanished snapshot then success", []string{vanished, measured}, 2, true, ""},
		{"vanished snapshot every time", []string{vanished, vanished, vanished, measured}, dockerUsageReads, false, "rw layer snapshot not found for container 0123abcd"},
		{"other error", []string{otherFail, measured}, 1, false, "database is locked"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			var reads atomic.Int32
			api := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				if !strings.HasSuffix(r.URL.Path, "/containers/json") {
					http.NotFound(w, r)
					return
				}
				w.Header().Set("Content-Type", "application/json")
				answer := tc.answers[reads.Add(1)-1]
				switch answer {
				case vanished:
					w.WriteHeader(http.StatusNotFound)
				case otherFail:
					w.WriteHeader(http.StatusInternalServerError)
				}
				_, _ = io.WriteString(w, answer)
			}))
			defer api.Close()
			cli, err := client.New(client.WithHost("tcp://"+api.Listener.Addr().String()), client.WithAPIVersion("1.51"))
			if err != nil {
				t.Fatal(err)
			}
			defer func() { _ = cli.Close() }()
			sizes, err := (&Docker{cli: cli}).ContainerSizes(t.Context())
			if got := reads.Load(); got != tc.reads {
				t.Fatalf("list read %d times, want %d", got, tc.reads)
			}
			if tc.measured {
				if err != nil || sizes["k1"] != 30 {
					t.Fatalf("sizes = %v, err = %v, want k1=30", sizes, err)
				}
				return
			}
			if err == nil || !strings.Contains(err.Error(), tc.wantError) {
				t.Fatalf("err = %v, want %q", err, tc.wantError)
			}
		})
	}
}

type cancelOnFirstClose struct {
	cancel  context.CancelFunc
	enabled bool
	once    sync.Once
}

func (c *cancelOnFirstClose) RoundTrip(r *http.Request) (*http.Response, error) {
	resp, err := http.DefaultTransport.RoundTrip(r)
	if err == nil && c.enabled && strings.HasSuffix(r.URL.Path, "/system/df") {
		resp.Body = cancelOnClose{ReadCloser: resp.Body, cancel: func() { c.once.Do(c.cancel) }}
	}
	return resp, err
}

type cancelOnClose struct {
	io.ReadCloser
	cancel func()
}

func (c cancelOnClose) Close() error {
	err := c.ReadCloser.Close()
	c.cancel()
	return err
}
