package manifest

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func parseSet(t *testing.T, defaults, repositories string) ([]*Repository, error) {
	t.Helper()
	content := "apiVersion: gh-infra/v1\nkind: RepositorySet\nmetadata: {owner: org}\n" +
		"defaults:\n" + defaults + "repositories:\n" + repositories
	path := filepath.Join(t.TempDir(), "set.yaml")
	if err := os.WriteFile(path, []byte(content), 0644); err != nil {
		t.Fatal(err)
	}
	return ParsePath(path)
}

// The defaults of a RepositorySet are checked on their own, so a mistake in
// them is found even where no entry uses the value: every entry overrides it,
// or there are no entries.
func TestRepositorySetDefaults_CheckedOnTheirOwn(t *testing.T) {
	tests := []struct {
		name     string
		defaults string
		entry    string // the field the entry overrides it with
		want     string
	}{
		{"visibility",
			"  spec: {visibility: publik}\n",
			"{visibility: private}",
			`invalid defaults.spec.visibility "publik"`},
		{"nested value",
			"  spec: {merge_strategy: {merge_commit_title: TITLE}}\n",
			"{merge_strategy: {merge_commit_title: PR_TITLE}}",
			"invalid defaults.spec.merge_strategy.merge_commit_title"},
		{"reconcile",
			"  reconcile: {labels: mirror}\n  spec: {}\n",
			"{}",
			"invalid defaults.reconcile.labels"},
		{"duplicate secret",
			"  spec: {secrets: [{name: A, value: x}, {name: A, value: y}]}\n",
			"{secrets: []}",
			"duplicate name \"A\" in defaults.spec.secrets"},
		{"label without color",
			"  spec: {labels: [{name: bug}]}\n",
			"{labels: [{name: bug, color: d73a4a}]}",
			"defaults.spec.labels[0]: color is required"},
		{"autolink",
			"  spec: {autolinks: [{key_prefix: 'JIRA-', url_template: 'https://x/'}]}\n",
			"{autolinks: [{key_prefix: 'JIRA-', url_template: 'https://x/<num>'}]}",
			"defaults.spec.autolinks[0]: url_template"},
		{"ruleset bypass actor",
			"  spec: {rulesets: [{name: main, bypass_actors: [{bypass_mode: always}], rules: {}}]}\n",
			"{rulesets: [{name: main, rules: {}}]}",
			"defaults.spec.rulesets[main].bypass_actors[0] must specify one of"},
		{"actions policy",
			"  spec: {actions_policies: [{name: p, enforcement: active, rules: {restrict_action_events: {allowed_events: [nope]}}}]}\n",
			"{actions_policies: [{name: p, enforcement: disabled, rules: {}}]}",
			"defaults.spec.actions_policies[0] (p): rules.restrict_action_events.allowed_events: unknown event"},
		{"environment wait timer",
			"  spec: {environments: [{name: prod, wait_timer: 99999}]}\n",
			"{environments: [{name: prod, wait_timer: 5}]}",
			"defaults.spec.environments[prod].wait_timer must be between"},
		{"milestone",
			"  spec: {milestones: [{title: v1, state: done}]}\n",
			"{milestones: []}",
			"defaults.spec.milestones[0]: invalid state"},
		{"pages domain",
			"  spec: {pages: {build_type: workflow, cname: 'https://example.com'}}\n",
			"{pages: {cname: docs.example.com}}",
			"defaults.spec.pages.cname"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			for where, entries := range map[string]string{
				"overridden by every entry": "  - name: a\n    spec: " + tt.entry + "\n",
				"no entries":                "  []\n",
			} {
				_, err := parseSet(t, tt.defaults, entries)
				if err == nil || !strings.Contains(err.Error(), tt.want) {
					t.Errorf("%s: expected %q, got %v", where, tt.want, err)
				}
			}
		})
	}
}

// Checks between fields run only on each merged entry: an entry may supply
// what the defaults lack, so the defaults alone would wrongly fail these
// valid manifests.
func TestRepositorySetDefaults_CrossFieldChecksWaitForTheMerge(t *testing.T) {
	tests := []struct {
		name     string
		defaults string
		entry    string
	}{
		{"actions.enabled in the entry",
			"{actions: {allowed_actions: all}}",
			"{actions: {enabled: true}}"},
		{"allowed_actions: selected in the entry",
			"{actions: {enabled: true, selected_actions: {verified_allowed: true}}}",
			"{actions: {allowed_actions: selected}}"},
		{"fork_pr_approval with a private visibility the entry overrides",
			"{visibility: private, actions: {enabled: true, fork_pr_approval: all_external_contributors}}",
			"{visibility: public}"},
		{"fork_pr_workflows with a public visibility the entry overrides",
			"{visibility: public, actions: {enabled: true, fork_pr_workflows: {run_workflows_from_fork_pull_requests: true}}}",
			"{visibility: private}"},
		{"fork_pr_workflows run turned on by the entry",
			"{visibility: private, actions: {enabled: true, fork_pr_workflows: {run_workflows_from_fork_pull_requests: false, send_secrets_and_variables: true}}}",
			"{actions: {fork_pr_workflows: {run_workflows_from_fork_pull_requests: true}}}"},
		{"secret scanning turned on by the entry",
			"{security: {secret_scanning: false, secret_scanning_push_protection: true}}",
			"{security: {secret_scanning: true}}"},
		{"pages source with build_type legacy in the entry",
			"{pages: {source: {branch: main}}}",
			"{pages: {build_type: legacy}}"},
		{"pages build_type legacy with the source in the entry",
			"{pages: {build_type: legacy}}",
			"{pages: {source: {branch: gh-pages}}}"},
		{"prevent_self_review with the reviewers in the entry",
			"{environments: [{name: prod, reviewers: [], prevent_self_review: true}]}",
			"{environments: [{name: prod, reviewers: [{user: alice}]}]}"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			repos, err := parseSet(t, "  spec: "+tt.defaults+"\n", "  - name: a\n    spec: "+tt.entry+"\n")
			if err != nil {
				t.Fatalf("expected the manifest to be valid, got %v", err)
			}
			if len(repos) != 1 {
				t.Fatalf("expected 1 repository, got %d", len(repos))
			}
		})
	}
}
