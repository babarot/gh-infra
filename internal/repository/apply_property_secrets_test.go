package repository

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/babarot/gh-infra/internal/manifest"
)

// Every repository that inherits a secret from a RepositorySet's defaults
// gets the variable's value unchanged, for the repository and for its
// environments, and a second plan has no changes.
func TestApplyPropertiesInheritedSecrets(t *testing.T) {
	const set = `apiVersion: gh-infra/v1
kind: RepositorySet
metadata:
  owner: o
defaults:
  spec:
    secrets:
      - name: INHERITED
        value: "${ENV_INHERITED}"
    environments:
      - name: production
        secrets:
          - name: INHERITED
            value: "${ENV_INHERITED}"
repositories:
  - name: a
  - name: b
  - name: c
`
	path := filepath.Join(t.TempDir(), "set.yaml")
	if err := os.WriteFile(path, []byte(set), 0o644); err != nil {
		t.Fatal(err)
	}
	for _, value := range []string{"plain", "abc$def", "abc${def", "ab${}cd"} {
		t.Run(value, func(t *testing.T) {
			t.Setenv("ENV_INHERITED", value)
			repos, err := manifest.ParsePath(path)
			if err != nil {
				t.Fatal(err)
			}
			if err := manifest.ResolveSecrets(repos); err != nil {
				t.Fatal(err)
			}
			for _, repo := range repos {
				after := checkApplyProperties(t, propEnvState(), repo, false)
				if got := after.Secrets["INHERITED"]; got != value {
					t.Errorf("%s: secret = %q, want %q", repo.Metadata.Name, got, value)
				}
				if got := after.Environments[0].Secrets["INHERITED"]; got != value {
					t.Errorf("%s: production secret = %q, want %q", repo.Metadata.Name, got, value)
				}
			}
		})
	}
}
