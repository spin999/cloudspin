package infrastructure

import (
	"bytes"
	"context"
	"crypto/rand"
	"encoding/json/v2"
	"errors"
	"io/fs"
	"maps"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"time"

	"getspin/internal/command"
	"getspin/internal/domain"
	"getspin/internal/engine"
)

const (
	tofuInterruptDelay = 10 * time.Minute
	keptOutputLines    = 30
	maxOutput          = 1 << 20
	umaskWrapper       = `umask 077 && exec "$0" "$@"`
)

var sealedEnvironment = []string{
	"TF_IN_AUTOMATION=1", "TF_INPUT=0", "CHECKPOINT_DISABLE=1", "TF_CLI_CONFIG_FILE=" + os.DevNull,
	"TF_CLI_ARGS=", "TF_CLI_ARGS_init=", "TF_CLI_ARGS_plan=", "TF_CLI_ARGS_apply=", "TF_CLI_ARGS_show=", "TF_CLI_ARGS_output=",
	"TF_DATA_DIR=", "TF_WORKSPACE=", "TF_LOG=", "TF_LOG_PATH=", "TF_LOG_CORE=", "TF_LOG_PROVIDER=",
}

var alreadyExists = []string{"BucketAlreadyExists", "BucketAlreadyOwnedByYou", "AlreadyExists"}

type Runner struct {
	Tofu interface {
		Path(ctx context.Context) (string, error)
	}
	Module      engine.InfrastructureModule
	Folder      func(engine.CloudTarget) (string, error)
	PluginCache string
	Exec        command.Streamer
}

var _ engine.Infrastructure = Runner{}

type workspace struct {
	dir, binary string
	module      engine.Module
}

func (w workspace) state() string { return filepath.Join(w.dir, "terraform.tfstate") }
func (w workspace) work() string  { return filepath.Join(w.dir, "work") }
func (w workspace) plan(id domain.PlanID) string {
	return filepath.Join(w.dir, "plans", string(id)+".tfplan")
}

func (r Runner) folder(target engine.CloudTarget) (workspace, error) {
	dir, err := r.Folder(target)
	if err != nil {
		return workspace{}, err
	}
	module, err := r.Module.Module(target)
	if err != nil {
		return workspace{}, err
	}
	return workspace{dir: dir, module: module}, nil
}

func (r Runner) prepare(ctx context.Context, w *workspace) error {
	binary, err := r.Tofu.Path(ctx)
	if err != nil {
		return err
	}
	w.binary = binary
	for _, dir := range []string{w.dir, filepath.Join(w.dir, "plans"), r.PluginCache} {
		if err := os.MkdirAll(dir, 0o700); err != nil {
			return provisioningError("prepare", err)
		}
	}
	if err := os.RemoveAll(w.work()); err != nil {
		return provisioningError("prepare", err)
	}
	if err := copyPrivate(w.module.Files, w.work()); err != nil {
		return provisioningError("prepare", err)
	}
	_, err = r.run(ctx, *w, "prepare", "init", "-input=false", "-lockfile=readonly", "-backend-config=path="+w.state())
	return err
}

func copyPrivate(files fs.FS, dest string) error {
	return fs.WalkDir(files, ".", func(name string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		target := filepath.Join(dest, filepath.FromSlash(name))
		if d.IsDir() {
			return os.MkdirAll(target, 0o700)
		}
		data, err := fs.ReadFile(files, name)
		if err != nil {
			return err
		}
		return os.WriteFile(target, data, 0o600)
	})
}

func (r Runner) Plan(ctx context.Context, target engine.CloudTarget, purpose engine.PlanPurpose) (engine.InfrastructurePlan, error) {
	if !purpose.Valid() {
		return engine.InfrastructurePlan{}, domain.Errorf(domain.CodeInvalidInput, "The plan purpose must be apply or destroy.")
	}
	w, err := r.folder(target)
	if err != nil {
		return engine.InfrastructurePlan{}, err
	}
	if err := r.prepare(ctx, &w); err != nil {
		return engine.InfrastructurePlan{}, err
	}
	id := domain.PlanID("plan_" + strings.ToLower(rand.Text()))
	args := []string{"plan", "-input=false", "-out=" + w.plan(id)}
	for _, name := range slices.Sorted(maps.Keys(w.module.Variables)) {
		args = append(args, "-var", name+"="+w.module.Variables[name])
	}
	if purpose == engine.PlanToDestroy {
		args = append(args, "-destroy")
	}
	if _, err := r.run(ctx, w, "plan", args...); err != nil {
		return engine.InfrastructurePlan{}, err
	}
	shown, err := r.run(ctx, w, "read", "show", "-json", w.plan(id))
	if err != nil {
		return engine.InfrastructurePlan{}, err
	}
	data, err := os.ReadFile(w.plan(id))
	if err != nil {
		return engine.InfrastructurePlan{}, provisioningError("plan", err)
	}
	changes, drift, err := parsePlan(shown)
	if err != nil {
		return engine.InfrastructurePlan{}, err
	}
	return engine.InfrastructurePlan{PlanID: id, Hash: domain.HashBytes(data), Changes: changes, Drift: drift}, nil
}

