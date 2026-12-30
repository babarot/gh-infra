package manifest

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// fileOpts returns ParseOptions with a no-op SourceResolver for tests that
// parse File/FileSet kinds (which require a non-nil Resolver).
func fileOpts() ParseOptions {
	return ParseOptions{Resolver: &SourceResolver{}}
}

func TestParsePath_SingleRepository(t *testing.T) {
	dir := t.TempDir()
	content := `
apiVersion: v1
kind: Repository
metadata:
  name: my-repo
  owner: my-org
spec:
  description: "A test repo"
  visibility: public
  topics:
    - go
    - cli
  features:
    issues: true
    wiki: false
  branch_protection:
    - pattern: main
      required_reviews: 2
`
	path := filepath.Join(dir, "repo.yaml")
	if err := os.WriteFile(path, []byte(content), 0644); err != nil {
		t.Fatal(err)
	}

	repos, err := ParsePath(path)
	if err != nil {
		t.Fatalf("ParsePath returned error: %v", err)
	}
	if len(repos) != 1 {
		t.Fatalf("expected 1 repo, got %d", len(repos))
	}

	repo := repos[0]
	if repo.Metadata.Name != "my-repo" {
		t.Errorf("name = %q, want %q", repo.Metadata.Name, "my-repo")
	}
	if repo.Metadata.Owner != "my-org" {
		t.Errorf("owner = %q, want %q", repo.Metadata.Owner, "my-org")
	}
	if repo.Metadata.FullName() != "my-org/my-repo" {
		t.Errorf("FullName() = %q, want %q", repo.Metadata.FullName(), "my-org/my-repo")
	}
	if repo.Spec.Description == nil || *repo.Spec.Description != "A test repo" {
		t.Errorf("description = %v, want %q", repo.Spec.Description, "A test repo")
	}
	if repo.Spec.Visibility == nil || *repo.Spec.Visibility != "public" {
		t.Errorf("visibility = %v, want %q", repo.Spec.Visibility, "public")
	}
	if len(repo.Spec.Topics) != 2 {
		t.Errorf("topics count = %d, want 2", len(repo.Spec.Topics))
	}
	if repo.Spec.Features == nil {
		t.Fatal("features is nil")
	}
	if repo.Spec.Features.Issues == nil || *repo.Spec.Features.Issues != true {
		t.Errorf("features.issues = %v, want true", repo.Spec.Features.Issues)
	}
	if repo.Spec.Features.Wiki == nil || *repo.Spec.Features.Wiki != false {
		t.Errorf("features.wiki = %v, want false", repo.Spec.Features.Wiki)
	}
	if len(repo.Spec.BranchProtection) != 1 {
		t.Fatalf("branch_protection count = %d, want 1", len(repo.Spec.BranchProtection))
	}
	if repo.Spec.BranchProtection[0].Pattern != "main" {
		t.Errorf("branch_protection[0].pattern = %q, want %q", repo.Spec.BranchProtection[0].Pattern, "main")
	}
	if repo.Spec.BranchProtection[0].RequiredReviews == nil || *repo.Spec.BranchProtection[0].RequiredReviews != 2 {
		t.Errorf("branch_protection[0].required_reviews = %v, want 2", repo.Spec.BranchProtection[0].RequiredReviews)
	}
}

func TestParsePath_RepositorySet_WithDefaultsMerging(t *testing.T) {
	dir := t.TempDir()
	content := `
apiVersion: v1
kind: RepositorySet
metadata:
  owner: my-org
defaults:
  spec:
    visibility: private
    features:
      issues: true
      wiki: false
repositories:
  - name: repo-a
    spec:
      description: "Repo A"
  - name: repo-b
    spec:
      description: "Repo B"
      visibility: public
`
	path := filepath.Join(dir, "set.yaml")
	if err := os.WriteFile(path, []byte(content), 0644); err != nil {
		t.Fatal(err)
	}

	repos, err := ParsePath(path)
	if err != nil {
		t.Fatalf("ParsePath returned error: %v", err)
	}
	if len(repos) != 2 {
		t.Fatalf("expected 2 repos, got %d", len(repos))
	}

	// repo-a inherits defaults
	a := repos[0]
	if a.Metadata.Name != "repo-a" {
		t.Errorf("repos[0].name = %q, want %q", a.Metadata.Name, "repo-a")
	}
	if a.Metadata.Owner != "my-org" {
		t.Errorf("repos[0].owner = %q, want %q", a.Metadata.Owner, "my-org")
	}
	if a.Spec.Visibility == nil || *a.Spec.Visibility != "private" {
		t.Errorf("repos[0].visibility = %v, want %q", a.Spec.Visibility, "private")
	}
	if a.Spec.Features == nil || a.Spec.Features.Issues == nil || *a.Spec.Features.Issues != true {
		t.Errorf("repos[0].features.issues should be true from defaults")
	}

	// repo-b overrides visibility
	b := repos[1]
	if b.Spec.Visibility == nil || *b.Spec.Visibility != "public" {
		t.Errorf("repos[1].visibility = %v, want %q", b.Spec.Visibility, "public")
	}
}

func TestParsePath_Directory_MultipleFiles(t *testing.T) {
	dir := t.TempDir()

	file1 := `
apiVersion: v1
kind: Repository
metadata:
  name: repo-one
  owner: org
spec:
  visibility: public
`
	file2 := `
apiVersion: v1
kind: Repository
metadata:
  name: repo-two
  owner: org
spec:
  visibility: private
`
	// Non-YAML file should be ignored
	if err := os.WriteFile(filepath.Join(dir, "a.yaml"), []byte(file1), 0644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "b.yml"), []byte(file2), 0644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "readme.txt"), []byte("not yaml"), 0644); err != nil {
		t.Fatal(err)
	}

	repos, err := ParsePath(dir)
	if err != nil {
		t.Fatalf("ParsePath returned error: %v", err)
	}
	if len(repos) != 2 {
		t.Fatalf("expected 2 repos, got %d", len(repos))
	}

	names := map[string]bool{}
	for _, r := range repos {
		names[r.Metadata.Name] = true
	}
	if !names["repo-one"] || !names["repo-two"] {
		t.Errorf("expected repo-one and repo-two, got %v", names)
	}
}

func TestParsePath_UnknownKind_ReturnsError(t *testing.T) {
	dir := t.TempDir()
	content := `
apiVersion: v1
kind: UnknownThing
metadata:
  name: test
`
	path := filepath.Join(dir, "bad.yaml")
	if err := os.WriteFile(path, []byte(content), 0644); err != nil {
		t.Fatal(err)
	}

	// Default: unknown kind is silently skipped
	result, err := ParseAll(path)
	if err != nil {
		t.Fatalf("expected no error with default options, got: %v", err)
	}
	if len(result.Repositories) != 0 || len(result.FileSets) != 0 {
		t.Fatal("expected empty result for unknown kind")
	}

	// With FailOnUnknown: error
	_, err = ParseAll(path, ParseOptions{FailOnUnknown: true})
	if err == nil {
		t.Fatal("expected error for unknown kind with FailOnUnknown, got nil")
	}
	if got := err.Error(); !contains(got, "unknown kind") {
		t.Errorf("error = %q, want it to contain 'unknown kind'", got)
	}
}

func TestParsePath_UnknownField_ReturnsError(t *testing.T) {
	dir := t.TempDir()
	content := `
apiVersion: gh-infra/v1
kind: Repository
metadata:
  name: test
  owner: testowner
spec:
  recocile: create_only
`
	path := filepath.Join(dir, "typo.yaml")
	if err := os.WriteFile(path, []byte(content), 0644); err != nil {
		t.Fatal(err)
	}

	_, err := ParseAll(path)
	if err == nil {
		t.Fatal("expected error for unknown field 'recocile', got nil")
	}
}

func TestParsePath_MissingName_ReturnsError(t *testing.T) {
	dir := t.TempDir()
	content := `
apiVersion: v1
kind: Repository
metadata:
  owner: org
spec:
  visibility: public
`
	path := filepath.Join(dir, "noname.yaml")
	if err := os.WriteFile(path, []byte(content), 0644); err != nil {
		t.Fatal(err)
	}

	_, err := ParsePath(path)
	if err == nil {
		t.Fatal("expected error for missing name, got nil")
	}
	if got := err.Error(); !contains(got, "metadata.name") {
		t.Errorf("error = %q, want it to contain 'metadata.name'", got)
	}
}

func TestParsePath_MissingOwner_ReturnsError(t *testing.T) {
	dir := t.TempDir()
	content := `
apiVersion: v1
kind: Repository
metadata:
  name: my-repo
spec:
  visibility: public
`
	path := filepath.Join(dir, "noowner.yaml")
	if err := os.WriteFile(path, []byte(content), 0644); err != nil {
		t.Fatal(err)
	}

	_, err := ParsePath(path)
	if err == nil {
		t.Fatal("expected error for missing owner, got nil")
	}
	if got := err.Error(); !contains(got, "metadata.owner") {
		t.Errorf("error = %q, want it to contain 'metadata.owner'", got)
	}
}

func TestParsePath_InvalidVisibility_ReturnsError(t *testing.T) {
	dir := t.TempDir()
	content := `
apiVersion: v1
kind: Repository
metadata:
  name: my-repo
  owner: org
spec:
  visibility: secret
`
	path := filepath.Join(dir, "badvis.yaml")
	if err := os.WriteFile(path, []byte(content), 0644); err != nil {
		t.Fatal(err)
	}

	_, err := ParsePath(path)
	if err == nil {
		t.Fatal("expected error for invalid visibility, got nil")
	}
	if got := err.Error(); !contains(got, "invalid spec.visibility") {
		t.Errorf("error = %q, want it to contain 'invalid spec.visibility'", got)
	}
}

func TestParsePath_EmptyBranchProtectionPattern_ReturnsError(t *testing.T) {
	dir := t.TempDir()
	content := `
apiVersion: v1
kind: Repository
metadata:
  name: my-repo
  owner: org
spec:
  branch_protection:
    - pattern: ""
      required_reviews: 1
`
	path := filepath.Join(dir, "emptybp.yaml")
	if err := os.WriteFile(path, []byte(content), 0644); err != nil {
		t.Fatal(err)
	}

	_, err := ParsePath(path)
	if err == nil {
		t.Fatal("expected error for empty branch protection pattern, got nil")
	}
	if got := err.Error(); !contains(got, "pattern is required") {
		t.Errorf("error = %q, want it to contain 'pattern is required'", got)
	}
}

func TestRepositorySet_PerRepoOverridesTakePrecedence(t *testing.T) {
	dir := t.TempDir()
	content := `
apiVersion: v1
kind: RepositorySet
metadata:
  owner: org
defaults:
  spec:
    description: "default description"
    visibility: private
    topics:
      - default-topic
    homepage: "https://default.example.com"
repositories:
  - name: override-repo
    spec:
      description: "overridden"
      visibility: public
      topics:
        - custom-topic
      homepage: "https://custom.example.com"
`
	path := filepath.Join(dir, "overrides.yaml")
	if err := os.WriteFile(path, []byte(content), 0644); err != nil {
		t.Fatal(err)
	}

	repos, err := ParsePath(path)
	if err != nil {
		t.Fatalf("ParsePath returned error: %v", err)
	}
	if len(repos) != 1 {
		t.Fatalf("expected 1 repo, got %d", len(repos))
	}

	repo := repos[0]
	if repo.Spec.Description == nil || *repo.Spec.Description != "overridden" {
		t.Errorf("description = %v, want %q", repo.Spec.Description, "overridden")
	}
	if repo.Spec.Visibility == nil || *repo.Spec.Visibility != "public" {
		t.Errorf("visibility = %v, want %q", repo.Spec.Visibility, "public")
	}
	if len(repo.Spec.Topics) != 1 || repo.Spec.Topics[0] != "custom-topic" {
		t.Errorf("topics = %v, want [custom-topic]", repo.Spec.Topics)
	}
	if repo.Spec.Homepage == nil || *repo.Spec.Homepage != "https://custom.example.com" {
		t.Errorf("homepage = %v, want %q", repo.Spec.Homepage, "https://custom.example.com")
	}
}

func TestRepositorySet_EmptyTopicsOverridesDefaults(t *testing.T) {
	dir := t.TempDir()
	content := `
apiVersion: v1
kind: RepositorySet
metadata:
  owner: org
defaults:
  spec:
    topics:
      - default-topic
repositories:
  - name: inherit-repo
    spec:
      description: "inherits topics"
  - name: clear-repo
    spec:
      topics: []
`
	path := filepath.Join(dir, "topics.yaml")
	if err := os.WriteFile(path, []byte(content), 0644); err != nil {
		t.Fatal(err)
	}

	repos, err := ParsePath(path)
	if err != nil {
		t.Fatalf("ParsePath returned error: %v", err)
	}
	if len(repos) != 2 {
		t.Fatalf("expected 2 repos, got %d", len(repos))
	}

	inherit, clear := repos[0], repos[1]
	if !inherit.Spec.TopicsSet || len(inherit.Spec.Topics) != 1 || inherit.Spec.Topics[0] != "default-topic" {
		t.Errorf("inherit-repo topics = %v (set=%v), want [default-topic]", inherit.Spec.Topics, inherit.Spec.TopicsSet)
	}
	if !clear.Spec.TopicsSet || len(clear.Spec.Topics) != 0 {
		t.Errorf("clear-repo topics = %v (set=%v), want [] set", clear.Spec.Topics, clear.Spec.TopicsSet)
	}
}

