package importer

import (
	"strings"
	"testing"

	"github.com/babarot/gh-infra/internal/manifest"
)

func policy(name, enforcement string, actors ...manifest.ActionsPolicyActor) manifest.ActionsPolicy {
	p := manifest.ActionsPolicy{Name: name, Enforcement: enforcement}
	if actors != nil {
		p.Rules.RestrictActionsActors = &manifest.ActionsPolicyActors{AllowedActors: actors}
	}
	return p
}

func TestCompareActionsPolicies(t *testing.T) {
	same := compareActionsPolicies(
		[]manifest.ActionsPolicy{policy("p", "active", manifest.ActionsPolicyActor{User: "a"}, manifest.ActionsPolicyActor{Role: "write"})},
		[]manifest.ActionsPolicy{policy("p", "active", manifest.ActionsPolicyActor{Role: "write"}, manifest.ActionsPolicyActor{User: "a"})})
	if len(same) != 0 {
		t.Errorf("order of actors made a diff: %+v", same)
	}

	diffs := compareActionsPolicies(
		[]manifest.ActionsPolicy{policy("p", "active", manifest.ActionsPolicyActor{User: "a"}), policy("gone", "active")},
		[]manifest.ActionsPolicy{policy("p", "evaluate", manifest.ActionsPolicyActor{User: "b"}), policy("new", "disabled")})
	var fields []string
	for _, d := range diffs {
		fields = append(fields, d.Field)
	}
	got := strings.Join(fields, ",")
	for _, want := range []string{
		"actions_policies.p.enforcement", "actions_policies.p.rules.restrict_actions_actors.allowed_actors",
		"actions_policies.new.enforcement", "actions_policies.gone.settings",
	} {
		if !strings.Contains(got, want) {
			t.Errorf("fields %s lack %s", got, want)
		}
	}
}

func TestMinimalActionsPolicies(t *testing.T) {
	defaults := []manifest.ActionsPolicy{policy("a", "active"), policy("b", "active")}
	imported := []manifest.ActionsPolicy{policy("a", "active"), policy("b", "evaluate"), policy("c", "active")}
	got := minimalOverride(manifest.RepositorySpec{ActionsPolicies: defaults}, manifest.RepositorySpec{}, manifest.RepositorySpec{ActionsPolicies: imported}, itemsOf(manifest.RepositorySpec{ActionsPolicies: imported})).ActionsPolicies
	if len(got) != 2 || got[0].Name != "b" || got[1].Name != "c" {
		t.Errorf("minimal = %+v", got)
	}
}
