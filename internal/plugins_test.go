package internal_test

import (
	"encoding/json/v2"
	"os"
	"path/filepath"
	"testing"
)

type manifest struct {
	Name    string `json:"name"`
	Version string `json:"version"`
	Plugins []struct {
		Name    string `json:"name"`
		Version string `json:"version"`
	} `json:"plugins"`
}

func readManifest(t *testing.T, path string) (m manifest) {
	t.Helper()
	data, err := os.ReadFile(filepath.Join("..", path))
	if err == nil {
		err = json.Unmarshal(data, &m)
	}
	if err != nil {
		t.Fatalf("%s: %v", path, err)
	}
	return m
}

// Both plugins teach the same skills, so a change to one belongs in the other.
func TestPluginsAgree(t *testing.T) {
	for _, skill := range []string{"deploy", "rollback"} {
		var texts [2]string
		for i, plugin := range []string{"claude-code", "agents"} {
			text, err := os.ReadFile(filepath.Join("..", "plugins", plugin, "skills", skill, "SKILL.md"))
			if err != nil {
				t.Fatal(err)
			}
			texts[i] = string(text)
		}
		if texts[0] != texts[1] {
			t.Errorf("the skill %s differs between the plugins", skill)
		}
	}
	version := readManifest(t, "plugins/claude-code/.claude-plugin/plugin.json").Version
	if other := readManifest(t, "plugins/agents/plugin.json").Version; other != version {
		t.Errorf("the plugins have the versions %s and %s", version, other)
	}
	for _, path := range []string{".claude-plugin/marketplace.json", ".github/plugin/marketplace.json", ".cursor-plugin/marketplace.json", ".agents/plugins/marketplace.json"} {
		m := readManifest(t, path)
		if m.Name != "getspin" || len(m.Plugins) != 1 || m.Plugins[0].Name != "getspin" {
			t.Errorf("%s: got %+v", path, m)
			continue
		}
		if v := m.Plugins[0].Version; v != "" && v != version {
			t.Errorf("%s has version %s, want %s", path, v, version)
		}
	}
}
