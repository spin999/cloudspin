package dashboard

import (
	"fmt"
	"slices"
	"strings"
	"time"

	"getspin/internal/answer"
	"getspin/internal/domain"
	"getspin/internal/present"
	"getspin/internal/state"
)

// scenario is one situation that the preview can show. Its data is invented.
type scenario struct {
	ID    string `json:"id"`
	Group string `json:"group"`
	Name  string `json:"name"`

	project  string
	branch   string
	previous bool // Whether earlier deployments exist.
	run      run
	others   []scenario // More projects beside this one.
	// answer replaces the usual answers of the server, for problems with the server itself.
	answer string
}

// Values of scenario.answer.
const (
	answerNothing    = "nothing"    // No project exists yet.
	answerUnreadable = "unreadable" // The records cannot be opened.
	answerNoKey      = "no-key"
	answerStopped    = "stopped"
)

// run is one deployment, played from its first step.
type run struct {
	id          domain.DeploymentID
	operation   domain.Operation
	steps       []step
	live        bool // Plays from the start when the page loads, instead of being over already.
	ago         time.Duration
	commit      string
	subject     string
	resources   []domain.ResourceChange
	warnings    []string
	approval    domain.ApprovalMethod
	pullRequest string
	failure     *domain.Error
	interrupted bool
	planExpired bool
	// choices is what can be answered for a plan.
	choices answer.Choices
}

type step struct {
	state domain.State
	lasts time.Duration
	logs  []string
}

var (
	checking = step{domain.StateCheckingSource, 3 * time.Second, []string{
		"Branch main is at 8f3c21d Add the spring banner.", "No local changes. The checkout matches the branch.",
	}}
	building = step{domain.StateBuilding, 14 * time.Second, []string{
		"Starting node:24-bookworm-slim", "$ npm ci", "added 214 packages in 6s", "Network access is off from here.",
		"$ npm run build", "vite v7.1.2 building for production...", "transforming (482) src/components/Banner.tsx", "✓ 1204 modules transformed.",
		"dist/index.html                   0.62 kB │ gzip:  0.38 kB", "dist/assets/index-DiwrgTda.css   18.40 kB │ gzip:  4.11 kB",
		"dist/assets/index-B7xk2f9Q.js   212.77 kB │ gzip: 68.03 kB", "✓ built in 3.82s", "Checked 14 files. No secrets found.",
	}}
	planned      = step{domain.StatePlanned, 8 * time.Second, []string{"The plan is ready and waits for approval."}}
	approved     = step{domain.StateApproved, time.Second, []string{"Approved by the developer."}}
	provisioning = step{domain.StateProvisioning, 16 * time.Second, []string{
		"module.site.aws_s3_bucket.site: Creating...", "module.site.aws_s3_bucket.site: Creation complete after 2s",
		"module.site.aws_cloudfront_distribution.site: Creating...", "module.site.aws_cloudfront_distribution.site: Still creating... [10s elapsed]",
		"module.site.aws_cloudfront_distribution.site: Creation complete after 14s", "Apply complete! Resources: 5 added, 0 changed, 0 destroyed.",
	}}
	uploading  = step{domain.StateUploading, 5 * time.Second, []string{"Uploading 14 files, 241 KB", "Every checksum matches."}}
	deciding   = step{domain.StateAwaitingDecision, 8 * time.Second, []string{"Branch main moved to 51be07a Fix the footer link."}}
	publishing = step{domain.StatePublishing, 4 * time.Second, []string{"Switching the site to the new release."}}
	verifying  = step{domain.StateVerifying, 6 * time.Second, []string{"GET / answered 200 with the new release.", "GET /assets/index-B7xk2f9Q.js answered 200."}}
	deleting   = step{domain.StateProvisioning, 12 * time.Second, []string{
		"module.site.aws_cloudfront_distribution.site: Destroying...", "module.site.aws_s3_bucket.site: Destruction complete after 3s",
	}}

	firstResources = []domain.ResourceChange{
		{Address: "module.site.aws_s3_bucket.site", Action: domain.ChangeCreate},
		{Address: "module.site.aws_s3_bucket_policy.site", Action: domain.ChangeCreate},
		{Address: "module.site.aws_cloudfront_distribution.site", Action: domain.ChangeCreate},
		{Address: "module.site.aws_cloudfront_function.router", Action: domain.ChangeCreate},
		{Address: "module.site.aws_cloudfront_key_value_store.release", Action: domain.ChangeCreate},
	}
)