func TestRepositorySet_FeaturesMerge(t *testing.T) {
	dir := t.TempDir()
	content := `
apiVersion: v1
kind: RepositorySet
metadata:
  owner: org
defaults:
  spec:
    visibility: public
    features:
      issues: true
      wiki: true
      projects: false
repositories:
  - name: merged-repo
    spec:
      features:
        wiki: false
        discussions: true
`
	path := filepath.Join(dir, "features.yaml")
	if err := os.WriteFile(path, []byte(content), 0644); err != nil {
		t.Fatal(err)
	}

	repos, err := ParsePath(path)
	if err != nil {
		t.Fatalf("ParsePath returned error: %v", err)
	}
	if len(repos) != 1 {
		t.Fatalf("expected 1 repo, got %d", len(repos))
	}

	f := repos[0].Spec.Features
	if f == nil {
		t.Fatal("features is nil after merge")
	}
	// From defaults
	if f.Issues == nil || *f.Issues != true {
		t.Errorf("features.issues = %v, want true (from defaults)", f.Issues)
	}
	if f.Projects == nil || *f.Projects != false {
		t.Errorf("features.projects = %v, want false (from defaults)", f.Projects)
	}
	// Overridden
	if f.Wiki == nil || *f.Wiki != false {
		t.Errorf("features.wiki = %v, want false (overridden)", f.Wiki)
	}
	// New from override
	if f.Discussions == nil || *f.Discussions != true {
		t.Errorf("features.discussions = %v, want true (from override)", f.Discussions)
	}
}

func TestRepositorySet_SecurityMerge(t *testing.T) {
	dir := t.TempDir()
	content := `
apiVersion: v1
kind: RepositorySet
metadata:
  owner: org
defaults:
  spec:
    visibility: public
    security:
      vulnerability_alerts: true
      automated_security_fixes: true
      private_vulnerability_reporting: false
      secret_scanning: true
      secret_scanning_push_protection: false
      code_scanning_default_setup: true
repositories:
  - name: defaults-only
  - name: override-one
    spec:
      security:
        private_vulnerability_reporting: true
        secret_scanning_push_protection: true
  - name: override-disable
    spec:
      security:
        automated_security_fixes: false
        secret_scanning: false
        code_scanning_default_setup: false
`
	path := filepath.Join(dir, "security.yaml")
	if err := os.WriteFile(path, []byte(content), 0644); err != nil {
		t.Fatal(err)
	}

	repos, err := ParsePath(path)
	if err != nil {
		t.Fatalf("ParsePath returned error: %v", err)
	}
	if len(repos) != 3 {
		t.Fatalf("expected 3 repos, got %d", len(repos))
	}

	check := func(t *testing.T, name string, wantVA, wantASF, wantPVR, wantSS, wantSSPP, wantCSDS bool) {
		t.Helper()
		var s *Security
		for _, r := range repos {
			if r.Metadata.Name == name {
				s = r.Spec.Security
				break
			}
		}
		if s == nil {
			t.Fatalf("%s: security is nil", name)
		}
		if s.VulnerabilityAlerts == nil || *s.VulnerabilityAlerts != wantVA {
			t.Errorf("%s: vulnerability_alerts = %v, want %v", name, s.VulnerabilityAlerts, wantVA)
		}
		if s.AutomatedSecurityFixes == nil || *s.AutomatedSecurityFixes != wantASF {
			t.Errorf("%s: automated_security_fixes = %v, want %v", name, s.AutomatedSecurityFixes, wantASF)
		}
		if s.PrivateVulnerabilityReporting == nil || *s.PrivateVulnerabilityReporting != wantPVR {
			t.Errorf("%s: private_vulnerability_reporting = %v, want %v", name, s.PrivateVulnerabilityReporting, wantPVR)
		}
		if s.SecretScanning == nil || *s.SecretScanning != wantSS {
			t.Errorf("%s: secret_scanning = %v, want %v", name, s.SecretScanning, wantSS)
		}
		if s.SecretScanningPushProtection == nil || *s.SecretScanningPushProtection != wantSSPP {
			t.Errorf("%s: secret_scanning_push_protection = %v, want %v", name, s.SecretScanningPushProtection, wantSSPP)
		}
		if s.CodeScanningDefaultSetup == nil || *s.CodeScanningDefaultSetup != wantCSDS {
			t.Errorf("%s: code_scanning_default_setup = %v, want %v", name, s.CodeScanningDefaultSetup, wantCSDS)
		}
	}

	check(t, "defaults-only", true, true, false, true, false, true)
	check(t, "override-one", true, true, true, true, true, true)
	check(t, "override-disable", true, false, false, false, false, false)
}

func TestRepositorySet_ReleaseImmutabilityMerge(t *testing.T) {
	dir := t.TempDir()
	content := `
apiVersion: v1
kind: RepositorySet
metadata:
  owner: org
defaults:
  spec:
    visibility: public
    release_immutability: true
repositories:
  - name: from-defaults
  - name: overridden
    spec:
      release_immutability: false
`
	path := filepath.Join(dir, "release.yaml")
	if err := os.WriteFile(path, []byte(content), 0644); err != nil {
		t.Fatal(err)
	}

	repos, err := ParsePath(path)
	if err != nil {
		t.Fatalf("ParsePath returned error: %v", err)
	}
	for _, r := range repos {
		switch r.Metadata.Name {
		case "from-defaults":
			if r.Spec.ReleaseImmutability == nil || *r.Spec.ReleaseImmutability != true {
				t.Errorf("from-defaults: release_immutability = %v, want true (from defaults)", r.Spec.ReleaseImmutability)
			}
		case "overridden":
			if r.Spec.ReleaseImmutability == nil || *r.Spec.ReleaseImmutability != false {
				t.Errorf("overridden: release_immutability = %v, want false (overridden)", r.Spec.ReleaseImmutability)
			}
		}
	}
}

func TestRepositorySet_ActionsMerge(t *testing.T) {
	dir := t.TempDir()
	content := `
apiVersion: v1
kind: RepositorySet
metadata:
  owner: org
defaults:
  spec:
    visibility: public
    actions:
      enabled: true
      allowed_actions: selected
      sha_pinning_required: false
      selected_actions:
        github_owned_allowed: true
        verified_allowed: false
repositories:
  - name: from-defaults
  - name: overridden
    spec:
      actions:
        sha_pinning_required: true
        selected_actions:
          verified_allowed: true
`
	path := filepath.Join(dir, "actions.yaml")
	if err := os.WriteFile(path, []byte(content), 0644); err != nil {
		t.Fatal(err)
	}

	repos, err := ParsePath(path)
	if err != nil {
		t.Fatalf("ParsePath returned error: %v", err)
	}
	for _, r := range repos {
		a := r.Spec.Actions
		if a == nil {
			t.Fatalf("%s: actions is nil", r.Metadata.Name)
		}
		// Common: enabled/allowed_actions inherited
		if a.Enabled == nil || *a.Enabled != true {
			t.Errorf("%s: enabled = %v, want true", r.Metadata.Name, a.Enabled)
		}
		if a.AllowedActions == nil || *a.AllowedActions != "selected" {
			t.Errorf("%s: allowed_actions = %v, want selected", r.Metadata.Name, a.AllowedActions)
		}
		switch r.Metadata.Name {
		case "from-defaults":
			if a.SHAPinningRequired == nil || *a.SHAPinningRequired != false {
				t.Errorf("from-defaults: sha_pinning_required = %v, want false", a.SHAPinningRequired)
			}
			if a.SelectedActions == nil || a.SelectedActions.VerifiedAllowed == nil || *a.SelectedActions.VerifiedAllowed != false {
				t.Errorf("from-defaults: selected_actions.verified_allowed not inherited")
			}
		case "overridden":
			if a.SHAPinningRequired == nil || *a.SHAPinningRequired != true {
				t.Errorf("overridden: sha_pinning_required = %v, want true (overridden)", a.SHAPinningRequired)
			}
			// github_owned_allowed inherited from defaults
			if a.SelectedActions == nil || a.SelectedActions.GithubOwnedAllowed == nil || *a.SelectedActions.GithubOwnedAllowed != true {
				t.Errorf("overridden: selected_actions.github_owned_allowed = %v, want true (inherited)", a.SelectedActions.GithubOwnedAllowed)
			}
			if a.SelectedActions.VerifiedAllowed == nil || *a.SelectedActions.VerifiedAllowed != true {
				t.Errorf("overridden: selected_actions.verified_allowed = %v, want true (overridden)", a.SelectedActions.VerifiedAllowed)
			}
		}
	}
}

func TestResolveSecrets_ExpandsEnvVars(t *testing.T) {
	t.Setenv("ENV_SECRET_TOKEN", "my-secret-value")
	t.Setenv("ENV_API_KEY", "api-key-123")

	repos := []*Repository{
		{
			Metadata: RepositoryMetadata{Name: "test", Owner: "org"},
			Spec: RepositorySpec{
				Secrets: []Secret{
					{Name: "TOKEN", Value: "${ENV_SECRET_TOKEN}"},
					{Name: "API_KEY", Value: "prefix-${ENV_API_KEY}"},
					{Name: "LITERAL", Value: "plain-value"},
				},
			},
		},
	}

	if err := ResolveSecrets(repos); err != nil {
		t.Fatalf("ResolveSecrets() error = %v", err)
	}

	tests := []struct {
		idx  int
		want string
	}{
		{0, "my-secret-value"},
		{1, "prefix-api-key-123"},
		{2, "plain-value"},
	}

	for _, tt := range tests {
		got := repos[0].Spec.Secrets[tt.idx].Value
		if got != tt.want {
			t.Errorf("secret[%d].Value = %q, want %q", tt.idx, got, tt.want)
		}
	}
}

func TestResolveSecrets_Errors(t *testing.T) {
	t.Setenv("GH_TOKEN", "should-not-leak")
	t.Setenv("ENV_EMPTY", "")

	tests := []struct {
		name    string
		value   string
		wantErr string
	}{
		{"non-prefixed", "${GH_TOKEN}", "only ${ENV_*} variables are allowed"},
		{"unset", "${ENV_UNSET_VAR_XYZ}", "unset or empty"},
		{"empty", "${ENV_EMPTY}", "unset or empty"},
		{"unset inside value", "x-${ENV_UNSET_VAR_XYZ}-y", "unset or empty"},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			repos := []*Repository{
				{
					Metadata: RepositoryMetadata{Name: "myrepo", Owner: "org"},
					Spec: RepositorySpec{
						Secrets: []Secret{{Name: "S", Value: tt.value}},
					},
				},
			}
			err := ResolveSecrets(repos)
			if err == nil {
				t.Fatal("ResolveSecrets() error = nil, want error")
			}
			if !strings.Contains(err.Error(), tt.wantErr) {
				t.Errorf("error = %q, want it to contain %q", err, tt.wantErr)
			}
			if strings.Contains(repos[0].Spec.Secrets[0].Value, "should-not-leak") {
				t.Errorf("non-prefixed variable was expanded: %q", repos[0].Spec.Secrets[0].Value)
			}
		})
	}
}

// contains is a small helper to check substring presence.
func contains(s, substr string) bool {
	return len(s) >= len(substr) && searchSubstring(s, substr)
}

func searchSubstring(s, substr string) bool {
	for i := 0; i <= len(s)-len(substr); i++ {
		if s[i:i+len(substr)] == substr {
			return true
		}
	}
	return false
}

