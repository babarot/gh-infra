package repository

import (
	"context"
	"slices"
	"strings"
	"testing"

	"github.com/babarot/gh-infra/internal/gh"
	"github.com/babarot/gh-infra/internal/manifest"
)

// baseDesired returns a minimal desired manifest with owner/name set.
func baseDesired() *manifest.Repository {
	return &manifest.Repository{
		Metadata: manifest.RepositoryMetadata{
			Owner: "org",
			Name:  "repo",
		},
	}
}

// baseState returns a minimal current state with owner/name set.
func baseState() *CurrentState {
	return &CurrentState{
		Owner:            "org",
		Name:             "repo",
		BranchProtection: map[string]*CurrentBranchProtection{},
		Rulesets:         map[string]*CurrentRuleset{},
		Variables:        map[string]string{},
		Labels:           map[string]*CurrentLabel{},
		Milestones:       map[string]*CurrentMilestone{},
	}
}

func TestDiff_Noop(t *testing.T) {
	desired := baseDesired()
	current := baseState()

	changes := Diff(context.Background(), desired, current)
	if len(changes) != 0 {
		t.Errorf("expected no changes, got %d: %v", len(changes), changes)
	}
}

func TestDiff_RepoSettings(t *testing.T) {
	tests := []struct {
		name      string
		setup     func(d *manifest.Repository, c *CurrentState)
		wantCount int
		wantField string
		wantType  ChangeType
		wantOld   any
		wantNew   any
	}{
		{
			name: "description change",
			setup: func(d *manifest.Repository, c *CurrentState) {
				d.Spec.Description = manifest.Ptr("new desc")
				c.Description = "old desc"
			},
			wantCount: 1,
			wantField: "description",
			wantType:  ChangeUpdate,
			wantOld:   "old desc",
			wantNew:   "new desc",
		},
		{
			name: "description same no change",
			setup: func(d *manifest.Repository, c *CurrentState) {
				d.Spec.Description = manifest.Ptr("same")
				c.Description = "same"
			},
			wantCount: 0,
		},
		{
			name: "homepage change",
			setup: func(d *manifest.Repository, c *CurrentState) {
				d.Spec.Homepage = manifest.Ptr("https://new.example.com")
				c.Homepage = "https://old.example.com"
			},
			wantCount: 1,
			wantField: "homepage",
			wantType:  ChangeUpdate,
			wantOld:   "https://old.example.com",
			wantNew:   "https://new.example.com",
		},
		{
			name: "visibility change",
			setup: func(d *manifest.Repository, c *CurrentState) {
				d.Spec.Visibility = manifest.Ptr("private")
				c.Visibility = "public"
			},
			wantCount: 1,
			wantField: "visibility",
			wantType:  ChangeUpdate,
			wantOld:   "public",
			wantNew:   "private",
		},
		{
			name: "topics add new topic",
			setup: func(d *manifest.Repository, c *CurrentState) {
				d.Spec.Topics = []string{"go", "cli", "new"}
				c.Topics = []string{"go", "cli"}
			},
			wantCount: 1,
			wantField: "topics",
			wantType:  ChangeUpdate,
		},
		{
			name: "topics remove topic",
			setup: func(d *manifest.Repository, c *CurrentState) {
				d.Spec.Topics = []string{"go"}
				c.Topics = []string{"go", "cli"}
			},
			wantCount: 1,
			wantField: "topics",
			wantType:  ChangeUpdate,
		},
		{
			name: "topics reorder is noop (sorted comparison)",
			setup: func(d *manifest.Repository, c *CurrentState) {
				d.Spec.Topics = []string{"cli", "go"}
				c.Topics = []string{"go", "cli"}
			},
			wantCount: 0,
		},
		{
			name: "topics both empty is noop",
			setup: func(d *manifest.Repository, c *CurrentState) {
				d.Spec.Topics = nil
				c.Topics = nil
			},
			wantCount: 0,
		},
		{
			name: "topics omitted leaves current topics alone",
			setup: func(d *manifest.Repository, c *CurrentState) {
				d.Spec.Topics = nil
				c.Topics = []string{"go", "cli"}
			},
			wantCount: 0,
		},
		{
			name: "topics empty list removes current topics",
			setup: func(d *manifest.Repository, c *CurrentState) {
				d.Spec.Topics = []string{}
				d.Spec.TopicsSet = true
				c.Topics = []string{"go", "cli"}
			},
			wantCount: 1,
			wantField: "topics",
			wantType:  ChangeUpdate,
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			d := baseDesired()
			c := baseState()
			tt.setup(d, c)

			changes := diffRepoSettings("org/repo", d, c)
			if len(changes) != tt.wantCount {
				t.Fatalf("expected %d changes, got %d: %v", tt.wantCount, len(changes), changes)
			}
			if tt.wantCount == 0 {
				return
			}
			ch := changes[0]
			if ch.Field != tt.wantField {
				t.Errorf("expected field %q, got %q", tt.wantField, ch.Field)
			}
			if ch.Type != tt.wantType {
				t.Errorf("expected type %q, got %q", tt.wantType, ch.Type)
			}
			if tt.wantOld != nil && ch.OldValue != tt.wantOld {
				t.Errorf("expected old %v, got %v", tt.wantOld, ch.OldValue)
			}
			if tt.wantNew != nil && ch.NewValue != tt.wantNew {
				t.Errorf("expected new %v, got %v", tt.wantNew, ch.NewValue)
			}
		})
	}
}

func TestDiff_Features_NilFeatures(t *testing.T) {
	d := baseDesired()
	d.Spec.Features = nil
	c := baseState()

	changes := diffFeatures("org/repo", d, c)
	if len(changes) != 0 {
		t.Errorf("expected no changes when features is nil, got %d", len(changes))
	}
}

func TestDiff_Features_BoolFlags(t *testing.T) {
	tests := []struct {
		name      string
		setup     func(f *manifest.Features, c *CurrentState)
		wantField string
	}{
		{
			name: "issues enabled",
			setup: func(f *manifest.Features, c *CurrentState) {
				f.Issues = manifest.Ptr(true)
				c.Features.Issues = false
			},
			wantField: "issues",
		},
		{
			name: "wiki disabled",
			setup: func(f *manifest.Features, c *CurrentState) {
				f.Wiki = manifest.Ptr(false)
				c.Features.Wiki = true
			},
			wantField: "wiki",
		},
		{
			name: "projects enabled",
			setup: func(f *manifest.Features, c *CurrentState) {
				f.Projects = manifest.Ptr(true)
				c.Features.Projects = false
			},
			wantField: "projects",
		},
		{
			name: "discussions enabled",
			setup: func(f *manifest.Features, c *CurrentState) {
				f.Discussions = manifest.Ptr(true)
				c.Features.Discussions = false
			},
			wantField: "discussions",
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			d := baseDesired()
			d.Spec.Features = &manifest.Features{}
			c := baseState()
			tt.setup(d.Spec.Features, c)

			changes := diffFeatures("org/repo", d, c)
			if len(changes) != 1 {
				t.Fatalf("expected 1 parent change, got %d: %v", len(changes), changes)
			}
			parent := changes[0]
			if parent.Field != "features" {
				t.Fatalf("expected parent field features, got %q", parent.Field)
			}
			if len(parent.Details) != 1 {
				t.Fatalf("expected 1 child, got %d", len(parent.Details))
			}
			if len(parent.Children) != 1 {
				t.Fatalf("expected 1 apply child, got %d", len(parent.Children))
			}
			child := parent.Details[0]
			applyChild := parent.Children[0]
			if child.Field != tt.wantField {
				t.Errorf("expected field %q, got %q", tt.wantField, child.Field)
			}
			if applyChild.Field != tt.wantField {
				t.Errorf("expected apply field %q, got %q", tt.wantField, applyChild.Field)
			}
			if child.Type != ChangeUpdate {
				t.Errorf("expected update, got %q", child.Type)
			}
		})
	}
}

func TestDiff_MergeStrategy_NilMergeStrategy(t *testing.T) {
	d := baseDesired()
	d.Spec.MergeStrategy = nil
	c := baseState()

	changes := diffMergeStrategy("org/repo", d, c)
	if len(changes) != 0 {
		t.Errorf("expected no changes when merge_strategy is nil, got %d", len(changes))
	}
}

func TestDiff_MergeStrategy_BoolFlags(t *testing.T) {
	tests := []struct {
		name      string
		setup     func(ms *manifest.MergeStrategy, c *CurrentState)
		wantField string
	}{
		{
			name: "allow_merge_commit disabled",
			setup: func(ms *manifest.MergeStrategy, c *CurrentState) {
				ms.AllowMergeCommit = manifest.Ptr(false)
				c.MergeStrategy.AllowMergeCommit = true
			},
			wantField: "allow_merge_commit",
		},
		{
			name: "allow_squash_merge enabled",
			setup: func(ms *manifest.MergeStrategy, c *CurrentState) {
				ms.AllowSquashMerge = manifest.Ptr(true)
				c.MergeStrategy.AllowSquashMerge = false
			},
			wantField: "allow_squash_merge",
		},
		{
			name: "allow_rebase_merge enabled",
			setup: func(ms *manifest.MergeStrategy, c *CurrentState) {
				ms.AllowRebaseMerge = manifest.Ptr(true)
				c.MergeStrategy.AllowRebaseMerge = false
			},
			wantField: "allow_rebase_merge",
		},
		{
			name: "allow_auto_merge enabled",
			setup: func(ms *manifest.MergeStrategy, c *CurrentState) {
				ms.AllowAutoMerge = manifest.Ptr(true)
				c.MergeStrategy.AllowAutoMerge = false
			},
			wantField: "allow_auto_merge",
		},
		{
			name: "allow_update_branch enabled",
			setup: func(ms *manifest.MergeStrategy, c *CurrentState) {
				ms.AllowUpdateBranch = manifest.Ptr(true)
				c.MergeStrategy.AllowUpdateBranch = false
				// Unlike the setting next to it, so comparing with that one shows no change.
				c.MergeStrategy.AllowAutoMerge = true
			},
			wantField: "allow_update_branch",
		},
		{
			name: "auto_delete_head_branches enabled",
			setup: func(ms *manifest.MergeStrategy, c *CurrentState) {
				ms.AutoDeleteHeadBranches = manifest.Ptr(true)
				c.MergeStrategy.AutoDeleteHeadBranches = false
			},
			wantField: "auto_delete_head_branches",
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			d := baseDesired()
			d.Spec.MergeStrategy = &manifest.MergeStrategy{}
			c := baseState()
			tt.setup(d.Spec.MergeStrategy, c)

			changes := diffMergeStrategy("org/repo", d, c)
			if len(changes) != 1 {
				t.Fatalf("expected 1 parent change, got %d: %v", len(changes), changes)
			}
			parent := changes[0]
			if parent.Field != "merge_strategy" {
				t.Fatalf("expected parent field merge_strategy, got %q", parent.Field)
			}
			if len(parent.Details) != 1 {
				t.Fatalf("expected 1 child, got %d", len(parent.Details))
			}
			child := parent.Details[0]
			if child.Field != tt.wantField {
				t.Errorf("expected field %q, got %q", tt.wantField, child.Field)
			}
			if child.Type != ChangeUpdate {
				t.Errorf("expected update, got %q", child.Type)
			}
		})
	}
}

func TestValidateDependencies(t *testing.T) {
	tests := []struct {
		name        string
		setupSpec   func(s *manifest.Security)
		currentVA   bool
		wantErr     bool
		wantErrText string
	}{
		{
			name:      "no security: ok",
			setupSpec: nil,
			wantErr:   false,
		},
		{
			name:      "fixes nil: ok",
			setupSpec: func(s *manifest.Security) {},
			wantErr:   false,
		},
		{
			name:      "fixes false: ok regardless of alerts",
			setupSpec: func(s *manifest.Security) { s.AutomatedSecurityFixes = manifest.Ptr(false) },
			wantErr:   false,
		},
		{
			name: "fixes true + alerts true (manifest): ok",
			setupSpec: func(s *manifest.Security) {
				s.AutomatedSecurityFixes = manifest.Ptr(true)
				s.VulnerabilityAlerts = manifest.Ptr(true)
			},
			wantErr: false,
		},
		{
			name: "fixes true + alerts false (manifest): error",
			setupSpec: func(s *manifest.Security) {
				s.AutomatedSecurityFixes = manifest.Ptr(true)
				s.VulnerabilityAlerts = manifest.Ptr(false)
			},
			wantErr:     true,
			wantErrText: "automated_security_fixes",
		},
		{
			name: "fixes true + alerts omitted, current=true: ok (effective true)",
			setupSpec: func(s *manifest.Security) {
				s.AutomatedSecurityFixes = manifest.Ptr(true)
			},
			currentVA: true,
			wantErr:   false,
		},
		{
			name: "fixes true + alerts omitted, current=false: error",
			setupSpec: func(s *manifest.Security) {
				s.AutomatedSecurityFixes = manifest.Ptr(true)
			},
			currentVA:   false,
			wantErr:     true,
			wantErrText: "automated_security_fixes",
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			d := &manifest.Repository{
				Spec: manifest.RepositorySpec{},
			}
			if tt.setupSpec != nil {
				d.Spec.Security = &manifest.Security{}
				tt.setupSpec(d.Spec.Security)
			}
			c := &CurrentState{Security: CurrentSecurity{VulnerabilityAlerts: tt.currentVA}}

			err := ValidateDependencies(d, c)
			if tt.wantErr {
				if err == nil {
					t.Fatalf("expected error, got nil")
				}
				if !strings.Contains(err.Error(), tt.wantErrText) {
					t.Errorf("expected error containing %q, got: %v", tt.wantErrText, err)
				}
			} else if err != nil {
				t.Errorf("expected no error, got: %v", err)
			}
		})
	}
}

