package cli

import (
	"context"
	"errors"
	"fmt"
	"io/fs"
	"maps"
	"os"
	"path/filepath"
	"slices"
	"strings"

	"getspin/internal/config"
	"getspin/internal/domain"
	"getspin/internal/secrets"
	"getspin/internal/terminal"
	"getspin/internal/workspace"
)

type initOptions struct {
	accountID, region, branch         string
	runtime, install, command, output string
	routing                           domain.Routing
	env, envFrom                      []string
	force                             bool
}

// initialize writes getspin.yaml at the repository root. project.root in the file
// points to the application.
func (s *session) initialize(ctx context.Context, options initOptions) (path string, spec domain.ProjectSpec, err error) {
	if spec, err = s.engine.AnalyzeProject(ctx, s.dir); err != nil {
		return "", spec, err
	}
	if err = spec.CheckDeployable(); err != nil {
		return "", spec, err
	}
	path = workspace.ConfigPath(s.dir)
	replace, err := s.mayReplace(ctx, path, options.force)
	if err != nil {
		return path, spec, err
	}

	s.info(renderSpec(spec))
	q := questionnaire{session: s, spec: spec, options: options}
	answers, err := q.answers(ctx)
	if err != nil {
		return path, spec, err
	}
	text, err := config.Generate(spec, answers)
	if err != nil {
		return path, spec, err
	}
	if s.interactive {
		s.info(fmt.Sprintf("\n%s\n%s", domain.ConfigFile, terminal.CleanBlock(strings.TrimSpace(string(text)))))
		agreed, err := s.Prompt.Confirm(ctx, "Write "+domain.ConfigFile+"?")
		if err != nil {
			return path, spec, err
		}
		if !agreed {
			return path, spec, cancelled{"Cancelled. No file was written."}
		}
	}
	return path, spec, writeConfig(path, text, replace)
}

func (s *session) mayReplace(ctx context.Context, path string, force bool) (bool, error) {
	if _, err := os.Lstat(path); errors.Is(err, fs.ErrNotExist) {
		return false, nil
	}
	if force {
		return true, nil
	}
	if !s.interactive {
		return false, &domain.Error{Code: domain.CodeConfigInvalid, Message: domain.ConfigFile + " already exists.", NextStep: "Use --force to replace it."}
	}
	agreed, err := s.Prompt.Confirm(ctx, domain.ConfigFile+" already exists. Replace it?")
	if err == nil && !agreed {
		err = errCancelled
	}
	return agreed, err
}

// writeConfig replaces a file in one step, so that a failure leaves the old one intact.
// Without replace, it fails if the file appeared in the meantime.
func writeConfig(path string, text []byte, replace bool) error {
	if !replace {
		file, err := os.OpenFile(path, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0o644)
		if err != nil {
			return err
		}
		_, err = file.Write(text)
		if err = errors.Join(err, file.Close()); err != nil {
			return errors.Join(err, os.Remove(path))
		}
		return nil
	}
	temporary, err := os.CreateTemp(filepath.Dir(path), "."+domain.ConfigFile+"-*")
	if err != nil {
		return err
	}
	defer os.Remove(temporary.Name()) // Fails harmlessly after the rename.
	_, err = temporary.Write(text)
	if err = errors.Join(err, temporary.Chmod(0o644), temporary.Close()); err != nil {
		return err
	}
	return os.Rename(temporary.Name(), path)
}

// questionnaire settles what the analyzer could not. Each value comes from a flag or,
// at a terminal, from a question. In a script, everything missing is reported at once.
type questionnaire struct {
	*session
	spec    domain.ProjectSpec
	options initOptions
	missing []string
}

