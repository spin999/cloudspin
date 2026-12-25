package domain

import (
	"maps"
	"slices"
	"strings"
)

// ConfigFile is the name of the configuration file, which lives at the repository root.
const ConfigFile = "getspin.yaml"

const ConfigVersion = 1

// LocalChangePolicy says what to do with work that is not on the deployment branch.
type LocalChangePolicy string

const (
	LocalChangesAsk    LocalChangePolicy = "ask"
	LocalChangesIgnore LocalChangePolicy = "ignore"
	LocalChangesFail   LocalChangePolicy = "fail"
)

// NetworkMode says when the build sandbox may use the network.
type NetworkMode string

const (
	NetworkInstallOnly NetworkMode = "install_only"
	NetworkFull        NetworkMode = "full"
)

func (n NetworkMode) Valid() bool { return oneOf(n, NetworkInstallOnly, NetworkFull) }

type Provider string

const ProviderAWS Provider = "aws"

// ServiceS3CloudFront is the only hosting service in the MVP.
const ServiceS3CloudFront = "s3-cloudfront"

const (
	// The live release and its predecessor are never deleted, so 2 is the minimum.
	minRetain = 2
	maxRetain = 100
)

// Config is the content of getspin.yaml.
type Config struct {
	Version  int            `yaml:"version"`
	Project  ProjectConfig  `yaml:"project"`
	Source   SourceConfig   `yaml:"source"`
	Build    BuildConfig    `yaml:"build"`
	Target   TargetConfig   `yaml:"target"`
	Releases ReleasesConfig `yaml:"releases"`
}

type ProjectConfig struct {
	Name      string    `yaml:"name"`
	Root      string    `yaml:"root"`
	Framework Framework `yaml:"framework"`
}

type SourceConfig struct {
	Remote       string            `yaml:"remote"`
	Branch       string            `yaml:"branch"`
	LocalChanges LocalChangePolicy `yaml:"local_changes"`
}

type BuildConfig struct {
	Runtime string `yaml:"runtime"`
	// Plain HTML sites may have neither an install nor a build command.
	Install string      `yaml:"install,omitempty"`
	Command string      `yaml:"command,omitempty"`
	Output  string      `yaml:"output"`
	Network NetworkMode `yaml:"network"`
	// InstallSecrets names variables of the deploying machine that only the install
	// command receives, such as a token for a private package registry.
	InstallSecrets []string                 `yaml:"install_secrets,omitempty"`
	Env            map[string]BuildVariable `yaml:"env"`
}

// BuildVariable is either a public Value or the name of a variable to read from the
// environment of the deploying machine. Value is a pointer because "" is a valid value.
type BuildVariable struct {
	Value   *string `yaml:"value,omitempty"`
	FromEnv string  `yaml:"from_env,omitempty"`
}

type TargetConfig struct {
	Provider  Provider `yaml:"provider"`
	AccountID string   `yaml:"account_id"`
	Region    string   `yaml:"region"`
	Service   string   `yaml:"service"`
	Routing   Routing  `yaml:"routing"`
}

type ReleasesConfig struct {
	Retain int `yaml:"retain"`
}

// DefaultConfig returns the values used for settings a developer leaves out.
func DefaultConfig() Config {
	return Config{
		Project:  ProjectConfig{Root: "."},
		Source:   SourceConfig{Remote: "origin", Branch: "main", LocalChanges: LocalChangesAsk},
		Build:    BuildConfig{Network: NetworkInstallOnly},
		Target:   TargetConfig{Routing: RoutingSPA},
		Releases: ReleasesConfig{Retain: 10},
	}
}

// cloudCredentials may not be named in the configuration. It comes from the repository,
// which must not be able to ask for the login to the developer's cloud account.
var cloudCredentials = map[string]bool{
	"AWS_ACCESS_KEY_ID": true, "AWS_SECRET_ACCESS_KEY": true, "AWS_SESSION_TOKEN": true,
	"AWS_SECURITY_TOKEN": true, "AWS_CONTAINER_AUTHORIZATION_TOKEN": true,
}

// Validate returns every problem in the configuration.
func (c Config) Validate() Issues {
	var is Issues
	is.Check(c.Version == ConfigVersion, "version", "must be 1")

	is.Check(ValidProjectName(c.Project.Name), "project.name", "must be 1-40 lowercase letters, digits or hyphens")
	is.Check(ValidRelativeDirectory(c.Project.Root), "project.root", "must be a directory inside the repository")
	is.Check(c.Project.Framework.Valid(), "project.framework", "must be vite, vue, angular, static or nextjs")

	is.Check(ValidRemoteName(c.Source.Remote), "source.remote", "must be a Git remote name")
	is.Check(ValidBranchName(c.Source.Branch), "source.branch", "must be a valid Git branch name")
	is.Check(oneOf(c.Source.LocalChanges, LocalChangesAsk, LocalChangesIgnore, LocalChangesFail), "source.local_changes", "must be ask, ignore or fail")

	is.Check(ValidRuntime(c.Build.Runtime), "build.runtime", "must look like node@24")
	is.Check(ValidRelativeDirectory(c.Build.Output), "build.output", "must be a directory inside the project")
	is.Check(c.Build.Network.Valid(), "build.network", "must be install_only or full")
	for _, name := range slices.Sorted(maps.Keys(c.Build.Env)) {
		path, v := "build.env."+name, c.Build.Env[name]
		is.Check(ValidEnvName(name), path, "must be a variable name")
		is.Check((v.Value != nil) != (v.FromEnv != ""), path, "needs either value or from_env")
		is.Check(v.FromEnv == "" || ValidEnvName(v.FromEnv), path+".from_env", "must be a variable name")
		is.Check(!cloudCredentials[v.FromEnv], path+".from_env", "must not be a cloud credential")
	}
	seen := map[string]bool{}
	for _, name := range c.Build.InstallSecrets {
		_, public := c.Build.Env[name]
		is.Check(ValidEnvName(name), "build.install_secrets", "must list variable names")
		is.Check(!cloudCredentials[name], "build.install_secrets", "must not name a cloud credential")
		is.Check(!public, "build.install_secrets", "must not name a variable in build.env, which is public")
		is.Check(!seen[name], "build.install_secrets", "must not repeat a name")
		seen[name] = true
	}

	is.Check(c.Target.Provider == ProviderAWS, "target.provider", "must be aws")
	is.Check(ValidAccountID(c.Target.AccountID), "target.account_id", "must be a quoted 12-digit account ID")
	is.Check(ValidRegion(c.Target.Region), "target.region", "must be an AWS region")
	is.Check(c.Target.Service == ServiceS3CloudFront, "target.service", "must be "+ServiceS3CloudFront)
	is.Check(c.Target.Routing.Valid(), "target.routing", "must be spa or multi_page")

	is.Check(c.Releases.Retain >= minRetain && c.Releases.Retain <= maxRetain, "releases.retain", "must be from 2 to 100")
	return is
}

// Normalize trims commands, so that a blank one counts as absent.
func (c *Config) Normalize() {
	c.Build.Install = strings.TrimSpace(c.Build.Install)
	c.Build.Command = strings.TrimSpace(c.Build.Command)
}
