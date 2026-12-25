package domain_test

import (
	"encoding/json/v2"
	"errors"
	"io/fs"
	"maps"
	"os"
	"path/filepath"
	"reflect"
	"slices"
	"strings"
	"testing"
	"time"

	"getspin/internal/domain"
	"getspin/internal/simulation"
)

const testdata = "../../testdata"

func readJSON[T any](t *testing.T, name string) T {
	t.Helper()
	data, err := os.ReadFile(filepath.Join(testdata, name))
	if err != nil {
		t.Fatal(err)
	}
	var value T
	if err := json.Unmarshal(data, &value, json.RejectUnknownMembers(true)); err != nil {
		t.Fatalf("%s: %v", name, err)
	}
	return value
}

func TestPathsAndBranchesCannotEscapeOrInjectOptions(t *testing.T) {
	for _, p := range []string{"", "/etc", "../x", "a/../b", "a//b", `a\b`, "C:/x", "a/", "a\nb", "a\x00b", "."} {
		if domain.ValidRelativePath(p) {
			t.Errorf("path %q was accepted", p)
		}
	}
	for _, b := range []string{"", "-f", "a..b", "a b", "a.lock", "/a", "a/", "a@{1}", "a:b", "@", "a.", ".a", "a\x7f"} {
		if domain.ValidBranchName(b) {
			t.Errorf("branch %q was accepted", b)
		}
	}
	for _, b := range []string{"main", "feature/login", "release-1.2", "getspin/fix"} {
		if !domain.ValidBranchName(b) {
			t.Errorf("branch %q was refused", b)
		}
	}
}

func TestIdentifiers(t *testing.T) {
	if !domain.PlanID("plan_sample0001").Valid() || domain.PlanID("dep_sample0001").Valid() || domain.PlanID("plan_x").Valid() || domain.PlanID("plan_../../x").Valid() {
		t.Error("plan IDs are not checked")
	}
	if domain.CommitSHA("abc123").Valid() || domain.CommitSHA("abc").Short() != "abc" {
		t.Error("abbreviated SHAs are not handled")
	}
}

func TestSampleManifestMatchesItsFiles(t *testing.T) {
	manifest := readJSON[domain.ArtifactManifest](t, "artifact/manifest.json")
	if issues := manifest.Validate(); len(issues) > 0 {
		t.Fatal(issues)
	}
	if got := simulation.SampleBuild().Fingerprint(); got != manifest.BuildFingerprint {
		t.Errorf("fingerprint = %s, want %s", got, manifest.BuildFingerprint)
	}
	dist := filepath.Join(testdata, "artifact/dist")
	count := 0
	err := filepath.WalkDir(dist, func(_ string, entry fs.DirEntry, err error) error {
		if err == nil && !entry.IsDir() {
			count++
		}
		return err
	})
	if err != nil || count != len(manifest.Files) {
		t.Errorf("found %d files, want %d (%v)", count, len(manifest.Files), err)
	}
	for _, f := range manifest.Files {
		data, err := os.ReadFile(filepath.Join(dist, f.Path))
		if err != nil || domain.HashBytes(data) != f.SHA256 || int64(len(data)) != f.Size {
			t.Errorf("%s does not match (%v)", f.Path, err)
		}
	}
}

func TestTamperedManifestsAreRejected(t *testing.T) {
	tests := map[string]func(*domain.ArtifactManifest){
		"checksum":  func(m *domain.ArtifactManifest) { m.Files[0].ContentType = "text/plain" },
		"files":     func(m *domain.ArtifactManifest) { m.Files[1] = m.Files[0] },
		"entry":     func(m *domain.ArtifactManifest) { m.Entry = "missing.html" },
		"totalSize": func(m *domain.ArtifactManifest) { m.TotalSize = 1 },
	}
	for path, tamper := range tests {
		manifest := readJSON[domain.ArtifactManifest](t, "artifact/manifest.json")
		tamper(&manifest)
		if !manifest.Validate().Has(path) {
			t.Errorf("tampering with %s was not detected", path)
		}
	}
	manifest := readJSON[domain.ArtifactManifest](t, "artifact/manifest.json")
	slices.Reverse(manifest.Files)
	if issues := manifest.Validate(); len(issues) > 0 {
		t.Errorf("file order matters: %v", issues)
	}
}