func TestValidateDependencies_ForkPRApprovalUnsupportedForPrivateRepo(t *testing.T) {
	tests := []struct {
		name       string
		visibility *string
		current    CurrentState
		wantErr    bool
	}{
		{
			name:       "explicit private",
			visibility: manifest.Ptr(manifest.VisibilityPrivate),
			current:    CurrentState{Visibility: manifest.VisibilityPublic},
			wantErr:    true,
		},
		{
			name:    "current private with omitted visibility",
			current: CurrentState{Visibility: manifest.VisibilityPrivate},
			wantErr: true,
		},
		{
			name:    "new repo defaults to private",
			current: CurrentState{IsNew: true},
			wantErr: true,
		},
		{
			name:       "explicit public on current private",
			visibility: manifest.Ptr(manifest.VisibilityPublic),
			current:    CurrentState{Visibility: manifest.VisibilityPrivate},
			wantErr:    false,
		},
		{
			name:    "current public with omitted visibility",
			current: CurrentState{Visibility: manifest.VisibilityPublic},
			wantErr: false,
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			d := &manifest.Repository{
				Spec: manifest.RepositorySpec{
					Visibility: tt.visibility,
					Actions: &manifest.Actions{
						ForkPRApproval: manifest.Ptr("first_time_contributors"),
					},
				},
			}

			err := ValidateDependencies(d, &tt.current)
			if tt.wantErr {
				if err == nil {
					t.Fatal("expected error, got nil")
				}
				if !strings.Contains(err.Error(), "fork_pr_approval") || !strings.Contains(err.Error(), "private") {
					t.Errorf("expected fork_pr_approval/private error, got: %v", err)
				}
			} else if err != nil {
				t.Errorf("expected no error, got: %v", err)
			}
		})
	}
}

func TestDiff_Security(t *testing.T) {
	t.Run("nil security is noop", func(t *testing.T) {
		d := baseDesired()
		d.Spec.Security = nil
		c := baseState()
		if changes := diffSecurity("org/repo", d, c); len(changes) != 0 {
			t.Errorf("expected no changes when security is nil, got %d", len(changes))
		}
	})

	fields := []struct {
		name      string
		setDesire func(s *manifest.Security)
		setCur    func(c *CurrentState)
		field     string
	}{
		{
			name:      "vulnerability_alerts",
			setDesire: func(s *manifest.Security) { s.VulnerabilityAlerts = manifest.Ptr(true) },
			setCur:    func(c *CurrentState) { c.Security.VulnerabilityAlerts = false },
			field:     "vulnerability_alerts",
		},
		{
			name:      "automated_security_fixes",
			setDesire: func(s *manifest.Security) { s.AutomatedSecurityFixes = manifest.Ptr(true) },
			setCur:    func(c *CurrentState) { c.Security.AutomatedSecurityFixes = false },
			field:     "automated_security_fixes",
		},
		{
			name:      "private_vulnerability_reporting",
			setDesire: func(s *manifest.Security) { s.PrivateVulnerabilityReporting = manifest.Ptr(true) },
			setCur:    func(c *CurrentState) { c.Security.PrivateVulnerabilityReporting = false },
			field:     "private_vulnerability_reporting",
		},
		{
			name:      "secret_scanning",
			setDesire: func(s *manifest.Security) { s.SecretScanning = manifest.Ptr(true) },
			setCur:    func(c *CurrentState) { c.Security.SecretScanning = manifest.Ptr(false) },
			field:     "secret_scanning",
		},
		{
			name:      "secret_scanning_push_protection",
			setDesire: func(s *manifest.Security) { s.SecretScanningPushProtection = manifest.Ptr(true) },
			setCur:    func(c *CurrentState) { c.Security.SecretScanningPushProtection = manifest.Ptr(false) },
			field:     "secret_scanning_push_protection",
		},
	}

	for _, f := range fields {
		t.Run(f.name+" enable", func(t *testing.T) {
			d := baseDesired()
			d.Spec.Security = &manifest.Security{}
			f.setDesire(d.Spec.Security)
			c := baseState()
			f.setCur(c)

			changes := diffSecurity("org/repo", d, c)
			if len(changes) != 1 {
				t.Fatalf("expected 1 parent change, got %d", len(changes))
			}
			if changes[0].Field != "security" {
				t.Errorf("expected parent field 'security', got %q", changes[0].Field)
			}
			if len(changes[0].Details) != 1 {
				t.Fatalf("expected 1 child, got %d", len(changes[0].Details))
			}
			child := changes[0].Details[0]
			if child.Field != f.field {
				t.Errorf("expected child field %q, got %q", f.field, child.Field)
			}
			if child.NewValue != true {
				t.Errorf("expected NewValue=true, got %v", child.NewValue)
			}
		})
	}

	t.Run("multiple fields produce multiple children", func(t *testing.T) {
		d := baseDesired()
		d.Spec.Security = &manifest.Security{
			VulnerabilityAlerts:           manifest.Ptr(true),
			AutomatedSecurityFixes:        manifest.Ptr(true),
			PrivateVulnerabilityReporting: manifest.Ptr(true),
		}
		c := baseState()

		changes := diffSecurity("org/repo", d, c)
		if len(changes) != 1 {
			t.Fatalf("expected 1 parent change, got %d", len(changes))
		}
		if got := len(changes[0].Details); got != 3 {
			t.Errorf("expected 3 children, got %d", got)
		}
	})

	// GitHub saves push protection only with secret scanning, and disabling
	// secret scanning disables push protection: scanning is enabled first,
	// and push protection disabled first.
	for _, tt := range []struct {
		name    string
		enabled bool
		want    []string
	}{
		{"secret scanning enabled", true, []string{"secret_scanning", "secret_scanning_push_protection"}},
		{"secret scanning disabled", false, []string{"secret_scanning_push_protection", "secret_scanning"}},
	} {
		t.Run(tt.name, func(t *testing.T) {
			d := baseDesired()
			d.Spec.Security = &manifest.Security{SecretScanning: manifest.Ptr(tt.enabled), SecretScanningPushProtection: manifest.Ptr(tt.enabled)}
			c := baseState()
			c.Security.SecretScanning, c.Security.SecretScanningPushProtection = manifest.Ptr(!tt.enabled), manifest.Ptr(!tt.enabled)

			changes := diffSecurity("org/repo", d, c)
			if len(changes) != 1 {
				t.Fatalf("expected 1 parent change, got %d", len(changes))
			}
			var got []string
			for _, child := range changes[0].Children {
				got = append(got, child.Field)
			}
			if !slices.Equal(got, tt.want) {
				t.Errorf("children = %v, want %v", got, tt.want)
			}
		})
	}
}

func TestDiff_Features_BoolNoChange(t *testing.T) {
	d := baseDesired()
	d.Spec.Features = &manifest.Features{
		Issues: manifest.Ptr(true),
	}
	c := baseState()
	c.Features.Issues = true

	changes := diffFeatures("org/repo", d, c)
	if len(changes) != 0 {
		t.Errorf("expected no changes when bool matches, got %d: %v", len(changes), changes)
	}
}

func TestDiff_Features_PullRequests(t *testing.T) {
	d := baseDesired()
	d.Spec.Features = &manifest.Features{
		PullRequests: &manifest.PullRequests{Enabled: manifest.Ptr(false)},
	}
	c := baseState()
	c.Features.PullRequests = true

	changes := diffFeatures("org/repo", d, c)
	if len(changes) != 1 {
		t.Fatalf("expected 1 change, got %d", len(changes))
	}
	child := changes[0].Details
	if len(child) != 1 || child[0].Field != "pull_requests" {
		t.Errorf("expected pull_requests child change, got %+v", child)
	}
}

func TestDiff_Features_PullRequestsCreation(t *testing.T) {
	d := baseDesired()
	d.Spec.Features = &manifest.Features{
		PullRequests: &manifest.PullRequests{
			Enabled:  manifest.Ptr(true),
			Creation: manifest.Ptr(manifest.PullRequestCreationCollaboratorsOnly),
		},
	}
	c := baseState()
	c.Features.PullRequests = true
	c.Features.PullRequestCreation = manifest.PullRequestCreationAll

	changes := diffFeatures("org/repo", d, c)
	if len(changes) != 1 {
		t.Fatalf("expected 1 change, got %d", len(changes))
	}
	child := changes[0].Details
	if len(child) != 1 || child[0].Field != "pull_requests.creation" {
		t.Errorf("expected pull_requests.creation child change, got %+v", child)
	}
}

func TestDiff_Features_PullRequestsNoChange(t *testing.T) {
	d := baseDesired()
	d.Spec.Features = &manifest.Features{
		PullRequests: &manifest.PullRequests{Enabled: manifest.Ptr(true)},
	}
	c := baseState()
	c.Features.PullRequests = true

	changes := diffFeatures("org/repo", d, c)
	if len(changes) != 0 {
		t.Errorf("expected no changes, got %d", len(changes))
	}
}

func TestDiff_MergeStrategy_CommitStrings(t *testing.T) {
	tests := []struct {
		name      string
		setup     func(ms *manifest.MergeStrategy, c *CurrentState)
		wantField string
		wantOld   string
		wantNew   string
	}{
		{
			name: "squash_merge_commit_title change",
			setup: func(ms *manifest.MergeStrategy, c *CurrentState) {
				ms.SquashMergeCommitTitle = manifest.Ptr("PR_TITLE")
				c.MergeStrategy.SquashMergeCommitTitle = "COMMIT_OR_PR_TITLE"
			},
			wantField: "squash_merge_commit_title",
			wantOld:   "COMMIT_OR_PR_TITLE",
			wantNew:   "PR_TITLE",
		},
		{
			name: "squash_merge_commit_message change",
			setup: func(ms *manifest.MergeStrategy, c *CurrentState) {
				ms.SquashMergeCommitMessage = manifest.Ptr("BLANK")
				c.MergeStrategy.SquashMergeCommitMessage = "COMMIT_MESSAGES"
			},
			wantField: "squash_merge_commit_message",
			wantOld:   "COMMIT_MESSAGES",
			wantNew:   "BLANK",
		},
		{
			name: "merge_commit_title change",
			setup: func(ms *manifest.MergeStrategy, c *CurrentState) {
				ms.MergeCommitTitle = manifest.Ptr("PR_TITLE")
				c.MergeStrategy.MergeCommitTitle = "MERGE_MESSAGE"
			},
			wantField: "merge_commit_title",
			wantOld:   "MERGE_MESSAGE",
			wantNew:   "PR_TITLE",
		},
		{
			name: "merge_commit_message change",
			setup: func(ms *manifest.MergeStrategy, c *CurrentState) {
				ms.MergeCommitMessage = manifest.Ptr("BLANK")
				c.MergeStrategy.MergeCommitMessage = "PR_BODY"
			},
			wantField: "merge_commit_message",
			wantOld:   "PR_BODY",
			wantNew:   "BLANK",
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			d := baseDesired()
			d.Spec.MergeStrategy = &manifest.MergeStrategy{}
			c := baseState()
			tt.setup(d.Spec.MergeStrategy, c)

			changes := diffMergeStrategy("org/repo", d, c)
			if len(changes) != 1 {
				t.Fatalf("expected 1 parent change, got %d: %v", len(changes), changes)
			}
			parent := changes[0]
			if parent.Field != "merge_strategy" {
				t.Fatalf("expected parent field merge_strategy, got %q", parent.Field)
			}
			if len(parent.Details) != 1 {
				t.Fatalf("expected 1 child, got %d", len(parent.Details))
			}
			ch := parent.Details[0]
			if ch.Field != tt.wantField {
				t.Errorf("expected field %q, got %q", tt.wantField, ch.Field)
			}
			if ch.OldValue != tt.wantOld {
				t.Errorf("expected old %q, got %v", tt.wantOld, ch.OldValue)
			}
			if ch.NewValue != tt.wantNew {
				t.Errorf("expected new %q, got %v", tt.wantNew, ch.NewValue)
			}
		})
	}
}

