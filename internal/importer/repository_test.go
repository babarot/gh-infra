package importer

import (
	"os"
	"path/filepath"
	"reflect"
	"slices"
	"strings"
	"testing"

	"github.com/babarot/gh-infra/internal/manifest"

	"github.com/babarot/go-yaml/v2/parser"
)

func TestPlanRepository_NoDiff(t *testing.T) {
	local := manifest.RepositorySpec{
		Description: manifest.Ptr("my repo"),
		Visibility:  manifest.Ptr("public"),
		Topics:      []string{"go", "cli"},
	}
	imported := manifest.Repository{
		Spec: manifest.RepositorySpec{
			Description: manifest.Ptr("my repo"),
			Visibility:  manifest.Ptr("public"),
			Topics:      []string{"cli", "go"}, // same set, different order
		},
	}

	doc := &manifest.RepositoryDocument{
		Resource:   &manifest.Repository{Spec: local},
		SourcePath: "/tmp/test.yaml",
		DocIndex:   0,
	}

	yamlData := []byte(`apiVersion: gh-infra/v1
kind: Repository
metadata:
  name: test
  owner: org
spec:
  description: my repo
  visibility: public
  topics:
    - go
    - cli
`)

	rp, err := DiffRepository(DiffInput{
		Repos:         []*manifest.RepositoryDocument{doc},
		Imported:      &imported,
		ManifestBytes: map[string][]byte{"/tmp/test.yaml": yamlData},
	})
	if err != nil {
		t.Fatalf("PlanRepository error: %v", err)
	}
	if rp.HasChanges() {
		t.Errorf("expected no changes, got %d diffs: %+v", len(rp.Diffs), rp.Diffs)
	}
}

func TestPlanRepository_ScalarDiff(t *testing.T) {
	local := manifest.RepositorySpec{
		Description: manifest.Ptr("old desc"),
		Visibility:  manifest.Ptr("private"),
	}
	imported := manifest.Repository{
		Spec: manifest.RepositorySpec{
			Description: manifest.Ptr("new desc"),
			Visibility:  manifest.Ptr("public"),
		},
	}

	doc := &manifest.RepositoryDocument{
		Resource:   &manifest.Repository{Spec: local},
		SourcePath: "/tmp/test.yaml",
		DocIndex:   0,
	}

	yamlData := []byte(`apiVersion: gh-infra/v1
kind: Repository
metadata:
  name: test
  owner: org
spec:
  description: old desc
  visibility: private
`)

	rp, err := DiffRepository(DiffInput{
		Repos:         []*manifest.RepositoryDocument{doc},
		Imported:      &imported,
		ManifestBytes: map[string][]byte{"/tmp/test.yaml": yamlData},
	})
	if err != nil {
		t.Fatalf("PlanRepository error: %v", err)
	}
	if !rp.HasChanges() {
		t.Fatal("expected changes")
	}

	found := make(map[string]bool)
	for _, d := range rp.Diffs {
		found[d.Field] = true
	}
	if !found["description"] {
		t.Error("expected diff for description")
	}
	if !found["visibility"] {
		t.Error("expected diff for visibility")
	}
}

func TestPlanRepository_TopicsDiff(t *testing.T) {
	local := manifest.RepositorySpec{
		Topics: []string{"go"},
	}
	imported := manifest.Repository{
		Spec: manifest.RepositorySpec{
			Topics: []string{"go", "cli"},
		},
	}

	doc := &manifest.RepositoryDocument{
		Resource:   &manifest.Repository{Spec: local},
		SourcePath: "/tmp/test.yaml",
		DocIndex:   0,
	}

	yamlData := []byte(`apiVersion: gh-infra/v1
kind: Repository
metadata:
  name: test
  owner: org
spec:
  topics:
    - go
`)

	rp, err := DiffRepository(DiffInput{
		Repos:         []*manifest.RepositoryDocument{doc},
		Imported:      &imported,
		ManifestBytes: map[string][]byte{"/tmp/test.yaml": yamlData},
	})
	if err != nil {
		t.Fatalf("PlanRepository error: %v", err)
	}

	found := false
	for _, d := range rp.Diffs {
		if d.Field == "topics" {
			found = true
		}
	}
	if !found {
		t.Error("expected diff for topics")
	}
}

func TestPlanRepository_FeaturesDiff(t *testing.T) {
	local := manifest.RepositorySpec{
		Features: &manifest.Features{
			Issues: manifest.Ptr(true),
			Wiki:   manifest.Ptr(true),
		},
	}
	imported := manifest.Repository{
		Spec: manifest.RepositorySpec{
			Features: &manifest.Features{
				Issues: manifest.Ptr(true),
				Wiki:   manifest.Ptr(false), // changed
			},
		},
	}

	doc := &manifest.RepositoryDocument{
		Resource:   &manifest.Repository{Spec: local},
		SourcePath: "/tmp/test.yaml",
		DocIndex:   0,
	}

	yamlData := []byte(`apiVersion: gh-infra/v1
kind: Repository
metadata:
  name: test
  owner: org
spec:
  features:
    issues: true
    wiki: true
`)

	rp, err := DiffRepository(DiffInput{
		Repos:         []*manifest.RepositoryDocument{doc},
		Imported:      &imported,
		ManifestBytes: map[string][]byte{"/tmp/test.yaml": yamlData},
	})
	if err != nil {
		t.Fatalf("PlanRepository error: %v", err)
	}

	found := false
	for _, d := range rp.Diffs {
		if d.Field == "features.wiki" {
			found = true
		}
	}
	if !found {
		t.Error("expected diff for features.wiki")
	}

	// features.issues should NOT have a diff (unchanged)
	for _, d := range rp.Diffs {
		if d.Field == "features.issues" {
			t.Error("features.issues should not have a diff (unchanged)")
		}
	}
}

func TestPlanRepository_SecuritySettingsDiff(t *testing.T) {
	local := manifest.RepositorySpec{
		ReleaseImmutability: manifest.Ptr(false),
		Security: &manifest.Security{
			VulnerabilityAlerts: manifest.Ptr(false),
		},
	}
	imported := manifest.Repository{
		Spec: manifest.RepositorySpec{
			ReleaseImmutability: manifest.Ptr(true),
			Security: &manifest.Security{
				VulnerabilityAlerts: manifest.Ptr(true),
			},
		},
	}

	doc := &manifest.RepositoryDocument{
		Resource:   &manifest.Repository{Spec: local},
		SourcePath: "/tmp/test.yaml",
		DocIndex:   0,
	}

	yamlData := []byte(`apiVersion: gh-infra/v1
kind: Repository
metadata:
  name: test
  owner: org
spec:
  release_immutability: false
  security:
    vulnerability_alerts: false
`)

	mb := map[string][]byte{"/tmp/test.yaml": yamlData}
	rp, err := DiffRepository(DiffInput{
		Repos:         []*manifest.RepositoryDocument{doc},
		Imported:      &imported,
		ManifestBytes: mb,
	})
	if err != nil {
		t.Fatalf("DiffRepository error: %v", err)
	}

	found := make(map[string]bool)
	for _, d := range rp.Diffs {
		found[d.Field] = true
	}
	if !found["release_immutability"] {
		t.Error("expected diff for release_immutability")
	}
	if !found["security.vulnerability_alerts"] {
		t.Error("expected diff for security.vulnerability_alerts")
	}

	updated := string(mb["/tmp/test.yaml"])
	if !strings.Contains(updated, "release_immutability: true") {
		t.Errorf("expected manifest to be patched to release_immutability: true, got:\n%s", updated)
	}
	if !strings.Contains(updated, "vulnerability_alerts: true") {
		t.Errorf("expected manifest to be patched to vulnerability_alerts: true, got:\n%s", updated)
	}
}

func TestPlanRepository_ManifestBytesUpdated(t *testing.T) {
	local := manifest.RepositorySpec{
		Description: manifest.Ptr("old"),
	}
	imported := manifest.Repository{
		Spec: manifest.RepositorySpec{
			Description: manifest.Ptr("new"),
		},
	}

	doc := &manifest.RepositoryDocument{
		Resource:   &manifest.Repository{Spec: local},
		SourcePath: "/tmp/test.yaml",
		DocIndex:   0,
	}

	yamlData := []byte(`apiVersion: gh-infra/v1
kind: Repository
metadata:
  name: test
  owner: org
spec:
  description: old
`)

	mb := map[string][]byte{"/tmp/test.yaml": yamlData}
	_, err := DiffRepository(DiffInput{
		Repos:         []*manifest.RepositoryDocument{doc},
		Imported:      &imported,
		ManifestBytes: mb,
	})
	if err != nil {
		t.Fatalf("PlanRepository error: %v", err)
	}

	// manifestBytes should be updated in-place
	updated := string(mb["/tmp/test.yaml"])
	if updated == string(yamlData) {
		t.Error("manifestBytes should have been updated")
	}
}

func TestDiffRepository_PatchesOnlyChangedFields(t *testing.T) {
	local := manifest.RepositorySpec{
		Topics: []string{"gist", "go", "cli", "gist-editor"},
		Features: &manifest.Features{
			Issues:      manifest.Ptr(true),
			Wiki:        manifest.Ptr(false),
			Projects:    manifest.Ptr(false),
			Discussions: manifest.Ptr(false),
		},
		MergeStrategy: &manifest.MergeStrategy{
			AllowSquashMerge:         manifest.Ptr(true),
			AllowMergeCommit:         manifest.Ptr(true),
			AllowRebaseMerge:         manifest.Ptr(false),
			AllowUpdateBranch:        manifest.Ptr(false),
			AutoDeleteHeadBranches:   manifest.Ptr(true),
			SquashMergeCommitTitle:   manifest.Ptr("COMMIT_OR_PR_TITLE"),
			SquashMergeCommitMessage: manifest.Ptr("COMMIT_MESSAGES"),
			MergeCommitTitle:         manifest.Ptr("PR_TITLE"),
			MergeCommitMessage:       manifest.Ptr("PR_BODY"),
		},
	}
	imported := manifest.Repository{
		Spec: manifest.RepositorySpec{
			Topics: []string{"go", "cli", "gist-editor", "gist"},
			Features: &manifest.Features{
				Issues:      manifest.Ptr(true),
				Wiki:        manifest.Ptr(false),
				Projects:    manifest.Ptr(false),
				Discussions: manifest.Ptr(false),
			},
			MergeStrategy: &manifest.MergeStrategy{
				AllowSquashMerge:         manifest.Ptr(true),
				AllowMergeCommit:         manifest.Ptr(true),
				AllowRebaseMerge:         manifest.Ptr(false),
				AllowUpdateBranch:        manifest.Ptr(true),
				AutoDeleteHeadBranches:   manifest.Ptr(true),
				SquashMergeCommitTitle:   manifest.Ptr("COMMIT_OR_PR_TITLE"),
				SquashMergeCommitMessage: manifest.Ptr("COMMIT_MESSAGES"),
				MergeCommitTitle:         manifest.Ptr("MERGE_MESSAGE"),
				MergeCommitMessage:       manifest.Ptr("PR_TITLE"),
			},
		},
	}

	doc := &manifest.RepositoryDocument{
		Resource:   &manifest.Repository{Spec: local},
		SourcePath: "/tmp/test.yaml",
		DocIndex:   0,
	}

	yamlData := []byte(`apiVersion: gh-infra/v1
kind: Repository
metadata:
  name: test
  owner: org
spec:
  topics: [gist, go, cli, gist-editor]
  features:
    issues: true
    wiki: false
    projects: false
    discussions: false
  merge_strategy:
    allow_squash_merge: true
    allow_merge_commit: true
    allow_rebase_merge: false
    allow_update_branch: false
    auto_delete_head_branches: true
    merge_commit_title: PR_TITLE
    merge_commit_message: PR_BODY
    squash_merge_commit_title: COMMIT_OR_PR_TITLE
    squash_merge_commit_message: COMMIT_MESSAGES
`)

	mb := map[string][]byte{"/tmp/test.yaml": yamlData}
	_, err := DiffRepository(DiffInput{
		Repos:         []*manifest.RepositoryDocument{doc},
		Imported:      &imported,
		ManifestBytes: mb,
	})
	if err != nil {
		t.Fatalf("DiffRepository error: %v", err)
	}

	updated := string(mb["/tmp/test.yaml"])
	if !strings.Contains(updated, "allow_update_branch: true") {
		t.Fatalf("expected allow_update_branch to be updated:\n%s", updated)
	}
	if !strings.Contains(updated, "merge_commit_title: MERGE_MESSAGE") {
		t.Fatalf("expected merge_commit_title to be updated:\n%s", updated)
	}
	if !strings.Contains(updated, "merge_commit_message: PR_TITLE") {
		t.Fatalf("expected merge_commit_message to be updated:\n%s", updated)
	}
	if !strings.Contains(updated, "topics: [gist, go, cli, gist-editor]") {
		t.Fatalf("expected topics formatting/order to be preserved:\n%s", updated)
	}
	if !strings.Contains(updated, "wiki: false") {
		t.Fatalf("expected unchanged features.wiki to remain untouched:\n%s", updated)
	}
	if strings.Contains(updated, "- gist") {
		t.Fatalf("expected topics flow style to be preserved without rewrite:\n%s", updated)
	}
}