// These are functions, because the getspin program would keep variables that nothing uses.

func firstDeploy() []step {
	return []step{checking, building, planned, approved, provisioning, uploading, publishing, verifying}
}
func newRelease() []step {
	return []step{checking, building, planned, approved, uploading, publishing, verifying}
}
func rollback() []step { return []step{approved, publishing, verifying} }

// endsIn returns the steps followed by an outcome.
func endsIn(steps []step, outcome domain.State, logs ...string) []step {
	return append(slices.Clone(steps), step{state: outcome, logs: logs})
}

// upTo returns the steps until state, which is where the deployment stays.
func upTo(steps []step, state domain.State) []step {
	i := slices.IndexFunc(steps, func(s step) bool { return s.state == state })
	return slices.Clone(steps[:i+1])
}

// slower returns the steps, each taking factor times as long.
func slower(steps []step, factor float64) []step {
	list := slices.Clone(steps)
	for i := range list {
		list[i].lasts = time.Duration(float64(list[i].lasts) * factor)
	}
	return list
}

func deploy(steps []step) run {
	return run{operation: domain.OperationDeploy, steps: steps, subject: "Add the spring banner", approval: domain.ApprovedInTerminal, choices: answer.Choices{Waiting: true, Approve: true}}
}

func (r run) with(change func(*run)) run {
	change(&r)
	return r
}

func failed(code domain.ErrorCode, message, next string) func(*run) {
	return func(r *run) { r.failure = &domain.Error{Code: code, Message: message, NextStep: next} }
}