func (q *questionnaire) answers(ctx context.Context) (config.Answers, error) {
	var a config.Answers
	steps := []func() error{
		func() error {
			return q.need(ctx, &a.AccountID, "--account-id", q.options.accountID, "AWS account ID (12 digits)", domain.ValidAccountID)
		},
		func() error {
			return q.need(ctx, &a.Region, "--region", q.options.region, "AWS region, such as ap-south-1", domain.ValidRegion)
		},
		func() error { return q.branch(ctx, &a.Branch) },
		func() error { return q.confirmType(ctx) },
		func() error { return q.routing(ctx, &a.Routing) },
		func() error {
			return q.settle(ctx, &a.Runtime, domain.FieldRuntime, "--runtime", q.options.runtime, domain.ValidRuntime)
		},
		func() error {
			return q.settle(ctx, &a.Install, domain.FieldInstall, "--install", q.options.install, notBlank)
		},
		func() error {
			return q.settle(ctx, &a.Command, domain.FieldCommand, "--build-command", q.options.command, notBlank)
		},
		func() error {
			return q.settle(ctx, &a.Output, domain.FieldOutput, "--output", q.options.output, domain.ValidRelativeDirectory)
		},
		func() (err error) { a.Env, err = q.variables(ctx); return err },
	}
	for _, step := range steps {
		if err := step(); err != nil {
			return a, err
		}
	}
	if len(q.missing) > 0 {
		return a, &domain.Error{
			Code: domain.CodeInvalidInput, Message: "More information is needed: " + strings.Join(q.missing, "; "),
			NextStep: "Provide the options, or run getspin init in a terminal.", Details: map[string]any{"missing": q.missing},
		}
	}
	return a, nil
}

func notBlank(value string) bool { return strings.TrimSpace(value) != "" }

func (q *questionnaire) need(ctx context.Context, into *string, flag, given, question string, valid func(string) bool) error {
	if given != "" {
		if !valid(given) {
			return domain.Errorf(domain.CodeInvalidInput, "%s is not valid.", flag)
		}
		*into = given
		return nil
	}
	if !q.interactive {
		q.missing = append(q.missing, flag+": "+question)
		return nil
	}
	for {
		answer, err := q.Prompt.Text(ctx, terminal.Clean(question), "")
		if err != nil {
			return err
		}
		if valid(answer) {
			*into = answer
			return nil
		}
		q.info("That value is not valid.")
	}
}

// settle asks only when the analyzer had a question about field.
func (q *questionnaire) settle(ctx context.Context, into *string, field domain.Field, flag, given string, valid func(string) bool) error {
	question := q.spec.Question(field)
	if question == "" && given == "" {
		return nil
	}
	return q.need(ctx, into, flag, given, question, valid)
}

func (q *questionnaire) branch(ctx context.Context, into *string) (err error) {
	*into = q.options.branch
	if *into == "" && q.interactive {
		if *into, err = q.Prompt.Text(ctx, "Branch to deploy", "main"); err != nil {
			return err
		}
	}
	if *into != "" && !domain.ValidBranchName(*into) {
		return domain.Errorf(domain.CodeInvalidInput, "The branch name is not valid.")
	}
	return nil
}

// confirmType settles whether the application is static, which no flag can answer
// because a wrong answer would need a change to the application.
func (q *questionnaire) confirmType(ctx context.Context) error {
	question := q.spec.Question(domain.FieldApplicationType)
	if question == "" || q.spec.ApplicationType != domain.ApplicationUnknown {
		return nil
	}
	if !q.interactive {
		q.missing = append(q.missing, "application type: "+question)
		return nil
	}
	agreed, err := q.Prompt.Confirm(ctx, terminal.Clean(question))
	if err == nil && !agreed {
		err = domain.Errorf(domain.CodeUnsupportedProject, "This application needs a server, which is not supported yet.")
	}
	return err
}

func (q *questionnaire) routing(ctx context.Context, into *domain.Routing) (err error) {
	*into = q.options.routing
	question := q.spec.Question(domain.FieldRouting)
	switch {
	case question == "" || *into != "":
	case q.spec.Framework == domain.FrameworkNext: // Needs a change to the application, not an answer.
		q.info("Before deploying: " + terminal.Clean(question))
	case !q.interactive:
		q.missing = append(q.missing, "--routing: "+question)
	default:
		*into, err = choose(ctx, q.Prompt, terminal.Clean(question), []option[domain.Routing]{
			{domain.RoutingSPA, "Single-page app"}, {domain.RoutingMultiPage, "Multi-page site"},
		})
	}
	return err
}