func TestDiff_BranchProtection(t *testing.T) {
	t.Run("create new branch protection", func(t *testing.T) {
		d := baseDesired()
		d.Spec.BranchProtection = []manifest.BranchProtection{
			{Pattern: "main", RequiredReviews: manifest.Ptr(2)},
		}
		c := baseState()

		changes := diffBranchProtection("org/repo", d, c)
		if len(changes) != 1 {
			t.Fatalf("expected 1 change, got %d: %v", len(changes), changes)
		}
		if changes[0].Type != ChangeCreate {
			t.Errorf("expected create, got %q", changes[0].Type)
		}
		if changes[0].Resource != "BranchProtection[main]" {
			t.Errorf("expected resource BranchProtection[main], got %q", changes[0].Resource)
		}
		if len(changes[0].Details) != 3 {
			t.Fatalf("expected 3 children (pattern + pull_request + required_reviews), got %d", len(changes[0].Details))
		}
		if changes[0].Details[0].Field != "pattern" {
			t.Errorf("expected first child field pattern, got %q", changes[0].Details[0].Field)
		}
		if changes[0].Details[0].NewValue != "main" {
			t.Errorf("expected pattern value main, got %v", changes[0].Details[0].NewValue)
		}
		if changes[0].Details[1].Field != "pull_request" || changes[0].Details[1].NewValue != "enabled" {
			t.Errorf("expected second child pull_request enabled, got %q %v", changes[0].Details[1].Field, changes[0].Details[1].NewValue)
		}
		if changes[0].Details[2].Field != "required_reviews" {
			t.Errorf("expected third child field required_reviews, got %q", changes[0].Details[2].Field)
		}
		if changes[0].Details[2].NewValue != 2 {
			t.Errorf("expected child new value 2, got %v", changes[0].Details[2].NewValue)
		}
	})

	// helper to get the first child field from a parent change
	childField := func(t *testing.T, changes []Change, field string) Change {
		t.Helper()
		if len(changes) != 1 {
			t.Fatalf("expected 1 parent change, got %d: %v", len(changes), changes)
		}
		parent := changes[0]
		if parent.Field != "branch_protection" {
			t.Fatalf("expected parent field branch_protection, got %q", parent.Field)
		}
		for _, child := range parent.Details {
			if child.Field == field {
				return child
			}
		}
		t.Fatalf("child field %q not found in %d children", field, len(parent.Details))
		return Change{}
	}

	t.Run("update required_reviews", func(t *testing.T) {
		d := baseDesired()
		d.Spec.BranchProtection = []manifest.BranchProtection{
			{Pattern: "main", RequiredReviews: manifest.Ptr(3)},
		}
		c := baseState()
		c.BranchProtection["main"] = &CurrentBranchProtection{
			Pattern:     "main",
			PullRequest: &CurrentPullRequestRule{RequiredReviews: 1},
		}

		changes := diffBranchProtection("org/repo", d, c)
		child := childField(t, changes, "required_reviews")
		if child.OldValue != 1 {
			t.Errorf("expected old 1, got %v", child.OldValue)
		}
		if child.NewValue != 3 {
			t.Errorf("expected new 3, got %v", child.NewValue)
		}
	})

	t.Run("additive leaves undeclared branch protection untouched", func(t *testing.T) {
		d := baseDesired()
		c := baseState()
		c.BranchProtection["main"] = &CurrentBranchProtection{Pattern: "main"}

		changes := diffBranchProtection("org/repo", d, c)
		if len(changes) != 0 {
			t.Fatalf("expected no changes, got %d: %v", len(changes), changes)
		}
	})

	t.Run("authoritative deletes undeclared branch protection", func(t *testing.T) {
		d := baseDesired()
		mode := manifest.CollectionReconcileAuthoritative
		d.Reconcile = &manifest.RepositoryReconcile{BranchProtection: &mode}
		d.Spec.BranchProtectionSet = true
		c := baseState()
		c.BranchProtection["main"] = &CurrentBranchProtection{Pattern: "main"}

		changes := diffBranchProtection("org/repo", d, c)
		if len(changes) != 1 {
			t.Fatalf("expected 1 change, got %d: %v", len(changes), changes)
		}
		if changes[0].Type != ChangeDelete {
			t.Fatalf("change type = %q, want %q", changes[0].Type, ChangeDelete)
		}
		if changes[0].Resource != "BranchProtection[main]" {
			t.Fatalf("resource = %q, want BranchProtection[main]", changes[0].Resource)
		}
		if changes[0].NewValue != "not declared; reconcile.branch_protection=authoritative" {
			t.Fatalf("delete reason = %v", changes[0].NewValue)
		}
		if len(changes[0].Details) == 0 {
			t.Fatal("expected display-only delete children")
		}
	})

	t.Run("authoritative no-op when branch protection omitted", func(t *testing.T) {
		d := baseDesired()
		mode := manifest.CollectionReconcileAuthoritative
		d.Reconcile = &manifest.RepositoryReconcile{BranchProtection: &mode}
		c := baseState()
		c.BranchProtection["main"] = &CurrentBranchProtection{Pattern: "main"}

		changes := diffBranchProtection("org/repo", d, c)
		if len(changes) != 0 {
			t.Fatalf("expected no changes for omitted branch_protection, got %d: %v", len(changes), changes)
		}
	})

	t.Run("update dismiss_stale_reviews", func(t *testing.T) {
		d := baseDesired()
		d.Spec.BranchProtection = []manifest.BranchProtection{
			{Pattern: "main", DismissStaleReviews: manifest.Ptr(true)},
		}
		c := baseState()
		c.BranchProtection["main"] = &CurrentBranchProtection{Pattern: "main", PullRequest: &CurrentPullRequestRule{RequiredReviews: 1}}

		changes := diffBranchProtection("org/repo", d, c)
		child := childField(t, changes, "dismiss_stale_reviews")
		if child.Type != ChangeUpdate {
			t.Errorf("expected update, got %q", child.Type)
		}
	})

	t.Run("update enforce_admins", func(t *testing.T) {
		d := baseDesired()
		d.Spec.BranchProtection = []manifest.BranchProtection{
			{Pattern: "main", EnforceAdmins: manifest.Ptr(true)},
		}
		c := baseState()
		c.BranchProtection["main"] = &CurrentBranchProtection{Pattern: "main", EnforceAdmins: false}

		changes := diffBranchProtection("org/repo", d, c)
		child := childField(t, changes, "enforce_admins")
		if child.Type != ChangeUpdate {
			t.Errorf("expected update, got %q", child.Type)
		}
	})

	t.Run("update allow_force_pushes", func(t *testing.T) {
		d := baseDesired()
		d.Spec.BranchProtection = []manifest.BranchProtection{
			{Pattern: "main", AllowForcePushes: manifest.Ptr(true)},
		}
		c := baseState()
		c.BranchProtection["main"] = &CurrentBranchProtection{Pattern: "main", AllowForcePushes: false}

		changes := diffBranchProtection("org/repo", d, c)
		child := childField(t, changes, "allow_force_pushes")
		if child.Type != ChangeUpdate {
			t.Errorf("expected update, got %q", child.Type)
		}
	})

	t.Run("update allow_deletions", func(t *testing.T) {
		d := baseDesired()
		d.Spec.BranchProtection = []manifest.BranchProtection{
			{Pattern: "main", AllowDeletions: manifest.Ptr(true)},
		}
		c := baseState()
		c.BranchProtection["main"] = &CurrentBranchProtection{Pattern: "main", AllowDeletions: false}

		changes := diffBranchProtection("org/repo", d, c)
		child := childField(t, changes, "allow_deletions")
		if child.Type != ChangeUpdate {
			t.Errorf("expected update, got %q", child.Type)
		}
	})

	t.Run("create status checks when current has none", func(t *testing.T) {
		d := baseDesired()
		d.Spec.BranchProtection = []manifest.BranchProtection{
			{
				Pattern: "main",
				RequireStatusChecks: &manifest.StatusChecks{
					Strict:   true,
					Contexts: []string{"ci/test"},
				},
			},
		}
		c := baseState()
		c.BranchProtection["main"] = &CurrentBranchProtection{
			Pattern:             "main",
			RequireStatusChecks: nil,
		}

		changes := diffBranchProtection("org/repo", d, c)
		child := childField(t, changes, "require_status_checks.strict")
		if child.Type != ChangeCreate {
			t.Errorf("expected create, got %q", child.Type)
		}
	})

	t.Run("update status checks strict", func(t *testing.T) {
		d := baseDesired()
		d.Spec.BranchProtection = []manifest.BranchProtection{
			{
				Pattern: "main",
				RequireStatusChecks: &manifest.StatusChecks{
					Strict:   true,
					Contexts: []string{"ci/test"},
				},
			},
		}
		c := baseState()
		c.BranchProtection["main"] = &CurrentBranchProtection{
			Pattern: "main",
			RequireStatusChecks: &CurrentStatusChecks{
				Strict:   false,
				Contexts: []string{"ci/test"},
			},
		}

		changes := diffBranchProtection("org/repo", d, c)
		child := childField(t, changes, "require_status_checks.strict")
		if child.Type != ChangeUpdate {
			t.Errorf("expected update, got %q", child.Type)
		}
	})

	t.Run("update status checks contexts", func(t *testing.T) {
		d := baseDesired()
		d.Spec.BranchProtection = []manifest.BranchProtection{
			{
				Pattern: "main",
				RequireStatusChecks: &manifest.StatusChecks{
					Strict:   true,
					Contexts: []string{"ci/test", "ci/lint"},
				},
			},
		}
		c := baseState()
		c.BranchProtection["main"] = &CurrentBranchProtection{
			Pattern: "main",
			RequireStatusChecks: &CurrentStatusChecks{
				Strict:   true,
				Contexts: []string{"ci/test"},
			},
		}

		changes := diffBranchProtection("org/repo", d, c)
		child := childField(t, changes, "require_status_checks.contexts")
		if child.Type != ChangeUpdate {
			t.Errorf("expected update, got %q", child.Type)
		}
	})

	t.Run("no change when existing protection matches", func(t *testing.T) {
		d := baseDesired()
		d.Spec.BranchProtection = []manifest.BranchProtection{
			{Pattern: "main", RequiredReviews: manifest.Ptr(2), EnforceAdmins: manifest.Ptr(true)},
		}
		c := baseState()
		c.BranchProtection["main"] = &CurrentBranchProtection{
			Pattern:       "main",
			PullRequest:   &CurrentPullRequestRule{RequiredReviews: 2},
			EnforceAdmins: true,
		}

		changes := diffBranchProtection("org/repo", d, c)
		if len(changes) != 0 {
			t.Errorf("expected no changes, got %d: %v", len(changes), changes)
		}
	})
}

func TestDiff_Secrets(t *testing.T) {
	t.Run("new secret", func(t *testing.T) {
		d := baseDesired()
		d.Spec.Secrets = []manifest.Secret{
			{Name: "API_KEY", Value: "secret-value"},
		}
		c := baseState()
		c.Secrets = []string{}

		changes := diffSecrets("org/repo", d, c, false)
		if len(changes) != 1 {
			t.Fatalf("expected 1 change, got %d: %v", len(changes), changes)
		}
		if changes[0].Type != ChangeCreate {
			t.Errorf("expected create, got %q", changes[0].Type)
		}
		if changes[0].Field != "API_KEY" {
			t.Errorf("expected field API_KEY, got %q", changes[0].Field)
		}
		if changes[0].NewValue != "(new)" {
			t.Errorf("expected new value (new), got %v", changes[0].NewValue)
		}
	})

	t.Run("existing secret skipped without force", func(t *testing.T) {
		d := baseDesired()
		d.Spec.Secrets = []manifest.Secret{
			{Name: "API_KEY", Value: "new-value"},
		}
		c := baseState()
		c.Secrets = []string{"API_KEY"}

		changes := diffSecrets("org/repo", d, c, false)
		if len(changes) != 0 {
			t.Errorf("expected no changes without force, got %d: %v", len(changes), changes)
		}
	})

	t.Run("existing secret updated with force", func(t *testing.T) {
		d := baseDesired()
		d.Spec.Secrets = []manifest.Secret{
			{Name: "API_KEY", Value: "new-value"},
		}
		c := baseState()
		c.Secrets = []string{"API_KEY"}

		changes := diffSecrets("org/repo", d, c, true)
		if len(changes) != 1 {
			t.Fatalf("expected 1 change, got %d: %v", len(changes), changes)
		}
		if changes[0].Type != ChangeUpdate {
			t.Errorf("expected update, got %q", changes[0].Type)
		}
	})

	t.Run("no desired secrets produces no changes", func(t *testing.T) {
		d := baseDesired()
		c := baseState()
		c.Secrets = []string{"EXISTING"}

		changes := diffSecrets("org/repo", d, c, false)
		if len(changes) != 0 {
			t.Errorf("expected no changes, got %d", len(changes))
		}
	})
}

func TestDiff_Variables(t *testing.T) {
	t.Run("new variable", func(t *testing.T) {
		d := baseDesired()
		d.Spec.Variables = []manifest.Variable{
			{Name: "ENV", Value: "production"},
		}
		c := baseState()

		changes := diffVariables("org/repo", d, c)
		if len(changes) != 1 {
			t.Fatalf("expected 1 change, got %d: %v", len(changes), changes)
		}
		if changes[0].Type != ChangeCreate {
			t.Errorf("expected create, got %q", changes[0].Type)
		}
		if changes[0].Field != "ENV" {
			t.Errorf("expected field ENV, got %q", changes[0].Field)
		}
		if changes[0].NewValue != "production" {
			t.Errorf("expected new value production, got %v", changes[0].NewValue)
		}
	})

	t.Run("update variable value", func(t *testing.T) {
		d := baseDesired()
		d.Spec.Variables = []manifest.Variable{
			{Name: "ENV", Value: "production"},
		}
		c := baseState()
		c.Variables["ENV"] = "staging"

		changes := diffVariables("org/repo", d, c)
		if len(changes) != 1 {
			t.Fatalf("expected 1 change, got %d: %v", len(changes), changes)
		}
		if changes[0].Type != ChangeUpdate {
			t.Errorf("expected update, got %q", changes[0].Type)
		}
		if changes[0].OldValue != "staging" {
			t.Errorf("expected old staging, got %v", changes[0].OldValue)
		}
		if changes[0].NewValue != "production" {
			t.Errorf("expected new production, got %v", changes[0].NewValue)
		}
	})

	t.Run("variable same value no change", func(t *testing.T) {
		d := baseDesired()
		d.Spec.Variables = []manifest.Variable{
			{Name: "ENV", Value: "production"},
		}
		c := baseState()
		c.Variables["ENV"] = "production"

		changes := diffVariables("org/repo", d, c)
		if len(changes) != 0 {
			t.Errorf("expected no changes, got %d", len(changes))
		}
	})
}

func TestDiff_Labels(t *testing.T) {
	t.Run("new label", func(t *testing.T) {
		d := baseDesired()
		d.Spec.Labels = []manifest.Label{
			{Name: "kind/bug", Color: "d73a4a", Description: manifest.Ptr("A bug")},
		}
		c := baseState()

		changes := diffLabels("org/repo", d, c, manifest.CollectionReconcileAdditive)
		if len(changes) != 1 {
			t.Fatalf("expected 1 change, got %d: %v", len(changes), changes)
		}
		if changes[0].Type != ChangeCreate {
			t.Errorf("expected create, got %q", changes[0].Type)
		}
		if changes[0].Field != "kind/bug" {
			t.Errorf("expected field kind/bug, got %q", changes[0].Field)
		}
	})

	t.Run("update label color", func(t *testing.T) {
		d := baseDesired()
		d.Spec.Labels = []manifest.Label{
			{Name: "bug", Color: "FF0000", Description: manifest.Ptr("A bug")},
		}
		c := baseState()
		c.Labels["bug"] = &CurrentLabel{Name: "bug", Color: "d73a4a", Description: "A bug"}

		changes := diffLabels("org/repo", d, c, manifest.CollectionReconcileAdditive)
		if len(changes) != 1 {
			t.Fatalf("expected 1 change, got %d: %v", len(changes), changes)
		}
		if changes[0].Type != ChangeUpdate {
			t.Errorf("expected update, got %q", changes[0].Type)
		}
		if len(changes[0].Details) != 1 {
			t.Fatalf("expected 1 child, got %d", len(changes[0].Details))
		}
		if changes[0].Details[0].Field != "color" {
			t.Errorf("expected child field color, got %q", changes[0].Details[0].Field)
		}
	})

	t.Run("update label description", func(t *testing.T) {
		d := baseDesired()
		d.Spec.Labels = []manifest.Label{
			{Name: "bug", Color: "d73a4a", Description: manifest.Ptr("Updated desc")},
		}
		c := baseState()
		c.Labels["bug"] = &CurrentLabel{Name: "bug", Color: "d73a4a", Description: "Old desc"}

		changes := diffLabels("org/repo", d, c, manifest.CollectionReconcileAdditive)
		if len(changes) != 1 {
			t.Fatalf("expected 1 change, got %d: %v", len(changes), changes)
		}
		if len(changes[0].Details) != 1 {
			t.Fatalf("expected 1 child, got %d", len(changes[0].Details))
		}
		if changes[0].Details[0].Field != "description" {
			t.Errorf("expected child field description, got %q", changes[0].Details[0].Field)
		}
	})

	t.Run("label same values no change", func(t *testing.T) {
		d := baseDesired()
		d.Spec.Labels = []manifest.Label{
			{Name: "bug", Color: "d73a4a", Description: manifest.Ptr("A bug")},
		}
		c := baseState()
		c.Labels["bug"] = &CurrentLabel{Name: "bug", Color: "d73a4a", Description: "A bug"}

		changes := diffLabels("org/repo", d, c, manifest.CollectionReconcileAdditive)
		if len(changes) != 0 {
			t.Errorf("expected no changes, got %d", len(changes))
		}
	})
}

