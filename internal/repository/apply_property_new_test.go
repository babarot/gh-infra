package repository

import (
	"context"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/babarot/gh-infra/internal/manifest"
)

// A repository that does not exist yet: every planned change applies, and the
// next plan shows only what CreateNotes leaves to it (branch protection).
func TestApplyPropertiesNewRepository(t *testing.T) {
	ptr := manifest.Ptr[string]
	bptr := manifest.Ptr[bool]
	iptr := manifest.Ptr[int]
	authoritative := manifest.Ptr(manifest.CollectionReconcileAuthoritative)
	orgLabels := []fakeLabel{{Name: "triage", Color: "000000", Description: "org default"}}

	for _, tt := range []struct {
		name          string
		spec          manifest.RepositorySpec
		recon         *manifest.RepositoryReconcile
		defaultLabels []fakeLabel
		// labelsAfter is how many label commands come before GitHub makes
		// the default labels; unknownLabelReads, how many label reads after
		// the create answer 404.
		labelsAfter, unknownLabelReads int
		// noSecretScanning: the owner lacks GitHub Secret Protection;
		// noCodeScanning, GitHub Code Security.
		noSecretScanning, noCodeScanning bool
		// plan is the owner's GitHub plan, "" for Free.
		plan string
		// waits: the spec has something only a branch makes possible, which
		// the plan leaves out until there is one.
		waits bool
	}{
		{name: "settings only", spec: manifest.RepositorySpec{
			Visibility: ptr("private"), Description: ptr("new"), Topics: []string{"go", "cli"},
			Features: &manifest.Features{Wiki: bptr(false), Discussions: bptr(true), PullRequests: &manifest.PullRequests{Enabled: bptr(false)}},
		}},
		{name: "labels next to the defaults", spec: manifest.RepositorySpec{Labels: []manifest.Label{
			{Name: "bug", Color: "ff0000"},                                    // a default: updated, description kept
			{Name: "Documentation", Color: "0075ca", Description: ptr("")},    // a default in another case: renamed, description cleared
			{Name: "feature", Color: "00ff00", Description: ptr("new thing")}, // not a default: created
		}}},
		{name: "labels authoritative", recon: &manifest.RepositoryReconcile{Labels: authoritative},
			spec: manifest.RepositorySpec{Labels: []manifest.Label{{Name: "bug", Color: "ff0000"}, {Name: "Documentation", Color: "0075ca"}}}},
		// No label is created first, so the reads of the deletion are the
		// first label commands, before GitHub has made the defaults and
		// while it does not know the repository.
		{name: "no labels, authoritative, defaults made late", recon: &manifest.RepositoryReconcile{Labels: authoritative},
			spec: manifest.RepositorySpec{LabelsSet: true}, labelsAfter: 5, unknownLabelReads: 2},
		// A declared label created before GitHub makes the defaults: GitHub
		// makes none, and there is nothing to delete.
		{name: "labels authoritative, declared label before the defaults", recon: &manifest.RepositoryReconcile{Labels: authoritative},
			spec: manifest.RepositorySpec{Labels: []manifest.Label{{Name: "feature", Color: "00ff00"}}}, labelsAfter: 3},
		{name: "an organization's default labels, authoritative", defaultLabels: orgLabels, recon: &manifest.RepositoryReconcile{Labels: authoritative},
			spec: manifest.RepositorySpec{Labels: []manifest.Label{{Name: "bug", Color: "d73a4a"}}}},
		{name: "an organization without default labels, authoritative", defaultLabels: []fakeLabel{}, recon: &manifest.RepositoryReconcile{Labels: authoritative},
			spec: manifest.RepositorySpec{Labels: []manifest.Label{{Name: "bug", Color: "d73a4a"}}}},
		{name: "default labels that start with a hyphen, authoritative", recon: &manifest.RepositoryReconcile{Labels: authoritative},
			defaultLabels: []fakeLabel{{Name: "--help", Color: "000000"}, {Name: "-foo", Color: "000000"}, {Name: "-bar", Color: "000000"}},
			spec:          manifest.RepositorySpec{Labels: []manifest.Label{{Name: "-foo", Color: "ff0000"}}}},
		{name: "an organization's default labels", defaultLabels: orgLabels,
			spec: manifest.RepositorySpec{Labels: []manifest.Label{{Name: "triage", Color: "111111"}, {Name: "bug", Color: "d73a4a"}}}},
		{name: "milestones", spec: manifest.RepositorySpec{
			Features:   &manifest.Features{Issues: bptr(false)},
			Milestones: []manifest.Milestone{{Title: "v1"}, {Title: "v2", Description: ptr("second"), DueOn: ptr("2026-12-31")}},
		}},
		{name: "secrets and variables", spec: manifest.RepositorySpec{
			Secrets:   []manifest.Secret{{Name: "TOKEN", Value: "s3cret"}, {Name: "KEY", Value: "key\n"}},
			Variables: []manifest.Variable{{Name: "ENV", Value: "dev"}},
		}},
		{name: "rulesets", spec: manifest.RepositorySpec{Rulesets: []manifest.Ruleset{{
			Name: "protect-main", Enforcement: ptr("active"),
			BypassActors: []manifest.RulesetBypassActor{{Role: "admin", BypassMode: "always"}}, BypassActorsSet: true,
			Rules: manifest.RulesetRules{
				Deletion:    bptr(true),
				PullRequest: &manifest.RulesetPullRequest{RequiredApprovingReviewCount: iptr(1)},
				RequiredStatusChecks: &manifest.RulesetStatusChecks{
					Contexts: []manifest.RulesetStatusCheck{{Context: "ci", App: "ci"}},
				},
			},
		}}}},
		{name: "actions policies", spec: manifest.RepositorySpec{ActionsPolicies: []manifest.ActionsPolicy{
			{Name: "lock", Enforcement: "active"},
			{Name: "events", Enforcement: "evaluate",
				WorkflowPath: &manifest.ActionsPolicyWorkflowPath{Include: []string{".github/workflows/*.yml"}},
				Rules:        manifest.ActionsPolicyRules{RestrictActionEvents: &manifest.ActionsPolicyEvents{AllowedEvents: []string{"push"}}}},
		}}},
		{name: "branch protection waits for a branch",
			spec:  manifest.RepositorySpec{BranchProtection: []manifest.BranchProtection{{Pattern: "main", RequiredReviews: iptr(1)}}},
			waits: true},
		{name: "every setting the create sends in one PATCH", spec: manifest.RepositorySpec{
			Homepage: ptr("https://example.com"),
			Features: &manifest.Features{Projects: bptr(false), Discussions: bptr(true), PullRequests: &manifest.PullRequests{
				Enabled: bptr(true), Creation: ptr(manifest.PullRequestCreationCollaboratorsOnly),
			}},
			MergeStrategy: &manifest.MergeStrategy{
				AllowMergeCommit: bptr(true), AllowSquashMerge: bptr(true), AllowRebaseMerge: bptr(false),
				AllowAutoMerge: bptr(true), AllowUpdateBranch: bptr(true), AutoDeleteHeadBranches: bptr(true),
				MergeCommitTitle: ptr("PR_TITLE"), MergeCommitMessage: ptr("BLANK"),
				SquashMergeCommitTitle: ptr("PR_TITLE"), SquashMergeCommitMessage: ptr("PR_BODY"),
			},
		}},
		// The half left out is GitHub's default, which it goes with.
		{name: "one half of a commit message pair", spec: manifest.RepositorySpec{
			MergeStrategy: &manifest.MergeStrategy{SquashMergeCommitTitle: ptr("PR_TITLE")},
		}},
		// As import writes a repository that has a method off.
		{name: "a merge method off, with the default title and message", spec: manifest.RepositorySpec{
			MergeStrategy: &manifest.MergeStrategy{
				AllowMergeCommit: bptr(false), MergeCommitTitle: ptr("MERGE_MESSAGE"), MergeCommitMessage: ptr("PR_TITLE"),
			},
		}},
		// The method left out is on in a new repository.
		{name: "two merge methods off", spec: manifest.RepositorySpec{
			MergeStrategy: &manifest.MergeStrategy{AllowMergeCommit: bptr(false), AllowSquashMerge: bptr(false)},
		}},
		{name: "Dependabot security updates with alerts", spec: manifest.RepositorySpec{
			Security: &manifest.Security{VulnerabilityAlerts: bptr(true), AutomatedSecurityFixes: bptr(true)},
		}},
		{name: "pages from a branch waits for it", spec: manifest.RepositorySpec{
			Visibility: ptr("public"),
			Pages:      &manifest.Pages{BuildType: ptr("legacy"), Source: &manifest.PagesSource{Branch: "main"}},
		}, waits: true},
		{name: "pages of a private repository wait where the owner's plan allows them", plan: "pro", spec: manifest.RepositorySpec{
			Visibility: ptr("private"),
			Pages:      &manifest.Pages{BuildType: ptr("workflow")},
		}, waits: true},
		// Push protection requires secret scanning: the create enables
		// scanning first.
		{name: "secret scanning", spec: manifest.RepositorySpec{
			Visibility: ptr("public"),
			Security:   &manifest.Security{SecretScanning: bptr(true), SecretScanningPushProtection: bptr(true)},
		}},
		// A new repository has both off, so nothing is sent: where GitHub
		// does not offer them, it refuses even a disable.
		{name: "secret scanning off where GitHub does not offer it", noSecretScanning: true, spec: manifest.RepositorySpec{
			Visibility: ptr("private"),
			Security:   &manifest.Security{SecretScanning: bptr(false), SecretScanningPushProtection: bptr(false)},
		}},
		// A new public repository has both on, so turning them off is sent.
		{name: "secret scanning off on a public repository", spec: manifest.RepositorySpec{
			Visibility: ptr("public"),
			Security:   &manifest.Security{SecretScanning: bptr(false), SecretScanningPushProtection: bptr(false)},
		}},
		{name: "push protection off on a public repository", spec: manifest.RepositorySpec{
			Visibility: ptr("public"),
			Security:   &manifest.Security{SecretScanningPushProtection: bptr(false)},
		}},
		// A new repository has Actions enabled, which default setup needs,
		// and default setup off: on one that is not public a disable is not
		// sent, as GitHub refuses it where it does not offer code scanning.
		{name: "code scanning default setup", spec: manifest.RepositorySpec{
			Visibility: ptr("public"),
			Security:   &manifest.Security{CodeScanningDefaultSetup: bptr(true)},
		}},
		{name: "code scanning default setup off on a public repository", spec: manifest.RepositorySpec{
			Visibility: ptr("public"),
			Security:   &manifest.Security{CodeScanningDefaultSetup: bptr(false)},
		}},
		{name: "code scanning default setup off where GitHub does not offer it", noCodeScanning: true, spec: manifest.RepositorySpec{
			Visibility: ptr("private"),
			Security:   &manifest.Security{CodeScanningDefaultSetup: bptr(false)},
		}},
		{name: "code scanning default setup on a private repository", spec: manifest.RepositorySpec{
			Visibility: ptr("private"),
			Security:   &manifest.Security{CodeScanningDefaultSetup: bptr(true)},
		}},
		// A new private repository has the settings off: the manifest turns
		// some on, and the first has to be set for them to be saved.
		{name: "fork PR workflows", spec: manifest.RepositorySpec{
			Visibility: ptr("private"),
			Actions: &manifest.Actions{Enabled: bptr(true), ForkPRWorkflows: &manifest.ForkPRWorkflows{
				RunWorkflowsFromForkPullRequests: bptr(true), RequireApprovalForForkPRWorkflows: bptr(true),
			}},
		}},
		{name: "fork PR workflows off", spec: manifest.RepositorySpec{
			Visibility: ptr("internal"),
			Actions: &manifest.Actions{Enabled: bptr(true), ForkPRWorkflows: &manifest.ForkPRWorkflows{
				RunWorkflowsFromForkPullRequests: bptr(false), SendWriteTokensToWorkflows: bptr(false),
				SendSecretsAndVariables: bptr(false), RequireApprovalForForkPRWorkflows: bptr(false),
			}},
		}},
		{name: "autolinks", spec: manifest.RepositorySpec{Autolinks: []manifest.Autolink{
			{KeyPrefix: "JIRA-", URLTemplate: "https://jira.example/<num>", IsAlphanumeric: bptr(false)},
		}}},
		{name: "autolinks authoritative", recon: &manifest.RepositoryReconcile{Autolinks: authoritative},
			spec: manifest.RepositorySpec{Autolinks: []manifest.Autolink{{KeyPrefix: "JIRA-", URLTemplate: "https://jira.example/<num>"}}}},
		{name: "archived", spec: manifest.RepositorySpec{
			Archived: bptr(true), Labels: []manifest.Label{{Name: "feature", Color: "00ff00"}},
		}},
	} {
		// unknownWrites: GitHub answers the first writes after the create
		// with 404, which apply retries.
		for _, unknownWrites := range []int{0, 2} {
			name := tt.name
			if unknownWrites > 0 {
				name += " while GitHub does not know the repository yet"
			}
			t.Run(name, func(t *testing.T) {
				ctx := context.Background()
				labels := tt.defaultLabels
				if labels == nil {
					labels = githubDefaultLabels
				}
				fake := newMissingFakeGitHub("o", "r", labels)
				fake.s.Org = propRulesState().Org
				fake.s.Org.Plan = tt.plan
				fake.s.NoSecretScanning = tt.noSecretScanning
				fake.s.NoCodeScanning = tt.noCodeScanning
				fake.unknownWrites = unknownWrites
				fake.defaultLabelsAfter = tt.labelsAfter
				fake.unknownLabelReads = tt.unknownLabelReads
				p := NewProcessor(fake, manifest.NewResolver(fake))
				p.sleep = func(context.Context, time.Duration) error { return nil }
				repo := &manifest.Repository{
					Metadata:  manifest.RepositoryMetadata{Owner: "o", Name: "r"},
					Reconcile: tt.recon,
					Spec:      tt.spec,
				}

				changes, targets, err := p.Plan(ctx, []*manifest.Repository{repo}, PlanOptions{}, nil)
				if err != nil {
					t.Fatal(err)
				}
				if len(changes) == 0 || !isRepositoryCreate(changes[0]) {
					t.Fatalf("plan = %s, want the create first", formatChanges(changes))
				}
				// An archive goes last, after everything else of the run.
				var others, archives []Change
				for _, c := range changes {
					if IsArchive(c) {
						archives = append(archives, c)
					} else {
						others = append(others, c)
					}
				}
				results := append(p.Apply(ctx, others, targets, nil), p.Apply(ctx, archives, targets, nil)...)
				for _, r := range results {
					if r.Err != nil {
						t.Errorf("apply %s %s: %v\nwrites: %s", r.Change.Resource, r.Change.Field, r.Err, strings.Join(fake.writes, "\n  "))
					}
				}

				next, _, err := p.Plan(ctx, []*manifest.Repository{repo}, PlanOptions{}, nil)
				if err != nil {
					t.Fatal(err)
				}
				for _, c := range next {
					t.Errorf("the next plan shows %s %s %s, which the create should have applied", c.Type, c.Resource, c.Field)
				}
				if notes := p.DeferredNotes("O/r"); tt.waits != (len(notes) > 0) {
					t.Errorf("notes of the next plan = %q, want some: %v", notes, tt.waits)
				}
				if tt.waits {
					fake.s.Repo.DefaultBranch, fake.s.Branches = "main", []string{"main"}
					checkApplyProperties(t, fake.state(), repo, false)
				}
				// The create is the only write when nothing follows it.
				if fake.unknownWrites > 0 && len(fake.writes) > 1 {
					t.Errorf("%d writes were not tried while GitHub did not know the repository", fake.unknownWrites)
				}
			})
		}
	}
}