// Changes every field by reflection, so that a new field cannot be left out of a hash.
func TestHashesReactToEveryField(t *testing.T) {
	check := func(name string, value any, hash func() string) {
		base := hash()
		v := reflect.ValueOf(value).Elem()
		for i := range v.NumField() {
			field := v.Field(i)
			before := reflect.New(field.Type()).Elem()
			before.Set(field)
			field.Set(different(t, field))
			if hash() == base {
				t.Errorf("%s.%s does not affect the hash", name, v.Type().Field(i).Name)
			}
			field.Set(before)
		}
	}
	build := simulation.SampleBuild()
	check("BuildInputs", &build, func() string { return build.Fingerprint() })
	plan := simulation.SampleReleasePlan()
	hash := func() string { return plan.Hash() }
	check("DeploymentPlan", &plan, hash)
	check("PlanTarget", &plan.Target, hash)
	check("PlanSource", &plan.Source, hash)
	check("PlanArtifact", &plan.Artifact, hash)
}

func different(t *testing.T, v reflect.Value) reflect.Value {
	t.Helper()
	other := reflect.New(v.Type()).Elem()
	switch v.Kind() {
	case reflect.String:
		other.SetString(v.String() + "x")
	case reflect.Bool:
		other.SetBool(!v.Bool())
	case reflect.Int, reflect.Int64:
		other.SetInt(v.Int() + 1)
	case reflect.Slice:
		other.Set(reflect.Append(v, reflect.New(v.Type().Elem()).Elem()))
	case reflect.Map:
		other.Set(reflect.MakeMap(v.Type()))
	case reflect.Struct:
		if at, ok := v.Interface().(time.Time); ok {
			return reflect.ValueOf(at.Add(time.Second))
		}
		other.Set(v)
		other.Field(0).Set(different(t, v.Field(0)))
	default:
		t.Fatalf("cannot change a %s", v.Kind())
	}
	return other
}

func TestApprovalPermitsOnlyWhatWasShown(t *testing.T) {
	plan := readJSON[domain.DeploymentPlan](t, "plan.json")
	approval := readJSON[domain.Approval](t, "approval.json")
	subject := domain.NewDeploySubject(plan)
	at := simulation.SampleTime()

	if reason := approval.Permits(subject, at); reason != "" {
		t.Fatalf("the sample approval is refused: %s", reason)
	}
	changed := plan
	changed.Warnings = []string{"new"}
	used, longLived := approval, approval
	used.UsedAt = at
	longLived.ExpiresAt = at.AddDate(4, 0, 0)
	unknown := approval
	unknown.Method = "telepathy"

	tests := []struct {
		name     string
		approval domain.Approval
		subject  domain.Subject
		at       time.Time
		want     domain.ErrorCode
	}{
		{"changed plan", approval, domain.NewDeploySubject(changed), at, domain.CodeApprovalMismatch},
		{"used", used, subject, at, domain.CodeApprovalUsed},
		{"expired", approval, subject, at.Add(domain.ApprovalLifetime), domain.CodeApprovalExpired},
		{"early", approval, subject, at.Add(-time.Millisecond), domain.CodeApprovalExpired},
		{"lifetime is capped", longLived, subject, at.Add(domain.ApprovalLifetime), domain.CodeApprovalExpired},
		{"unknown method", unknown, subject, at, domain.CodeApprovalMethodNotAllowed},
	}
	for _, tt := range tests {
		if got := tt.approval.Permits(tt.subject, tt.at); got != tt.want {
			t.Errorf("%s: got %q, want %q", tt.name, got, tt.want)
		}
	}
}

