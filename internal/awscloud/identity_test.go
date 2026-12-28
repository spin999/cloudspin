package awscloud

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"
	"time"

	"getspin/internal/domain"
)

func TestIdentifyStaticKeys(t *testing.T) {
	staticKeys(t)
	fakeAWS(t, caller(userARN, nil))
	auth, err := Identity{}.Identify(context.Background(), target(testAccount))
	if err != nil {
		t.Fatal(err)
	}
	if auth.Provider != domain.ProviderAWS || auth.AccountID != testAccount || auth.Region != "us-east-1" || auth.Identity != userARN {
		t.Errorf("auth = %+v", auth)
	}
	if !auth.UsesPermanentKeys || !auth.ExpiresAt.IsZero() {
		t.Errorf("permanent keys = %v, expires %v; want true and zero", auth.UsesPermanentKeys, auth.ExpiresAt)
	}
}

func TestIdentifyTemporaryLogin(t *testing.T) {
	expires := time.Now().Add(time.Hour).UTC().Truncate(time.Second)
	process := credentialProcess(t, fmt.Sprintf(`{"Version":1,"AccessKeyId":"AKID","SecretAccessKey":"s","SessionToken":"t","Expiration":"%s"}`, expires.Format(time.RFC3339)), 0)
	profileFiles(t, "[profile dev]\ncredential_process = "+process+"\n", "")
	t.Setenv("AWS_PROFILE", "dev")
	fakeAWS(t, caller(userARN, nil))
	auth, err := Identity{}.Identify(context.Background(), target(testAccount))
	if err != nil {
		t.Fatal(err)
	}
	if auth.UsesPermanentKeys || !auth.ExpiresAt.Equal(expires) {
		t.Errorf("permanent keys = %v, expires %v; want false and %v", auth.UsesPermanentKeys, auth.ExpiresAt, expires)
	}
}

func TestIdentifyEnvironmentSessionIsTemporary(t *testing.T) {
	profileFiles(t, "", "")
	t.Setenv("AWS_ACCESS_KEY_ID", "AKID")
	t.Setenv("AWS_SECRET_ACCESS_KEY", "s")
	t.Setenv("AWS_SESSION_TOKEN", "t")
	fakeAWS(t, caller(userARN, nil))
	auth, err := Identity{}.Identify(context.Background(), target(testAccount))
	if err != nil {
		t.Fatal(err)
	}
	if auth.UsesPermanentKeys {
		t.Error("a session token was reported as permanent keys")
	}
}

func TestIdentifyNoLogin(t *testing.T) {
	profileFiles(t, "", "")
	f := fakeAWS(t, caller(userARN, nil))
	_, err := Identity{}.Identify(context.Background(), target(testAccount))
	if got := code(t, err); got != domain.CodeAuthRequired {
		t.Errorf("code = %s, want AUTH_REQUIRED", got)
	}
	if msg := err.Error(); msg != "No AWS login found." {
		t.Errorf("message = %q", msg)
	}
	if n := len(f.seen()); n != 0 {
		t.Errorf("AWS got %d requests, want none", n)
	}
}

func TestIdentifyUnknownProfile(t *testing.T) {
	profileFiles(t, "", "")
	t.Setenv("AWS_PROFILE", "missing")
	fakeAWS(t, caller(userARN, nil))
	_, err := Identity{}.Identify(context.Background(), target(testAccount))
	if got := code(t, err); got != domain.CodeAuthRequired {
		t.Fatalf("code = %s, want AUTH_REQUIRED", got)
	}
	if msg := err.Error(); msg != "AWS profile missing is not set up." {
		t.Errorf("message = %q", msg)
	}
	if next := err.(*domain.Error).NextStep; !strings.Contains(next, "aws login --profile missing") {
		t.Errorf("next step = %q", next)
	}
}

func TestIdentifyBrokenLogin(t *testing.T) {
	profileFiles(t, "[profile dev]\ncredential_process = "+credentialProcess(t, "", 1)+"\n", "")
	t.Setenv("AWS_PROFILE", "dev")
	fakeAWS(t, caller(userARN, nil))
	_, err := Identity{}.Identify(context.Background(), target(testAccount))
	if got := code(t, err); got != domain.CodeAuthExpired {
		t.Fatalf("code = %s, want AUTH_EXPIRED", got)
	}
	if next := err.(*domain.Error).NextStep; next != "Run aws login --profile dev." {
		t.Errorf("next step = %q", next)
	}
}

