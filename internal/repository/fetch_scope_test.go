package repository

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"strings"
	"testing"

	"github.com/babarot/gh-infra/internal/gh"
	"github.com/babarot/gh-infra/internal/manifest"
)

// scopeResponses answers the JSON settings endpoints, which fail on the
// mock's empty default output.
func scopeResponses(visibility string) map[string][]byte {
	return map[string][]byte{
		"api repos/myorg/myrepo/environments --paginate --slurp": []byte(`[{"total_count":0,"environments":[]}]`),
		repoViewKey:                                                                      []byte(`{"visibility":"` + visibility + `"}`),
		mergeSettingsCmd("myorg", "myrepo"):                                              []byte(mergeSettingsJSON),
		pullRequestSettingsCmd("myorg", "myrepo"):                                        []byte(`{}`),
		"api repos/myorg/myrepo/immutable-releases":                                      []byte(`{"enabled": false}`),
		"api repos/myorg/myrepo/automated-security-fixes":                                []byte(`{"enabled": false}`),
		"api repos/myorg/myrepo/private-vulnerability-reporting":                         []byte(`{"enabled": false}`),
		"api repos/myorg/myrepo --jq {admin: .permissions.admin, security_and_analysis}": []byte(`{"admin": true, "security_and_analysis": {"secret_scanning": {"status": "enabled"}, "secret_scanning_push_protection": {"status": "disabled"}}}`),
		"api repos/myorg/myrepo/code-scanning/default-setup":                             []byte(`{"state": "configured"}`),
		"api repos/myorg/myrepo/pages":                                                   []byte(`{"build_type": "legacy", "source": {"branch": "gh-pages", "path": "/"}}`),
		"api repos/myorg/myrepo/branches/gh-pages":                                       []byte(`{"name": "gh-pages"}`),
		// A managed list or Actions setting whose response does not parse
		// is an error, so these answer with what GitHub does for none.
		"label list --repo myorg/myrepo --json name,color,description --limit 1000":  []byte(`[]`),
		"variable list --repo myorg/myrepo --json name,value":                        []byte(`[]`),
		"api repos/myorg/myrepo/autolinks":                                           []byte(`[]`),
		"api repos/myorg/myrepo/milestones?state=all&per_page=100 --paginate":        []byte(`[]`),
		"api repos/myorg/myrepo/rulesets --paginate":                                 []byte(`[]`),
		"api repos/myorg/myrepo/actions/policies?per_page=100&page=1":                []byte(`{"total_count":0,"policies":[]}`),
		"api repos/myorg/myrepo/actions/permissions":                                 []byte(`{"enabled": true, "allowed_actions": "all"}`),
		"api repos/myorg/myrepo/actions/permissions/workflow":                        []byte(`{"default_workflow_permissions": "read"}`),
		"api repos/myorg/myrepo/actions/permissions/fork-pr-contributor-approval":    []byte(`{"approval_policy": "first_time_contributors"}`),
		"api repos/myorg/myrepo/actions/permissions/fork-pr-workflows-private-repos": []byte(`{"run_workflows_from_fork_pull_requests": false}`),
	}
}

// authoritative is the reconcile under which an empty collection deletes
// what GitHub has, so it is fetched.
var authoritative = &manifest.RepositoryReconcile{
	BranchProtection: manifest.Ptr(manifest.CollectionReconcileAuthoritative),
	Labels:           manifest.Ptr(manifest.CollectionReconcileAuthoritative),
	Rulesets:         manifest.Ptr(manifest.CollectionReconcileAuthoritative),
	ActionsPolicies:  manifest.Ptr(manifest.CollectionReconcileAuthoritative),
	Autolinks:        manifest.Ptr(manifest.CollectionReconcileAuthoritative),
}

const repoViewKey = "repo view myorg/myrepo --json description,homepageUrl,visibility,isArchived,repositoryTopics,hasIssuesEnabled,hasProjectsEnabled,hasWikiEnabled,hasDiscussionsEnabled,mergeCommitAllowed,squashMergeAllowed,rebaseMergeAllowed,deleteBranchOnMerge,defaultBranchRef"

