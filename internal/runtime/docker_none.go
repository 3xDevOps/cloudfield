package runtime

import (
	"errors"
	"fmt"
	"io"
	"net/http"
	"strings"

	"github.com/moby/moby/client"
)

// ErrControllerOnly refuses every sandbox a controller-only server would
// have to run on its own machine.
var ErrControllerOnly = errors.New("this server is controller-only: its sessions run on workers, and it runs no container or VM on its own machine")

// NoDocker is the Docker runtime of a server that has no daemon. It lists
// no container and no image, finds none by name, and refuses everything
// else with ErrControllerOnly. It never opens a connection, whatever
// DOCKER_HOST says.
func NoDocker() (*Docker, error) {
	cli, err := client.New(client.WithHost("tcp://controller-only.invalid:2375"),
		client.WithHTTPClient(&http.Client{Transport: noDaemon{}}), client.WithAPIVersion(client.MaxAPIVersion))
	if err != nil {
		return nil, fmt.Errorf("runtime: docker client: %w", err)
	}
	return &Docker{cli: cli, waitClient: cli, namePrefix: defaultNamePrefix, networkMode: AgentNetwork}, nil
}

type noDaemon struct{}

func (noDaemon) RoundTrip(req *http.Request) (*http.Response, error) {
	if req.Body != nil {
		_ = req.Body.Close()
	}
	path := strings.TrimPrefix(req.URL.Path, "/v"+client.MaxAPIVersion)
	status, body := 0, ""
	switch {
	case req.Method == http.MethodGet && (path == "/containers/json" || path == "/images/json"):
		status, body = http.StatusOK, "[]"
	case req.Method == http.MethodGet && strings.HasPrefix(path, "/images/") && strings.HasSuffix(path, "/json"),
		req.Method == http.MethodDelete && (strings.HasPrefix(path, "/images/") || strings.HasPrefix(path, "/volumes/")):
		status, body = http.StatusNotFound, `{"message":"a controller-only server keeps no image and no volume"}`
	default:
		return nil, ErrControllerOnly
	}
	return &http.Response{
		StatusCode: status, Status: fmt.Sprintf("%d %s", status, http.StatusText(status)), Proto: "HTTP/1.1", ProtoMajor: 1, ProtoMinor: 1,
		Header: http.Header{"Content-Type": {"application/json"}}, Body: io.NopCloser(strings.NewReader(body)), Request: req,
	}, nil
}