func TestParseFileSet_Valid(t *testing.T) {
	dir := t.TempDir()
	content := `
apiVersion: v1
kind: FileSet
metadata:
  owner: org
spec:
  repositories:
    - repo-a
    - name: repo-b
      overrides:
        - path: .github/ci.yml
          content: "custom ci"
  files:
    - path: .github/ci.yml
      content: "name: CI"
    - path: .github/lint.yml
      content: "name: Lint"
  on_drift: overwrite
`
	path := filepath.Join(dir, "fileset.yaml")
	if err := os.WriteFile(path, []byte(content), 0644); err != nil {
		t.Fatal(err)
	}

	result, err := ParseAll(path, fileOpts())
	if err != nil {
		t.Fatalf("ParseAll returned error: %v", err)
	}
	if len(result.FileSets) != 1 {
		t.Fatalf("expected 1 fileset, got %d", len(result.FileSets))
	}

	fs := result.FileSets[0]
	if fs.Metadata.Owner != "org" {
		t.Errorf("owner = %q, want %q", fs.Metadata.Owner, "org")
	}
	if len(fs.Spec.Repositories) != 2 {
		t.Fatalf("targets count = %d, want 2", len(fs.Spec.Repositories))
	}
	if fs.Spec.Repositories[0].Name != "repo-a" {
		t.Errorf("targets[0].name = %q, want %q", fs.Spec.Repositories[0].Name, "repo-a")
	}
	if fs.Spec.Repositories[1].Name != "repo-b" {
		t.Errorf("targets[1].name = %q, want %q", fs.Spec.Repositories[1].Name, "repo-b")
	}
	if len(fs.Spec.Repositories[1].Overrides) != 1 {
		t.Fatalf("targets[1].overrides count = %d, want 1", len(fs.Spec.Repositories[1].Overrides))
	}
	if len(fs.Spec.Files) != 2 {
		t.Fatalf("files count = %d, want 2", len(fs.Spec.Files))
	}
	if fs.Spec.Files[0].Content != "name: CI" {
		t.Errorf("files[0].content = %q, want %q", fs.Spec.Files[0].Content, "name: CI")
	}
	// on_drift is deprecated; just verify parsing succeeds without error
}

func TestParseFileSet_SourceFile(t *testing.T) {
	dir := t.TempDir()

	// Create source file
	sourceContent := "source file content here"
	if err := os.WriteFile(filepath.Join(dir, "template.txt"), []byte(sourceContent), 0644); err != nil {
		t.Fatal(err)
	}

	yamlContent := `
apiVersion: v1
kind: FileSet
metadata:
  owner: org
spec:
  repositories:
    - repo
  files:
    - path: .github/template.txt
      source: template.txt
`
	path := filepath.Join(dir, "fileset.yaml")
	if err := os.WriteFile(path, []byte(yamlContent), 0644); err != nil {
		t.Fatal(err)
	}

	result, err := ParseAll(path, fileOpts())
	if err != nil {
		t.Fatalf("ParseAll returned error: %v", err)
	}

	fs := result.FileSets[0]
	if fs.Spec.Files[0].Content != sourceContent {
		t.Errorf("content = %q, want %q", fs.Spec.Files[0].Content, sourceContent)
	}
	// The source is kept, so import --into can tell where the content came from.
	if fs.Spec.Files[0].Source == "" {
		t.Error("source should be kept after resolution")
	}
}

func TestParseFileSet_LegacyReconcileValues(t *testing.T) {
	dir := t.TempDir()
	content := `
apiVersion: v1
kind: FileSet
metadata:
  owner: org
spec:
  repositories:
    - name: repo
      overrides:
        - path: additive.txt
          content: hello
          reconcile: mirror
  files:
    - path: additive.txt
      content: hello
      reconcile: patch
    - path: authoritative.txt
      content: hello
      reconcile: mirror
`
	path := filepath.Join(dir, "fileset.yaml")
	if err := os.WriteFile(path, []byte(content), 0644); err != nil {
		t.Fatal(err)
	}

	result, err := ParseAll(path, fileOpts())
	if err != nil {
		t.Fatalf("ParseAll returned error: %v", err)
	}

	files := result.FileSets[0].Spec.Files
	if files[0].Reconcile != ReconcileAdditive {
		t.Fatalf("reconcile patch normalized to %q, want %q", files[0].Reconcile, ReconcileAdditive)
	}
	if files[1].Reconcile != ReconcileAuthoritative {
		t.Fatalf("reconcile mirror normalized to %q, want %q", files[1].Reconcile, ReconcileAuthoritative)
	}
	if result.FileSets[0].Spec.Repositories[0].Overrides[0].Reconcile != ReconcileAuthoritative {
		t.Fatalf("override reconcile mirror normalized to %q, want %q", result.FileSets[0].Spec.Repositories[0].Overrides[0].Reconcile, ReconcileAuthoritative)
	}
	if len(result.Warnings) != 3 {
		t.Fatalf("expected 3 warnings, got %d: %v", len(result.Warnings), result.Warnings)
	}
	if !strings.Contains(result.Warnings[0], `"reconcile" value "patch" is deprecated`) {
		t.Fatalf("warning[0] = %q, want patch deprecation", result.Warnings[0])
	}
	if !strings.Contains(result.Warnings[1], `"reconcile" value "mirror" is deprecated`) {
		t.Fatalf("warning[1] = %q, want mirror deprecation", result.Warnings[1])
	}
	if !strings.Contains(result.Warnings[2], `"reconcile" value "mirror" is deprecated`) {
		t.Fatalf("warning[2] = %q, want override mirror deprecation", result.Warnings[2])
	}
}

func TestParseFileSet_NewReconcileValues(t *testing.T) {
	dir := t.TempDir()
	content := `
apiVersion: v1
kind: FileSet
metadata:
  owner: org
spec:
  repositories:
    - repo
  files:
    - path: additive.txt
      content: hello
      reconcile: additive
    - path: authoritative.txt
      content: hello
      reconcile: authoritative
`
	path := filepath.Join(dir, "fileset.yaml")
	if err := os.WriteFile(path, []byte(content), 0644); err != nil {
		t.Fatal(err)
	}

	result, err := ParseAll(path, fileOpts())
	if err != nil {
		t.Fatalf("ParseAll returned error: %v", err)
	}

	files := result.FileSets[0].Spec.Files
	if files[0].Reconcile != ReconcileAdditive {
		t.Fatalf("reconcile = %q, want %q", files[0].Reconcile, ReconcileAdditive)
	}
	if files[1].Reconcile != ReconcileAuthoritative {
		t.Fatalf("reconcile = %q, want %q", files[1].Reconcile, ReconcileAuthoritative)
	}
	if len(result.Warnings) != 0 {
		t.Fatalf("expected no warnings, got %v", result.Warnings)
	}
}

func TestParseFileSet_MissingOwner(t *testing.T) {
	dir := t.TempDir()
	content := `
apiVersion: v1
kind: FileSet
metadata:
  owner: ""
spec:
  repositories:
    - repo
  files:
    - path: file.txt
      content: hello
`
	path := filepath.Join(dir, "fs.yaml")
	if err := os.WriteFile(path, []byte(content), 0644); err != nil {
		t.Fatal(err)
	}

	_, err := ParseAll(path, fileOpts())
	if err == nil {
		t.Fatal("expected error for missing owner, got nil")
	}
	if !contains(err.Error(), "owner is required") {
		t.Errorf("error = %q, want it to contain 'owner is required'", err.Error())
	}
}

func TestParseFileSet_MissingTargets(t *testing.T) {
	dir := t.TempDir()
	content := `
apiVersion: v1
kind: FileSet
metadata:
  owner: org
spec:
  files:
    - path: file.txt
      content: hello
`
	path := filepath.Join(dir, "fs.yaml")
	if err := os.WriteFile(path, []byte(content), 0644); err != nil {
		t.Fatal(err)
	}

	_, err := ParseAll(path, fileOpts())
	if err == nil {
		t.Fatal("expected error for missing targets, got nil")
	}
	if !contains(err.Error(), "spec.repositories is required") {
		t.Errorf("error = %q, want it to contain 'spec.repositories is required'", err.Error())
	}
}

func TestParseFileSet_MissingFiles(t *testing.T) {
	dir := t.TempDir()
	content := `
apiVersion: v1
kind: FileSet
metadata:
  owner: org
spec:
  repositories:
    - repo
`
	path := filepath.Join(dir, "fs.yaml")
	if err := os.WriteFile(path, []byte(content), 0644); err != nil {
		t.Fatal(err)
	}

	_, err := ParseAll(path, fileOpts())
	if err == nil {
		t.Fatal("expected error for missing files, got nil")
	}
	if !contains(err.Error(), "spec.files is required") {
		t.Errorf("error = %q, want it to contain 'spec.files is required'", err.Error())
	}
}

func TestParseFileSet_DeprecatedOnDrift(t *testing.T) {
	// on_drift is deprecated; parsing should succeed (field is accepted but ignored)
	dir := t.TempDir()
	content := `
apiVersion: v1
kind: FileSet
metadata:
  owner: org
spec:
  repositories:
    - repo
  files:
    - path: file.txt
      content: hello
  on_drift: overwrite
`
	path := filepath.Join(dir, "fs.yaml")
	if err := os.WriteFile(path, []byte(content), 0644); err != nil {
		t.Fatal(err)
	}

	_, err := ParseAll(path, fileOpts())
	if err != nil {
		t.Fatalf("on_drift is deprecated but should still parse: %v", err)
	}
}

func TestParseAll_RepoAndFileSet(t *testing.T) {
	dir := t.TempDir()

	repoYAML := `
apiVersion: v1
kind: Repository
metadata:
  name: my-repo
  owner: org
spec:
  visibility: public
`
	fileSetYAML := `
apiVersion: v1
kind: FileSet
metadata:
  owner: org
spec:
  repositories:
    - my-repo
  files:
    - path: .editorconfig
      content: "root = true"
`
	if err := os.WriteFile(filepath.Join(dir, "repo.yaml"), []byte(repoYAML), 0644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "fileset.yaml"), []byte(fileSetYAML), 0644); err != nil {
		t.Fatal(err)
	}

	result, err := ParseAll(dir, fileOpts())
	if err != nil {
		t.Fatalf("ParseAll returned error: %v", err)
	}
	if len(result.Repositories) != 1 {
		t.Errorf("expected 1 repository, got %d", len(result.Repositories))
	}
	if len(result.FileSets) != 1 {
		t.Errorf("expected 1 fileset, got %d", len(result.FileSets))
	}
	if result.Repositories[0].Metadata.Name != "my-repo" {
		t.Errorf("repo name = %q, want %q", result.Repositories[0].Metadata.Name, "my-repo")
	}
	if result.FileSets[0].Metadata.Owner != "org" {
		t.Errorf("fileset owner = %q, want %q", result.FileSets[0].Metadata.Owner, "org")
	}
}

func TestParseFile_Valid(t *testing.T) {
	dir := t.TempDir()
	content := `
apiVersion: v1
kind: File
metadata:
  owner: org
  name: my-repo
spec:
  files:
    - path: .github/CODEOWNERS
      content: "* @org/team"
    - path: LICENSE
      content: "MIT"
  on_drift: overwrite
  via: push
`
	path := filepath.Join(dir, "file.yaml")
	if err := os.WriteFile(path, []byte(content), 0644); err != nil {
		t.Fatal(err)
	}

	result, err := ParseAll(path, fileOpts())
	if err != nil {
		t.Fatalf("ParseAll returned error: %v", err)
	}
	if len(result.FileSets) != 1 {
		t.Fatalf("expected 1 fileset (expanded from File), got %d", len(result.FileSets))
	}

	fs := result.FileSets[0]
	if fs.Metadata.Owner != "org" {
		t.Errorf("owner = %q, want %q", fs.Metadata.Owner, "org")
	}
	if len(fs.Spec.Repositories) != 1 {
		t.Fatalf("expected 1 repository, got %d", len(fs.Spec.Repositories))
	}
	if fs.Spec.Repositories[0].Name != "my-repo" {
		t.Errorf("repo name = %q, want %q", fs.Spec.Repositories[0].Name, "my-repo")
	}
	if len(fs.Spec.Files) != 2 {
		t.Fatalf("files count = %d, want 2", len(fs.Spec.Files))
	}
	// on_drift is deprecated; just verify via is parsed
	if fs.Spec.Via != "push" {
		t.Errorf("via = %q, want %q", fs.Spec.Via, "push")
	}
}

func TestParseFile_MissingOwner(t *testing.T) {
	dir := t.TempDir()
	content := `
apiVersion: v1
kind: File
metadata:
  name: repo
spec:
  files:
    - path: file.txt
      content: hello
`
	path := filepath.Join(dir, "file.yaml")
	if err := os.WriteFile(path, []byte(content), 0644); err != nil {
		t.Fatal(err)
	}

	_, err := ParseAll(path, fileOpts())
	if err == nil {
		t.Fatal("expected error for missing owner, got nil")
	}
	if !contains(err.Error(), "owner is required") {
		t.Errorf("error = %q, want it to contain 'owner is required'", err.Error())
	}
}

func TestParseFile_MissingName(t *testing.T) {
	dir := t.TempDir()
	content := `
apiVersion: v1
kind: File
metadata:
  owner: org
spec:
  files:
    - path: file.txt
      content: hello
`
	path := filepath.Join(dir, "file.yaml")
	if err := os.WriteFile(path, []byte(content), 0644); err != nil {
		t.Fatal(err)
	}

	_, err := ParseAll(path, fileOpts())
	if err == nil {
		t.Fatal("expected error for missing name, got nil")
	}
	if !contains(err.Error(), "name is required") {
		t.Errorf("error = %q, want it to contain 'name is required'", err.Error())
	}
}

