package importer

import (
	"context"
	"errors"
	"fmt"
	"os"
	"strings"
	"testing"

	"github.com/babarot/gh-infra/internal/gh"
	"github.com/babarot/gh-infra/internal/manifest"
	"github.com/babarot/gh-infra/internal/repository"
)

// fullState is a repository with every setting import reads.
func fullState() *repository.CurrentState {
	s := rtState()
	withEnvironments(s)
	s.Variables = map[string]string{"ENV": "prod"}
	s.Autolinks = map[string]*repository.CurrentAutolink{"JIRA-": {ID: 1, KeyPrefix: "JIRA-", URLTemplate: "https://jira.example/<num>", IsAlphanumeric: true}}
	s.Milestones = map[string]*repository.CurrentMilestone{"v1": {Number: 1, Title: "v1", State: "closed", DueOn: "2025-12-31"}}
	s.BranchProtection = map[string]*repository.CurrentBranchProtection{"main": {Pattern: "main", PullRequest: &repository.CurrentPullRequestRule{RequiredReviews: 1}}}
	s.Rulesets = map[string]*repository.CurrentRuleset{"main": {ID: 1, Name: "main", Target: "branch", Enforcement: "active",
		BypassActors: []repository.CurrentRulesetBypassActor{{ActorID: 5, ActorType: "RepositoryRole", BypassMode: "always"}},
		Conditions:   &repository.CurrentRulesetConditions{RefName: &repository.CurrentRulesetRefCondition{Include: []string{"~DEFAULT_BRANCH"}, Exclude: []string{}}}}}
	// The single settings differ from the defaults FetchRepository leaves
	// them at when they cannot be read.
	s.ReleaseImmutability = true
	s.Security = repository.CurrentSecurity{
		VulnerabilityAlerts: true, AutomatedSecurityFixes: true, PrivateVulnerabilityReporting: true,
		SecretScanning: manifest.Ptr(true), SecretScanningPushProtection: manifest.Ptr(true),
		CodeScanningDefaultSetup: manifest.Ptr(true),
	}
	s.MergeStrategy.AllowAutoMerge = true
	s.MergeStrategy.AllowUpdateBranch = true
	s.Features.PullRequests = false
	return s
}

// unreadCases leave one setting of fullState unread, as FetchRepository
// does: unset, and named in Unread.
var unreadCases = []struct {
	key   string
	unset func(*repository.CurrentState)
}{
	{"labels", func(s *repository.CurrentState) { s.Labels = nil }},
	{"autolinks", func(s *repository.CurrentState) { s.Autolinks = nil }},
	{"variables", func(s *repository.CurrentState) { s.Variables = nil }},
	{"milestones", func(s *repository.CurrentState) { s.Milestones = nil }},
	{"rulesets", func(s *repository.CurrentState) { s.Rulesets = nil }},
	{"branch_protection", func(s *repository.CurrentState) { s.BranchProtection = nil }},
	{"environments", func(s *repository.CurrentState) { s.Environments = nil }},
	{"actions", func(s *repository.CurrentState) { s.Actions = repository.CurrentActions{} }},
	{"environments.production.variables", func(s *repository.CurrentState) { s.Environments["production"].Variables = nil }},
	{"environments.production.deployment_branch_policy", func(s *repository.CurrentState) { s.Environments["production"].BranchRules = nil }},
	{"rulesets.main.bypass_actors", func(s *repository.CurrentState) {
		s.Rulesets["main"].BypassActors, s.Rulesets["main"].BypassActorsUnread = nil, true
	}},
	{"release_immutability", func(s *repository.CurrentState) { s.ReleaseImmutability = false }},
	{"security.vulnerability_alerts", func(s *repository.CurrentState) { s.Security.VulnerabilityAlerts = false }},
	{"security.automated_security_fixes", func(s *repository.CurrentState) { s.Security.AutomatedSecurityFixes = false }},
	{"security.private_vulnerability_reporting", func(s *repository.CurrentState) { s.Security.PrivateVulnerabilityReporting = false }},
	{"security.secret_scanning", func(s *repository.CurrentState) { s.Security.SecretScanning = nil }},
	{"security.secret_scanning_push_protection", func(s *repository.CurrentState) { s.Security.SecretScanningPushProtection = nil }},
	{"security.code_scanning_default_setup", func(s *repository.CurrentState) { s.Security.CodeScanningDefaultSetup = nil }},
	{"merge_strategy.allow_auto_merge", func(s *repository.CurrentState) { s.MergeStrategy.AllowAutoMerge = false }},
	{"merge_strategy.allow_update_branch", func(s *repository.CurrentState) { s.MergeStrategy.AllowUpdateBranch = false }},
	{"merge_strategy.squash_merge_commit_title", func(s *repository.CurrentState) { s.MergeStrategy.SquashMergeCommitTitle = "" }},
	{"features.pull_requests", func(s *repository.CurrentState) {
		s.Features.PullRequests, s.Features.PullRequestCreation = true, manifest.PullRequestCreationAll
	}},
}

