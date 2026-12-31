package fleetlink

import (
	"context"
	"encoding/base64"
	"fmt"
	"io"
	"net/http"
	"strings"
	"time"

	fleet "github.com/cloudfield-ai/cloudfield/wire/fleet/v1"
)

// AWSIdentity reads this instance's signed identity from EC2 metadata.
type AWSIdentity struct {
	metadata string
}

func (AWSIdentity) Name() string { return "aws" }

// Read keeps the signed bytes intact and decodes the line-wrapped
// RSA signature returned by the metadata service.
func (a AWSIdentity) Read(ctx context.Context) ([]byte, []byte, error) {
	base := a.metadata
	if base == "" {
		base = "http://169.254.169.254"
	}
	client := &http.Client{Timeout: 5 * time.Second, Transport: &http.Transport{Proxy: nil}}
	fetch := func(method, path, header, value string) ([]byte, error) {
		req, err := http.NewRequestWithContext(ctx, method, base+path, nil)
		if err != nil {
			return nil, err
		}
		req.Header.Set(header, value)
		resp, err := client.Do(req)
		if err != nil {
			return nil, fmt.Errorf("read the instance metadata at %s: %w", path, err)
		}
		defer resp.Body.Close() //nolint:errcheck // read below
		if resp.StatusCode != http.StatusOK {
			return nil, fmt.Errorf("read the instance metadata at %s: HTTP %d", path, resp.StatusCode)
		}
		b, err := io.ReadAll(io.LimitReader(resp.Body, fleet.MaxRequest))
		if err != nil {
			return nil, fmt.Errorf("read the instance metadata at %s: %w", path, err)
		}
		return b, nil
	}
	session, err := fetch(http.MethodPut, "/latest/api/token", "X-aws-ec2-metadata-token-ttl-seconds", "60")
	if err != nil {
		return nil, nil, err
	}
	document, err := fetch(http.MethodGet, "/latest/dynamic/instance-identity/document", "X-aws-ec2-metadata-token", string(session))
	if err != nil {
		return nil, nil, err
	}
	encoded, err := fetch(http.MethodGet, "/latest/dynamic/instance-identity/signature", "X-aws-ec2-metadata-token", string(session))
	if err != nil {
		return nil, nil, err
	}
	signature, err := base64.StdEncoding.DecodeString(strings.Join(strings.Fields(string(encoded)), ""))
	if err != nil {
		return nil, nil, fmt.Errorf("the instance metadata's identity signature is not base64: %w", err)
	}
	return document, signature, nil
}