// fetchedGroups names the settings groups FetchRepository asked GitHub for.
func fetchedGroups(called [][]string) []string {
	var groups []string
	add := func(g string) {
		if !slices.Contains(groups, g) {
			groups = append(groups, g)
		}
	}
	for _, args := range called {
		c := strings.Join(args, " ")
		switch {
		case strings.HasPrefix(c, "repo view"):
		case strings.Contains(c, "branches?protected"):
			add("branch_protection")
		case strings.Contains(c, "/rulesets"):
			add("rulesets")
		case strings.Contains(c, "/actions/policies"):
			add("actions_policies")
		case strings.HasPrefix(c, "secret list"):
			add("secrets")
		case strings.HasPrefix(c, "variable list"):
			add("variables")
		case strings.Contains(c, "/environments"):
			add("environments")
		case strings.HasPrefix(c, "label list"):
			add("labels")
		case strings.HasSuffix(c, "/autolinks"):
			add("autolinks")
		case strings.Contains(c, "/milestones"):
			add("milestones")
		case strings.Contains(c, "fork-pr-workflows-private-repos"):
			add("fork_pr_workflows")
		case strings.Contains(c, "/actions/permissions"):
			add("actions")
		case strings.HasPrefix(c, "api graphql"):
			add("merge_settings")
		case strings.Contains(c, "has_pull_requests"):
			add("pull_request_settings")
		case strings.Contains(c, "immutable-releases"):
			add("release_immutability")
		case strings.Contains(c, "vulnerability-alerts"):
			add("vulnerability_alerts")
		case strings.Contains(c, "automated-security-fixes"):
			add("automated_security_fixes")
		case strings.Contains(c, "private-vulnerability-reporting"):
			add("private_vulnerability_reporting")
		case strings.Contains(c, "security_and_analysis"):
			add("secret_scanning")
		case strings.HasSuffix(c, "/code-scanning/default-setup"):
			add("code_scanning_default_setup")
		case strings.HasSuffix(c, "/pages"):
			add("pages")
		case strings.Contains(c, "/branches/"):
			add("pages_source_branch")
		default:
			add("unknown: " + c)
		}
	}
	slices.Sort(groups)
	return groups
}