func scenarios() []scenario {
	creates := func(r *run) { r.resources = firstResources }
	plays := func(r *run) { r.live = true }
	const running, waiting, finished, problem, other = "Running", "Waiting for the developer", "Finished", "Went wrong", "Page and data"
	const several = "Several projects"

	list := []scenario{
		{Group: running, ID: "first-deploy", Name: "First deployment, start to finish", run: deploy(endsIn(firstDeploy(), domain.StateSucceeded, "The site is live.")).with(creates).with(plays)},
		{Group: running, ID: "new-release", Name: "New release, start to finish", previous: true, run: deploy(endsIn(newRelease(), domain.StateSucceeded, "The site is live.")).with(plays)},
		{Group: running, ID: "building", Name: "Building", previous: true, run: deploy(upTo(newRelease(), domain.StateBuilding))},
		{Group: running, ID: "rolling-back", Name: "Rollback, start to finish", previous: true, run: deploy(endsIn(rollback(), domain.StateSucceeded, "The earlier release is live again.")).with(plays).with(func(r *run) { r.operation = domain.OperationRollback })},

		{Group: waiting, ID: "approval", Name: "Plan needs approval", run: deploy(upTo(firstDeploy(), domain.StatePlanned)).with(creates).with(func(r *run) {
			r.warnings = []string{"The build may use the network the whole time."}
			r.approval = ""
		})},
		{Group: waiting, ID: "approval-elsewhere", Name: "This computer cannot confirm", previous: true, run: deploy(upTo(newRelease(), domain.StatePlanned)).with(func(r *run) { r.choices.Approve, r.approval = false, "" })},
		{Group: waiting, ID: "approval-left", Name: "Nothing waits for the answer", previous: true, run: deploy(upTo(newRelease(), domain.StatePlanned)).with(func(r *run) { r.choices, r.approval = answer.Choices{}, "" })},
		{Group: waiting, ID: "branch-moved", Name: "Branch has newer commits", previous: true, run: deploy([]step{checking, building, planned, approved, uploading, deciding})},
		{Group: waiting, ID: "awaiting-merge", Name: "Pull request to merge", previous: true, run: deploy(endsIn([]step{checking}, domain.StateAwaitingMerge)).with(func(r *run) {
			r.pullRequest, r.approval = "https://github.com/example/shop/pull/42", ""
		})},
		{Group: waiting, ID: "plan-expired", Name: "Plan expired", previous: true, run: deploy(upTo(newRelease(), domain.StatePlanned)).with(func(r *run) { r.planExpired, r.approval = true, "" })},

		{Group: finished, ID: "deployed", Name: "Deployed", previous: true, run: deploy(endsIn(newRelease(), domain.StateSucceeded, "The site is live."))},
		{Group: finished, ID: "no-change", Name: "Already up to date", previous: true, run: deploy(endsIn([]step{checking}, domain.StateNoChange)).with(func(r *run) { r.approval = "" })},
		{Group: finished, ID: "cancelled", Name: "Cancelled", previous: true, run: deploy(endsIn([]step{checking, building, planned}, domain.StateCancelled)).with(func(r *run) { r.approval = "" })},
		{Group: finished, ID: "destroyed", Name: "Resources deleted", previous: true, run: deploy(endsIn([]step{approved, deleting}, domain.StateSucceeded)).with(func(r *run) { r.operation = domain.OperationDestroy })},

		{Group: problem, ID: "build-failed", Name: "Build failed", previous: true, run: deploy(endsIn([]step{checking, {domain.StateBuilding, 9 * time.Second, []string{
			"$ npm ci", "added 214 packages in 6s", "$ npm run build", "src/components/Banner.tsx(12,7): error TS2322: Type 'string' is not assignable to type 'number'.", "The command ended with exit code 2.",
		}}}, domain.StateFailed)).with(failed(domain.CodeBuildFailed, "The build command failed.", "Fix the error in the log, push the fix, then run getspin deploy again.")).with(func(r *run) { r.approval = "" })},
		{Group: problem, ID: "aws-failed", Name: "Infrastructure failed", run: deploy(endsIn([]step{checking, building, planned, approved, provisioning}, domain.StateFailed)).with(creates).with(failed(domain.CodeProvisioningFailed, "AWS refused to create the distribution.", "Give your AWS user the permission cloudfront:CreateDistribution, then run getspin deploy again."))},
		{Group: problem, ID: "reverted", Name: "Check failed, previous release restored", previous: true, run: deploy(endsIn(newRelease(), domain.StateReverted, "The previous release is live again.")).with(failed(domain.CodeVerificationFailed, "The new release did not answer correctly, so the previous one was restored.", "Check the log of the Verify stage, then deploy a fix."))},
		{Group: problem, ID: "needs-attention", Name: "Outcome unknown", previous: true, run: deploy(endsIn([]step{checking, building, planned, approved, uploading, publishing}, domain.StateNeedsAttention)).with(failed(domain.CodeOutcomeUnknown, "The connection was lost while publishing, so it is not known which release is live.", "Run getspin unlock to settle it, then try again."))},
		{Group: problem, ID: "interrupted", Name: "Closed before the site changed", previous: true, run: deploy(upTo(newRelease(), domain.StateUploading)).with(func(r *run) { r.interrupted = true })},
		{Group: problem, ID: "interrupted-publishing", Name: "Closed while publishing", previous: true, run: deploy(upTo(newRelease(), domain.StatePublishing)).with(func(r *run) { r.interrupted = true })},

		{Group: several, ID: "projects", Name: "Two deploy, one needs approval", previous: true, run: deploy(endsIn(newRelease(), domain.StateSucceeded)).with(plays), others: []scenario{
			beside("docs", "dep_d2kq8vn5xw3rj7mt", deploy(upTo(newRelease(), domain.StateBuilding))),
			beside("landing-page", "dep_l6hw3bz9cp4sg2yf", deploy(upTo(newRelease(), domain.StatePlanned)).with(func(r *run) { r.approval = "" })),
			beside("blog", "dep_g4tx7mr2jd8vk5qn", deploy(endsIn([]step{checking, building}, domain.StateFailed)).with(failed(domain.CodeBuildFailed, "The build command failed.", "Fix the error in the log, then run getspin deploy again.")).with(func(r *run) { r.approval, r.ago = "", 2*time.Hour })),
			beside("admin", "dep_a9cs5yf3hn6zb2wp", deploy(endsIn(newRelease(), domain.StateSucceeded)).with(func(r *run) { r.ago = 20 * time.Hour })),
		}},
		{Group: several, ID: "projects-quiet", Name: "Nothing is running", previous: true, run: deploy(endsIn(newRelease(), domain.StateSucceeded)), others: []scenario{
			beside("docs", "dep_d2kq8vn5xw3rj7mt", deploy(endsIn(newRelease(), domain.StateSucceeded)).with(func(r *run) { r.ago = 5 * time.Hour })),
		}},

		{Group: other, ID: "empty", Name: "No deployments yet", answer: answerNothing},
		{Group: other, ID: "long-text", Name: "Very long names and a big log", previous: true,
			project: "customer-portal-with-a-remarkably-long-project-name", branch: "feature/JIRA-20481-rework-the-entire-navigation-and-footer-layout",
			run: deploy(endsIn([]step{checking, {domain.StateBuilding, 40 * time.Second, longLog()}, planned, approved, provisioning, uploading, publishing, verifying}, domain.StateSucceeded)).with(creates).with(func(r *run) {
				r.subject = "Rework the navigation, the footer and every page that depends on either of them, and remove the old layout"
			})},
		{Group: other, ID: "unreadable", Name: "Records cannot be read", previous: true, answer: answerUnreadable, run: deploy(endsIn(newRelease(), domain.StateSucceeded))},
		{Group: other, ID: "no-key", Name: "Opened without the private link", answer: answerNoKey},
		{Group: other, ID: "stopped", Name: "Dashboard is stopped", answer: answerStopped},
	}
	for i := range list {
		s := &list[i]
		if s.project == "" {
			s.project, s.branch = "shop", "main"
		}
		s.run.id, s.run.commit = "dep_k3v9q2hm7tzx4n8c", "8f3c21d"
	}
	return list
}

