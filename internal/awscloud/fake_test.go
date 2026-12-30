package awscloud

import (
	"fmt"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"sync"
	"testing"

	"getspin/internal/domain"
	"getspin/internal/engine"
)

const (
	testAccount  = "123456789012"
	otherAccount = "210987654321"
	userARN      = "arn:aws:iam::123456789012:user/dev"
	staticKeyID  = "AKIAEXAMPLEKEYID0000"
	staticSecret = "do-not-show"
)

type request struct {
	action string
	form   url.Values
}

type fake struct {
	mu       sync.Mutex
	requests []request
}

func (f *fake) seen() []request {
	f.mu.Lock()
	defer f.mu.Unlock()
	return append([]request(nil), f.requests...)
}

func fakeAWS(t *testing.T, handle func(action string, form url.Values) (int, string)) *fake {
	t.Helper()
	f := &fake{}
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if err := r.ParseForm(); err != nil {
			http.Error(w, err.Error(), http.StatusBadRequest)
			return
		}
		action := r.Form.Get("Action")
		f.mu.Lock()
		f.requests = append(f.requests, request{action, r.Form})
		f.mu.Unlock()
		status, body := handle(action, r.Form)
		w.Header().Set("Content-Type", "text/xml")
		w.WriteHeader(status)
		fmt.Fprint(w, body)
	}))
	t.Cleanup(server.Close)
	t.Setenv("AWS_ENDPOINT_URL", server.URL)
	t.Setenv("AWS_MAX_ATTEMPTS", "1")
	t.Setenv("AWS_EC2_METADATA_DISABLED", "true")
	return f
}

func profileFiles(t *testing.T, config, credentials string) {
	t.Helper()
	dir := t.TempDir()
	configPath, credentialsPath := filepath.Join(dir, "config"), filepath.Join(dir, "credentials")
	if err := os.WriteFile(configPath, []byte(config), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(credentialsPath, []byte(credentials), 0o600); err != nil {
		t.Fatal(err)
	}
	t.Setenv("AWS_CONFIG_FILE", configPath)
	t.Setenv("AWS_SHARED_CREDENTIALS_FILE", credentialsPath)
	t.Setenv("HOME", dir)
	for _, name := range []string{"AWS_PROFILE", "AWS_DEFAULT_PROFILE", "AWS_ACCESS_KEY_ID", "AWS_SECRET_ACCESS_KEY", "AWS_SESSION_TOKEN", "AWS_REGION", "AWS_DEFAULT_REGION"} {
		t.Setenv(name, "")
		os.Unsetenv(name)
	}
}

func staticKeys(t *testing.T) {
	t.Helper()
	profileFiles(t, "", fmt.Sprintf("[dev]\naws_access_key_id = %s\naws_secret_access_key = %s\n", staticKeyID, staticSecret))
	t.Setenv("AWS_PROFILE", "dev")
}

func credentialProcess(t *testing.T, output string, exit int) string {
	t.Helper()
	path := filepath.Join(t.TempDir(), "credentials.sh")
	script := fmt.Sprintf("#!/bin/sh\ncat <<'JSON'\n%s\nJSON\nexit %d\n", output, exit)
	if err := os.WriteFile(path, []byte(script), 0o700); err != nil {
		t.Fatal(err)
	}
	return path
}

func target(account string) engine.CloudTarget {
	return engine.CloudTarget{
		PlanTarget:  domain.PlanTarget{Provider: domain.ProviderAWS, AccountID: account, Region: "us-east-1"},
		Project:     "shop",
		Environment: domain.EnvironmentProduction,
		Routing:     domain.RoutingSPA,
		Framework:   domain.FrameworkVite,
	}
}

func callerXML(arn string) string {
	return `<GetCallerIdentityResponse xmlns="https://sts.amazonaws.com/doc/2011-06-15/"><GetCallerIdentityResult>` +
		`<Arn>` + arn + `</Arn><UserId>AIDAEXAMPLE</UserId><Account>123456789012</Account>` +
		`</GetCallerIdentityResult><ResponseMetadata><RequestId>1</RequestId></ResponseMetadata></GetCallerIdentityResponse>`
}

func awsError(code string) string {
	return `<ErrorResponse><Error><Type>Sender</Type><Code>` + code + `</Code><Message>refused</Message></Error><RequestId>1</RequestId></ErrorResponse>`
}

func caller(arn string, then func(action string, form url.Values) (int, string)) func(string, url.Values) (int, string) {
	return func(action string, form url.Values) (int, string) {
		if action == "GetCallerIdentity" {
			return http.StatusOK, callerXML(arn)
		}
		if then == nil {
			return http.StatusBadRequest, awsError("InvalidAction")
		}
		return then(action, form)
	}
}

func code(t *testing.T, err error) domain.ErrorCode {
	t.Helper()
	e, ok := err.(*domain.Error)
	if !ok {
		t.Fatalf("error %v (%T) is not a *domain.Error", err, err)
	}
	return e.Code
}
