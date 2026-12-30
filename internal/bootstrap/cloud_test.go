package bootstrap

import (
	"context"
	"os"
	"path/filepath"
	"testing"

	"getspin/internal/domain"
	"getspin/internal/engine"
	"getspin/internal/workspace"
)

type stubIdentity struct {
	target engine.CloudTarget
	auth   engine.CloudAuth
}

func (s *stubIdentity) Identify(_ context.Context, target engine.CloudTarget) (engine.CloudAuth, error) {
	s.target = target
	return s.auth, nil
}

func (s *stubIdentity) MissingPermissions(context.Context, engine.CloudTarget, []string) ([]string, error) {
	return nil, nil
}

func projectWithConfig(t *testing.T) string {
	t.Helper()
	data, err := os.ReadFile("../../testdata/config/valid/static-minimal.yaml")
	if err != nil {
		t.Fatal(err)
	}
	root := t.TempDir()
	if err := os.WriteFile(workspace.ConfigPath(root), data, 0o600); err != nil {
		t.Fatal(err)
	}
	return root
}

func TestCheckCloudAuthNeedsConfig(t *testing.T) {
	_, err := cloudAuth{engine.CloudAdapter{Identity: &stubIdentity{}}}.CheckCloudAuth(context.Background(), t.TempDir())
	if !domain.HasCode(err, domain.CodeConfigMissing) {
		t.Errorf("err = %v, want CONFIG_MISSING", err)
	}
}

func TestCheckCloudAuthRefusesRelativeRoot(t *testing.T) {
	_, err := cloudAuth{engine.CloudAdapter{Identity: &stubIdentity{}}}.CheckCloudAuth(context.Background(), "shop")
	if !domain.HasCode(err, domain.CodeInvalidInput) {
		t.Errorf("err = %v, want INVALID_INPUT", err)
	}
}

func TestCheckCloudAuthUsesTheAdapter(t *testing.T) {
	stub := &stubIdentity{auth: engine.CloudAuth{Provider: domain.ProviderAWS, AccountID: "123456789012", Identity: "arn:aws:iam::123456789012:user/dev"}}
	auth, err := cloudAuth{engine.CloudAdapter{Identity: stub}}.CheckCloudAuth(context.Background(), projectWithConfig(t))
	if err != nil {
		t.Fatal(err)
	}
	if auth != stub.auth {
		t.Errorf("auth = %+v, want %+v", auth, stub.auth)
	}
	if stub.target.AccountID != "123456789012" || stub.target.Region != "us-east-1" || stub.target.Routing != domain.RoutingMultiPage {
		t.Errorf("target = %+v", stub.target)
	}
}

func TestDevelopmentEngineChecksCloudAuth(t *testing.T) {
	dir := t.TempDir()
	for _, name := range []string{"config", "credentials"} {
		if err := os.WriteFile(filepath.Join(dir, name), nil, 0o600); err != nil {
			t.Fatal(err)
		}
	}
	t.Setenv("AWS_CONFIG_FILE", filepath.Join(dir, "config"))
	t.Setenv("AWS_SHARED_CREDENTIALS_FILE", filepath.Join(dir, "credentials"))
	t.Setenv("AWS_EC2_METADATA_DISABLED", "true")
	for _, name := range []string{"AWS_PROFILE", "AWS_DEFAULT_PROFILE", "AWS_ACCESS_KEY_ID", "AWS_SECRET_ACCESS_KEY", "AWS_SESSION_TOKEN"} {
		t.Setenv(name, "")
		os.Unsetenv(name)
	}
	eng, _, err := New(Options{Records: t.TempDir()})
	if err != nil {
		t.Fatal(err)
	}
	_, err = eng.CheckCloudAuth(context.Background(), projectWithConfig(t))
	if !domain.HasCode(err, domain.CodeAuthRequired) {
		t.Errorf("err = %v, want AUTH_REQUIRED", err)
	}
}