func TestDiffRepository_SelectedActionsDescriptorPatch(t *testing.T) {
	local := manifest.RepositorySpec{
		Actions: &manifest.Actions{
			Enabled: manifest.Ptr(true),
			SelectedActions: &manifest.SelectedActions{
				GithubOwnedAllowed: manifest.Ptr(true),
				VerifiedAllowed:    manifest.Ptr(false),
				PatternsAllowed:    []string{"actions/checkout@*"},
			},
		},
	}
	imported := manifest.Repository{
		Spec: manifest.RepositorySpec{
			Actions: &manifest.Actions{
				Enabled: manifest.Ptr(true),
				SelectedActions: &manifest.SelectedActions{
					GithubOwnedAllowed: manifest.Ptr(false),
					VerifiedAllowed:    manifest.Ptr(true),
					PatternsAllowed:    []string{"actions/checkout@*", "actions/setup-go@*"},
				},
			},
		},
	}

	doc := &manifest.RepositoryDocument{
		Resource:   &manifest.Repository{Spec: local},
		SourcePath: "/tmp/test.yaml",
		DocIndex:   0,
	}

	yamlData := []byte(`apiVersion: gh-infra/v1
kind: Repository
metadata:
  name: test
  owner: org
spec:
  actions:
    enabled: true
    selected_actions:
      github_owned_allowed: true
      verified_allowed: false
      patterns_allowed: [actions/checkout@*]
`)

	mb := map[string][]byte{"/tmp/test.yaml": yamlData}
	_, err := DiffRepository(DiffInput{
		Repos:         []*manifest.RepositoryDocument{doc},
		Imported:      &imported,
		ManifestBytes: mb,
	})
	if err != nil {
		t.Fatalf("DiffRepository error: %v", err)
	}

	updated := string(mb["/tmp/test.yaml"])
	if !strings.Contains(updated, "github_owned_allowed: false") {
		t.Fatalf("expected github_owned_allowed to be updated:\n%s", updated)
	}
	if !strings.Contains(updated, "verified_allowed: true") {
		t.Fatalf("expected verified_allowed to be updated:\n%s", updated)
	}
	if !strings.Contains(updated, "patterns_allowed:") {
		t.Fatalf("expected selected_actions patterns to be updated:\n%s", updated)
	}
	if !strings.Contains(updated, "- actions/setup-go@*") {
		t.Fatalf("expected selected_actions patterns to include new entry:\n%s", updated)
	}
	if !strings.Contains(updated, "enabled: true") {
		t.Fatalf("expected untouched actions.enabled to remain:\n%s", updated)
	}
}

func TestDiffRepository_PreservesCommentsAroundPatchedFields(t *testing.T) {
	local := manifest.RepositorySpec{
		Description: manifest.Ptr("old"),
	}
	imported := manifest.Repository{
		Spec: manifest.RepositorySpec{
			Description: manifest.Ptr("new"),
		},
	}

	doc := &manifest.RepositoryDocument{
		Resource:   &manifest.Repository{Spec: local},
		SourcePath: "/tmp/test.yaml",
		DocIndex:   0,
	}

	yamlData := []byte(`apiVersion: gh-infra/v1
kind: Repository
metadata:
  name: test
  owner: org
spec:
  # keep this comment
  description: old
  topics: [go, cli]
`)

	mb := map[string][]byte{"/tmp/test.yaml": yamlData}
	_, err := DiffRepository(DiffInput{
		Repos:         []*manifest.RepositoryDocument{doc},
		Imported:      &imported,
		ManifestBytes: mb,
	})
	if err != nil {
		t.Fatalf("DiffRepository error: %v", err)
	}

	updated := string(mb["/tmp/test.yaml"])
	if !strings.Contains(updated, "# keep this comment") {
		t.Fatalf("expected comment to be preserved:\n%s", updated)
	}
	if !strings.Contains(updated, "topics: [go, cli]") {
		t.Fatalf("expected untouched flow-style sibling to remain:\n%s", updated)
	}
	if !strings.Contains(updated, "description: new") {
		t.Fatalf("expected target field to be updated:\n%s", updated)
	}
}

func TestDiffRepository_CollectionDeletionDescriptorPatch(t *testing.T) {
	local := manifest.RepositorySpec{
		Variables: []manifest.Variable{
			{Name: "ENV", Value: "prod"},
		},
	}
	imported := manifest.Repository{
		Spec: manifest.RepositorySpec{
			Variables: nil,
		},
	}

	doc := &manifest.RepositoryDocument{
		Resource:   &manifest.Repository{Spec: local},
		SourcePath: "/tmp/test.yaml",
		DocIndex:   0,
	}

	yamlData := []byte(`apiVersion: gh-infra/v1
kind: Repository
metadata:
  name: test
  owner: org
spec:
  description: hello
  variables:
    - name: ENV
      value: prod
`)

	mb := map[string][]byte{"/tmp/test.yaml": yamlData}
	_, err := DiffRepository(DiffInput{
		Repos:         []*manifest.RepositoryDocument{doc},
		Imported:      &imported,
		ManifestBytes: mb,
	})
	if err != nil {
		t.Fatalf("DiffRepository error: %v", err)
	}

	updated := string(mb["/tmp/test.yaml"])
	if strings.Contains(updated, "variables:") {
		t.Fatalf("expected variables collection to be deleted:\n%s", updated)
	}
	if !strings.Contains(updated, "description: hello") {
		t.Fatalf("expected unrelated root fields to remain:\n%s", updated)
	}
}

func TestMinimalOverride_AllSameAsDefaults(t *testing.T) {
	defaults := manifest.RepositorySpec{
		Visibility: manifest.Ptr("private"),
		Features: &manifest.Features{
			Issues: manifest.Ptr(true),
		},
	}

	// imported matches defaults exactly
	imported := manifest.RepositorySpec{
		Visibility: manifest.Ptr("private"),
		Features: &manifest.Features{
			Issues: manifest.Ptr(true),
		},
	}

	override := minimalOverride(defaults, manifest.RepositorySpec{}, imported, itemsOf(imported))

	if override.Visibility != nil {
		t.Errorf("Visibility should be nil (same as defaults), got %v", *override.Visibility)
	}
	if override.Features != nil {
		t.Errorf("Features should be nil (same as defaults), got %+v", override.Features)
	}
}

func TestMinimalOverride_ScalarOverride(t *testing.T) {
	defaults := manifest.RepositorySpec{
		Visibility: manifest.Ptr("private"),
	}

	imported := manifest.RepositorySpec{
		Visibility: manifest.Ptr("public"),
	}

	override := minimalOverride(defaults, manifest.RepositorySpec{}, imported, itemsOf(imported))

	if override.Visibility == nil || *override.Visibility != "public" {
		t.Errorf("Visibility should be 'public', got %v", override.Visibility)
	}
}

func TestMinimalOverride_FeaturePartialOverride(t *testing.T) {
	defaults := manifest.RepositorySpec{
		Features: &manifest.Features{
			Issues: manifest.Ptr(true),
			Wiki:   manifest.Ptr(true),
		},
	}

	imported := manifest.RepositorySpec{
		Features: &manifest.Features{
			Issues: manifest.Ptr(true),  // same
			Wiki:   manifest.Ptr(false), // different
		},
	}

	override := minimalOverride(defaults, manifest.RepositorySpec{}, imported, itemsOf(imported))

	if override.Features == nil {
		t.Fatal("Features should not be nil")
	}
	if override.Features.Issues != nil {
		t.Error("Issues should be nil (same as defaults)")
	}
	if override.Features.Wiki == nil || *override.Features.Wiki != false {
		t.Error("Wiki should be false (different from defaults)")
	}
}

func TestMinimalOverride_TopicsOverride(t *testing.T) {
	defaults := manifest.RepositorySpec{
		Topics: []string{"go"},
	}

	imported := manifest.RepositorySpec{
		Topics: []string{"go", "cli"},
	}

	override := minimalOverride(defaults, manifest.RepositorySpec{}, imported, itemsOf(imported))

	if len(override.Topics) != 2 {
		t.Errorf("Topics should have 2 items (different from defaults), got %d", len(override.Topics))
	}
}

func TestMinimalOverride_LabelsOnlyDiff(t *testing.T) {
	defaults := manifest.RepositorySpec{
		Labels: []manifest.Label{
			{Name: "kind/bug", Color: "d73a4a", Description: manifest.Ptr("A bug")},
			{Name: "kind/feature", Color: "425df5", Description: manifest.Ptr("A feature")},
		},
	}

	imported := manifest.RepositorySpec{
		Labels: []manifest.Label{
			{Name: "kind/bug", Color: "d73a4a", Description: manifest.Ptr("A bug")},         // same
			{Name: "kind/feature", Color: "FF0000", Description: manifest.Ptr("A feature")}, // color changed
			{Name: "custom", Color: "00FF00", Description: manifest.Ptr("Custom label")},    // new
		},
	}

	override := minimalOverride(defaults, manifest.RepositorySpec{}, imported, itemsOf(imported))

	if len(override.Labels) != 2 {
		t.Fatalf("expected 2 labels in override, got %d: %+v", len(override.Labels), override.Labels)
	}
	if override.Labels[0].Name != "kind/feature" || override.Labels[0].Color != "FF0000" {
		t.Errorf("expected kind/feature override, got %+v", override.Labels[0])
	}
	if override.Labels[1].Name != "custom" {
		t.Errorf("expected custom label, got %+v", override.Labels[1])
	}
}

