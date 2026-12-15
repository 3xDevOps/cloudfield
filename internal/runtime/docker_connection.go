package runtime

import (
	"context"
	"crypto/rand"
	"errors"
	"fmt"
	"io"
	"net"
	"regexp"
	"strings"
	"time"

	"github.com/moby/moby/api/pkg/stdcopy"
	"github.com/moby/moby/api/types/container"
	"github.com/moby/moby/client"
)

const (
	labelConnectionOwner    = "cloudfield.connection.owner"
	labelConnectionInstance = "cloudfield.connection.instance"
)

var (
	connectionImageID   = regexp.MustCompile(`^sha256:[0-9a-f]{64}$`)
	ErrConnectionDocker = errors.New("offline MCP requires local Docker with resource controls")
)

func ValidConnectionImageID(id string) bool { return connectionImageID.MatchString(id) }

func (d *Docker) CheckConnectionImage(ctx context.Context, id string) error {
	if !ValidConnectionImageID(id) {
		return errors.New("runtime: expected an immutable image ID")
	}
	if !strings.HasPrefix(d.cli.DaemonHost(), "unix://") {
		return ErrConnectionDocker
	}
	if _, err := d.Capacity(ctx); err != nil {
		return fmt.Errorf("%w: %w", ErrConnectionDocker, err)
	}
	info, err := d.cli.ImageInspect(ctx, id)
	if err != nil {
		return fmt.Errorf("runtime: inspect offline MCP image: %w", err)
	}
	cfg := info.Config
	if info.ID != id || cfg == nil {
		return errors.New("runtime: expected matching image ID and configuration")
	}
	cmd := cfg.Entrypoint
	if len(cmd) == 0 {
		cmd = cfg.Cmd
	}
	if len(cmd) == 0 || strings.TrimSpace(cmd[0]) == "" {
		return errors.New("runtime: offline MCP image requires ENTRYPOINT or CMD")
	}
	if len(cfg.Volumes) != 0 {
		return errors.New("runtime: offline MCP image must omit VOLUME")
	}
	for label := range cfg.Labels {
		if strings.HasPrefix(label, "aether.") || strings.HasPrefix(label, "cloudfield.") {
			return errors.New("runtime: offline MCP image must omit management labels")
		}
	}
	return nil
}

// StartConnection returns the attached stdio stream. Closing it removes the
// container. A partial start reports removal separately from the start error.
func (d *Docker) StartConnection(ctx context.Context, owner, id string) (io.ReadWriteCloser, error, error) {
	if owner == "" {
		return nil, errors.New("runtime: missing server identity"), nil
	}
	if err := d.CheckConnectionImage(ctx, id); err != nil {
		return nil, err, nil
	}
	parent, err := d.cgroupParent(ctx)
	if err != nil {
		return nil, err, nil
	}
	instance := rand.Text()
	const memory = 256 << 20
	pids := int64(64)
	created, err := d.cli.ContainerCreate(ctx, client.ContainerCreateOptions{
		Config: &container.Config{
			Image: id, User: "65534:65534",
			OpenStdin: true, StdinOnce: true, AttachStdin: true, AttachStdout: true, AttachStderr: true,
			Healthcheck: &container.HealthConfig{Test: []string{"NONE"}},
			Labels:      map[string]string{labelManaged: "true", labelConnectionOwner: owner, labelConnectionInstance: instance},
		},
		HostConfig: &container.HostConfig{
			NetworkMode: "none", IpcMode: "private", ReadonlyRootfs: true,
			CapDrop: []string{"ALL"}, SecurityOpt: []string{"no-new-privileges=true"},
			Tmpfs:     map[string]string{"/tmp": "rw,noexec,nosuid,nodev,size=16m,mode=1777"},
			LogConfig: container.LogConfig{Type: "none"},
			Resources: container.Resources{CgroupParent: parent, NanoCPUs: nanoCPUs(1), Memory: memory, MemorySwap: memory, PidsLimit: &pids},
		},
	})
	if err != nil {
		cleanup, cancel := context.WithTimeout(context.WithoutCancel(ctx), 30*time.Second)
		defer cancel()
		return nil, fmt.Errorf("runtime: create offline MCP container: %w", err), d.removeConnections(cleanup, owner, instance)
	}
	remove := func() error {
		cleanup, cancel := context.WithTimeout(context.WithoutCancel(ctx), 30*time.Second)
		defer cancel()
		return d.Destroy(cleanup, ID(created.ID))
	}
	if len(created.Warnings) != 0 {
		return nil, fmt.Errorf("runtime: offline MCP container configuration: %s", strings.Join(created.Warnings, ", ")), remove()
	}
	attached, err := d.attachConnection(ctx, created.ID)
	if err != nil {
		return nil, fmt.Errorf("runtime: attach offline MCP container: %w", err), remove()
	}
	if _, err = d.cli.ContainerStart(ctx, created.ID, client.ContainerStartOptions{}); err != nil {
		attached.Close()
		return nil, fmt.Errorf("runtime: start offline MCP container: %w", err), remove()
	}
	out, writer := io.Pipe()
	go func() {
		_, copyErr := stdcopy.StdCopy(writer, io.Discard, attached.Reader)
		_ = writer.CloseWithError(copyErr)
	}()
	return &connectionStream{Reader: out, Writer: attached.Conn, close: func() error {
		_ = attached.CloseWrite()
		attached.Close()
		_ = out.Close()
		return remove()
	}}, nil, nil
}

