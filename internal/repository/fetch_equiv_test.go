package repository

import (
	"context"
	"fmt"
	"reflect"
	"strings"
	"testing"

	"github.com/babarot/gh-infra/internal/manifest"
)

// substringRunner answers a gh command with the first response whose key the
// command contains; anything else succeeds with no output.
type substringRunner struct{ rules [][2]string }

func (r substringRunner) Run(_ context.Context, args ...string) ([]byte, error) {
	cmd := strings.Join(args, " ")
	for _, rule := range r.rules {
		if strings.Contains(cmd, rule[0]) {
			return []byte(rule[1]), nil
		}
	}
	return nil, nil
}

func (r substringRunner) RunWithStdin(ctx context.Context, _ []byte, args ...string) ([]byte, error) {
	return r.Run(ctx, args...)
}

func (r substringRunner) RunOnce(ctx context.Context, body []byte, args ...string) ([]byte, error) {
	return r.RunWithStdin(ctx, body, args...)
}

// A repository whose every setting differs from the zero value and from the
// defaults, so a diff that read a group plan did not fetch would differ.
var richRepository = substringRunner{rules: [][2]string{
	{"repo view", `{"description":"d","homepageUrl":"https://h","visibility":"PUBLIC","isArchived":false,
		"repositoryTopics":[{"name":"go"}],"hasIssuesEnabled":true,"hasProjectsEnabled":true,"hasWikiEnabled":true,
		"hasDiscussionsEnabled":true,"mergeCommitAllowed":true,"squashMergeAllowed":true,"rebaseMergeAllowed":true,
		"deleteBranchOnMerge":true,"defaultBranchRef":{"name":"main"}}`},
	{"api graphql", `{"squashMergeCommitTitle":"PR_TITLE","squashMergeCommitMessage":"PR_BODY",
		"mergeCommitTitle":"PR_TITLE","mergeCommitMessage":"PR_BODY","autoMergeAllowed":true,"allowUpdateBranch":true}`},
	{"--jq {has_pull_requests", `{"has_pull_requests":true,"pull_request_creation_policy":"collaborators_only"}`},
	{"immutable-releases", `{"enabled":true}`},
	{"vulnerability-alerts", ``},
	{"automated-security-fixes", `{"enabled":true,"paused":false}`},
	{"private-vulnerability-reporting", `{"enabled":true}`},
	{"security_and_analysis", `{"admin":true,"security_and_analysis":{"secret_scanning":{"status":"enabled"},"secret_scanning_push_protection":{"status":"enabled"}}}`},
	{"branches/main/protection", `{"required_pull_request_reviews":{"required_approving_review_count":2,"dismiss_stale_reviews":true}}`},
	{"branches?protected", "main\n"},
	{"rulesets/1", `{"id":1,"name":"main","target":"branch","enforcement":"active","source_type":"Repository",
		"conditions":{"ref_name":{"include":["~DEFAULT_BRANCH"],"exclude":[]}},"rules":[{"type":"deletion"}],"bypass_actors":[]}`},
	{"/rulesets", `[{"id":1,"name":"main","source_type":"Repository"}]`},
	{"secret list", "S1\n"},
	{"variable list", `[{"name":"V","value":"1"}]`},
	{"label list", `[{"name":"bug","color":"d73a4a","description":"x"}]`},
	{"/autolinks", `[{"id":1,"key_prefix":"A-","url_template":"https://old.example/<num>","is_alphanumeric":false}]`},
	{"/milestones", `[{"number":1,"title":"v1","state":"open","description":"m","due_on":null}]`},
	{"actions/permissions/workflow", `{"default_workflow_permissions":"write","can_approve_pull_request_reviews":true}`},
	{"actions/permissions/selected-actions", `{"github_owned_allowed":true,"verified_allowed":true,"patterns_allowed":["a/*"]}`},
	{"actions/permissions/fork-pr-contributor-approval", `{"approval_policy":"all_external_contributors"}`},
	{"actions/permissions/fork-pr-workflows-private-repos", `{"run_workflows_from_fork_pull_requests":true,"send_write_tokens_to_workflows":false,"send_secrets_and_variables":true,"require_approval_for_fork_pr_workflows":false}`},
	{"actions/permissions", `{"enabled":true,"allowed_actions":"selected","sha_pinning_required":true}`},
}}

