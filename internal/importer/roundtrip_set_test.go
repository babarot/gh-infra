package importer

import (
	"context"
	"fmt"
	"os"
	"reflect"
	"slices"
	"strings"
	"testing"

	"github.com/babarot/gh-infra/internal/manifest"
	"github.com/babarot/gh-infra/internal/repository"
)

// setSetting is a setting of a RepositorySet with the forms it takes in a
// manifest, for the defaults and the entry alike, and the states GitHub has
// it in.
type setSetting struct {
	name   string
	values []string // YAML under spec; "" leaves the setting out
	github []func(*repository.CurrentState)
	// inexpressible reports whether no entry over these defaults can say
	// what GitHub has. nil: every state can be said.
	inexpressible func(defaults string, github int) bool
}

// setManifest is a set with the entry s before the entry r.
func setManifest(defaults, entry string, authoritative bool) string {
	indent := func(n int, s string) string {
		pad := strings.Repeat(" ", n)
		return pad + strings.ReplaceAll(s, "\n", "\n"+pad) + "\n"
	}
	var b strings.Builder
	b.WriteString("apiVersion: gh-infra/v1\nkind: RepositorySet\nmetadata: {owner: o}\ndefaults:\n")
	if authoritative {
		b.WriteString("  reconcile: {labels: authoritative, rulesets: authoritative, branch_protection: authoritative}\n")
	}
	if defaults == "" {
		b.WriteString("  spec: {}\n")
	} else {
		b.WriteString("  spec:\n" + indent(4, defaults))
	}
	b.WriteString("repositories:\n  - name: s\n    spec:\n      description: other\n  - name: r\n")
	if entry != "" {
		b.WriteString("    spec:\n" + indent(6, entry))
	}
	return b.String()
}

