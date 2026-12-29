package infrastructure

import (
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"getspin/internal/domain"
)

func fixture(t *testing.T, name string) []byte {
	t.Helper()
	data, err := os.ReadFile(filepath.Join("testdata", name))
	if err != nil {
		t.Fatal(err)
	}
	return data
}

func TestParsePlanCreate(t *testing.T) {
	changes, drift, err := parsePlan(fixture(t, "create.json"))
	if err != nil {
		t.Fatal(err)
	}
	want := []domain.ResourceChange{
		{Address: "aws_cloudfront_distribution.site", Type: "aws_cloudfront_distribution", Action: domain.ChangeCreate},
		{Address: "aws_cloudfront_function.router", Type: "aws_cloudfront_function", Action: domain.ChangeCreate},
		{Address: "aws_cloudfront_key_value_store.live", Type: "aws_cloudfront_key_value_store", Action: domain.ChangeCreate},
		{Address: "aws_cloudfront_origin_access_control.site", Type: "aws_cloudfront_origin_access_control", Action: domain.ChangeCreate},
		{Address: "aws_s3_bucket.site", Type: "aws_s3_bucket", Action: domain.ChangeCreate},
	}
	if !slices.Equal(changes, want) || drift != nil {
		t.Errorf("changes = %v, drift = %v", changes, drift)
	}
}

func TestParsePlanNoChanges(t *testing.T) {
	changes, drift, err := parsePlan(fixture(t, "noop.json"))
	if err != nil || changes != nil || drift != nil {
		t.Errorf("parsePlan = %v, %v, %v; want nil, nil, nil", changes, drift, err)
	}
}

func TestParsePlanReplaceAndDelete(t *testing.T) {
	changes, _, err := parsePlan(fixture(t, "replace.json"))
	if err != nil {
		t.Fatal(err)
	}
	var actions []domain.ChangeAction
	for _, c := range changes {
		actions = append(actions, c.Action)
	}
	if want := []domain.ChangeAction{domain.ChangeReplace, domain.ChangeReplace, domain.ChangeDelete}; !slices.Equal(actions, want) {
		t.Errorf("actions = %v, want %v", actions, want)
	}
}

func TestParsePlanDrift(t *testing.T) {
	changes, drift, err := parsePlan(fixture(t, "drift.json"))
	if err != nil {
		t.Fatal(err)
	}
	if changes != nil || len(drift) != 1 || drift[0].Action != domain.ChangeUpdate || drift[0].Address != "aws_s3_bucket.site" {
		t.Errorf("changes = %v, drift = %v", changes, drift)
	}
}

func TestParsePlanRefusesUnknownAction(t *testing.T) {
	_, _, err := parsePlan(fixture(t, "forget.json"))
	if got := errorCode(t, err); got != domain.CodeProvisioningFailed {
		t.Fatalf("code = %s, want PROVISIONING_FAILED", got)
	}
	if !strings.Contains(err.Error(), "aws_s3_bucket.site") {
		t.Errorf("message %q does not name the address", err.Error())
	}
}

func TestParsePlanRefusesOtherFormat(t *testing.T) {
	for _, data := range []string{`{"format_version":"2.0","resource_changes":[]}`, `{"format_version":`, `{}`} {
		if _, _, err := parsePlan([]byte(data)); errorCode(t, err) != domain.CodeProvisioningFailed {
			t.Errorf("%s: %v", data, err)
		}
	}
}

func TestParsePlanKeepsOnlyRelevantDrift(t *testing.T) {
	_, drift, err := parsePlan(fixture(t, "drift-irrelevant.json"))
	if err != nil {
		t.Fatal(err)
	}
	if len(drift) != 1 || drift[0].Address != "aws_s3_bucket.site" {
		t.Errorf("drift = %v, want only the bucket, whose changed tags the plan depends on", drift)
	}
}
