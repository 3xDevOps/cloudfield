package codexapp

import (
	"testing"
	"time"
)

// ShortSendTimeout bounds each of t's requests by d.
func ShortSendTimeout(t *testing.T, d time.Duration) {
	old := sendTimeout
	sendTimeout = d
	t.Cleanup(func() { sendTimeout = old })
}