func setSettings() []setSetting {
	type state = repository.CurrentState
	key := func(name, value string) string {
		parent, child, nested := strings.Cut(name, ".")
		if nested {
			return parent + ":\n  " + child + ": " + value
		}
		return name + ": " + value
	}
	toggle := func(name string, set func(*state, bool)) setSetting {
		return setSetting{name: name, values: []string{"", key(name, "true"), key(name, "false")},
			github: []func(*state){func(s *state) { set(s, true) }, func(s *state) { set(s, false) }}}
	}
	text := func(name string, values []string, set func(*state, string)) setSetting {
		out := setSetting{name: name, values: []string{""}}
		for _, v := range values {
			out.values = append(out.values, key(name, fmt.Sprintf("%q", v)))
			out.github = append(out.github, func(s *state) { set(s, v) })
		}
		return out
	}
	bp := func(change func(*repository.CurrentBranchProtection)) func(*state) {
		return func(s *state) {
			c := &repository.CurrentBranchProtection{Pattern: "main"}
			change(c)
			s.BranchProtection = map[string]*repository.CurrentBranchProtection{"main": c}
		}
	}
	// What GitHub answers for the ruleset below: the lists and parameters it
	// leaves out are filled in.
	ruleset := func(change func(*repository.CurrentRuleset)) func(*state) {
		return func(s *state) {
			c := &repository.CurrentRuleset{ID: 1, Name: "main", Target: "branch", Enforcement: "active",
				Conditions: &repository.CurrentRulesetConditions{RefName: &repository.CurrentRulesetRefCondition{Include: []string{"~DEFAULT_BRANCH"}, Exclude: []string{}}},
				Rules: repository.CurrentRulesetRules{Deletion: true, PullRequest: &repository.CurrentRulesetPullRequest{
					RequiredApprovingReviewCount: 1, AllowedMergeMethods: []string{"merge", "squash", "rebase"}}}}
			change(c)
			s.Rulesets = map[string]*repository.CurrentRuleset{"main": c}
		}
	}
	rs := func(enforcement, rules string) string {
		return "rulesets:\n  - name: main\n    enforcement: " + enforcement +
			"\n    conditions: {ref_name: {include: [\"~DEFAULT_BRANCH\"]}}\n    rules: {deletion: true, pull_request: {required_approving_review_count: 1}" + rules + "}"
	}
	labels := func(names ...string) func(*state) {
		return func(s *state) {
			s.Labels = map[string]*repository.CurrentLabel{}
			for _, n := range names {
				s.Labels[n] = &repository.CurrentLabel{Name: n, Color: "aaaaaa"}
			}
		}
	}

	return []setSetting{
		toggle("features.wiki", func(s *state, v bool) { s.Features.Wiki = v }),
		toggle("merge_strategy.allow_rebase_merge", func(s *state, v bool) { s.MergeStrategy.AllowRebaseMerge = v }),
		toggle("archived", func(s *state, v bool) { s.Archived = v }),
		toggle("release_immutability", func(s *state, v bool) { s.ReleaseImmutability = v }),
		toggle("security.vulnerability_alerts", func(s *state, v bool) { s.Security.VulnerabilityAlerts = v }),
		text("description", []string{"x", "y", ""}, func(s *state, v string) { s.Description = v }),
		text("homepage", []string{"https://a.example", ""}, func(s *state, v string) { s.Homepage = v }),
		text("visibility", []string{"public", "private"}, func(s *state, v string) { s.Visibility = v }),
		text("merge_strategy.squash_merge_commit_message", []string{"PR_BODY", "BLANK"}, func(s *state, v string) { s.MergeStrategy.SquashMergeCommitMessage = v }),
		{name: "secret scanning",
			values: []string{"", "security: {secret_scanning: true, secret_scanning_push_protection: true}", "security: {secret_scanning: false, secret_scanning_push_protection: false}"},
			github: []func(*state){
				func(s *state) {
					s.Security.SecretScanning, s.Security.SecretScanningPushProtection = manifest.Ptr(true), manifest.Ptr(true)
				},
				func(s *state) {
					s.Security.SecretScanning, s.Security.SecretScanningPushProtection = manifest.Ptr(true), manifest.Ptr(false)
				},
				func(s *state) {
					s.Security.SecretScanning, s.Security.SecretScanningPushProtection = manifest.Ptr(false), manifest.Ptr(false)
				},
				func(s *state) {}, // not offered
			}},
		{name: "pull requests",
			values: []string{"", "features: {pull_requests: true}", "features: {pull_requests: false}", "features: {pull_requests: {creation: all}}", "features: {pull_requests: {creation: collaborators_only}}"},
			github: []func(*state){
				func(s *state) {},
				func(s *state) { s.Features.PullRequestCreation = manifest.PullRequestCreationCollaboratorsOnly },
				func(s *state) { s.Features.PullRequests = false },
				func(s *state) {
					s.Features.PullRequests, s.Features.PullRequestCreation = false, manifest.PullRequestCreationCollaboratorsOnly
				},
			}},
		{name: "topics", values: []string{"", "topics: []", "topics: [a]", "topics: [b, a]"},
			github: []func(*state){
				func(s *state) { s.Topics = nil },
				func(s *state) { s.Topics = []string{"a"} },
				func(s *state) { s.Topics = []string{"a", "b"} },
			}},
		{name: "actions",
			values: []string{"", "actions: {enabled: true}", "actions: {enabled: false}", "actions: {enabled: false, workflow_permissions: write, can_approve_pull_requests: true}", "actions: {enabled: true, allowed_actions: all, sha_pinning_required: true}",
				"actions: {enabled: true, allowed_actions: selected, selected_actions: {verified_allowed: true, patterns_allowed: [a/b@*]}}",
				"actions: {enabled: true, allowed_actions: selected, selected_actions: {verified_allowed: false, patterns_allowed: []}}"},
			github: []func(*state){
				func(s *state) {},
				func(s *state) { s.Actions = repository.CurrentActions{WorkflowPermissions: "read"} }, // disabled
				func(s *state) {
					s.Actions = repository.CurrentActions{WorkflowPermissions: "read", SHAPinningRequired: true}
				},
				func(s *state) {
					s.Actions.AllowedActions = "selected"
					s.Actions.SelectedActions = &repository.CurrentSelectedActions{VerifiedAllowed: true, PatternsAllowed: []string{"a/b@*"}}
				},
				func(s *state) {
					s.Actions.AllowedActions = "selected"
					s.Actions.SelectedActions = &repository.CurrentSelectedActions{PatternsAllowed: []string{}}
				},
			},
			inexpressible: func(d string, g int) bool { return strings.Contains(d, "selected_actions") && g == 0 }},
		{name: "fork_pr_approval",
			values: []string{"", "visibility: public\nactions: {enabled: true, fork_pr_approval: first_time_contributors}", "visibility: private"},
			github: []func(*state){
				func(s *state) { s.Actions.ForkPRApproval = "first_time_contributors" },
				func(s *state) { s.Actions.ForkPRApproval = "all_external_contributors" },
				func(s *state) { s.Visibility = "private" },
			},
			inexpressible: func(d string, g int) bool { return strings.Contains(d, "fork_pr_approval") && g == 2 }},
		{name: "fork_pr_workflows",
			values: []string{"",
				"visibility: private\nactions:\n  enabled: true\n  fork_pr_workflows: {run_workflows_from_fork_pull_requests: true, send_write_tokens_to_workflows: true, send_secrets_and_variables: false, require_approval_for_fork_pr_workflows: false}",
				"visibility: private\nactions:\n  enabled: true\n  fork_pr_workflows: {run_workflows_from_fork_pull_requests: false, send_write_tokens_to_workflows: false, send_secrets_and_variables: false, require_approval_for_fork_pr_workflows: false}"},
			github: []func(*state){
				func(s *state) {
					s.Visibility, s.Actions.ForkPRWorkflows = "private", &repository.CurrentForkPRWorkflows{}
				},
				func(s *state) {
					s.Visibility, s.Actions.ForkPRWorkflows = "private", &repository.CurrentForkPRWorkflows{RunWorkflowsFromForkPullRequests: true, SendWriteTokensToWorkflows: true}
				},
				func(s *state) {}, // public: GitHub has none
			},
			inexpressible: func(d string, g int) bool { return strings.Contains(d, "fork_pr_workflows") && g == 2 }},
		{name: "pages",
			values: []string{"", "pages: {build_type: workflow}", "pages: {build_type: workflow, cname: a.example.com, https_enforced: true}", "pages: {build_type: legacy, source: {branch: main}}"},
			github: []func(*state){
				func(s *state) {},
				func(s *state) { s.Pages = repository.CurrentPages{Enabled: true, BuildType: "workflow"} },
				func(s *state) {
					s.Pages = repository.CurrentPages{Enabled: true, BuildType: "workflow", CNAME: "a.example.com", HTTPSEnforced: true}
				},
				func(s *state) {
					s.Pages = repository.CurrentPages{Enabled: true, BuildType: "legacy", Source: repository.CurrentPagesSource{Branch: "main", Path: "/"}}
				},
			},
			inexpressible: func(d string, g int) bool { return d != "" && g == 0 }},
		{name: "branch_protection",
			values: []string{"", "branch_protection: []",
				"branch_protection: [{pattern: main, enforce_admins: true}]", "branch_protection: [{pattern: main, enforce_admins: false, allow_deletions: true}]",
				"branch_protection: [{pattern: main, require_status_checks: {strict: true, contexts: [b, a]}}]", "branch_protection: [{pattern: main, required_reviews: 1, dismiss_stale_reviews: true}]"},
			github: []func(*state){
				func(s *state) {},
				bp(func(c *repository.CurrentBranchProtection) { c.EnforceAdmins = true }),
				bp(func(c *repository.CurrentBranchProtection) {
					c.EnforceAdmins, c.RequireStatusChecks = true, &repository.CurrentStatusChecks{Strict: true, Contexts: []string{"a", "b"}}
				}),
				bp(func(c *repository.CurrentBranchProtection) {
					c.PullRequest = &repository.CurrentPullRequestRule{RequiredReviews: 1}
				}),
				bp(func(c *repository.CurrentBranchProtection) {}),
			},
			inexpressible: func(d string, g int) bool {
				return strings.Contains(d, "require_status_checks") && (g == 1 || g == 3 || g == 4) ||
					strings.Contains(d, "required_reviews") && (g == 1 || g == 2 || g == 4)
			}},
		{name: "rulesets",
			values: []string{"", "rulesets: []", rs("active", ""), rs("evaluate", ""), rs("active", ", required_status_checks: false"),
				"rulesets: [{name: main, bypass_actors: [], rules: {pull_request: false}}]"},
			github: []func(*state){
				func(s *state) {},
				ruleset(func(c *repository.CurrentRuleset) {}),
				ruleset(func(c *repository.CurrentRuleset) { c.Enforcement = "evaluate" }),
				ruleset(func(c *repository.CurrentRuleset) { c.Rules.PullRequest = nil }),
				ruleset(func(c *repository.CurrentRuleset) {
					c.BypassActors = []repository.CurrentRulesetBypassActor{{ActorID: 5, ActorType: "RepositoryRole", BypassMode: "always"}}
				}),
				ruleset(func(c *repository.CurrentRuleset) {
					c.Rules.RequiredStatusChecks = &repository.CurrentRulesetStatusChecks{Contexts: []repository.CurrentRulesetStatusCheck{{Context: "ci"}}}
				}),
			}},
		{name: "labels",
			values: []string{"", "labels: []", "labels: [{name: a, color: aaaaaa}]", "labels: [{name: a, color: bbbbbb}, {name: b, color: aaaaaa}]"},
			github: []func(*state){labels(), labels("a"), labels("a", "b"), labels("c")},
			inexpressible: func(d string, g int) bool {
				return strings.Contains(d, "name: a") && g == 3 || strings.Contains(d, "name: b") && g == 1
			}},
		{name: "variables",
			values: []string{"", "variables: []", "variables: [{name: A, value: x}]", "variables: [{name: B, value: x}, {name: A, value: x}]"},
			github: []func(*state){
				func(s *state) { s.Variables = nil },
				func(s *state) { s.Variables = map[string]string{"A": "x"} },
				func(s *state) { s.Variables = map[string]string{"A": "x", "B": "x"} },
				func(s *state) { s.Variables = map[string]string{"A": "y", "B": "x"} },
			},
			inexpressible: func(d string, g int) bool { return strings.Contains(d, "name: B") && g == 1 }},
		{name: "environments",
			values: []string{"", "environments: []", "environments: [{name: e, wait_timer: 5}]", "environments: [{name: e, wait_timer: 0, can_admins_bypass: true, variables: [{name: A, value: x}]}]"},
			github: []func(*state){
				func(s *state) {},
				func(s *state) {
					s.Environments = map[string]*repository.CurrentEnvironment{"e": {Name: "e", WaitTimer: 5, CanAdminsBypass: true, BranchPolicy: "all", Variables: map[string]string{}}}
				},
				func(s *state) {
					s.Environments = map[string]*repository.CurrentEnvironment{"e": {Name: "e", BranchPolicy: "all", Variables: map[string]string{"A": "x"}}}
				},
			}},
		{name: "milestones", values: []string{"", "milestones: []", "milestones: [{title: v1}]", "milestones: [{title: v1, state: closed}]"},
			github: []func(*state){
				func(s *state) { s.Milestones = nil },
				func(s *state) {
					s.Milestones = map[string]*repository.CurrentMilestone{"v1": {Number: 1, Title: "v1", State: "open"}}
				},
			}},
	}
}