func TestDiff_Labels_Authoritative(t *testing.T) {
	t.Run("deletes unmanaged labels", func(t *testing.T) {
		d := baseDesired()
		d.Spec.Labels = []manifest.Label{
			{Name: "keep", Color: "00ff00"},
		}
		c := baseState()
		c.Labels["keep"] = &CurrentLabel{Name: "keep", Color: "00ff00"}
		c.Labels["remove-me"] = &CurrentLabel{Name: "remove-me", Color: "ff0000", Description: "Old label"}

		changes := diffLabels("org/repo", d, c, manifest.CollectionReconcileAuthoritative)

		var deletes []Change
		for _, ch := range changes {
			if ch.Type == ChangeDelete {
				deletes = append(deletes, ch)
			}
		}
		if len(deletes) != 1 {
			t.Fatalf("expected 1 delete, got %d: %v", len(deletes), changes)
		}
		if deletes[0].Field != "remove-me" {
			t.Errorf("expected field remove-me, got %q", deletes[0].Field)
		}
	})

	t.Run("no deletes in additive mode", func(t *testing.T) {
		d := baseDesired()
		d.Spec.Labels = []manifest.Label{
			{Name: "keep", Color: "00ff00"},
		}
		c := baseState()
		c.Labels["keep"] = &CurrentLabel{Name: "keep", Color: "00ff00"}
		c.Labels["extra"] = &CurrentLabel{Name: "extra", Color: "aaaaaa"}

		changes := diffLabels("org/repo", d, c, manifest.CollectionReconcileAdditive)
		for _, ch := range changes {
			if ch.Type == ChangeDelete {
				t.Errorf("unexpected delete in additive mode: %v", ch)
			}
		}
	})

	t.Run("no-op when labels omitted", func(t *testing.T) {
		d := baseDesired()
		c := baseState()
		c.Labels["remove-me"] = &CurrentLabel{Name: "remove-me", Color: "ff0000", Description: "Old label"}

		changes := diffLabels("org/repo", d, c, manifest.CollectionReconcileAuthoritative)
		if len(changes) != 0 {
			t.Fatalf("expected no changes for omitted labels, got %d: %v", len(changes), changes)
		}
	})
}

func TestDiff_Labels_LegacyLabelSyncMirrorMapsToAuthoritative(t *testing.T) {
	d := baseDesired()
	d.Spec.LabelSync = manifest.Ptr(manifest.LabelSyncMirror)
	c := baseState()
	c.Labels["remove-me"] = &CurrentLabel{Name: "remove-me", Color: "ff0000", Description: "Old label"}

	changes := Diff(context.Background(), d, c)
	if len(changes) != 1 {
		t.Fatalf("expected 1 change, got %d: %v", len(changes), changes)
	}
	if changes[0].Type != ChangeDelete || changes[0].Resource != manifest.ResourceLabel || changes[0].Field != "remove-me" {
		t.Fatalf("unexpected change: %+v", changes[0])
	}
}

func TestLabelSummary(t *testing.T) {
	tests := []struct {
		name        string
		color       string
		description string
		want        string
	}{
		{"color only", "d73a4a", "", "#d73a4a"},
		{"color and description", "425df5", "A feature", `#425df5 "A feature"`},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got := labelSummary(tt.color, tt.description)
			if got != tt.want {
				t.Errorf("labelSummary(%q, %q) = %q, want %q", tt.color, tt.description, got, tt.want)
			}
		})
	}
}

func TestMilestoneSummary(t *testing.T) {
	tests := []struct {
		name        string
		state       string
		dueOn       string
		description string
		want        string
	}{
		{"state only", "open", "", "", "open"},
		{"with due date", "open", "2026-06-01", "", "open due:2026-06-01"},
		{"with description", "open", "", "First release", `open "First release"`},
		{"all fields", "closed", "2026-12-31", "Final release", `closed due:2026-12-31 "Final release"`},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got := milestoneSummary(tt.state, tt.dueOn, tt.description)
			if got != tt.want {
				t.Errorf("milestoneSummary(%q, %q, %q) = %q, want %q", tt.state, tt.dueOn, tt.description, got, tt.want)
			}
		})
	}
}

func TestDiff_Milestones(t *testing.T) {
	t.Run("new milestone", func(t *testing.T) {
		d := baseDesired()
		d.Spec.Milestones = []manifest.Milestone{
			{Title: "v1.0", Description: manifest.Ptr("First release"), State: manifest.Ptr("open")},
		}
		c := baseState()

		changes := diffMilestones("org/repo", d, c)
		if len(changes) != 1 {
			t.Fatalf("expected 1 change, got %d: %v", len(changes), changes)
		}
		if changes[0].Type != ChangeCreate {
			t.Errorf("expected create, got %s", changes[0].Type)
		}
		if changes[0].Field != "v1.0" {
			t.Errorf("expected field v1.0, got %s", changes[0].Field)
		}
	})

	t.Run("update milestone state", func(t *testing.T) {
		d := baseDesired()
		d.Spec.Milestones = []manifest.Milestone{
			{Title: "v1.0", State: manifest.Ptr("closed")},
		}
		c := baseState()
		c.Milestones["v1.0"] = &CurrentMilestone{Number: 1, Title: "v1.0", State: "open"}

		changes := diffMilestones("org/repo", d, c)
		if len(changes) != 1 {
			t.Fatalf("expected 1 change, got %d: %v", len(changes), changes)
		}
		if changes[0].Type != ChangeUpdate {
			t.Errorf("expected update, got %s", changes[0].Type)
		}
		if len(changes[0].Details) != 1 || changes[0].Details[0].Field != "state" {
			t.Errorf("expected state child change, got %v", changes[0].Details)
		}
	})

	t.Run("update milestone due_on", func(t *testing.T) {
		d := baseDesired()
		d.Spec.Milestones = []manifest.Milestone{
			{Title: "v1.0", State: manifest.Ptr("open"), DueOn: manifest.Ptr("2026-07-01")},
		}
		c := baseState()
		c.Milestones["v1.0"] = &CurrentMilestone{Number: 1, Title: "v1.0", State: "open", DueOn: "2026-06-01"}

		changes := diffMilestones("org/repo", d, c)
		if len(changes) != 1 {
			t.Fatalf("expected 1 change, got %d: %v", len(changes), changes)
		}
		if len(changes[0].Details) != 1 || changes[0].Details[0].Field != "due_on" {
			t.Errorf("expected due_on child change, got %v", changes[0].Details)
		}
	})

	t.Run("milestone same values no change", func(t *testing.T) {
		d := baseDesired()
		d.Spec.Milestones = []manifest.Milestone{
			{Title: "v1.0", Description: manifest.Ptr("Desc"), State: manifest.Ptr("open"), DueOn: manifest.Ptr("2026-06-01")},
		}
		c := baseState()
		c.Milestones["v1.0"] = &CurrentMilestone{Number: 1, Title: "v1.0", Description: "Desc", State: "open", DueOn: "2026-06-01"}

		changes := diffMilestones("org/repo", d, c)
		if len(changes) != 0 {
			t.Errorf("expected no changes, got %d", len(changes))
		}
	})

	t.Run("nil state defaults to open", func(t *testing.T) {
		d := baseDesired()
		d.Spec.Milestones = []manifest.Milestone{
			{Title: "v1.0"},
		}
		c := baseState()
		c.Milestones["v1.0"] = &CurrentMilestone{Number: 1, Title: "v1.0", State: "open"}

		changes := diffMilestones("org/repo", d, c)
		if len(changes) != 0 {
			t.Errorf("expected no changes (nil state = open), got %d", len(changes))
		}
	})
}

func TestDiff_FullIntegration(t *testing.T) {
	t.Run("multiple changes across categories", func(t *testing.T) {
		d := baseDesired()
		d.Spec.Description = manifest.Ptr("updated")
		d.Spec.Visibility = manifest.Ptr("private")
		d.Spec.Features = &manifest.Features{
			Issues: manifest.Ptr(false),
		}
		d.Spec.BranchProtection = []manifest.BranchProtection{
			{Pattern: "main", RequiredReviews: manifest.Ptr(2)},
		}
		d.Spec.Secrets = []manifest.Secret{
			{Name: "TOKEN", Value: "val"},
		}
		d.Spec.Variables = []manifest.Variable{
			{Name: "REGION", Value: "us-east-1"},
		}

		c := baseState()
		c.Description = "old"
		c.Visibility = "public"
		c.Features.Issues = true

		changes := Diff(context.Background(), d, c)

		// description + visibility + issues + branch protection (create) + secret (create) + variable (create)
		if len(changes) != 6 {
			t.Errorf("expected 6 changes, got %d: %v", len(changes), changes)
		}
	})
}

// ---------------------------------------------------------------------------
// Change.String() tests
// ---------------------------------------------------------------------------

func TestChange_String(t *testing.T) {
	tests := []struct {
		name string
		c    Change
		want string
	}{
		{
			name: "create",
			c:    Change{Type: ChangeCreate, Field: "description", NewValue: "new"},
			want: "+ description",
		},
		{
			name: "delete",
			c:    Change{Type: ChangeDelete, Field: "homepage", OldValue: "old"},
			want: "- homepage",
		},
		{
			name: "update",
			c:    Change{Type: ChangeUpdate, Field: "visibility", OldValue: "public", NewValue: "private"},
			want: "~ visibility: public → private",
		},
		{
			name: "noop returns empty",
			c:    Change{Type: ChangeNoOp, Field: "description"},
			want: "",
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got := tt.c.String()
			if got != tt.want {
				t.Errorf("Change.String() = %q, want %q", got, tt.want)
			}
		})
	}
}

// ---------------------------------------------------------------------------
// Result.HasChanges() tests
// ---------------------------------------------------------------------------

func TestResult_HasChanges(t *testing.T) {
	t.Run("with changes", func(t *testing.T) {
		r := &Result{
			Changes: []Change{
				{Type: ChangeNoOp},
				{Type: ChangeUpdate, Field: "description"},
			},
		}
		if !r.HasChanges() {
			t.Error("expected HasChanges() = true")
		}
	})

	t.Run("all noop", func(t *testing.T) {
		r := &Result{
			Changes: []Change{
				{Type: ChangeNoOp},
				{Type: ChangeNoOp},
			},
		}
		if r.HasChanges() {
			t.Error("expected HasChanges() = false")
		}
	})

	t.Run("empty", func(t *testing.T) {
		r := &Result{}
		if r.HasChanges() {
			t.Error("expected HasChanges() = false for empty result")
		}
	})
}

// ---------------------------------------------------------------------------
// Result.Summary() tests
// ---------------------------------------------------------------------------

func TestResult_Summary(t *testing.T) {
	r := &Result{
		Changes: []Change{
			{Type: ChangeCreate},
			{Type: ChangeCreate},
			{Type: ChangeUpdate},
			{Type: ChangeDelete},
			{Type: ChangeNoOp},
		},
	}

	creates, updates, deletes := r.Summary()
	if creates != 2 {
		t.Errorf("creates = %d, want 2", creates)
	}
	if updates != 1 {
		t.Errorf("updates = %d, want 1", updates)
	}
	if deletes != 1 {
		t.Errorf("deletes = %d, want 1", deletes)
	}
}

func TestResult_Summary_Empty(t *testing.T) {
	r := &Result{}
	creates, updates, deletes := r.Summary()
	if creates != 0 || updates != 0 || deletes != 0 {
		t.Errorf("expected all zeros, got creates=%d updates=%d deletes=%d", creates, updates, deletes)
	}
}

func TestStringSliceEqual(t *testing.T) {
	tests := []struct {
		name string
		a, b []string
		want bool
	}{
		{"both nil", nil, nil, true},
		{"both empty", []string{}, []string{}, true},
		{"nil vs empty", nil, []string{}, true},
		{"same order", []string{"a", "b"}, []string{"a", "b"}, true},
		{"different order", []string{"b", "a"}, []string{"a", "b"}, true},
		{"different length", []string{"a"}, []string{"a", "b"}, false},
		{"different content", []string{"a", "c"}, []string{"a", "b"}, false},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got := stringSliceEqual(tt.a, tt.b)
			if got != tt.want {
				t.Errorf("stringSliceEqual(%v, %v) = %v, want %v", tt.a, tt.b, got, tt.want)
			}
		})
	}
}

// collectChildFields returns a set of field names from a Change's Children.
func collectChildFields(changes []Change) map[string]bool {
	fields := make(map[string]bool)
	for _, c := range changes {
		for _, child := range c.Details {
			fields[child.Field] = true
		}
	}
	return fields
}

func TestDiff_Rulesets_Create(t *testing.T) {
	desired := baseDesired()
	desired.Spec.Rulesets = []manifest.Ruleset{
		{
			Name:        "protect-main",
			Enforcement: manifest.Ptr("active"),
			Rules: manifest.RulesetRules{
				NonFastForward: manifest.Ptr(true),
			},
		},
	}
	current := baseState()

	changes := Diff(context.Background(), desired, current)
	if len(changes) != 1 {
		t.Fatalf("expected 1 change, got %d: %v", len(changes), changes)
	}
	if changes[0].Type != ChangeCreate {
		t.Errorf("expected ChangeCreate, got %v", changes[0].Type)
	}
	if changes[0].Resource != "Ruleset[protect-main]" {
		t.Errorf("resource: got %q, want %q", changes[0].Resource, "Ruleset[protect-main]")
	}
	fields := collectChildFields(changes)
	if !fields["name"] {
		t.Error("expected child field 'name'")
	}
	if !fields["enforcement"] {
		t.Error("expected child field 'enforcement'")
	}
	if !fields["rules.non_fast_forward"] {
		t.Error("expected child field 'rules.non_fast_forward'")
	}
}