func TestFlagApprovesOnlyRoutineReleases(t *testing.T) {
	permits := func(plan domain.DeploymentPlan) domain.ErrorCode {
		subject := domain.NewDeploySubject(plan)
		at := simulation.SampleTime()
		approval := domain.Approval{Method: domain.ApprovedByFlag, SubjectHash: domain.HashSubject(subject), ApprovedAt: at, ExpiresAt: at.Add(time.Hour)}
		return approval.Permits(subject, at)
	}
	again := simulation.SampleReleasePlan()
	again.Source.RedeploysRolledBackCommit = true
	if got := permits(simulation.SampleReleasePlan()); got != "" {
		t.Errorf("a routine release was refused: %s", got)
	}
	for _, plan := range []domain.DeploymentPlan{simulation.SamplePlan(), again} {
		if got := permits(plan); got != domain.CodeApprovalMethodNotAllowed {
			t.Errorf("got %q", got)
		}
	}
}

func subjects() []domain.Subject {
	commit, hash, target := simulation.SampleCommit(), strings.Repeat("0", 64), simulation.SamplePlan().Target
	return []domain.Subject{
		domain.OpenPullRequestSubject{Repository: "r", SourceBranch: "a", DeploymentBranch: "main", Files: []string{"x"}, DiffHash: hash, UnpushedCommits: []domain.Commit{commit}, CommitMessage: "m", Title: "t"},
		domain.MergePullRequestSubject{Repository: "r", Number: 1, DeploymentBranch: "main", HeadSHA: commit.SHA, Method: domain.MergeSquash},
		domain.DeploySubject{PlanID: simulation.SamplePlanID, PlanHash: hash},
		domain.BranchMovedSubject{DeploymentID: "dep_sample0001", PlanHash: hash, BuiltCommit: commit.SHA, NewHead: commit.SHA},
		domain.RollbackSubject{Project: "p", Target: target, FromReleaseID: "rel_sample0001", ToReleaseID: "rel_sample0002"},
		domain.DestroySubject{Project: "p", Target: target, Resources: []string{"x"}, ReleaseIDs: []domain.ReleaseID{"rel_sample0001"}, InfrastructurePlanHash: hash},
	}
}

func TestApprovalRequestsSurviveBeingSaved(t *testing.T) {
	for _, subject := range subjects() {
		request := domain.ApprovalRequest{RequestID: "req_00000001", Subject: subject, SubjectHash: domain.HashSubject(subject), CreatedAt: simulation.SampleTime()}
		if issues := request.Validate(); len(issues) > 0 {
			t.Errorf("%s: %s", subject.Action(), issues)
		}
		data, err := json.Marshal(request)
		if err != nil {
			t.Fatal(err)
		}
		var loaded domain.ApprovalRequest
		if err := json.Unmarshal(data, &loaded); err != nil {
			t.Fatal(err)
		}
		if !reflect.DeepEqual(loaded, request) {
			t.Errorf("%s changed:\n got %+v\nwant %+v", subject.Action(), loaded, request)
		}
		tampered := strings.Replace(string(data), `"subject":{`, `"subject":{"extra":1,`, 1)
		if json.Unmarshal([]byte(tampered), &loaded) == nil {
			t.Errorf("%s: an unknown field was accepted", subject.Action())
		}
		request.SubjectHash = strings.Repeat("0", 64)
		if !request.Validate().Has("subjectHash") {
			t.Errorf("%s: a wrong hash was accepted", subject.Action())
		}
	}
	var loaded domain.ApprovalRequest
	if json.Unmarshal([]byte(`{"requestId":"req_00000001","action":"nuke","subject":{}}`), &loaded) == nil {
		t.Error("an unknown action was accepted")
	}
}

func TestPlanKindMustMatchItsChanges(t *testing.T) {
	for _, plan := range []domain.DeploymentPlan{simulation.SamplePlan(), simulation.SampleReleasePlan()} {
		if issues := plan.Validate(); len(issues) > 0 {
			t.Error(issues)
		}
	}
	wrongKind, noHash := simulation.SamplePlan(), simulation.SamplePlan()
	wrongKind.Kind = domain.PlanReleaseOnly
	noHash.InfrastructurePlanHash = ""
	if !wrongKind.Validate().Has("kind") || !noHash.Validate().Has("infrastructurePlanHash") {
		t.Error("an inconsistent plan was accepted")
	}
}

func TestDestructiveChangesLeaveThePlanAlone(t *testing.T) {
	plan := simulation.SamplePlan()
	plan.Resources[1].Action = domain.ChangeDelete
	hash := plan.Hash()
	if got := plan.DestructiveChanges(); len(got) != 1 || got[0].Action != domain.ChangeDelete {
		t.Errorf("got %+v", got)
	}
	if plan.Hash() != hash {
		t.Error("the plan was modified")
	}
}

