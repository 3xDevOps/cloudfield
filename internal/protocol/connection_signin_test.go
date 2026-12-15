package protocol

import (
	"net/http/httptest"
	"strings"
	"testing"
)

func TestConnectionCallbackFields(t *testing.T) {
	path := ConnectionCallbackPath + "?state=" + strings.Repeat("a", 43)
	for _, tail := range []string{"&error=" + strings.Repeat("e", 129), "&code=a&error=b", "&code=a&iss=", "&code=a&iss=x&iss=y", "&code=a%00b", "&code=x&code=y"} {
		if _, ok := ConnectionCallback(httptest.NewRequest("GET", path+tail, nil)); ok {
			t.Error("accepted callback")
		}
	}
	r, ok := ConnectionCallback(httptest.NewRequest("GET", path+"&error=other&error_description=sample", nil))
	if !ok || r.Error != "authorization_failed" {
		t.Fatal("denial")
	}
}
