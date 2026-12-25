// Package config reads and writes getspin.yaml. The rules for a valid configuration are
// in package domain.
package config

import (
	"errors"
	"fmt"
	"io/fs"
	"os"

	"go.yaml.in/yaml/v3"

	"getspin/internal/domain"
)

const maxFileBytes = 1 << 20

// Load reads the configuration file at path. It returns CONFIG_MISSING when there is none.
func Load(path string) (domain.Config, error) {
	info, err := os.Stat(path)
	if errors.Is(err, fs.ErrNotExist) {
		return domain.Config{}, &domain.Error{
			Code: domain.CodeConfigMissing, Message: domain.ConfigFile + " does not exist yet.", NextStep: "Run getspin init.", Err: err,
		}
	}
	if err == nil && (!info.Mode().IsRegular() || info.Size() > maxFileBytes) {
		err = errors.New("not a regular file, or too large")
	}
	var text []byte
	if err == nil {
		text, err = os.ReadFile(path)
	}
	if err != nil {
		return domain.Config{}, &domain.Error{Code: domain.CodeConfigInvalid, Message: domain.ConfigFile + " cannot be read.", Err: err}
	}
	return Parse(text)
}

// Parse returns a CONFIG_INVALID error that lists every problem in text.
//
// It walks the YAML tree instead of decoding into a struct, so that each problem is
// reported at its path and no value is silently converted. An unquoted account ID, for
// example, is a number and would lose its leading zeros.
func Parse(text []byte) (domain.Config, error) {
	var document yaml.Node
	if err := yaml.Unmarshal(text, &document); err != nil {
		return domain.Config{}, invalid(domain.Issues{{Message: "is not valid YAML"}}, err)
	}
	if len(document.Content) == 0 {
		return domain.Config{}, invalid(domain.Issues{{Message: "is empty"}}, nil)
	}

	var issues domain.Issues
	cfg := decode(&reader{issues: &issues}, document.Content[0])
	cfg.Normalize()
	// A field that could not be read is also invalid. Report it once.
	unread := issues
	for _, issue := range cfg.Validate() {
		if !unread.Has(issue.Path) && !coveredByParent(unread, issue.Path) {
			issues = append(issues, issue)
		}
	}
	if len(issues) > 0 {
		return domain.Config{}, invalid(issues, nil)
	}
	return cfg, nil
}

func decode(r *reader, root *yaml.Node) domain.Config {
	cfg := domain.DefaultConfig()
	top := r.mapping("", root, "version", "project", "source", "build", "target", "releases")
	top.integer("version", &cfg.Version)

	project := top.child("project", "name", "root", "framework")
	project.text("name", &cfg.Project.Name)
	project.text("root", &cfg.Project.Root)
	project.text("framework", (*string)(&cfg.Project.Framework))

	source := top.child("source", "remote", "branch", "local_changes")
	source.text("remote", &cfg.Source.Remote)
	source.text("branch", &cfg.Source.Branch)
	source.text("local_changes", (*string)(&cfg.Source.LocalChanges))

	build := top.child("build", "runtime", "install", "command", "output", "network", "install_secrets", "env")
	build.text("runtime", &cfg.Build.Runtime)
	build.text("install", &cfg.Build.Install)
	build.text("command", &cfg.Build.Command)
	build.text("output", &cfg.Build.Output)
	build.text("network", (*string)(&cfg.Build.Network))
	build.texts("install_secrets", &cfg.Build.InstallSecrets)
	env := build.child("env")
	cfg.Build.Env = make(map[string]domain.BuildVariable, len(env.values))
	for name := range env.values {
		entry := env.child(name, "value", "from_env")
		var variable domain.BuildVariable
		if _, ok := entry.values["value"]; ok {
			variable.Value = new(string)
			entry.text("value", variable.Value)
		}
		entry.text("from_env", &variable.FromEnv)
		cfg.Build.Env[name] = variable
	}

	target := top.child("target", "provider", "account_id", "region", "service", "routing")
	target.text("provider", (*string)(&cfg.Target.Provider))
	target.text("account_id", &cfg.Target.AccountID)
	target.text("region", &cfg.Target.Region)
	target.text("service", &cfg.Target.Service)
	target.text("routing", (*string)(&cfg.Target.Routing))

	top.child("releases", "retain").integer("retain", &cfg.Releases.Retain)
	return cfg
}

func invalid(issues domain.Issues, cause error) error {
	return &domain.Error{
		Code: domain.CodeConfigInvalid, Message: fmt.Sprintf("%s is invalid: %s", domain.ConfigFile, issues),
		NextStep: fmt.Sprintf("Fix %s and try again.", domain.ConfigFile), Details: map[string]any{"issues": issues}, Err: cause,
	}
}
