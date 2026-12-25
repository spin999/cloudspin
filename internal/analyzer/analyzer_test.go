package analyzer_test

import (
	"encoding/json/v2"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"syscall"
	"testing"

	"getspin/internal/analyzer"
	"getspin/internal/domain"
)

// repo creates a repository. Values that are not strings are written as JSON.
func repo(t *testing.T, files map[string]any) string {
	t.Helper()
	root := t.TempDir()
	if err := os.Mkdir(filepath.Join(root, ".git"), 0o755); err != nil {
		t.Fatal(err)
	}
	for name, content := range files {
		path := filepath.Join(root, name)
		text, ok := content.(string)
		if !ok {
			data, err := json.Marshal(content)
			if err != nil {
				t.Fatal(err)
			}
			text = string(data)
		}
		if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(path, []byte(text), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	return root
}

type fields = map[string]any

func pkg(dependencies map[string]string, extra ...fields) fields {
	p := fields{"name": "@me/My App", "scripts": fields{"build": "vite build"}, "dependencies": dependencies}
	for _, e := range extra {
		for k, v := range e {
			p[k] = v
		}
	}
	return p
}

type deps = map[string]string

func analyze(t *testing.T, root string) domain.ProjectSpec {
	t.Helper()
	spec, err := analyzer.Analyzer{}.AnalyzeProject(t.Context(), root)
	if err != nil {
		t.Fatal(err)
	}
	return spec
}

func asked(spec domain.ProjectSpec) string {
	var names []string
	for _, u := range spec.Unresolved {
		names = append(names, string(u.Field))
	}
	return strings.Join(names, ",")
}

func equal[T comparable](t *testing.T, what string, got, want T) {
	t.Helper()
	if got != want {
		t.Errorf("%s: got %v, want %v", what, got, want)
	}
}

func TestReactWithVite(t *testing.T) {
	spec := analyze(t, repo(t, fields{
		"package.json":   pkg(deps{"react": "^19", "vite": "^7.1.0"}),
		"pnpm-lock.yaml": "", "tsconfig.json": "{}", ".nvmrc": "v22.18.0\n",
		"vite.config.ts": "export default defineConfig({ plugins: [react()] })",
		"index.html":     "<title>%VITE_TITLE%</title>",
		"src/main.tsx":   "const { VITE_API_URL } = import.meta.env; // VITE_COMMENTED\nfetch('https://x.test/a')\n/* VITE_ALSO */ // don't\nimport.meta.env.VITE_LAST",
		"dist/old.js":    "VITE_OLD",
	}))
	equal(t, "name", spec.Name, "my-app")
	equal(t, "framework", spec.Framework, domain.FrameworkVite)
	equal(t, "version", spec.FrameworkVersion, "^7.1.0")
	equal(t, "language", spec.Language, "typescript")
	equal(t, "runtime", spec.Runtime, "node@22.18.0")
	equal(t, "routing", spec.Routing, domain.RoutingSPA)
	equal(t, "build", spec.Build, domain.BuildCommands{Install: "pnpm install --frozen-lockfile", Command: "pnpm build", Output: "dist"})
	equal(t, "variables", strings.Join(spec.ReferencedEnv, ","), "VITE_API_URL,VITE_LAST,VITE_TITLE")
	equal(t, "questions", asked(spec), "")
}

func TestViteOutputIsReadOnlyFromLiterals(t *testing.T) {
	const ask = "build.output"
	tests := []struct{ config, build, want string }{
		{"export default { build: { outDir: './web/out/' } }", "vite build", "web/out"},
		{`export default { "build": { "outDir": "web" } }`, "vite build", "web"},
		{"export default { build: { outDir: `web` as const } }", "vite build", "web"},
		{"export default { build: { /* outDir: 'no' */ } }", "vite build", "dist"},
		{"export default { build: { myoutDir: 'no', outDirs: 'no' } }", "vite build", "dist"},
		{"export default {}", "tsc && vite build --outDir public_html", "public_html"},
		{"export default { build: { outDir: process.env.OUT } }", "vite build", ask},
		{"const outDir = f(); export default { build: { outDir } }", "vite build", ask},
		{"export default { build: { outDir: 'a' + suffix } }", "vite build", ask},
		{"export default { build: { outDir: 'a'\n + suffix } }", "vite build", ask},
		{"export default { build: { outDir: `${x}/a` } }", "vite build", ask},
		{"export default prod ? { outDir: 'a' } : { outDir: 'b' }", "vite build", ask},
		{"export default { root: 'client' }", "vite build", ask},
		{"export default { build: { outDir: '../outside' } }", "vite build", ask},
	}
	for _, tt := range tests {
		spec := analyze(t, repo(t, fields{
			"package.json": pkg(deps{"vite": "7"}, fields{"scripts": fields{"build": tt.build}}), "package-lock.json": "{}", "vite.config.js": tt.config,
		}))
		got := spec.Build.Output
		if got == "" {
			got = asked(spec)
		}
		equal(t, tt.config, got, tt.want)
	}
}

func TestVue(t *testing.T) {
	spec := analyze(t, repo(t, fields{"package.json": pkg(deps{"vue": "3", "vite": "7"}), "yarn.lock": "# yarn lockfile v1"}))
	equal(t, "framework", spec.Framework, domain.FrameworkVue)
	equal(t, "install", spec.Build.Install, "yarn install --frozen-lockfile")
	cli := analyze(t, repo(t, fields{"package.json": pkg(deps{"vue": "3", "@vue/cli-service": "5"}), "yarn.lock": "", "vue.config.js": "module.exports = { outputDir: 'web' }"}))
	equal(t, "output", cli.Build.Output, "web")
	equal(t, "install", cli.Build.Install, "yarn install --immutable")
}

func TestAngular(t *testing.T) {
	angular := func(build fields) domain.ProjectSpec {
		data, _ := json.Marshal(fields{"projects": fields{
			"shop": fields{"projectType": "application", "architect": fields{"build": build}},
			"lib":  fields{"projectType": "library", "architect": fields{"build": build}},
		}})
		// Angular's own files contain comments and trailing commas.
		text := "// comment\n" + strings.TrimSuffix(string(data), "}") + ",}"
		return analyze(t, repo(t, fields{"package.json": pkg(deps{"@angular/core": "20"}), "package-lock.json": "{}", "angular.json": text}))
	}
	const app = "@angular/build:application"
	equal(t, "default", angular(fields{"builder": app, "options": fields{}}).Build.Output, "dist/shop/browser")
	equal(t, "custom", angular(fields{"builder": app, "options": fields{"outputPath": fields{"base": "out", "browser": ""}}}).Build.Output, "out")
	equal(t, "older builder", angular(fields{"builder": "@angular-devkit/build-angular:browser", "options": fields{"outputPath": "dist/x"}}).Build.Output, "dist/x")
	equal(t, "production wins", angular(fields{
		"builder": app, "options": fields{"outputPath": "a"}, "configurations": fields{"production": fields{"outputPath": "b"}},
	}).Build.Output, "b/browser")
	equal(t, "ssr", angular(fields{"builder": app, "options": fields{"ssr": fields{"entry": "s.ts"}}}).ApplicationType, domain.ApplicationServer)
	equal(t, "ssr off", angular(fields{"builder": app, "options": fields{"ssr": false}}).ApplicationType, domain.ApplicationStatic)
	equal(t, "prerendered", angular(fields{"builder": app, "options": fields{"ssr": true, "outputMode": "static"}}).ApplicationType, domain.ApplicationStatic)
}

func TestNextIsSupportedOnlyAsAStaticExport(t *testing.T) {
	next := func(config string) domain.ProjectSpec {
		return analyze(t, repo(t, fields{"package.json": pkg(deps{"next": "16"}), "bun.lock": "", "next.config.mjs": config}))
	}
	ready := next("export default { output: 'export', trailingSlash: true }")
	equal(t, "type", ready.ApplicationType, domain.ApplicationStatic)
	equal(t, "output", ready.Build.Output, "out")
	equal(t, "questions", asked(ready), "")
	equal(t, "trailing slash", asked(next("export default { output: 'export' }")), "routing")
	equal(t, "default", next("export default {}").ApplicationType, domain.ApplicationServer)
	equal(t, "standalone", next("export default { output: 'standalone' }").ApplicationType, domain.ApplicationServer)
	equal(t, "computed", next("export default { output: isProd ? 'export' : undefined }").ApplicationType, domain.ApplicationUnknown)
}

func TestPlainHTMLAndUnsupportedFrameworks(t *testing.T) {
	html := analyze(t, repo(t, fields{"index.html": "<h1>Hi</h1>"}))
	equal(t, "framework", html.Framework, domain.FrameworkStatic)
	equal(t, "build", html.Build, domain.BuildCommands{Output: "."})
	for _, dependency := range []string{"nuxt", "@sveltejs/kit", "astro", "react-scripts"} {
		spec := analyze(t, repo(t, fields{"package.json": pkg(deps{dependency: "1", "vite": "7", "vue": "3"}), "package-lock.json": "{}"}))
		if err := spec.CheckDeployable(); !domain.HasCode(err, domain.CodeUnsupportedProject) {
			t.Errorf("%s: got %v", dependency, err)
		}
	}
}

func TestMonorepoUsesTheLockFileAboveTheApplication(t *testing.T) {
	root := repo(t, fields{
		"package.json": fields{"packageManager": "pnpm@10.0.0"}, "pnpm-lock.yaml": "",
		"apps/web/package.json": pkg(deps{"vite": "7"}), "apps/web/Dockerfile": "FROM x",
	})
	spec := analyze(t, filepath.Join(root, "apps/web"))
	equal(t, "root", spec.Root, "apps/web")
	equal(t, "lock file", spec.LockFile, "pnpm-lock.yaml")
	equal(t, "package manager", spec.PackageManager, domain.PNPM)
	equal(t, "Dockerfile", spec.Dockerfile, "apps/web/Dockerfile")
	equal(t, "repository root", asked(analyze(t, root)), "framework")
}

func TestLockFileProblemsAreQuestions(t *testing.T) {
	spec := analyze(t, repo(t, fields{"package.json": pkg(deps{"vite": "7"}), "yarn.lock": "", "package-lock.json": "{}"}))
	equal(t, "package manager", spec.PackageManager, "")
	equal(t, "commands", spec.Build.Install+spec.Build.Command, "")
	equal(t, "conflicting", asked(spec), "build.install")
	equal(t, "missing", asked(analyze(t, repo(t, fields{"package.json": pkg(deps{"vite": "7"})}))), "build.install")
}

func TestNodeVersion(t *testing.T) {
	for allowed, want := range map[string]string{"22.x": "node@22", "^20.19.0": "node@20", ">=20": "node@24", ">=26": "node@26", "": "node@24", "18 || 20": "node@24"} {
		spec := analyze(t, repo(t, fields{"package.json": pkg(nil, fields{"engines": fields{"node": allowed}})}))
		equal(t, allowed, spec.Runtime, want)
		equal(t, allowed+" asks", strings.Contains(asked(spec), "build.runtime"), allowed == "18 || 20")
	}
}

func TestUntrustedRepositories(t *testing.T) {
	outside := filepath.Join(t.TempDir(), "package.json")
	if err := os.WriteFile(outside, []byte(`{"dependencies":{"vite":"7"}}`), 0o644); err != nil {
		t.Fatal(err)
	}
	root := repo(t, fields{"index.html": "", ".hidden/a.js": "VITE_HIDDEN"})
	if err := os.Symlink(outside, filepath.Join(root, "package.json")); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(filepath.Dir(outside), filepath.Join(root, "linked")); err != nil {
		t.Fatal(err)
	}
	// Reading a named pipe would block forever.
	if err := syscall.Mkfifo(filepath.Join(root, "pipe.js"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := syscall.Mkfifo(filepath.Join(root, ".nvmrc"), 0o644); err != nil {
		t.Fatal(err)
	}
	spec := analyze(t, root)
	equal(t, "a link outside was followed", spec.Framework, domain.FrameworkStatic)
	equal(t, "variables", len(spec.ReferencedEnv), 0)

	_, err := analyzer.Analyzer{}.AnalyzeProject(t.Context(), filepath.Join(root, "nowhere"))
	equal(t, "missing directory", domain.HasCode(err, domain.CodeInvalidInput), true)
	_, err = analyzer.Analyzer{}.AnalyzeProject(t.Context(), repo(t, fields{"package.json": "SECRET {"}))
	if !domain.HasCode(err, domain.CodeUnsupportedProject) || strings.Contains(fmt.Sprintf("%+v", err), "SECRET") {
		t.Errorf("got %v", err)
	}
}

func TestProjectName(t *testing.T) {
	equal(t, "scoped", analyzer.ProjectName("@org/123-Web_App!"), "web-app")
	equal(t, "fallback", analyzer.ProjectName("---", ""), "app")
	long := analyzer.ProjectName(strings.Repeat("a", 39) + "-b")
	equal(t, "long", slices.Contains([]string{strings.Repeat("a", 39)}, long) && domain.ValidProjectName(long), true)
}
