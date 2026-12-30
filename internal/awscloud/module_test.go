package awscloud

import (
	"encoding/json/v2"
	"io/fs"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"testing"

	"getspin/internal/artifact"
	"getspin/internal/domain"
	"getspin/internal/engine"
)

func moduleTarget(framework domain.Framework, routing domain.Routing) engine.CloudTarget {
	t := target(testAccount)
	t.Framework, t.Routing = framework, routing
	return t
}

func TestModuleVariables(t *testing.T) {
	m, err := Module{}.Module(moduleTarget(domain.FrameworkVite, domain.RoutingSPA))
	if err != nil {
		t.Fatal(err)
	}
	v := m.Variables
	if v["project"] != "shop" || v["routing"] != "spa" || v["account_id"] != testAccount || v["region"] != "us-east-1" || v["bundle_pattern"] != "null" {
		t.Errorf("variables = %v", v)
	}
	var pattern string
	if err := json.Unmarshal([]byte(v["hashed_pattern"]), &pattern); err != nil || pattern != artifact.ContentHashRule(domain.FrameworkVite).Pattern {
		t.Errorf("hashed_pattern = %s (%v)", v["hashed_pattern"], err)
	}
	if m.Version != ModuleVersion {
		t.Errorf("version = %q", m.Version)
	}
	static, err := Module{}.Module(moduleTarget(domain.FrameworkStatic, domain.RoutingMultiPage))
	if err != nil || static.Variables["hashed_pattern"] != "null" {
		t.Errorf("static hashed_pattern = %q (%v)", static.Variables["hashed_pattern"], err)
	}
}

func TestModuleFiles(t *testing.T) {
	m, err := Module{}.Module(moduleTarget(domain.FrameworkVite, domain.RoutingSPA))
	if err != nil {
		t.Fatal(err)
	}
	for _, name := range []string{"main.tf", "variables.tf", "outputs.tf", "function.js.tftpl", ".terraform.lock.hcl"} {
		if _, err := fs.Stat(m.Files, name); err != nil {
			t.Errorf("%s: %v", name, err)
		}
	}
	main, _ := fs.ReadFile(m.Files, "main.tf")
	if !strings.Contains(string(main), `"managed-by" = "getspin"`) {
		t.Error("main.tf does not tag resources as managed by getspin")
	}
}

func TestModuleRefusesInvalidTarget(t *testing.T) {
	bad := moduleTarget(domain.FrameworkVite, domain.RoutingSPA)
	bad.Project = ""
	if _, err := (Module{}).Module(bad); !domain.HasCode(err, domain.CodeInvalidInput) {
		t.Errorf("empty project: %v", err)
	}
	bad = moduleTarget(domain.FrameworkVite, "everything")
	if _, err := (Module{}).Module(bad); !domain.HasCode(err, domain.CodeInvalidInput) {
		t.Errorf("bad routing: %v", err)
	}
}

func TestModulePermissionsAreExact(t *testing.T) {
	m, err := Module{}.Module(moduleTarget(domain.FrameworkVite, domain.RoutingSPA))
	if err != nil {
		t.Fatal(err)
	}
	for _, action := range []string{"s3:ListBucketVersions", "s3:DeleteObject", "s3:DeleteObjectVersion"} {
		if !slices.Contains(m.SetupPermissions, action) {
			t.Errorf("setup permissions lack %s, which emptying the bucket on destroy needs", action)
		}
	}
	exact := regexp.MustCompile(`^[a-z0-9-]+:[A-Za-z0-9]+$`)
	for name, list := range map[string][]string{"setup": m.SetupPermissions, "release": m.ReleasePermissions} {
		if len(list) == 0 {
			t.Errorf("%s permissions are empty", name)
		}
		sorted := slices.Clone(list)
		slices.Sort(sorted)
		if len(slices.Compact(sorted)) != len(list) {
			t.Errorf("%s permissions have duplicates", name)
		}
		for _, action := range list {
			if !exact.MatchString(action) {
				t.Errorf("%s permission %q is not an exact action", name, action)
			}
		}
	}
}

const routerDriver = `
import { handler } from './router.mjs';
let input = '';
for await (const chunk of process.stdin) input += chunk;
const out = [];
for (const uri of JSON.parse(input)) out.push((await handler({ request: { uri } })).uri);
console.log(JSON.stringify(out));
`