func (r Runner) Apply(ctx context.Context, target engine.CloudTarget, plan engine.InfrastructurePlan) (engine.Site, error) {
	w, err := r.folder(target)
	if err != nil {
		return engine.Site{}, err
	}
	missing := &domain.Error{Code: domain.CodeNotFound, Message: "The saved infrastructure plan " + string(plan.PlanID) + " does not exist.", NextStep: "Run getspin plan again."}
	if !plan.PlanID.Valid() {
		return engine.Site{}, missing
	}
	data, err := os.ReadFile(w.plan(plan.PlanID))
	if errors.Is(err, fs.ErrNotExist) {
		return engine.Site{}, missing
	}
	if err != nil {
		return engine.Site{}, provisioningError("apply", err)
	}
	if domain.HashBytes(data) != plan.Hash {
		return engine.Site{}, &domain.Error{
			Code:     domain.CodeApprovalMismatch,
			Message:  "The saved infrastructure plan changed after it was approved.",
			NextStep: "Run getspin plan again.",
		}
	}
	if err := r.prepare(ctx, &w); err != nil {
		return engine.Site{}, err
	}
	if _, err := r.run(ctx, w, "apply", "apply", "-input=false", "-backup=-", w.plan(plan.PlanID)); err != nil {
		return engine.Site{}, err
	}
	return r.outputs(ctx, w)
}

func (r Runner) Site(_ context.Context, target engine.CloudTarget) (engine.Site, error) {
	dir, err := r.Folder(target)
	if err != nil {
		return engine.Site{}, err
	}
	notCreated := &domain.Error{Code: domain.CodeNotFound, Message: "The infrastructure for this project has not been created yet."}
	state := workspace{dir: dir}.state()
	info, err := os.Lstat(state)
	if errors.Is(err, fs.ErrNotExist) {
		return engine.Site{}, notCreated
	}
	if err != nil || !info.Mode().IsRegular() {
		return engine.Site{}, &domain.Error{Code: domain.CodeStateInvalid, Message: state + " is not a regular file.", Err: err}
	}
	data, err := os.ReadFile(state)
	if err != nil {
		return engine.Site{}, &domain.Error{Code: domain.CodeStateInvalid, Message: "Cannot read " + state + ".", Err: err}
	}
	var parsed struct {
		Outputs outputValues `json:"outputs"`
	}
	if err := json.Unmarshal(data, &parsed); err != nil {
		return engine.Site{}, &domain.Error{Code: domain.CodeStateInvalid, Message: state + " is not valid OpenTofu state.", Err: err}
	}
	site := parsed.Outputs.site()
	if site.URL == "" {
		return engine.Site{}, notCreated
	}
	return site, nil
}

type outputValues map[string]struct {
	Value any `json:"value"`
}

func (o outputValues) site() engine.Site {
	site := engine.Site{Outputs: map[string]string{}}
	for name, output := range o {
		if value, ok := output.Value.(string); ok {
			site.Outputs[name] = value
		}
	}
	site.URL = site.Outputs["url"]
	return site
}

func (r Runner) outputs(ctx context.Context, w workspace) (engine.Site, error) {
	data, err := r.run(ctx, w, "read", "output", "-json")
	if err != nil {
		return engine.Site{}, err
	}
	var raw outputValues
	if err := json.Unmarshal(data, &raw); err != nil {
		return engine.Site{}, provisioningError("read", err)
	}
	return raw.site(), nil
}

func (r Runner) run(ctx context.Context, w workspace, what string, args ...string) ([]byte, error) {
	var stdout, stderr bytes.Buffer
	err := r.Exec.Stream(ctx, command.Cmd{
		Dir:            w.work(),
		Program:        "/bin/sh",
		Args:           append([]string{"-c", umaskWrapper, w.binary}, args...),
		Env:            append(slices.Clone(sealedEnvironment), "TF_PLUGIN_CACHE_DIR="+r.PluginCache),
		Stdout:         &capped{&stdout},
		Stderr:         &capped{&stderr},
		InterruptDelay: tofuInterruptDelay,
	})
	if ctx.Err() != nil {
		return nil, ctx.Err()
	}
	if err != nil {
		return nil, tofuFailed(what, stderr.String(), err)
	}
	return stdout.Bytes(), nil
}

type capped struct{ buf *bytes.Buffer }

func (c *capped) Write(p []byte) (int, error) {
	c.buf.Write(p[:min(len(p), maxOutput-c.buf.Len())])
	return len(p), nil
}

func lastLines(s string, n int) string {
	lines := strings.Split(strings.TrimRight(s, "\n"), "\n")
	return strings.Join(lines[max(0, len(lines)-n):], "\n")
}

func provisioningError(what string, err error) error {
	return &domain.Error{Code: domain.CodeProvisioningFailed, Message: "OpenTofu could not " + what + " the infrastructure.", Err: err}
}

func tofuFailed(what, stderr string, err error) error {
	e := &domain.Error{
		Code:    domain.CodeProvisioningFailed,
		Message: "OpenTofu could not " + what + " the infrastructure.",
		Details: map[string]string{"output": lastLines(stderr, keptOutputLines)},
		Err:     err,
	}
	if slices.ContainsFunc(alreadyExists, func(s string) bool { return strings.Contains(stderr, s) }) {
		e.Message = "A resource with the same name already exists. getSpin does not take over resources it did not create."
		e.NextStep = "Remove it or choose another project name."
	}
	return e
}