func TestParseFile_SourceFile(t *testing.T) {
	dir := t.TempDir()

	sourceContent := "source file content"
	if err := os.WriteFile(filepath.Join(dir, "tmpl.txt"), []byte(sourceContent), 0644); err != nil {
		t.Fatal(err)
	}

	yamlContent := `
apiVersion: v1
kind: File
metadata:
  owner: org
  name: repo
spec:
  files:
    - path: .github/tmpl.txt
      source: tmpl.txt
`
	path := filepath.Join(dir, "file.yaml")
	if err := os.WriteFile(path, []byte(yamlContent), 0644); err != nil {
		t.Fatal(err)
	}

	result, err := ParseAll(path, fileOpts())
	if err != nil {
		t.Fatalf("ParseAll returned error: %v", err)
	}

	fs := result.FileSets[0]
	if fs.Spec.Files[0].Content != sourceContent {
		t.Errorf("content = %q, want %q", fs.Spec.Files[0].Content, sourceContent)
	}
	// The source is kept, so import --into can tell where the content came from.
	if fs.Spec.Files[0].Source == "" {
		t.Error("source should be kept after resolution")
	}
}

func TestParseFileSet_DeprecatedFileLevelOnDrift(t *testing.T) {
	// on_drift at file level is deprecated; parsing should still succeed
	dir := t.TempDir()
	yamlContent := `
apiVersion: gh-infra/v1
kind: FileSet
metadata:
  owner: org
spec:
  repositories:
    - repo
  on_drift: warn
  files:
    - path: a.txt
      content: hello
      on_drift: overwrite
    - path: b.txt
      content: world
`
	path := filepath.Join(dir, "fileset.yaml")
	if err := os.WriteFile(path, []byte(yamlContent), 0644); err != nil {
		t.Fatal(err)
	}

	_, err := ParseAll(path, fileOpts())
	if err != nil {
		t.Fatalf("on_drift is deprecated but should still parse: %v", err)
	}
}

func TestParseFile_DeprecatedFileLevelOnDrift(t *testing.T) {
	// on_drift at file level is deprecated; parsing should still succeed
	dir := t.TempDir()
	yamlContent := `
apiVersion: gh-infra/v1
kind: File
metadata:
  owner: org
  name: repo
spec:
  files:
    - path: a.txt
      content: hello
      on_drift: skip
    - path: b.txt
      content: world
      on_drift: overwrite
`
	path := filepath.Join(dir, "file.yaml")
	if err := os.WriteFile(path, []byte(yamlContent), 0644); err != nil {
		t.Fatal(err)
	}

	_, err := ParseAll(path, fileOpts())
	if err != nil {
		t.Fatalf("on_drift is deprecated but should still parse: %v", err)
	}
}

func TestMergeMergeStrategy_MergeCommitTitleMessage(t *testing.T) {
	base := &MergeStrategy{
		MergeCommitTitle:   Ptr("MERGE_MESSAGE"),
		MergeCommitMessage: Ptr("PR_BODY"),
	}
	override := &MergeStrategy{
		MergeCommitTitle:         Ptr("PR_TITLE"),
		SquashMergeCommitTitle:   Ptr("PR_TITLE"),
		SquashMergeCommitMessage: Ptr("BLANK"),
	}

	result := mergeMergeStrategy(base, override)

	// overridden
	if result.MergeCommitTitle == nil || *result.MergeCommitTitle != "PR_TITLE" {
		t.Errorf("merge_commit_title = %v, want PR_TITLE", result.MergeCommitTitle)
	}
	// base preserved when not overridden
	if result.MergeCommitMessage == nil || *result.MergeCommitMessage != "PR_BODY" {
		t.Errorf("merge_commit_message = %v, want PR_BODY (from base)", result.MergeCommitMessage)
	}
	// new from override
	if result.SquashMergeCommitTitle == nil || *result.SquashMergeCommitTitle != "PR_TITLE" {
		t.Errorf("squash_merge_commit_title = %v, want PR_TITLE", result.SquashMergeCommitTitle)
	}
	if result.SquashMergeCommitMessage == nil || *result.SquashMergeCommitMessage != "BLANK" {
		t.Errorf("squash_merge_commit_message = %v, want BLANK", result.SquashMergeCommitMessage)
	}
}

func TestMergeMergeStrategy_AllowAutoMergeFromOverride(t *testing.T) {
	base := &MergeStrategy{AllowSquashMerge: Ptr(true)}
	override := &MergeStrategy{AllowAutoMerge: Ptr(true)}

	result := mergeMergeStrategy(base, override)

	if result.AllowAutoMerge == nil || !*result.AllowAutoMerge {
		t.Errorf("allow_auto_merge = %v, want true (from override)", result.AllowAutoMerge)
	}
	if result.AllowSquashMerge == nil || !*result.AllowSquashMerge {
		t.Errorf("allow_squash_merge = %v, want true (from base)", result.AllowSquashMerge)
	}
}

func TestMergeMergeStrategy_AllowAutoMergeOverridesBase(t *testing.T) {
	base := &MergeStrategy{AllowAutoMerge: Ptr(true)}
	override := &MergeStrategy{AllowAutoMerge: Ptr(false)}

	result := mergeMergeStrategy(base, override)

	if result.AllowAutoMerge == nil || *result.AllowAutoMerge {
		t.Errorf("allow_auto_merge = %v, want false (overridden)", result.AllowAutoMerge)
	}
}

func TestRepositorySet_MergeStrategyAllowAutoMergeOverride(t *testing.T) {
	dir := t.TempDir()
	content := `
apiVersion: v1
kind: RepositorySet
metadata:
  owner: org
defaults:
  spec:
    merge_strategy:
      allow_squash_merge: true
repositories:
  - name: auto-merge-repo
    spec:
      merge_strategy:
        allow_auto_merge: true
`
	path := filepath.Join(dir, "auto-merge.yaml")
	if err := os.WriteFile(path, []byte(content), 0644); err != nil {
		t.Fatal(err)
	}

	repos, err := ParsePath(path)
	if err != nil {
		t.Fatalf("ParsePath returned error: %v", err)
	}
	if len(repos) != 1 {
		t.Fatalf("expected 1 repo, got %d", len(repos))
	}

	ms := repos[0].Spec.MergeStrategy
	if ms == nil {
		t.Fatal("merge_strategy is nil after merge")
	}
	if ms.AllowAutoMerge == nil || !*ms.AllowAutoMerge {
		t.Errorf("merge_strategy.allow_auto_merge = %v, want true (from entry)", ms.AllowAutoMerge)
	}
	if ms.AllowSquashMerge == nil || !*ms.AllowSquashMerge {
		t.Errorf("merge_strategy.allow_squash_merge = %v, want true (from defaults)", ms.AllowSquashMerge)
	}
}

func TestMergeMergeStrategy_AllowUpdateBranchFromOverride(t *testing.T) {
	base := &MergeStrategy{AllowSquashMerge: Ptr(true)}
	override := &MergeStrategy{AllowUpdateBranch: Ptr(true)}

	result := mergeMergeStrategy(base, override)

	if result.AllowUpdateBranch == nil || !*result.AllowUpdateBranch {
		t.Errorf("allow_update_branch = %v, want true (from override)", result.AllowUpdateBranch)
	}
	if result.AllowSquashMerge == nil || !*result.AllowSquashMerge {
		t.Errorf("allow_squash_merge = %v, want true (from base)", result.AllowSquashMerge)
	}
}

func TestMergeMergeStrategy_AllowUpdateBranchOverridesBase(t *testing.T) {
	base := &MergeStrategy{AllowUpdateBranch: Ptr(true)}
	override := &MergeStrategy{AllowUpdateBranch: Ptr(false)}

	result := mergeMergeStrategy(base, override)

	if result.AllowUpdateBranch == nil || *result.AllowUpdateBranch {
		t.Errorf("allow_update_branch = %v, want false (overridden)", result.AllowUpdateBranch)
	}
}

func TestRepositorySet_MergeStrategyAllowUpdateBranchOverride(t *testing.T) {
	dir := t.TempDir()
	content := `
apiVersion: v1
kind: RepositorySet
metadata:
  owner: org
defaults:
  spec:
    merge_strategy:
      allow_squash_merge: true
repositories:
  - name: update-branch-repo
    spec:
      merge_strategy:
        allow_update_branch: true
`
	path := filepath.Join(dir, "update-branch.yaml")
	if err := os.WriteFile(path, []byte(content), 0644); err != nil {
		t.Fatal(err)
	}

	repos, err := ParsePath(path)
	if err != nil {
		t.Fatalf("ParsePath returned error: %v", err)
	}
	if len(repos) != 1 {
		t.Fatalf("expected 1 repo, got %d", len(repos))
	}

	ms := repos[0].Spec.MergeStrategy
	if ms == nil {
		t.Fatal("merge_strategy is nil after merge")
	}
	if ms.AllowUpdateBranch == nil || !*ms.AllowUpdateBranch {
		t.Errorf("merge_strategy.allow_update_branch = %v, want true (from entry)", ms.AllowUpdateBranch)
	}
	if ms.AllowSquashMerge == nil || !*ms.AllowSquashMerge {
		t.Errorf("merge_strategy.allow_squash_merge = %v, want true (from defaults)", ms.AllowSquashMerge)
	}
}

func TestMergeFeatures_NilBase(t *testing.T) {
	override := &Features{
		Issues: Ptr(true),
	}
	result := mergeFeatures(nil, override)
	if result != override {
		t.Error("expected override returned when base is nil")
	}
}

func TestMergeFeatures_NilOverride(t *testing.T) {
	base := &Features{
		Issues: Ptr(true),
	}
	result := mergeFeatures(base, nil)
	if result != base {
		t.Error("expected base returned when override is nil")
	}
}

func TestMergeMergeStrategy_NilBase(t *testing.T) {
	override := &MergeStrategy{
		MergeCommitTitle: Ptr("PR_TITLE"),
	}
	result := mergeMergeStrategy(nil, override)
	if result != override {
		t.Error("expected override returned when base is nil")
	}
}

func TestMergeMergeStrategy_NilOverride(t *testing.T) {
	base := &MergeStrategy{
		MergeCommitTitle: Ptr("MERGE_MESSAGE"),
	}
	result := mergeMergeStrategy(base, nil)
	if result != base {
		t.Error("expected base returned when override is nil")
	}
}

func TestParseAll_MultiDocument_TwoRepositories(t *testing.T) {
	dir := t.TempDir()
	content := `apiVersion: gh-infra/v1
kind: Repository
metadata:
  name: repo-a
  owner: my-org
spec:
  description: "Repo A"
  visibility: public
---
apiVersion: gh-infra/v1
kind: Repository
metadata:
  name: repo-b
  owner: my-org
spec:
  description: "Repo B"
  visibility: private
`
	path := filepath.Join(dir, "repos.yaml")
	if err := os.WriteFile(path, []byte(content), 0644); err != nil {
		t.Fatal(err)
	}

	result, err := ParseAll(path, fileOpts())
	if err != nil {
		t.Fatalf("ParseAll returned error: %v", err)
	}
	if len(result.Repositories) != 2 {
		t.Fatalf("expected 2 repos, got %d", len(result.Repositories))
	}
	if result.Repositories[0].Metadata.Name != "repo-a" {
		t.Errorf("first repo name = %q, want %q", result.Repositories[0].Metadata.Name, "repo-a")
	}
	if result.Repositories[1].Metadata.Name != "repo-b" {
		t.Errorf("second repo name = %q, want %q", result.Repositories[1].Metadata.Name, "repo-b")
	}
}

func TestParseAll_MultiDocument_MixedKinds(t *testing.T) {
	dir := t.TempDir()
	content := `apiVersion: gh-infra/v1
kind: Repository
metadata:
  name: my-repo
  owner: my-org
spec:
  description: "A repo"
  visibility: public
---
apiVersion: gh-infra/v1
kind: File
metadata:
  name: my-repo
  owner: my-org
spec:
  files:
    - path: .github/CODEOWNERS
      content: |
        * @my-org
  via: push
`
	path := filepath.Join(dir, "mixed.yaml")
	if err := os.WriteFile(path, []byte(content), 0644); err != nil {
		t.Fatal(err)
	}

	result, err := ParseAll(path, fileOpts())
	if err != nil {
		t.Fatalf("ParseAll returned error: %v", err)
	}
	if len(result.Repositories) != 1 {
		t.Fatalf("expected 1 repo, got %d", len(result.Repositories))
	}
	if len(result.FileSets) != 1 {
		t.Fatalf("expected 1 fileset, got %d", len(result.FileSets))
	}
	if result.Repositories[0].Metadata.Name != "my-repo" {
		t.Errorf("repo name = %q, want %q", result.Repositories[0].Metadata.Name, "my-repo")
	}
}

func TestParseAll_MultiDocument_SingleDocStillWorks(t *testing.T) {
	dir := t.TempDir()
	content := `apiVersion: gh-infra/v1
kind: Repository
metadata:
  name: solo
  owner: my-org
spec:
  visibility: public
`
	path := filepath.Join(dir, "single.yaml")
	if err := os.WriteFile(path, []byte(content), 0644); err != nil {
		t.Fatal(err)
	}

	result, err := ParseAll(path, fileOpts())
	if err != nil {
		t.Fatalf("ParseAll returned error: %v", err)
	}
	if len(result.Repositories) != 1 {
		t.Fatalf("expected 1 repo, got %d", len(result.Repositories))
	}
	if result.Repositories[0].Metadata.Name != "solo" {
		t.Errorf("repo name = %q, want %q", result.Repositories[0].Metadata.Name, "solo")
	}
}