type connectionStream struct {
	io.Reader
	io.Writer
	close func() error
}

func (c *connectionStream) Close() error { return c.close() }

// Docker reads the upgrade response directly on the socket. Tie that read
// to the same deadline as startup and the operation.
func (d *Docker) attachConnection(ctx context.Context, id string) (client.ContainerAttachResult, error) {
	cli, err := client.New(client.WithHost(d.cli.DaemonHost()), client.WithAPIVersion(d.cli.ClientVersion()), client.WithDialContext(func(dialCtx context.Context, _, _ string) (net.Conn, error) {
		conn, dialErr := d.cli.Dialer()(dialCtx)
		if dialErr == nil {
			context.AfterFunc(ctx, func() { _ = conn.Close() })
		}
		return conn, dialErr
	}))
	if err != nil {
		return client.ContainerAttachResult{}, err
	}
	defer func() { _ = cli.Close() }()
	return cli.ContainerAttach(ctx, id, client.ContainerAttachOptions{Stream: true, Stdin: true, Stdout: true, Stderr: true})
}

func (d *Docker) SweepConnections(ctx context.Context, owner string) error {
	if owner == "" || !strings.HasPrefix(d.cli.DaemonHost(), "unix://") {
		return ErrConnectionDocker
	}
	info, err := d.cli.Info(ctx, client.InfoOptions{})
	if err != nil {
		return fmt.Errorf("runtime: inspect offline MCP engine: %w", err)
	}
	if err = verifyLocalDocker(d.cli.DaemonHost(), info.Info); err != nil {
		return err
	}
	return d.removeConnections(ctx, owner, "")
}

func (d *Docker) removeConnections(ctx context.Context, owner, instance string) error {
	filters := make(client.Filters).Add("label", labelManaged+"=true", labelConnectionOwner+"="+owner, labelConnectionInstance)
	list, err := d.cli.ContainerList(ctx, client.ContainerListOptions{All: true, Filters: filters})
	if err != nil {
		return fmt.Errorf("runtime: list offline MCP containers: %w", err)
	}
	var result error
	for _, c := range list.Items {
		labels := c.Labels
		if labels[labelManaged] != "true" || labels[labelConnectionOwner] != owner || labels[labelConnectionInstance] == "" || instance != "" && labels[labelConnectionInstance] != instance {
			continue
		}
		if err := d.Destroy(ctx, ID(c.ID)); err != nil {
			result = errors.Join(result, err)
		}
	}
	return result
}