func TestFetchRepository_FetchesOnlyManagedSettings(t *testing.T) {
	yes := manifest.Ptr(true)
	for _, tt := range []struct {
		name string
		spec manifest.RepositorySpec
		want []string
	}{
		{"description only", manifest.RepositorySpec{Description: manifest.Ptr("x")}, nil},
		{"labels", manifest.RepositorySpec{Labels: []manifest.Label{{Name: "bug", Color: "d73a4a"}}}, []string{"labels"}},
		{"empty secrets only opt out", manifest.RepositorySpec{Secrets: []manifest.Secret{}, SecretsSet: true}, nil},
		{"secrets", manifest.RepositorySpec{Secrets: []manifest.Secret{{Name: "S", Value: "v"}}}, []string{"secrets"}},
		{"actions", manifest.RepositorySpec{Actions: &manifest.Actions{Enabled: yes}}, []string{"actions"}},
		{"fork PR workflows", manifest.RepositorySpec{Visibility: manifest.Ptr("private"), Actions: &manifest.Actions{Enabled: yes, ForkPRWorkflows: &manifest.ForkPRWorkflows{SendSecretsAndVariables: yes}}}, []string{"actions", "fork_pr_workflows"}},
		{"merge commits", manifest.RepositorySpec{MergeStrategy: &manifest.MergeStrategy{AllowMergeCommit: yes}}, nil},
		{"auto merge", manifest.RepositorySpec{MergeStrategy: &manifest.MergeStrategy{AllowAutoMerge: yes}}, []string{"merge_settings"}},
		{"update branch", manifest.RepositorySpec{MergeStrategy: &manifest.MergeStrategy{AllowUpdateBranch: yes}}, []string{"merge_settings"}},
		{"pull requests", manifest.RepositorySpec{Features: &manifest.Features{PullRequests: &manifest.PullRequests{Enabled: yes}}}, []string{"pull_request_settings"}},
		{"wiki", manifest.RepositorySpec{Features: &manifest.Features{Wiki: yes}}, nil},
		{"automated security fixes need alerts", manifest.RepositorySpec{Security: &manifest.Security{AutomatedSecurityFixes: yes}},
			[]string{"automated_security_fixes", "vulnerability_alerts"}},
		{"vulnerability alerts", manifest.RepositorySpec{Security: &manifest.Security{VulnerabilityAlerts: yes}}, []string{"vulnerability_alerts"}},
		{"private vulnerability reporting", manifest.RepositorySpec{Security: &manifest.Security{PrivateVulnerabilityReporting: yes}}, []string{"private_vulnerability_reporting"}},
		{"secret scanning", manifest.RepositorySpec{Security: &manifest.Security{SecretScanning: yes}}, []string{"secret_scanning"}},
		{"push protection", manifest.RepositorySpec{Security: &manifest.Security{SecretScanningPushProtection: yes}}, []string{"secret_scanning"}},
		{"code scanning default setup", manifest.RepositorySpec{Security: &manifest.Security{CodeScanningDefaultSetup: yes}}, []string{"code_scanning_default_setup"}},
		{"release immutability", manifest.RepositorySpec{ReleaseImmutability: yes}, []string{"release_immutability"}},
		{"pages", manifest.RepositorySpec{Pages: &manifest.Pages{BuildType: manifest.Ptr("workflow")}}, []string{"pages"}},
		{"pages built from a branch", manifest.RepositorySpec{Pages: &manifest.Pages{
			BuildType: manifest.Ptr("legacy"), Source: &manifest.PagesSource{Branch: "gh-pages"},
		}}, []string{"pages", "pages_source_branch"}},
		{"variables", manifest.RepositorySpec{Variables: []manifest.Variable{{Name: "V", Value: "1"}}}, []string{"variables"}},
		{"milestones", manifest.RepositorySpec{Milestones: []manifest.Milestone{{Title: "v1"}}}, []string{"milestones"}},
		{"environments", manifest.RepositorySpec{Environments: []manifest.Environment{{Name: "production"}}}, []string{"environments"}},
		{"empty environments only opt out", manifest.RepositorySpec{Environments: []manifest.Environment{}, EnvironmentsSet: true}, nil},
		{"label_sync only", manifest.RepositorySpec{LabelSync: manifest.Ptr("mirror")}, []string{"labels"}},
		{"label_sync additive only", manifest.RepositorySpec{LabelSync: manifest.Ptr("additive")}, nil},
		// An empty collection plans nothing unless it is authoritative.
		{"rulesets []", manifest.RepositorySpec{RulesetsSet: true}, nil},
		{"actions policies", manifest.RepositorySpec{ActionsPolicies: []manifest.ActionsPolicy{{Name: "p", Enforcement: "active"}}}, []string{"actions_policies"}},
		{"actions policies []", manifest.RepositorySpec{ActionsPoliciesSet: true}, nil},
		{"branch protection []", manifest.RepositorySpec{BranchProtectionSet: true}, nil},
		{"labels []", manifest.RepositorySpec{LabelsSet: true}, nil},
		{"autolinks", manifest.RepositorySpec{Autolinks: []manifest.Autolink{{KeyPrefix: "A-", URLTemplate: "https://e.com/<num>"}}}, []string{"autolinks"}},
		{"autolinks []", manifest.RepositorySpec{AutolinksSet: true}, nil},
	} {
		t.Run(tt.name, func(t *testing.T) {
			mock := &gh.MockRunner{Responses: scopeResponses("PUBLIC")}
			p := NewProcessor(mock, nil)
			spec := tt.spec
			if _, err := p.FetchRepository(context.Background(), "myorg", "myrepo", &manifest.Repository{Spec: spec}, nil); err != nil {
				t.Fatal(err)
			}
			if got := fetchedGroups(mock.Called); !slices.Equal(got, tt.want) {
				t.Errorf("fetched %v, want %v", got, tt.want)
			}
		})
	}

	for _, tt := range []struct {
		name string
		spec manifest.RepositorySpec
		want []string
	}{
		{"rulesets [] authoritative", manifest.RepositorySpec{RulesetsSet: true}, []string{"rulesets"}},
		{"actions policies [] authoritative", manifest.RepositorySpec{ActionsPoliciesSet: true}, []string{"actions_policies"}},
		{"branch protection [] authoritative", manifest.RepositorySpec{BranchProtectionSet: true}, []string{"branch_protection"}},
		{"labels [] authoritative", manifest.RepositorySpec{LabelsSet: true}, []string{"labels"}},
		{"autolinks [] authoritative", manifest.RepositorySpec{AutolinksSet: true}, []string{"autolinks"}},
	} {
		t.Run(tt.name, func(t *testing.T) {
			mock := &gh.MockRunner{Responses: scopeResponses("PUBLIC")}
			desired := &manifest.Repository{Spec: tt.spec, Reconcile: authoritative}
			if _, err := NewProcessor(mock, nil).FetchRepository(context.Background(), "myorg", "myrepo", desired, nil); err != nil {
				t.Fatal(err)
			}
			if got := fetchedGroups(mock.Called); !slices.Equal(got, tt.want) {
				t.Errorf("fetched %v, want %v", got, tt.want)
			}
		})
	}

	t.Run("import fetches everything", func(t *testing.T) {
		mock := &gh.MockRunner{Responses: scopeResponses("PUBLIC")}
		if _, err := NewProcessor(mock, nil).FetchRepository(context.Background(), "myorg", "myrepo", nil, nil); err != nil {
			t.Fatal(err)
		}
		if got := fetchedGroups(mock.Called); len(got) != 20 {
			t.Errorf("fetched %v, want all 20 groups", got)
		}
	})
}

func forbidden(msg string) error {
	return fmt.Errorf("%w: %s", gh.ErrForbidden, msg)
}