// What GitHub would refuse of a repository to create fails the plan, with the
// words it has for a repository that exists as GitHub makes one, and nothing is
// created.
func TestPlan_NewRepositoryRefused(t *testing.T) {
	ptr := manifest.Ptr[string]
	bptr := manifest.Ptr[bool]
	const alerts = "security.automated_security_fixes: true requires security.vulnerability_alerts to be enabled"
	for _, tt := range []struct {
		name string
		spec manifest.RepositorySpec
		want string
	}{
		// Whether the owner turns the alerts on is not known.
		{"security updates, alerts left out", manifest.RepositorySpec{Security: &manifest.Security{AutomatedSecurityFixes: bptr(true)}}, alerts},
		{"security updates, alerts off", manifest.RepositorySpec{Security: &manifest.Security{AutomatedSecurityFixes: bptr(true), VulnerabilityAlerts: bptr(false)}}, alerts},
		{"a merge pair", manifest.RepositorySpec{MergeStrategy: &manifest.MergeStrategy{MergeCommitTitle: ptr("MERGE_MESSAGE"), MergeCommitMessage: ptr("BLANK")}},
			`merge_strategy.merge_commit: invalid combination title="MERGE_MESSAGE" message="BLANK"`},
		{"a squash pair", manifest.RepositorySpec{MergeStrategy: &manifest.MergeStrategy{SquashMergeCommitTitle: ptr("COMMIT_OR_PR_TITLE"), SquashMergeCommitMessage: ptr("BLANK")}},
			`merge_strategy.squash_merge_commit: invalid combination title="COMMIT_OR_PR_TITLE" message="BLANK"`},
		{"a merge title that does not go with the default message", manifest.RepositorySpec{MergeStrategy: &manifest.MergeStrategy{MergeCommitTitle: ptr("PR_TITLE")}},
			`merge_strategy.merge_commit: invalid combination title="PR_TITLE" message="PR_TITLE"`},
		{"a squash message that does not go with the default title", manifest.RepositorySpec{MergeStrategy: &manifest.MergeStrategy{SquashMergeCommitMessage: ptr("PR_BODY")}},
			`merge_strategy.squash_merge_commit: invalid combination title="COMMIT_OR_PR_TITLE" message="PR_BODY"`},
		{"another title and message of a method that is off", manifest.RepositorySpec{MergeStrategy: &manifest.MergeStrategy{
			AllowMergeCommit: bptr(false), MergeCommitTitle: ptr("PR_TITLE"), MergeCommitMessage: ptr("BLANK"),
		}}, "merge_strategy.merge_commit_title/message cannot be changed while merge_strategy.allow_merge_commit is false"},
		{"another squash title of a method that is off", manifest.RepositorySpec{MergeStrategy: &manifest.MergeStrategy{
			AllowSquashMerge: bptr(false), SquashMergeCommitTitle: ptr("PR_TITLE"),
		}}, "merge_strategy.squash_merge_commit_title/message cannot be changed while merge_strategy.allow_squash_merge is false"},
		{"pages without a build type", manifest.RepositorySpec{Pages: &manifest.Pages{CNAME: ptr("docs.example.com")}},
			"pages: GitHub Pages is not enabled on o/r; set pages.build_type to enable it"},
		{"every merge method off", manifest.RepositorySpec{MergeStrategy: &manifest.MergeStrategy{
			AllowMergeCommit: bptr(false), AllowSquashMerge: bptr(false), AllowRebaseMerge: bptr(false),
		}}, "merge_strategy: allow_merge_commit, allow_squash_merge and allow_rebase_merge cannot all be false"},
		// The owner of the fake is on GitHub Free.
		{"pages of a private repository on GitHub Free", manifest.RepositorySpec{Pages: &manifest.Pages{BuildType: ptr("workflow")}},
			"pages: GitHub's free plan allows Pages only on public repositories"},
	} {
		t.Run(tt.name, func(t *testing.T) {
			ctx := context.Background()
			fake := newMissingFakeGitHub("o", "r", githubDefaultLabels)
			p := NewProcessor(fake, manifest.NewResolver(fake))
			repos := []*manifest.Repository{{Metadata: manifest.RepositoryMetadata{Owner: "o", Name: "r"}, Spec: tt.spec}}

			changes, _, err := p.Plan(ctx, repos, PlanOptions{}, nil)
			if err == nil {
				t.Fatalf("plan = %s, want an error", formatChanges(changes))
			}
			if !strings.Contains(err.Error(), tt.want) {
				t.Errorf("plan error = %v, want %q", err, tt.want)
			}
			if len(fake.writes) > 0 {
				t.Errorf("writes = %q, want none", fake.writes)
			}

			if _, err := fake.RunOnce(ctx, nil, "repo", "create", "o/r", "--private"); err != nil {
				t.Fatal(err)
			}
			if _, _, existing := p.Plan(ctx, repos, PlanOptions{}, nil); existing == nil || existing.Error() != err.Error() {
				t.Errorf("once the repository exists, the plan error = %v, want the same: %v", existing, err)
			}
		})
	}
}

