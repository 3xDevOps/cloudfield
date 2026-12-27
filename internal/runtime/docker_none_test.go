package runtime

import (
	"errors"
	"net"
	"testing"
	"time"
)

// A controller-only server's Docker runtime answers without a daemon, and
// does not reach one DOCKER_HOST names.
func TestNoDockerReachesNoDaemon(t *testing.T) {
	daemon, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = daemon.Close() }()
	t.Setenv("DOCKER_HOST", "tcp://"+daemon.Addr().String())
	d, err := NoDocker()
	if err != nil {
		t.Fatal(err)
	}
	ctx := t.Context()

	if keys, err := d.CreationKeys(ctx); err != nil || len(keys) != 0 {
		t.Errorf("creation keys = %v, %v; want none", keys, err)
	}
	if _, err := d.FindByCreationKey(ctx, "run-a"); !errors.Is(err, ErrNotFound) {
		t.Errorf("find a container = %v, want ErrNotFound", err)
	}
	if stats, err := d.ContainerStats(ctx); err != nil || len(stats) != 0 {
		t.Errorf("container stats = %v, %v; want none", stats, err)
	}
	if sizes, err := d.ContainerSizes(ctx); err != nil || len(sizes) != 0 {
		t.Errorf("container sizes = %v, %v; want none", sizes, err)
	}
	if ok, err := d.ImageExists(ctx, "example.test/image:v1"); ok || err != nil {
		t.Errorf("image exists = %v, %v; want false", ok, err)
	}
	if tags, err := d.ListImageTags(ctx, "example.test/image"); err != nil || len(tags) != 0 {
		t.Errorf("image tags = %v, %v; want none", tags, err)
	}
	if err := d.RemoveSubpathVolume(ctx, "/data/logins/a"); err != nil {
		t.Errorf("remove a volume that is not there: %v", err)
	}

	_, createErr := d.Create(ctx, Spec{Image: "example.test/image:v1", Command: []string{"true"}})
	_, capacityErr := d.Capacity(ctx)
	_, _, _, execErr := d.Exec(ctx, "c0ffee", []string{"true"}, "/")
	for what, err := range map[string]error{
		"create": createErr, "start": d.Start(ctx, "c0ffee"), "destroy": d.Destroy(ctx, "c0ffee"), "exec": execErr,
	} {
		if !errors.Is(err, ErrControllerOnly) {
			t.Errorf("%s = %v, want ErrControllerOnly", what, err)
		}
	}
	if capacityErr == nil {
		t.Error("a server with no daemon measured its capacity")
	}
	if err := d.Close(); err != nil {
		t.Error(err)
	}

	_ = daemon.(*net.TCPListener).SetDeadline(time.Now().Add(50 * time.Millisecond))
	if conn, err := daemon.Accept(); err == nil {
		_ = conn.Close()
		t.Fatal("the runtime dialed the daemon DOCKER_HOST names")
	}
}