func TestMinimalOverride_LabelsAllSame(t *testing.T) {
	labels := []manifest.Label{
		{Name: "kind/bug", Color: "d73a4a", Description: manifest.Ptr("A bug")},
	}
	defaults := manifest.RepositorySpec{Labels: labels}
	imported := manifest.RepositorySpec{Labels: labels}

	override := minimalOverride(defaults, manifest.RepositorySpec{}, imported, itemsOf(imported))

	if len(override.Labels) != 0 {
		t.Errorf("expected no label overrides, got %d: %+v", len(override.Labels), override.Labels)
	}
}

func TestMinimalOverride_BranchProtection(t *testing.T) {
	defaults := manifest.RepositorySpec{
		BranchProtection: []manifest.BranchProtection{
			{
				Pattern:         "main",
				RequiredReviews: manifest.Ptr(1),
				EnforceAdmins:   manifest.Ptr(true),
			},
		},
	}

	imported := manifest.RepositorySpec{
		BranchProtection: []manifest.BranchProtection{
			{
				Pattern:         "main",
				RequiredReviews: manifest.Ptr(2),    // changed
				EnforceAdmins:   manifest.Ptr(true), // same
			},
			{
				Pattern:         "release/*",
				RequiredReviews: manifest.Ptr(1), // new
			},
		},
	}

	override := minimalOverride(defaults, manifest.RepositorySpec{}, imported, itemsOf(imported))

	if len(override.BranchProtection) != 2 {
		t.Fatalf("expected 2 bp rules, got %d: %+v", len(override.BranchProtection), override.BranchProtection)
	}
	// main: only required_reviews differs
	mainBP := override.BranchProtection[0]
	if mainBP.Pattern != "main" {
		t.Errorf("expected main, got %q", mainBP.Pattern)
	}
	if mainBP.RequiredReviews == nil || *mainBP.RequiredReviews != 2 {
		t.Errorf("main required_reviews should be 2")
	}
	if mainBP.EnforceAdmins != nil {
		t.Errorf("main enforce_admins should be nil (same as defaults)")
	}
	// release/* is new, included as-is
	if override.BranchProtection[1].Pattern != "release/*" {
		t.Errorf("expected release/*, got %q", override.BranchProtection[1].Pattern)
	}
}

func TestMinimalOverride_BranchProtectionAllSame(t *testing.T) {
	bp := []manifest.BranchProtection{
		{Pattern: "main", RequiredReviews: manifest.Ptr(1)},
	}
	defaults := manifest.RepositorySpec{BranchProtection: bp}
	imported := manifest.RepositorySpec{BranchProtection: bp}

	override := minimalOverride(defaults, manifest.RepositorySpec{}, imported, itemsOf(imported))

	if len(override.BranchProtection) != 0 {
		t.Errorf("expected no bp overrides, got %d", len(override.BranchProtection))
	}
}

func TestMinimalOverride_Rulesets(t *testing.T) {
	defaults := manifest.RepositorySpec{
		Rulesets: []manifest.Ruleset{
			{Name: "default-rs", Target: manifest.Ptr("branch"), Enforcement: manifest.Ptr("active")},
		},
	}

	imported := manifest.RepositorySpec{
		Rulesets: []manifest.Ruleset{
			{Name: "default-rs", Target: manifest.Ptr("branch"), Enforcement: manifest.Ptr("active")}, // same
			{Name: "custom-rs", Target: manifest.Ptr("tag"), Enforcement: manifest.Ptr("active")},     // new
		},
	}

	override := minimalOverride(defaults, manifest.RepositorySpec{}, imported, itemsOf(imported))

	if len(override.Rulesets) != 1 {
		t.Fatalf("expected 1 ruleset override, got %d: %+v", len(override.Rulesets), override.Rulesets)
	}
	if override.Rulesets[0].Name != "custom-rs" {
		t.Errorf("expected custom-rs, got %q", override.Rulesets[0].Name)
	}
}

func TestMinimalOverride_Actions(t *testing.T) {
	defaults := manifest.RepositorySpec{
		Actions: &manifest.Actions{
			Enabled:        manifest.Ptr(true),
			AllowedActions: manifest.Ptr("all"),
		},
	}

	imported := manifest.RepositorySpec{
		Actions: &manifest.Actions{
			Enabled:             manifest.Ptr(true),   // same
			AllowedActions:      manifest.Ptr("all"),  // same
			WorkflowPermissions: manifest.Ptr("read"), // new
		},
	}

	override := minimalOverride(defaults, manifest.RepositorySpec{}, imported, itemsOf(imported))

	if override.Actions == nil {
		t.Fatal("actions should not be nil")
	}
	if override.Actions.Enabled != nil {
		t.Errorf("enabled should be nil (same as defaults)")
	}
	if override.Actions.AllowedActions != nil {
		t.Errorf("allowed_actions should be nil (same as defaults)")
	}
	if override.Actions.WorkflowPermissions == nil || *override.Actions.WorkflowPermissions != "read" {
		t.Errorf("workflow_permissions should be read")
	}
}

func TestMinimalOverride_ActionsAllSame(t *testing.T) {
	actions := &manifest.Actions{
		Enabled:        manifest.Ptr(true),
		AllowedActions: manifest.Ptr("all"),
	}
	defaults := manifest.RepositorySpec{Actions: actions}
	imported := manifest.RepositorySpec{Actions: actions}

	override := minimalOverride(defaults, manifest.RepositorySpec{}, imported, itemsOf(imported))

	if override.Actions != nil {
		t.Errorf("actions should be nil (same as defaults), got %+v", override.Actions)
	}
}

func TestCompareSpecs_NoDiff(t *testing.T) {
	spec := manifest.RepositorySpec{
		Description: manifest.Ptr("test"),
		Visibility:  manifest.Ptr("public"),
	}

	diffs := compareSpecs(spec, spec)
	if len(diffs) != 0 {
		t.Errorf("expected no diffs, got %d: %+v", len(diffs), diffs)
	}
}

// --- DiffRepositorySet tests ---

func TestDiffRepositorySet_NoDiff(t *testing.T) {
	// When the imported spec matches defaults+override exactly, no diffs.
	defaults := &manifest.RepositorySetDefaults{
		Spec: manifest.RepositorySpec{
			Visibility: manifest.Ptr("private"),
			Features:   &manifest.Features{Issues: manifest.Ptr(true)},
		},
	}
	originalEntry := &manifest.RepositorySpec{} // no override

	doc := &manifest.RepositoryDocument{
		Resource: &manifest.Repository{
			Metadata: manifest.RepositoryMetadata{Name: "repo", Owner: "org"},
			Spec: manifest.RepositorySpec{
				Visibility: manifest.Ptr("private"),
				Features:   &manifest.Features{Issues: manifest.Ptr(true)},
			},
		},
		SourcePath:        "/tmp/set.yaml",
		DocIndex:          0,
		FromSet:           true,
		SetEntryIndex:     0,
		DefaultsSpec:      defaults,
		OriginalEntrySpec: originalEntry,
	}

	yamlData := []byte(`apiVersion: gh-infra/v1
kind: RepositorySet
metadata:
  owner: org
defaults:
  spec:
    visibility: private
    features:
      issues: true
repositories:
  - name: repo
    spec: {}
`)

	imported := &manifest.Repository{
		Spec: manifest.RepositorySpec{
			Visibility: manifest.Ptr("private"),
			Features:   &manifest.Features{Issues: manifest.Ptr(true)},
		},
	}

	rp, err := DiffRepositorySet(DiffInput{
		Repos:         []*manifest.RepositoryDocument{doc},
		Imported:      imported,
		ManifestBytes: map[string][]byte{"/tmp/set.yaml": yamlData},
	})
	if err != nil {
		t.Fatalf("DiffRepositorySet error: %v", err)
	}
	if rp.HasChanges() {
		t.Errorf("expected no changes, got %d diffs: %+v", len(rp.Diffs), rp.Diffs)
	}
}

func TestDiffRepositorySet_OverrideChange(t *testing.T) {
	// When the imported spec differs from defaults, the override should contain only the diff.
	defaults := &manifest.RepositorySetDefaults{
		Spec: manifest.RepositorySpec{
			Visibility: manifest.Ptr("private"),
		},
	}
	originalEntry := &manifest.RepositorySpec{}

	doc := &manifest.RepositoryDocument{
		Resource: &manifest.Repository{
			Metadata: manifest.RepositoryMetadata{Name: "repo", Owner: "org"},
			Spec: manifest.RepositorySpec{
				Visibility: manifest.Ptr("private"),
			},
		},
		SourcePath:        "/tmp/set.yaml",
		DocIndex:          0,
		FromSet:           true,
		SetEntryIndex:     0,
		DefaultsSpec:      defaults,
		OriginalEntrySpec: originalEntry,
	}

	yamlData := []byte(`apiVersion: gh-infra/v1
kind: RepositorySet
metadata:
  owner: org
defaults:
  spec:
    visibility: private
repositories:
  - name: repo
    spec:
      visibility: private
`)

	imported := &manifest.Repository{
		Spec: manifest.RepositorySpec{
			Visibility:  manifest.Ptr("public"), // differs from defaults
			Description: manifest.Ptr("hello"),  // not in defaults
		},
	}

	rp, err := DiffRepositorySet(DiffInput{
		Repos:         []*manifest.RepositoryDocument{doc},
		Imported:      imported,
		ManifestBytes: map[string][]byte{"/tmp/set.yaml": yamlData},
	})
	if err != nil {
		t.Fatalf("DiffRepositorySet error: %v", err)
	}
	if !rp.HasChanges() {
		t.Fatal("expected changes")
	}

	found := make(map[string]bool)
	for _, d := range rp.Diffs {
		found[d.Field] = true
	}
	if !found["visibility"] {
		t.Error("expected diff for visibility")
	}
	if !found["description"] {
		t.Error("expected diff for description")
	}
}