// Whatever the defaults, the entry and GitHub hold for a setting, the plan
// shows no change after importing the repository, or import has said what it
// could not write. The manifest can be read, the defaults and the other
// entry are as they were, and a second import writes nothing.
func TestRoundTrip_RepositorySetSettings(t *testing.T) {
	ctx := context.Background()
	resolver := manifest.NewResolver(rtRunner{})
	plan := func(repo *manifest.Repository, current *repository.CurrentState) []string {
		var out []string
		if err := repository.ValidateDependencies(repo, current); err != nil {
			out = append(out, err.Error())
		}
		for _, c := range repository.Diff(ctx, repo, current, repository.DiffOptions{Resolver: resolver.For("o")}) {
			out = append(out, fmt.Sprintf("%s %s %s: %v → %v %v", c.Type, c.Resource, c.Field, c.OldValue, c.NewValue, c.Details))
		}
		return out
	}
	check := func(t *testing.T, st setSetting, di, ei, gi int, authoritative bool) {
		defaults, entry := st.values[di], st.values[ei]
		path := tempManifest(t, setManifest(defaults, entry, authoritative))
		before, err := manifest.ParseAll(path)
		if err != nil {
			t.Skip("no such manifest:", err)
		}
		current := rtState()
		current.Environments = map[string]*repository.CurrentEnvironment{}
		st.github[gi](current)
		planned := plan(before.Repositories[1], current)

		first := importInto(t, path, current)
		data, err := os.ReadFile(path)
		if err != nil {
			t.Fatal(err)
		}
		after, err := manifest.ParseAll(path)
		if err != nil {
			t.Fatalf("the manifest cannot be read after the import: %v\n%s", err, data)
		}
		if !reflect.DeepEqual(before.Repositories[0], after.Repositories[0]) ||
			!reflect.DeepEqual(before.RepositoryDocs[0].DefaultsSpec, after.RepositoryDocs[0].DefaultsSpec) {
			t.Errorf("import changed the defaults or the other entry\n%s", data)
		}

		inexpressible := st.inexpressible != nil && st.inexpressible(defaults, gi)
		left := plan(after.Repositories[1], current)
		switch {
		case !inexpressible && len(left) > 0:
			t.Errorf("the plan after the import shows %v\nimport showed %+v %+v\n%s", left, first.Diffs, first.Warnings, data)
		case len(left) > 0 && len(first.Warnings) == 0:
			t.Errorf("no warning, but the plan after the import shows %v, was %v\n%s", left, planned, data)
		}
		if !inexpressible && len(first.Warnings) > 0 && !strings.HasSuffix(entry, "[]") {
			t.Errorf("unexpected warnings %+v\n%s", first.Warnings, data)
		}

		second := importInto(t, path, current)
		if len(second.Diffs) > 0 {
			t.Errorf("a second import still writes %+v\n%s", second.Diffs, data)
		}
		if !slices.Equal(warnedFields(first), warnedFields(second)) {
			t.Errorf("a second import warns %+v, the first %+v", second.Warnings, first.Warnings)
		}
	}
	for _, st := range setSettings() {
		modes := []bool{false}
		if slices.Contains([]string{"labels", "rulesets", "branch_protection"}, st.name) {
			modes = []bool{false, true} // the settings setManifest makes authoritative
		}
		for di := range st.values {
			for ei := range st.values {
				for gi := range st.github {
					for _, authoritative := range modes {
						t.Run(fmt.Sprintf("%s/defaults %d/entry %d/github %d/authoritative %v", st.name, di, ei, gi, authoritative), func(t *testing.T) {
							t.Parallel()
							check(t, st, di, ei, gi, authoritative)
						})
					}
				}
			}
		}
	}
}

