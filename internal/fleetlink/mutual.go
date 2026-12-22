package fleetlink

import (
	"crypto/tls"
	"net/http"
)

// ClientAs is Client on connections that show the service certificate: a
// service that knows its callers by their keys knows this one by its.
func (e Endpoint) ClientAs(certificate tls.Certificate) (*http.Client, error) {
	client, err := e.Client()
	if err != nil {
		return nil, err
	}
	client.Transport.(*http.Transport).TLSClientConfig.Certificates = []tls.Certificate{certificate}
	return client, nil
}
