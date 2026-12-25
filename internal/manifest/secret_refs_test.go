package manifest

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// The repositories of a RepositorySet share the slices they inherit from its
// defaults. Each of them gets the variable's value as it is, whatever the
// value holds, and the defaults keep the references.
func TestResolveSecrets_InheritedFromDefaults(t *testing.T) {
	const set = `apiVersion: gh-infra/v1
kind: RepositorySet
metadata:
  owner: org
defaults:
  spec:
    secrets:
      - name: TOKEN
        value: "${ENV_TOKEN}"
    environments:
      - name: production
        secrets:
          - name: TOKEN
            value: "${ENV_TOKEN}"
repositories:
  - name: a
  - name: b
  - name: overrides-environment
    spec:
      environments:
        - name: production
          wait_timer: 10
  - name: adds-secret
    spec:
      secrets:
        - name: OTHER
          value: "${ENV_OTHER}"
`
	path := filepath.Join(t.TempDir(), "set.yaml")
	if err := os.WriteFile(path, []byte(set), 0o644); err != nil {
		t.Fatal(err)
	}
	for _, value := range []string{
		"plain", "abc$def", "abc${def", "ab${}cd", "a$", "$$", "$2b$12$abcdefghijklmnopqrstuv",
		"${ENV_OTHER}", "$ENV_OTHER", "${GH_TOKEN}",
	} {
		t.Run(value, func(t *testing.T) {
			t.Setenv("ENV_TOKEN", value)
			t.Setenv("ENV_OTHER", "other")
			parsed, err := ParseAll(path)
			if err != nil {
				t.Fatal(err)
			}
			if err := ResolveSecrets(parsed.Repositories); err != nil {
				t.Fatalf("ResolveSecrets() error = %v", err)
			}
			for _, repo := range parsed.Repositories {
				if got := repo.Spec.Secrets[0].Value; got != value {
					t.Errorf("%s: TOKEN = %q, want %q", repo.Metadata.Name, got, value)
				}
				if got := repo.Spec.Environments[0].Secrets[0].Value; got != value {
					t.Errorf("%s: production TOKEN = %q, want %q", repo.Metadata.Name, got, value)
				}
			}
			defaults := parsed.RepositoryDocs[0].DefaultsSpec.Spec
			if got := defaults.Secrets[0].Value; got != "${ENV_TOKEN}" {
				t.Errorf("defaults: TOKEN = %q, want the reference", got)
			}
			if got := defaults.Environments[0].Secrets[0].Value; got != "${ENV_TOKEN}" {
				t.Errorf("defaults: production TOKEN = %q, want the reference", got)
			}
		})
	}
}

func secretRepo(value string) []*Repository {
	return []*Repository{{
		Metadata: RepositoryMetadata{Name: "repo", Owner: "org"},
		Spec:     RepositorySpec{Secrets: []Secret{{Name: "S", Value: value}}},
	}}
}

func TestResolveSecrets_References(t *testing.T) {
	t.Setenv("ENV_TOKEN", "to$ken")
	t.Setenv("GH_TOKEN", "should-not-leak")
	const (
		unclosed   = "without its closing }"
		empty      = "has an empty ${}"
		bare       = "has a $ that does not refer to an ENV_ variable"
		disallowed = "references ${GH_TOKEN}: only ${ENV_*} variables are allowed"
	)
	for _, tt := range []struct {
		value, want string
		wantErr     string // what ResolveSecrets and CheckSecretRefs say
	}{
		{value: "${ENV_TOKEN}", want: "to$ken"},
		{value: "$ENV_TOKEN", want: "to$ken"},
		{value: "a-${ENV_TOKEN}-$ENV_TOKEN/b", want: "a-to$ken-to$ken/b"},
		{value: "cost $ 5", want: "cost $ 5"},
		{value: "trailing$", want: "trailing$"},
		{value: "{ENV_TOKEN}", want: "{ENV_TOKEN}"},
		{value: "", want: ""},
		{value: "${ENV_TOKEN", wantErr: unclosed},
		{value: "${ENV_TOKEN ${ENV_TOKEN}", wantErr: unclosed},
		{value: "a${", wantErr: unclosed},
		{value: "a${}b", wantErr: empty},
		{value: "${GH_TOKEN}", wantErr: disallowed},
		{value: "$GH_TOKEN", wantErr: bare},
		{value: "pass$word", wantErr: bare},
		{value: "$1", wantErr: bare},
		{value: "$$", wantErr: bare},
		{value: "${ENV_TOKEN}$x", wantErr: bare},
	} {
		t.Run(tt.value, func(t *testing.T) {
			checked := secretRepo(tt.value)
			checkErr := CheckSecretRefs(checked)
			if got := checked[0].Spec.Secrets[0].Value; got != tt.value {
				t.Errorf("CheckSecretRefs changed the value to %q", got)
			}
			repos := secretRepo(tt.value)
			err := ResolveSecrets(repos)
			got := repos[0].Spec.Secrets[0].Value
			if tt.wantErr == "" {
				if err != nil || checkErr != nil {
					t.Fatalf("ResolveSecrets: %v, CheckSecretRefs: %v, want no error", err, checkErr)
				}
				if got != tt.want {
					t.Errorf("value = %q, want %q", got, tt.want)
				}
				return
			}
			for name, err := range map[string]error{"ResolveSecrets": err, "CheckSecretRefs": checkErr} {
				if err == nil || !strings.Contains(err.Error(), tt.wantErr) {
					t.Errorf("%s: error = %v, want it to contain %q", name, err, tt.wantErr)
					continue
				}
				// The text after a bare $ may be part of a secret.
				for _, leak := range []string{"to$ken", "ken}", "word", "should-not-leak"} {
					if strings.Contains(err.Error(), leak) {
						t.Errorf("%s: error %q shows %q", name, err, leak)
					}
				}
			}
			if got != tt.value {
				t.Errorf("value = %q after an error, want it left as %q", got, tt.value)
			}
		})
	}
}

// Whether the variables are set is for apply to find out.
func TestCheckSecretRefs_IgnoresUnsetVariables(t *testing.T) {
	repos := secretRepo("${ENV_UNSET_VAR_XYZ}")
	if err := CheckSecretRefs(repos); err != nil {
		t.Errorf("CheckSecretRefs() error = %v", err)
	}
	if err := ResolveSecrets(repos); err == nil {
		t.Error("ResolveSecrets() error = nil, want one for the unset variable")
	}
}

func TestCheckSecretRefs_Environments(t *testing.T) {
	repos := []*Repository{{
		Metadata: RepositoryMetadata{Name: "repo", Owner: "org"},
		Spec: RepositorySpec{Environments: []Environment{{
			Name: "production", Secrets: []Secret{{Name: "TOKEN", Value: "${ENV_TOKEN"}},
		}}},
	}}
	err := CheckSecretRefs(repos)
	if err == nil || !strings.Contains(err.Error(), `repo repo: environment "production": secret "TOKEN" has a ${`) {
		t.Errorf("err = %v, want the environment's secret named", err)
	}
}