func refusing(code string) func(string, url.Values) (int, string) {
	return func(string, url.Values) (int, string) { return http.StatusForbidden, awsError(code) }
}

func TestIdentifyExpiredSession(t *testing.T) {
	staticKeys(t)
	fakeAWS(t, refusing("ExpiredToken"))
	_, err := Identity{}.Identify(context.Background(), target(testAccount))
	if got := code(t, err); got != domain.CodeAuthExpired {
		t.Errorf("code = %s, want AUTH_EXPIRED", got)
	}
}

func TestIdentifyRejectedKeys(t *testing.T) {
	staticKeys(t)
	fakeAWS(t, refusing("InvalidClientTokenId"))
	_, err := Identity{}.Identify(context.Background(), target(testAccount))
	if got := code(t, err); got != domain.CodeAuthRequired {
		t.Errorf("code = %s, want AUTH_REQUIRED", got)
	}
}

func TestIdentifyWrongAccount(t *testing.T) {
	staticKeys(t)
	fakeAWS(t, caller(userARN, nil))
	_, err := Identity{}.Identify(context.Background(), target(otherAccount))
	if got := code(t, err); got != domain.CodeAccountMismatch {
		t.Fatalf("code = %s, want ACCOUNT_MISMATCH", got)
	}
	details, _ := err.(*domain.Error).Details.(map[string]string)
	if details["expected"] != otherAccount || details["actual"] != testAccount || details["profile"] != "dev" {
		t.Errorf("details = %v", details)
	}
}

func TestIdentifyUnreachable(t *testing.T) {
	staticKeys(t)
	fakeAWS(t, caller(userARN, nil))
	closed := httptest.NewServer(http.NotFoundHandler())
	closed.Close()
	t.Setenv("AWS_ENDPOINT_URL", closed.URL)
	_, err := Identity{}.Identify(context.Background(), target(testAccount))
	if got := code(t, err); got != domain.CodeRemoteUnreachable || !got.Retryable() {
		t.Errorf("code = %s, want retryable REMOTE_UNREACHABLE", got)
	}
}

func TestIdentifyCancelled(t *testing.T) {
	staticKeys(t)
	fakeAWS(t, caller(userARN, nil))
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	_, err := Identity{}.Identify(ctx, target(testAccount))
	if !errors.Is(err, context.Canceled) {
		t.Errorf("err = %v, want context.Canceled", err)
	}
}

func TestIdentifyInvalidTarget(t *testing.T) {
	staticKeys(t)
	f := fakeAWS(t, caller(userARN, nil))
	bad := target(testAccount)
	bad.Region = ""
	_, err := Identity{}.Identify(context.Background(), bad)
	if got := code(t, err); got != domain.CodeInvalidInput {
		t.Errorf("code = %s, want INVALID_INPUT", got)
	}
	if n := len(f.seen()); n != 0 {
		t.Errorf("AWS got %d requests, want none", n)
	}
}

func TestIdentifyNeverShowsSecrets(t *testing.T) {
	cases := map[string]func(t *testing.T) string{
		"expired":  func(t *testing.T) string { fakeAWS(t, refusing("ExpiredToken")); return testAccount },
		"rejected": func(t *testing.T) string { fakeAWS(t, refusing("InvalidClientTokenId")); return testAccount },
		"mismatch": func(t *testing.T) string { fakeAWS(t, caller(userARN, nil)); return otherAccount },
		"failure":  func(t *testing.T) string { fakeAWS(t, refusing("InternalFailure")); return testAccount },
	}
	for name, setup := range cases {
		t.Run(name, func(t *testing.T) {
			staticKeys(t)
			account := setup(t)
			_, err := Identity{}.Identify(context.Background(), target(account))
			e, ok := err.(*domain.Error)
			if !ok {
				t.Fatalf("err = %v", err)
			}
			shown := e.Message + e.NextStep + fmt.Sprint(e.Details)
			if strings.Contains(shown, staticSecret) || strings.Contains(shown, staticKeyID) {
				t.Errorf("error shows a secret: %q", shown)
			}
		})
	}
}
