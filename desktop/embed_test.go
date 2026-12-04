package desktop

import (
	"path"
	"regexp"
	"testing"
)

func TestSourceHoldsEveryModuleMainRequires(t *testing.T) {
	main, err := Source.ReadFile("main.js")
	if err != nil {
		t.Fatal(err)
	}
	required := regexp.MustCompile(`require\('\./([^']+)'\)`).FindAllSubmatch(main, -1)
	if len(required) == 0 {
		t.Fatal("main.js requires no ./ module")
	}
	for _, m := range required {
		name := string(m[1])
		if path.Ext(name) == "" {
			name += ".js"
		}
		if _, err := Source.ReadFile(name); err != nil {
			t.Errorf("main.js requires ./%s, but the embedded sources lack %s: %v", m[1], name, err)
		}
	}
}
