package awscloud

import (
	"context"
	"net/http"
	"net/url"
	"slices"
	"strings"
	"testing"

	"getspin/internal/domain"
)

const ssoRoleARN = "arn:aws:iam::123456789012:role/aws-reserved/sso.amazonaws.com/AWSReservedSSO_Dev_abc"

type decision struct{ action, decision string }

func simulationXML(marker string, results ...decision) string {
	var b strings.Builder
	b.WriteString(`<SimulatePrincipalPolicyResponse xmlns="https://iam.amazonaws.com/doc/2010-05-08/"><SimulatePrincipalPolicyResult><EvaluationResults>`)
	for _, r := range results {
		b.WriteString(`<member><EvalActionName>` + r.action + `</EvalActionName><EvalResourceName>*</EvalResourceName><EvalDecision>` + r.decision + `</EvalDecision></member>`)
	}
	b.WriteString(`</EvaluationResults>`)
	if marker != "" {
		b.WriteString(`<IsTruncated>true</IsTruncated><Marker>` + marker + `</Marker>`)
	} else {
		b.WriteString(`<IsTruncated>false</IsTruncated>`)
	}
	b.WriteString(`</SimulatePrincipalPolicyResult><ResponseMetadata><RequestId>1</RequestId></ResponseMetadata></SimulatePrincipalPolicyResponse>`)
	return b.String()
}

func roleXML(arn string) string {
	return `<GetRoleResponse xmlns="https://iam.amazonaws.com/doc/2010-05-08/"><GetRoleResult><Role>` +
		`<Path>/aws-reserved/sso.amazonaws.com/</Path><RoleName>AWSReservedSSO_Dev_abc</RoleName><RoleId>AROAEXAMPLE</RoleId>` +
		`<Arn>` + arn + `</Arn><CreateDate>2026-01-01T00:00:00Z</CreateDate>` +
		`</Role></GetRoleResult><ResponseMetadata><RequestId>1</RequestId></ResponseMetadata></GetRoleResponse>`
}

func simulator(pages ...string) func(string, url.Values) (int, string) {
	page := 0
	return func(action string, form url.Values) (int, string) {
		if action != "SimulatePrincipalPolicy" {
			return http.StatusBadRequest, awsError("InvalidAction")
		}
		body := pages[min(page, len(pages)-1)]
		page++
		return http.StatusOK, body
	}
}

func actionsOf(requests []request, action string) []request {
	var found []request
	for _, r := range requests {
		if r.action == action {
			found = append(found, r)
		}
	}
	return found
}

var someActions = []string{"s3:PutObject", "cloudfront:CreateDistribution", "iam:PassRole"}

func TestMissingPermissionsNone(t *testing.T) {
	staticKeys(t)
	fakeAWS(t, caller(userARN, simulator(simulationXML("", decision{"s3:PutObject", "allowed"}))))
	missing, err := Identity{}.MissingPermissions(context.Background(), target(testAccount), []string{"s3:PutObject"})
	if err != nil || missing != nil {
		t.Errorf("MissingPermissions = %v, %v; want nil, nil", missing, err)
	}
}

func TestMissingPermissionsDenied(t *testing.T) {
	staticKeys(t)
	f := fakeAWS(t, caller(userARN, simulator(simulationXML("",
		decision{"s3:PutObject", "allowed"}, decision{"cloudfront:CreateDistribution", "implicitDeny"}, decision{"iam:PassRole", "explicitDeny"}))))
	missing, err := Identity{}.MissingPermissions(context.Background(), target(testAccount), someActions)
	if err != nil {
		t.Fatal(err)
	}
	if want := []string{"cloudfront:CreateDistribution", "iam:PassRole"}; !slices.Equal(missing, want) {
		t.Errorf("missing = %v, want %v", missing, want)
	}
	sims := actionsOf(f.seen(), "SimulatePrincipalPolicy")
	if len(sims) != 1 || sims[0].form.Get("PolicySourceArn") != userARN || sims[0].form.Get("ActionNames.member.3") != "iam:PassRole" {
		t.Errorf("simulator requests = %v", sims)
	}
}

