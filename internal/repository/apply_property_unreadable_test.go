package repository

import (
	"context"
	"strings"
	"sync"
	"testing"

	"github.com/babarot/gh-infra/internal/gh"
	"github.com/babarot/gh-infra/internal/manifest"
)

// unreadableRunner answers one command with err, or with out when err is nil
// (a response that does not parse), and passes the rest to Runner.
type unreadableRunner struct {
	gh.Runner
	cmd string
	err error
	out []byte
}

func (r *unreadableRunner) Run(ctx context.Context, args ...string) ([]byte, error) {
	if strings.Join(args, " ") == r.cmd {
		return r.out, r.err
	}
	return r.Runner.Run(ctx, args...)
}

// errorTracker records the repositories plan reports as failed.
type errorTracker struct {
	mu     sync.Mutex
	errors map[string]error
}

func (t *errorTracker) UpdateStatus(string, string) {}
func (t *errorTracker) Checkpoint(string, string)   {}
func (t *errorTracker) Done(string, PlanSummary)    {}
func (t *errorTracker) Error(name string, err error) {
	t.mu.Lock()
	t.errors[name] = err
	t.mu.Unlock()
}

// A setting the manifest manages that cannot be read fails the repository at
// plan: read as none or at its zero value, it would be planned against what
// GitHub does not have (an existing secret planned as new and set again).
// What plans nothing whatever GitHub has (an empty, additive collection, an
// Actions endpoint none of whose fields the manifest sets) is not an error.
func TestPlanUnreadableManagedSettings(t *testing.T) {
	const (
		secretsCmd    = "secret list --repo o/r --json name --jq .[].name"
		variablesCmd  = "variable list --repo o/r --json name,value"
		labelsCmd     = "label list --repo o/r --json name,color,description --limit 1000"
		milestonesCmd = "api repos/o/r/milestones?state=all&per_page=100 --paginate"
		rulesetsCmd   = "api repos/o/r/rulesets --paginate"
		policiesCmd   = "api repos/o/r/actions/policies?per_page=100&page=1"
		policyCmd     = "api repos/o/r/actions/policies/1"
		actionsCmd    = "api repos/o/r/actions/permissions"
		workflowCmd   = "api repos/o/r/actions/permissions/workflow"
		selectedCmd   = "api repos/o/r/actions/permissions/selected-actions"
		forkPRCmd     = "api repos/o/r/actions/permissions/fork-pr-contributor-approval"
		forkWFCmd     = "api repos/o/r/actions/permissions/fork-pr-workflows-private-repos"
		immutableCmd  = "api repos/o/r/immutable-releases"
		alertsCmd     = "api repos/o/r/vulnerability-alerts"
		analysisCmd   = "api repos/o/r --jq {admin: .permissions.admin, security_and_analysis}"
		autolinksCmd  = "api repos/o/r/autolinks"
		codeScanCmd   = "api repos/o/r/code-scanning/default-setup"
	)
	mergeCmd := mergeSettingsCmd("o", "r")
	pullRequestCmd := pullRequestSettingsCmd("o", "r")
	notFound := fakeStatus(gh.ErrNotFound, "Not Found")
	invalid := fakeStatus(gh.ErrValidation, "Validation Failed")
	forbidden := fakeStatus(gh.ErrForbidden, "Resource not accessible by personal access token")
	garbage := []byte("not json")
	authoritative := &manifest.RepositoryReconcile{
		Labels:   manifest.Ptr(manifest.CollectionReconcileAuthoritative),
		Rulesets: manifest.Ptr(manifest.CollectionReconcileAuthoritative),
		// Actions policies are read the same way.
		ActionsPolicies: manifest.Ptr(manifest.CollectionReconcileAuthoritative),
		Autolinks:       manifest.Ptr(manifest.CollectionReconcileAuthoritative),
	}
	autolink := manifest.RepositorySpec{Autolinks: []manifest.Autolink{{KeyPrefix: "A-", URLTemplate: "https://e.example/<num>"}}}
	policy := manifest.RepositorySpec{ActionsPolicies: []manifest.ActionsPolicy{{Name: "main", Enforcement: "active"}}}
	onePolicy := func(s *fakeState) {
		s.ActionsPolicies = []*fakeActionsPolicy{{ID: 1, Name: "main", Enforcement: "active", SourceType: "Repository",
			Conditions: map[string]any{"workflow_path": map[string]any{"include": []any{"~ALL"}, "exclude": []any{}}},
			Rules:      []map[string]any{}}}
	}
	enabled := func(a manifest.Actions) *manifest.Actions {
		a.Enabled = manifest.Ptr(true)
		return &a
	}

	for _, tt := range []struct {
		name    string
		spec    manifest.RepositorySpec
		recon   *manifest.RepositoryReconcile
		cmd     string
		err     error
		out     []byte // with no err: the response, garbage when nil
		wantErr bool
		state   func(*fakeState) // changes the fake's state before the fetch
	}{
		{name: "secrets 404", spec: manifest.RepositorySpec{Secrets: []manifest.Secret{{Name: "TOKEN", Value: "x"}}}, cmd: secretsCmd, err: notFound, wantErr: true},
		{name: "secrets 422", spec: manifest.RepositorySpec{Secrets: []manifest.Secret{{Name: "TOKEN", Value: "x"}}}, cmd: secretsCmd, err: invalid, wantErr: true},
		{name: "variables 404", spec: manifest.RepositorySpec{Variables: []manifest.Variable{{Name: "ENV", Value: "prod"}}}, cmd: variablesCmd, err: notFound, wantErr: true},
		{name: "variables 422", spec: manifest.RepositorySpec{Variables: []manifest.Variable{{Name: "ENV", Value: "prod"}}}, cmd: variablesCmd, err: invalid, wantErr: true},
		{name: "variables unparsable", spec: manifest.RepositorySpec{Variables: []manifest.Variable{{Name: "ENV", Value: "prod"}}}, cmd: variablesCmd, wantErr: true},
		{name: "labels 404", spec: manifest.RepositorySpec{Labels: []manifest.Label{{Name: "bug", Color: "d73a4a"}}}, cmd: labelsCmd, err: notFound, wantErr: true},
		{name: "labels 422", spec: manifest.RepositorySpec{Labels: []manifest.Label{{Name: "bug", Color: "d73a4a"}}}, cmd: labelsCmd, err: invalid, wantErr: true},
		{name: "labels unparsable", spec: manifest.RepositorySpec{Labels: []manifest.Label{{Name: "bug", Color: "d73a4a"}}}, cmd: labelsCmd, wantErr: true},
		{name: "labels [] authoritative 404", spec: manifest.RepositorySpec{LabelsSet: true}, recon: authoritative, cmd: labelsCmd, err: notFound, wantErr: true},
		{name: "labels [] additive 404", spec: manifest.RepositorySpec{LabelsSet: true}, cmd: labelsCmd, err: notFound},
		{name: "milestones 404", spec: manifest.RepositorySpec{Milestones: []manifest.Milestone{{Title: "v2"}}}, cmd: milestonesCmd, err: notFound, wantErr: true},
		{name: "milestones 422", spec: manifest.RepositorySpec{Milestones: []manifest.Milestone{{Title: "v2"}}}, cmd: milestonesCmd, err: invalid, wantErr: true},
		{name: "milestones unparsable", spec: manifest.RepositorySpec{Milestones: []manifest.Milestone{{Title: "v2"}}}, cmd: milestonesCmd, wantErr: true},
		{name: "rulesets 404", spec: manifest.RepositorySpec{Rulesets: []manifest.Ruleset{{Name: "main", Enforcement: manifest.Ptr("active")}}}, cmd: rulesetsCmd, err: notFound, wantErr: true},
		{name: "rulesets unparsable", spec: manifest.RepositorySpec{Rulesets: []manifest.Ruleset{{Name: "main", Enforcement: manifest.Ptr("active")}}}, cmd: rulesetsCmd, wantErr: true},
		{name: "rulesets [] authoritative 404", spec: manifest.RepositorySpec{RulesetsSet: true}, recon: authoritative, cmd: rulesetsCmd, err: notFound, wantErr: true},
		{name: "rulesets [] additive 404", spec: manifest.RepositorySpec{RulesetsSet: true}, cmd: rulesetsCmd, err: notFound},
		{name: "autolinks 404", spec: autolink, cmd: autolinksCmd, err: notFound, wantErr: true},
		{name: "autolinks 403", spec: autolink, cmd: autolinksCmd, err: forbidden, wantErr: true},
		{name: "autolinks unparsable", spec: autolink, cmd: autolinksCmd, wantErr: true},
		{name: "autolinks [] authoritative 403", spec: manifest.RepositorySpec{AutolinksSet: true}, recon: authoritative, cmd: autolinksCmd, err: forbidden, wantErr: true},
		{name: "autolinks [] additive 403", spec: manifest.RepositorySpec{AutolinksSet: true}, cmd: autolinksCmd, err: forbidden},
		{name: "actions policies 404", spec: policy, cmd: policiesCmd, err: notFound, wantErr: true},
		{name: "actions policies 403", spec: policy, cmd: policiesCmd, err: forbidden, wantErr: true},
		{name: "actions policies 422", spec: policy, cmd: policiesCmd, err: invalid, wantErr: true},
		{name: "actions policies unparsable", spec: policy, cmd: policiesCmd, wantErr: true},
		{name: "actions policy 403", spec: policy, cmd: policyCmd, err: forbidden, state: onePolicy, wantErr: true},
		{name: "actions policy unparsable", spec: policy, cmd: policyCmd, state: onePolicy, wantErr: true},
		{name: "actions policies [] authoritative 404", spec: manifest.RepositorySpec{ActionsPoliciesSet: true}, recon: authoritative, cmd: policiesCmd, err: notFound, wantErr: true},
		{name: "actions policies [] additive 404", spec: manifest.RepositorySpec{ActionsPoliciesSet: true}, cmd: policiesCmd, err: notFound},
		{name: "actions permissions 404", spec: manifest.RepositorySpec{Actions: enabled(manifest.Actions{})}, cmd: actionsCmd, err: notFound, wantErr: true},
		{name: "actions permissions unparsable", spec: manifest.RepositorySpec{Actions: enabled(manifest.Actions{})}, cmd: actionsCmd, wantErr: true},
		{name: "workflow permissions 404", spec: manifest.RepositorySpec{Actions: enabled(manifest.Actions{WorkflowPermissions: manifest.Ptr("read")})}, cmd: workflowCmd, err: notFound, wantErr: true},
		{name: "workflow permissions unparsable", spec: manifest.RepositorySpec{Actions: enabled(manifest.Actions{CanApprovePullRequests: manifest.Ptr(false)})}, cmd: workflowCmd, wantErr: true},
		{name: "workflow permissions 404, not set", spec: manifest.RepositorySpec{Actions: enabled(manifest.Actions{})}, cmd: workflowCmd, err: notFound},
		{name: "selected actions 404", spec: manifest.RepositorySpec{Actions: enabled(manifest.Actions{SelectedActions: &manifest.SelectedActions{GithubOwnedAllowed: manifest.Ptr(true)}})}, cmd: selectedCmd, err: notFound, wantErr: true},
		{name: "selected actions 404, not set", spec: manifest.RepositorySpec{Actions: enabled(manifest.Actions{})}, cmd: selectedCmd, err: notFound},
		// GitHub answers 422 on a private repository; a manifest that sets
		// fork_pr_approval without visibility could not apply it there.
		{name: "fork PR approval 422", spec: manifest.RepositorySpec{Actions: enabled(manifest.Actions{ForkPRApproval: manifest.Ptr("first_time_contributors")})}, cmd: forkPRCmd, err: invalid, wantErr: true},
		{name: "fork PR approval 404", spec: manifest.RepositorySpec{Actions: enabled(manifest.Actions{ForkPRApproval: manifest.Ptr("first_time_contributors")})}, cmd: forkPRCmd, err: notFound, wantErr: true},
		{name: "fork PR approval 422, made public", spec: manifest.RepositorySpec{Visibility: manifest.Ptr("public"), Actions: enabled(manifest.Actions{ForkPRApproval: manifest.Ptr("first_time_contributors")})}, cmd: forkPRCmd, err: invalid, state: privateRepo},
		// A 422 says the repository does not have it only when it is
		// private now: one that is public already says it cannot be read.
		{name: "fork PR approval 422, public already", spec: manifest.RepositorySpec{Visibility: manifest.Ptr("public"), Actions: enabled(manifest.Actions{ForkPRApproval: manifest.Ptr("first_time_contributors")})}, cmd: forkPRCmd, err: invalid, wantErr: true},
		// GitHub answers 422 on a public repository, which does not have
		// fork_pr_workflows.
		{name: "fork PR workflows 403", spec: manifest.RepositorySpec{Visibility: manifest.Ptr("private"), Actions: enabled(manifest.Actions{ForkPRWorkflows: &manifest.ForkPRWorkflows{RunWorkflowsFromForkPullRequests: manifest.Ptr(true)}})}, cmd: forkWFCmd, err: forbidden, wantErr: true},
		{name: "fork PR workflows unparsable", spec: manifest.RepositorySpec{Visibility: manifest.Ptr("private"), Actions: enabled(manifest.Actions{ForkPRWorkflows: &manifest.ForkPRWorkflows{RunWorkflowsFromForkPullRequests: manifest.Ptr(true)}})}, cmd: forkWFCmd, wantErr: true},
		{name: "fork PR workflows 422, public", spec: manifest.RepositorySpec{Actions: enabled(manifest.Actions{ForkPRWorkflows: &manifest.ForkPRWorkflows{RunWorkflowsFromForkPullRequests: manifest.Ptr(true)}})}, cmd: forkWFCmd, err: invalid, wantErr: true},
		{name: "fork PR workflows 422, made private", spec: manifest.RepositorySpec{Visibility: manifest.Ptr("private"), Actions: enabled(manifest.Actions{ForkPRWorkflows: &manifest.ForkPRWorkflows{RunWorkflowsFromForkPullRequests: manifest.Ptr(true)}})}, cmd: forkWFCmd, err: invalid},
		{name: "fork PR workflows 422, private already", spec: manifest.RepositorySpec{Visibility: manifest.Ptr("private"), Actions: enabled(manifest.Actions{ForkPRWorkflows: &manifest.ForkPRWorkflows{RunWorkflowsFromForkPullRequests: manifest.Ptr(true)}})}, cmd: forkWFCmd, err: invalid, state: privateRepo, wantErr: true},
		// A single setting that cannot be read is not compared at its
		// default: a 404 (GHES without the feature) could not be applied.
		{name: "release immutability 404", spec: manifest.RepositorySpec{ReleaseImmutability: manifest.Ptr(true)}, cmd: immutableCmd, err: notFound, wantErr: true},
		{name: "release immutability unparsable", spec: manifest.RepositorySpec{ReleaseImmutability: manifest.Ptr(true)}, cmd: immutableCmd, wantErr: true},
		{name: "merge settings 404", spec: manifest.RepositorySpec{MergeStrategy: &manifest.MergeStrategy{AllowAutoMerge: manifest.Ptr(false)}}, cmd: mergeCmd, err: notFound, wantErr: true},
		// Not read as off: with false in the manifest, the plan would say
		// there is nothing to change.
		{name: "merge settings not returned", spec: manifest.RepositorySpec{MergeStrategy: &manifest.MergeStrategy{AllowUpdateBranch: manifest.Ptr(false)}},
			cmd: mergeCmd, out: []byte(`{"autoMergeAllowed":null,"allowUpdateBranch":null,"squashMergeCommitTitle":null,"squashMergeCommitMessage":null,"mergeCommitTitle":null,"mergeCommitMessage":null}`), wantErr: true},
		{name: "pull request settings 404", spec: manifest.RepositorySpec{Features: &manifest.Features{PullRequests: &manifest.PullRequests{Enabled: manifest.Ptr(true)}}}, cmd: pullRequestCmd, err: notFound, wantErr: true},
		// GitHub documents a 404 of the vulnerability alerts as disabled.
		{name: "vulnerability alerts 404", spec: manifest.RepositorySpec{Security: &manifest.Security{VulnerabilityAlerts: manifest.Ptr(false)}}, cmd: alertsCmd, err: notFound},
		// GitHub returns security_and_analysis only to admins (and
		// organization owners and security managers).
		{name: "secret scanning not returned to a non-admin", spec: manifest.RepositorySpec{Security: &manifest.Security{SecretScanning: manifest.Ptr(false)}},
			cmd: analysisCmd, out: []byte(`{"admin":false,"security_and_analysis":null}` + "\n"), wantErr: true},
		// On a public repository GitHub offers both, so to an admin it
		// leaves out neither.
		{name: "secret scanning not returned on a public repository", spec: manifest.RepositorySpec{Security: &manifest.Security{SecretScanningPushProtection: manifest.Ptr(false)}},
			cmd: analysisCmd, out: []byte(`{"admin":true,"security_and_analysis":null}` + "\n"), wantErr: true},
		{name: "push protection not returned on a public repository", spec: manifest.RepositorySpec{Security: &manifest.Security{SecretScanning: manifest.Ptr(true)}},
			cmd: analysisCmd, out: []byte(`{"admin":true,"security_and_analysis":{"secret_scanning":{"status":"enabled"}}}`), wantErr: true},
		{name: "secret scanning status unknown", spec: manifest.RepositorySpec{Security: &manifest.Security{SecretScanning: manifest.Ptr(true)}},
			cmd: analysisCmd, out: []byte(`{"admin":true,"security_and_analysis":{"secret_scanning":{"status":"paused"},"secret_scanning_push_protection":{"status":"enabled"}}}`), wantErr: true},
		// Both are read: plan checks one against the other.
		{name: "push protection status unknown, secret scanning managed", spec: manifest.RepositorySpec{Security: &manifest.Security{SecretScanning: manifest.Ptr(true)}},
			cmd: analysisCmd, out: []byte(`{"admin":true,"security_and_analysis":{"secret_scanning":{"status":"enabled"},"secret_scanning_push_protection":{"status":"paused"}}}`), wantErr: true},
		{name: "secret scanning unparsable", spec: manifest.RepositorySpec{Security: &manifest.Security{SecretScanning: manifest.Ptr(true)}}, cmd: analysisCmd, wantErr: true},
		// GitHub offers code scanning on a public repository, so a 403 there
		// is a token that cannot read it, not off.
		{name: "code scanning 403 on a public repository", spec: manifest.RepositorySpec{Security: &manifest.Security{CodeScanningDefaultSetup: manifest.Ptr(false)}},
			cmd: codeScanCmd, err: forbidden, wantErr: true},
		{name: "code scanning 403 to a non-admin", spec: manifest.RepositorySpec{Security: &manifest.Security{CodeScanningDefaultSetup: manifest.Ptr(false)}},
			state: func(s *fakeState) { s.Repo.Visibility, s.NotAdmin = "private", true }, cmd: codeScanCmd, err: forbidden, wantErr: true},
		{name: "code scanning 404", spec: manifest.RepositorySpec{Security: &manifest.Security{CodeScanningDefaultSetup: manifest.Ptr(true)}}, cmd: codeScanCmd, err: notFound, wantErr: true},
		{name: "code scanning state unknown", spec: manifest.RepositorySpec{Security: &manifest.Security{CodeScanningDefaultSetup: manifest.Ptr(true)}},
			cmd: codeScanCmd, out: []byte(`{"state":"pending"}`), wantErr: true},
		{name: "code scanning unparsable", spec: manifest.RepositorySpec{Security: &manifest.Security{CodeScanningDefaultSetup: manifest.Ptr(true)}}, cmd: codeScanCmd, wantErr: true},
		// Not configured is read with whether Actions is disabled, which
		// hides the setting.
		{name: "code scanning off, Actions unreadable", spec: manifest.RepositorySpec{Security: &manifest.Security{CodeScanningDefaultSetup: manifest.Ptr(true)}},
			state: func(s *fakeState) { s.CodeScanningDefaultSetup = false }, cmd: actionsCmd, err: forbidden, wantErr: true},
		{name: "fork PR approval 422, not set", spec: manifest.RepositorySpec{Actions: enabled(manifest.Actions{})}, cmd: forkPRCmd, err: invalid},
	} {
		t.Run(tt.name, func(t *testing.T) {
			s := propState()
			if tt.state != nil {
				tt.state(&s)
			}
			runner := &unreadableRunner{Runner: newFakeGitHub("o", "r", s), cmd: tt.cmd, err: tt.err, out: tt.out}
			if tt.err == nil && tt.out == nil {
				runner.out = garbage
			}
			p := NewProcessor(runner, manifest.NewResolver(runner))
			repo := &manifest.Repository{
				Metadata:  manifest.RepositoryMetadata{Owner: "o", Name: "r"},
				Spec:      tt.spec,
				Reconcile: tt.recon,
			}
			tracker := &errorTracker{errors: map[string]error{}}
			changes, _, err := p.Plan(context.Background(), []*manifest.Repository{repo}, PlanOptions{}, tracker)
			if err != nil {
				t.Fatal(err)
			}
			reported := tracker.errors["o/r"]
			switch {
			case tt.wantErr && reported == nil:
				t.Errorf("not reported; planned %s from what could not be read", formatChanges(changes))
			case tt.wantErr && len(changes) > 0:
				t.Errorf("reported, but planned %s", formatChanges(changes))
			case !tt.wantErr && reported != nil:
				t.Errorf("reported %v for what plans nothing", reported)
			}
		})
	}
}