// beside returns another project, to show next to the one of a scenario.
func beside(project string, id domain.DeploymentID, r run) scenario {
	r.id, r.commit = id, "5be07a4"
	return scenario{project: project, branch: "main", previous: true, run: r}
}

func longLog() []string {
	lines := []string{"$ npm run build", "https://registry.example.com/" + strings.Repeat("a-very-long-path/", 12)}
	for i := range 1200 {
		lines = append(lines, fmt.Sprintf("transforming (%d) src/pages/section-%d/index.tsx", i+1, i+1))
	}
	return lines
}

// earlier returns the deployments before the one that a scenario is about, newest first.
func earlier() []run {
	return []run{
		deploy(endsIn(slower(newRelease(), 1.3), domain.StateSucceeded)).with(func(r *run) {
			r.id, r.commit, r.ago, r.subject = "dep_w8r2jd5pc6ybf3sg", "c40d9ae", 26*time.Hour, "Show prices with tax"
			r.approval = domain.ApprovedInClient
		}),
		deploy(endsIn([]step{checking, building}, domain.StateFailed)).with(failed(domain.CodeBuildFailed, "The build command failed.", "Fix the error in the log, then run getspin deploy again.")).with(func(r *run) {
			r.id, r.commit, r.ago, r.subject, r.approval = "dep_b6nt4xq9mzk7vh2e", "77e1b03", 27*time.Hour, "Try the new checkout", ""
		}),
		deploy(endsIn(slower(newRelease(), 1.6), domain.StateSucceeded)).with(func(r *run) {
			r.id, r.commit, r.ago, r.subject = "dep_m2qz7vk4tw9cx5rd", "a94be20", 3*24*time.Hour, "Add product reviews"
		}),
		deploy(endsIn([]step{checking, building, planned}, domain.StateCancelled)).with(func(r *run) {
			r.id, r.commit, r.ago, r.subject, r.approval = "dep_f7dn3gy8rj6hs2wb", "3e8c5d1", 5*24*time.Hour, "Change the logo", ""
		}),
		deploy(endsIn(firstDeploy(), domain.StateSucceeded)).with(func(r *run) {
			r.id, r.commit, r.ago, r.subject, r.resources = "dep_h5yc8wj3sfp2gq6r", "1d5a6f2", 9*24*time.Hour, "Launch the shop", firstResources
		}),
	}
}

