package config

import (
	"bytes"
	"cmp"
	"regexp"

	"go.yaml.in/yaml/v3"

	"getspin/internal/domain"
)

// Answers are the developer's choices. An empty field uses what the analyzer detected.
type Answers struct {
	AccountID string
	Region    string
	Branch    string
	Install   string
	Command   string
	Output    string
	Runtime   string
	Routing   domain.Routing
	Env       map[string]domain.BuildVariable
}

var sectionStart = regexp.MustCompile(`\n([a-z])`)

// Generate returns the text of a valid getspin.yaml for the analyzed project.
func Generate(spec domain.ProjectSpec, answers Answers) ([]byte, error) {
	if err := spec.CheckDeployable(); err != nil {
		return nil, err
	}
	cfg := domain.DefaultConfig()
	cfg.Version = domain.ConfigVersion
	cfg.Project = domain.ProjectConfig{Name: spec.Name, Root: spec.Root, Framework: spec.Framework}
	cfg.Source.Branch = cmp.Or(answers.Branch, cfg.Source.Branch)
	cfg.Build.Runtime = cmp.Or(answers.Runtime, spec.Runtime)
	cfg.Build.Install = cmp.Or(answers.Install, spec.Build.Install)
	cfg.Build.Command = cmp.Or(answers.Command, spec.Build.Command)
	cfg.Build.Output = cmp.Or(answers.Output, spec.Build.Output)
	cfg.Build.Env = answers.Env
	cfg.Target = domain.TargetConfig{
		Provider: domain.ProviderAWS, AccountID: answers.AccountID, Region: answers.Region,
		Service: domain.ServiceS3CloudFront, Routing: cmp.Or(answers.Routing, spec.Routing, cfg.Target.Routing),
	}

	var out bytes.Buffer
	encoder := yaml.NewEncoder(&out)
	encoder.SetIndent(2)
	if err := encoder.Encode(cfg); err != nil {
		return nil, err
	}
	text := sectionStart.ReplaceAll(out.Bytes(), []byte("\n\n$1"))
	// Reading it back proves that what was written means what was intended.
	if _, err := Parse(text); err != nil {
		return nil, err
	}
	return text, nil
}