func hasWarning(ws []RepoWarning, field, message string) bool {
	for _, w := range ws {
		if w.Field == field && strings.Contains(w.Message, message) {
			return true
		}
	}
	return false
}

// import --into keeps the manifest's value of a setting that could not be
// read, and says so, rather than removing it as if GitHub had none.
func TestImportIntoRepositoryKeepsUnread(t *testing.T) {
	ctx := context.Background()
	resolver := manifest.NewResolver(rtRunner{})
	for _, tt := range unreadCases {
		t.Run(tt.key, func(t *testing.T) {
			path, data := writeYAML(t, repository.ToManifest(ctx, fullState(), resolver))
			parsed, err := manifest.ParseAll(path)
			if err != nil {
				t.Fatal(err)
			}
			current := fullState()
			tt.unset(current)
			unread := map[string]error{tt.key: fmt.Errorf("fetch: %w", gh.ErrNotFound)}
			current.Unread = unread
			imported := repository.ToManifest(ctx, current, resolver)

			rp, err := DiffRepository(DiffInput{Repos: parsed.RepositoryDocs, Imported: imported, ManifestBytes: map[string][]byte{path: data}, Unread: unread})
			if err != nil {
				t.Fatal(err)
			}
			if len(rp.Diffs) > 0 || len(rp.ManifestEdits) > 0 {
				t.Errorf("changed the manifest from what could not be read: %+v", rp.Diffs)
			}
			if !hasWarning(rp.Warnings, tt.key, "could not be read (HTTP 404); left as in the manifest") {
				t.Errorf("no warning for %s: %+v", tt.key, rp.Warnings)
			}

			// What GitHub does not have is still removed. Environments that
			// are nil were not read (#296), so none is an empty map.
			current.Unread = nil
			if tt.key == "environments" {
				current.Environments = map[string]*repository.CurrentEnvironment{}
			}
			none, err := DiffRepository(DiffInput{Repos: parsed.RepositoryDocs, Imported: repository.ToManifest(ctx, current, resolver), ManifestBytes: map[string][]byte{path: data}})
			if err != nil {
				t.Fatal(err)
			}
			if len(none.ManifestEdits) == 0 {
				t.Errorf("read as none, %s should change the manifest", tt.key)
			}
		})
	}
}

// Secret scanning that GitHub does not offer on the repository is off, not
// unread: import --into keeps the manifest's false, and removes its true,
// which plan would reject.
func TestImportIntoSecretScanningNotOffered(t *testing.T) {
	ctx := context.Background()
	resolver := manifest.NewResolver(rtRunner{})
	for _, enabled := range []bool{false, true} {
		t.Run(fmt.Sprint(enabled), func(t *testing.T) {
			local := fullState()
			local.Security.SecretScanning, local.Security.SecretScanningPushProtection = manifest.Ptr(enabled), manifest.Ptr(enabled)
			path, data := writeYAML(t, repository.ToManifest(ctx, local, resolver))
			parsed, err := manifest.ParseAll(path)
			if err != nil {
				t.Fatal(err)
			}
			current := fullState()
			current.Security.SecretScanning, current.Security.SecretScanningPushProtection = nil, nil

			rp, err := DiffRepository(DiffInput{Repos: parsed.RepositoryDocs, Imported: repository.ToManifest(ctx, current, resolver), ManifestBytes: map[string][]byte{path: data}})
			if err != nil {
				t.Fatal(err)
			}
			if changed := len(rp.ManifestEdits) > 0; changed != enabled {
				t.Errorf("manifest changed: %v, want %v (diffs %+v)", changed, enabled, rp.Diffs)
			}
			if len(rp.Warnings) > 0 {
				t.Errorf("warnings %+v, want none", rp.Warnings)
			}
		})
	}
}