func TestMissingPermissionsPaginates(t *testing.T) {
	staticKeys(t)
	f := fakeAWS(t, caller(userARN, simulator(
		simulationXML("next", decision{"s3:PutObject", "allowed"}),
		simulationXML("", decision{"iam:PassRole", "implicitDeny"}))))
	missing, err := Identity{}.MissingPermissions(context.Background(), target(testAccount), someActions)
	if err != nil {
		t.Fatal(err)
	}
	if !slices.Equal(missing, []string{"iam:PassRole"}) {
		t.Errorf("missing = %v", missing)
	}
	sims := actionsOf(f.seen(), "SimulatePrincipalPolicy")
	if len(sims) != 2 || sims[1].form.Get("Marker") != "next" {
		t.Errorf("simulator requests = %v", sims)
	}
}

func TestMissingPermissionsResolvesRolePath(t *testing.T) {
	staticKeys(t)
	sim := simulator(simulationXML("", decision{"s3:PutObject", "allowed"}))
	f := fakeAWS(t, caller("arn:aws:sts::123456789012:assumed-role/AWSReservedSSO_Dev_abc/dev", func(action string, form url.Values) (int, string) {
		if action == "GetRole" {
			return http.StatusOK, roleXML(ssoRoleARN)
		}
		return sim(action, form)
	}))
	if _, err := (Identity{}).MissingPermissions(context.Background(), target(testAccount), []string{"s3:PutObject"}); err != nil {
		t.Fatal(err)
	}
	seen := f.seen()
	roles, sims := actionsOf(seen, "GetRole"), actionsOf(seen, "SimulatePrincipalPolicy")
	if len(roles) != 1 || roles[0].form.Get("RoleName") != "AWSReservedSSO_Dev_abc" {
		t.Errorf("GetRole requests = %v", roles)
	}
	if len(sims) != 1 || sims[0].form.Get("PolicySourceArn") != ssoRoleARN {
		t.Errorf("simulator requests = %v", sims)
	}
}

func TestMissingPermissionsUncertain(t *testing.T) {
	staticKeys(t)
	fakeAWS(t, caller(userARN, refusing("AccessDenied")))
	missing, err := Identity{}.MissingPermissions(context.Background(), target(testAccount), someActions)
	if err != nil || missing != nil {
		t.Errorf("MissingPermissions = %v, %v; want nil, nil", missing, err)
	}
}

func TestMissingPermissionsRoleUnknown(t *testing.T) {
	staticKeys(t)
	f := fakeAWS(t, caller("arn:aws:sts::123456789012:assumed-role/Dev/me", refusing("AccessDenied")))
	missing, err := Identity{}.MissingPermissions(context.Background(), target(testAccount), someActions)
	if err != nil || missing != nil {
		t.Errorf("MissingPermissions = %v, %v; want nil, nil", missing, err)
	}
	if sims := actionsOf(f.seen(), "SimulatePrincipalPolicy"); len(sims) != 0 {
		t.Errorf("the simulator was called %d times", len(sims))
	}
}

func TestMissingPermissionsRoot(t *testing.T) {
	staticKeys(t)
	f := fakeAWS(t, caller("arn:aws:iam::123456789012:root", nil))
	missing, err := Identity{}.MissingPermissions(context.Background(), target(testAccount), someActions)
	if err != nil || missing != nil {
		t.Errorf("MissingPermissions = %v, %v; want nil, nil", missing, err)
	}
	if n := len(f.seen()); n != 1 {
		t.Errorf("AWS got %d requests, want only GetCallerIdentity", n)
	}
}

func TestMissingPermissionsNoActions(t *testing.T) {
	staticKeys(t)
	f := fakeAWS(t, caller(userARN, nil))
	missing, err := Identity{}.MissingPermissions(context.Background(), target(testAccount), nil)
	if err != nil || missing != nil {
		t.Errorf("MissingPermissions = %v, %v; want nil, nil", missing, err)
	}
	if n := len(f.seen()); n != 0 {
		t.Errorf("AWS got %d requests, want none", n)
	}
}

func TestMissingPermissionsWrongAccount(t *testing.T) {
	staticKeys(t)
	fakeAWS(t, caller(userARN, nil))
	_, err := Identity{}.MissingPermissions(context.Background(), target(otherAccount), someActions)
	if got := code(t, err); got != domain.CodeAccountMismatch {
		t.Errorf("code = %s, want ACCOUNT_MISMATCH", got)
	}
}