func TestDiffRepositorySet_MissingSpecCreatesOverride(t *testing.T) {
	active := manifest.RulesetEnforcementActive
	branch := manifest.RulesetTargetBranch
	defaults := &manifest.RepositorySetDefaults{
		Spec: manifest.RepositorySpec{
			Visibility: manifest.Ptr("private"),
		},
	}
	originalEntry := &manifest.RepositorySpec{}

	doc := &manifest.RepositoryDocument{
		Resource: &manifest.Repository{
			Metadata: manifest.RepositoryMetadata{Name: "repo", Owner: "org"},
			Spec: manifest.RepositorySpec{
				Visibility: manifest.Ptr("private"),
			},
		},
		SourcePath:        "/tmp/set.yaml",
		DocIndex:          0,
		FromSet:           true,
		SetEntryIndex:     0,
		DefaultsSpec:      defaults,
		OriginalEntrySpec: originalEntry,
	}

	yamlData := []byte(`apiVersion: gh-infra/v1
kind: RepositorySet
metadata:
  owner: org
defaults:
  spec:
    visibility: private
repositories:
  - name: repo
`)

	imported := &manifest.Repository{
		Spec: manifest.RepositorySpec{
			Visibility:  manifest.Ptr("private"),
			Description: manifest.Ptr("hello"),
			Rulesets: []manifest.Ruleset{
				{
					Name:        "main",
					Target:      &branch,
					Enforcement: &active,
					Rules: manifest.RulesetRules{
						NonFastForward: manifest.Ptr(true),
						Update: &manifest.RulesetUpdate{
							Enabled:             manifest.Ptr(true),
							AllowsFetchAndMerge: manifest.Ptr(true),
						},
						Deletion:              manifest.Ptr(true),
						Creation:              manifest.Ptr(false),
						RequiredLinearHistory: manifest.Ptr(false),
					},
				},
			},
		},
	}

	mb := map[string][]byte{"/tmp/set.yaml": yamlData}
	rp, err := DiffRepositorySet(DiffInput{
		Repos:         []*manifest.RepositoryDocument{doc},
		Imported:      imported,
		ManifestBytes: mb,
	})
	if err != nil {
		t.Fatalf("DiffRepositorySet error: %v", err)
	}
	if !rp.HasChanges() {
		t.Fatal("expected changes")
	}

	updated := string(mb["/tmp/set.yaml"])
	if !strings.Contains(updated, "spec:") {
		t.Fatalf("expected missing spec to be created:\n%s", updated)
	}
	if !strings.Contains(updated, "description: hello") {
		t.Fatalf("expected description override to be written:\n%s", updated)
	}
	if !strings.Contains(updated, "rulesets:") {
		t.Fatalf("expected rulesets override to be written:\n%s", updated)
	}
	if !strings.Contains(updated, "allows_fetch_and_merge: true") {
		t.Fatalf("expected update rule parameters to be written:\n%s", updated)
	}
	if !strings.Contains(updated, "non_fast_forward: true") {
		t.Fatalf("expected ruleset rules to be written:\n%s", updated)
	}
	if strings.Contains(updated, "spec: {") {
		t.Fatalf("expected spec to be block style, got flow style:\n%s", updated)
	}
	if _, err := parser.ParseBytes([]byte(updated), 0); err != nil {
		t.Fatalf("expected updated YAML to parse: %v\n%s", err, updated)
	}
}

func TestDiffRepositorySet_SelectedActionsOverridePatch(t *testing.T) {
	defaults := &manifest.RepositorySetDefaults{
		Spec: manifest.RepositorySpec{
			Actions: &manifest.Actions{
				Enabled: manifest.Ptr(true),
			},
		},
	}
	originalEntry := &manifest.RepositorySpec{}

	doc := &manifest.RepositoryDocument{
		Resource: &manifest.Repository{
			Metadata: manifest.RepositoryMetadata{Name: "repo", Owner: "org"},
			Spec: manifest.RepositorySpec{
				Actions: &manifest.Actions{
					Enabled: manifest.Ptr(true),
				},
			},
		},
		SourcePath:        "/tmp/set.yaml",
		DocIndex:          0,
		FromSet:           true,
		SetEntryIndex:     0,
		DefaultsSpec:      defaults,
		OriginalEntrySpec: originalEntry,
	}

	yamlData := []byte(`apiVersion: gh-infra/v1
kind: RepositorySet
metadata:
  owner: org
defaults:
  spec:
    actions:
      enabled: true
repositories:
  - name: repo
    spec: {}
`)

	imported := &manifest.Repository{
		Spec: manifest.RepositorySpec{
			Actions: &manifest.Actions{
				Enabled:        manifest.Ptr(true),
				AllowedActions: manifest.Ptr("selected"),
				SelectedActions: &manifest.SelectedActions{
					GithubOwnedAllowed: manifest.Ptr(true),
					PatternsAllowed:    []string{"actions/checkout@*"},
				},
			},
		},
	}

	mb := map[string][]byte{"/tmp/set.yaml": yamlData}
	_, err := DiffRepositorySet(DiffInput{
		Repos:         []*manifest.RepositoryDocument{doc},
		Imported:      imported,
		ManifestBytes: mb,
	})
	if err != nil {
		t.Fatalf("DiffRepositorySet error: %v", err)
	}

	updated := string(mb["/tmp/set.yaml"])
	if !strings.Contains(updated, "selected_actions:") {
		t.Fatalf("expected selected_actions override to be added:\n%s", updated)
	}
	if !strings.Contains(updated, "github_owned_allowed: true") {
		t.Fatalf("expected selected_actions override fields to be written:\n%s", updated)
	}
	if !strings.Contains(updated, "patterns_allowed:") {
		t.Fatalf("expected patterns_allowed override to be written:\n%s", updated)
	}
	if !strings.Contains(updated, "- actions/checkout@*") {
		t.Fatalf("expected patterns_allowed override item to be written:\n%s", updated)
	}
}

func TestDiffRepositorySet_PreservesSiblingOverrideFields(t *testing.T) {
	defaults := &manifest.RepositorySetDefaults{
		Spec: manifest.RepositorySpec{
			Visibility: manifest.Ptr("private"),
		},
	}
	originalEntry := &manifest.RepositorySpec{
		Topics: []string{"go"},
	}

	doc := &manifest.RepositoryDocument{
		Resource: &manifest.Repository{
			Metadata: manifest.RepositoryMetadata{Name: "repo", Owner: "org"},
			Spec: manifest.RepositorySpec{
				Visibility: manifest.Ptr("private"),
				Topics:     []string{"go"},
			},
		},
		SourcePath:        "/tmp/set.yaml",
		DocIndex:          0,
		FromSet:           true,
		SetEntryIndex:     0,
		DefaultsSpec:      defaults,
		OriginalEntrySpec: originalEntry,
	}

	yamlData := []byte(`apiVersion: gh-infra/v1
kind: RepositorySet
metadata:
  owner: org
defaults:
  spec:
    visibility: private
repositories:
  - name: repo
    spec:
      topics: [go]
`)

	imported := &manifest.Repository{
		Spec: manifest.RepositorySpec{
			Visibility:  manifest.Ptr("private"),
			Topics:      []string{"go"},
			Description: manifest.Ptr("hello"),
		},
	}

	mb := map[string][]byte{"/tmp/set.yaml": yamlData}
	_, err := DiffRepositorySet(DiffInput{
		Repos:         []*manifest.RepositoryDocument{doc},
		Imported:      imported,
		ManifestBytes: mb,
	})
	if err != nil {
		t.Fatalf("DiffRepositorySet error: %v", err)
	}

	updated := string(mb["/tmp/set.yaml"])
	if !strings.Contains(updated, "topics: [go]") {
		t.Fatalf("expected sibling override field to remain untouched:\n%s", updated)
	}
	if !strings.Contains(updated, "description: hello") {
		t.Fatalf("expected new override field to be added:\n%s", updated)
	}
}

func TestDiffRepositorySet_DefaultsNil(t *testing.T) {
	// A set without defaults applies its entries as written, so the entry
	// gets what GitHub has.
	doc := &manifest.RepositoryDocument{
		Resource: &manifest.Repository{
			Metadata: manifest.RepositoryMetadata{Name: "repo", Owner: "org"},
			Spec:     manifest.RepositorySpec{Description: manifest.Ptr("old")},
		},
		SourcePath:        "/tmp/set.yaml",
		DocIndex:          0,
		FromSet:           true,
		DefaultsSpec:      nil,
		OriginalEntrySpec: &manifest.RepositorySpec{Description: manifest.Ptr("old")},
	}
	yamlData := []byte(`apiVersion: gh-infra/v1
kind: RepositorySet
metadata:
  owner: org
repositories:
  - name: repo
    spec:
      description: old
`)

	imported := &manifest.Repository{
		Spec: manifest.RepositorySpec{
			Description: manifest.Ptr("new"),
		},
	}

	rp, err := DiffRepositorySet(DiffInput{
		Repos:         []*manifest.RepositoryDocument{doc},
		Imported:      imported,
		ManifestBytes: map[string][]byte{"/tmp/set.yaml": yamlData},
	})
	if err != nil {
		t.Fatalf("DiffRepositorySet error: %v", err)
	}
	if len(rp.Diffs) != 1 || rp.Diffs[0].Field != "description" {
		t.Fatalf("want a description diff, got %+v", rp.Diffs)
	}
	if got := string(rp.ManifestEdits["/tmp/set.yaml"]); !strings.Contains(got, "description: new") {
		t.Errorf("entry not updated:\n%s", got)
	}
	if len(rp.Warnings) > 0 {
		t.Errorf("no defaults should not warn, got %+v", rp.Warnings)
	}
}

// --- compareBranchProtection tests ---

func TestCompareBranchProtection_Update(t *testing.T) {
	local := []manifest.BranchProtection{
		{Pattern: "main", RequiredReviews: manifest.Ptr(1)},
	}
	imported := []manifest.BranchProtection{
		{Pattern: "main", RequiredReviews: manifest.Ptr(2)},
	}

	diffs := compareBranchProtection(local, imported)
	if len(diffs) != 1 {
		t.Fatalf("expected 1 diff, got %d: %+v", len(diffs), diffs)
	}
	if diffs[0].Field != "branch_protection.main.required_reviews" {
		t.Errorf("Field = %q, want %q", diffs[0].Field, "branch_protection.main.required_reviews")
	}
}

func TestCompareBranchProtection_NewOnGitHub(t *testing.T) {
	local := []manifest.BranchProtection{}
	imported := []manifest.BranchProtection{
		{Pattern: "develop", RequiredReviews: manifest.Ptr(1)},
	}

	diffs := compareBranchProtection(local, imported)
	if len(diffs) != 1 {
		t.Fatalf("expected 1 diff, got %d", len(diffs))
	}
	if diffs[0].Old != nil {
		t.Error("Old should be nil for new branch protection")
	}
}

func TestCompareBranchProtection_DeletedOnGitHub(t *testing.T) {
	local := []manifest.BranchProtection{
		{Pattern: "release", RequiredReviews: manifest.Ptr(1)},
	}
	imported := []manifest.BranchProtection{}

	diffs := compareBranchProtection(local, imported)
	if len(diffs) != 1 {
		t.Fatalf("expected 1 diff, got %d", len(diffs))
	}
	if diffs[0].New != nil {
		t.Error("New should be nil for deleted branch protection")
	}
}

func TestCompareBranchProtection_CreateFields(t *testing.T) {
	local := []manifest.BranchProtection{}
	imported := []manifest.BranchProtection{
		{Pattern: "main", RequiredReviews: manifest.Ptr(2), EnforceAdmins: manifest.Ptr(true)},
	}

	diffs := compareBranchProtection(local, imported)
	if len(diffs) != 2 {
		t.Fatalf("expected 2 diffs, got %d", len(diffs))
	}
	fields := map[string]bool{}
	for _, d := range diffs {
		fields[d.Field] = true
	}
	if !fields["branch_protection.main.required_reviews"] || !fields["branch_protection.main.enforce_admins"] {
		t.Errorf("unexpected fields: %+v", diffs)
	}
}