func TestDiff_Rulesets_Noop(t *testing.T) {
	desired := baseDesired()
	desired.Spec.Rulesets = []manifest.Ruleset{
		{
			Name:        "protect-main",
			Enforcement: manifest.Ptr("active"),
			Target:      manifest.Ptr("branch"),
			Rules: manifest.RulesetRules{
				NonFastForward: manifest.Ptr(true),
				Update:         &manifest.RulesetUpdate{Enabled: manifest.Ptr(false)},
				Deletion:       manifest.Ptr(false),
			},
		},
	}
	current := baseState()
	current.Rulesets["protect-main"] = &CurrentRuleset{
		ID:          1,
		Name:        "protect-main",
		Enforcement: "active",
		Target:      "branch",
		Rules: CurrentRulesetRules{
			NonFastForward: true,
			Deletion:       false,
		},
	}

	changes := Diff(context.Background(), desired, current)
	if len(changes) != 0 {
		t.Errorf("expected no changes, got %d: %v", len(changes), changes)
	}
}

func TestDiff_Rulesets_ReconcileAuthoritativeDeletesUndeclared(t *testing.T) {
	desired := baseDesired()
	mode := manifest.CollectionReconcileAuthoritative
	desired.Reconcile = &manifest.RepositoryReconcile{Rulesets: &mode}
	desired.Spec.RulesetsSet = true

	current := baseState()
	current.Rulesets["old-ruleset"] = &CurrentRuleset{
		ID:          42,
		Name:        "old-ruleset",
		Target:      "branch",
		Enforcement: "active",
	}

	changes := Diff(context.Background(), desired, current)
	if len(changes) != 1 {
		t.Fatalf("expected 1 change, got %d: %v", len(changes), changes)
	}
	if changes[0].Type != ChangeDelete {
		t.Fatalf("change type = %q, want %q", changes[0].Type, ChangeDelete)
	}
	if changes[0].Resource != "Ruleset[old-ruleset]" {
		t.Fatalf("resource = %q, want Ruleset[old-ruleset]", changes[0].Resource)
	}
	if changes[0].OldValue != 42 {
		t.Fatalf("old value = %v, want ruleset ID 42", changes[0].OldValue)
	}
	if changes[0].NewValue != "not declared; reconcile.rulesets=authoritative" {
		t.Fatalf("delete reason = %v", changes[0].NewValue)
	}
	if len(changes[0].Details) == 0 {
		t.Fatal("expected display-only delete children")
	}
}

func TestRsDeleteChildren_Update(t *testing.T) {
	fields := func(rs *CurrentRuleset) map[string]bool {
		m := map[string]bool{}
		for _, c := range rsDeleteChildren(rs) {
			m[c.Field] = true
		}
		return m
	}

	withUpdate := &CurrentRuleset{Name: "r", Rules: CurrentRulesetRules{Update: &CurrentRulesetUpdate{}}}
	if !fields(withUpdate)["rules.update"] {
		t.Error("expected rules.update in delete details when the update rule is set")
	}
	if fields(&CurrentRuleset{Name: "r"})["rules.update"] {
		t.Error("did not expect rules.update in delete details when the update rule is not set")
	}
}

func TestDiff_Rulesets_ReconcileAuthoritativeNoopWhenOmitted(t *testing.T) {
	desired := baseDesired()
	mode := manifest.CollectionReconcileAuthoritative
	desired.Reconcile = &manifest.RepositoryReconcile{Rulesets: &mode}

	current := baseState()
	current.Rulesets["old-ruleset"] = &CurrentRuleset{
		ID:          42,
		Name:        "old-ruleset",
		Target:      "branch",
		Enforcement: "active",
	}

	changes := Diff(context.Background(), desired, current)
	if len(changes) != 0 {
		t.Fatalf("expected no changes for omitted rulesets, got %d: %v", len(changes), changes)
	}
}

func TestDiff_Rulesets_AdditiveLeavesUndeclaredUntouched(t *testing.T) {
	desired := baseDesired()
	current := baseState()
	current.Rulesets["old-ruleset"] = &CurrentRuleset{
		ID:          42,
		Name:        "old-ruleset",
		Target:      "branch",
		Enforcement: "active",
	}

	changes := Diff(context.Background(), desired, current)
	if len(changes) != 0 {
		t.Fatalf("expected no changes, got %d: %v", len(changes), changes)
	}
}

func TestDiff_Rulesets_UpdateEnforcement(t *testing.T) {
	desired := baseDesired()
	desired.Spec.Rulesets = []manifest.Ruleset{
		{
			Name:        "protect-main",
			Enforcement: manifest.Ptr("evaluate"),
			Rules:       manifest.RulesetRules{},
		},
	}
	current := baseState()
	current.Rulesets["protect-main"] = &CurrentRuleset{
		ID:          1,
		Name:        "protect-main",
		Enforcement: "active",
	}

	changes := Diff(context.Background(), desired, current)
	fields := collectChildFields(changes)
	if !fields["enforcement"] {
		t.Error("expected enforcement change, not found")
	}
	// Verify values
	for _, c := range changes {
		for _, child := range c.Details {
			if child.Field == "enforcement" {
				if child.OldValue != "active" || child.NewValue != "evaluate" {
					t.Errorf("enforcement: old=%v new=%v", child.OldValue, child.NewValue)
				}
			}
		}
	}
}

func TestDiff_Rulesets_UpdateToggleRules(t *testing.T) {
	desired := baseDesired()
	desired.Spec.Rulesets = []manifest.Ruleset{
		{
			Name: "protect-main",
			Rules: manifest.RulesetRules{
				NonFastForward:        manifest.Ptr(true),
				Update:                &manifest.RulesetUpdate{Enabled: manifest.Ptr(true)},
				Deletion:              manifest.Ptr(true),
				RequiredLinearHistory: manifest.Ptr(true),
			},
		},
	}
	current := baseState()
	current.Rulesets["protect-main"] = &CurrentRuleset{
		ID:   1,
		Name: "protect-main",
		Rules: CurrentRulesetRules{
			NonFastForward: false,
			Deletion:       false,
		},
	}

	changes := Diff(context.Background(), desired, current)
	fields := collectChildFields(changes)
	if !fields["rules.non_fast_forward"] {
		t.Error("expected rules.non_fast_forward change")
	}
	if !fields["rules.update"] {
		t.Error("expected rules.update change")
	}
	if !fields["rules.deletion"] {
		t.Error("expected rules.deletion change")
	}
	if !fields["rules.required_linear_history"] {
		t.Error("expected rules.required_linear_history change")
	}
}

func TestDiff_Rulesets_UpdateParameters(t *testing.T) {
	desired := baseDesired()
	desired.Spec.Rulesets = []manifest.Ruleset{
		{
			Name: "protect-main",
			Rules: manifest.RulesetRules{
				Update: &manifest.RulesetUpdate{
					Enabled:             manifest.Ptr(true),
					AllowsFetchAndMerge: manifest.Ptr(true),
				},
			},
		},
	}
	current := baseState()
	current.Rulesets["protect-main"] = &CurrentRuleset{
		ID:   1,
		Name: "protect-main",
		Rules: CurrentRulesetRules{
			Update: &CurrentRulesetUpdate{AllowsFetchAndMerge: manifest.Ptr(false)},
		},
	}

	fields := collectChildFields(Diff(context.Background(), desired, current))
	if !fields["rules.update.allows_fetch_and_merge"] {
		t.Error("expected rules.update.allows_fetch_and_merge change")
	}
	if fields["rules.update"] {
		t.Error("did not expect rules.update enabled state change")
	}
}

func TestDiff_Rulesets_UpdateParametersNotReturned(t *testing.T) {
	// GitHub may accept update_allows_fetch_and_merge but omit it from
	// responses. A missing current value must not produce a perpetual diff.
	desired := baseDesired()
	desired.Spec.Rulesets = []manifest.Ruleset{
		{
			Name: "protect-main",
			Rules: manifest.RulesetRules{
				Update: &manifest.RulesetUpdate{
					Enabled:             manifest.Ptr(true),
					AllowsFetchAndMerge: manifest.Ptr(true),
				},
			},
		},
	}
	current := baseState()
	current.Rulesets["protect-main"] = &CurrentRuleset{
		ID:   1,
		Name: "protect-main",
		Rules: CurrentRulesetRules{
			Update: &CurrentRulesetUpdate{},
		},
	}

	fields := collectChildFields(Diff(context.Background(), desired, current))
	if fields["rules.update.allows_fetch_and_merge"] {
		t.Error("did not expect rules.update.allows_fetch_and_merge change when GitHub omits the parameter")
	}
	if fields["rules.update"] {
		t.Error("did not expect rules.update enabled state change")
	}
}

func TestDiff_Rulesets_UpdatePullRequest(t *testing.T) {
	desired := baseDesired()
	desired.Spec.Rulesets = []manifest.Ruleset{
		{
			Name: "protect-main",
			Rules: manifest.RulesetRules{
				PullRequest: &manifest.RulesetPullRequest{
					RequiredApprovingReviewCount: manifest.Ptr(2),
					DismissStaleReviewsOnPush:    manifest.Ptr(true),
				},
			},
		},
	}
	current := baseState()
	current.Rulesets["protect-main"] = &CurrentRuleset{
		ID:   1,
		Name: "protect-main",
		Rules: CurrentRulesetRules{
			PullRequest: &CurrentRulesetPullRequest{
				RequiredApprovingReviewCount: 1,
				DismissStaleReviewsOnPush:    false,
			},
		},
	}

	changes := Diff(context.Background(), desired, current)
	fields := collectChildFields(changes)
	if !fields["rules.pull_request.required_approving_review_count"] {
		t.Error("expected review count change")
	}
	if !fields["rules.pull_request.dismiss_stale_reviews_on_push"] {
		t.Error("expected dismiss stale reviews change")
	}
}

func TestDiff_Rulesets_OnlySetFieldsAreCompared(t *testing.T) {
	current := func() *CurrentState {
		c := baseState()
		c.Rulesets["main"] = &CurrentRuleset{
			ID: 1, Name: "main", Target: "branch", Enforcement: "evaluate",
			BypassActors: []CurrentRulesetBypassActor{{ActorID: 5, ActorType: "RepositoryRole", BypassMode: "always"}},
			Conditions:   &CurrentRulesetConditions{RefName: &CurrentRulesetRefCondition{Include: []string{"~DEFAULT_BRANCH"}}},
			Rules: CurrentRulesetRules{
				Deletion: true,
				PullRequest: &CurrentRulesetPullRequest{
					RequiredApprovingReviewCount: 1,
					DismissStaleReviewsOnPush:    true,
				},
				RequiredStatusChecks: &CurrentRulesetStatusChecks{},
			},
		}
		return c
	}
	desired := func(rs manifest.Ruleset) *manifest.Repository {
		d := baseDesired()
		rs.Name = "main"
		d.Spec.Rulesets = []manifest.Ruleset{rs}
		return d
	}

	t.Run("omitted fields and unset parameters are not compared", func(t *testing.T) {
		changes := Diff(context.Background(), desired(manifest.Ruleset{
			Rules: manifest.RulesetRules{PullRequest: &manifest.RulesetPullRequest{RequiredApprovingReviewCount: manifest.Ptr(1)}},
		}), current())
		if len(changes) != 0 {
			t.Errorf("expected no changes, got %v", changes)
		}
	})

	t.Run("explicit empty bypass_actors removes them", func(t *testing.T) {
		changes := Diff(context.Background(), desired(manifest.Ruleset{BypassActorsSet: true}), current())
		if !collectChildFields(changes)["bypass_actors"] {
			t.Errorf("expected bypass_actors change, got %v", changes)
		}
	})

	t.Run("false removes pull_request and required_status_checks", func(t *testing.T) {
		changes := Diff(context.Background(), desired(manifest.Ruleset{Rules: manifest.RulesetRules{
			PullRequest:          &manifest.RulesetPullRequest{Disabled: true},
			RequiredStatusChecks: &manifest.RulesetStatusChecks{Disabled: true},
		}}), current())
		fields := collectChildFields(changes)
		if !fields["rules.pull_request"] || !fields["rules.required_status_checks"] {
			t.Errorf("expected both rules removed, got %v", changes)
		}
	})

	t.Run("false on a rule that does not exist is no change", func(t *testing.T) {
		c := current()
		c.Rulesets["main"].Rules.PullRequest = nil
		changes := Diff(context.Background(), desired(manifest.Ruleset{Rules: manifest.RulesetRules{
			PullRequest: &manifest.RulesetPullRequest{Disabled: true},
		}}), c)
		if len(changes) != 0 {
			t.Errorf("expected no changes, got %v", changes)
		}
	})
}

// ─── Rulesets diff WITH resolver ───

func TestDiff_Rulesets_BypassActorsEqual(t *testing.T) {
	mock := &gh.MockRunner{Strict: true}
	resolver := manifest.NewResolver(mock).For("org")

	desired := baseDesired()
	desired.Spec.Rulesets = []manifest.Ruleset{
		{
			Name:        "protect-main",
			Enforcement: manifest.Ptr("active"),
			Target:      manifest.Ptr("branch"),
			BypassActors: []manifest.RulesetBypassActor{
				{Role: "admin", BypassMode: "always"},
			},
			Rules: manifest.RulesetRules{},
		},
	}

	current := baseState()
	current.Rulesets["protect-main"] = &CurrentRuleset{
		Name:        "protect-main",
		Enforcement: "active",
		Target:      "branch",
		BypassActors: []CurrentRulesetBypassActor{
			{ActorID: 5, ActorType: "RepositoryRole", BypassMode: "always"},
		},
	}

	changes := Diff(context.Background(), desired, current, DiffOptions{Resolver: resolver})

	fields := collectChildFields(changes)
	if fields["bypass_actors"] {
		t.Errorf("expected no bypass_actors change (admin=5), but got one")
	}
}

