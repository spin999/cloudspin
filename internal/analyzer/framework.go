package analyzer

import (
	"regexp"
	"strings"

	"getspin/internal/domain"
)

const (
	askOutput     = "Which directory does the build write to?"
	assumeSPA     = "Unknown page paths will return the entry page, as single-page apps expect."
	angularModern = ":application"
)

// unsupportedFrameworks are built on Vite or Vue, but have their own output and server
// model, so they must be recognized first.
var unsupportedFrameworks = []struct{ dependency, name string }{
	{"nuxt", "Nuxt"}, {"@sveltejs/kit", "SvelteKit"}, {"@remix-run/dev", "Remix"},
	{"@react-router/dev", "React Router framework mode"}, {"@tanstack/react-start", "TanStack Start"},
	{"@solidjs/start", "SolidStart"}, {"astro", "Astro"}, {"gatsby", "Gatsby"}, {"react-scripts", "Create React App"},
}

var serverLibraries = []string{"express", "fastify", "koa", "hono", "@nestjs/core", "@hapi/hapi"}

var (
	viteServerBuild  = regexp.MustCompile(`\bvite\s+build\b[^&|;]*\s--ssr\b`)
	viteOutputFlag   = regexp.MustCompile(`--outDir[=\s]+["']?([^\s"']+)`)
	viteCustomInputs = regexp.MustCompile(`(?s)\b(?:rollupOptions|rolldownOptions)\b.*?\binput\b`)
	nextTrailing     = regexp.MustCompile(`\btrailingSlash\s*:\s*true\b`)
)

func (a *analysis) detectFramework() error {
	for _, u := range unsupportedFrameworks {
		if a.version(u.dependency) != "" {
			a.ask(domain.FieldFramework, "%s is not supported yet.", u.name)
			return nil
		}
	}
	for _, library := range serverLibraries {
		if a.version(library) != "" {
			a.assume(domain.FieldApplicationType, "%s is installed. Only the static front end will be deployed, not a server.", library)
			break
		}
	}

	switch {
	case a.version("next") != "":
		a.detectNext()
	case a.version("@angular/core") != "":
		return a.detectAngular()
	case a.version("vite") != "" && a.version("vue") != "":
		a.detectVite(domain.FrameworkVue, a.version("vue"))
	case a.version("vite") != "":
		a.detectVite(domain.FrameworkVite, a.version("vite"))
	case a.version("@vue/cli-service") != "":
		a.detectVueCLI()
	default:
		a.detectHTML()
	}
	return nil
}

// static records a framework that produces static files. An empty output means that it
// could not be determined.
func (a *analysis) static(framework domain.Framework, version string, routing domain.Routing, output string) {
	a.spec.Framework, a.spec.FrameworkVersion = framework, version
	a.spec.ApplicationType = domain.ApplicationStatic
	a.spec.Routing, a.spec.Build.Output = routing, output
}

func (a *analysis) notStatic(framework domain.Framework, version string, kind domain.ApplicationType, question string) {
	a.spec.Framework, a.spec.FrameworkVersion, a.spec.ApplicationType = framework, version, kind
	a.ask(domain.FieldApplicationType, "%s", question)
}

func (a *analysis) detectHTML() {
	if _, ok := a.repo.readProject("index.html"); !ok {
		a.ask(domain.FieldFramework, "No supported application was found here. For a monorepo, choose the application directory with --project.")
		return
	}
	if a.buildScript() != "" {
		a.static(domain.FrameworkStatic, "", domain.RoutingMultiPage, "")
		a.ask(domain.FieldOutput, askOutput)
		return
	}
	a.static(domain.FrameworkStatic, "", domain.RoutingMultiPage, ".")
	a.assume(domain.FieldOutput, "This directory is the website. Every committed file in it will be public.")
}

func (a *analysis) detectVueCLI() {
	config := a.repo.firstInProject("vue.config.js", "vue.config.cjs", "vue.config.mjs")
	output := findOption(config, "outputDir").or("dist")
	if output == "" {
		a.ask(domain.FieldOutput, askOutput)
	}
	a.assume(domain.FieldRouting, assumeSPA)
	a.static(domain.FrameworkVue, a.version("vue"), domain.RoutingSPA, output)
}

