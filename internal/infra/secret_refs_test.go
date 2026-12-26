package infra

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// A plan fails for a reference that apply would fail for, but not for a
// variable that is not set: only apply needs the secrets.
func TestPlan_ChecksSecretReferences(t *testing.T) {
	for _, tt := range []struct {
		name, value string
		dryRun      bool
		wantErr     string
	}{
		{"plan, unset variable", "${ENV_UNSET_VAR_XYZ}", true, ""},
		{"apply, unset variable", "${ENV_UNSET_VAR_XYZ}", false, "unset or empty"},
		{"plan, unclosed", "${ENV_TOKEN", true, "without its closing }"},
		{"apply, unclosed", "${ENV_TOKEN", false, "without its closing }"},
		{"plan, not ENV_", "${GH_TOKEN}", true, "only ${ENV_*} variables are allowed"},
	} {
		t.Run(tt.name, func(t *testing.T) {
			path := filepath.Join(t.TempDir(), "repo.yaml")
			content := "apiVersion: gh-infra/v1\nkind: Repository\nmetadata:\n  owner: o\n  name: new\nspec:\n" +
				"  secrets:\n    - name: TOKEN\n      value: \"" + tt.value + "\"\n"
			if err := os.WriteFile(path, []byte(content), 0o644); err != nil {
				t.Fatal(err)
			}
			_, err := Plan(context.Background(), PlanOptions{
				Runner: missingRepoRunner{repo: "o/new"}, Paths: []string{path}, DryRun: tt.dryRun, Output: OutputJSON,
			})
			if tt.wantErr == "" {
				if err != nil {
					t.Fatalf("Plan() error = %v", err)
				}
				return
			}
			if err == nil || !strings.Contains(err.Error(), tt.wantErr) {
				t.Fatalf("Plan() error = %v, want it to contain %q", err, tt.wantErr)
			}
		})
	}
}

// With --repo, plan and apply check and resolve only the references of the
// repository it names: an apply job for one repository does not need the
// secrets of the others.
func TestPlan_ChecksSecretReferencesOfFilteredRepo(t *testing.T) {
	path := filepath.Join(t.TempDir(), "repos.yaml")
	repo := func(name, value string) string {
		return "apiVersion: gh-infra/v1\nkind: Repository\nmetadata:\n  owner: o\n  name: " + name + "\nspec:\n" +
			"  secrets:\n    - name: TOKEN\n      value: \"" + value + "\"\n"
	}
	manifests := strings.Join([]string{
		repo("new", "${ENV_SET_VAR_XYZ}"), repo("unset", "${ENV_UNSET_VAR_XYZ}"), repo("unclosed", "${ENV_TOKEN"),
	}, "---\n")
	if err := os.WriteFile(path, []byte(manifests), 0o644); err != nil {
		t.Fatal(err)
	}
	t.Setenv("ENV_SET_VAR_XYZ", "value")

	for _, tt := range []struct {
		repo                  string
		planErr, applyErr     string
		planValue, applyValue string
	}{
		{"O/New", "", "", "${ENV_SET_VAR_XYZ}", "value"},
		{"o/unset", "", "repo unset: ", "${ENV_UNSET_VAR_XYZ}", ""},
		{"o/unclosed", "repo unclosed: ", "repo unclosed: ", "", ""},
	} {
		for _, dryRun := range []bool{true, false} {
			verb, wantErr, wantValue := "apply", tt.applyErr, tt.applyValue
			if dryRun {
				verb, wantErr, wantValue = "plan", tt.planErr, tt.planValue
			}
			t.Run(verb+" "+tt.repo, func(t *testing.T) {
				result, err := Plan(context.Background(), PlanOptions{
					Runner: missingReposRunner{"o/new", "o/unset", "o/unclosed"}, Paths: []string{path}, FilterRepo: tt.repo, DryRun: dryRun, Output: OutputJSON,
				})
				if wantErr != "" {
					if err == nil || !strings.HasPrefix(err.Error(), wantErr) || strings.Contains(err.Error(), "\n") {
						t.Fatalf("Plan() error = %v, want only one of %q", err, wantErr)
					}
					return
				}
				if err != nil {
					t.Fatalf("Plan() error = %v", err)
				}
				if len(result.TargetRepos) != 1 || result.TargetRepos[0].Spec.Secrets[0].Value != wantValue {
					t.Errorf("targets = %+v, want one with the secret %q", result.TargetRepos, wantValue)
				}
			})
		}
	}
}
