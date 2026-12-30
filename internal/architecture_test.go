package internal_test

import (
	"go/parser"
	"go/token"
	"io/fs"
	"path"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"testing"
)

const module = "getspin/internal/"

// allowed lists what each package may import from getSpin. See docs/architecture.md
// before adding to it. "standard library only" is checked separately for domain.
var allowed = map[string][]string{
	"domain":         {},
	"engine":         {"domain"},
	"command":        {},
	"terminal":       {},
	"workspace":      {"domain"},
	"config":         {"domain"},
	"analyzer":       {"domain", "workspace"},
	"doctor":         {"command", "config", "domain", "workspace"},
	"setup":          {"command"},
	"sandbox":        {"command", "domain"},
	"secrets":        {},
	"git":            {"command"},
	"source":         {"command", "config", "domain", "engine", "git", "workspace"},
	"answer":         {"domain", "terminal"},
	"approval":       {"domain", "engine"},
	"presence":       {"command"},
	"pullrequest":    {"command", "domain", "engine", "git", "secrets", "source"},
	"artifact":       {"domain", "secrets"},
	"build":          {"artifact", "domain", "sandbox"},
	"simulation":     {"approval", "domain", "engine", "state"},
	"state":          {"domain", "workspace"},
	"awscloud":       {"artifact", "domain", "engine"},
	"infrastructure": {"command", "domain", "engine"},
	"verify":         {"domain", "engine"},
	"providertest":   {"domain", "engine"},
	"publish":        {"domain", "engine", "verify"},
	"planner":        {"domain", "engine"},
	"orchestrator":   {"approval", "artifact", "build", "config", "domain", "engine", "planner", "publish", "sandbox", "source", "state", "verify", "workspace"},
	"present":        {"domain", "terminal"},
	"dashboard":      {"answer", "domain", "present", "state", "terminal"},
	"mcpserver":      {"answer", "domain", "engine", "present", "terminal"},
	"cli":            {"answer", "command", "config", "doctor", "domain", "engine", "mcpserver", "present", "secrets", "setup", "terminal", "workspace"},
	"bootstrap":      {"analyzer", "approval", "awscloud", "build", "command", "config", "domain", "engine", "infrastructure", "orchestrator", "pullrequest", "sandbox", "simulation", "source", "state", "verify", "workspace"},
}

func TestPackagesDependOnlyInwards(t *testing.T) {
	err := filepath.WalkDir(".", func(name string, entry fs.DirEntry, err error) error {
		if err != nil || entry.IsDir() || filepath.Ext(name) != ".go" || strings.HasSuffix(name, "_test.go") {
			return err
		}
		pkg := path.Dir(filepath.ToSlash(name))
		permitted, known := allowed[pkg]
		if !known {
			t.Errorf("%s is not in the list of packages", pkg)
		}
		file, err := parser.ParseFile(token.NewFileSet(), name, nil, parser.ImportsOnly)
		if err != nil {
			return err
		}
		for _, spec := range file.Imports {
			imported, _ := strconv.Unquote(spec.Path.Value)
			if internal, ok := strings.CutPrefix(imported, module); ok {
				if !slices.Contains(permitted, internal) {
					t.Errorf("%s must not import %s", name, internal)
				}
			} else if pkg == "domain" && (strings.Contains(imported, ".") || imported == "os" || strings.HasPrefix(imported, "net")) {
				t.Errorf("%s must not import %s", name, imported)
			}
		}
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
}