// Code scanning that GitHub does not offer on the repository is off, not
// unread: import --into keeps the manifest's false, and removes its true,
// which plan would reject.
func TestImportIntoCodeScanningNotOffered(t *testing.T) {
	ctx := context.Background()
	resolver := manifest.NewResolver(rtRunner{})
	for _, enabled := range []bool{false, true} {
		t.Run(fmt.Sprint(enabled), func(t *testing.T) {
			local := fullState()
			local.Security.CodeScanningDefaultSetup = manifest.Ptr(enabled)
			path, data := writeYAML(t, repository.ToManifest(ctx, local, resolver))
			parsed, err := manifest.ParseAll(path)
			if err != nil {
				t.Fatal(err)
			}
			current := fullState()
			current.Security.CodeScanningDefaultSetup = nil

			rp, err := DiffRepository(DiffInput{Repos: parsed.RepositoryDocs, Imported: repository.ToManifest(ctx, current, resolver), ManifestBytes: map[string][]byte{path: data}})
			if err != nil {
				t.Fatal(err)
			}
			if changed := len(rp.ManifestEdits) > 0; changed != enabled {
				t.Errorf("manifest changed: %v, want %v (diffs %+v)", changed, enabled, rp.Diffs)
			}
			if len(rp.Warnings) > 0 {
				t.Errorf("warnings %+v, want none", rp.Warnings)
			}
		})
	}
}

// In a RepositorySet entry, secret scanning that GitHub does not offer is
// written as false when the defaults enable it, so the entry plans cleanly.
func TestImportIntoRepositorySetSecretScanningNotOffered(t *testing.T) {
	ctx := context.Background()
	resolver := manifest.NewResolver(rtRunner{})
	set := map[string]any{
		"apiVersion": manifest.APIVersion,
		"kind":       manifest.KindRepositorySet,
		"metadata":   map[string]any{"owner": "o"},
		// The other security settings as on GitHub: only secret scanning
		// differs from the defaults.
		"defaults": map[string]any{"spec": map[string]any{"security": map[string]any{
			"vulnerability_alerts": true, "automated_security_fixes": true, "private_vulnerability_reporting": true,
			"secret_scanning": true, "secret_scanning_push_protection": true,
		}}},
		"repositories": []map[string]any{{"name": "r"}},
	}
	path, data := writeYAML(t, set)
	parsed, err := manifest.ParseAll(path)
	if err != nil {
		t.Fatalf("%v\n%s", err, data)
	}
	current := fullState()
	current.Security.SecretScanning, current.Security.SecretScanningPushProtection = nil, nil

	rp, err := DiffRepositorySet(DiffInput{Repos: parsed.RepositoryDocs, Imported: repository.ToManifest(ctx, current, resolver), ManifestBytes: map[string][]byte{path: data}})
	if err != nil {
		t.Fatal(err)
	}
	edited, ok := rp.ManifestEdits[path]
	if !ok {
		t.Fatal("import did not write the entry")
	}
	if err := os.WriteFile(path, edited, 0o644); err != nil {
		t.Fatal(err)
	}
	reparsed, err := manifest.ParseAll(path)
	if err != nil {
		t.Fatalf("%v\n%s", err, edited)
	}
	repo := reparsed.Repositories[0]
	if s := repo.Spec.Security; s.SecretScanning == nil || *s.SecretScanning || s.SecretScanningPushProtection == nil || *s.SecretScanningPushProtection {
		t.Errorf("entry security %+v, want secret scanning and push protection false\n%s", s, edited)
	}
	if changes := repository.Diff(ctx, repo, current, repository.DiffOptions{Resolver: resolver.For("o")}); len(changes) > 0 {
		t.Errorf("plan after import changes %+v\n%s", changes, edited)
	}
}