func (r run) length() time.Duration {
	var total time.Duration
	for _, s := range r.steps {
		total += s.lasts
	}
	return total
}

// begins returns when the run started, for a page that was loaded at the given time.
func (r run) begins(loaded time.Time) time.Time {
	if r.live {
		return loaded
	}
	return loaded.Add(-r.length() - r.ago)
}

// at returns what the records would contain at the given time.
func (r run) at(loaded, now time.Time) (stages []stage, logs []logLine) {
	enters := r.begins(loaded)
	stages, logs = []stage{}, []logLine{}
	for _, s := range r.steps {
		if enters.After(now) {
			break
		}
		stages = append(stages, stage{s.state, enters})
		for i, text := range s.logs {
			written := enters.Add(s.lasts * time.Duration(i) / time.Duration(len(s.logs)))
			if !written.After(now) {
				logs = append(logs, logLine{Seq: int64(len(logs) + 1), At: written, Stage: s.state, Text: text})
			}
		}
		enters = enters.Add(s.lasts)
	}
	return stages, logs
}

func (s scenario) runs() []run {
	if s.previous {
		return append([]run{s.run}, earlier()...)
	}
	return []run{s.run}
}

func sha(short string) domain.CommitSHA { return domain.CommitSHA(short + strings.Repeat("0", 33)) }

func release(id domain.DeploymentID) domain.ReleaseID {
	return domain.ReleaseID("rel_" + strings.TrimPrefix(string(id), "dep_"))
}

func (s scenario) deployment(r run, loaded, now time.Time) deployment {
	stages, _ := r.at(loaded, now)
	last := stages[len(stages)-1]
	d := deployment{
		ID: r.id, Operation: r.operation, State: last.State, Finished: last.State.Finished(), Branch: s.branch, Repository: "github.com/example/" + s.project,
		CommitSHA: sha(r.commit), PullRequestURL: r.pullRequest, StartedAt: r.begins(loaded), UpdatedAt: last.EnteredAt, Interrupted: r.interrupted,
	}
	if slices.ContainsFunc(stages, func(s stage) bool { return s.State == domain.StateApproved }) {
		d.ApprovalMethod = string(r.approval)
	}
	if last.State == domain.StateSucceeded && r.operation == domain.OperationDeploy {
		d.ReleaseID = release(r.id)
	}
	d.Unsettled = unsettled(state.Deployment{State: last.State}, r.interrupted)
	if last.State == domain.StatePlanned {
		d.PlanExpiresAt, d.Choices = r.planExpires(last.EnteredAt, loaded), r.choices
	}
	if r.operation == domain.OperationDestroy { // It has no source.
		d.Branch, d.Repository, d.CommitSHA = "", "", ""
	}
	if last.State.Finished() && r.failure != nil {
		d.Failure = &domain.Failure{Stage: r.steps[len(r.steps)-2].state, Error: r.failure.Payload()}
	}
	return d
}

func (s scenario) fullPlan(r run) present.PlanView {
	plan := domain.DeploymentPlan{
		Project: s.project, Environment: domain.EnvironmentProduction, Resources: r.resources, Warnings: r.warnings,
		RequiredPermissions: []string{"s3:PutObject", "cloudfront-keyvaluestore:PutKey"},
	}
	plan.Target.AccountID, plan.Target.Region = "123456789012", "ap-south-1"
	plan.Source.Repository, plan.Source.Branch = "github.com/example/"+s.project, s.branch
	plan.Source.Commit = domain.Commit{SHA: sha(r.commit), Subject: r.subject}
	plan.Source.CommitsSinceLive = []domain.Commit{plan.Source.Commit}
	plan.Artifact.FileCount, plan.Artifact.TotalSize = 14, 241<<10
	plan.Cost = domain.CostEstimate{Available: true, MonthlyAmount: 1.2, Currency: "USD", Assumptions: []string{"10 GB of traffic"}}
	return present.View(plan)
}

