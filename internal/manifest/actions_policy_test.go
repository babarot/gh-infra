package manifest

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func parseSpecYAML(t *testing.T, doc string) ([]*Repository, error) {
	t.Helper()
	path := filepath.Join(t.TempDir(), "m.yaml")
	if err := os.WriteFile(path, []byte(doc), 0o644); err != nil {
		t.Fatal(err)
	}
	return ParsePath(path)
}

func TestActionsPolicy_Parse(t *testing.T) {
	repos, err := parseEnvironmentsYAML(t, `  actions_policies:
    - name: all
      enforcement: active
    - name: events
      enforcement: evaluate
      workflow_path:
        include: [".github/workflows/*.yml"]
        exclude: []
      rules:
        restrict_action_events:
          allowed_events: [push, pull_request]
`)
	if err != nil {
		t.Fatal(err)
	}
	spec := repos[0].Spec
	if !spec.ManagesActionsPolicies() || !spec.ActionsPoliciesSet || len(spec.ActionsPolicies) != 2 {
		t.Fatalf("spec = %+v", spec.ActionsPolicies)
	}
	all, events := spec.ActionsPolicies[0], spec.ActionsPolicies[1]
	if all.WorkflowPath != nil || all.Rules.RestrictActionEvents != nil {
		t.Errorf("all = %+v", all)
	}
	if events.Enforcement != "evaluate" || events.WorkflowPath == nil || len(events.WorkflowPath.Include) != 1 {
		t.Errorf("events = %+v", events)
	}
	// [] is declared, not left out: it clears the exclude patterns.
	if events.WorkflowPath.Exclude == nil || len(events.WorkflowPath.Exclude) != 0 {
		t.Errorf("exclude = %#v, want an empty list", events.WorkflowPath.Exclude)
	}
	if got := events.Rules.RestrictActionEvents.AllowedEvents; len(got) != 2 || got[0] != "push" {
		t.Errorf("allowed_events = %v", got)
	}
}

func TestActionsPolicy_NullAndUnknown(t *testing.T) {
	if _, err := parseEnvironmentsYAML(t, "  actions_policies:\n"); err == nil || !strings.Contains(err.Error(), "actions_policies must be a sequence") {
		t.Errorf("null: err = %v", err)
	}
	// A rule gh-infra does not model is refused, not ignored: it would be
	// left out of the plan and of what apply sends.
	_, err := parseEnvironmentsYAML(t, `  actions_policies:
    - name: p
      enforcement: active
      rules:
        restrict_something_else:
          enabled: true
`)
	if err == nil {
		t.Error("an unknown rule type was accepted")
	}
}

