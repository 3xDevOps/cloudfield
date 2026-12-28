package fleetlink

import (
	"context"
	"crypto/tls"
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"strings"

	inventoryv1 "github.com/cloudfield-ai/cloudfield/wire/inventory/v1"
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
	authenticated bool
}

// Inventory returns the exchange with the service at e, which takes signed
// requests at requestPath and the parts of an upload at partPath.
func (e Endpoint) Inventory(requestPath, partPath string) (*Inventory, error) {
	client, err := e.Client()
	if err != nil {
		return nil, err
	}
	return e.inventory(client, requestPath, partPath)
}

// The paths at which a service takes inventory on connections that show
// the worker's certificate.
const (
	InventoryRequestPath = "/v1/inventory/request"
	InventoryPartPath    = "/v1/inventory/part"
)

// InventoryAs is the exchange with the service at e that knows the worker
// that sends by the certificate its connections show, at
// InventoryRequestPath and InventoryPartPath. A certificate with no key to
// prove it is refused: no message is sent without one.
func (e Endpoint) InventoryAs(certificate tls.Certificate) (*Inventory, error) {
	if len(certificate.Certificate) == 0 || certificate.PrivateKey == nil {
		return nil, errors.New("the service takes inventory from a worker that shows its certificate, and this one has none")
	}
	client, err := e.ClientAs(certificate)
	if err != nil {
		return nil, err
	}
	i, err := e.inventory(client, InventoryRequestPath, InventoryPartPath)
	if err != nil {
		return nil, err
	}
	i.authenticated = true
	return i, nil
}

func (e Endpoint) inventory(client *http.Client, requestPath, partPath string) (*Inventory, error) {
	for _, path := range []string{requestPath, partPath} {
		if u, err := url.Parse(path); err != nil || !strings.HasPrefix(path, "/") || u.Path != path {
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