// In a RepositorySet entry, code scanning that GitHub does not offer is
// written as false when the defaults enable it, so the entry plans cleanly.
func TestImportIntoRepositorySetCodeScanningNotOffered(t *testing.T) {
	ctx := context.Background()
	resolver := manifest.NewResolver(rtRunner{})
	set := map[string]any{
		"apiVersion": manifest.APIVersion,
		"kind":       manifest.KindRepositorySet,
		"metadata":   map[string]any{"owner": "o"},
		// The other security settings as on GitHub: only code scanning
		// differs from the defaults.
		"defaults": map[string]any{"spec": map[string]any{"security": map[string]any{
			"vulnerability_alerts": true, "automated_security_fixes": true, "private_vulnerability_reporting": true,
			"secret_scanning": true, "secret_scanning_push_protection": true, "code_scanning_default_setup": true,
		}}},
		"repositories": []map[string]any{{"name": "r"}},
	}
	path, data := writeYAML(t, set)
	parsed, err := manifest.ParseAll(path)
	if err != nil {
		t.Fatalf("%v\n%s", err, data)
	}
	current := fullState()
	current.Security.CodeScanningDefaultSetup = nil

	rp, err := DiffRepositorySet(DiffInput{Repos: parsed.RepositoryDocs, Imported: repository.ToManifest(ctx, current, resolver), ManifestBytes: map[string][]byte{path: data}})
	if err != nil {
		t.Fatal(err)
	}
	edited, ok := rp.ManifestEdits[path]
	if !ok {
		t.Fatal("import did not write the entry")
	}
	if err := os.WriteFile(path, edited, 0o644); err != nil {
		t.Fatal(err)
	}
	reparsed, err := manifest.ParseAll(path)
	if err != nil {
		t.Fatalf("%v\n%s", err, edited)
	}
	repo := reparsed.Repositories[0]
	if s := repo.Spec.Security; s.CodeScanningDefaultSetup == nil || *s.CodeScanningDefaultSetup {
		t.Errorf("entry security %+v, want code scanning default setup false\n%s", s, edited)
	}
	if changes := repository.Diff(ctx, repo, current, repository.DiffOptions{Resolver: resolver.For("o")}); len(changes) > 0 {
		t.Errorf("plan after import changes %+v\n%s", changes, edited)
	}
}

// In a RepositorySet entry, a setting that could not be read keeps the
// entry's override, and the defaults are not compared with it.
func TestImportIntoRepositorySetKeepsUnread(t *testing.T) {
	ctx := context.Background()
	resolver := manifest.NewResolver(rtRunner{})
	base := repository.ToManifest(ctx, fullState(), resolver)
	for _, tt := range []struct {
		name  string
		entry *manifest.RepositorySpec
	}{
		// `labels: []` opts the entry out of the defaults' labels.
		{name: "entry opts out of the defaults", entry: &manifest.RepositorySpec{LabelsSet: true}},
		{name: "entry inherits the defaults"},
	} {
		t.Run(tt.name, func(t *testing.T) {
			entry := map[string]any{"name": "r"}
			if tt.entry != nil {
				entry["spec"] = map[string]any{"labels": []any{}}
			}
			set := map[string]any{
				"apiVersion":   manifest.APIVersion,
				"kind":         manifest.KindRepositorySet,
				"metadata":     map[string]any{"owner": "o"},
				"defaults":     map[string]any{"spec": manifest.RepositorySpec{Labels: append([]manifest.Label{{Name: "extra", Color: "ffffff"}}, base.Spec.Labels...)}},
				"repositories": []map[string]any{entry},
			}
			path, data := writeYAML(t, set)
			parsed, err := manifest.ParseAll(path)
			if err != nil {
				t.Fatalf("%v\n%s", err, data)
			}
			current := fullState()
			current.Labels = nil
			unread := map[string]error{"labels": fmt.Errorf("fetch: %w", gh.ErrForbidden)}
			current.Unread = unread

			rp, err := DiffRepositorySet(DiffInput{Repos: parsed.RepositoryDocs, Imported: repository.ToManifest(ctx, current, resolver),
				ManifestBytes: map[string][]byte{path: data}, Unread: unread, PlanLeaves: planLeaves(ctx, current, resolver)})
			if err != nil {
				t.Fatal(err)
			}
			for _, d := range rp.Diffs {
				if strings.HasPrefix(d.Field, "labels") {
					t.Errorf("changed the entry's labels from what could not be read: %+v", d)
				}
			}
			if !hasWarning(rp.Warnings, "labels", "could not be read (HTTP 403)") {
				t.Errorf("no warning for labels: %+v", rp.Warnings)
			}
			if hasWarning(rp.Warnings, "labels", "in defaults but not on GitHub") {
				t.Errorf("compared the defaults with labels that could not be read: %+v", rp.Warnings)
			}

			// Read as none, the labels change an entry that inherits the
			// defaults (an entry that opts out has none either way).
			if tt.entry != nil {
				return
			}
			current.Unread = nil
			none, err := DiffRepositorySet(DiffInput{Repos: parsed.RepositoryDocs, Imported: repository.ToManifest(ctx, current, resolver),
				ManifestBytes: map[string][]byte{path: data}})
			if err != nil {
				t.Fatal(err)
			}
			changed := false
			for _, d := range none.Diffs {
				changed = changed || strings.HasPrefix(d.Field, "labels")
			}
			if !changed && !hasWarning(none.Warnings, "labels", "in defaults but not on GitHub") {
				t.Errorf("read as none, the labels should change the entry or warn: %+v %+v", none.Diffs, none.Warnings)
			}
		})
	}
}