func TestDiff_Rulesets_BypassActorsChanged(t *testing.T) {
	mock := &gh.MockRunner{Strict: true}
	resolver := manifest.NewResolver(mock).For("org")

	desired := baseDesired()
	desired.Spec.Rulesets = []manifest.Ruleset{
		{
			Name:        "protect-main",
			Enforcement: manifest.Ptr("active"),
			Target:      manifest.Ptr("branch"),
			BypassActors: []manifest.RulesetBypassActor{
				{Role: "admin", BypassMode: "always"},
			},
			Rules: manifest.RulesetRules{},
		},
	}

	current := baseState()
	current.Rulesets["protect-main"] = &CurrentRuleset{
		Name:        "protect-main",
		Enforcement: "active",
		Target:      "branch",
		BypassActors: []CurrentRulesetBypassActor{
			// write=4, not admin=5 → should detect a change
			{ActorID: 4, ActorType: "RepositoryRole", BypassMode: "always"},
		},
	}

	changes := Diff(context.Background(), desired, current, DiffOptions{Resolver: resolver})

	fields := collectChildFields(changes)
	if !fields["bypass_actors"] {
		t.Error("expected bypass_actors change (admin!=write), but got none")
	}
}

func TestDiff_Rulesets_StatusChecksEqual(t *testing.T) {
	mock := &gh.MockRunner{
		Strict: true,
		Responses: map[string][]byte{
			"api apps/github-actions": []byte(`{"id":15368}`),
		},
	}
	resolver := manifest.NewResolver(mock).For("org")

	desired := baseDesired()
	desired.Spec.Rulesets = []manifest.Ruleset{
		{
			Name:        "protect-main",
			Enforcement: manifest.Ptr("active"),
			Target:      manifest.Ptr("branch"),
			Rules: manifest.RulesetRules{
				RequiredStatusChecks: &manifest.RulesetStatusChecks{
					Contexts: []manifest.RulesetStatusCheck{
						{Context: "ci/test", App: "github-actions"},
					},
				},
			},
		},
	}

	current := baseState()
	current.Rulesets["protect-main"] = &CurrentRuleset{
		Name:        "protect-main",
		Enforcement: "active",
		Target:      "branch",
		Rules: CurrentRulesetRules{
			RequiredStatusChecks: &CurrentRulesetStatusChecks{
				Contexts: []CurrentRulesetStatusCheck{
					{Context: "ci/test", IntegrationID: 15368},
				},
			},
		},
	}

	changes := Diff(context.Background(), desired, current, DiffOptions{Resolver: resolver})

	fields := collectChildFields(changes)
	if fields["rules.required_status_checks.contexts"] {
		t.Error("expected no status checks change, but got one")
	}
}

func TestDiff_Rulesets_StatusChecksNoApp(t *testing.T) {
	mock := &gh.MockRunner{Strict: true}
	resolver := manifest.NewResolver(mock).For("org")

	desired := baseDesired()
	desired.Spec.Rulesets = []manifest.Ruleset{
		{
			Name:        "protect-main",
			Enforcement: manifest.Ptr("active"),
			Target:      manifest.Ptr("branch"),
			Rules: manifest.RulesetRules{
				RequiredStatusChecks: &manifest.RulesetStatusChecks{
					Contexts: []manifest.RulesetStatusCheck{
						{Context: "ci/test"},
					},
				},
			},
		},
	}

	current := baseState()
	current.Rulesets["protect-main"] = &CurrentRuleset{
		Name:        "protect-main",
		Enforcement: "active",
		Target:      "branch",
		Rules: CurrentRulesetRules{
			RequiredStatusChecks: &CurrentRulesetStatusChecks{
				Contexts: []CurrentRulesetStatusCheck{
					{Context: "ci/test", IntegrationID: 0},
				},
			},
		},
	}

	changes := Diff(context.Background(), desired, current, DiffOptions{Resolver: resolver})

	fields := collectChildFields(changes)
	if fields["rules.required_status_checks.contexts"] {
		t.Error("expected no status checks change (both no app), but got one")
	}
}

func TestDiff_Rulesets_StatusChecksChanged(t *testing.T) {
	mock := &gh.MockRunner{
		Strict: true,
		Responses: map[string][]byte{
			"api apps/github-actions": []byte(`{"id":15368}`),
		},
	}
	resolver := manifest.NewResolver(mock).For("org")

	desired := baseDesired()
	desired.Spec.Rulesets = []manifest.Ruleset{
		{
			Name:        "protect-main",
			Enforcement: manifest.Ptr("active"),
			Target:      manifest.Ptr("branch"),
			Rules: manifest.RulesetRules{
				RequiredStatusChecks: &manifest.RulesetStatusChecks{
					Contexts: []manifest.RulesetStatusCheck{
						{Context: "ci/test", App: "github-actions"},
					},
				},
			},
		},
	}

	current := baseState()
	current.Rulesets["protect-main"] = &CurrentRuleset{
		Name:        "protect-main",
		Enforcement: "active",
		Target:      "branch",
		Rules: CurrentRulesetRules{
			RequiredStatusChecks: &CurrentRulesetStatusChecks{
				Contexts: []CurrentRulesetStatusCheck{
					// Different integration ID → change detected
					{Context: "ci/test", IntegrationID: 99999},
				},
			},
		},
	}

	changes := Diff(context.Background(), desired, current, DiffOptions{Resolver: resolver})

	fields := collectChildFields(changes)
	if !fields["rules.required_status_checks.contexts"] {
		t.Error("expected status checks change (different integration ID), but got none")
	}
}

// --- Actions diff tests ---

func TestDiffActions_NoSpec(t *testing.T) {
	desired := baseDesired()
	current := baseState()
	changes := Diff(context.Background(), desired, current)
	for _, c := range changes {
		if c.Resource == manifest.ResourceActions {
			t.Fatal("expected no actions changes when spec.actions is nil")
		}
	}
}

func TestDiffActions_NoChange(t *testing.T) {
	desired := baseDesired()
	desired.Spec.Actions = &manifest.Actions{
		Enabled:             manifest.Ptr(true),
		AllowedActions:      manifest.Ptr("all"),
		SHAPinningRequired:  manifest.Ptr(true),
		WorkflowPermissions: manifest.Ptr("read"),
	}
	current := baseState()
	current.Actions = CurrentActions{
		Enabled:             true,
		AllowedActions:      "all",
		SHAPinningRequired:  true,
		WorkflowPermissions: "read",
	}
	changes := Diff(context.Background(), desired, current)
	for _, c := range changes {
		if c.Resource == manifest.ResourceActions {
			t.Fatal("expected no actions changes when state matches desired")
		}
	}
}

func TestDiffActions_DetectsChanges(t *testing.T) {
	desired := baseDesired()
	desired.Spec.Actions = &manifest.Actions{
		Enabled:                manifest.Ptr(true),
		AllowedActions:         manifest.Ptr("selected"),
		SHAPinningRequired:     manifest.Ptr(true),
		WorkflowPermissions:    manifest.Ptr("read"),
		CanApprovePullRequests: manifest.Ptr(false),
		SelectedActions: &manifest.SelectedActions{
			GithubOwnedAllowed: manifest.Ptr(true),
			VerifiedAllowed:    manifest.Ptr(true),
			PatternsAllowed:    []string{"actions/*"},
		},
		ForkPRApproval: manifest.Ptr("all_external_contributors"),
	}
	current := baseState()
	current.Actions = CurrentActions{
		Enabled:                true,
		AllowedActions:         "all",
		SHAPinningRequired:     false,
		WorkflowPermissions:    "write",
		CanApprovePullRequests: true,
		ForkPRApproval:         "first_time_contributors",
	}

	changes := Diff(context.Background(), desired, current)

	var actionsChange *Change
	for i := range changes {
		if changes[i].Resource == manifest.ResourceActions {
			actionsChange = &changes[i]
			break
		}
	}
	if actionsChange == nil {
		t.Fatal("expected actions change, got none")
		return
	}

	fields := make(map[string]bool)
	for _, c := range actionsChange.Details {
		fields[c.Field] = true
	}

	want := []string{
		"allowed_actions",
		"sha_pinning_required",
		"workflow_permissions",
		"can_approve_pull_requests",
		"selected_actions.github_owned_allowed",
		"selected_actions.verified_allowed",
		"selected_actions.patterns_allowed",
		"fork_pr_approval",
	}
	for _, f := range want {
		if !fields[f] {
			t.Errorf("missing expected field change: %s", f)
		}
	}
}

func TestDiffActions_DisabledIgnoresPermissionFields(t *testing.T) {
	// GitHub omits allowed_actions for a disabled repo, so fields inherited
	// from defaults must not show up as perpetual drift.
	desired := baseDesired()
	desired.Spec.Actions = &manifest.Actions{
		Enabled:            manifest.Ptr(false),
		AllowedActions:     manifest.Ptr("all"),
		SHAPinningRequired: manifest.Ptr(true),
		SelectedActions: &manifest.SelectedActions{
			GithubOwnedAllowed: manifest.Ptr(true),
			VerifiedAllowed:    manifest.Ptr(true),
			PatternsAllowed:    []string{"actions/*"},
		},
	}
	current := baseState()
	current.Actions = CurrentActions{
		Enabled:            false,
		AllowedActions:     "",
		SHAPinningRequired: false,
	}

	for _, c := range Diff(context.Background(), desired, current) {
		if c.Resource == manifest.ResourceActions {
			t.Errorf("expected no actions changes when actions is disabled, got %+v", c.Details)
		}
	}
}

func TestDiffActions_DisablingReportsOnlyEnabled(t *testing.T) {
	desired := baseDesired()
	desired.Spec.Actions = &manifest.Actions{
		Enabled:            manifest.Ptr(false),
		AllowedActions:     manifest.Ptr("all"),
		SHAPinningRequired: manifest.Ptr(true),
	}
	current := baseState()
	current.Actions = CurrentActions{
		Enabled:            true,
		AllowedActions:     "local_only",
		SHAPinningRequired: false,
	}

	var actionsChange *Change
	changes := Diff(context.Background(), desired, current)
	for i := range changes {
		if changes[i].Resource == manifest.ResourceActions {
			actionsChange = &changes[i]
			break
		}
	}
	if actionsChange == nil {
		t.Fatal("expected actions change, got none")
		return
	}
	if len(actionsChange.Details) != 1 {
		t.Fatalf("expected 1 child change, got %d: %+v", len(actionsChange.Details), actionsChange.Details)
	}
	got := actionsChange.Details[0]
	if got.Field != "enabled" || got.OldValue != true || got.NewValue != false {
		t.Errorf("child change = %s: %v -> %v, want enabled: true -> false", got.Field, got.OldValue, got.NewValue)
	}
}

