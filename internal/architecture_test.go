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
	"source":         {"command", "config", "domain", "engine"},
	"artifact":       {"domain", "secrets"},
	"build":          {"artifact", "domain", "sandbox"},
	"simulation":     {"domain", "engine"},
	"state":          {"domain", "workspace"},
	"awscloud":       {"artifact", "domain", "engine"},
	"infrastructure": {"command", "domain", "engine"},
	"verify":         {"domain", "engine"},
	"providertest":   {"domain", "engine"},
	"publish":        {"domain", "engine", "verify"},
	"cli":            {"command", "config", "doctor", "domain", "engine", "secrets", "setup", "terminal", "workspace"},
	"bootstrap":      {"analyzer", "awscloud", "command", "config", "domain", "engine", "simulation", "source", "workspace"},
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