func TestCompareBranchProtection_Empty(t *testing.T) {
	diffs := compareBranchProtection(nil, nil)
	if len(diffs) != 0 {
		t.Errorf("expected no diffs, got %d", len(diffs))
	}
}

// --- compareRulesets tests ---

func TestCompareRulesets_Update(t *testing.T) {
	local := []manifest.Ruleset{
		{Name: "protect-main", Enforcement: manifest.Ptr("active")},
	}
	imported := []manifest.Ruleset{
		{Name: "protect-main", Enforcement: manifest.Ptr("evaluate")},
	}

	diffs := compareRulesets(local, imported)
	if len(diffs) != 1 {
		t.Fatalf("expected 1 diff, got %d: %+v", len(diffs), diffs)
	}
	if diffs[0].Field != "rulesets.protect-main.enforcement" {
		t.Errorf("Field = %q, want %q", diffs[0].Field, "rulesets.protect-main.enforcement")
	}
}

func TestDiffRepository_PreservesUnreturnedUpdateParameters(t *testing.T) {
	// GitHub may omit update_allows_fetch_and_merge from responses. When
	// another ruleset field changes, the rulesets collection is rewritten from
	// the imported spec; the local allows_fetch_and_merge must survive.
	branch := manifest.RulesetTargetBranch
	local := manifest.RepositorySpec{
		Rulesets: []manifest.Ruleset{
			{
				Name:        "main",
				Target:      &branch,
				Enforcement: manifest.Ptr("active"),
				Rules: manifest.RulesetRules{
					Update: &manifest.RulesetUpdate{
						Enabled:             manifest.Ptr(true),
						AllowsFetchAndMerge: manifest.Ptr(true),
					},
				},
			},
		},
	}
	importedRulesets := []manifest.Ruleset{
		{
			Name:        "main",
			Target:      &branch,
			Enforcement: manifest.Ptr("evaluate"),
			Rules: manifest.RulesetRules{
				Update: &manifest.RulesetUpdate{Enabled: manifest.Ptr(true)},
			},
		},
	}
	imported := manifest.Repository{
		Spec: manifest.RepositorySpec{Rulesets: importedRulesets},
	}

	doc := &manifest.RepositoryDocument{
		Resource:   &manifest.Repository{Spec: local},
		SourcePath: "/tmp/test.yaml",
		DocIndex:   0,
	}

	yamlData := []byte(`apiVersion: gh-infra/v1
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
        update:
          allows_fetch_and_merge: true
`)

	mb := map[string][]byte{"/tmp/test.yaml": yamlData}
	rp, err := DiffRepository(DiffInput{
		Repos:         []*manifest.RepositoryDocument{doc},
		Imported:      &imported,
		ManifestBytes: mb,
	})
	if err != nil {
		t.Fatalf("DiffRepository error: %v", err)
	}

	if len(rp.Diffs) != 1 || rp.Diffs[0].Field != "rulesets.main.enforcement" {
		t.Fatalf("expected only rulesets.main.enforcement diff, got %+v", rp.Diffs)
	}
	updated := string(mb["/tmp/test.yaml"])
	if !strings.Contains(updated, "enforcement: evaluate") {
		t.Errorf("expected enforcement to be updated:\n%s", updated)
	}
	if !strings.Contains(updated, "allows_fetch_and_merge: true") {
		t.Errorf("expected allows_fetch_and_merge to be preserved:\n%s", updated)
	}
	if importedRulesets[0].Rules.Update.AllowsFetchAndMerge != nil {
		t.Error("imported rulesets must not be modified")
	}
}

func TestDiffRepository_ImportsReturnedUpdateParameters(t *testing.T) {
	// When GitHub does return the parameter, its value wins.
	branch := manifest.RulesetTargetBranch
	local := manifest.RepositorySpec{
		Rulesets: []manifest.Ruleset{
			{
				Name:   "main",
				Target: &branch,
				Rules: manifest.RulesetRules{
					Update: &manifest.RulesetUpdate{
						Enabled:             manifest.Ptr(true),
						AllowsFetchAndMerge: manifest.Ptr(true),
					},
				},
			},
		},
	}
	imported := manifest.Repository{
		Spec: manifest.RepositorySpec{
			Rulesets: []manifest.Ruleset{
				{
					Name:   "main",
					Target: &branch,
					Rules: manifest.RulesetRules{
						Update: &manifest.RulesetUpdate{
							Enabled:             manifest.Ptr(true),
							AllowsFetchAndMerge: manifest.Ptr(false),
						},
					},
				},
			},
		},
	}

	doc := &manifest.RepositoryDocument{
		Resource:   &manifest.Repository{Spec: local},
		SourcePath: "/tmp/test.yaml",
		DocIndex:   0,
	}

	yamlData := []byte(`apiVersion: gh-infra/v1
kind: Repository
metadata:
  name: test
  owner: org
spec:
  rulesets:
    - name: main
      target: branch
      rules:
        update:
          allows_fetch_and_merge: true
`)

	mb := map[string][]byte{"/tmp/test.yaml": yamlData}
	rp, err := DiffRepository(DiffInput{
		Repos:         []*manifest.RepositoryDocument{doc},
		Imported:      &imported,
		ManifestBytes: mb,
	})
	if err != nil {
		t.Fatalf("DiffRepository error: %v", err)
	}
	if len(rp.Diffs) != 1 || rp.Diffs[0].Field != "rulesets.main.rules.update.allows_fetch_and_merge" {
		t.Fatalf("expected only allows_fetch_and_merge diff, got %+v", rp.Diffs)
	}
	if updated := string(mb["/tmp/test.yaml"]); !strings.Contains(updated, "allows_fetch_and_merge: false") {
		t.Errorf("expected allows_fetch_and_merge to be imported as false:\n%s", updated)
	}
}

func TestCompareRulesets_NewOnGitHub(t *testing.T) {
	local := []manifest.Ruleset{}
	imported := []manifest.Ruleset{
		{Name: "new-rule", Enforcement: manifest.Ptr("active")},
	}

	diffs := compareRulesets(local, imported)
	if len(diffs) != 1 {
		t.Fatalf("expected 1 diff, got %d", len(diffs))
	}
	if diffs[0].Old != nil {
		t.Error("Old should be nil for new ruleset")
	}
}

func TestCompareRulesets_CreateFields(t *testing.T) {
	local := []manifest.Ruleset{}
	imported := []manifest.Ruleset{
		{Name: "protect-main", Target: manifest.Ptr("branch"), Enforcement: manifest.Ptr("active")},
	}

	diffs := compareRulesets(local, imported)
	if len(diffs) != 2 {
		t.Fatalf("expected 2 diffs, got %d", len(diffs))
	}
	fields := map[string]bool{}
	for _, d := range diffs {
		fields[d.Field] = true
	}
	if !fields["rulesets.protect-main.target"] || !fields["rulesets.protect-main.enforcement"] {
		t.Errorf("unexpected fields: %+v", diffs)
	}
}

func TestCompareRulesets_ConditionsNilAndEmptyExcludeAreEqual(t *testing.T) {
	local := []manifest.Ruleset{
		{
			Name: "protect-main",
			Conditions: &manifest.RulesetConditions{
				RefName: &manifest.RulesetRefCondition{
					Include: []string{"~DEFAULT_BRANCH"},
				},
			},
		},
	}
	imported := []manifest.Ruleset{
		{
			Name: "protect-main",
			Conditions: &manifest.RulesetConditions{
				RefName: &manifest.RulesetRefCondition{
					Include: []string{"~DEFAULT_BRANCH"},
					Exclude: []string{},
				},
			},
		},
	}

	diffs := compareRulesets(local, imported)
	if len(diffs) != 0 {
		t.Fatalf("expected no diffs for nil vs empty exclude, got %d: %+v", len(diffs), diffs)
	}
}

func TestCompareRulesets_ConditionsOrderInsensitive(t *testing.T) {
	local := []manifest.Ruleset{
		{
			Name: "protect-main",
			Conditions: &manifest.RulesetConditions{
				RefName: &manifest.RulesetRefCondition{
					Include: []string{"refs/heads/main", "refs/heads/release"},
				},
			},
		},
	}
	imported := []manifest.Ruleset{
		{
			Name: "protect-main",
			Conditions: &manifest.RulesetConditions{
				RefName: &manifest.RulesetRefCondition{
					Include: []string{"refs/heads/release", "refs/heads/main"},
				},
			},
		},
	}

	diffs := compareRulesets(local, imported)
	if len(diffs) != 0 {
		t.Fatalf("expected no diffs for reordered conditions, got %d: %+v", len(diffs), diffs)
	}
}

func TestCompareRulesets_Empty(t *testing.T) {
	diffs := compareRulesets(nil, nil)
	if len(diffs) != 0 {
		t.Errorf("expected no diffs, got %d", len(diffs))
	}
}

// --- compareVariables tests ---

func TestCompareVariables_Diff(t *testing.T) {
	local := []manifest.Variable{
		{Name: "ENV", Value: "dev"},
	}
	imported := []manifest.Variable{
		{Name: "ENV", Value: "prod"},
	}

	diffs := compareVariables(local, imported)
	if len(diffs) != 1 {
		t.Fatalf("expected 1 diff, got %d: %+v", len(diffs), diffs)
	}
	if diffs[0].Field != "variables.ENV" {
		t.Errorf("Field = %q, want %q", diffs[0].Field, "variables.ENV")
	}
}

func TestCompareVariables_NewOnGitHub(t *testing.T) {
	local := []manifest.Variable{}
	imported := []manifest.Variable{
		{Name: "NEW_VAR", Value: "val"},
	}

	diffs := compareVariables(local, imported)
	if len(diffs) != 1 {
		t.Fatalf("expected 1 diff, got %d", len(diffs))
	}
	if diffs[0].Field != "variables.NEW_VAR" {
		t.Errorf("Field = %q, want %q", diffs[0].Field, "variables.NEW_VAR")
	}
}

func TestCompareVariables_DeletedOnGitHub(t *testing.T) {
	local := []manifest.Variable{
		{Name: "OLD_VAR", Value: "val"},
	}
	imported := []manifest.Variable{}

	diffs := compareVariables(local, imported)
	if len(diffs) != 1 {
		t.Fatalf("expected 1 diff, got %d", len(diffs))
	}
	if diffs[0].New != nil {
		t.Error("New should be nil for deleted variable")
	}
}

func TestCompareVariables_NoDiff(t *testing.T) {
	vars := []manifest.Variable{
		{Name: "A", Value: "1"},
		{Name: "B", Value: "2"},
	}

	diffs := compareVariables(vars, vars)
	if len(diffs) != 0 {
		t.Errorf("expected no diffs, got %d: %+v", len(diffs), diffs)
	}
}

// --- compareLabels tests ---

func TestCompareLabels_Diff(t *testing.T) {
	local := []manifest.Label{
		{Name: "bug", Color: "d73a4a", Description: manifest.Ptr("Old desc")},
	}
	imported := []manifest.Label{
		{Name: "bug", Color: "FF0000", Description: manifest.Ptr("New desc")},
	}

	diffs := compareLabels(local, imported)
	if len(diffs) != 1 {
		t.Fatalf("expected 1 diff, got %d: %+v", len(diffs), diffs)
	}
	if diffs[0].Field != "labels.bug" {
		t.Errorf("Field = %q, want %q", diffs[0].Field, "labels.bug")
	}
}