func TestLocalChangeChoicesFollowTheSituation(t *testing.T) {
	modified := []domain.LocalChange{{Path: "src/App.tsx", Status: domain.ChangeModified}}
	conflicted := []domain.LocalChange{{Path: "src/App.tsx", Status: domain.ChangeConflicted}}
	all := []domain.LocalChangeAction{domain.ActionOpenPullRequest, domain.ActionDeployRemote, domain.ActionCancel}
	tests := []struct {
		situation domain.Situation
		changes   []domain.LocalChange
		want      []domain.LocalChangeAction
	}{
		{domain.OnDeploymentBranch, nil, nil},
		{domain.OnDeploymentBranch, modified, all},
		{domain.BehindOrDiverged, modified, all},
		{domain.OnOtherBranch, modified, all},
		{domain.OnDeploymentBranch, conflicted, all[1:]},
		{domain.DetachedHead, modified, all[1:]},
		{domain.OperationInProgress, modified, all[1:]},
	}
	for _, tt := range tests {
		report := simulation.SampleReport()
		report.Situation, report.Changes = tt.situation, tt.changes
		if issues := report.Validate(); len(issues) > 0 {
			t.Error(issues)
		}
		if got := report.Actions(); !slices.Equal(got, tt.want) {
			t.Errorf("%s with %v: got %v, want %v", tt.situation, tt.changes, got, tt.want)
		}
	}
	report := simulation.SampleReport()
	report.UnpushedCommits = []domain.Commit{simulation.SampleCommit()}
	if !slices.Equal(report.Actions(), all) {
		t.Error("unpushed commits are not offered")
	}
}

func TestErrors(t *testing.T) {
	cause := errors.New("cause")
	err := error(&domain.Error{Code: domain.CodeLocked, Message: "Busy", NextStep: "Wait", Err: cause})
	if !domain.HasCode(errors.Join(errors.New("x"), err), domain.CodeLocked) || domain.HasCode(cause, domain.CodeLocked) || !errors.Is(err, cause) {
		t.Error("errors cannot be recognized")
	}
	var e *domain.Error
	errors.As(err, &e)
	data, _ := json.Marshal(e.Payload())
	if want := `{"code":"LOCKED","message":"Busy","nextStep":"Wait","retryable":true}`; string(data) != want {
		t.Errorf("got %s, want %s", data, want)
	}
	if e.Code.ExitCode() != domain.ExitState || domain.ErrorCode("NEW").ExitCode() != domain.ExitInternal {
		t.Error("wrong exit code")
	}
}

func TestLifecycle(t *testing.T) {
	for operation, table := range domain.Transitions() {
		seen := map[domain.State]bool{operation.InitialState(): true}
		for queue := []domain.State{operation.InitialState()}; len(queue) > 0; queue = queue[1:] {
			next := table[queue[0]]
			if len(next) == 0 && !queue[0].Finished() {
				t.Errorf("%s: %s is a dead end", operation, queue[0])
			}
			for _, state := range next {
				if !seen[state] {
					seen[state] = true
					queue = append(queue, state)
				}
			}
		}
		for state := range maps.Keys(table) {
			if !seen[state] {
				t.Errorf("%s: %s cannot be reached", operation, state)
			}
		}
	}
	deploy := domain.Transitions()[domain.OperationDeploy]
	for from, next := range deploy {
		if slices.Contains(next, domain.StateProvisioning) && from != domain.StateApproved {
			t.Errorf("%s can change infrastructure without approval", from)
		}
		if slices.Contains(next, domain.StateSucceeded) && from != domain.StateVerifying && from != domain.StateNeedsAttention {
			t.Errorf("%s can succeed without verification", from)
		}
	}
	for _, from := range []domain.State{domain.StatePublishing, domain.StateVerifying} {
		if err := domain.OperationDeploy.CheckTransition(from, domain.StateCancelled); !domain.HasCode(err, domain.CodeInvalidTransition) {
			t.Errorf("%s can be cancelled", from)
		}
	}
}