func TestParseAll_MultiDocument_LeadingSeparator(t *testing.T) {
	dir := t.TempDir()
	// Some YAML files start with --- as the first line
	content := `---
apiVersion: gh-infra/v1
kind: Repository
metadata:
  name: repo-a
  owner: my-org
spec:
  visibility: public
---
apiVersion: gh-infra/v1
kind: Repository
metadata:
  name: repo-b
  owner: my-org
spec:
  visibility: private
`
	path := filepath.Join(dir, "leading.yaml")
	if err := os.WriteFile(path, []byte(content), 0644); err != nil {
		t.Fatal(err)
	}

	result, err := ParseAll(path, fileOpts())
	if err != nil {
		t.Fatalf("ParseAll returned error: %v", err)
	}
	if len(result.Repositories) != 2 {
		t.Fatalf("expected 2 repos, got %d", len(result.Repositories))
	}
}

func TestSplitDocuments(t *testing.T) {
	tests := []struct {
		name  string
		input string
		want  int
	}{
		{"single", "kind: Repository\nname: foo", 1},
		{"two docs", "kind: Repository\nname: foo\n---\nkind: File\nname: bar", 2},
		{"leading separator", "---\nkind: Repository\nname: foo", 1},
		{"trailing separator", "kind: Repository\nname: foo\n---\n", 1},
		{"empty between", "kind: A\n---\n\n---\nkind: B", 2},
		{"only separators", "\n---\n---\n", 0},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			docs := splitDocuments([]byte(tt.input))
			if len(docs) != tt.want {
				t.Errorf("splitDocuments() returned %d docs, want %d", len(docs), tt.want)
			}
		})
	}
}

func TestParseResult_RepositoryDocs(t *testing.T) {
	dir := t.TempDir()
	content := `apiVersion: gh-infra/v1
kind: Repository
metadata:
  name: my-repo
  owner: my-org
spec:
  visibility: public
`
	path := filepath.Join(dir, "repo.yaml")
	if err := os.WriteFile(path, []byte(content), 0644); err != nil {
		t.Fatal(err)
	}

	result, err := ParseAll(path, fileOpts())
	if err != nil {
		t.Fatalf("ParseAll error: %v", err)
	}

	if len(result.RepositoryDocs) != 1 {
		t.Fatalf("expected 1 RepositoryDoc, got %d", len(result.RepositoryDocs))
	}

	doc := result.RepositoryDocs[0]
	if doc.Resource.Metadata.Name != "my-repo" {
		t.Errorf("Resource.Name = %q, want %q", doc.Resource.Metadata.Name, "my-repo")
	}
	if doc.SourcePath != path {
		t.Errorf("SourcePath = %q, want %q", doc.SourcePath, path)
	}
	if doc.DocIndex != 0 {
		t.Errorf("DocIndex = %d, want 0", doc.DocIndex)
	}
	if doc.FromSet {
		t.Error("FromSet should be false for standalone Repository")
	}
}

func TestParseRepositorySet_DefaultsSpec(t *testing.T) {
	dir := t.TempDir()
	content := `apiVersion: gh-infra/v1
kind: RepositorySet
metadata:
  owner: my-org
defaults:
  spec:
    visibility: private
    features:
      issues: true
repositories:
  - name: repo-a
  - name: repo-b
    spec:
      visibility: public
`
	path := filepath.Join(dir, "set.yaml")
	if err := os.WriteFile(path, []byte(content), 0644); err != nil {
		t.Fatal(err)
	}

	result, err := ParseAll(path, fileOpts())
	if err != nil {
		t.Fatalf("ParseAll error: %v", err)
	}

	if len(result.RepositoryDocs) != 2 {
		t.Fatalf("expected 2 RepositoryDocs, got %d", len(result.RepositoryDocs))
	}

	for i, doc := range result.RepositoryDocs {
		if !doc.FromSet {
			t.Errorf("doc[%d].FromSet should be true", i)
		}
		if doc.DefaultsSpec == nil {
			t.Errorf("doc[%d].DefaultsSpec should not be nil", i)
		}
		if doc.SetEntryIndex != i {
			t.Errorf("doc[%d].SetEntryIndex = %d, want %d", i, doc.SetEntryIndex, i)
		}
	}

	// Verify defaults spec content
	defaults := result.RepositoryDocs[0].DefaultsSpec
	if defaults.Spec.Visibility == nil || *defaults.Spec.Visibility != "private" {
		t.Errorf("DefaultsSpec.Visibility = %v, want private", defaults.Spec.Visibility)
	}
}

func TestParseRepositorySet_OriginalEntrySpec(t *testing.T) {
	dir := t.TempDir()
	content := `apiVersion: gh-infra/v1
kind: RepositorySet
metadata:
  owner: my-org
defaults:
  spec:
    visibility: private
repositories:
  - name: repo-a
  - name: repo-b
    spec:
      visibility: public
      description: "override desc"
`
	path := filepath.Join(dir, "set.yaml")
	if err := os.WriteFile(path, []byte(content), 0644); err != nil {
		t.Fatal(err)
	}

	result, err := ParseAll(path, fileOpts())
	if err != nil {
		t.Fatalf("ParseAll error: %v", err)
	}

	if len(result.RepositoryDocs) != 2 {
		t.Fatalf("expected 2 RepositoryDocs, got %d", len(result.RepositoryDocs))
	}

	// repo-a: no override → OriginalEntrySpec should have zero-value fields
	docA := result.RepositoryDocs[0]
	if docA.OriginalEntrySpec == nil {
		t.Fatal("repo-a OriginalEntrySpec should not be nil")
	}
	if docA.OriginalEntrySpec.Visibility != nil {
		t.Errorf("repo-a OriginalEntrySpec.Visibility should be nil, got %v", docA.OriginalEntrySpec.Visibility)
	}

	// repo-b: has overrides
	docB := result.RepositoryDocs[1]
	if docB.OriginalEntrySpec == nil {
		t.Fatal("repo-b OriginalEntrySpec should not be nil")
	}
	if docB.OriginalEntrySpec.Visibility == nil || *docB.OriginalEntrySpec.Visibility != "public" {
		t.Errorf("repo-b OriginalEntrySpec.Visibility = %v, want public", docB.OriginalEntrySpec.Visibility)
	}
	if docB.OriginalEntrySpec.Description == nil || *docB.OriginalEntrySpec.Description != "override desc" {
		t.Errorf("repo-b OriginalEntrySpec.Description = %v, want 'override desc'", docB.OriginalEntrySpec.Description)
	}

	// But the merged result for repo-b should have visibility=public (override wins)
	if result.Repositories[1].Spec.Visibility == nil || *result.Repositories[1].Spec.Visibility != "public" {
		t.Errorf("merged repo-b Visibility = %v, want public", result.Repositories[1].Spec.Visibility)
	}
}

func TestRepositorySet_LabelsMerge(t *testing.T) {
	dir := t.TempDir()
	content := `
apiVersion: v1
kind: RepositorySet
metadata:
  owner: org
defaults:
  spec:
    labels:
      - name: kind/bug
        color: d73a4a
        description: A bug
      - name: kind/feature
        color: "425df5"
repositories:
  - name: inherits-labels
    spec:
      description: "inherits default labels"
  - name: overrides-labels
    spec:
      labels:
        - name: custom-label
          color: "FF0000"
`
	path := filepath.Join(dir, "labels.yaml")
	if err := os.WriteFile(path, []byte(content), 0644); err != nil {
		t.Fatal(err)
	}

	repos, err := ParsePath(path)
	if err != nil {
		t.Fatalf("ParsePath error: %v", err)
	}
	if len(repos) != 2 {
		t.Fatalf("expected 2 repos, got %d", len(repos))
	}

	// First repo inherits default labels
	if len(repos[0].Spec.Labels) != 2 {
		t.Errorf("inherits-labels: expected 2 labels, got %d", len(repos[0].Spec.Labels))
	}

	// Second repo merges defaults + its own labels (3 total)
	if len(repos[1].Spec.Labels) != 3 {
		t.Fatalf("overrides-labels: expected 3 labels, got %d", len(repos[1].Spec.Labels))
	}
	labelNames := make(map[string]bool)
	for _, l := range repos[1].Spec.Labels {
		labelNames[l.Name] = true
	}
	for _, want := range []string{"kind/bug", "kind/feature", "custom-label"} {
		if !labelNames[want] {
			t.Errorf("overrides-labels: missing label %q", want)
		}
	}
}

func TestRepositorySet_LabelsMerge_OverrideByName(t *testing.T) {
	dir := t.TempDir()
	content := `
apiVersion: v1
kind: RepositorySet
metadata:
  owner: org
defaults:
  spec:
    labels:
      - name: kind/bug
        color: d73a4a
        description: A bug
      - name: kind/feature
        color: "425df5"
        description: A feature
repositories:
  - name: repo-a
    spec:
      labels:
        - name: kind/bug
          color: "FF0000"
          description: Updated bug description
        - name: custom
          color: "00FF00"
`
	path := filepath.Join(dir, "labels.yaml")
	if err := os.WriteFile(path, []byte(content), 0644); err != nil {
		t.Fatal(err)
	}

	repos, err := ParsePath(path)
	if err != nil {
		t.Fatalf("ParsePath error: %v", err)
	}
	if len(repos) != 1 {
		t.Fatalf("expected 1 repo, got %d", len(repos))
	}

	labels := repos[0].Spec.Labels
	if len(labels) != 3 {
		t.Fatalf("expected 3 labels, got %d", len(labels))
	}

	// kind/bug should be overridden by repo
	if labels[0].Name != "kind/bug" || labels[0].Color != "FF0000" {
		t.Errorf("kind/bug not overridden: got color=%q", labels[0].Color)
	}
	// kind/feature should be inherited from defaults
	if labels[1].Name != "kind/feature" || labels[1].Color != "425df5" {
		t.Errorf("kind/feature not inherited: got %+v", labels[1])
	}
	// custom should be appended
	if labels[2].Name != "custom" || labels[2].Color != "00FF00" {
		t.Errorf("custom not appended: got %+v", labels[2])
	}
}

func TestRepositorySet_BranchProtectionMerge(t *testing.T) {
	dir := t.TempDir()
	content := `
apiVersion: v1
kind: RepositorySet
metadata:
  owner: org
defaults:
  spec:
    branch_protection:
      - pattern: main
        required_reviews: 1
        dismiss_stale_reviews: true
repositories:
  - name: inherits-bp
    spec:
      description: "inherits default branch protection"
  - name: overrides-bp
    spec:
      branch_protection:
        - pattern: main
          required_reviews: 2
        - pattern: release/*
          required_reviews: 1
`
	path := filepath.Join(dir, "bp.yaml")
	if err := os.WriteFile(path, []byte(content), 0644); err != nil {
		t.Fatal(err)
	}

	repos, err := ParsePath(path)
	if err != nil {
		t.Fatalf("ParsePath error: %v", err)
	}
	if len(repos) != 2 {
		t.Fatalf("expected 2 repos, got %d", len(repos))
	}

	// First repo inherits default branch protection
	if len(repos[0].Spec.BranchProtection) != 1 {
		t.Fatalf("inherits-bp: expected 1 rule, got %d", len(repos[0].Spec.BranchProtection))
	}
	if *repos[0].Spec.BranchProtection[0].RequiredReviews != 1 {
		t.Errorf("inherits-bp: expected required_reviews=1, got %d", *repos[0].Spec.BranchProtection[0].RequiredReviews)
	}

	// Second repo: main rule merged (required_reviews overridden, dismiss_stale_reviews inherited)
	bp := repos[1].Spec.BranchProtection
	if len(bp) != 2 {
		t.Fatalf("overrides-bp: expected 2 rules, got %d", len(bp))
	}
	if *bp[0].RequiredReviews != 2 {
		t.Errorf("overrides-bp main: expected required_reviews=2, got %d", *bp[0].RequiredReviews)
	}
	if bp[0].DismissStaleReviews == nil || *bp[0].DismissStaleReviews != true {
		t.Errorf("overrides-bp main: dismiss_stale_reviews should be inherited as true")
	}
	// release/* is new
	if bp[1].Pattern != "release/*" {
		t.Errorf("overrides-bp: expected release/*, got %q", bp[1].Pattern)
	}
}

