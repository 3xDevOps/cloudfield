package profile

import "testing"

const genericSecretSample = "QmFzZTY0c2VjcmV0LWNsb3VkZmllbGQtdGVzdC00Mg=="

func TestConfigIgnoresClaudeRuntimeTrees(t *testing.T) {
	patterns := ConfigIgnores("claude")
	for _, rel := range []string{
		"plugins/.trash/old-plugin/index.js",
		"plugins/plugin-directory-cache-v2.json",
		"telemetry/events-1.json",
	} {
		if !Ignored(patterns, rel) {
			t.Errorf("%s is uploaded by config push, want left out", rel)
		}
	}
	for _, rel := range []string{"plugins/installed_plugins.json", "plugins/known_marketplaces.json"} {
		if Ignored(patterns, rel) {
			t.Errorf("%s is left out by config push, want uploaded", rel)
		}
	}
}

func TestScanFilesHonorsAllowList(t *testing.T) {
	files := []File{{Path: "settings.json", Mode: 0o644, Content: []byte("token=" + genericSecretSample)}}
	if err := ScanFiles(files, nil); err == nil {
		t.Fatal("expected denial")
	}
	if err := ScanFiles(files, map[string]bool{"settings.json": true}); err != nil {
		t.Fatalf("allow: %v", err)
	}
}