func TestCompareLabels_NewOnGitHub(t *testing.T) {
	local := []manifest.Label{}
	imported := []manifest.Label{
		{Name: "kind/feature", Color: "425df5", Description: manifest.Ptr("A feature")},
	}

	diffs := compareLabels(local, imported)
	if len(diffs) != 1 {
		t.Fatalf("expected 1 diff, got %d", len(diffs))
	}
	if diffs[0].Field != "labels.kind/feature" {
		t.Errorf("Field = %q, want %q", diffs[0].Field, "labels.kind/feature")
	}
}

func TestCompareLabels_DeletedOnGitHub(t *testing.T) {
	local := []manifest.Label{
		{Name: "old-label", Color: "aaaaaa"},
	}
	imported := []manifest.Label{}

	diffs := compareLabels(local, imported)
	if len(diffs) != 1 {
		t.Fatalf("expected 1 diff, got %d", len(diffs))
	}
	if diffs[0].New != nil {
		t.Error("New should be nil for deleted label")
	}
}

func TestCompareLabels_NoDiff(t *testing.T) {
	labels := []manifest.Label{
		{Name: "bug", Color: "d73a4a", Description: manifest.Ptr("A bug")},
		{Name: "feature", Color: "425df5"},
	}

	diffs := compareLabels(labels, labels)
	if len(diffs) != 0 {
		t.Errorf("expected no diffs, got %d: %+v", len(diffs), diffs)
	}
}

// --- compareMergeStrategy tests ---

func TestCompareMergeStrategy_Diff(t *testing.T) {
	local := &manifest.MergeStrategy{
		AllowMergeCommit: manifest.Ptr(true),
		AllowSquashMerge: manifest.Ptr(false),
	}
	imported := &manifest.MergeStrategy{
		AllowMergeCommit: manifest.Ptr(false),
		AllowSquashMerge: manifest.Ptr(true),
	}

	diffs := compareMergeStrategy(local, imported)
	if len(diffs) != 2 {
		t.Fatalf("expected 2 diffs, got %d: %+v", len(diffs), diffs)
	}

	found := make(map[string]bool)
	for _, d := range diffs {
		found[d.Field] = true
	}
	if !found["merge_strategy.allow_merge_commit"] {
		t.Error("expected diff for allow_merge_commit")
	}
	if !found["merge_strategy.allow_squash_merge"] {
		t.Error("expected diff for allow_squash_merge")
	}
}

func TestCompareMergeStrategy_BothNil(t *testing.T) {
	diffs := compareMergeStrategy(nil, nil)
	if len(diffs) != 0 {
		t.Errorf("expected no diffs, got %d", len(diffs))
	}
}

// --- compareActions tests ---

func TestCompareActions_Diff(t *testing.T) {
	local := &manifest.Actions{
		Enabled: manifest.Ptr(true),
	}
	imported := &manifest.Actions{
		Enabled: manifest.Ptr(false),
	}

	diffs := compareActions(local, imported)
	if len(diffs) != 1 {
		t.Fatalf("expected 1 diff, got %d: %+v", len(diffs), diffs)
	}
	if diffs[0].Field != "actions.enabled" {
		t.Errorf("Field = %q, want %q", diffs[0].Field, "actions.enabled")
	}
}

func TestCompareActions_BothNil(t *testing.T) {
	diffs := compareActions(nil, nil)
	if len(diffs) != 0 {
		t.Errorf("expected no diffs, got %d", len(diffs))
	}
}

func TestCompareActions_SelectedActions(t *testing.T) {
	local := &manifest.Actions{
		SelectedActions: &manifest.SelectedActions{
			GithubOwnedAllowed: manifest.Ptr(true),
			PatternsAllowed:    []string{"actions/checkout@*"},
		},
	}
	imported := &manifest.Actions{
		SelectedActions: &manifest.SelectedActions{
			GithubOwnedAllowed: manifest.Ptr(false),
			PatternsAllowed:    []string{"actions/checkout@*", "actions/setup-go@*"},
		},
	}

	diffs := compareActions(local, imported)

	found := make(map[string]bool)
	for _, d := range diffs {
		found[d.Field] = true
	}
	if !found["actions.selected_actions.github_owned_allowed"] {
		t.Error("expected diff for github_owned_allowed")
	}
	if !found["actions.selected_actions.patterns_allowed"] {
		t.Error("expected diff for patterns_allowed")
	}
}

func TestCompareFeatures_PullRequests(t *testing.T) {
	local := &manifest.Features{
		PullRequests: &manifest.PullRequests{Enabled: manifest.Ptr(true)},
	}
	imported := &manifest.Features{
		PullRequests: &manifest.PullRequests{Enabled: manifest.Ptr(false)},
	}

	diffs := compareFeatures(local, imported)
	found := make(map[string]bool)
	for _, d := range diffs {
		found[d.Field] = true
	}
	if !found["features.pull_requests"] {
		t.Error("expected diff for features.pull_requests")
	}
}

func TestCompareFeatures_PullRequestsCreation(t *testing.T) {
	local := &manifest.Features{
		PullRequests: &manifest.PullRequests{
			Enabled:  manifest.Ptr(true),
			Creation: manifest.Ptr(manifest.PullRequestCreationAll),
		},
	}
	imported := &manifest.Features{
		PullRequests: &manifest.PullRequests{
			Enabled:  manifest.Ptr(true),
			Creation: manifest.Ptr(manifest.PullRequestCreationCollaboratorsOnly),
		},
	}

	diffs := compareFeatures(local, imported)
	found := make(map[string]bool)
	for _, d := range diffs {
		found[d.Field] = true
	}
	if !found["features.pull_requests.creation"] {
		t.Error("expected diff for features.pull_requests.creation")
	}
	if found["features.pull_requests"] {
		t.Error("should not diff features.pull_requests when Enabled is the same")
	}
}

func TestCompareFeatures_PullRequestsNoDiff(t *testing.T) {
	local := &manifest.Features{
		PullRequests: &manifest.PullRequests{Enabled: manifest.Ptr(true)},
	}
	imported := &manifest.Features{
		PullRequests: &manifest.PullRequests{Enabled: manifest.Ptr(true)},
	}

	diffs := compareFeatures(local, imported)
	for _, d := range diffs {
		if strings.HasPrefix(d.Field, "features.pull_requests") {
			t.Errorf("unexpected diff: %s", d.Field)
		}
	}
}

func TestDiffRepository_KeepsRulesetRemovalForms(t *testing.T) {
	branch := manifest.RulesetTargetBranch
	local := manifest.RepositorySpec{
		Rulesets: []manifest.Ruleset{{
			Name:            "main",
			Target:          &branch,
			BypassActorsSet: true,
			Rules: manifest.RulesetRules{
				Deletion:             manifest.Ptr(true),
				PullRequest:          &manifest.RulesetPullRequest{Disabled: true},
				RequiredStatusChecks: &manifest.RulesetStatusChecks{Disabled: true},
			},
		}},
	}
	imported := manifest.Repository{Spec: manifest.RepositorySpec{
		Rulesets: []manifest.Ruleset{{
			Name:   "main",
			Target: &branch,
			Rules:  manifest.RulesetRules{Deletion: manifest.Ptr(true)},
		}},
	}}
	doc := &manifest.RepositoryDocument{
		Resource:   &manifest.Repository{Spec: local},
		SourcePath: "/tmp/test.yaml",
	}
	yamlData := []byte(`apiVersion: gh-infra/v1
kind: Repository
metadata:
  name: test
  owner: org
spec:
  rulesets:
    - name: main
      target: branch
      bypass_actors: []
      rules:
        deletion: true
        pull_request: false
        required_status_checks: false
`)
	mb := map[string][]byte{"/tmp/test.yaml": yamlData}
	rp, err := DiffRepository(DiffInput{
		Repos:         []*manifest.RepositoryDocument{doc},
		Imported:      &imported,
		ManifestBytes: mb,
	})
	if err != nil {
		t.Fatalf("DiffRepository error: %v", err)
	}
	if len(rp.Diffs) != 0 {
		t.Fatalf("GitHub matches the manifest, expected no diffs, got %+v", rp.Diffs)
	}
	if got := string(mb["/tmp/test.yaml"]); got != string(yamlData) {
		t.Errorf("manifest should be left as is, got:\n%s", got)
	}
}

func TestCompareRulesets_RemovedRuleStillOnGitHub(t *testing.T) {
	local := []manifest.Ruleset{{Name: "main", Rules: manifest.RulesetRules{
		PullRequest: &manifest.RulesetPullRequest{Disabled: true},
	}}}
	imported := preserveUnreturnedRulesetParams(local, []manifest.Ruleset{{Name: "main", Rules: manifest.RulesetRules{
		PullRequest: &manifest.RulesetPullRequest{RequiredApprovingReviewCount: manifest.Ptr(1)},
	}}})
	diffs := compareRulesets(local, imported)
	if len(diffs) != 1 || diffs[0].Field != "rulesets.main.rules.pull_request" || diffs[0].Old != "disabled" {
		t.Errorf("expected pull_request disabled -> enabled, got %+v", diffs)
	}
}

func TestMinimalRulesets_IgnoresBypassActorsPresence(t *testing.T) {
	actors := []manifest.RulesetBypassActor{{Role: "admin", BypassMode: "always"}}
	defaults := []manifest.Ruleset{{Name: "main", BypassActors: actors, BypassActorsSet: true}}
	imported := []manifest.Ruleset{{Name: "main", BypassActors: actors}}
	if got := minimalOverride(manifest.RepositorySpec{Rulesets: defaults}, manifest.RepositorySpec{}, manifest.RepositorySpec{Rulesets: imported}, itemsOf(manifest.RepositorySpec{Rulesets: imported})).Rulesets; len(got) != 0 {
		t.Errorf("same ruleset as defaults should not be an override, got %+v", got)
	}
}

func TestMinimalLabels_ComparesDescriptionByValue(t *testing.T) {
	defaults := []manifest.Label{{Name: "bug", Color: "d73a4a", Description: manifest.Ptr("A bug")}}
	imported := []manifest.Label{{Name: "bug", Color: "d73a4a", Description: manifest.Ptr("A bug")}}
	if got := minimalOverride(manifest.RepositorySpec{Labels: defaults}, manifest.RepositorySpec{}, manifest.RepositorySpec{Labels: imported}, nil).Labels; len(got) != 0 {
		t.Errorf("equal labels should not be an override, got %+v", got)
	}
	if diffs := compareLabels([]manifest.Label{{Name: "bug", Color: "d73a4a"}}, []manifest.Label{{Name: "bug", Color: "d73a4a", Description: manifest.Ptr("")}}); len(diffs) != 0 {
		t.Errorf("nil and empty descriptions should compare equal, got %+v", diffs)
	}
}