// Plan rejects what GitHub would not do. Where it does not offer secret
// scanning (a private repository whose owner lacks GitHub Secret
// Protection), it returns no security_and_analysis to an admin: both are off
// and cannot be enabled. It saves no push protection without secret
// scanning, and disabling secret scanning disables push protection too; it
// answers 200 to both.
func TestPlanSecretScanningRejected(t *testing.T) {
	notOffered := func(s *fakeState) { s.Repo.Visibility, s.NoSecretScanning = "private", true }
	for _, tt := range []struct {
		name    string
		state   func(*fakeState)
		missing bool // the repository does not exist yet
		spec    manifest.RepositorySpec
		wantErr string
	}{
		{name: "secret scanning not offered", state: notOffered,
			spec:    manifest.RepositorySpec{Security: &manifest.Security{SecretScanning: manifest.Ptr(true)}},
			wantErr: "security.secret_scanning: GitHub does not offer it on o/r (a private repository needs GitHub Secret Protection"},
		{name: "push protection not offered", state: notOffered,
			spec:    manifest.RepositorySpec{Security: &manifest.Security{SecretScanningPushProtection: manifest.Ptr(true)}},
			wantErr: "security.secret_scanning_push_protection: GitHub does not offer it on o/r"},
		{name: "not offered, disabled", state: notOffered,
			spec: manifest.RepositorySpec{Security: &manifest.Security{SecretScanning: manifest.Ptr(false), SecretScanningPushProtection: manifest.Ptr(false)}}},
		{name: "not offered while private, made public", state: notOffered,
			spec:    manifest.RepositorySpec{Visibility: manifest.Ptr("public"), Security: &manifest.Security{SecretScanning: manifest.Ptr(true)}},
			wantErr: "security.secret_scanning: GitHub does not offer it on o/r while it is private (apply the visibility change first"},
		// Whether GitHub offers it once the repository is not public depends
		// on GitHub Secret Protection: whether it is kept on, or turned on,
		// is known only after the visibility change.
		{name: "on, made private",
			spec:    manifest.RepositorySpec{Visibility: manifest.Ptr("private"), Security: &manifest.Security{SecretScanning: manifest.Ptr(true), SecretScanningPushProtection: manifest.Ptr(true)}},
			wantErr: "security: whether GitHub offers secret scanning on o/r once it is private is not known (leave security.secret_scanning and security.secret_scanning_push_protection out for the visibility change"},
		{name: "turned on, made private", state: func(s *fakeState) { s.SecretScanning, s.SecretScanningPushProtection = false, false },
			spec:    manifest.RepositorySpec{Visibility: manifest.Ptr("private"), Security: &manifest.Security{SecretScanning: manifest.Ptr(true)}},
			wantErr: "security: whether GitHub offers secret scanning on o/r once it is private is not known"},
		{name: "push protection on, made internal",
			spec:    manifest.RepositorySpec{Visibility: manifest.Ptr("internal"), Security: &manifest.Security{SecretScanningPushProtection: manifest.Ptr(true)}},
			wantErr: "security: whether GitHub offers secret scanning on o/r once it is internal is not known"},
		{name: "push protection without secret scanning", state: func(s *fakeState) { s.SecretScanning, s.SecretScanningPushProtection = false, false },
			spec:    manifest.RepositorySpec{Security: &manifest.Security{SecretScanningPushProtection: manifest.Ptr(true)}},
			wantErr: "security.secret_scanning_push_protection: true requires security.secret_scanning to be enabled"},
		// How a new repository starts is not known (an organization's
		// security configuration may set it): the manifest sets both.
		{name: "push protection without secret scanning, new repository", missing: true,
			spec:    manifest.RepositorySpec{Visibility: manifest.Ptr("public"), Security: &manifest.Security{SecretScanningPushProtection: manifest.Ptr(true)}},
			wantErr: "security.secret_scanning_push_protection: true requires security.secret_scanning to be enabled"},
		{name: "push protection without secret scanning, new private repository", missing: true,
			spec:    manifest.RepositorySpec{Visibility: manifest.Ptr("private"), Security: &manifest.Security{SecretScanningPushProtection: manifest.Ptr(true)}},
			wantErr: "security.secret_scanning_push_protection: true requires security.secret_scanning to be enabled"},
		{name: "secret scanning disabled under push protection, new repository", missing: true,
			spec:    manifest.RepositorySpec{Visibility: manifest.Ptr("public"), Security: &manifest.Security{SecretScanning: manifest.Ptr(false)}},
			wantErr: "security.secret_scanning: false also disables secret_scanning_push_protection on GitHub (set security.secret_scanning_push_protection: false as well)"},
		{name: "secret scanning disabled under push protection",
			spec:    manifest.RepositorySpec{Security: &manifest.Security{SecretScanning: manifest.Ptr(false)}},
			wantErr: "security.secret_scanning: false also disables secret_scanning_push_protection on GitHub (set security.secret_scanning_push_protection: false as well)"},
	} {
		t.Run(tt.name, func(t *testing.T) {
			fake := newMissingFakeGitHub("o", "r", nil)
			if !tt.missing {
				s := propState()
				if tt.state != nil {
					tt.state(&s)
				}
				fake = newFakeGitHub("o", "r", s)
			}
			p := NewProcessor(fake, manifest.NewResolver(fake))
			repo := &manifest.Repository{Metadata: manifest.RepositoryMetadata{Owner: "o", Name: "r"}, Spec: tt.spec}
			changes, _, err := p.Plan(context.Background(), []*manifest.Repository{repo}, PlanOptions{}, nil)
			if tt.wantErr == "" {
				if err != nil || len(changes) > 0 {
					t.Errorf("plan = %s, %v; want no changes", formatChanges(changes), err)
				}
				return
			}
			if err == nil || !strings.Contains(err.Error(), tt.wantErr) {
				t.Errorf("plan error = %v, want %q", err, tt.wantErr)
			}
		})
	}
}