// Fetching only what a spec manages must give the same diff and the same
// dependency check result as fetching everything.
func TestFetchRepository_PrunedStateGivesSameDiff(t *testing.T) {
	no, yes := manifest.Ptr(false), manifest.Ptr(true)
	for _, tt := range []struct {
		name string
		spec manifest.RepositorySpec
	}{
		{"description", manifest.RepositorySpec{Description: manifest.Ptr("new")}},
		{"topics", manifest.RepositorySpec{Topics: []string{"cli"}, TopicsSet: true}},
		{"automated security fixes only", manifest.RepositorySpec{Security: &manifest.Security{AutomatedSecurityFixes: no}}},
		{"automated security fixes on", manifest.RepositorySpec{Security: &manifest.Security{AutomatedSecurityFixes: yes}}},
		{"vulnerability alerts", manifest.RepositorySpec{Security: &manifest.Security{VulnerabilityAlerts: no}}},
		{"private vulnerability reporting", manifest.RepositorySpec{Security: &manifest.Security{PrivateVulnerabilityReporting: no}}},
		{"secret scanning", manifest.RepositorySpec{Security: &manifest.Security{SecretScanning: no}}},
		{"push protection on", manifest.RepositorySpec{Security: &manifest.Security{SecretScanningPushProtection: yes}}},
		{"merge commits only", manifest.RepositorySpec{MergeStrategy: &manifest.MergeStrategy{AllowMergeCommit: no}}},
		{"squash title", manifest.RepositorySpec{MergeStrategy: &manifest.MergeStrategy{SquashMergeCommitTitle: manifest.Ptr("COMMIT_OR_PR_TITLE"), SquashMergeCommitMessage: manifest.Ptr("COMMIT_MESSAGES")}}},
		{"auto merge", manifest.RepositorySpec{MergeStrategy: &manifest.MergeStrategy{AllowAutoMerge: no}}},
		{"update branch", manifest.RepositorySpec{MergeStrategy: &manifest.MergeStrategy{AllowUpdateBranch: no}}},
		{"wiki only", manifest.RepositorySpec{Features: &manifest.Features{Wiki: no}}},
		{"pull requests", manifest.RepositorySpec{Features: &manifest.Features{PullRequests: &manifest.PullRequests{Enabled: no}}}},
		{"release immutability", manifest.RepositorySpec{ReleaseImmutability: no}},
		{"label_sync only", manifest.RepositorySpec{LabelSync: manifest.Ptr("mirror")}},
		{"labels", manifest.RepositorySpec{Labels: []manifest.Label{{Name: "bug", Color: "ffffff"}}}},
		{"autolinks", manifest.RepositorySpec{Autolinks: []manifest.Autolink{{KeyPrefix: "A-", URLTemplate: "https://e.com/<num>"}}}},
		{"secrets", manifest.RepositorySpec{Secrets: []manifest.Secret{{Name: "S2", Value: "v"}}}},
		{"variables", manifest.RepositorySpec{Variables: []manifest.Variable{{Name: "V", Value: "2"}}}},
		{"milestones", manifest.RepositorySpec{Milestones: []manifest.Milestone{{Title: "v1", State: manifest.Ptr("closed")}}}},
		{"fork PR workflows", manifest.RepositorySpec{Actions: &manifest.Actions{Enabled: yes, ForkPRWorkflows: &manifest.ForkPRWorkflows{SendSecretsAndVariables: no, RequireApprovalForForkPRWorkflows: yes}}}},
		{"actions", manifest.RepositorySpec{Actions: &manifest.Actions{Enabled: yes, AllowedActions: manifest.Ptr("all")}}},
		{"branch protection", manifest.RepositorySpec{BranchProtection: []manifest.BranchProtection{{Pattern: "main", RequiredReviews: manifest.Ptr(1)}}}},
		{"branch protection []", manifest.RepositorySpec{BranchProtectionSet: true}},
		{"rulesets", manifest.RepositorySpec{Rulesets: []manifest.Ruleset{{Name: "main", Enforcement: manifest.Ptr("evaluate")}}}},
		{"rulesets []", manifest.RepositorySpec{RulesetsSet: true}},
	} {
		t.Run(tt.name, func(t *testing.T) {
			checkPrunedSameDiff(t, tt.spec, &manifest.RepositoryReconcile{
				Labels:           manifest.Ptr(manifest.CollectionReconcileAuthoritative),
				Rulesets:         manifest.Ptr(manifest.CollectionReconcileAuthoritative),
				BranchProtection: manifest.Ptr(manifest.CollectionReconcileAuthoritative),
			})
		})
	}

	// Additive and empty, these collections are not fetched: they plan
	// nothing whatever GitHub has.
	for _, tt := range []struct {
		name string
		spec manifest.RepositorySpec
	}{
		{"branch protection [] additive", manifest.RepositorySpec{BranchProtectionSet: true}},
		{"rulesets [] additive", manifest.RepositorySpec{RulesetsSet: true}},
		{"labels [] additive", manifest.RepositorySpec{LabelsSet: true}},
		{"autolinks [] additive", manifest.RepositorySpec{AutolinksSet: true}},
		{"label_sync additive", manifest.RepositorySpec{LabelSync: manifest.Ptr("additive")}},
	} {
		t.Run(tt.name, func(t *testing.T) {
			checkPrunedSameDiff(t, tt.spec, nil)
		})
	}
}

// checkPrunedSameDiff checks that fetching only what the desired repository
// manages gives the same diff and dependency check result as fetching
// everything.
func checkPrunedSameDiff(t *testing.T, spec manifest.RepositorySpec, recon *manifest.RepositoryReconcile) {
	t.Helper()
	ctx := context.Background()
	p := NewProcessor(richRepository, nil)
	full, err := p.FetchRepository(ctx, "o", "r", nil, nil)
	if err != nil {
		t.Fatal(err)
	}
	desired := &manifest.Repository{Metadata: manifest.RepositoryMetadata{Owner: "o", Name: "r"}, Spec: spec, Reconcile: recon}
	pruned, err := p.FetchRepository(ctx, "o", "r", desired, nil)
	if err != nil {
		t.Fatal(err)
	}
	fullDiff, prunedDiff := Diff(ctx, desired, full), Diff(ctx, desired, pruned)
	if !reflect.DeepEqual(fullDiff, prunedDiff) {
		t.Errorf("diff differs\nfull:   %+v\npruned: %+v", fullDiff, prunedDiff)
	}
	fullErr, prunedErr := ValidateDependencies(desired, full), ValidateDependencies(desired, pruned)
	if fmt.Sprint(fullErr) != fmt.Sprint(prunedErr) {
		t.Errorf("ValidateDependencies differs: full %v, pruned %v", fullErr, prunedErr)
	}
}
