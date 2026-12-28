package awscloud

import (
	"context"
	"slices"
	"strings"

	"github.com/aws/aws-sdk-go-v2/aws"
	"github.com/aws/aws-sdk-go-v2/aws/arn"
	"github.com/aws/aws-sdk-go-v2/service/iam"
	"github.com/aws/aws-sdk-go-v2/service/iam/types"

	"getspin/internal/engine"
)

var _ engine.CloudIdentity = Identity{}

func (Identity) MissingPermissions(ctx context.Context, target engine.CloudTarget, actions []string) ([]string, error) {
	if len(actions) == 0 {
		return nil, nil
	}
	s, err := signIn(ctx, target)
	if err != nil {
		return nil, err
	}
	client := iam.NewFromConfig(s.config)
	missing, err := simulate(ctx, client, s.arn, actions)
	if ctx.Err() != nil {
		return nil, ctx.Err()
	}
	if err != nil {
		return nil, nil
	}
	return missing, nil
}

func principal(ctx context.Context, client *iam.Client, caller string) (string, bool, error) {
	parsed, err := arn.Parse(caller)
	if err != nil {
		return "", false, err
	}
	switch {
	case parsed.Service == "iam" && strings.HasPrefix(parsed.Resource, "user/"):
		return caller, true, nil
	case parsed.Service == "sts" && strings.HasPrefix(parsed.Resource, "assumed-role/"):
		role, _, _ := strings.Cut(strings.TrimPrefix(parsed.Resource, "assumed-role/"), "/")
		out, err := client.GetRole(ctx, &iam.GetRoleInput{RoleName: aws.String(role)})
		if err != nil {
			return "", false, err
		}
		return aws.ToString(out.Role.Arn), true, nil
	}
	return "", false, nil
}

func simulate(ctx context.Context, client *iam.Client, caller string, actions []string) ([]string, error) {
	source, ok, err := principal(ctx, client, caller)
	if err != nil || !ok {
		return nil, err
	}
	var missing []string
	pages := iam.NewSimulatePrincipalPolicyPaginator(client, &iam.SimulatePrincipalPolicyInput{PolicySourceArn: aws.String(source), ActionNames: actions})
	for pages.HasMorePages() {
		page, err := pages.NextPage(ctx)
		if err != nil {
			return nil, err
		}
		for _, result := range page.EvaluationResults {
			action := aws.ToString(result.EvalActionName)
			if result.EvalDecision != types.PolicyEvaluationDecisionTypeAllowed && !slices.Contains(missing, action) {
				missing = append(missing, action)
			}
		}
	}
	return missing, nil
}