func TestRepositorySet_RulesetsMerge(t *testing.T) {
	dir := t.TempDir()
	content := `
apiVersion: v1
kind: RepositorySet
metadata:
  owner: org
defaults:
  spec:
    rulesets:
      - name: default-ruleset
        target: branch
        enforcement: active
repositories:
  - name: inherits-rs
    spec:
      description: "inherits default rulesets"
  - name: overrides-rs
    spec:
      rulesets:
        - name: default-ruleset
          target: branch
          enforcement: evaluate
        - name: custom-ruleset
          target: tag
          enforcement: active
`
	path := filepath.Join(dir, "rs.yaml")
	if err := os.WriteFile(path, []byte(content), 0644); err != nil {
		t.Fatal(err)
	}

	repos, err := ParsePath(path)
	if err != nil {
		t.Fatalf("ParsePath error: %v", err)
	}
	if len(repos) != 2 {
		t.Fatalf("expected 2 repos, got %d", len(repos))
	}

	// First repo inherits default rulesets
	if len(repos[0].Spec.Rulesets) != 1 {
		t.Fatalf("inherits-rs: expected 1 ruleset, got %d", len(repos[0].Spec.Rulesets))
	}

	// Second repo: default-ruleset overridden, custom-ruleset appended
	rs := repos[1].Spec.Rulesets
	if len(rs) != 2 {
		t.Fatalf("overrides-rs: expected 2 rulesets, got %d", len(rs))
	}
	if rs[0].Name != "default-ruleset" || *rs[0].Enforcement != "evaluate" {
		t.Errorf("overrides-rs: default-ruleset should have enforcement=evaluate, got %v", rs[0].Enforcement)
	}
	if rs[1].Name != "custom-ruleset" {
		t.Errorf("overrides-rs: expected custom-ruleset, got %q", rs[1].Name)
	}
}

func TestRepositorySet_LabelSyncMerge(t *testing.T) {
	dir := t.TempDir()
	content := `
apiVersion: v1
kind: RepositorySet
metadata:
  owner: org
defaults:
  spec:
    label_sync: mirror
    labels:
      - name: kind/bug
        color: d73a4a
repositories:
  - name: inherits-sync
    spec:
      description: "inherits label_sync from defaults"
  - name: overrides-sync
    spec:
      label_sync: additive
`
	path := filepath.Join(dir, "sync.yaml")
	if err := os.WriteFile(path, []byte(content), 0644); err != nil {
		t.Fatal(err)
	}

	repos, err := ParsePath(path)
	if err != nil {
		t.Fatalf("ParsePath error: %v", err)
	}
	if len(repos) != 2 {
		t.Fatalf("expected 2 repos, got %d", len(repos))
	}

	// First repo inherits mirror from defaults
	if repos[0].Spec.LabelSync == nil || *repos[0].Spec.LabelSync != LabelSyncMirror {
		t.Errorf("inherits-sync: expected mirror, got %v", repos[0].Spec.LabelSync)
	}

	// Second repo overrides to additive
	if repos[1].Spec.LabelSync == nil || *repos[1].Spec.LabelSync != LabelSyncAdditive {
		t.Errorf("overrides-sync: expected additive, got %v", repos[1].Spec.LabelSync)
	}
}

func TestLabelSyncMode(t *testing.T) {
	tests := []struct {
		name  string
		input *string
		want  string
	}{
		{"nil defaults to additive", nil, LabelSyncAdditive},
		{"explicit additive", Ptr(LabelSyncAdditive), LabelSyncAdditive},
		{"explicit mirror", Ptr(LabelSyncMirror), LabelSyncMirror},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got := LabelSyncMode(tt.input)
			if got != tt.want {
				t.Errorf("LabelSyncMode() = %q, want %q", got, tt.want)
			}
		})
	}
}

func TestLabelsReconcileMode(t *testing.T) {
	tests := []struct {
		name      string
		reconcile *RepositoryReconcile
		labelSync *string
		want      string
	}{
		{"nil defaults to additive", nil, nil, CollectionReconcileAdditive},
		{"legacy additive maps to additive", nil, Ptr(LabelSyncAdditive), CollectionReconcileAdditive},
		{"legacy mirror maps to authoritative", nil, Ptr(LabelSyncMirror), CollectionReconcileAuthoritative},
		{"reconcile additive wins", &RepositoryReconcile{Labels: Ptr(CollectionReconcileAdditive)}, Ptr(LabelSyncMirror), CollectionReconcileAdditive},
		{"reconcile authoritative wins", &RepositoryReconcile{Labels: Ptr(CollectionReconcileAuthoritative)}, Ptr(LabelSyncAdditive), CollectionReconcileAuthoritative},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got := LabelsReconcileMode(tt.reconcile, tt.labelSync)
			if got != tt.want {
				t.Errorf("LabelsReconcileMode() = %q, want %q", got, tt.want)
			}
		})
	}
}

func TestLabelSyncValidation(t *testing.T) {
	dir := t.TempDir()
	content := `
apiVersion: v1
kind: Repository
metadata:
  owner: org
  name: repo
spec:
  label_sync: invalid
`
	path := filepath.Join(dir, "invalid.yaml")
	if err := os.WriteFile(path, []byte(content), 0644); err != nil {
		t.Fatal(err)
	}

	_, err := ParsePath(path)
	if err == nil {
		t.Fatal("expected validation error for invalid label_sync value")
	}
}

func TestLabelSyncDeprecationWarning(t *testing.T) {
	dir := t.TempDir()
	content := `
apiVersion: v1
kind: Repository
metadata:
  owner: org
  name: repo
spec:
  label_sync: mirror
  labels: []
`
	path := filepath.Join(dir, "repo.yaml")
	if err := os.WriteFile(path, []byte(content), 0644); err != nil {
		t.Fatal(err)
	}

	result, err := ParseAll(path)
	if err != nil {
		t.Fatalf("ParseAll error: %v", err)
	}
	if len(result.Warnings) != 1 {
		t.Fatalf("expected 1 warning, got %d: %v", len(result.Warnings), result.Warnings)
	}
	if !strings.Contains(result.Warnings[0], `"label_sync" is deprecated`) {
		t.Fatalf("warning = %q, want label_sync deprecation", result.Warnings[0])
	}
}

func TestRepositoryReconcileValidation(t *testing.T) {
	tests := []struct {
		name    string
		content string
		wantErr string
	}{
		{
			name: "invalid reconcile mode",
			content: `
apiVersion: v1
kind: Repository
metadata:
  owner: org
  name: repo
reconcile:
  rulesets: replace
spec:
  rulesets: []
`,
			wantErr: "invalid reconcile.rulesets",
		},
		{
			name: "null rulesets rejected",
			content: `
apiVersion: v1
kind: Repository
metadata:
  owner: org
  name: repo
spec:
  rulesets:
`,
			wantErr: "rulesets must be a sequence",
		},
		{
			name: "null branch protection rejected",
			content: `
apiVersion: v1
kind: Repository
metadata:
  owner: org
  name: repo
spec:
  branch_protection: null
`,
			wantErr: "branch_protection must be a sequence",
		},
		{
			name: "reconcile labels conflicts with label_sync",
			content: `
apiVersion: v1
kind: Repository
metadata:
  owner: org
  name: repo
reconcile:
  labels: authoritative
spec:
  label_sync: mirror
  labels: []
`,
			wantErr: "cannot specify both reconcile.labels and spec.label_sync",
		},
		{
			name: "null secrets rejected",
			content: `
apiVersion: v1
kind: Repository
metadata:
  owner: org
  name: repo
spec:
  secrets:
`,
			wantErr: "secrets must be a sequence",
		},
		{
			name: "null variables rejected",
			content: `
apiVersion: v1
kind: Repository
metadata:
  owner: org
  name: repo
spec:
  variables:
`,
			wantErr: "variables must be a sequence",
		},
		{
			name: "null labels rejected",
			content: `
apiVersion: v1
kind: Repository
metadata:
  owner: org
  name: repo
spec:
  labels:
`,
			wantErr: "labels must be a sequence",
		},
		{
			name: "null topics rejected",
			content: `
apiVersion: v1
kind: Repository
metadata:
  owner: org
  name: repo
spec:
  topics:
`,
			wantErr: "topics must be a sequence",
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			dir := t.TempDir()
			path := filepath.Join(dir, "repo.yaml")
			if err := os.WriteFile(path, []byte(tt.content), 0644); err != nil {
				t.Fatal(err)
			}

			_, err := ParsePath(path)
			if err == nil {
				t.Fatal("expected parse error")
			}
			if !strings.Contains(err.Error(), tt.wantErr) {
				t.Fatalf("error = %v, want substring %q", err, tt.wantErr)
			}
		})
	}
}

func TestRepositoryReconcileWithoutSpecCollectionAllowed(t *testing.T) {
	dir := t.TempDir()
	content := `
apiVersion: v1
kind: Repository
metadata:
  owner: org
  name: repo
reconcile:
  labels: authoritative
  rulesets: authoritative
  branch_protection: authoritative
spec:
  description: repo
`
	path := filepath.Join(dir, "repo.yaml")
	if err := os.WriteFile(path, []byte(content), 0644); err != nil {
		t.Fatal(err)
	}

	repos, err := ParsePath(path)
	if err != nil {
		t.Fatalf("ParsePath error: %v", err)
	}
	if len(repos) != 1 {
		t.Fatalf("expected 1 repo, got %d", len(repos))
	}
	if repos[0].Spec.LabelsSet || repos[0].Spec.RulesetsSet || repos[0].Spec.BranchProtectionSet || repos[0].Spec.TopicsSet {
		t.Fatalf("omitted collections should remain unset: %+v", repos[0].Spec)
	}
}

func TestRepositoryReconcileAuthoritativeEmptyCollection(t *testing.T) {
	dir := t.TempDir()
	content := `
apiVersion: v1
kind: Repository
metadata:
  owner: org
  name: repo
reconcile:
  rulesets: authoritative
spec:
  rulesets: []
`
	path := filepath.Join(dir, "repo.yaml")
	if err := os.WriteFile(path, []byte(content), 0644); err != nil {
		t.Fatal(err)
	}

	repos, err := ParsePath(path)
	if err != nil {
		t.Fatalf("ParsePath error: %v", err)
	}
	if len(repos) != 1 {
		t.Fatalf("expected 1 repo, got %d", len(repos))
	}
	if !repos[0].Spec.RulesetsSet {
		t.Fatal("rulesets presence was not tracked")
	}
	if got := RulesetsReconcileMode(repos[0].Reconcile); got != CollectionReconcileAuthoritative {
		t.Fatalf("rulesets reconcile mode = %q, want %q", got, CollectionReconcileAuthoritative)
	}
	if len(repos[0].Spec.Rulesets) != 0 {
		t.Fatalf("rulesets length = %d, want 0", len(repos[0].Spec.Rulesets))
	}
}

func TestRepositoryReconcileLabelsAuthoritativeEmptyCollection(t *testing.T) {
	dir := t.TempDir()
	content := `
apiVersion: v1
kind: Repository
metadata:
  owner: org
  name: repo
reconcile:
  labels: authoritative
spec:
  labels: []
`
	path := filepath.Join(dir, "repo.yaml")
	if err := os.WriteFile(path, []byte(content), 0644); err != nil {
		t.Fatal(err)
	}

	repos, err := ParsePath(path)
	if err != nil {
		t.Fatalf("ParsePath error: %v", err)
	}
	if len(repos) != 1 {
		t.Fatalf("expected 1 repo, got %d", len(repos))
	}
	if !repos[0].Spec.LabelsSet {
		t.Fatal("labels presence was not tracked")
	}
	if got := LabelsReconcileMode(repos[0].Reconcile, repos[0].Spec.LabelSync); got != CollectionReconcileAuthoritative {
		t.Fatalf("labels reconcile mode = %q, want %q", got, CollectionReconcileAuthoritative)
	}
	if len(repos[0].Spec.Labels) != 0 {
		t.Fatalf("labels length = %d, want 0", len(repos[0].Spec.Labels))
	}
}

func TestRepositorySet_ReconcileMerge(t *testing.T) {
	dir := t.TempDir()
	content := `
apiVersion: v1
kind: RepositorySet
metadata:
  owner: org
defaults:
  reconcile:
    labels: authoritative
    rulesets: authoritative
  spec:
    labels:
      - name: kind/bug
        color: d73a4a
    rulesets:
      - name: protect-main
repositories:
  - name: inherits-reconcile
  - name: overrides-reconcile
    reconcile:
      labels: additive
      rulesets: additive
`
	path := filepath.Join(dir, "reposet.yaml")
	if err := os.WriteFile(path, []byte(content), 0644); err != nil {
		t.Fatal(err)
	}

	repos, err := ParsePath(path)
	if err != nil {
		t.Fatalf("ParsePath error: %v", err)
	}
	if len(repos) != 2 {
		t.Fatalf("expected 2 repos, got %d", len(repos))
	}
	if got := RulesetsReconcileMode(repos[0].Reconcile); got != CollectionReconcileAuthoritative {
		t.Fatalf("repo[0] rulesets reconcile mode = %q, want %q", got, CollectionReconcileAuthoritative)
	}
	if got := RulesetsReconcileMode(repos[1].Reconcile); got != CollectionReconcileAdditive {
		t.Fatalf("repo[1] rulesets reconcile mode = %q, want %q", got, CollectionReconcileAdditive)
	}
	if got := LabelsReconcileMode(repos[0].Reconcile, repos[0].Spec.LabelSync); got != CollectionReconcileAuthoritative {
		t.Fatalf("repo[0] labels reconcile mode = %q, want %q", got, CollectionReconcileAuthoritative)
	}
	if got := LabelsReconcileMode(repos[1].Reconcile, repos[1].Spec.LabelSync); got != CollectionReconcileAdditive {
		t.Fatalf("repo[1] labels reconcile mode = %q, want %q", got, CollectionReconcileAdditive)
	}
}