func TestLabels_CaseOnlyDifference(t *testing.T) {
	local := []manifest.Label{{Name: "bug", Color: "d73a4a"}}
	imported := []manifest.Label{{Name: "Bug", Color: "d73a4a"}}

	diffs := compareLabels(local, imported)
	if len(diffs) != 1 {
		t.Fatalf("expected one diff for the label, got %+v", diffs)
	}
	if diffs[0].Field != "labels.Bug" || diffs[0].Old != "bug #d73a4a" || diffs[0].New != "Bug #d73a4a" {
		t.Errorf("diff = %+v, want labels.Bug: bug #d73a4a -> Bug #d73a4a", diffs[0])
	}

	got := minimalOverride(manifest.RepositorySpec{Labels: local}, manifest.RepositorySpec{}, manifest.RepositorySpec{Labels: imported}, nil).Labels
	if len(got) != 1 || got[0].Name != "Bug" {
		t.Errorf("minimalLabels = %+v, want GitHub's casing Bug as an override", got)
	}
}

// importSetEntry runs DiffRepositorySet for the first entry of a RepositorySet
// manifest and returns the result and the updated YAML.
func importSetEntry(t *testing.T, content string, imported manifest.RepositorySpec) (RepoResult, string) {
	t.Helper()
	path := filepath.Join(t.TempDir(), "set.yaml")
	if err := os.WriteFile(path, []byte(content), 0644); err != nil {
		t.Fatal(err)
	}
	parsed, err := manifest.ParseAll(path)
	if err != nil {
		t.Fatal(err)
	}
	mb := map[string][]byte{path: []byte(content)}
	rp, err := DiffRepositorySet(DiffInput{
		Repos:         parsed.RepositoryDocs[:1],
		Imported:      &manifest.Repository{Spec: imported},
		ManifestBytes: mb,
	})
	if err != nil {
		t.Fatal(err)
	}
	return rp, string(mb[path])
}

func TestDiffRepositorySet_NoneOnGitHubWritesEmpty(t *testing.T) {
	const defaults = `apiVersion: gh-infra/v1
kind: RepositorySet
metadata:
  owner: org
defaults:
  spec:
    topics: [go]
    labels:
      - name: bug
        color: d73a4a
    variables:
      - name: ENV
        value: prod
    branch_protection:
      - pattern: main
        required_reviews: 1
    rulesets:
      - name: main
        rules:
          non_fast_forward: true
repositories:
  - name: repo
`
	for _, tt := range []struct {
		name    string
		content string
	}{
		{"without spec", defaults},
		{"with spec", defaults + "    spec:\n      description: hello\n"},
	} {
		t.Run(tt.name, func(t *testing.T) {
			imported := manifest.RepositorySpec{}
			if tt.name == "with spec" {
				imported.Description = manifest.Ptr("hello")
			}
			rp, updated := importSetEntry(t, tt.content, imported)

			fields := map[string]bool{}
			for _, d := range rp.Diffs {
				fields[d.Field] = true
			}
			for _, key := range []string{"topics", "labels", "variables", "branch_protection", "rulesets"} {
				if !fields[key] {
					t.Errorf("expected a %s diff, got %+v", key, rp.Diffs)
				}
				if !strings.Contains(updated, key+": []") {
					t.Errorf("expected %s: [] in:\n%s", key, updated)
				}
			}
			if len(rp.Warnings) != 0 {
				t.Errorf("expected no warnings, got %+v", rp.Warnings)
			}

			// Importing again over the written YAML changes nothing.
			again, after := importSetEntry(t, updated, imported)
			if again.HasChanges() || after != updated {
				t.Errorf("second import: diffs %+v\n%s", again.Diffs, after)
			}
		})
	}
}

func TestDiffRepositorySet_EntryAlreadyEmpty(t *testing.T) {
	content := `apiVersion: gh-infra/v1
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
      labels: []
`
	rp, updated := importSetEntry(t, content, manifest.RepositorySpec{})
	if rp.HasChanges() || updated != content {
		t.Errorf("expected no changes, got %+v\n%s", rp.Diffs, updated)
	}
}

// A hex color that YAML would resolve as a number is written quoted.
func TestDiffRepositorySet_QuotesLabelColor(t *testing.T) {
	content := `apiVersion: gh-infra/v1
kind: RepositorySet
metadata:
  owner: org
repositories:
  - name: repo
`
	imported := manifest.RepositorySpec{
		Labels: []manifest.Label{{Name: "a", Color: "5319e7"}, {Name: "b", Color: "008672"}},
	}
	_, updated := importSetEntry(t, content, imported)
	for _, want := range []string{`color: "5319e7"`, `color: "008672"`} {
		if !strings.Contains(updated, want) {
			t.Errorf("missing %s in:\n%s", want, updated)
		}
	}
}

func TestDiffRepositorySet_PartialDefaultsWarns(t *testing.T) {
	content := `apiVersion: gh-infra/v1
kind: RepositorySet
metadata:
  owner: org
defaults:
  spec:
    labels:
      - name: a
        color: aaaaaa
      - name: b
        color: bbbbbb
      - name: c
        color: cccccc
    variables:
      - name: X
        value: "1"
      - name: Y
        value: "2"
repositories:
  - name: repo
`
	imported := manifest.RepositorySpec{
		Labels:    []manifest.Label{{Name: "A", Color: "aaaaaa"}, {Name: "b", Color: "bbbbbb"}},
		Variables: []manifest.Variable{{Name: "X", Value: "1"}},
	}
	rp, _ := importSetEntry(t, content, imported)

	got := map[string]string{}
	for _, w := range rp.Warnings {
		if w.Target != "org/repo" {
			t.Errorf("warning target = %q", w.Target)
		}
		got[w.Field] = w.Message
	}
	if len(got) != 2 || !strings.Contains(got["labels"], "not on GitHub: c ") || !strings.Contains(got["variables"], "not on GitHub: Y ") {
		t.Errorf("warnings = %+v", rp.Warnings)
	}
}

func TestDiffRepositorySet_EntryItemsGoneFromGitHub(t *testing.T) {
	content := `apiVersion: gh-infra/v1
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
      description: hello
      labels:
        - name: own
          color: "111111"
`
	_, updated := importSetEntry(t, content, manifest.RepositorySpec{Description: manifest.Ptr("hello")})
	if !strings.Contains(updated, "      description: hello\n      labels: []\n") {
		t.Errorf("expected labels: [] next to description:\n%s", updated)
	}
}

func TestMinimalOverride_SecurityAndReleaseImmutability(t *testing.T) {
	defaults := manifest.RepositorySpec{
		ReleaseImmutability: manifest.Ptr(true),
		Security:            &manifest.Security{VulnerabilityAlerts: manifest.Ptr(true), AutomatedSecurityFixes: manifest.Ptr(true)},
	}
	imported := manifest.RepositorySpec{
		ReleaseImmutability: manifest.Ptr(false),
		Security:            &manifest.Security{VulnerabilityAlerts: manifest.Ptr(true), AutomatedSecurityFixes: manifest.Ptr(false)},
	}

	override := minimalOverride(defaults, manifest.RepositorySpec{}, imported, itemsOf(imported))

	if override.ReleaseImmutability == nil || *override.ReleaseImmutability {
		t.Errorf("ReleaseImmutability should be false, got %v", override.ReleaseImmutability)
	}
	want := &manifest.Security{AutomatedSecurityFixes: manifest.Ptr(false)}
	if !reflect.DeepEqual(override.Security, want) {
		t.Errorf("Security = %+v, want only automated_security_fixes: false", override.Security)
	}
	if o := minimalOverride(imported, manifest.RepositorySpec{}, imported, itemsOf(imported)); o.ReleaseImmutability != nil || o.Security != nil {
		t.Errorf("same as defaults should write nothing, got %v %+v", o.ReleaseImmutability, o.Security)
	}
}

func TestMinimalOverride_Milestones(t *testing.T) {
	gh := []manifest.Milestone{{Title: "v1", State: manifest.Ptr("closed")}}
	for _, tt := range []struct {
		name     string
		defaults []manifest.Milestone
		want     []manifest.Milestone
		wantSet  bool
	}{
		{name: "same on the fields defaults set", defaults: []manifest.Milestone{{Title: "v1"}}},
		{name: "state differs", defaults: []manifest.Milestone{{Title: "v1", State: manifest.Ptr("open")}}, want: gh},
		{name: "extra default milestone", defaults: []manifest.Milestone{{Title: "v1"}, {Title: "v0"}}, want: gh},
		{name: "no defaults", want: gh},
	} {
		t.Run(tt.name, func(t *testing.T) {
			o := minimalOverride(manifest.RepositorySpec{Milestones: tt.defaults}, manifest.RepositorySpec{}, manifest.RepositorySpec{Milestones: gh}, nil)
			if !reflect.DeepEqual(o.Milestones, tt.want) {
				t.Errorf("Milestones = %+v, want %+v", o.Milestones, tt.want)
			}
		})
	}

	o := minimalOverride(manifest.RepositorySpec{Milestones: gh}, manifest.RepositorySpec{}, manifest.RepositorySpec{}, nil)
	if !o.MilestonesSet || o.Milestones == nil || len(o.Milestones) != 0 {
		t.Errorf("GitHub without milestones should write [], got %+v (set %v)", o.Milestones, o.MilestonesSet)
	}
}

func TestCompareMilestones(t *testing.T) {
	gh := []manifest.Milestone{{Title: "v1", State: manifest.Ptr("closed"), DueOn: manifest.Ptr("2025-12-31")}}
	for _, tt := range []struct {
		name  string
		local []manifest.Milestone
		want  []string
	}{
		{name: "fields left out", local: []manifest.Milestone{{Title: "v1"}}},
		{name: "empty equals absent", local: []manifest.Milestone{{Title: "v1", Description: manifest.Ptr("")}}},
		{name: "state differs", local: []manifest.Milestone{{Title: "v1", State: manifest.Ptr("open")}}, want: []string{"milestones.v1"}},
		{name: "only on GitHub", want: []string{"milestones.v1"}},
		{name: "only in the manifest", local: []manifest.Milestone{{Title: "v1"}, {Title: "v2"}}, want: []string{"milestones.v2"}},
	} {
		t.Run(tt.name, func(t *testing.T) {
			var got []string
			for _, d := range compareMilestones(tt.local, gh) {
				got = append(got, d.Field)
			}
			if !reflect.DeepEqual(got, tt.want) {
				t.Errorf("fields = %v, want %v", got, tt.want)
			}
		})
	}
}