func (a *analysis) detectNext() {
	version := a.version("next")
	config := a.repo.firstInProject(configNames("next.config")...)
	switch output := findOption(config, "output"); {
	case output.kind == optionComputed:
		a.notStatic(domain.FrameworkNext, version, domain.ApplicationUnknown, `Is Next.js configured with output: "export"? The setting could not be read.`)
		a.spec.Routing = domain.RoutingMultiPage
		return
	case output.value != "export":
		a.notStatic(domain.FrameworkNext, version, domain.ApplicationServer, `This Next.js app needs a server. Only static export (output: "export") is supported.`)
		return
	}
	if !nextTrailing.MatchString(stripComments(config)) {
		a.ask(domain.FieldRouting, "Will you set trailingSlash: true in the Next.js configuration? Without it, pages such as /about will not be found.")
	}
	directory := findOption(config, "distDir").or("out")
	if directory == "" {
		a.ask(domain.FieldOutput, "Which directory does the static export write to?")
	}
	a.static(domain.FrameworkNext, version, domain.RoutingMultiPage, directory)
}

func (a *analysis) detectVite(framework domain.Framework, version string) {
	script := a.buildScript()
	if viteServerBuild.MatchString(script) {
		a.notStatic(framework, version, domain.ApplicationServer, "The build script creates a server bundle, which is not supported yet.")
		return
	}
	config := a.repo.firstInProject(configNames("vite.config")...)
	output := findOption(config, "outDir").or("dist")
	if flag := viteOutputFlag.FindStringSubmatch(script); flag != nil {
		output = flag[1]
	}
	// A custom Vite root changes what outDir is relative to.
	if findOption(config, "root").kind != optionAbsent {
		output = ""
	}
	if output == "" {
		a.ask(domain.FieldOutput, askOutput+" The Vite configuration sets it in code.")
	}
	if base := findOption(config, "base"); base.or("/") != "/" {
		a.assume(domain.FieldTarget, "The Vite base option is customized. getSpin serves the site from the root of its domain, so check that assets load.")
	}
	if viteCustomInputs.MatchString(stripComments(config)) {
		a.ask(domain.FieldRouting, "The build has custom entry points. Is this a single-page app (spa) or a multi-page site (multi_page)?")
	} else {
		a.assume(domain.FieldRouting, assumeSPA)
	}
	a.static(framework, version, domain.RoutingSPA, output)
}

func (a *analysis) detectAngular() error {
	version := a.version("@angular/core")
	var workspace object
	if text, ok := a.repo.readProject("angular.json"); ok {
		var err error
		if workspace, err = parseObject(text, "angular.json"); err != nil {
			return err
		}
	}
	projects := workspace.object("projects")
	var app string
	var build object
	applications := 0
	for name := range projects {
		project := projects.object(name)
		target := project.object("architect").object("build")
		if project.text("projectType") != "library" && len(target) > 0 {
			app, build = name, target
			applications++
		}
	}
	if applications != 1 {
		a.ask(domain.FieldOutput, "Which directory does the Angular production build write to?")
		a.static(domain.FrameworkAngular, version, domain.RoutingSPA, "")
		return nil
	}

	// The production configuration overrides the shared options.
	setting := func(key string) any {
		if value := build.object("configurations").object("production")[key]; value != nil {
			return value
		}
		return build.object("options")[key]
	}
	mode, ssr := setting("outputMode"), setting("ssr")
	if mode == "server" || (ssr != nil && ssr != false && mode != "static") {
		a.notStatic(domain.FrameworkAngular, version, domain.ApplicationServer, "This Angular app uses server-side rendering, which is not supported yet.")
		return nil
	}
	a.assume(domain.FieldRouting, assumeSPA)
	// The application builder puts browser files in a subdirectory. The older one does not.
	nested := strings.HasSuffix(build.text("builder"), angularModern)
	a.static(domain.FrameworkAngular, version, domain.RoutingSPA, angularOutput(app, setting("outputPath"), nested))
	return nil
}

func angularOutput(app string, outputPath any, nested bool) string {
	base, browser := "dist/"+app, ""
	if nested {
		browser = "browser"
	}
	switch value := outputPath.(type) {
	case string:
		base = value
	case map[string]any:
		if configured, ok := value["base"].(string); ok {
			base = configured
		}
		if configured, ok := value["browser"].(string); ok && nested {
			browser = configured
		}
	}
	if browser == "" {
		return base
	}
	return base + "/" + browser
}

func configNames(base string) []string {
	var names []string
	for _, extension := range []string{"ts", "mts", "cts", "js", "mjs", "cjs"} {
		names = append(names, base+"."+extension)
	}
	return names
}