func (q *questionnaire) variables(ctx context.Context) (map[string]domain.BuildVariable, error) {
	env, err := q.variablesFromFlags()
	if err != nil {
		return nil, err
	}
	remaining := slices.DeleteFunc(slices.Clone(q.spec.ReferencedEnv), func(name string) bool { _, ok := env[name]; return ok })
	switch {
	case len(remaining) == 0:
	case !q.interactive:
		q.missing = append(q.missing, "--env or --env-from for "+strings.Join(remaining, ", "))
	default:
		q.info("The application reads the build variables below. Their values become part of the public site, and ignored files such as .env.production are not used.")
		for _, name := range remaining {
			if err := q.askVariable(ctx, name, env); err != nil {
				return nil, err
			}
		}
	}
	return env, q.confirmPublic(ctx, env)
}

func (q *questionnaire) variablesFromFlags() (map[string]domain.BuildVariable, error) {
	env := map[string]domain.BuildVariable{}
	for _, pair := range q.options.env {
		name, value, found := strings.Cut(pair, "=")
		if !found || !domain.ValidEnvName(name) {
			return nil, errVariableName
		}
		env[name] = domain.BuildVariable{Value: &value}
	}
	for _, pair := range q.options.envFrom {
		name, from, found := strings.Cut(pair, "=")
		if !found {
			from = name
		}
		if !domain.ValidEnvName(name) || !domain.ValidEnvName(from) {
			return nil, errVariableName
		}
		env[name] = domain.BuildVariable{FromEnv: from}
	}
	return env, nil
}

// errVariableName does not repeat the input, which could be a value.
var errVariableName = &domain.Error{
	Code: domain.CodeInvalidInput, Message: "A build variable name is not valid.", NextStep: "Use --env NAME=value or --env-from NAME.",
}

func (q *questionnaire) askVariable(ctx context.Context, name string, env map[string]domain.BuildVariable) error {
	const value, fromEnv, skip = "value", "from_env", "skip"
	kind, err := choose(ctx, q.Prompt, fmt.Sprintf("Where should %s come from?", name), []option[string]{
		{value, "A public value saved in " + domain.ConfigFile},
		{fromEnv, "The environment of the machine that deploys"},
		{skip, "Leave it out"},
	})
	if err != nil {
		return err
	}
	switch kind {
	case value:
		answer, err := q.Prompt.Text(ctx, "Public value for "+name, "")
		if err != nil {
			return err
		}
		env[name] = domain.BuildVariable{Value: &answer}
	case fromEnv:
		answer, err := q.Prompt.Text(ctx, "Environment variable to read", name)
		if err != nil {
			return err
		}
		if !domain.ValidEnvName(answer) {
			return errVariableName
		}
		env[name] = domain.BuildVariable{FromEnv: answer}
	}
	return nil
}

// confirmPublic asks about each variable that looks like a secret. It never repeats a value.
func (q *questionnaire) confirmPublic(ctx context.Context, env map[string]domain.BuildVariable) error {
	for _, name := range slices.Sorted(maps.Keys(env)) {
		var value string
		if v := env[name].Value; v != nil {
			value = *v
		}
		if !secrets.InVariable(name, value) {
			continue
		}
		message := name + " looks like a secret, but anyone will be able to read it on the site."
		if !q.interactive {
			return &domain.Error{
				Code: domain.CodeSecretDetected, Message: message,
				NextStep: "Remove it, or run getspin init in a terminal to confirm that it is public.",
			}
		}
		agreed, err := q.Prompt.Confirm(ctx, message+" Is it safe to publish?")
		if err != nil {
			return err
		}
		if !agreed {
			return cancelled{"Cancelled. No file was written."}
		}
	}
	return nil
}