// A setting GitHub answers 200 to and does not save fails the create, and what
// comes after it is not applied: the next plan shows the setting and the rest.
func TestCreateSettingNotSaved(t *testing.T) {
	ctx := context.Background()
	fake := newMissingFakeGitHub("o", "r", nil)
	fake.s.NoAutoMerge = true
	p := NewProcessor(fake, manifest.NewResolver(fake))
	repos := []*manifest.Repository{{
		Metadata: manifest.RepositoryMetadata{Owner: "o", Name: "r"},
		Spec: manifest.RepositorySpec{
			Homepage: manifest.Ptr("https://example.com"), Topics: []string{"go"},
			MergeStrategy: &manifest.MergeStrategy{AllowAutoMerge: manifest.Ptr(true)},
			Labels:        []manifest.Label{{Name: "feature", Color: "00ff00"}},
		},
	}}
	changes, targets, err := p.Plan(ctx, repos, PlanOptions{}, nil)
	if err != nil {
		t.Fatal(err)
	}
	results := p.Apply(ctx, changes, targets, nil)
	if len(results) != 2 {
		t.Fatalf("results = %+v, want the create and the label", results)
	}
	const want = "update o/r settings: applied allow_auto_merge=true but GitHub reports allow_auto_merge=false (setting may not be supported for this repository configuration)"
	if err := results[0].Err; err == nil || err.Error() != want {
		t.Errorf("create: err = %v, want %s", err, want)
	}
	if err := results[1].Err; err == nil || err.Error() != "not applied: a setting of the new repository failed" {
		t.Errorf("label: err = %v, want not applied", err)
	}
	if len(fake.writes) != 2 {
		t.Errorf("writes = %q, want the create and its settings only", fake.writes)
	}

	next, _, err := p.Plan(ctx, repos, PlanOptions{}, nil)
	if err != nil {
		t.Fatal(err)
	}
	var fields []string
	for _, c := range next {
		fields = append(fields, c.Field)
	}
	if want := []string{"topics", "merge_strategy", "feature"}; !slices.Equal(fields, want) {
		t.Errorf("the next plan changes %q, want %q", fields, want)
	}
}

