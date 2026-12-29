// Package envcopy copies members' saved environments from the main server to
// the machines joined to it, so sessions that start from one can run there.
// A machine asks for what is listed, takes one at a time and reports what it
// holds; the main server sends a session to it only for one it reported.
package envcopy

import "github.com/cloudfield-ai/cloudfield/internal/vmimage"

// Paths of the main server's service.
const (
	ListPath = "/v1/environments"
	HeldPath = ListPath + "/held"
)

// Listing is the answer to a GET of ListPath, in the order to copy them.
type Listing struct {
	Environments []vmimage.PackedBase `json:"environments"`
}

// Held is the body of a POST to HeldPath: the digests the machine stores.
type Held struct {
	Digests []string `json:"digests"`
}

const repo = "cloudfield/environment"

// Ref is the image name a machine stores the environment with digest under.
func Ref(digest string) string { return repo + ":" + digest }
