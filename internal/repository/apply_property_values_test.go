package repository

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/babarot/gh-infra/internal/manifest"
)

// Values GitHub stores in another form than the manifest writes them in, and
// pull requests an entry disables, are settled by one apply.
func TestApplyPropertiesStoredForms(t *testing.T) {
	const spec = `
      topics: [Go, CLI, go]
      labels:
        - {name: with-hash, color: "#D73A4a"}
      variables:
        - {name: lower, value: v}
      secrets:
        - {name: token, value: secret}
      environments:
        - name: production
          variables:
            - {name: region, value: v}
          secrets:
            - {name: deploy, value: secret}
      features:
        pull_requests: false
`
	const set = `apiVersion: gh-infra/v1
kind: RepositorySet
metadata:
  owner: o
defaults:
  spec:
    features:
      pull_requests: {creation: collaborators_only}
repositories:
  - name: r
    spec:` + spec
	path := filepath.Join(t.TempDir(), "set.yaml")
	if err := os.WriteFile(path, []byte(set), 0o644); err != nil {
		t.Fatal(err)
	}
	stored := func(s *fakeState) {
		s.Repo.Topics = []string{"go", "cli"}
		s.Labels = append(s.Labels, fakeLabel{Name: "with-hash", Color: "D73A4a"})
		s.Variables = map[string]string{"LOWER": "v"}
		s.Secrets = map[string]string{"TOKEN": "secret"}
		s.Environments[0].Variables = map[string]string{"REGION": "v"}
		s.Environments[0].Secrets = map[string]string{"DEPLOY": "secret"}
		s.Repo.HasPullRequests = false
	}
	for _, tt := range []struct {
		name   string
		state  func(*fakeState)
		noPlan bool
	}{
		{"new", func(*fakeState) {}, false},
		{"stored already", stored, true},
	} {
		t.Run(tt.name, func(t *testing.T) {
			repos, err := manifest.ParsePath(path)
			if err != nil {
				t.Fatal(err)
			}
			s := propEnvState()
			tt.state(&s)
			after := checkApplyProperties(t, s, repos[0], tt.noPlan)
			if got := after.Variables["LOWER"]; got != "v" {
				t.Errorf("variables = %v", after.Variables)
			}
			if got := after.Repo.PullRequestCreationPolicy; got != s.Repo.PullRequestCreationPolicy {
				t.Errorf("creation policy = %q, want %q left as it is", got, s.Repo.PullRequestCreationPolicy)
			}
		})
	}
}