// Whether GitHub offers secret scanning on a repository that is not public
// is known only once it exists: the plan says so, and apply fails where it
// does not.
func TestCreateSecretScanningNotOffered(t *testing.T) {
	ctx := context.Background()
	fake := newMissingFakeGitHub("o", "r", nil)
	fake.s.NoSecretScanning = true
	p := NewProcessor(fake, manifest.NewResolver(fake))
	repo := &manifest.Repository{
		Metadata: manifest.RepositoryMetadata{Owner: "o", Name: "r"},
		Spec:     manifest.RepositorySpec{Security: &manifest.Security{SecretScanning: manifest.Ptr(true)}},
	}
	about := func(n string) bool { return strings.Contains(n, "secret scanning") }
	if notes := CreateNotes(repo); !slices.ContainsFunc(notes, about) {
		t.Errorf("create notes %v do not say that secret scanning may not be offered", notes)
	}

	changes, targets, err := p.Plan(ctx, []*manifest.Repository{repo}, PlanOptions{}, nil)
	if err != nil {
		t.Fatal(err)
	}
	results := p.Apply(ctx, changes, targets, nil)
	if !slices.ContainsFunc(results, func(r ApplyResult) bool { return r.Err != nil && strings.Contains(r.Err.Error(), "secret_scanning") }) {
		t.Errorf("apply results %+v, want secret scanning failed", results)
	}

	// A disable is not sent where GitHub may not offer secret scanning, so
	// an owner's security configuration that turns it on shows in the next
	// plan.
	repo.Spec.Security.SecretScanning = manifest.Ptr(false)
	if notes := CreateNotes(repo); !slices.ContainsFunc(notes, func(n string) bool { return strings.Contains(n, "disabling it is not sent") }) {
		t.Errorf("create notes %v do not say that disabling secret scanning is not sent", notes)
	}

	repo.Spec.Visibility = manifest.Ptr(manifest.VisibilityPublic)
	if notes := CreateNotes(repo); slices.ContainsFunc(notes, about) {
		t.Errorf("create notes %v for a public repository, which has secret scanning", notes)
	}
}

