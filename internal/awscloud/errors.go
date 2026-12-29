package awscloud

import (
	"errors"
	"net"
	"slices"
	"strings"

	"github.com/aws/aws-sdk-go-v2/aws"
	awshttp "github.com/aws/aws-sdk-go-v2/aws/transport/http"
	"github.com/aws/aws-sdk-go-v2/config"
	"github.com/aws/smithy-go"
	smithyhttp "github.com/aws/smithy-go/transport/http"

	"getspin/internal/domain"
)

var (
	expiredCodes  = []string{"ExpiredToken", "ExpiredTokenException", "RequestExpired"}
	rejectedCodes = []string{"InvalidClientTokenId", "SignatureDoesNotMatch", "UnrecognizedClientException", "AccessDenied"}
)

type login struct {
	profile     string
	environment bool
	sso         bool
	configured  bool
}

func loginOf(cfg aws.Config, profile string) login {
	l := login{profile: profile}
	for _, source := range cfg.ConfigSources {
		switch c := source.(type) {
		case config.EnvConfig:
			l.environment = l.environment || c.Credentials.HasKeys()
		case config.SharedConfig:
			l.sso = l.sso || c.SSOSessionName != "" || c.SSOStartURL != ""
			l.configured = l.configured || c.Credentials.HasKeys() || c.CredentialProcess != "" || c.CredentialSource != "" ||
				c.SourceProfileName != "" || c.RoleARN != "" || c.WebIdentityTokenFile != "" || l.sso || c.LoginSession != ""
		}
	}
	return l
}

func (l login) signInStep() string {
	switch {
	case l.environment:
		return "Unset AWS_ACCESS_KEY_ID, AWS_SECRET_ACCESS_KEY and AWS_SESSION_TOKEN, or replace them with working keys."
	case l.sso:
		return "Run aws sso login --profile " + l.profile + "."
	}
	return "Run aws login --profile " + l.profile + "."
}

func cause(err error) error {
	var api smithy.APIError
	if errors.As(err, &api) {
		return errors.New("AWS error " + api.ErrorCode())
	}
	if unreachable(err) {
		return errors.New("network error")
	}
	return errors.New("the AWS credential provider failed")
}

func unreachable(err error) bool {
	var send *smithyhttp.RequestSendError
	var op *net.OpError
	var dns *net.DNSError
	var response *awshttp.ResponseError
	return errors.As(err, &send) || errors.As(err, &op) || errors.As(err, &dns) || errors.As(err, &response) && response.HTTPStatusCode() >= 500
}

func remoteUnreachable(err error) error {
	return &domain.Error{
		Code:     domain.CodeRemoteUnreachable,
		Message:  "Could not reach AWS to check the login.",
		NextStep: "Check the internet connection and try again.",
		Err:      cause(err),
	}
}

func profileMissing(profile string, err error) error {
	return &domain.Error{
		Code:     domain.CodeAuthRequired,
		Message:  "AWS profile " + profile + " is not set up.",
		NextStep: "Run aws login --profile " + profile + ", or set AWS_PROFILE to a profile that exists.",
		Err:      cause(err),
	}
}

func expired(l login, err error) error {
	message := "The AWS login for profile " + l.profile + " has expired or no longer works."
	if l.environment {
		message = "The AWS keys in the environment have expired or no longer work."
	}
	return &domain.Error{Code: domain.CodeAuthExpired, Message: message, NextStep: l.signInStep(), Err: cause(err)}
}

func loginFailed(l login, err error) error {
	var api smithy.APIError
	switch {
	case errors.As(err, &api) && slices.Contains(rejectedCodes, api.ErrorCode()):
		return rejected(l, err)
	case unreachable(err):
		return remoteUnreachable(err)
	case l.configured || l.environment:
		return expired(l, err)
	}
	return &domain.Error{
		Code:     domain.CodeAuthRequired,
		Message:  "No AWS login found.",
		NextStep: "Run aws login --profile " + l.profile + " and set AWS_PROFILE to that profile.",
		Err:      cause(err),
	}
}

func rejected(l login, err error) error {
	message, next := "AWS did not accept the credentials of profile "+l.profile+".", "Run aws login --profile "+l.profile+" and set AWS_PROFILE to that profile."
	if l.environment {
		message, next = "AWS did not accept the AWS keys in the environment.", l.signInStep()
	} else if l.sso {
		next = l.signInStep()
	}
	return &domain.Error{Code: domain.CodeAuthRequired, Message: message, NextStep: next, Err: cause(err)}
}

func callFailed(l login, err error) error {
	var api smithy.APIError
	switch {
	case errors.As(err, &api) && slices.Contains(expiredCodes, api.ErrorCode()):
		return expired(l, err)
	case errors.As(err, &api) && slices.Contains(rejectedCodes, api.ErrorCode()):
		return rejected(l, err)
	}
	return remoteUnreachable(err)
}

func accountMismatch(l login, expected, actual string) error {
	message := "Profile " + l.profile + " is signed in to AWS account " + actual + ", but getspin.yaml deploys to " + expected + "."
	next := "Set AWS_PROFILE to a profile for account " + expected + ", or correct target.account_id."
	details := map[string]string{"expected": expected, "actual": actual, "profile": l.profile}
	if l.environment {
		message = "The AWS keys in the environment are for account " + actual + ", but getspin.yaml deploys to " + expected + "."
		next = "Unset AWS_ACCESS_KEY_ID, AWS_SECRET_ACCESS_KEY and AWS_SESSION_TOKEN to use a profile for account " + expected + ", or correct target.account_id."
		details = map[string]string{"expected": expected, "actual": actual, "credentials": "environment"}
	}
	return &domain.Error{Code: domain.CodeAccountMismatch, Message: message, NextStep: next, Details: details}
}

var deniedCodes = []string{"AccessDenied", "AccessDeniedException", "Forbidden"}

func awsFailed(l login, code domain.ErrorCode, message string, err error) error {
	var api smithy.APIError
	var send *smithyhttp.RequestSendError
	var op *net.OpError
	var dns *net.DNSError
	switch {
	case errors.As(err, &api) && slices.Contains(deniedCodes, api.ErrorCode()):
		return &domain.Error{
			Code:     domain.CodePermissionDenied,
			Message:  "AWS refused: " + strings.TrimSuffix(message, ".") + ", because profile " + l.profile + " lacks a permission.",
			NextStep: "Run getspin connect aws to see which permissions are missing.",
			Err:      cause(err),
		}
	case errors.As(err, &api) && slices.Contains(expiredCodes, api.ErrorCode()):
		return expired(l, err)
	case errors.As(err, &api) && slices.Contains(rejectedCodes, api.ErrorCode()):
		return rejected(l, err)
	case errors.As(err, &send) || errors.As(err, &op) || errors.As(err, &dns):
		return &domain.Error{Code: domain.CodeRemoteUnreachable, Message: "Could not reach AWS.", NextStep: "Check the internet connection and try again.", Err: cause(err)}
	}
	return &domain.Error{Code: code, Message: message, Err: cause(err)}
}