// GitHub does not return secret values, so importing environments keeps the
// secrets the manifest declares for them.
func TestDiffRepository_PreservesEnvironmentSecrets(t *testing.T) {
	yamlData := []byte(`apiVersion: gh-infra/v1
kind: Repository
metadata:
  name: test
  owner: org
spec:
  environments:
    - name: production
      wait_timer: 5
      secrets:
        - name: TOKEN
          value: "${ENV_TOKEN}"
`)
	path := filepath.Join(t.TempDir(), "test.yaml")
	if err := os.WriteFile(path, yamlData, 0o644); err != nil {
		t.Fatal(err)
	}
	parsed, err := manifest.ParseAll(path)
	if err != nil {
		t.Fatal(err)
	}
	imported := &manifest.Repository{Spec: manifest.RepositorySpec{Environments: []manifest.Environment{{
		Name: "production", WaitTimer: manifest.Ptr(10),
		Variables: []manifest.Variable{{Name: "REGION", Value: "eu"}},
	}}}}
	mb := map[string][]byte{path: yamlData}
	rp, err := DiffRepository(DiffInput{Repos: parsed.RepositoryDocs, Imported: imported, ManifestBytes: mb})
	if err != nil {
		t.Fatal(err)
	}
	fields := map[string]bool{}
	for _, d := range rp.Diffs {
		if strings.Contains(d.Field, "secret") {
			t.Errorf("secrets reported as a change: %+v", d)
		}
		fields[d.Field] = true
	}
	for _, want := range []string{"environments.production.wait_timer", "environments.production.variables.REGION"} {
		if !fields[want] {
			t.Errorf("no %s diff in %+v", want, rp.Diffs)
		}
	}
	updated := string(rp.ManifestEdits[path])
	for _, want := range []string{"wait_timer: 10", "REGION", "${ENV_TOKEN}"} {
		if !strings.Contains(updated, want) {
			t.Errorf("updated manifest lacks %s:\n%s", want, updated)
		}
	}
}

// An entry writes an environment's secrets only when they differ from the
// defaults', and keeps its own.
func TestMinimalEnvironments_Secrets(t *testing.T) {
	defaults := []manifest.Environment{{Name: "production", Secrets: []manifest.Secret{{Name: "TOKEN", Value: "${ENV_TOKEN}"}}}}
	same := minimalEnvironments(defaults, nil, []manifest.Environment{{Name: "production", Secrets: defaults[0].Secrets}})
	if len(same) != 0 {
		t.Errorf("same secrets as the defaults written: %+v", same)
	}
	own := []manifest.Secret{{Name: "TOKEN", Value: "${ENV_TOKEN}"}, {Name: "EXTRA", Value: "${ENV_EXTRA}"}}
	got := minimalEnvironments(defaults, nil, []manifest.Environment{{Name: "production", Secrets: own}})
	if len(got) != 1 || len(got[0].Secrets) != 2 {
		t.Errorf("the entry's own secret lost: %+v", got)
	}
}

func TestCompareEnvironments_NewOnGitHub(t *testing.T) {
	diffs := compareEnvironments(nil, []manifest.Environment{{
		Name: "staging", WaitTimer: manifest.Ptr(0),
		DeploymentBranchPolicy: &manifest.DeploymentBranchPolicy{CustomBranchPolicies: []manifest.DeploymentBranchRule{{Name: "v*", Type: "tag"}}},
		Variables:              []manifest.Variable{{Name: "REGION", Value: "eu"}},
	}})
	got := map[string]any{}
	for _, d := range diffs {
		got[d.Field] = d.New
	}
	if got["environments.staging.deployment_branch_policy"] != "custom: [tag:v*]" || got["environments.staging.variables.REGION"] != "eu" {
		t.Errorf("diffs = %+v", diffs)
	}
}

// When the environments could not be read, export leaves them unset and
// import --into leaves the manifest's alone instead of reading them as none.
func TestDiffRepository_EnvironmentsNotRead(t *testing.T) {
	local := manifest.RepositorySpec{Environments: []manifest.Environment{{Name: "production", Secrets: []manifest.Secret{{Name: "TOKEN", Value: "${ENV_TOKEN}"}}}}}
	if diffs := compareSpecs(local, manifest.RepositorySpec{}); len(diffs) == 0 {
		t.Fatal("compareSpecs sees no difference; the test would pass for nothing")
	}
	envs, set := importedEnvironments(local, manifest.RepositorySpec{})
	if len(envs) != 1 || envs[0].Secrets[0].Value != "${ENV_TOKEN}" || set != local.EnvironmentsSet {
		t.Errorf("environments = %+v", envs)
	}
	envs, _ = importedEnvironments(local, manifest.RepositorySpec{EnvironmentsSet: true})
	if len(envs) != 0 {
		t.Errorf("environments read as none were kept: %+v", envs)
	}
}

// Both kinds keep what GitHub cannot return (secrets, label_sync) as the
// manifest has it and change only what GitHub returned differently.
func TestDiff_KeepsLocalOnlyFields(t *testing.T) {
	tests := []struct {
		name string
		yaml string
		diff func(DiffInput) (RepoResult, error)
	}{
		{
			name: "Repository",
			yaml: `apiVersion: gh-infra/v1
kind: Repository
metadata:
  name: repo
  owner: org
spec:
  description: old
  label_sync: mirror
  secrets:
    - name: TOKEN
      value: "${TOKEN}"
`,
			diff: DiffRepository,
		},
		{
			name: "RepositorySet",
			yaml: `apiVersion: gh-infra/v1
kind: RepositorySet
metadata:
  owner: org
defaults:
  spec:
    description: old
    secrets:
      - name: SHARED
        value: "${SHARED}"
repositories:
  - name: repo
    spec:
      label_sync: mirror
      secrets:
        - name: TOKEN
          value: "${TOKEN}"
`,
			diff: DiffRepositorySet,
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			path := filepath.Join(t.TempDir(), "repo.yaml")
			if err := os.WriteFile(path, []byte(tt.yaml), 0o644); err != nil {
				t.Fatal(err)
			}
			parsed, err := manifest.ParseAll(path)
			if err != nil {
				t.Fatal(err)
			}
			imported := &manifest.Repository{Spec: manifest.RepositorySpec{Description: manifest.Ptr("new")}}
			mb := map[string][]byte{path: []byte(tt.yaml)}
			rp, err := tt.diff(DiffInput{Repos: parsed.RepositoryDocs, Imported: imported, ManifestBytes: mb})
			if err != nil {
				t.Fatal(err)
			}
			if len(rp.Diffs) == 0 {
				t.Fatal("no diffs; want the description change")
			}
			for _, d := range rp.Diffs {
				if d.Field != "description" {
					t.Errorf("unexpected diff: %+v", d)
				}
			}
			updated := string(rp.ManifestEdits[path])
			for _, want := range []string{"description: new", "label_sync: mirror", "name: TOKEN", "${TOKEN}"} {
				if !strings.Contains(updated, want) {
					t.Errorf("updated manifest lacks %q:\n%s", want, updated)
				}
			}
		})
	}
}

// keepLocalOnly copies every field GitHub cannot return from the manifest
// into the imported spec. Neither kind writes secrets or label_sync back
// from it today, so this is checked here rather than through the edited
// manifest.
func TestKeepLocalOnly(t *testing.T) {
	local := manifest.RepositorySpec{
		LabelSync: manifest.Ptr("mirror"),
		Secrets:   []manifest.Secret{{Name: "TOKEN", Value: "${TOKEN}"}},
		Environments: []manifest.Environment{{
			Name:    "production",
			Secrets: []manifest.Secret{{Name: "ENV_TOKEN", Value: "${ENV_TOKEN}"}},
		}},
	}
	imported := manifest.RepositorySpec{
		Description:  manifest.Ptr("new"),
		Environments: []manifest.Environment{{Name: "production"}},
	}
	keepLocalOnly(&imported, local, nil)

	if !reflect.DeepEqual(imported.Secrets, local.Secrets) {
		t.Errorf("secrets = %+v, want %+v", imported.Secrets, local.Secrets)
	}
	if imported.LabelSync == nil || *imported.LabelSync != "mirror" {
		t.Errorf("label_sync = %v, want mirror", imported.LabelSync)
	}
	if len(imported.Environments) != 1 || !reflect.DeepEqual(imported.Environments[0].Secrets, local.Environments[0].Secrets) {
		t.Errorf("environments = %+v, want the manifest's environment secrets", imported.Environments)
	}
	if imported.Description == nil || *imported.Description != "new" {
		t.Errorf("description = %v, want the imported value", imported.Description)
	}
}

// allowed_merge_methods is a set: import keeps the manifest's order when
// GitHub has the same methods, and writes GitHub's list when they differ.
func TestDiffRepository_AllowedMergeMethods(t *testing.T) {
	tests := []struct {
		name      string
		imported  []string
		wantDiff  bool
		wantInYML string
	}{
		{name: "the same order", imported: []string{"squash", "rebase"}},
		{name: "another order", imported: []string{"rebase", "squash"}},
		{name: "other methods", imported: []string{"merge"}, wantDiff: true, wantInYML: "- merge"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			yamlData := `apiVersion: gh-infra/v1
kind: Repository
metadata:
  name: test
  owner: org
spec:
  rulesets:
    - name: main
      rules:
        pull_request:
          required_approving_review_count: 1
          allowed_merge_methods:
            - squash
            - rebase
`
			path := filepath.Join(t.TempDir(), "test.yaml")
			if err := os.WriteFile(path, []byte(yamlData), 0o644); err != nil {
				t.Fatal(err)
			}
			parsed, err := manifest.ParseAll(path)
			if err != nil {
				t.Fatal(err)
			}
			importedRulesets := []manifest.Ruleset{{
				Name: "main",
				Rules: manifest.RulesetRules{PullRequest: &manifest.RulesetPullRequest{
					RequiredApprovingReviewCount: manifest.Ptr(1),
					AllowedMergeMethods:          tt.imported,
				}},
			}}
			imported := &manifest.Repository{Spec: manifest.RepositorySpec{Rulesets: importedRulesets}}
			mb := map[string][]byte{path: []byte(yamlData)}
			rp, err := DiffRepository(DiffInput{Repos: parsed.RepositoryDocs, Imported: imported, ManifestBytes: mb})
			if err != nil {
				t.Fatal(err)
			}
			if got := len(rp.Diffs) > 0; got != tt.wantDiff {
				t.Fatalf("diffs = %+v, want a diff: %v", rp.Diffs, tt.wantDiff)
			}
			if tt.wantDiff {
				if rp.Diffs[0].Field != "rulesets.main.rules.pull_request" {
					t.Errorf("diff field = %s", rp.Diffs[0].Field)
				}
				if updated := string(rp.ManifestEdits[path]); !strings.Contains(updated, tt.wantInYML) || strings.Contains(updated, "- squash") {
					t.Errorf("updated manifest does not have GitHub's methods:\n%s", updated)
				}
			}
			if !slices.Equal(importedRulesets[0].Rules.PullRequest.AllowedMergeMethods, tt.imported) {
				t.Error("imported rulesets must not be modified")
			}
		})
	}
}

// itemsOf stands for DiffInput.PlanLeaves where GitHub has the items of spec
// as they are written.
func itemsOf(spec manifest.RepositorySpec) func(manifest.RepositorySpec) bool {
	return func(items manifest.RepositorySpec) bool {
		for _, r := range items.Rulesets {
			r.BypassActorsSet = false
			if !slices.ContainsFunc(spec.Rulesets, func(g manifest.Ruleset) bool { return reflect.DeepEqual(g, r) }) {
				return false
			}
		}
		for _, p := range items.ActionsPolicies {
			if !slices.ContainsFunc(spec.ActionsPolicies, func(g manifest.ActionsPolicy) bool { return reflect.DeepEqual(g, p) }) {
				return false
			}
		}
		return true
	}
}