func TestValidateDependencies_MergeCommitPairs(t *testing.T) {
	tests := []struct {
		name        string
		setupMS     func(ms *manifest.MergeStrategy)
		currentMS   CurrentMergeStrategy
		wantErr     bool
		wantErrText string
	}{
		// --- squash pair ---
		{
			name: "squash: PR_TITLE+PR_BODY is valid",
			setupMS: func(ms *manifest.MergeStrategy) {
				ms.AllowSquashMerge = manifest.Ptr(true)
				ms.SquashMergeCommitTitle = manifest.Ptr("PR_TITLE")
				ms.SquashMergeCommitMessage = manifest.Ptr("PR_BODY")
			},
			wantErr: false,
		},
		{
			name: "squash: PR_TITLE+BLANK is valid",
			setupMS: func(ms *manifest.MergeStrategy) {
				ms.AllowSquashMerge = manifest.Ptr(true)
				ms.SquashMergeCommitTitle = manifest.Ptr("PR_TITLE")
				ms.SquashMergeCommitMessage = manifest.Ptr("BLANK")
			},
			wantErr: false,
		},
		{
			name: "squash: PR_TITLE+COMMIT_MESSAGES is valid",
			setupMS: func(ms *manifest.MergeStrategy) {
				ms.AllowSquashMerge = manifest.Ptr(true)
				ms.SquashMergeCommitTitle = manifest.Ptr("PR_TITLE")
				ms.SquashMergeCommitMessage = manifest.Ptr("COMMIT_MESSAGES")
			},
			wantErr: false,
		},
		{
			name: "squash: COMMIT_OR_PR_TITLE+COMMIT_MESSAGES is valid",
			setupMS: func(ms *manifest.MergeStrategy) {
				ms.AllowSquashMerge = manifest.Ptr(true)
				ms.SquashMergeCommitTitle = manifest.Ptr("COMMIT_OR_PR_TITLE")
				ms.SquashMergeCommitMessage = manifest.Ptr("COMMIT_MESSAGES")
			},
			wantErr: false,
		},
		{
			name: "squash: COMMIT_OR_PR_TITLE+PR_BODY is invalid",
			setupMS: func(ms *manifest.MergeStrategy) {
				ms.AllowSquashMerge = manifest.Ptr(true)
				ms.SquashMergeCommitTitle = manifest.Ptr("COMMIT_OR_PR_TITLE")
				ms.SquashMergeCommitMessage = manifest.Ptr("PR_BODY")
			},
			wantErr:     true,
			wantErrText: "squash_merge_commit",
		},
		{
			name: "squash: COMMIT_OR_PR_TITLE+BLANK is invalid",
			setupMS: func(ms *manifest.MergeStrategy) {
				ms.AllowSquashMerge = manifest.Ptr(true)
				ms.SquashMergeCommitTitle = manifest.Ptr("COMMIT_OR_PR_TITLE")
				ms.SquashMergeCommitMessage = manifest.Ptr("BLANK")
			},
			wantErr:     true,
			wantErrText: "squash_merge_commit",
		},
		// --- merge pair ---
		{
			name: "merge: PR_TITLE+PR_BODY is valid",
			setupMS: func(ms *manifest.MergeStrategy) {
				ms.AllowMergeCommit = manifest.Ptr(true)
				ms.MergeCommitTitle = manifest.Ptr("PR_TITLE")
				ms.MergeCommitMessage = manifest.Ptr("PR_BODY")
			},
			wantErr: false,
		},
		{
			name: "merge: MERGE_MESSAGE+PR_TITLE is valid",
			setupMS: func(ms *manifest.MergeStrategy) {
				ms.AllowMergeCommit = manifest.Ptr(true)
				ms.MergeCommitTitle = manifest.Ptr("MERGE_MESSAGE")
				ms.MergeCommitMessage = manifest.Ptr("PR_TITLE")
			},
			wantErr: false,
		},
		{
			name: "merge: COMMIT_OR_PR_TITLE+COMMIT_MESSAGES is invalid for merge (squash-only)",
			setupMS: func(ms *manifest.MergeStrategy) {
				ms.AllowMergeCommit = manifest.Ptr(true)
				ms.MergeCommitTitle = manifest.Ptr("COMMIT_OR_PR_TITLE")
				ms.MergeCommitMessage = manifest.Ptr("COMMIT_MESSAGES")
			},
			wantErr:     true,
			wantErrText: "merge_commit",
		},
		{
			name: "merge: COMMIT_OR_PR_TITLE+PR_BODY is invalid",
			setupMS: func(ms *manifest.MergeStrategy) {
				ms.AllowMergeCommit = manifest.Ptr(true)
				ms.MergeCommitTitle = manifest.Ptr("COMMIT_OR_PR_TITLE")
				ms.MergeCommitMessage = manifest.Ptr("PR_BODY")
			},
			wantErr:     true,
			wantErrText: "merge_commit",
		},
		{
			name: "merge: PR_TITLE+PR_TITLE is invalid",
			setupMS: func(ms *manifest.MergeStrategy) {
				ms.AllowMergeCommit = manifest.Ptr(true)
				ms.MergeCommitTitle = manifest.Ptr("PR_TITLE")
				ms.MergeCommitMessage = manifest.Ptr("PR_TITLE")
			},
			wantErr:     true,
			wantErrText: "merge_commit",
		},
		{
			name: "merge: MERGE_MESSAGE+PR_BODY is invalid",
			setupMS: func(ms *manifest.MergeStrategy) {
				ms.AllowMergeCommit = manifest.Ptr(true)
				ms.MergeCommitTitle = manifest.Ptr("MERGE_MESSAGE")
				ms.MergeCommitMessage = manifest.Ptr("PR_BODY")
			},
			wantErr:     true,
			wantErrText: "merge_commit",
		},
		{
			name: "merge: MERGE_MESSAGE+BLANK is invalid",
			setupMS: func(ms *manifest.MergeStrategy) {
				ms.AllowMergeCommit = manifest.Ptr(true)
				ms.MergeCommitTitle = manifest.Ptr("MERGE_MESSAGE")
				ms.MergeCommitMessage = manifest.Ptr("BLANK")
			},
			wantErr:     true,
			wantErrText: "merge_commit",
		},
		{
			name: "merge: changing title while allow_merge_commit is false is rejected",
			setupMS: func(ms *manifest.MergeStrategy) {
				ms.AllowMergeCommit = manifest.Ptr(false)
				ms.MergeCommitTitle = manifest.Ptr("PR_TITLE")
				ms.MergeCommitMessage = manifest.Ptr("PR_BODY")
			},
			currentMS:   CurrentMergeStrategy{AllowMergeCommit: true, AllowRebaseMerge: true, MergeCommitTitle: "MERGE_MESSAGE", MergeCommitMessage: "PR_TITLE"},
			wantErr:     true,
			wantErrText: "allow_merge_commit is false",
		},
		{
			name: "merge: unchanged title/message while allow_merge_commit is false is ok",
			setupMS: func(ms *manifest.MergeStrategy) {
				ms.AllowMergeCommit = manifest.Ptr(false)
				ms.MergeCommitTitle = manifest.Ptr("MERGE_MESSAGE")
				ms.MergeCommitMessage = manifest.Ptr("PR_TITLE")
			},
			currentMS: CurrentMergeStrategy{AllowMergeCommit: true, AllowRebaseMerge: true, MergeCommitTitle: "MERGE_MESSAGE", MergeCommitMessage: "PR_TITLE"},
			wantErr:   false,
		},
		{
			name: "squash: changing message while allow_squash_merge is false is rejected",
			setupMS: func(ms *manifest.MergeStrategy) {
				ms.AllowSquashMerge = manifest.Ptr(false)
				ms.SquashMergeCommitMessage = manifest.Ptr("PR_BODY")
			},
			currentMS:   CurrentMergeStrategy{SquashMergeCommitTitle: "PR_TITLE", SquashMergeCommitMessage: "COMMIT_MESSAGES"},
			wantErr:     true,
			wantErrText: "allow_squash_merge is false",
		},
		{
			name: "merge: validation skipped when allow_merge_commit is false",
			setupMS: func(ms *manifest.MergeStrategy) {
				ms.AllowMergeCommit = manifest.Ptr(false)
				// current values unknown (403/404 fallback), so left to GitHub
				ms.MergeCommitTitle = manifest.Ptr("MERGE_MESSAGE")
				ms.MergeCommitMessage = manifest.Ptr("PR_TITLE")
			},
			wantErr: false,
		},
		// --- effective value: one field omitted, falls back to current ---
		{
			name: "squash: desired message only, current title valid combo",
			setupMS: func(ms *manifest.MergeStrategy) {
				ms.SquashMergeCommitMessage = manifest.Ptr("PR_BODY")
				// title omitted → effective = current = "PR_TITLE" → PR_TITLE+PR_BODY is valid
			},
			currentMS: CurrentMergeStrategy{AllowSquashMerge: true, SquashMergeCommitTitle: "PR_TITLE"},
			wantErr:   false,
		},
		{
			name: "squash: desired message only, current title invalid combo",
			setupMS: func(ms *manifest.MergeStrategy) {
				ms.SquashMergeCommitMessage = manifest.Ptr("PR_BODY")
				// title omitted → effective = current = "COMMIT_OR_PR_TITLE" → COMMIT_OR_PR_TITLE+PR_BODY is invalid
			},
			currentMS:   CurrentMergeStrategy{AllowSquashMerge: true, SquashMergeCommitTitle: "COMMIT_OR_PR_TITLE"},
			wantErr:     true,
			wantErrText: "squash_merge_commit",
		},
		{
			name: "squash: current title unknown, validation skipped",
			setupMS: func(ms *manifest.MergeStrategy) {
				ms.SquashMergeCommitMessage = manifest.Ptr("PR_BODY")
				// title omitted and current settings unavailable (403/404 fallback)
			},
			currentMS: CurrentMergeStrategy{AllowSquashMerge: true},
			wantErr:   false,
		},
		// --- nil merge_strategy: no error ---
		{
			name:    "nil merge_strategy: ok",
			setupMS: nil,
			wantErr: false,
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			d := &manifest.Repository{Spec: manifest.RepositorySpec{}}
			if tt.setupMS != nil {
				d.Spec.MergeStrategy = &manifest.MergeStrategy{}
				tt.setupMS(d.Spec.MergeStrategy)
			}
			c := &CurrentState{MergeStrategy: tt.currentMS}

			err := ValidateDependencies(d, c)
			if tt.wantErr {
				if err == nil {
					t.Fatal("expected error, got nil")
				}
				if !strings.Contains(err.Error(), tt.wantErrText) {
					t.Errorf("expected error containing %q, got: %v", tt.wantErrText, err)
				}
			} else if err != nil {
				t.Errorf("expected no error, got: %v", err)
			}
		})
	}
}

func TestDiffActions_ChildOrder(t *testing.T) {
	// Verify enabled/allowed_actions come before selected_actions
	desired := baseDesired()
	desired.Spec.Actions = &manifest.Actions{
		Enabled:        manifest.Ptr(true),
		AllowedActions: manifest.Ptr("selected"),
		SelectedActions: &manifest.SelectedActions{
			GithubOwnedAllowed: manifest.Ptr(true),
		},
	}
	current := baseState()
	current.Actions = CurrentActions{
		Enabled:        false,
		AllowedActions: "all",
	}

	changes := Diff(context.Background(), desired, current)

	var actionsChange *Change
	for i := range changes {
		if changes[i].Resource == manifest.ResourceActions {
			actionsChange = &changes[i]
			break
		}
	}
	if actionsChange == nil {
		t.Fatal("expected actions change")
		return
	}

	// enabled and allowed_actions should appear before selected_actions.*
	sawSelected := false
	for _, c := range actionsChange.Details {
		if c.Field == "enabled" || c.Field == "allowed_actions" {
			if sawSelected {
				t.Errorf("field %q appeared after selected_actions.*", c.Field)
			}
		}
		if strings.HasPrefix(c.Field, "selected_actions.") {
			sawSelected = true
		}
	}
}

func TestDiff_BranchProtection_OnlySetFieldsAreCompared(t *testing.T) {
	current := baseState()
	current.BranchProtection = map[string]*CurrentBranchProtection{
		"main": {Pattern: "main", PullRequest: &CurrentPullRequestRule{RequiredReviews: 1}, RestrictPushes: true, RequireStatusChecks: &CurrentStatusChecks{Strict: true, Contexts: []string{"ci"}}},
	}

	desired := baseDesired()
	desired.Spec.BranchProtection = []manifest.BranchProtection{{
		Pattern:             "main",
		RequireStatusChecks: &manifest.StatusChecks{Strict: true},
	}}
	if changes := Diff(context.Background(), desired, current); len(changes) != 0 {
		t.Errorf("omitted contexts should not be compared, got %v", changes)
	}

	desired.Spec.BranchProtection[0].RestrictPushes = manifest.Ptr(false)
	if !collectChildFields(Diff(context.Background(), desired, current))["restrict_pushes"] {
		t.Error("restrict_pushes should be compared when set")
	}
}

func TestDiffMilestones_OnlySetFieldsAreCompared(t *testing.T) {
	current := baseState()
	current.Milestones = map[string]*CurrentMilestone{
		"v1": {Number: 1, Title: "v1", Description: "first", State: "closed", DueOn: "2026-01-01"},
	}

	desired := baseDesired()
	desired.Spec.Milestones = []manifest.Milestone{{Title: "v1"}}
	if changes := diffMilestones("o/r", desired, current); len(changes) != 0 {
		t.Errorf("a title-only milestone should not change anything, got %v", changes)
	}

	desired.Spec.Milestones = []manifest.Milestone{{Title: "v1", State: manifest.Ptr("open"), Description: manifest.Ptr(""), DueOn: manifest.Ptr("")}}
	changes := diffMilestones("o/r", desired, current)
	if len(changes) != 1 || len(changes[0].Details) != 3 {
		t.Fatalf("expected state, description and due_on changes, got %v", changes)
	}

	// After apply, the same manifest plans nothing.
	current.Milestones["v1"] = &CurrentMilestone{Number: 1, Title: "v1", State: "open"}
	if changes := diffMilestones("o/r", desired, current); len(changes) != 0 {
		t.Errorf("plan should converge after apply, got %v", changes)
	}
}

func TestDiffActions_PatternsAllowedOnlyWhenSet(t *testing.T) {
	current := baseState()
	current.Actions.SelectedActions = &CurrentSelectedActions{PatternsAllowed: []string{"octo/*"}}
	desired := baseDesired()
	desired.Spec.Actions = &manifest.Actions{SelectedActions: &manifest.SelectedActions{}}
	if changes := diffActions("o/r", desired, current); len(changes) != 0 {
		t.Errorf("omitted patterns_allowed should not be compared, got %v", changes)
	}
	desired.Spec.Actions.SelectedActions.PatternsAllowed = []string{}
	if !collectChildFields(diffActions("o/r", desired, current))["selected_actions.patterns_allowed"] {
		t.Error("patterns_allowed: [] should be planned as clearing the patterns")
	}
}

func TestDiffActions_SelectedActionsUnknownUntilSelected(t *testing.T) {
	// GitHub reports selected actions only while allowed_actions is
	// "selected", so switching to it plans every field the manifest sets,
	// even one equal to the zero value.
	current := baseState()
	current.Actions = CurrentActions{Enabled: true, AllowedActions: "all"}
	desired := baseDesired()
	desired.Spec.Actions = &manifest.Actions{
		Enabled: manifest.Ptr(true), AllowedActions: manifest.Ptr("selected"),
		SelectedActions: &manifest.SelectedActions{GithubOwnedAllowed: manifest.Ptr(false), PatternsAllowed: []string{}},
	}
	got := collectChildFields(diffActions("o/r", desired, current))
	for _, f := range []string{"allowed_actions", "selected_actions.github_owned_allowed", "selected_actions.patterns_allowed"} {
		if !got[f] {
			t.Errorf("%s not planned, got %v", f, got)
		}
	}
	if got["selected_actions.verified_allowed"] {
		t.Error("verified_allowed is not in the manifest and should not be planned")
	}
}

func TestDiffLabels_OmittedDescriptionIsLeftAsIs(t *testing.T) {
	current := baseState()
	current.Labels = map[string]*CurrentLabel{"bug": {Name: "bug", Color: "d73a4a", Description: "Something isn't working"}}
	desired := baseDesired()

	desired.Spec.Labels = []manifest.Label{{Name: "bug", Color: "d73a4a"}}
	if changes := diffLabels("o/r", desired, current, manifest.CollectionReconcileAdditive); len(changes) != 0 {
		t.Errorf("omitted description should not be compared, got %v", changes)
	}

	desired.Spec.Labels = []manifest.Label{{Name: "bug", Color: "d73a4a", Description: manifest.Ptr("")}}
	if !collectChildFields(diffLabels("o/r", desired, current, manifest.CollectionReconcileAdditive))["description"] {
		t.Error(`description: "" should be planned as clearing it`)
	}
}

func TestDiffLabels_CaseOnlyDifferenceIsARename(t *testing.T) {
	d := baseDesired()
	d.Spec.Labels = []manifest.Label{{Name: "Bug", Color: "d73a4a"}}
	c := baseState()
	c.Labels["bug"] = &CurrentLabel{Name: "bug", Color: "d73a4a"}

	for _, mode := range []string{manifest.CollectionReconcileAdditive, manifest.CollectionReconcileAuthoritative} {
		t.Run(mode, func(t *testing.T) {
			changes := diffLabels("org/repo", d, c, mode)
			if len(changes) != 1 {
				t.Fatalf("expected one change, got %v", changes)
			}
			ch := changes[0]
			if ch.Type != ChangeUpdate || ch.Field != "Bug" {
				t.Fatalf("expected an update of Bug, got %v", ch)
			}
			if len(ch.Details) != 1 || ch.Details[0].Field != "name" || ch.Details[0].OldValue != "bug" || ch.Details[0].NewValue != "Bug" {
				t.Errorf("expected a name child bug -> Bug, got %v", ch.Details)
			}
		})
	}

	d.Spec.Labels = []manifest.Label{{Name: "bug", Color: "d73a4a"}}
	if changes := diffLabels("org/repo", d, c, manifest.CollectionReconcileAuthoritative); len(changes) != 0 {
		t.Errorf("same name: expected no changes, got %v", changes)
	}
}

