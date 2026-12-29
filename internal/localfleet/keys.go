package localfleet

import (
	"crypto/ed25519"
	"crypto/rand"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/cloudfield-ai/cloudfield/internal/selfupdate"
	fleetv1 "github.com/cloudfield-ai/cloudfield/wire/fleet/v1"
	"github.com/cloudfield-ai/cloudfield/wire/signed"
)

// rootKey names the file of the key that certifies the others, which are
// named by their purpose.
const rootKey = "root"

var purposes = []string{fleetv1.PurposeIdentity, fleetv1.PurposePlacement, fleetv1.PurposeLimits}

// keys are an issuer's private keys, by rootKey and purpose. They are made
// on first use, each in a file only the server's user reads.
type keys map[string]ed25519.PrivateKey

// openKeys reads the keys in dir and makes those that are missing, unless
// made says documents were signed already: a key made then would sign
// nothing any machine takes.
func openKeys(dir string, made bool) (keys, error) {
	k := keys{}
	for _, name := range append([]string{rootKey}, purposes...) {
		path := filepath.Join(dir, name+".key")
		raw, err := os.ReadFile(path)
		if errors.Is(err, fs.ErrNotExist) && !made {
			seed := make([]byte, ed25519.SeedSize)
			if _, err = rand.Read(seed); err != nil {
				return nil, err
			}
			raw = []byte(base64.RawURLEncoding.EncodeToString(seed) + "\n")
			err = selfupdate.WriteFileAtomic(path, raw)
		}
		if err != nil {
			return nil, fmt.Errorf("the key that signs for joined machines: %w", err)
		}
		seed, err := base64.RawURLEncoding.Strict().DecodeString(strings.TrimSpace(string(raw)))
		if err != nil || len(seed) != ed25519.SeedSize {
			return nil, fmt.Errorf("%s holds no Ed25519 key", path)
		}
		k[name] = ed25519.NewKeyFromSeed(seed)
	}
	return k, nil
}

func encodeKey(key ed25519.PublicKey) string { return base64.RawURLEncoding.EncodeToString(key) }

func (k keys) public(name string) ed25519.PublicKey { return k[name].Public().(ed25519.PublicKey) }

func (k keys) seal(name string, kind signed.Kind, payload any) (string, error) {
	raw, err := json.Marshal(payload)
	if err != nil {
		return "", fmt.Errorf("%s: %w", kind, err)
	}
	doc, err := signed.Seal(k[name], kind, raw)
	if err != nil {
		return "", fmt.Errorf("%s: %w", kind, err)
	}
	return doc, nil
}

// dated is a signed document that ends.
type dated struct {
	Envelope string    `json:"envelope"`
	IssuedAt time.Time `json:"issued_at"`
	NotAfter time.Time `json:"not_after"`
}

// due reports whether d is to be issued again: past half its life, or not
// issued.
func (d dated) due(now time.Time) bool {
	return d.Envelope == "" || now.Before(d.IssuedAt) || !now.Before(d.IssuedAt.Add(d.NotAfter.Sub(d.IssuedAt)/2))
}