func TestFetchRepository_ForbiddenManagedSettingIsAnError(t *testing.T) {
	secretKey := "secret list --repo myorg/myrepo --json name --jq .[].name"
	rulesetKey := "api repos/myorg/myrepo/rulesets --paginate"
	protectedKey := "api repos/myorg/myrepo/branches?protected=true&per_page=100 --paginate --jq .[].name"
	ruleKey := "api repos/myorg/myrepo/branches/main/protection"
	labelKey := "label list --repo myorg/myrepo --json name,color,description --limit 1000"
	immutableKey := "api repos/myorg/myrepo/immutable-releases"
	autolinkKey := "api repos/myorg/myrepo/autolinks"
	errs := map[string]error{
		secretKey:    forbidden("Resource not accessible by personal access token"),
		rulesetKey:   forbidden("Upgrade to GitHub Pro or make this repository public to enable this feature."),
		ruleKey:      forbidden("Resource not accessible by personal access token"),
		labelKey:     forbidden("Resource not accessible by personal access token"),
		immutableKey: forbidden("Resource not accessible by personal access token"),
		autolinkKey:  forbidden("Resource not accessible by personal access token"),
	}
	responses := scopeResponses("PRIVATE")
	responses[protectedKey] = []byte("main\n")

	for _, tt := range []struct {
		name string
		spec manifest.RepositorySpec
		want string
	}{
		{"secrets", manifest.RepositorySpec{Secrets: []manifest.Secret{{Name: "S", Value: "v"}}}, "cannot read secrets of myorg/myrepo (the token needs the Secrets permission)"},
		{"rulesets on a Free private repository", manifest.RepositorySpec{RulesetsSet: true}, "Upgrade to GitHub Pro"},
		{"branch protection rule", manifest.RepositorySpec{BranchProtectionSet: true}, "cannot read branch protection of myorg/myrepo (the token needs the Administration permission)"},
		{"labels", manifest.RepositorySpec{LabelsSet: true}, "cannot read labels of myorg/myrepo (the token needs the Issues permission)"},
		{"autolinks", manifest.RepositorySpec{AutolinksSet: true}, "cannot read autolinks of myorg/myrepo (the token needs the Administration permission)"},
		{"release immutability", manifest.RepositorySpec{ReleaseImmutability: manifest.Ptr(true)}, "cannot read release immutability of myorg/myrepo (the token needs the Administration permission)"},
	} {
		t.Run(tt.name, func(t *testing.T) {
			mock := &gh.MockRunner{Responses: responses, Errors: errs}
			spec := tt.spec
			_, err := NewProcessor(mock, nil).FetchRepository(context.Background(), "myorg", "myrepo", &manifest.Repository{Spec: spec, Reconcile: authoritative}, nil)
			if err == nil || !strings.Contains(err.Error(), tt.want) {
				t.Errorf("err = %v, want it to contain %q", err, tt.want)
			}
		})
	}

	t.Run("import ignores the same 403s", func(t *testing.T) {
		mock := &gh.MockRunner{Responses: responses, Errors: errs}
		state, err := NewProcessor(mock, nil).FetchRepository(context.Background(), "myorg", "myrepo", nil, nil)
		if err != nil {
			t.Fatal(err)
		}
		if len(state.Secrets) != 0 || len(state.Rulesets) != 0 || len(state.BranchProtection) != 0 {
			t.Errorf("unreadable settings should be empty for import: %+v", state)
		}
	})

	if !errors.Is(forbidden("x"), gh.ErrForbidden) {
		t.Fatal("helper")
	}
}

func TestFetchRepository_ManagedBranchRuleServerErrorIsNotSkipped(t *testing.T) {
	responses := scopeResponses("PUBLIC")
	responses["api repos/myorg/myrepo/branches?protected=true&per_page=100 --paginate --jq .[].name"] = []byte("main\n")
	errs := map[string]error{"api repos/myorg/myrepo/branches/main/protection": errors.New("HTTP 502: Bad Gateway")}

	desired := &manifest.Repository{Spec: manifest.RepositorySpec{BranchProtectionSet: true}, Reconcile: authoritative}
	_, err := NewProcessor(&gh.MockRunner{Responses: responses, Errors: errs}, nil).FetchRepository(context.Background(), "myorg", "myrepo", desired, nil)
	if err == nil || !strings.Contains(err.Error(), "Bad Gateway") {
		t.Errorf("a rule that could not be read must not look unprotected: err = %v", err)
	}

	errs["api repos/myorg/myrepo/branches/main/protection"] = fmt.Errorf("%w: gone", gh.ErrNotFound)
	state, err := NewProcessor(&gh.MockRunner{Responses: responses, Errors: errs}, nil).FetchRepository(context.Background(), "myorg", "myrepo", desired, nil)
	if err != nil || len(state.BranchProtection) != 0 {
		t.Errorf("a rule that is gone is skipped: state %+v, err %v", state, err)
	}
}