func route(t *testing.T, framework domain.Framework, routing domain.Routing, uris []string) []string {
	t.Helper()
	node, err := exec.LookPath("node")
	if err != nil {
		t.Skip("node is not installed")
	}
	m, err := Module{}.Module(moduleTarget(framework, routing))
	if err != nil {
		t.Fatal(err)
	}
	template, err := fs.ReadFile(m.Files, "function.js.tftpl")
	if err != nil {
		t.Fatal(err)
	}
	values := []string{"${kvs_id}", "test"}
	for name, value := range m.Variables {
		values = append(values, "${"+name+"}", value)
	}
	code := strings.NewReplacer(values...).Replace(string(template))
	code = strings.Replace(code, "import cf from 'cloudfront';", "const cf = { kvs: () => ({ get: async () => 'rel_test' }) };", 1) + "\nexport { handler };\n"
	if strings.Contains(code, "${") {
		t.Fatalf("unreplaced template variable in:\n%s", code)
	}
	dir := t.TempDir()
	for name, content := range map[string]string{"router.mjs": code, "driver.mjs": routerDriver} {
		if err := os.WriteFile(filepath.Join(dir, name), []byte(content), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	input, _ := json.Marshal(uris)
	cmd := exec.Command(node, "driver.mjs")
	cmd.Dir, cmd.Stdin = dir, strings.NewReader(string(input))
	out, err := cmd.CombinedOutput()
	if err != nil {
		t.Fatalf("node: %v\n%s", err, out)
	}
	var routed []string
	if err := json.Unmarshal(out, &routed); err != nil {
		t.Fatalf("node output %q: %v", out, err)
	}
	return routed
}

var routerNames = []string{
	"assets/index-DiwrgTda.js", "assets/logo-3f9a1c2b.svg", "assets/a-b_-x9Q_z.css", "assets/index-5c8d1e3f.css",
	"assets/my-document.pdf", "assets/logo-version2.png", "assets/photo-IMG12345.jpg", "assets/report-20240101.pdf", "assets/logo.png",
	"index-DiwrgTda.js", "assets/page-DiwrgTda.html",
	"js/app.3f9a1c2b.js", "js/app.js", "css/chunk-vendors.0a1b2c3d.css",
	"main-ABCDEFGH.js", "chunk-5NWK3LQ7.js", "styles-0a1b2c3d4e5f6071.css", "logo-ABCDEFGH.png", "media/x-ABCD1234.png", "media/photo-version2.png",
	"_next/static/chunks/main-0a1b2c3d4e5f6071.js", "_next/static/css/app-0a1b2c3d.css", "_next/static/build/_buildManifest.js",
}

func TestRouterAgreesWithArtifact(t *testing.T) {
	uris := make([]string, len(routerNames))
	for i, name := range routerNames {
		uris[i] = "/" + name
	}
	for _, framework := range []domain.Framework{domain.FrameworkVite, domain.FrameworkVue, domain.FrameworkAngular, domain.FrameworkNext, domain.FrameworkStatic} {
		routed := route(t, framework, domain.RoutingMultiPage, uris)
		for i, name := range routerNames {
			want := "/releases/rel_test/" + name
			if artifact.HasContentHash(framework, name) {
				want = "/shared/" + name
			}
			if routed[i] != want {
				t.Errorf("%s %s: routed to %s, want %s", framework, name, routed[i], want)
			}
		}
	}
}

func TestRouterRouting(t *testing.T) {
	for _, tt := range []struct {
		routing   domain.Routing
		uri, want string
	}{
		{domain.RoutingSPA, "/about", "/releases/rel_test/index.html"},
		{domain.RoutingSPA, "/", "/releases/rel_test/index.html"},
		{domain.RoutingSPA, "/robots.txt", "/releases/rel_test/robots.txt"},
		{domain.RoutingMultiPage, "/about", "/releases/rel_test/about/index.html"},
		{domain.RoutingMultiPage, "/docs/", "/releases/rel_test/docs/index.html"},
		{domain.RoutingMultiPage, "/", "/releases/rel_test/index.html"},
	} {
		if got := route(t, domain.FrameworkVite, tt.routing, []string{tt.uri}); got[0] != tt.want {
			t.Errorf("%s %s: routed to %s, want %s", tt.routing, tt.uri, got[0], tt.want)
		}
	}
}

func TestModuleOutputsRegion(t *testing.T) {
	m, err := Module{}.Module(moduleTarget(domain.FrameworkVite, domain.RoutingSPA))
	if err != nil {
		t.Fatal(err)
	}
	outputs, _ := fs.ReadFile(m.Files, "outputs.tf")
	if !strings.Contains(string(outputs), `output "region"`) || ModuleVersion != "2" {
		t.Errorf("version %s, outputs:\n%s", ModuleVersion, outputs)
	}
}