func TestRepositorySet_MilestonesMerge(t *testing.T) {
	dir := t.TempDir()
	content := `
apiVersion: v1
kind: RepositorySet
metadata:
  owner: org
defaults:
  spec:
    milestones:
      - title: "v1.0"
        state: open
      - title: "v2.0"
        state: open
repositories:
  - name: inherits-milestones
    spec:
      description: "inherits default milestones"
  - name: overrides-milestones
    spec:
      milestones:
        - title: "custom-ms"
          state: closed
`
	path := filepath.Join(dir, "milestones.yaml")
	if err := os.WriteFile(path, []byte(content), 0644); err != nil {
		t.Fatal(err)
	}

	repos, err := ParsePath(path)
	if err != nil {
		t.Fatalf("parse error: %v", err)
	}
	if len(repos) != 2 {
		t.Fatalf("expected 2 repos, got %d", len(repos))
	}

	// First repo inherits default milestones
	if len(repos[0].Spec.Milestones) != 2 {
		t.Errorf("inherits-milestones: expected 2 milestones, got %d", len(repos[0].Spec.Milestones))
	}

	// Second repo overrides with its own milestones (full replacement)
	if len(repos[1].Spec.Milestones) != 1 {
		t.Fatalf("overrides-milestones: expected 1 milestone, got %d", len(repos[1].Spec.Milestones))
	}
	if repos[1].Spec.Milestones[0].Title != "custom-ms" {
		t.Errorf("expected custom-ms, got %q", repos[1].Spec.Milestones[0].Title)
	}
}

func TestMilestoneStateValidation(t *testing.T) {
	dir := t.TempDir()
	content := `
apiVersion: v1
kind: Repository
metadata:
  owner: org
  name: repo
spec:
  milestones:
    - title: "v1.0"
      state: invalid
`
	path := filepath.Join(dir, "invalid.yaml")
	if err := os.WriteFile(path, []byte(content), 0644); err != nil {
		t.Fatal(err)
	}

	_, err := ParsePath(path)
	if err == nil {
		t.Fatal("expected validation error for invalid milestone state value")
	}
}

func TestRepositorySet_SecretsMerge(t *testing.T) {
	dir := t.TempDir()
	content := `
apiVersion: v1
kind: RepositorySet
metadata:
  owner: org
defaults:
  spec:
    secrets:
      - name: DEPLOY_TOKEN
        value: "${ENV_DEPLOY_TOKEN}"
      - name: SLACK_WEBHOOK
        value: "${ENV_SLACK_WEBHOOK}"
repositories:
  - name: inherits-secrets
    spec:
      description: "inherits default secrets"
  - name: adds-secret
    spec:
      secrets:
        - name: EXTRA_TOKEN
          value: "${ENV_EXTRA_TOKEN}"
  - name: overrides-secret
    spec:
      secrets:
        - name: DEPLOY_TOKEN
          value: "${ENV_CUSTOM_TOKEN}"
`
	path := filepath.Join(dir, "secrets.yaml")
	if err := os.WriteFile(path, []byte(content), 0644); err != nil {
		t.Fatal(err)
	}

	repos, err := ParsePath(path)
	if err != nil {
		t.Fatalf("ParsePath error: %v", err)
	}
	if len(repos) != 3 {
		t.Fatalf("expected 3 repos, got %d", len(repos))
	}

	// inherits-secrets: should have both default secrets
	if len(repos[0].Spec.Secrets) != 2 {
		t.Errorf("inherits-secrets: expected 2 secrets, got %d", len(repos[0].Spec.Secrets))
	}

	// adds-secret: should have defaults + new secret (3 total)
	if len(repos[1].Spec.Secrets) != 3 {
		t.Fatalf("adds-secret: expected 3 secrets, got %d", len(repos[1].Spec.Secrets))
	}
	for _, s := range repos[1].Spec.Secrets {
		switch s.Name {
		case "DEPLOY_TOKEN":
			if s.Value != "${ENV_DEPLOY_TOKEN}" {
				t.Errorf("adds-secret: DEPLOY_TOKEN value = %q, want ${ENV_DEPLOY_TOKEN} (inherited)", s.Value)
			}
		case "SLACK_WEBHOOK":
			if s.Value != "${ENV_SLACK_WEBHOOK}" {
				t.Errorf("adds-secret: SLACK_WEBHOOK value = %q, want ${ENV_SLACK_WEBHOOK} (inherited)", s.Value)
			}
		case "EXTRA_TOKEN":
			if s.Value != "${ENV_EXTRA_TOKEN}" {
				t.Errorf("adds-secret: EXTRA_TOKEN value = %q, want ${ENV_EXTRA_TOKEN}", s.Value)
			}
		default:
			t.Errorf("adds-secret: unexpected secret %q", s.Name)
		}
	}

	// overrides-secret: DEPLOY_TOKEN replaced, SLACK_WEBHOOK inherited (2 total)
	if len(repos[2].Spec.Secrets) != 2 {
		t.Fatalf("overrides-secret: expected 2 secrets, got %d", len(repos[2].Spec.Secrets))
	}
	for _, s := range repos[2].Spec.Secrets {
		switch s.Name {
		case "DEPLOY_TOKEN":
			if s.Value != "${ENV_CUSTOM_TOKEN}" {
				t.Errorf("overrides-secret: DEPLOY_TOKEN value = %q, want ${ENV_CUSTOM_TOKEN}", s.Value)
			}
		case "SLACK_WEBHOOK":
			if s.Value != "${ENV_SLACK_WEBHOOK}" {
				t.Errorf("overrides-secret: SLACK_WEBHOOK value = %q, want ${ENV_SLACK_WEBHOOK} (inherited)", s.Value)
			}
		default:
			t.Errorf("overrides-secret: unexpected secret %q", s.Name)
		}
	}
}

func TestRepositorySet_VariablesMerge(t *testing.T) {
	dir := t.TempDir()
	content := `
apiVersion: v1
kind: RepositorySet
metadata:
  owner: org
defaults:
  spec:
    variables:
      - name: APP_ENV
        value: production
      - name: REGION
        value: us-east-1
repositories:
  - name: inherits-variables
    spec:
      description: "inherits default variables"
  - name: adds-variable
    spec:
      variables:
        - name: EXTRA_VAR
          value: custom-value
  - name: overrides-variable
    spec:
      variables:
        - name: REGION
          value: eu-west-1
`
	path := filepath.Join(dir, "variables.yaml")
	if err := os.WriteFile(path, []byte(content), 0644); err != nil {
		t.Fatal(err)
	}

	repos, err := ParsePath(path)
	if err != nil {
		t.Fatalf("ParsePath error: %v", err)
	}
	if len(repos) != 3 {
		t.Fatalf("expected 3 repos, got %d", len(repos))
	}

	// inherits-variables: should have both default variables
	if len(repos[0].Spec.Variables) != 2 {
		t.Errorf("inherits-variables: expected 2 variables, got %d", len(repos[0].Spec.Variables))
	}

	// adds-variable: defaults + new variable (3 total)
	if len(repos[1].Spec.Variables) != 3 {
		t.Fatalf("adds-variable: expected 3 variables, got %d", len(repos[1].Spec.Variables))
	}
	for _, v := range repos[1].Spec.Variables {
		switch v.Name {
		case "APP_ENV":
			if v.Value != "production" {
				t.Errorf("adds-variable: APP_ENV value = %q, want production (inherited)", v.Value)
			}
		case "REGION":
			if v.Value != "us-east-1" {
				t.Errorf("adds-variable: REGION value = %q, want us-east-1 (inherited)", v.Value)
			}
		case "EXTRA_VAR":
			if v.Value != "custom-value" {
				t.Errorf("adds-variable: EXTRA_VAR value = %q, want custom-value", v.Value)
			}
		default:
			t.Errorf("adds-variable: unexpected variable %q", v.Name)
		}
	}

	// overrides-variable: REGION replaced (eu-west-1), APP_ENV inherited (2 total)
	if len(repos[2].Spec.Variables) != 2 {
		t.Fatalf("overrides-variable: expected 2 variables, got %d", len(repos[2].Spec.Variables))
	}
	for _, v := range repos[2].Spec.Variables {
		if v.Name == "REGION" && v.Value != "eu-west-1" {
			t.Errorf("overrides-variable: REGION value = %q, want eu-west-1", v.Value)
		}
		if v.Name == "APP_ENV" && v.Value != "production" {
			t.Errorf("overrides-variable: APP_ENV value = %q, want production (inherited)", v.Value)
		}
	}
}

func TestRepositorySet_VariablesMerge_OverrideByName(t *testing.T) {
	dir := t.TempDir()
	content := `
apiVersion: v1
kind: RepositorySet
metadata:
  owner: org
defaults:
  spec:
    variables:
      - name: DEFAULT_VAR_A
        value: value-a
      - name: DEFAULT_VAR_B
        value: value-b
repositories:
  - name: repo-a
    spec:
      variables:
        - name: DEFAULT_VAR_A
          value: overridden-a
        - name: NEW_VAR
          value: new-value
`
	path := filepath.Join(dir, "variables.yaml")
	if err := os.WriteFile(path, []byte(content), 0644); err != nil {
		t.Fatal(err)
	}

	repos, err := ParsePath(path)
	if err != nil {
		t.Fatalf("ParsePath error: %v", err)
	}
	if len(repos) != 1 {
		t.Fatalf("expected 1 repo, got %d", len(repos))
	}

	vars := repos[0].Spec.Variables
	if len(vars) != 3 {
		t.Fatalf("expected 3 variables, got %d", len(vars))
	}

	if vars[0].Name != "DEFAULT_VAR_A" || vars[0].Value != "overridden-a" {
		t.Errorf("DEFAULT_VAR_A not overridden: got name=%q value=%q", vars[0].Name, vars[0].Value)
	}
	if vars[1].Name != "DEFAULT_VAR_B" || vars[1].Value != "value-b" {
		t.Errorf("DEFAULT_VAR_B not inherited: got %+v", vars[1])
	}
	if vars[2].Name != "NEW_VAR" || vars[2].Value != "new-value" {
		t.Errorf("NEW_VAR not appended: got %+v", vars[2])
	}
}

func TestRepositorySet_SecretsMerge_OverrideByName(t *testing.T) {
	dir := t.TempDir()
	content := `
apiVersion: v1
kind: RepositorySet
metadata:
  owner: org
defaults:
  spec:
    secrets:
      - name: DEFAULT_SECRET_A
        value: value-a
      - name: DEFAULT_SECRET_B
        value: value-b
repositories:
  - name: repo-a
    spec:
      secrets:
        - name: DEFAULT_SECRET_A
          value: overridden-a
        - name: NEW_SECRET
          value: new-value
`
	path := filepath.Join(dir, "secrets.yaml")
	if err := os.WriteFile(path, []byte(content), 0644); err != nil {
		t.Fatal(err)
	}

	repos, err := ParsePath(path)
	if err != nil {
		t.Fatalf("ParsePath error: %v", err)
	}
	if len(repos) != 1 {
		t.Fatalf("expected 1 repo, got %d", len(repos))
	}

	secrets := repos[0].Spec.Secrets
	if len(secrets) != 3 {
		t.Fatalf("expected 3 secrets, got %d", len(secrets))
	}

	// DEFAULT_SECRET_A overridden (value changed)
	if secrets[0].Name != "DEFAULT_SECRET_A" || secrets[0].Value != "overridden-a" {
		t.Errorf("DEFAULT_SECRET_A not overridden: got name=%q value=%q", secrets[0].Name, secrets[0].Value)
	}
	// DEFAULT_SECRET_B inherited from defaults
	if secrets[1].Name != "DEFAULT_SECRET_B" || secrets[1].Value != "value-b" {
		t.Errorf("DEFAULT_SECRET_B not inherited: got %+v", secrets[1])
	}
	// NEW_SECRET appended
	if secrets[2].Name != "NEW_SECRET" || secrets[2].Value != "new-value" {
		t.Errorf("NEW_SECRET not appended: got %+v", secrets[2])
	}
}

