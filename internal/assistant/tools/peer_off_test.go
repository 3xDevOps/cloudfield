package tools

import (
	"strings"
	"testing"
)

func TestPeerOffToolSocket(t *testing.T) {
	for _, method := range (&Server{Access: true, Actions: true}).allowedMethods() {
		if strings.HasPrefix(method, "peer") || strings.HasPrefix(method, "assistant.peer") ||
			strings.HasPrefix(method, "team.") || strings.HasPrefix(method, "assistant.team") {
			t.Errorf("assistant socket offers %s with Team off", method)
		}
	}
}
