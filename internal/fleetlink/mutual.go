package fleetlink

import (
	"context"
	"crypto/tls"
	"errors"
	"net"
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

// ClientWithCertificate is Client with a fresh client certificate request
// required on every connection. Calls to get may overlap.
func (e Endpoint) ClientWithCertificate(get func(*tls.CertificateRequestInfo) (*tls.Certificate, error)) (*http.Client, error) {
	if get == nil {
		return nil, errors.New("the fleet service needs a client certificate source")
	}
	client, err := e.Client()
	if err != nil {
		return nil, err
	}
	transport := client.Transport.(*http.Transport)
	base := transport.TLSClientConfig
	transport.DialContext = func(context.Context, string, string) (net.Conn, error) {
		return nil, errors.New("the fleet service requires TLS")
	}
	transport.DialTLSContext = func(ctx context.Context, network, address string) (net.Conn, error) {
		// TLS verifies the server pin before asking for our certificate.
		// Only after the handshake can we tell if the server asked at all.
		shown := false
		cfg := base.Clone()
		cfg.SessionTicketsDisabled = true
		cfg.GetClientCertificate = func(info *tls.CertificateRequestInfo) (*tls.Certificate, error) {
			cert, err := get(info)
			if err != nil {
				return nil, err
			}
			if cert == nil || len(cert.Certificate) == 0 || len(cert.Certificate[0]) == 0 || cert.PrivateKey == nil {
				return nil, errors.New("the client certificate source returned no certificate or key")
			}
			shown = true
			return cert, nil
		}
		dialer := tls.Dialer{Config: cfg, NetDialer: &net.Dialer{Timeout: requestTimeout}}
		conn, err := dialer.DialContext(ctx, network, address)
		if err != nil {
			return nil, err
		}
		if !shown {
			_ = conn.Close()
			return nil, errors.New("the fleet service did not request a client certificate")
		}
		return conn, nil
	}
	return client, nil
}
