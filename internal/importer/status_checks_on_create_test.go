package importer

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/babarot/gh-infra/internal/manifest"
	"github.com/babarot/gh-infra/internal/repository"
)

// importStatusChecks runs import --into on data for org/test, which has on
// GitHub the ruleset main with a strict check ci, and returns the result and
// the manifest it leaves.
func importStatusChecks(t *testing.T, data string, doNotEnforceOnCreate bool) (RepoResult, string) {
	t.Helper()
	path := filepath.Join(t.TempDir(), "test.yaml")
	if err := os.WriteFile(path, []byte(data), 0o644); err != nil {
		t.Fatal(err)
	}
	parsed, err := manifest.ParseAll(path)
	if err != nil {
		t.Fatal(err)
	}
	ctx := context.Background()
	resolver := manifest.NewResolver(rtRunner{})
	current := &repository.CurrentState{Rulesets: map[string]*repository.CurrentRuleset{"main": {
		Name: "main", Target: "branch", Enforcement: "active",
		Rules: repository.CurrentRulesetRules{RequiredStatusChecks: &repository.CurrentRulesetStatusChecks{
			StrictRequiredStatusChecksPolicy: true,
			DoNotEnforceOnCreate:             doNotEnforceOnCreate,
			Contexts:                         []repository.CurrentRulesetStatusCheck{{Context: "ci"}},
		}},
	}}}
	imported := &manifest.Repository{Spec: manifest.RepositorySpec{
		Rulesets: repository.ToManifest(ctx, current, resolver).Spec.Rulesets,
	}}
	input := DiffInput{
		Repos: parsed.RepositoryDocs, Imported: imported,
		ManifestBytes: map[string][]byte{path: []byte(data)},
		PlanLeaves:    planLeaves(ctx, current, resolver),
	}
	diff := DiffRepository
	if parsed.RepositoryDocs[0].FromSet {
		diff = DiffRepositorySet
	}
	result, err := diff(input)
	if err != nil {
		t.Fatal(err)
	}
	if edited, ok := result.ManifestEdits[path]; ok {
		return result, string(edited)
	}
	return result, data
}

// A manifest that leaves do_not_enforce_on_create out means GitHub's default,
// so import writes it only when GitHub has it on, or the manifest sets it.
func TestDiffRepository_DoNotEnforceOnCreate(t *testing.T) {
	const field = "do_not_enforce_on_create: "
	tests := []struct {
		name     string
		manifest string // the line of the manifest, if any
		github   bool
		want     string // the line import leaves, if any
	}{
		{name: "left out, off on GitHub"},
		{name: "left out, on on GitHub", github: true, want: field + "true"},
		{name: "off, off on GitHub", manifest: field + "false", want: field + "false"},
		{name: "on, off on GitHub", manifest: field + "true", want: field + "false"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			data := `apiVersion: gh-infra/v1
kind: Repository
metadata:
  name: test
  owner: org
spec:
  rulesets:
    - name: main
      target: branch
      enforcement: active
      rules:
        non_fast_forward: false
        deletion: false
        creation: false
        update: false
        required_linear_history: false
        required_signatures: false
        required_status_checks:
          strict_required_status_checks_policy: true
          ` + tt.manifest + `
          contexts:
            - context: ci
`
			result, got := importStatusChecks(t, data, tt.github)
			if changed := len(result.Diffs) > 0; changed != (tt.want != tt.manifest) {
				t.Errorf("diffs = %+v", result.Diffs)
			}
			if tt.want == "" && strings.Contains(got, field) || !strings.Contains(got, tt.want) {
				t.Errorf("want %q in the manifest, got:\n%s", tt.want, got)
			}
		})
	}
}

// An entry that no longer differs from the defaults is dropped, also when the
// defaults leave do_not_enforce_on_create out.
func TestDiffRepositorySet_DoNotEnforceOnCreateLeftOut(t *testing.T) {
	const ruleset = `
        - name: main
          target: branch
          enforcement: active
          rules:
            non_fast_forward: false
            deletion: false
            creation: false
            update: false
            required_linear_history: false
            required_signatures: false
            required_status_checks:
              strict_required_status_checks_policy: STRICT
              contexts:
                - context: ci
`
	data := `apiVersion: gh-infra/v1
kind: RepositorySet
metadata:
  owner: org
defaults:
  spec:
      rulesets:` + strings.Replace(ruleset, "STRICT", "true", 1) + `repositories:
  - name: test
    spec:
      rulesets:` + strings.Replace(ruleset, "STRICT", "false", 1)
	_, got := importStatusChecks(t, data, false)
	if n := strings.Count(got, "- name: main"); n != 1 {
		t.Errorf("want the ruleset in the defaults alone, got:\n%s", got)
	}
}