// An entry's ruleset that GitHub no longer has as written is not dropped for
// the defaults' when it declares more than they do, even though plan would
// leave GitHub's as it is for the defaults'.
func TestImportIntoRepositorySet_KeepsWhatTheEntryDeclares(t *testing.T) {
	const content = `apiVersion: gh-infra/v1
kind: RepositorySet
metadata: {owner: o}
defaults:
  spec:
    rulesets: [{name: main, rules: {deletion: true}}]
    actions_policies: [{name: p, enforcement: active}]
repositories:
  - name: r
    spec:
      rulesets:
        - name: main
          enforcement: evaluate
          bypass_actors: [{team: platform, bypass_mode: always}]
          rules: {deletion: true, pull_request: {required_approving_review_count: 2}}
      actions_policies: [{name: p, enforcement: evaluate, rules: {restrict_action_events: {allowed_events: [push]}}}]
`
	for _, unread := range []bool{false, true} {
		t.Run(fmt.Sprintf("bypass actors unread %v", unread), func(t *testing.T) {
			path := tempManifest(t, content)
			current := rtState()
			main := &repository.CurrentRuleset{ID: 1, Name: "main", Target: "branch", Enforcement: "active",
				Rules: repository.CurrentRulesetRules{Deletion: true, PullRequest: &repository.CurrentRulesetPullRequest{RequiredApprovingReviewCount: 2}}}
			if unread {
				main.BypassActorsUnread = true
				current.Unread = map[string]error{"rulesets.main.bypass_actors": fmt.Errorf("not returned")}
			} else {
				main.BypassActors = []repository.CurrentRulesetBypassActor{{ActorID: 11, ActorType: "Team", BypassMode: "always"}}
			}
			current.Rulesets = map[string]*repository.CurrentRuleset{"main": main}
			current.ActionsPolicies = map[string]*repository.CurrentActionsPolicy{"p": {ID: 1, Name: "p", Enforcement: "active",
				HasEventsRule: true, AllowedEvents: []string{"push"}}}

			importInto(t, path, current)
			parsed, err := manifest.ParseAll(path)
			if err != nil {
				t.Fatal(err)
			}
			spec := parsed.Repositories[0].Spec
			r := spec.Rulesets[0]
			if r.Enforcement == nil || *r.Enforcement != "active" || !r.Rules.PullRequestEnabled() ||
				len(r.BypassActors) != 1 || r.BypassActors[0].Team != "platform" {
				t.Errorf("ruleset = %+v, want GitHub's enforcement with the entry's rule and bypass actor", r)
			}
			if p := spec.ActionsPolicies[0]; p.Enforcement != "active" || p.Rules.RestrictActionEvents == nil {
				t.Errorf("Actions policy = %+v, want GitHub's enforcement with the entry's rule", p)
			}
		})
	}
}

