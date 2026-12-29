package awscloud

import (
	"context"
	"errors"
	"fmt"
	"io/fs"
	"net"
	"net/http"
	"strings"
	"syscall"
	"testing"

	awshttp "github.com/aws/aws-sdk-go-v2/aws/transport/http"
	"github.com/aws/smithy-go"
	smithyhttp "github.com/aws/smithy-go/transport/http"

	"getspin/internal/domain"
)

func nextStep(t *testing.T, err error) string {
	t.Helper()
	e, ok := err.(*domain.Error)
	if !ok {
		t.Fatalf("err = %v (%T)", err, err)
	}
	return e.NextStep
}

func TestIdentifyExpiredSSOLogin(t *testing.T) {
	profileFiles(t, "[profile dev]\nsso_session = corp\nsso_account_id = 123456789012\nsso_role_name = Dev\nregion = us-east-1\n"+
		"[sso-session corp]\nsso_start_url = https://example.awsapps.com/start\nsso_region = us-east-1\n", "")
	t.Setenv("AWS_PROFILE", "dev")
	fakeAWS(t, caller(userARN, nil))
	_, err := Identity{}.Identify(context.Background(), target(testAccount))
	if got := code(t, err); got != domain.CodeAuthExpired {
		t.Fatalf("code = %s, want AUTH_EXPIRED", got)
	}
	if next := nextStep(t, err); next != "Run aws sso login --profile dev." {
		t.Errorf("next step = %q", next)
	}
}

func TestLoginFailureClassification(t *testing.T) {
	refused := &net.OpError{Op: "dial", Net: "tcp", Err: errors.New("connection refused")}
	status := func(code int) error {
		return &awshttp.ResponseError{ResponseError: &smithyhttp.ResponseError{
			Response: &smithyhttp.Response{Response: &http.Response{StatusCode: code}}, Err: &smithy.GenericAPIError{Code: "Failure"},
		}}
	}
	configured := login{profile: "dev", configured: true}
	cases := []struct {
		name string
		err  error
		want domain.ErrorCode
	}{
		{"send failure", &smithyhttp.RequestSendError{Err: refused}, domain.CodeRemoteUnreachable},
		{"refused", fmt.Errorf("refresh: %w", refused), domain.CodeRemoteUnreachable},
		{"dns", &net.DNSError{Err: "no such host", Name: "sts.amazonaws.com"}, domain.CodeRemoteUnreachable},
		{"server error", status(503), domain.CodeRemoteUnreachable},
		{"expired source", &smithy.GenericAPIError{Code: "ExpiredToken"}, domain.CodeAuthExpired},
		{"rejected source", &smithy.GenericAPIError{Code: "InvalidClientTokenId"}, domain.CodeAuthRequired},
		{"missing token file", &fs.PathError{Op: "open", Path: "token.json", Err: syscall.ENOENT}, domain.CodeAuthExpired},
	}
	for _, c := range cases {
		if got := code(t, loginFailed(configured, c.err)); got != c.want {
			t.Errorf("%s: code = %s, want %s", c.name, got, c.want)
		}
	}
}

func environmentKeys(t *testing.T) {
	profileFiles(t, "[profile prod]\nregion = us-east-1\n", "")
	t.Setenv("AWS_PROFILE", "prod")
	t.Setenv("AWS_ACCESS_KEY_ID", staticKeyID)
	t.Setenv("AWS_SECRET_ACCESS_KEY", staticSecret)
}

func TestIdentifyWrongAccountNamesEnvironmentKeys(t *testing.T) {
	environmentKeys(t)
	fakeAWS(t, caller(userARN, nil))
	_, err := Identity{}.Identify(context.Background(), target(otherAccount))
	if got := code(t, err); got != domain.CodeAccountMismatch {
		t.Fatalf("code = %s, want ACCOUNT_MISMATCH", got)
	}
	e := err.(*domain.Error)
	if strings.Contains(e.Message, "prod") || !strings.Contains(e.Message, "environment") || !strings.Contains(e.NextStep, "Unset AWS_ACCESS_KEY_ID") {
		t.Errorf("message %q, next step %q", e.Message, e.NextStep)
	}
}

func TestIdentifyRejectedEnvironmentKeys(t *testing.T) {
	environmentKeys(t)
	fakeAWS(t, refusing("InvalidClientTokenId"))
	_, err := Identity{}.Identify(context.Background(), target(testAccount))
	if next := nextStep(t, err); !strings.Contains(next, "Unset AWS_ACCESS_KEY_ID") {
		t.Errorf("next step = %q", next)
	}
}

func TestIdentifyCauseNeverHoldsSecrets(t *testing.T) {
	process := credentialProcess(t, `{"Version":1,"AccessKeyId":"`+staticKeyID+`","SecretAccessKey":"`+staticSecret+`",broken`, 0)
	profileFiles(t, "[profile dev]\ncredential_process = "+process+"\n", "")
	t.Setenv("AWS_PROFILE", "dev")
	fakeAWS(t, caller(userARN, nil))
	_, err := Identity{}.Identify(context.Background(), target(testAccount))
	e, ok := err.(*domain.Error)
	if !ok || e.Err == nil {
		t.Fatalf("err = %v", err)
	}
	if cause := e.Err.Error(); strings.Contains(cause, staticSecret) || strings.Contains(cause, staticKeyID) {
		t.Errorf("the cause holds a secret: %q", cause)
	}
}