func TestMergeBranchProtectionEntry_StatusChecksKeepDefaultContexts(t *testing.T) {
	base := BranchProtection{Pattern: "main", RequireStatusChecks: &StatusChecks{Strict: false, Contexts: []string{"ci"}}}
	got := MergeBranchProtection(base, BranchProtection{Pattern: "main", RequireStatusChecks: &StatusChecks{Strict: true}})
	if !got.RequireStatusChecks.Strict || len(got.RequireStatusChecks.Contexts) != 1 || got.RequireStatusChecks.Contexts[0] != "ci" {
		t.Errorf("status checks = %+v, want strict from the entry and contexts from defaults", got.RequireStatusChecks)
	}
	got = MergeBranchProtection(base, BranchProtection{Pattern: "main", RequireStatusChecks: &StatusChecks{Contexts: []string{"build"}}})
	if len(got.RequireStatusChecks.Contexts) != 1 || got.RequireStatusChecks.Contexts[0] != "build" {
		t.Errorf("contexts = %v, want the entry's", got.RequireStatusChecks.Contexts)
	}
}

func TestMergeSelectedActions_EmptyPatternsClearDefaults(t *testing.T) {
	base := &SelectedActions{PatternsAllowed: []string{"octo/*"}}
	if got := mergeSelectedActions(base, &SelectedActions{PatternsAllowed: []string{}}); got.PatternsAllowed == nil || len(got.PatternsAllowed) != 0 {
		t.Errorf("patterns = %v, want [] to clear the defaults", got.PatternsAllowed)
	}
	if got := mergeSelectedActions(base, &SelectedActions{}); len(got.PatternsAllowed) != 1 {
		t.Errorf("patterns = %v, want the defaults kept when omitted", got.PatternsAllowed)
	}
}

func TestRepositorySet_EmptyCollectionsDoNotInheritDefaults(t *testing.T) {
	dir := t.TempDir()
	content := `
apiVersion: v1
kind: RepositorySet
metadata:
  owner: org
defaults:
  spec:
    labels:
      - name: bug
        color: d73a4a
    rulesets:
      - name: main
        rules:
          deletion: true
    branch_protection:
      - pattern: main
        required_reviews: 1
    secrets:
      - name: TOKEN
        value: x
    variables:
      - name: ENV
        value: prod
    milestones:
      - title: v1
repositories:
  - name: inherit
    spec:
      description: inherits everything
  - name: none
    spec:
      labels: []
      rulesets: []
      branch_protection: []
      secrets: []
      variables: []
      milestones: []
  - name: merged
    spec:
      labels:
        - name: extra
          color: ffffff
`
	path := filepath.Join(dir, "set.yaml")
	if err := os.WriteFile(path, []byte(content), 0644); err != nil {
		t.Fatal(err)
	}
	repos, err := ParsePath(path)
	if err != nil {
		t.Fatal(err)
	}
	inherit, none, merged := repos[0].Spec, repos[1].Spec, repos[2].Spec

	if len(inherit.Labels) != 1 || len(inherit.Rulesets) != 1 || len(inherit.BranchProtection) != 1 ||
		len(inherit.Secrets) != 1 || len(inherit.Variables) != 1 || len(inherit.Milestones) != 1 {
		t.Errorf("omitted collections should inherit the defaults: %+v", inherit)
	}
	if len(none.Labels)+len(none.Rulesets)+len(none.BranchProtection)+len(none.Secrets)+len(none.Variables)+len(none.Milestones) != 0 {
		t.Errorf("[] should not inherit the defaults: %+v", none)
	}
	if !none.LabelsSet || !none.RulesetsSet || !none.BranchProtectionSet || !none.SecretsSet || !none.VariablesSet || !none.MilestonesSet {
		t.Errorf("[] collections should stay set: %+v", none)
	}
	if len(merged.Labels) != 2 {
		t.Errorf("a non-empty list should be merged with the defaults, got %+v", merged.Labels)
	}
}

func TestRepositorySet_EmptyAuthoritativeOverrideWarns(t *testing.T) {
	dir := t.TempDir()
	content := `
apiVersion: v1
kind: RepositorySet
metadata:
  owner: org
defaults:
  reconcile:
    labels: authoritative
  spec:
    labels:
      - name: bug
        color: d73a4a
    rulesets:
      - name: main
        rules:
          deletion: true
repositories:
  - name: none
    spec:
      labels: []
      rulesets: []
`
	path := filepath.Join(dir, "set.yaml")
	if err := os.WriteFile(path, []byte(content), 0644); err != nil {
		t.Fatal(err)
	}
	result, err := ParseAll(path)
	if err != nil {
		t.Fatal(err)
	}
	var labels, rulesets bool
	for _, w := range result.Warnings {
		if strings.Contains(w, "org/none: labels: []") && strings.Contains(w, "every label") {
			labels = true
		}
		if strings.Contains(w, "rulesets: []") {
			rulesets = true
		}
	}
	if !labels {
		t.Errorf("expected a warning for labels: [] under authoritative, got %v", result.Warnings)
	}
	if rulesets {
		t.Errorf("rulesets are additive here, no warning expected, got %v", result.Warnings)
	}
}

func TestRepository_NullMilestonesRejected(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "repo.yaml")
	content := "apiVersion: v1\nkind: Repository\nmetadata:\n  owner: org\n  name: repo\nspec:\n  milestones:\n"
	if err := os.WriteFile(path, []byte(content), 0644); err != nil {
		t.Fatal(err)
	}
	if _, err := ParsePath(path); err == nil || !strings.Contains(err.Error(), "milestones must be a sequence") {
		t.Errorf("err = %v", err)
	}
}

func TestLabels_NamesDifferingOnlyInCase(t *testing.T) {
	parse := func(t *testing.T, content string) ([]*Repository, error) {
		t.Helper()
		path := filepath.Join(t.TempDir(), "labels.yaml")
		if err := os.WriteFile(path, []byte(content), 0644); err != nil {
			t.Fatal(err)
		}
		return ParsePath(path)
	}

	for _, tt := range []struct {
		name    string
		content string
	}{
		{"repository", `
apiVersion: v1
kind: Repository
metadata:
  owner: org
  name: repo
spec:
  labels:
    - name: Bug
      color: d73a4a
    - name: bug
      color: d73a4a
`},
		{"defaults", `
apiVersion: v1
kind: RepositorySet
metadata:
  owner: org
defaults:
  spec:
    labels:
      - name: Bug
        color: d73a4a
      - name: bug
        color: d73a4a
repositories:
  - name: repo
`},
		{"entry", `
apiVersion: v1
kind: RepositorySet
metadata:
  owner: org
repositories:
  - name: repo
    spec:
      labels:
        - name: Bug
          color: d73a4a
        - name: bug
          color: d73a4a
`},
	} {
		t.Run(tt.name, func(t *testing.T) {
			_, err := parse(t, tt.content)
			if err == nil || !strings.Contains(err.Error(), "same label on GitHub") {
				t.Errorf("expected a same-label error, got %v", err)
			}
		})
	}

	t.Run("entry overrides defaults by name ignoring case", func(t *testing.T) {
		repos, err := parse(t, `
apiVersion: v1
kind: RepositorySet
metadata:
  owner: org
defaults:
  spec:
    labels:
      - name: bug
        color: d73a4a
repositories:
  - name: repo
    spec:
      labels:
        - name: Bug
          color: ff0000
`)
		if err != nil {
			t.Fatal(err)
		}
		labels := repos[0].Spec.Labels
		if len(labels) != 1 || labels[0].Name != "Bug" || labels[0].Color != "ff0000" {
			t.Errorf("labels = %+v, want one label Bug ff0000", labels)
		}
	})
}

// A label needs a name and a color: without one, apply would create a label
// named "" or set its color to "".
func TestLabels_RequireNameAndColor(t *testing.T) {
	parse := func(t *testing.T, content string) ([]*Repository, error) {
		t.Helper()
		path := filepath.Join(t.TempDir(), "labels.yaml")
		if err := os.WriteFile(path, []byte(content), 0644); err != nil {
			t.Fatal(err)
		}
		return ParsePath(path)
	}

	for _, tt := range []struct {
		name, content, want string
	}{
		{"without color", `
apiVersion: v1
kind: Repository
metadata:
  name: repo
  owner: org
spec:
  labels:
    - name: kind/bug
`, "repo: spec.labels[0]: color is required"},
		{"without name", `
apiVersion: v1
kind: Repository
metadata:
  name: repo
  owner: org
spec:
  labels:
    - name: kind/bug
      color: d73a4a
    - color: d73a4a
`, "repo: spec.labels[1]: name is required"},
		{"in defaults", `
apiVersion: v1
kind: RepositorySet
metadata:
  owner: org
defaults:
  spec:
    labels:
      - name: kind/bug
repositories:
  - name: repo
`, "defaults.spec.labels[0]: color is required"},
		{"in an entry", `
apiVersion: v1
kind: RepositorySet
metadata:
  owner: org
repositories:
  - name: repo
    spec:
      labels:
        - color: d73a4a
`, "repo: spec.labels[0]: name is required"},
	} {
		t.Run(tt.name, func(t *testing.T) {
			_, err := parse(t, tt.content)
			if err == nil || !strings.Contains(err.Error(), tt.want) {
				t.Errorf("expected %q, got %v", tt.want, err)
			}
		})
	}
}

func TestParseFileSet_DuplicateRepository(t *testing.T) {
	dir := t.TempDir()
	content := `
apiVersion: v1
kind: FileSet
metadata:
  owner: org
spec:
  repositories:
    - repo-a
    - name: repo-a
      overrides:
        - path: .github/ci.yml
          content: "custom ci"
  files:
    - path: .github/ci.yml
      content: "name: CI"
`
	path := filepath.Join(dir, "fileset.yaml")
	if err := os.WriteFile(path, []byte(content), 0644); err != nil {
		t.Fatal(err)
	}

	_, err := ParseAll(path, fileOpts())
	if err == nil {
		t.Fatal("expected an error for a repository listed twice")
	}
	if !strings.Contains(err.Error(), "duplicate name") {
		t.Errorf("unexpected error: %v", err)
	}
}

func TestRepositorySet_ForkPRWorkflowsMerge(t *testing.T) {
	dir := t.TempDir()
	content := `apiVersion: gh-infra/v1
kind: RepositorySet
metadata:
  owner: org
defaults:
  spec:
    visibility: private
    actions:
      enabled: true
      fork_pr_workflows:
        run_workflows_from_fork_pull_requests: true
        send_secrets_and_variables: false
repositories:
  - name: defaults-only
  - name: override-one
    spec:
      actions:
        fork_pr_workflows:
          send_secrets_and_variables: true
`
	path := filepath.Join(dir, "fork.yaml")
	if err := os.WriteFile(path, []byte(content), 0644); err != nil {
		t.Fatal(err)
	}
	repos, err := ParsePath(path)
	if err != nil {
		t.Fatal(err)
	}
	for name, wantSecrets := range map[string]bool{"defaults-only": false, "override-one": true} {
		for _, r := range repos {
			if r.Metadata.Name != name {
				continue
			}
			f := r.Spec.Actions.ForkPRWorkflows
			if f == nil || f.RunWorkflowsFromForkPullRequests == nil || !*f.RunWorkflowsFromForkPullRequests {
				t.Errorf("%s: run_workflows_from_fork_pull_requests = %+v, want true from the defaults", name, f)
			}
			if f == nil || f.SendSecretsAndVariables == nil || *f.SendSecretsAndVariables != wantSecrets {
				t.Errorf("%s: send_secrets_and_variables = %+v, want %v", name, f, wantSecrets)
			}
		}
	}
}

// CheckRepositories reads the one document as ParseAll does, whatever the
// others are, and gives the reason without the file.
func TestCheckRepositories(t *testing.T) {
	const fileSet = "apiVersion: gh-infra/v1\nkind: FileSet\nmetadata: {owner: o}\nspec:\n  repositories: [r]\n  files: [{path: a, content: x}]\n"
	const set = "apiVersion: gh-infra/v1\nkind: RepositorySet\nmetadata: {owner: o}\ndefaults:\n  spec: {actions: {enabled: true, allowed_actions: selected, selected_actions: {verified_allowed: true}}}\nrepositories:\n  - name: r\n"
	const invalid = set + "    spec: {actions: {allowed_actions: all}}\n"
	for _, tt := range []struct {
		name, data string
		index      int
		wantErr    string
	}{
		{name: "valid", data: set},
		{name: "invalid", data: invalid, wantErr: "r: actions.selected_actions can only be used when"},
		{name: "after another kind and an empty document", data: fileSet + "---\n# nothing\n---\n" + invalid, index: 2, wantErr: "r: actions.selected_actions"},
		{name: "another document is invalid", data: set + "---\n" + invalid},
		{name: "no such document", data: set, index: 3, wantErr: "document 4"},
	} {
		t.Run(tt.name, func(t *testing.T) {
			err := CheckRepositories([]byte(tt.data), tt.index)
			if tt.wantErr == "" {
				if err != nil {
					t.Errorf("error = %v, want none", err)
				}
				return
			}
			if err == nil || !strings.HasPrefix(err.Error(), tt.wantErr) {
				t.Errorf("error = %v, want %q", err, tt.wantErr)
			}
		})
	}
}