// Bypass actors that could not be read are not compared, so import does not
// change what the entry says about them: it neither takes the defaults' in
// place of the entry's [], nor drops an entry's empty list.
func TestImportIntoRepositorySet_UnreadBypassActors(t *testing.T) {
	const full = "{name: main, target: branch, enforcement: active, rules: {non_fast_forward: false, update: false, deletion: true, creation: false, required_linear_history: false, required_signatures: false}"
	for _, tt := range []struct {
		name, defaults, entry string
		want                  int // bypass actors declared after the import; -1: not declared
	}{
		{"the entry drops the defaults", "[{name: main, bypass_actors: [{team: platform, bypass_mode: always}], rules: {deletion: true}}]", "[]", -1},
		{"the entry drops the defaults with an empty list", "[" + full + ", bypass_actors: []}]", "[]", -1},
		{"the entry has an empty list", "[" + full + "}]", "[{name: main, enforcement: evaluate, bypass_actors: [], rules: {deletion: true}}]", 0},
	} {
		t.Run(tt.name, func(t *testing.T) {
			path := tempManifest(t, setManifest("rulesets: "+tt.defaults, "rulesets: "+tt.entry, false))
			current := rtState()
			current.Rulesets = map[string]*repository.CurrentRuleset{"main": {ID: 1, Name: "main", Target: "branch", Enforcement: "active",
				BypassActorsUnread: true, Rules: repository.CurrentRulesetRules{Deletion: true}}}
			current.Unread = map[string]error{"rulesets.main.bypass_actors": fmt.Errorf("not returned")}

			importInto(t, path, current)
			parsed, err := manifest.ParseAll(path)
			if err != nil {
				t.Fatal(err)
			}
			got := -1
			for _, r := range parsed.Repositories[1].Spec.Rulesets {
				if r.HasBypassActors() {
					got = len(r.BypassActors)
				}
			}
			if got != tt.want {
				data, _ := os.ReadFile(path)
				t.Errorf("bypass actors = %d, want %d\n%s", got, tt.want, data)
			}
			if second := importInto(t, path, current); len(second.Diffs) > 0 {
				t.Errorf("a second import still writes %+v", second.Diffs)
			}
		})
	}
}

