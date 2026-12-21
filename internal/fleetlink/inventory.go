package fleetlink

import (
	"context"
	"fmt"
	"net/http"
	"net/url"
	"strings"

	inventoryv1 "github.com/3xDevOps/cloudfield/wire/inventory/v1"
)

// Inventory carries a worker's inventory messages to the fleet service at
// one Endpoint: it is the exchange a workerinventory.Sender is given. Every
// message goes on a connection of its own to the pinned key. Nothing in
// this package makes one: the caller knows where the service takes
// inventory, and whether it does.
type Inventory struct {
	endpoint      Endpoint
	client        *http.Client
	request, part string
}

// Inventory returns the exchange with the service at e, which takes signed
// requests at requestPath and the parts of an upload at partPath.
func (e Endpoint) Inventory(requestPath, partPath string) (*Inventory, error) {
	client, err := e.Client()
	if err != nil {
		return nil, err
	}
	for _, path := range []string{requestPath, partPath} {
		var u *url.URL
		if u, err = url.Parse(path); err != nil || !strings.HasPrefix(path, "/") || u.Path != path {
			return nil, fmt.Errorf("the fleet service's inventory path %q: want /a/path, with nothing after it", path)
		}
	}
	return &Inventory{endpoint: e, client: client, request: requestPath, part: partPath}, nil
}

// Request posts one signed request and returns the service's answer to it.
// The answer is not signed: the sender checks it against the request.
func (i *Inventory) Request(ctx context.Context, body inventoryv1.RequestBody) (inventoryv1.Reply, error) {
	var reply inventoryv1.Reply
	if err := i.endpoint.post(ctx, i.client, i.request, body, &reply, nil); err != nil {
		return inventoryv1.Reply{}, err
	}
	return reply, nil
}

// Part posts one part of an upload. The service answers a part that is not
// the last with an empty object, which is returned as the zero Settlement.
func (i *Inventory) Part(ctx context.Context, body inventoryv1.PartBody) (inventoryv1.Settlement, error) {
	var settlement inventoryv1.Settlement
	if err := i.endpoint.post(ctx, i.client, i.part, body, &settlement, nil); err != nil {
		return inventoryv1.Settlement{}, err
	}
	return settlement, nil
}