func (r run) planExpires(planned, loaded time.Time) time.Time {
	if r.planExpired {
		return loaded.Add(-time.Minute)
	}
	return planned.Add(domain.ApprovalLifetime)
}

func (s scenario) projects(loaded, now time.Time) []project {
	if s.answer == answerNothing {
		return []project{}
	}
	list := []project{s.shown(loaded, now)}
	for _, other := range s.others {
		list = append(list, other.shown(loaded, now))
	}
	// The order of the real records, which changes all the time while two projects deploy.
	slices.SortStableFunc(list, func(a, b project) int { return b.lastChange().Compare(a.lastChange()) })
	return list
}

func (s scenario) shown(loaded, now time.Time) project {
	p := project{ID: "preview/" + s.project, Name: s.project, AccountID: "123456789012", Region: "ap-south-1", Deployments: []deployment{}, Releases: []domain.Release{}}
	if s.answer == answerUnreadable {
		p.Problem = "The project records were written by a newer getSpin. Upgrade getSpin, then try again."
		return p
	}
	for _, r := range s.runs() {
		d := s.deployment(r, loaded, now)
		p.Deployments = append(p.Deployments, d)
		if d.ReleaseID != "" {
			p.Releases = append(p.Releases, domain.Release{ReleaseID: d.ReleaseID, DeploymentID: d.ID, Branch: d.Branch, CommitSHA: d.CommitSHA, PublishedAt: d.UpdatedAt, Retained: true})
		}
	}
	s.markLive(&p)
	return p
}

// markLive marks the newest release, or the one before it after a rollback().
func (s scenario) markLive(p *project) {
	newest := p.Deployments[0]
	live := 0
	if newest.State == domain.StateSucceeded {
		switch newest.Operation {
		case domain.OperationDestroy:
			p.Releases = []domain.Release{}
		case domain.OperationRollback:
			p.Releases[0].RolledBack = true
			live = 1
		}
	}
	if live < len(p.Releases) {
		p.Releases[live].Live = true
	}
}

func (s scenario) details(project string, id domain.DeploymentID, after int64, loaded, now time.Time) (details, error) {
	for _, other := range s.others {
		if project == "preview/"+other.project {
			s = other
		}
	}
	runs := s.runs()
	i := slices.IndexFunc(runs, func(r run) bool { return r.id == id })
	if i < 0 {
		return details{}, domain.Errorf(domain.CodeNotFound, "This deployment is not part of the scenario.")
	}
	r := runs[i]
	stages, logs := r.at(loaded, now)
	d := details{Now: now, Stages: stages, Logs: []logLine{}, Earlier: [][]stage{}}
	for _, other := range runs[i+1:] {
		if other.operation == r.operation && other.steps[len(other.steps)-1].state == domain.StateSucceeded {
			before, _ := other.at(loaded, now)
			d.Earlier = append(d.Earlier, before)
		}
	}
	for _, line := range logs {
		if line.Seq > after && len(d.Logs) < logPage {
			d.Logs = append(d.Logs, line)
		}
	}
	for _, reached := range stages {
		if reached.State == domain.StatePlanned {
			d.Plan = &plan{Subject: r.subject, Resources: r.resources, Warnings: r.warnings, FileCount: 14, TotalSize: "241 KB", ExpiresAt: r.planExpires(reached.EnteredAt, loaded),
				ID: "plan_k3v9q2hm7tzx4n8c", Hash: strings.Repeat("a", 64), Full: s.fullPlan(r)}
		}
	}
	return d, nil
}