// An entry that adds to the defaults' list keeps its own items only: the
// list that could not be read is not rewritten as the merged one.
func TestImportIntoRepositorySetKeepsUnreadOverride(t *testing.T) {
	ctx := context.Background()
	resolver := manifest.NewResolver(rtRunner{})
	set := map[string]any{
		"apiVersion": manifest.APIVersion,
		"kind":       manifest.KindRepositorySet,
		"metadata":   map[string]any{"owner": "o"},
		"defaults": map[string]any{"spec": map[string]any{
			"variables":    []map[string]any{{"name": "GLOBAL", "value": "old"}},
			"environments": []map[string]any{{"name": "production", "variables": []map[string]any{{"name": "TIER", "value": "1"}}}},
		}},
		"repositories": []map[string]any{{"name": "r", "spec": map[string]any{
			"variables":    []map[string]any{{"name": "REGION", "value": "jp"}},
			"environments": []map[string]any{{"name": "production", "variables": []map[string]any{{"name": "REGION", "value": "eu"}}}},
		}}},
	}
	path, data := writeYAML(t, set)
	parsed, err := manifest.ParseAll(path)
	if err != nil {
		t.Fatalf("%v\n%s", err, data)
	}
	for _, key := range []string{"variables", "environments.production.variables"} {
		t.Run(key, func(t *testing.T) {
			current := fullState()
			for _, tt := range unreadCases {
				if tt.key == key {
					tt.unset(current)
				}
			}
			unread := map[string]error{key: fmt.Errorf("fetch: %w", gh.ErrNotFound)}
			current.Unread = unread
			rp, err := DiffRepositorySet(DiffInput{Repos: parsed.RepositoryDocs, Imported: repository.ToManifest(ctx, current, resolver),
				ManifestBytes: map[string][]byte{path: data}, Unread: unread, PlanLeaves: planLeaves(ctx, current, resolver)})
			if err != nil {
				t.Fatal(err)
			}
			for _, d := range rp.Diffs {
				if strings.HasPrefix(d.Field, key) {
					t.Errorf("changed the entry's %s, which could not be read: %+v", key, d)
				}
			}
		})
	}
}

// An environment the override would leave out, since it matches the
// defaults, keeps the entry's part of it that could not be read.
func TestImportIntoRepositorySetKeepsUnreadEnvironmentPart(t *testing.T) {
	ctx := context.Background()
	resolver := manifest.NewResolver(rtRunner{})
	// The defaults match GitHub's production, but for its variables.
	defaultEnvs := repository.ToManifest(ctx, fullState(), resolver).Spec.Environments
	for i := range defaultEnvs {
		if defaultEnvs[i].Name == "production" {
			defaultEnvs[i].Variables = []manifest.Variable{{Name: "TIER", Value: "1"}}
		}
	}
	set := map[string]any{
		"apiVersion": manifest.APIVersion,
		"kind":       manifest.KindRepositorySet,
		"metadata":   map[string]any{"owner": "o"},
		"defaults":   map[string]any{"spec": manifest.RepositorySpec{Environments: defaultEnvs}},
		"repositories": []map[string]any{{"name": "r", "spec": map[string]any{
			"environments": []map[string]any{{"name": "production", "variables": []map[string]any{{"name": "TIER", "value": "1"}}}},
		}}},
	}
	path, data := writeYAML(t, set)
	parsed, err := manifest.ParseAll(path)
	if err != nil {
		t.Fatalf("%v\n%s", err, data)
	}
	current := fullState()
	current.Environments["production"].Variables = nil
	unread := map[string]error{"environments.production.variables": fmt.Errorf("fetch: %w", gh.ErrNotFound)}
	current.Unread = unread
	rp, err := DiffRepositorySet(DiffInput{Repos: parsed.RepositoryDocs, Imported: repository.ToManifest(ctx, current, resolver),
		ManifestBytes: map[string][]byte{path: data}, Unread: unread, PlanLeaves: planLeaves(ctx, current, resolver)})
	if err != nil {
		t.Fatal(err)
	}
	for _, d := range rp.Diffs {
		if strings.HasPrefix(d.Field, "environments") {
			t.Errorf("changed the entry's environment, whose variables could not be read: %+v", d)
		}
	}
}