// Plan rejects what GitHub would refuse, and what it would not show. Where it
// does not offer code scanning (a private repository without GitHub Code
// Security enabled on it), it answers 403 to an admin for a read and for any
// write, a disable too, and brings back the setting once the repository is
// public. It refuses an enable while Actions is disabled. It answers 403 on
// an archived repository too, so the plan that archives one cannot enable it.
func TestPlanCodeScanningRejected(t *testing.T) {
	notOffered := func(s *fakeState) { s.Repo.Visibility, s.NoCodeScanning = "private", true }
	actionsOff := func(s *fakeState) { s.Actions.Enabled = false }
	setup := func(v bool) *manifest.Security { return &manifest.Security{CodeScanningDefaultSetup: manifest.Ptr(v)} }
	for _, tt := range []struct {
		name    string
		state   func(*fakeState)
		missing bool // the repository does not exist yet
		spec    manifest.RepositorySpec
		wantErr string
	}{
		{name: "not offered", state: notOffered, spec: manifest.RepositorySpec{Security: setup(true)},
			wantErr: "security.code_scanning_default_setup: GitHub does not offer code scanning on o/r (GitHub Code Security has to be enabled on the repository, which is not public; gh-infra does not enable it)"},
		{name: "not offered, disabled", state: notOffered, spec: manifest.RepositorySpec{Security: setup(false)}},
		{name: "not offered while private, made public", state: notOffered,
			spec:    manifest.RepositorySpec{Visibility: manifest.Ptr("public"), Security: setup(true)},
			wantErr: "security.code_scanning_default_setup: GitHub does not offer code scanning on o/r while it is private (apply the visibility change first"},
		{name: "not offered while private, disabled, made public", state: notOffered,
			spec:    manifest.RepositorySpec{Visibility: manifest.Ptr("public"), Security: setup(false)},
			wantErr: "security.code_scanning_default_setup: GitHub does not offer code scanning on o/r while it is private (apply the visibility change first"},
		{name: "on, made private", spec: manifest.RepositorySpec{Visibility: manifest.Ptr("private"), Security: setup(true)},
			wantErr: "security: whether GitHub offers code scanning on o/r once it is private is not known (leave security.code_scanning_default_setup out for the visibility change"},
		{name: "turned on, made internal", state: func(s *fakeState) { s.CodeScanningDefaultSetup = false },
			spec:    manifest.RepositorySpec{Visibility: manifest.Ptr("internal"), Security: setup(true)},
			wantErr: "security: whether GitHub offers code scanning on o/r once it is internal is not known"},
		{name: "Actions disabled", state: actionsOff, spec: manifest.RepositorySpec{Security: setup(true)},
			wantErr: "security.code_scanning_default_setup: true requires GitHub Actions to be enabled (current state is disabled and the manifest does not enable it)"},
		{name: "Actions disabled by the plan", spec: manifest.RepositorySpec{Actions: &manifest.Actions{Enabled: manifest.Ptr(false)}, Security: setup(true)},
			wantErr: "security.code_scanning_default_setup: true requires GitHub Actions to be enabled"},
		{name: "Actions disabled on a new repository", missing: true,
			spec:    manifest.RepositorySpec{Visibility: manifest.Ptr("public"), Actions: &manifest.Actions{Enabled: manifest.Ptr(false)}, Security: setup(true)},
			wantErr: "security.code_scanning_default_setup: true requires GitHub Actions to be enabled"},
		{name: "on, archived by the plan", spec: manifest.RepositorySpec{Archived: manifest.Ptr(true), Security: setup(true)},
			wantErr: "security.code_scanning_default_setup: GitHub does not report default setup on an archived repository, so the plan that archives o/r cannot enable it (set security.code_scanning_default_setup to false, or leave it out)"},
		{name: "on, archived when created", missing: true,
			spec:    manifest.RepositorySpec{Visibility: manifest.Ptr("public"), Archived: manifest.Ptr(true), Security: setup(true)},
			wantErr: "the plan that archives o/r cannot enable it"},
	} {
		t.Run(tt.name, func(t *testing.T) {
			fake := newMissingFakeGitHub("o", "r", nil)
			if !tt.missing {
				s := propState()
				if tt.state != nil {
					tt.state(&s)
				}
				fake = newFakeGitHub("o", "r", s)
			}
			p := NewProcessor(fake, manifest.NewResolver(fake))
			repo := &manifest.Repository{Metadata: manifest.RepositoryMetadata{Owner: "o", Name: "r"}, Spec: tt.spec}
			changes, _, err := p.Plan(context.Background(), []*manifest.Repository{repo}, PlanOptions{}, nil)
			if tt.wantErr == "" {
				if err != nil || len(changes) > 0 {
					t.Errorf("plan = %s, %v; want no changes", formatChanges(changes), err)
				}
				return
			}
			if err == nil || !strings.Contains(err.Error(), tt.wantErr) {
				t.Errorf("plan error = %v, want %q", err, tt.wantErr)
			}
		})
	}
}