// What import shows and writes for an entry, one case for each rule.
func TestImportIntoRepositorySet_Shows(t *testing.T) {
	ruleset := func(actors ...repository.CurrentRulesetBypassActor) func(*repository.CurrentState) {
		return func(s *repository.CurrentState) {
			s.Rulesets = map[string]*repository.CurrentRuleset{"main": {ID: 1, Name: "main", Target: "branch", Enforcement: "active",
				BypassActors: actors,
				Conditions:   &repository.CurrentRulesetConditions{RefName: &repository.CurrentRulesetRefCondition{Include: []string{"~DEFAULT_BRANCH"}, Exclude: []string{}}},
				Rules:        repository.CurrentRulesetRules{Deletion: true, NonFastForward: true}}}
		}
	}
	const conditions = "conditions: {ref_name: {include: [\"~DEFAULT_BRANCH\"]}}"
	for _, tt := range []struct {
		name, defaults, entry string
		github                func(*repository.CurrentState)
		diffs                 []string // of the setting
		warns                 string
	}{
		{name: "turned off on GitHub", defaults: "features: {wiki: true}",
			github: func(s *repository.CurrentState) { s.Features.Wiki = false }, diffs: []string{"features.wiki: true → false"}},
		{name: "outdated in the entry", defaults: "features: {wiki: true}", entry: "features: {wiki: false}",
			github: func(s *repository.CurrentState) { s.Features.Wiki = true }, diffs: []string{"features.wiki: false → true"}},
		{name: "repeats the defaults", defaults: "features: {wiki: true}", entry: "features: {wiki: true}",
			github: func(s *repository.CurrentState) { s.Features.Wiki = true }},
		{name: "not managed", github: func(s *repository.CurrentState) { s.Features.Wiki = false }},
		{name: "emptied on GitHub", defaults: "homepage: https://a.example",
			github: func(s *repository.CurrentState) { s.Homepage = "" }, diffs: []string{"homepage: https://a.example → "}},
		{name: "a rule the defaults do not mention", defaults: "rulesets: [{name: main, " + conditions + ", rules: {deletion: true}}]", github: ruleset()},
		{name: "a team by ID", defaults: "rulesets: [{name: main, bypass_actors: [{team: \"id:11\", bypass_mode: always}]}]",
			github: ruleset(repository.CurrentRulesetBypassActor{ActorID: 11, ActorType: "Team", BypassMode: "always"})},
		{name: "an app by ID", defaults: "rulesets: [{name: main, bypass_actors: [{app: \"id:7\", bypass_mode: always}]}]",
			github: ruleset(repository.CurrentRulesetBypassActor{ActorID: 7, ActorType: "Integration", BypassMode: "always"})},
		{name: "[] no longer needed", defaults: "rulesets: [{name: main, rules: {deletion: true}}]", entry: "rulesets: []",
			github: ruleset(), diffs: []string{"rulesets: [] → (defaults)"}},
		{name: "[] still needed", defaults: "rulesets: [{name: main}, {name: other}]", entry: "rulesets: []",
			github: ruleset(), warns: "left as in the manifest"},
		{name: "status checks not required", defaults: "branch_protection: [{pattern: main, require_status_checks: {strict: true, contexts: [ci]}}]",
			github: func(s *repository.CurrentState) {
				s.BranchProtection = map[string]*repository.CurrentBranchProtection{"main": {Pattern: "main"}}
			}, warns: "status checks are not required on GitHub"},
		{name: "ruled out by the defaults", defaults: "actions: {enabled: true, allowed_actions: selected, selected_actions: {verified_allowed: true}}",
			github: func(s *repository.CurrentState) {}, warns: "the manifest would not be valid: actions.selected_actions can only be used"},
	} {
		t.Run(tt.name, func(t *testing.T) {
			path := tempManifest(t, setManifest(tt.defaults, tt.entry, false))
			current := rtState()
			tt.github(current)
			setting, _, _ := strings.Cut(tt.defaults+tt.entry+"features:", ":")

			result := importInto(t, path, current)
			var diffs []string
			for _, d := range result.Diffs {
				if settingOf(d) == setting && (setting != "features" || d.Field == "features.wiki") {
					diffs = append(diffs, fmt.Sprintf("%s: %v → %v", d.Field, d.Old, d.New))
				}
			}
			if !slices.Equal(diffs, tt.diffs) {
				t.Errorf("shows %q, want %q", diffs, tt.diffs)
			}
			warned := slices.ContainsFunc(result.Warnings, func(w RepoWarning) bool {
				return tt.warns != "" && strings.Contains(w.Message, tt.warns)
			})
			if warned != (tt.warns != "") || !warned && len(result.Warnings) > 0 {
				t.Errorf("warnings %+v, want %q", result.Warnings, tt.warns)
			}
		})
	}
}