// A setting put back as the manifest has it leaves no empty object, which
// would be written as {} into an entry with no spec.
func TestKeepUnreadLeavesNoEmptyObject(t *testing.T) {
	unread := map[string]error{
		"merge_strategy.allow_auto_merge": gh.ErrForbidden,
		"features.pull_requests":          gh.ErrForbidden,
		"security.vulnerability_alerts":   gh.ErrForbidden,
	}
	var imported manifest.RepositorySpec
	keepUnread(&imported, manifest.RepositorySpec{}, unread)
	if imported.MergeStrategy != nil || imported.Features != nil || imported.Security != nil {
		t.Errorf("left empty objects: %+v %+v %+v", imported.MergeStrategy, imported.Features, imported.Security)
	}
}

// A merge strategy setting that could not be read is put back from its own
// field of the manifest, not from the one next to it.
func TestKeepUnreadMergeStrategyField(t *testing.T) {
	local := manifest.RepositorySpec{MergeStrategy: &manifest.MergeStrategy{
		AllowAutoMerge: manifest.Ptr(true), AllowUpdateBranch: manifest.Ptr(false),
	}}

	var imported manifest.RepositorySpec
	keepUnread(&imported, local, map[string]error{"merge_strategy.allow_update_branch": gh.ErrForbidden})
	if m := imported.MergeStrategy; m == nil || m.AllowUpdateBranch == nil || *m.AllowUpdateBranch || m.AllowAutoMerge != nil {
		t.Errorf("allow_update_branch: got %+v, want only allow_update_branch: false", m)
	}

	imported = manifest.RepositorySpec{}
	keepUnread(&imported, local, map[string]error{"merge_strategy.allow_auto_merge": gh.ErrForbidden})
	if m := imported.MergeStrategy; m == nil || m.AllowAutoMerge == nil || !*m.AllowAutoMerge || m.AllowUpdateBranch != nil {
		t.Errorf("allow_auto_merge: got %+v, want only allow_auto_merge: true", m)
	}
}

// The bypass actors of a ruleset that could not be read are put back from
// the same ruleset of the manifest. A ruleset the manifest does not declare
// is left as it is.
func TestKeepUnreadBypassActors(t *testing.T) {
	admin := []manifest.RulesetBypassActor{{Role: "admin", BypassMode: "always"}}
	team := []manifest.RulesetBypassActor{{Team: "sre", BypassMode: "pull_request"}}
	local := manifest.RepositorySpec{Rulesets: []manifest.Ruleset{
		{Name: "main", BypassActors: admin},
		{Name: "none", BypassActorsSet: true},
		{Name: "a.b", BypassActors: team},
	}}
	shared := []manifest.Ruleset{{Name: "main"}, {Name: "none"}, {Name: "a.b"}, {Name: "undeclared", BypassActors: team}}
	imported := manifest.RepositorySpec{Rulesets: shared}
	keepUnread(&imported, local, map[string]error{
		"rulesets.main.bypass_actors":       gh.ErrForbidden,
		"rulesets.none.bypass_actors":       gh.ErrForbidden,
		"rulesets.undeclared.bypass_actors": gh.ErrForbidden,
		"rulesets.gone.bypass_actors":       gh.ErrForbidden,
	})
	got := map[string]manifest.Ruleset{}
	for _, r := range imported.Rulesets {
		got[r.Name] = r
	}
	if r := got["main"]; len(r.BypassActors) != 1 || r.BypassActors[0].Role != "admin" {
		t.Errorf("main: %+v, want the manifest's admin", r.BypassActors)
	}
	if r := got["none"]; !r.BypassActorsSet || len(r.BypassActors) != 0 {
		t.Errorf("none: set %v %+v, want the manifest's []", r.BypassActorsSet, r.BypassActors)
	}
	if r := got["a.b"]; r.HasBypassActors() {
		t.Errorf("a.b, which was read: %+v", r.BypassActors)
	}
	if r := got["undeclared"]; len(r.BypassActors) != 1 || r.BypassActors[0].Team != "sre" {
		t.Errorf("undeclared: %+v, want it left as it was", r.BypassActors)
	}
	// The rulesets are shared with the other manifests of the repository.
	if shared[0].HasBypassActors() {
		t.Errorf("changed the shared rulesets: %+v", shared[0])
	}

	imported = manifest.RepositorySpec{Rulesets: []manifest.Ruleset{{Name: "a.b"}}}
	keepUnread(&imported, local, map[string]error{"rulesets.a.b.bypass_actors": gh.ErrForbidden})
	if r := imported.Rulesets[0]; len(r.BypassActors) != 1 || r.BypassActors[0].Team != "sre" {
		t.Errorf("a.b: %+v, want the manifest's team", r.BypassActors)
	}
}

