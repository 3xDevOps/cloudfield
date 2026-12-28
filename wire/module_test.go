package wire_test

import (
	"go/parser"
	"go/token"
	"io/fs"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
)

const modulePath = "github.com/cloudfield-ai/cloudfield/wire"

// allowed are the modules this one may depend on. Each is under a
// permissive licence; one that is not is never added.
var allowed = []string{
	"filippo.io/edwards25519",
	"golang.org/x/net",
	"golang.org/x/sys",
	"golang.org/x/text",
	"google.golang.org/genproto/googleapis/rpc",
	"google.golang.org/grpc",
	"google.golang.org/protobuf",
}

func isAllowed(path string) bool {
	for _, a := range allowed {
		if path == a || strings.HasPrefix(path, a+"/") {
			return true
		}
	}
	return false
}

// TestModuleStandsAlone fails when go.mod requires a module that is not on
// the list, the rest of this repository included.
func TestModuleStandsAlone(t *testing.T) {
	data, err := os.ReadFile("go.mod")
	if err != nil {
		t.Fatal(err)
	}
	inBlock := false
	for _, line := range strings.Split(string(data), "\n") {
		line = strings.TrimSpace(line)
		switch {
		case line == "require (":
			inBlock = true
			continue
		case line == ")":
			inBlock = false
			continue
		case strings.HasPrefix(line, "replace"):
			t.Errorf("go.mod has %q: this module replaces nothing", line)
			continue
		case strings.HasPrefix(line, "require "):
			line = strings.TrimPrefix(line, "require ")
		case !inBlock:
			continue
		}
		if path := strings.Fields(line)[0]; !isAllowed(path) {
			t.Errorf("go.mod requires %s, which is not on the allow-list", path)
		}
	}
}

// TestImports fails when a file imports anything but the standard library,
// this module and the allow-list.
func TestImports(t *testing.T) {
	err := filepath.WalkDir(".", func(path string, d fs.DirEntry, err error) error {
		if err != nil || d.IsDir() || !strings.HasSuffix(path, ".go") {
			return err
		}
		file, err := parser.ParseFile(token.NewFileSet(), path, nil, parser.ImportsOnly)
		if err != nil {
			return err
		}
		for _, spec := range file.Imports {
			imported, err := strconv.Unquote(spec.Path.Value)
			if err != nil {
				return err
			}
			first, _, _ := strings.Cut(imported, "/")
			if !strings.Contains(first, ".") || imported == modulePath || strings.HasPrefix(imported, modulePath+"/") || isAllowed(imported) {
				continue
			}
			t.Errorf("%s imports %s", path, imported)
		}
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
}