func TestActionsPolicy_Validate(t *testing.T) {
	for _, tt := range []struct {
		name string
		spec string
		want string // "" is valid
	}{
		{name: "valid", spec: "      enforcement: active\n      rules:\n        restrict_action_events:\n          allowed_events: [push]\n"},
		// The API reads this rule but rejects it in a write: refuse it, not apply it.
		{name: "lockfile", spec: "      enforcement: active\n      rules:\n        require_lockfile: true\n", want: "require_lockfile"},
		{name: "all workflows", spec: "      enforcement: active\n      workflow_path:\n        include: [\"~ALL\"]\n"},
		{name: "no enforcement", spec: "      rules:\n        restrict_action_events:\n          allowed_events: [push]\n", want: "enforcement is required"},
		{name: "bad enforcement", spec: "      enforcement: on\n", want: `invalid enforcement "on"`},
		{name: "empty workflow_path", spec: "      enforcement: active\n      workflow_path: {}\n", want: "workflow_path needs at least one"},
		{name: "~ALL with others", spec: "      enforcement: active\n      workflow_path:\n        include: [\"~ALL\", a.yml]\n", want: "must be the only pattern"},
		{name: "~ALL excluded", spec: "      enforcement: active\n      workflow_path:\n        include: [a.yml]\n        exclude: [\"~ALL\"]\n", want: "cannot be ~ALL"},
		{name: "empty pattern", spec: "      enforcement: active\n      workflow_path:\n        include: [\"\"]\n", want: "must not be empty"},
		{name: "event twice", spec: "      enforcement: active\n      rules:\n        restrict_action_events:\n          allowed_events: [push, push]\n", want: "twice"},
		{name: "actors", spec: "      enforcement: active\n      rules:\n        restrict_actions_actors:\n          allowed_actors:\n            - user: alice\n            - role: write\n            - automation: id:5\n            - {type: Bot, id: 3}\n"},
		{name: "actor with no key", spec: "      enforcement: active\n      rules:\n        restrict_actions_actors:\n          allowed_actors:\n            - {}\n", want: "must specify one of"},
		{name: "actor with two keys", spec: "      enforcement: active\n      rules:\n        restrict_actions_actors:\n          allowed_actors:\n            - {user: a, team: b}\n", want: "exactly one"},
		{name: "automation by name", spec: "      enforcement: active\n      rules:\n        restrict_actions_actors:\n          allowed_actors:\n            - automation: renovate\n", want: "id:<number>"},
		{name: "type without id", spec: "      enforcement: active\n      rules:\n        restrict_actions_actors:\n          allowed_actors:\n            - {type: Bot}\n", want: "go together"},
		{name: "role that is not built in", spec: "      enforcement: active\n      rules:\n        restrict_actions_actors:\n          allowed_actors:\n            - role: root\n", want: "invalid role"},
		{name: "type the API does not have", spec: "      enforcement: active\n      rules:\n        restrict_actions_actors:\n          allowed_actors:\n            - {type: Foo, id: 3}\n", want: "invalid type"},
		{name: "actors key with no value", spec: "      enforcement: active\n      rules:\n        restrict_actions_actors:\n          allowed_actors:\n", want: "allowed_actors is empty"},
		{name: "events key with no value", spec: "      enforcement: active\n      rules:\n        restrict_action_events:\n          allowed_events:\n", want: "allowed_events is empty"},
		{name: "explicit empty lists", spec: "      enforcement: active\n      rules:\n        restrict_actions_actors:\n          allowed_actors: []\n        restrict_action_events:\n          allowed_events: []\n"},
		{name: "empty event", spec: "      enforcement: active\n      rules:\n        restrict_action_events:\n          allowed_events: [\"\"]\n", want: "empty event"},
		{name: "unknown event", spec: "      enforcement: active\n      rules:\n        restrict_action_events:\n          allowed_events: [push, pull_requests]\n", want: `unknown event "pull_requests"`},
	} {
		t.Run(tt.name, func(t *testing.T) {
			_, err := parseEnvironmentsYAML(t, "  actions_policies:\n    - name: p\n"+tt.spec)
			switch {
			case tt.want == "" && err != nil:
				t.Fatalf("err = %v", err)
			case tt.want != "" && (err == nil || !strings.Contains(err.Error(), tt.want)):
				t.Fatalf("err = %v, want one containing %q", err, tt.want)
			}
		})
	}
	// A name is the key: two policies cannot share one.
	_, err := parseEnvironmentsYAML(t, "  actions_policies:\n    - name: p\n      enforcement: active\n    - name: p\n      enforcement: disabled\n")
	if err == nil {
		t.Error("two policies of one name were accepted")
	}
}

func TestActionsPolicy_RepositorySetMerge(t *testing.T) {
	repos, err := parseSpecYAML(t, `
apiVersion: v1
kind: RepositorySet
metadata:
  owner: org
defaults:
  spec:
    actions_policies:
      - name: lock
        enforcement: active
        rules:
          restrict_action_events:
            allowed_events: [push]
repositories:
  - name: inherits
  - name: overrides
    spec:
      actions_policies:
        - name: lock
          enforcement: evaluate
        - name: extra
          enforcement: active
          rules:
            restrict_action_events:
              allowed_events: [push]
  - name: none
    spec:
      actions_policies: []
`)
	if err != nil {
		t.Fatal(err)
	}
	if got := repos[0].Spec.ActionsPolicies; len(got) != 1 || got[0].Enforcement != "active" {
		t.Errorf("inherits = %+v", got)
	}
	got := repos[1].Spec.ActionsPolicies
	if len(got) != 2 || got[0].Name != "lock" || got[0].Enforcement != "evaluate" || got[1].Name != "extra" {
		t.Errorf("overrides = %+v", got)
	}
	if !repos[2].Spec.ActionsPoliciesSet || len(repos[2].Spec.ActionsPolicies) != 0 {
		t.Errorf("none = %+v, want [] declared", repos[2].Spec.ActionsPolicies)
	}
}

func TestActionsPolicy_ReconcileMode(t *testing.T) {
	if got := ActionsPoliciesReconcileMode(nil); got != CollectionReconcileAdditive {
		t.Errorf("default = %q", got)
	}
	auth := CollectionReconcileAuthoritative
	if got := ActionsPoliciesReconcileMode(&RepositoryReconcile{ActionsPolicies: &auth}); got != CollectionReconcileAuthoritative {
		t.Errorf("authoritative = %q", got)
	}
	repos, err := parseSpecYAML(t, `
apiVersion: v1
kind: Repository
metadata:
  owner: org
  name: r
reconcile:
  actions_policies: sometimes
spec:
  description: x
`)
	if err == nil {
		t.Errorf("an unknown reconcile mode was accepted: %+v", repos)
	}
}