// GitHub answers 403 on an archived repository, an admin too, and keeps the
// setting. So true on one that stays archived, and either value with the
// unarchive, are reported and the repository left out of the plan, not
// failing the run; false on one that stays archived plans nothing.
func TestPlanCodeScanningArchived(t *testing.T) {
	setup := func(v bool) *manifest.Security { return &manifest.Security{CodeScanningDefaultSetup: manifest.Ptr(v)} }
	for _, tt := range []struct {
		name    string
		spec    manifest.RepositorySpec
		wantErr string // the repository is left out with this error
	}{
		{name: "on", spec: manifest.RepositorySpec{Security: setup(true)},
			wantErr: "security.code_scanning_default_setup: GitHub does not report default setup while the repository is archived (unarchive the repository first, then set it; or set it to false, or leave it out)"},
		{name: "on, archived: true", spec: manifest.RepositorySpec{Archived: manifest.Ptr(true), Security: setup(true)},
			wantErr: "unarchive the repository first"},
		{name: "on, unarchived", spec: manifest.RepositorySpec{Archived: manifest.Ptr(false), Security: setup(true)},
			wantErr: "security.code_scanning_default_setup: GitHub does not report default setup while the repository is archived, so it cannot be planned with the unarchive (leave security.code_scanning_default_setup out until archived: false is applied, then set it)"},
		{name: "off, unarchived", spec: manifest.RepositorySpec{Archived: manifest.Ptr(false), Security: setup(false)},
			wantErr: "cannot be planned with the unarchive"},
		{name: "off", spec: manifest.RepositorySpec{Security: setup(false)}},
		{name: "off, private without Code Security", spec: manifest.RepositorySpec{Security: setup(false)}},
	} {
		t.Run(tt.name, func(t *testing.T) {
			s := propState()
			s.Repo.Archived = true
			if strings.Contains(tt.name, "private") {
				s.Repo.Visibility, s.NoCodeScanning = "private", true
			}
			fake := newFakeGitHub("o", "r", s)
			p := NewProcessor(fake, manifest.NewResolver(fake))
			repo := &manifest.Repository{Metadata: manifest.RepositoryMetadata{Owner: "o", Name: "r"}, Spec: tt.spec}
			// Left out, not failing the run: other repositories are still planned.
			changes, targets, err := p.Plan(context.Background(), []*manifest.Repository{repo}, PlanOptions{}, nil)
			if err != nil || len(changes) > 0 {
				t.Fatalf("plan = %s, %v; want no changes and no error", formatChanges(changes), err)
			}
			if tt.wantErr == "" {
				if len(targets) != 1 {
					t.Errorf("repository left out of the plan")
				}
				return
			}
			if len(targets) != 0 {
				t.Errorf("repository planned, want it left out")
			}
			cur, err := p.FetchRepository(context.Background(), "o", "r", repo, nil)
			if err != nil {
				t.Fatal(err)
			}
			if err := archivedCodeScanningError(repo, cur); err == nil || !strings.Contains(err.Error(), tt.wantErr) {
				t.Errorf("err = %v, want %q", err, tt.wantErr)
			}
		})
	}
}
