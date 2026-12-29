package awscloud

import (
	"cmp"
	"context"
	"os"

	"github.com/aws/aws-sdk-go-v2/aws"
	"github.com/aws/aws-sdk-go-v2/config"
	"github.com/aws/aws-sdk-go-v2/feature/ec2/imds"
	"github.com/aws/aws-sdk-go-v2/service/sts"

	"getspin/internal/domain"
	"getspin/internal/engine"
)

type Identity struct{}

type session struct {
	login   login
	config  aws.Config
	creds   aws.Credentials
	arn     string
	account string
}

func (Identity) Identify(ctx context.Context, target engine.CloudTarget) (engine.CloudAuth, error) {
	s, err := signIn(ctx, target)
	if err != nil {
		return engine.CloudAuth{}, err
	}
	auth := engine.CloudAuth{
		Provider:          domain.ProviderAWS,
		AccountID:         s.account,
		Region:            target.Region,
		Identity:          s.arn,
		UsesPermanentKeys: !s.creds.CanExpire && s.creds.SessionToken == "",
	}
	if s.creds.CanExpire {
		auth.ExpiresAt = s.creds.Expires
	}
	return auth, nil
}

func profileName() string {
	return cmp.Or(os.Getenv("AWS_PROFILE"), os.Getenv("AWS_DEFAULT_PROFILE"), "default")
}

func signIn(ctx context.Context, target engine.CloudTarget) (session, error) {
	if err := target.Validate().Err(domain.CodeInvalidInput, "The cloud target"); err != nil {
		return session{}, err
	}
	profile := profileName()
	cfg, err := config.LoadDefaultConfig(ctx, config.WithRegion(target.Region), config.WithEC2IMDSClientEnableState(imds.ClientDisabled))
	if err != nil {
		return session{}, profileMissing(profile, err)
	}
	s := session{login: loginOf(cfg, profile), config: cfg}
	if s.creds, err = cfg.Credentials.Retrieve(ctx); err != nil {
		if ctx.Err() != nil {
			return session{}, ctx.Err()
		}
		return session{}, loginFailed(s.login, err)
	}
	out, err := sts.NewFromConfig(cfg).GetCallerIdentity(ctx, &sts.GetCallerIdentityInput{})
	if err != nil {
		if ctx.Err() != nil {
			return session{}, ctx.Err()
		}
		return session{}, callFailed(s.login, err)
	}
	s.arn, s.account = aws.ToString(out.Arn), aws.ToString(out.Account)
	if s.account != target.AccountID {
		return session{}, accountMismatch(s.login, target.AccountID, s.account)
	}
	return s, nil
}
