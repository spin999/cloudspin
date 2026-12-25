// Package analyzer describes an application by reading its files. It never runs project
// code, installs anything or uses the network.
//
// When the files do not settle something, the analyzer adds a question for the developer
// instead of guessing. When it relies on a convention, it says so in an assumption.
package analyzer

import (
	"context"
	"fmt"
	"maps"
	"path"
	"regexp"
	"slices"
	"strings"

	"getspin/internal/domain"
)

const maxSourceFiles = 5000

// publicVariable matches variables that build tools write into the public site.
var publicVariable = regexp.MustCompile(`\b(?:VITE|NEXT_PUBLIC|VUE_APP)_[A-Za-z0-9_]*[A-Za-z0-9]\b`)

// Analyzer implements engine.ProjectAnalyzer.
type Analyzer struct{}

// AnalyzeProject describes the application in projectRoot.
func (Analyzer) AnalyzeProject(ctx context.Context, projectRoot string) (domain.ProjectSpec, error) {
	repo, err := openRepository(projectRoot)
	if err != nil {
		return domain.ProjectSpec{}, err
	}
	defer repo.close()

	a := analysis{repo: repo}
	if text, ok := repo.readProject("package.json"); ok {
		if a.pkg, err = parseObject(text, "package.json"); err != nil {
			return domain.ProjectSpec{}, err
		}
	}
	if err := a.run(ctx); err != nil {
		return domain.ProjectSpec{}, err
	}
	return a.spec, nil
}

// analysis fills in a specification step by step.
type analysis struct {
	repo *repository
	// pkg is package.json, or nil when there is none.
	pkg  object
	spec domain.ProjectSpec
}

func (a *analysis) assume(field domain.Field, format string, args ...any) {
	a.spec.Assumptions = append(a.spec.Assumptions, domain.Assumption{Field: field, Reason: fmt.Sprintf(format, args...)})
}

func (a *analysis) ask(field domain.Field, format string, args ...any) {
	a.spec.Unresolved = append(a.spec.Unresolved, domain.Question{Field: field, Question: fmt.Sprintf(format, args...)})
}

func (a *analysis) run(ctx context.Context) error {
	a.spec.Name = ProjectName(a.pkg.text("name"), a.repo.name)
	a.spec.Root = a.repo.project
	a.spec.ApplicationType = domain.ApplicationUnknown
	a.detectLanguage()
	if err := a.detectFramework(); err != nil {
		return err
	}
	a.detectToolchain()
	if a.pkg != nil && a.spec.Framework != "" && a.spec.Framework != domain.FrameworkStatic &&
		a.spec.Build.Command == "" && a.spec.Question(domain.FieldInstall) == "" {
		a.ask(domain.FieldCommand, "Which command builds the application? package.json has no build script.")
	}
	a.checkOutput()
	a.detectRuntime()
	if _, ok := a.repo.readProject("Dockerfile"); ok {
		a.spec.Dockerfile = path.Join(a.repo.project, "Dockerfile")
	}
	return a.findVariables(ctx)
}

func (a *analysis) detectLanguage() {
	if a.pkg == nil {
		return
	}
	a.spec.Language = "javascript"
	if _, ok := a.repo.readProject("tsconfig.json"); ok || a.version("typescript") != "" {
		a.spec.Language = "typescript"
	}
}

// version returns the declared version of a dependency, or "" when it is not one.
func (a *analysis) version(dependency string) string {
	if v := a.pkg.object("dependencies").text(dependency); v != "" {
		return v
	}
	return a.pkg.object("devDependencies").text(dependency)
}

func (a *analysis) buildScript() string { return a.pkg.object("scripts").text("build") }

func (a *analysis) checkOutput() {
	output := a.spec.Build.Output
	if output == "" {
		return
	}
	for strings.HasPrefix(output, "./") {
		output = output[len("./"):]
	}
	output = strings.TrimRight(output, "/")
	if output == "" {
		output = "."
	}
	if !domain.ValidRelativeDirectory(output) {
		a.ask(domain.FieldOutput, "The build writes outside the project directory. Can you change it to a directory inside the project?")
		output = ""
	}
	a.spec.Build.Output = output
}

func (a *analysis) findVariables(ctx context.Context) error {
	names := map[string]bool{}
	complete, err := a.repo.sources(ctx, maxSourceFiles, func(name, text string) {
		if path.Ext(name) != ".html" {
			text = stripComments(text)
		}
		for _, match := range publicVariable.FindAllString(text, -1) {
			names[match] = true
		}
	})
	if err != nil {
		return err
	}
	if !complete {
		a.assume(domain.FieldEnv, "Only the first %d source files were searched for build variables.", maxSourceFiles)
	}
	a.spec.ReferencedEnv = slices.Sorted(maps.Keys(names))
	return nil
}

var (
	packageScope   = regexp.MustCompile(`^@[^/]*/`)
	notNameLetters = regexp.MustCompile(`[^a-z0-9]+`)
)

// ProjectName turns the first usable candidate into a valid project name.
func ProjectName(candidates ...string) string {
	const maxLength = 40
	for _, candidate := range candidates {
		name := notNameLetters.ReplaceAllString(strings.ToLower(packageScope.ReplaceAllString(candidate, "")), "-")
		name = strings.TrimLeft(name, "-0123456789")
		name = strings.TrimRight(name[:min(maxLength, len(name))], "-")
		if name != "" {
			return name
		}
	}
	return "app"
}