// In a RepositorySet, a ruleset of the defaults whose bypass actors could not
// be read is not written into the entry, and one that changed on GitHub is
// written with the defaults' bypass actors, not without them.
func TestImportIntoRepositorySetKeepsUnreadBypassActors(t *testing.T) {
	ctx := context.Background()
	resolver := manifest.NewResolver(rtRunner{})
	// Without an exclude list, as the defaults are read from YAML.
	state := func() *repository.CurrentState {
		s := fullState()
		s.Rulesets["main"].Conditions.RefName.Exclude = nil
		return s
	}
	defaults := repository.ToManifest(ctx, state(), resolver).Spec.Rulesets
	set := map[string]any{
		"apiVersion":   manifest.APIVersion,
		"kind":         manifest.KindRepositorySet,
		"metadata":     map[string]any{"owner": "o"},
		"defaults":     map[string]any{"spec": manifest.RepositorySpec{Rulesets: defaults}},
		"repositories": []map[string]any{{"name": "r"}},
	}
	path, data := writeYAML(t, set)
	parsed, err := manifest.ParseAll(path)
	if err != nil {
		t.Fatalf("%v\n%s", err, data)
	}
	unread := map[string]error{"rulesets.main.bypass_actors": errors.New("not returned")}
	diff := func(change func(*repository.CurrentState)) RepoResult {
		t.Helper()
		current := state()
		current.Rulesets["main"].BypassActors, current.Rulesets["main"].BypassActorsUnread = nil, true
		current.Unread = unread
		change(current)
		rp, err := DiffRepositorySet(DiffInput{Repos: parsed.RepositoryDocs, Imported: repository.ToManifest(ctx, current, resolver),
			ManifestBytes: map[string][]byte{path: data}, Unread: unread, PlanLeaves: planLeaves(ctx, current, resolver)})
		if err != nil {
			t.Fatal(err)
		}
		return rp
	}

	same := diff(func(*repository.CurrentState) {})
	for _, d := range same.Diffs {
		if strings.HasPrefix(d.Field, "rulesets") {
			t.Errorf("changed the entry's rulesets, whose bypass actors could not be read: %+v", d)
		}
	}
	if !hasWarning(same.Warnings, "rulesets.main.bypass_actors", "could not be read (not returned); left as in the manifest") {
		t.Errorf("no warning for the bypass actors: %+v", same.Warnings)
	}

	changed := diff(func(s *repository.CurrentState) { s.Rulesets["main"].Enforcement = "evaluate" })
	edited, ok := changed.ManifestEdits[path]
	if !ok {
		t.Fatalf("the entry was not written: %+v", changed.Diffs)
	}
	if err := os.WriteFile(path, edited, 0o644); err != nil {
		t.Fatal(err)
	}
	reparsed, err := manifest.ParseAll(path)
	if err != nil {
		t.Fatalf("%v\n%s", err, edited)
	}
	var main *manifest.Ruleset
	for i, r := range reparsed.Repositories[0].Spec.Rulesets {
		if r.Name == "main" {
			main = &reparsed.Repositories[0].Spec.Rulesets[i]
		}
	}
	if main == nil || main.Enforcement == nil || *main.Enforcement != "evaluate" {
		t.Fatalf("ruleset main = %+v, want enforcement evaluate\n%s", main, edited)
	}
	if len(main.BypassActors) != 1 || main.BypassActors[0].Role != "admin" {
		t.Errorf("bypass actors of main = %+v, want the defaults' admin\n%s", main.BypassActors, edited)
	}
}