// An archived repository is read-only: unarchive comes first, archive last.
func TestDiff_ArchivedOrder(t *testing.T) {
	desired := func(archived bool) *manifest.Repository {
		return &manifest.Repository{
			Metadata: manifest.RepositoryMetadata{Owner: "o", Name: "r"},
			Spec: manifest.RepositorySpec{
				Description: manifest.Ptr("new"), Archived: manifest.Ptr(archived),
				Labels: []manifest.Label{{Name: "bug", Color: "ff0000"}},
			},
		}
	}
	archive := Diff(context.Background(), desired(true), &CurrentState{Description: "old"})
	if len(archive) < 3 || archive[len(archive)-1].Field != "archived" {
		t.Errorf("archive: changes = %v, want archived last", fields(archive))
	}
	unarchive := Diff(context.Background(), desired(false), &CurrentState{Description: "old", Archived: true})
	if len(unarchive) < 3 || unarchive[0].Field != "archived" {
		t.Errorf("unarchive: changes = %v, want archived first", fields(unarchive))
	}
}

// GitHub hides CodeQL default setup while Actions is disabled and saves a
// disable then: a disable goes before the plan enables Actions, and an
// enable after it, as GitHub refuses that while Actions is disabled.
func TestDiff_CodeScanningAroundActions(t *testing.T) {
	desired := func(setup bool) *manifest.Repository {
		return &manifest.Repository{
			Metadata: manifest.RepositoryMetadata{Owner: "o", Name: "r"},
			Spec: manifest.RepositorySpec{
				Actions:  &manifest.Actions{Enabled: manifest.Ptr(true)},
				Security: &manifest.Security{CodeScanningDefaultSetup: manifest.Ptr(setup)},
			},
		}
	}
	current := &CurrentState{Visibility: manifest.VisibilityPublic, Security: CurrentSecurity{CodeScanningDefaultSetup: manifest.Ptr(false), ActionsDisabled: true}}
	if got := fields(Diff(context.Background(), desired(false), current)); !slices.Equal(got, []string{"security", "actions"}) {
		t.Errorf("disable: changes = %v, want security before actions", got)
	}
	if got := fields(Diff(context.Background(), desired(true), current)); !slices.Equal(got, []string{"actions", "security"}) {
		t.Errorf("enable: changes = %v, want actions before security", got)
	}
}

func fields(changes []Change) []string {
	var out []string
	for _, c := range changes {
		out = append(out, c.Field)
	}
	return out
}

func TestDiffActions_ForkPRWorkflows(t *testing.T) {
	yes, no := manifest.Ptr(true), manifest.Ptr(false)
	desired := func(f manifest.ForkPRWorkflows) *manifest.Repository {
		d := baseDesired()
		d.Spec.Actions = &manifest.Actions{Enabled: yes, ForkPRWorkflows: &f}
		return d
	}
	current := func(w *CurrentForkPRWorkflows) *CurrentState {
		c := baseState()
		c.Actions = CurrentActions{Enabled: true, ForkPRWorkflows: w}
		return c
	}
	const run = "fork_pr_workflows.run_workflows_from_fork_pull_requests"
	const secrets = "fork_pr_workflows.send_secrets_and_variables"

	t.Run("only what differs is planned", func(t *testing.T) {
		got := collectChildFields(diffActions("o/r", desired(manifest.ForkPRWorkflows{
			RunWorkflowsFromForkPullRequests: yes, SendSecretsAndVariables: yes, SendWriteTokensToWorkflows: no,
		}), current(&CurrentForkPRWorkflows{RunWorkflowsFromForkPullRequests: true})))
		if len(got) != 1 || !got[secrets] {
			t.Errorf("planned %v, want only %s", got, secrets)
		}
	})
	t.Run("what the manifest leaves out is not compared", func(t *testing.T) {
		got := collectChildFields(diffActions("o/r", desired(manifest.ForkPRWorkflows{SendSecretsAndVariables: no}),
			current(&CurrentForkPRWorkflows{RunWorkflowsFromForkPullRequests: true, SendSecretsAndVariables: true, RequireApprovalForForkPRWorkflows: true})))
		if len(got) != 1 || !got[secrets] {
			t.Errorf("planned %v, want only %s", got, secrets)
		}
	})
	t.Run("none from GitHub plans everything the manifest sets", func(t *testing.T) {
		// A public repository has none; the plan makes it private.
		got := collectChildFields(diffActions("o/r", desired(manifest.ForkPRWorkflows{RunWorkflowsFromForkPullRequests: no, SendSecretsAndVariables: yes}), current(nil)))
		if len(got) != 2 || !got[run] || !got[secrets] {
			t.Errorf("planned %v, want %s and %s", got, run, secrets)
		}
	})
	t.Run("turning run off plans what the manifest turns off with it", func(t *testing.T) {
		got := collectChildFields(diffActions("o/r", desired(manifest.ForkPRWorkflows{
			RunWorkflowsFromForkPullRequests: no, SendWriteTokensToWorkflows: no, SendSecretsAndVariables: no, RequireApprovalForForkPRWorkflows: no}),
			current(&CurrentForkPRWorkflows{RunWorkflowsFromForkPullRequests: true, SendSecretsAndVariables: true, RequireApprovalForForkPRWorkflows: true})))
		for _, f := range []string{run, secrets, "fork_pr_workflows.require_approval_for_fork_pr_workflows"} {
			if !got[f] {
				t.Errorf("%s not planned, got %v", f, got)
			}
		}
		if got["fork_pr_workflows.send_write_tokens_to_workflows"] {
			t.Errorf("send_write_tokens_to_workflows is off already, got %v", got)
		}
	})
	t.Run("no change", func(t *testing.T) {
		if changes := diffActions("o/r", desired(manifest.ForkPRWorkflows{RunWorkflowsFromForkPullRequests: no}),
			current(&CurrentForkPRWorkflows{})); len(changes) != 0 {
			t.Errorf("planned %v, want none", changes)
		}
	})
}

func TestValidateDependencies_ForkPRWorkflows(t *testing.T) {
	yes, no := manifest.Ptr(true), manifest.Ptr(false)
	for _, tt := range []struct {
		name       string
		visibility *string
		spec       manifest.ForkPRWorkflows
		current    CurrentState
		wantErr    string
	}{
		{name: "public", spec: manifest.ForkPRWorkflows{RunWorkflowsFromForkPullRequests: yes},
			current: CurrentState{Visibility: "public"}, wantErr: "not supported for public repositories"},
		{name: "public, made private", visibility: manifest.Ptr("private"), spec: manifest.ForkPRWorkflows{RunWorkflowsFromForkPullRequests: yes},
			current: CurrentState{Visibility: "public"}},
		{name: "private is fine", spec: manifest.ForkPRWorkflows{RunWorkflowsFromForkPullRequests: yes, SendSecretsAndVariables: yes},
			current: CurrentState{Visibility: "private", Actions: CurrentActions{ForkPRWorkflows: &CurrentForkPRWorkflows{}}}},
		// The first being off, GitHub saves the others as false: the plan
		// would show them again after every apply.
		{name: "run is off in GitHub, the manifest sets another", spec: manifest.ForkPRWorkflows{SendSecretsAndVariables: yes},
			current: CurrentState{Visibility: "private", Actions: CurrentActions{ForkPRWorkflows: &CurrentForkPRWorkflows{}}},
			wantErr: "send_secrets_and_variables: true requires actions.fork_pr_workflows.run_workflows_from_fork_pull_requests"},
		{name: "run is on in GitHub, the manifest sets another", spec: manifest.ForkPRWorkflows{SendSecretsAndVariables: yes},
			current: CurrentState{Visibility: "private", Actions: CurrentActions{ForkPRWorkflows: &CurrentForkPRWorkflows{RunWorkflowsFromForkPullRequests: true}}}},
		{name: "run is turned on with another", spec: manifest.ForkPRWorkflows{RunWorkflowsFromForkPullRequests: yes, SendSecretsAndVariables: yes},
			current: CurrentState{Visibility: "private", Actions: CurrentActions{ForkPRWorkflows: &CurrentForkPRWorkflows{}}}},
		{name: "run is off in the manifest, another is turned off", spec: manifest.ForkPRWorkflows{RunWorkflowsFromForkPullRequests: no, SendSecretsAndVariables: no},
			current: CurrentState{Visibility: "private", Actions: CurrentActions{ForkPRWorkflows: &CurrentForkPRWorkflows{}}}},
		// Turning run off turns the others off on GitHub: one the manifest
		// leaves out that is on (or may be) is to be said, not turned off
		// unasked.
		{name: "run is turned off, one left out is on", spec: manifest.ForkPRWorkflows{RunWorkflowsFromForkPullRequests: no, SendSecretsAndVariables: no},
			current: CurrentState{Visibility: "private", Actions: CurrentActions{ForkPRWorkflows: &CurrentForkPRWorkflows{RunWorkflowsFromForkPullRequests: true, RequireApprovalForForkPRWorkflows: true}}},
			wantErr: "turns require_approval_for_fork_pr_workflows off"},
		{name: "run is turned off, the ones left out are off", spec: manifest.ForkPRWorkflows{RunWorkflowsFromForkPullRequests: no},
			current: CurrentState{Visibility: "private", Actions: CurrentActions{ForkPRWorkflows: &CurrentForkPRWorkflows{RunWorkflowsFromForkPullRequests: true}}}},
		{name: "run is turned off, all set", spec: manifest.ForkPRWorkflows{RunWorkflowsFromForkPullRequests: no, SendWriteTokensToWorkflows: no, SendSecretsAndVariables: no, RequireApprovalForForkPRWorkflows: no},
			current: CurrentState{Visibility: "private", Actions: CurrentActions{ForkPRWorkflows: &CurrentForkPRWorkflows{RunWorkflowsFromForkPullRequests: true, SendSecretsAndVariables: true}}}},
		{name: "run is turned off, none from GitHub", visibility: manifest.Ptr("private"), spec: manifest.ForkPRWorkflows{RunWorkflowsFromForkPullRequests: no},
			current: CurrentState{Visibility: "public"}, wantErr: "turns send_write_tokens_to_workflows off"},
		{name: "run is turned off, new repository", visibility: manifest.Ptr("private"), spec: manifest.ForkPRWorkflows{RunWorkflowsFromForkPullRequests: no},
			current: CurrentState{IsNew: true}, wantErr: "which is not known"},
		// What GitHub has is not known before the repository is private or
		// internal: apply would find run disabled and send nothing.
		{name: "none from GitHub, run not set", visibility: manifest.Ptr("private"), spec: manifest.ForkPRWorkflows{SendSecretsAndVariables: yes},
			current: CurrentState{Visibility: "public"}, wantErr: "run_workflows_from_fork_pull_requests: true in the manifest"},
		{name: "none from GitHub, run on", visibility: manifest.Ptr("private"), spec: manifest.ForkPRWorkflows{RunWorkflowsFromForkPullRequests: yes, SendSecretsAndVariables: yes},
			current: CurrentState{Visibility: "public"}},
		{name: "new repository, run not set", visibility: manifest.Ptr("private"), spec: manifest.ForkPRWorkflows{RequireApprovalForForkPRWorkflows: yes},
			current: CurrentState{IsNew: true}, wantErr: "run_workflows_from_fork_pull_requests: true in the manifest"},
	} {
		t.Run(tt.name, func(t *testing.T) {
			d := baseDesired()
			d.Spec.Visibility = tt.visibility
			spec := tt.spec
			d.Spec.Actions = &manifest.Actions{Enabled: yes, ForkPRWorkflows: &spec}
			c := tt.current
			err := ValidateDependencies(d, &c)
			switch {
			case tt.wantErr == "" && err != nil:
				t.Errorf("unexpected error: %v", err)
			case tt.wantErr != "" && (err == nil || !strings.Contains(err.Error(), tt.wantErr)):
				t.Errorf("error = %v, want one containing %q", err, tt.wantErr)
			}
		})
	}
}

// GitHub refuses a repository without a merge method. A method the manifest
// leaves out keeps its current value.
func TestValidateDependencies_MergeMethods(t *testing.T) {
	on, off := manifest.Ptr(true), manifest.Ptr(false)
	const none = "merge_strategy: allow_merge_commit, allow_squash_merge and allow_rebase_merge cannot all be false (GitHub requires at least one)"
	methods := func(merge, squash, rebase *bool) *manifest.MergeStrategy {
		return &manifest.MergeStrategy{AllowMergeCommit: merge, AllowSquashMerge: squash, AllowRebaseMerge: rebase}
	}
	has := func(merge, squash, rebase bool) *CurrentState {
		return &CurrentState{MergeStrategy: CurrentMergeStrategy{AllowMergeCommit: merge, AllowSquashMerge: squash, AllowRebaseMerge: rebase}}
	}
	for _, tt := range []struct {
		name    string
		desired *manifest.MergeStrategy
		current *CurrentState
		want    string // "" for no error
	}{
		{"every method off", methods(off, off, off), has(true, true, true), none},
		{"every method off, two already", methods(off, off, off), has(false, true, false), none},
		{"rebase left out and off", methods(off, off, nil), has(true, true, false), none + "; not set in the manifest and false on GitHub: allow_rebase_merge"},
		{"squash left out and off", methods(off, nil, off), has(true, false, true), none + "; not set in the manifest and false on GitHub: allow_squash_merge"},
		{"merge and rebase left out and off", methods(nil, off, nil), has(false, true, false), none + "; not set in the manifest and false on GitHub: allow_merge_commit, allow_rebase_merge"},
		{"rebase left out and on", methods(off, off, nil), has(true, true, true), ""},
		{"rebase turned on by the same plan", methods(off, off, on), has(true, true, false), ""},
		{"no method in the manifest", methods(nil, nil, nil), has(false, true, false), ""},
		{"no merge_strategy", nil, has(false, true, false), ""},
		{"nothing to turn off", methods(off, nil, nil), has(false, false, false), ""},
		{"a new repository, two off", methods(off, off, nil), &CurrentState{IsNew: true}, ""},
		{"a new repository, every method off", methods(off, off, off), &CurrentState{IsNew: true}, none},
	} {
		t.Run(tt.name, func(t *testing.T) {
			got := ""
			if err := ValidateDependencies(&manifest.Repository{Spec: manifest.RepositorySpec{MergeStrategy: tt.desired}}, tt.current); err != nil {
				got = err.Error()
			}
			if got != tt.want {
				t.Errorf("error = %q, want %q", got, tt.want)
			}
		})
	}
}