// Whether GitHub offers code scanning on a repository that is not public is
// known only once it exists: the plan says so, and apply fails where it does
// not.
func TestCreateCodeScanningNotOffered(t *testing.T) {
	ctx := context.Background()
	fake := newMissingFakeGitHub("o", "r", nil)
	fake.s.NoCodeScanning = true
	p := NewProcessor(fake, manifest.NewResolver(fake))
	repo := &manifest.Repository{
		Metadata: manifest.RepositoryMetadata{Owner: "o", Name: "r"},
		Spec:     manifest.RepositorySpec{Security: &manifest.Security{CodeScanningDefaultSetup: manifest.Ptr(true)}},
	}
	about := func(n string) bool { return strings.Contains(n, "code scanning") }
	if notes := CreateNotes(repo); !slices.ContainsFunc(notes, about) {
		t.Errorf("create notes %v do not say that code scanning may not be offered", notes)
	}

	changes, targets, err := p.Plan(ctx, []*manifest.Repository{repo}, PlanOptions{}, nil)
	if err != nil {
		t.Fatal(err)
	}
	results := p.Apply(ctx, changes, targets, nil)
	if !slices.ContainsFunc(results, func(r ApplyResult) bool {
		return r.Err != nil && strings.Contains(r.Err.Error(), "code_scanning_default_setup")
	}) {
		t.Errorf("apply results %+v, want code scanning default setup failed", results)
	}

	// A disable is not sent where GitHub may not offer code scanning, so an
	// owner's security configuration that turns it on shows in the next
	// plan.
	repo.Spec.Security.CodeScanningDefaultSetup = manifest.Ptr(false)
	if notes := CreateNotes(repo); !slices.ContainsFunc(notes, func(n string) bool {
		return strings.Contains(n, "code scanning default setup is taken to start off")
	}) {
		t.Errorf("create notes %v do not say that disabling code scanning default setup is not sent", notes)
	}

	repo.Spec.Visibility = manifest.Ptr(manifest.VisibilityPublic)
	if notes := CreateNotes(repo); slices.ContainsFunc(notes, about) {
		t.Errorf("create notes %v for a public repository, which has code scanning", notes)
	}
}
