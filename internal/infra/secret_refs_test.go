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
