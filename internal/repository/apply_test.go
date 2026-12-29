package repository

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"reflect"
	"slices"
	"strings"
	"sync"
	"testing"

	"github.com/babarot/gh-infra/internal/gh"
	"github.com/babarot/gh-infra/internal/manifest"
)

func newTestRepo(owner, name string) *manifest.Repository {
	return &manifest.Repository{
		Metadata: manifest.RepositoryMetadata{
			Owner: owner,
			Name:  name,
		},
	}
}

func TestApplyStatusTarget(t *testing.T) {
	tests := []struct {
		name string
		c    Change
		want string
	}{
		{
			name: "label",
			c:    Change{Resource: manifest.ResourceLabel, Field: "bug"},
			want: `label "bug"`,
		},
		{
			name: "milestone",
			c:    Change{Resource: manifest.ResourceMilestone, Field: "v1.0"},
			want: `milestone "v1.0"`,
		},
		{
			name: "repository field",
			c:    Change{Resource: manifest.ResourceRepository, Field: "description"},
			want: "repository description",
		},
		{
			name: "ruleset resource key",
			c:    Change{Resource: `Ruleset[main-protection]`, Field: "ruleset"},
			want: `ruleset "main-protection"`,
		},
		{
			name: "branch protection resource key",
			c:    Change{Resource: `BranchProtection[main]`, Field: "branch_protection"},
			want: `branch protection "main"`,
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if got := applyStatusTarget(tt.c); got != tt.want {
				t.Fatalf("applyStatusTarget() = %q, want %q", got, tt.want)
			}
		})
	}
}

func TestApplyRepoDescription(t *testing.T) {
	mock := &gh.MockRunner{}
	proc := NewProcessor(mock, nil)

	repo := newTestRepo("myorg", "myrepo")
	changes := []Change{
		{
			Type:     ChangeUpdate,
			Resource: "Repository",
			Name:     "myorg/myrepo",
			Field:    "description",
			OldValue: "old desc",
			NewValue: "new desc",
		},
	}

	results := proc.Apply(context.Background(), changes, []*manifest.Repository{repo}, noopProgressReporter{})
	if len(results) != 1 {
		t.Fatalf("expected 1 result, got %d", len(results))
	}
	if results[0].Err != nil {
		t.Fatalf("unexpected error: %v", results[0].Err)
	}
	if len(mock.Called) != 1 {
		t.Fatalf("expected 1 call, got %d", len(mock.Called))
	}
	args := mock.Called[0]
	expected := []string{"repo", "edit", "myorg/myrepo", "--description", "new desc"}
	if strings.Join(args, " ") != strings.Join(expected, " ") {
		t.Errorf("args: got %v, want %v", args, expected)
	}
}

func TestApplyHomepage(t *testing.T) {
	mock := &gh.MockRunner{}
	proc := NewProcessor(mock, nil)

	repo := newTestRepo("myorg", "myrepo")
	changes := []Change{
		{
			Type:     ChangeUpdate,
			Resource: "Repository",
			Name:     "myorg/myrepo",
			Field:    "homepage",
			NewValue: "https://example.com",
		},
	}

	results := proc.Apply(context.Background(), changes, []*manifest.Repository{repo}, noopProgressReporter{})
	if results[0].Err != nil {
		t.Fatalf("unexpected error: %v", results[0].Err)
	}
	args := mock.Called[0]
	expected := []string{"repo", "edit", "myorg/myrepo", "--homepage", "https://example.com"}
	if strings.Join(args, " ") != strings.Join(expected, " ") {
		t.Errorf("args: got %v, want %v", args, expected)
	}
}

func TestApplyVisibility(t *testing.T) {
	mock := &gh.MockRunner{}
	proc := NewProcessor(mock, nil)

	repo := newTestRepo("myorg", "myrepo")
	changes := []Change{
		{
			Type:     ChangeUpdate,
			Resource: "Repository",
			Name:     "myorg/myrepo",
			Field:    "visibility",
			NewValue: "private",
		},
	}

	results := proc.Apply(context.Background(), changes, []*manifest.Repository{repo}, noopProgressReporter{})
	if results[0].Err != nil {
		t.Fatalf("unexpected error: %v", results[0].Err)
	}
	args := mock.Called[0]
	expected := []string{"repo", "edit", "myorg/myrepo", "--visibility", "private", "--accept-visibility-change-consequences"}
	if strings.Join(args, " ") != strings.Join(expected, " ") {
		t.Errorf("args: got %v, want %v", args, expected)
	}
}

// The whole list of topics goes to GitHub in one request, and it is the one the
// plan showed, not one made again from the manifest or from GitHub.
func TestApplyTopics(t *testing.T) {
	const put = "api repos/myorg/myrepo/topics --method PUT --header Content-Type: application/json --input -"
	for _, tt := range []struct {
		name     string
		newValue any
		wantBody string // none: the change fails and nothing is sent
	}{
		{"replaced", []string{"keep-topic", "new-topic"}, `{"names":["keep-topic","new-topic"]}`},
		{"cleared", []string{}, `{"names":[]}`},
		{"cleared, nil", []string(nil), `{"names":[]}`},
		{"not a list", "go", ""},
	} {
		t.Run(tt.name, func(t *testing.T) {
			mock := &gh.MockRunner{}
			repo := newTestRepo("myorg", "myrepo")
			repo.Spec.Topics = []string{"not-in-the-plan"}
			changes := []Change{{Type: ChangeUpdate, Resource: "Repository", Name: "myorg/myrepo", Field: "topics",
				OldValue: []string{"keep-topic", "old-topic"}, NewValue: tt.newValue}}

			err := NewProcessor(mock, nil).Apply(context.Background(), changes, []*manifest.Repository{repo}, noopProgressReporter{})[0].Err
			if tt.wantBody == "" {
				if err == nil || len(mock.Called) != 0 {
					t.Errorf("err = %v, commands = %q, want an error and no command", err, mock.Called)
				}
				return
			}
			if err != nil {
				t.Fatal(err)
			}
			if len(mock.Called) != 1 || strings.Join(mock.Called[0], " ") != put {
				t.Fatalf("commands = %q, want only %q", mock.Called, put)
			}
			if got := string(mock.CalledStdin[0]); got != tt.wantBody {
				t.Errorf("body = %s, want %s", got, tt.wantBody)
			}
		})
	}
}

// A create sets all topics in one request too, and sends none for no topics.
func TestCreateRepo_Topics(t *testing.T) {
	for _, tt := range []struct {
		topics []string
		want   []string
	}{
		{[]string{"go", "cli"}, []string{`{"names":["go","cli"]}`}},
		{nil, nil},
		{[]string{}, nil},
	} {
		mock := &gh.MockRunner{}
		repo := newTestRepo("myorg", "myrepo")
		repo.Spec.Topics = tt.topics
		changes := []Change{{Type: ChangeCreate, Resource: "Repository", Name: "myorg/myrepo", Field: "repository", NewValue: "myorg/myrepo"}}
		if err := NewProcessor(mock, nil).Apply(context.Background(), changes, []*manifest.Repository{repo}, noopProgressReporter{})[0].Err; err != nil {
			t.Fatal(err)
		}
		var got []string
		for i, c := range mock.Called {
			if cmd := strings.Join(c, " "); strings.Contains(cmd, "topic") {
				got = append(got, string(mock.CalledStdin[i]))
			}
		}
		if !slices.Equal(got, tt.want) {
			t.Errorf("topics %q: bodies = %q, want %q", tt.topics, got, tt.want)
		}
	}
}

// GitHub can answer 200 and save another value, as it did for has_pull_requests
// sent as a string (seen 2026-12). Its answer has the value it saved.
func TestApplyPullRequestSettings_NotSaved(t *testing.T) {
	const patch = "api repos/myorg/myrepo --method PATCH --header Content-Type: application/json --input -"
	for _, tt := range []struct {
		field    string
		newValue any
		resp     string
		wantErr  string
	}{
		{"pull_requests", false, `{"has_pull_requests":false,"pull_request_creation_policy":"all"}`, ""},
		{"pull_requests", false, `{"has_pull_requests":true}`,
			"update myorg/myrepo has_pull_requests: applied has_pull_requests=false but GitHub reports has_pull_requests=true (setting may not be supported for this repository configuration)"},
		{"pull_requests.creation", "collaborators_only", `{"has_pull_requests":true,"pull_request_creation_policy":"collaborators_only"}`, ""},
		{"pull_requests.creation", "collaborators_only", `{"pull_request_creation_policy":"all"}`,
			"update myorg/myrepo pull_request_creation_policy: applied pull_request_creation_policy=collaborators_only but GitHub reports pull_request_creation_policy=all (setting may not be supported for this repository configuration)"},
		// A server without the settings leaves them out of its answer.
		{"pull_requests.creation", "collaborators_only", `{"name":"myrepo"}`, ""},
	} {
		mock := &gh.MockRunner{Responses: map[string][]byte{patch: []byte(tt.resp)}}
		changes := []Change{{Type: ChangeUpdate, Resource: "Repository", Name: "myorg/myrepo", Field: tt.field, NewValue: tt.newValue}}
		got := ""
		if err := NewProcessor(mock, nil).Apply(context.Background(), changes, []*manifest.Repository{newTestRepo("myorg", "myrepo")}, noopProgressReporter{})[0].Err; err != nil {
			got = err.Error()
		}
		if got != tt.wantErr {
			t.Errorf("%s, answer %s: err = %q, want %q", tt.field, tt.resp, got, tt.wantErr)
		}
	}
}

// The pull request settings go to GitHub in their own JSON types: gh api -f
// would send a boolean as a string.
func TestApplyPullRequestSettings(t *testing.T) {
	for _, tt := range []struct {
		field    string
		newValue any
		wantBody string
	}{
		{"pull_requests", true, `{"has_pull_requests":true}`},
		{"pull_requests", false, `{"has_pull_requests":false}`},
		{"pull_requests.creation", "collaborators_only", `{"pull_request_creation_policy":"collaborators_only"}`},
	} {
		mock := &gh.MockRunner{}
		changes := []Change{{Type: ChangeUpdate, Resource: "Repository", Name: "myorg/myrepo", Field: tt.field, NewValue: tt.newValue}}
		if err := NewProcessor(mock, nil).Apply(context.Background(), changes, []*manifest.Repository{newTestRepo("myorg", "myrepo")}, noopProgressReporter{})[0].Err; err != nil {
			t.Fatal(err)
		}
		const patch = "api repos/myorg/myrepo --method PATCH --header Content-Type: application/json --input -"
		if len(mock.Called) != 1 || strings.Join(mock.Called[0], " ") != patch {
			t.Fatalf("%s: commands = %q, want only %q", tt.field, mock.Called, patch)
		}
		if got := string(mock.CalledStdin[0]); got != tt.wantBody {
			t.Errorf("%s: body = %s, want %s", tt.field, got, tt.wantBody)
		}
	}
}

func TestApplyFeatureToggle(t *testing.T) {
	mock := &gh.MockRunner{}
	proc := NewProcessor(mock, nil)

	repo := newTestRepo("myorg", "myrepo")
	changes := []Change{
		{
			Type:     ChangeUpdate,
			Resource: "Repository",
			Name:     "myorg/myrepo",
			Field:    "wiki",
			NewValue: false,
		},
	}

	results := proc.Apply(context.Background(), changes, []*manifest.Repository{repo}, noopProgressReporter{})
	if results[0].Err != nil {
		t.Fatalf("unexpected error: %v", results[0].Err)
	}
	args := mock.Called[0]
	expected := []string{"repo", "edit", "myorg/myrepo", "--enable-wiki=false"}
	if strings.Join(args, " ") != strings.Join(expected, " ") {
		t.Errorf("args: got %v, want %v", args, expected)
	}
}

func TestApplySecurityFields(t *testing.T) {
	tests := []struct {
		name         string
		field        string
		wantEndpoint string
	}{
		{"vulnerability_alerts", "vulnerability_alerts", "repos/myorg/myrepo/vulnerability-alerts"},
		{"automated_security_fixes", "automated_security_fixes", "repos/myorg/myrepo/automated-security-fixes"},
		{"private_vulnerability_reporting", "private_vulnerability_reporting", "repos/myorg/myrepo/private-vulnerability-reporting"},
	}

	for _, tt := range tests {
		for _, sub := range []struct {
			name       string
			newValue   bool
			wantMethod string
		}{
			{"enable", true, "PUT"},
			{"disable", false, "DELETE"},
		} {
			t.Run(tt.name+"/"+sub.name, func(t *testing.T) {
				mock := &gh.MockRunner{}
				proc := NewProcessor(mock, nil)

				repo := newTestRepo("myorg", "myrepo")
				changes := []Change{
					{
						Type:     ChangeUpdate,
						Resource: "Repository",
						Name:     "myorg/myrepo",
						Field:    tt.field,
						NewValue: sub.newValue,
					},
				}

				results := proc.Apply(context.Background(), changes, []*manifest.Repository{repo}, noopProgressReporter{})
				if results[0].Err != nil {
					t.Fatalf("unexpected error: %v", results[0].Err)
				}
				args := mock.Called[0]
				expected := []string{"api", tt.wantEndpoint, "--method", sub.wantMethod}
				if strings.Join(args, " ") != strings.Join(expected, " ") {
					t.Errorf("args: got %v, want %v", args, expected)
				}
			})
		}
	}
}

// Secret scanning and its push protection are set through the repository's
// security_and_analysis, one PATCH per planned change.
func TestApplySecretScanningFields(t *testing.T) {
	for _, tt := range []struct {
		field    string
		newValue bool
		wantBody string
	}{
		{"secret_scanning", true, `{"security_and_analysis":{"secret_scanning":{"status":"enabled"}}}`},
		{"secret_scanning", false, `{"security_and_analysis":{"secret_scanning":{"status":"disabled"}}}`},
		{"secret_scanning_push_protection", true, `{"security_and_analysis":{"secret_scanning_push_protection":{"status":"enabled"}}}`},
		{"secret_scanning_push_protection", false, `{"security_and_analysis":{"secret_scanning_push_protection":{"status":"disabled"}}}`},
	} {
		t.Run(fmt.Sprintf("%s=%t", tt.field, tt.newValue), func(t *testing.T) {
			mock := &gh.MockRunner{}
			proc := NewProcessor(mock, nil)
			changes := []Change{{Type: ChangeUpdate, Resource: "Repository", Name: "myorg/myrepo", Field: tt.field, NewValue: tt.newValue}}

			results := proc.Apply(context.Background(), changes, []*manifest.Repository{newTestRepo("myorg", "myrepo")}, noopProgressReporter{})
			if results[0].Err != nil {
				t.Fatalf("unexpected error: %v", results[0].Err)
			}
			if got, want := strings.Join(mock.Called[0], " "), "api repos/myorg/myrepo --method PATCH --header Content-Type: application/json --input -"; got != want {
				t.Errorf("args: got %q, want %q", got, want)
			}
			if got := string(mock.CalledStdin[0]); got != tt.wantBody {
				t.Errorf("body: got %s, want %s", got, tt.wantBody)
			}
		})
	}
}

// GitHub may answer 200 without saving the setting; the PATCH response
// shows it, and apply reports it as failed. It saves no push protection
// while secret scanning is off (plan rejects that change, see
// TestPlanSecretScanningRejected), and leaves out what it does not offer.
func TestApplySecretScanningNotSaved(t *testing.T) {
	const patchCmd = "api repos/o/r --method PATCH --header Content-Type: application/json --input -"
	s := propState()
	s.SecretScanning, s.SecretScanningPushProtection = false, false
	for _, tt := range []struct {
		name    string
		runner  gh.Runner
		field   string
		enable  bool
		wantErr string
	}{
		{name: "push protection without secret scanning", runner: newFakeGitHub("o", "r", s), field: "secret_scanning_push_protection", enable: true,
			wantErr: "applied secret_scanning_push_protection=enabled but GitHub reports secret_scanning_push_protection=disabled"},
		{name: "enabled, not reported", runner: &gh.MockRunner{Responses: map[string][]byte{patchCmd: []byte(`{"name":"r"}`)}}, field: "secret_scanning", enable: true,
			wantErr: "applied secret_scanning=enabled but GitHub does not report secret_scanning"},
		{name: "disabled, not reported", runner: &gh.MockRunner{Responses: map[string][]byte{patchCmd: []byte(`{"name":"r"}`)}}, field: "secret_scanning"},
	} {
		t.Run(tt.name, func(t *testing.T) {
			changes := []Change{{Type: ChangeUpdate, Resource: "Repository", Name: "o/r", Field: tt.field, NewValue: tt.enable}}
			err := NewProcessor(tt.runner, nil).Apply(context.Background(), changes, []*manifest.Repository{newTestRepo("o", "r")}, noopProgressReporter{})[0].Err
			if tt.wantErr == "" {
				if err != nil {
					t.Errorf("err = %v, want none", err)
				}
				return
			}
			if err == nil || !strings.Contains(err.Error(), tt.wantErr) {
				t.Errorf("err = %v, want %q", err, tt.wantErr)
			}
		})
	}
}

func TestApplyRepoSetting_BoolTypeAssertionError(t *testing.T) {
	boolFields := []string{
		"release_immutability",
		"vulnerability_alerts",
		"automated_security_fixes",
		"private_vulnerability_reporting",
		"secret_scanning",
		"secret_scanning_push_protection",
		"issues",
		"projects",
		"wiki",
		"discussions",
		"allow_merge_commit",
		"allow_squash_merge",
		"allow_rebase_merge",
		"auto_delete_head_branches",
	}

	for _, field := range boolFields {
		t.Run(field, func(t *testing.T) {
			mock := &gh.MockRunner{}
			proc := NewProcessor(mock, nil)

			repo := newTestRepo("myorg", "myrepo")
			changes := []Change{
				{
					Type:     ChangeUpdate,
					Resource: "Repository",
					Name:     "myorg/myrepo",
					Field:    field,
					NewValue: "not-a-bool", // wrong type
				},
			}

			results := proc.Apply(context.Background(), changes, []*manifest.Repository{repo}, noopProgressReporter{})
			if len(results) != 1 {
				t.Fatalf("expected 1 result, got %d", len(results))
			}
			if results[0].Err == nil {
				t.Fatal("expected error for non-bool NewValue, got nil")
			}
			if !strings.Contains(results[0].Err.Error(), "unexpected type") {
				t.Errorf("expected 'unexpected type' in error, got: %v", results[0].Err)
			}
		})
	}
}

func TestApplyWithErrNotFound(t *testing.T) {
	notFoundErr := fmt.Errorf("%w: %w", gh.ErrNotFound, &gh.ExitError{
		Cmd: "repo edit myorg/myrepo", ExitCode: 1,
		APIError: &gh.APIError{Status: 404, Message: "Not Found"},
	})

	mock := &gh.MockRunner{
		Errors: map[string]error{
			"repo edit myorg/myrepo --description new desc": notFoundErr,
		},
	}
	proc := NewProcessor(mock, nil)

	repo := newTestRepo("myorg", "myrepo")
	changes := []Change{
		{
			Type:     ChangeUpdate,
			Resource: "Repository",
			Name:     "myorg/myrepo",
			Field:    "description",
			NewValue: "new desc",
		},
	}

	results := proc.Apply(context.Background(), changes, []*manifest.Repository{repo}, noopProgressReporter{})
	if results[0].Err == nil {
		t.Fatal("expected error, got nil")
	}
	// The setting and GitHub's answer are kept: a 404 can be about a
	// setting of a repository that exists.
	errMsg := results[0].Err.Error()
	if !errors.Is(results[0].Err, gh.ErrNotFound) || !strings.Contains(errMsg, "description") || !strings.Contains(errMsg, "HTTP 404") {
		t.Errorf("error %q does not say the setting and keep GitHub's 404", errMsg)
	}
}

func TestApplyWithErrForbidden(t *testing.T) {
	forbiddenErr := fmt.Errorf("%w: %w", gh.ErrForbidden, &gh.ExitError{
		Cmd: "repo edit myorg/myrepo", ExitCode: 1,
		APIError: &gh.APIError{Status: 403, Message: "Forbidden"},
	})

	mock := &gh.MockRunner{
		Errors: map[string]error{
			"repo edit myorg/myrepo --description new desc": forbiddenErr,
		},
	}
	proc := NewProcessor(mock, nil)

	repo := newTestRepo("myorg", "myrepo")
	changes := []Change{
		{
			Type:     ChangeUpdate,
			Resource: "Repository",
			Name:     "myorg/myrepo",
			Field:    "description",
			NewValue: "new desc",
		},
	}

	results := proc.Apply(context.Background(), changes, []*manifest.Repository{repo}, noopProgressReporter{})
	if results[0].Err == nil {
		t.Fatal("expected error, got nil")
	}
	errMsg := results[0].Err.Error()
	if !strings.Contains(errMsg, "no permission") {
		t.Errorf("expected user-friendly forbidden message, got %q", errMsg)
	}
}

func TestApplyWithErrValidation(t *testing.T) {
	validationErr := fmt.Errorf("%w: %w", gh.ErrValidation, &gh.ExitError{
		Cmd: "repo edit myorg/myrepo", ExitCode: 1,
		APIError: &gh.APIError{Status: 422, Message: "Validation Failed"},
	})

	mock := &gh.MockRunner{
		Errors: map[string]error{
			"repo edit myorg/myrepo --description new desc": validationErr,
		},
	}
	proc := NewProcessor(mock, nil)

	repo := newTestRepo("myorg", "myrepo")
	changes := []Change{
		{
			Type:     ChangeUpdate,
			Resource: "Repository",
			Name:     "myorg/myrepo",
			Field:    "description",
			NewValue: "new desc",
		},
	}

	results := proc.Apply(context.Background(), changes, []*manifest.Repository{repo}, noopProgressReporter{})
	if results[0].Err == nil {
		t.Fatal("expected error, got nil")
	}
	errMsg := results[0].Err.Error()
	if !strings.Contains(errMsg, "validation failed") {
		t.Errorf("expected user-friendly validation message, got %q", errMsg)
	}
}

func TestApplyVariableSet(t *testing.T) {
	mock := &gh.MockRunner{}
	proc := NewProcessor(mock, nil)

	repo := newTestRepo("myorg", "myrepo")
	repo.Spec.Variables = []manifest.Variable{
		{Name: "MY_VAR", Value: "my-value"},
	}

	changes := []Change{
		{
			Type:     ChangeCreate,
			Resource: "Variable",
			Name:     "myorg/myrepo",
			Field:    "MY_VAR",
			NewValue: "my-value",
		},
	}

	results := proc.Apply(context.Background(), changes, []*manifest.Repository{repo}, noopProgressReporter{})
	if results[0].Err != nil {
		t.Fatalf("unexpected error: %v", results[0].Err)
	}
	args := mock.Called[0]
	expected := []string{"variable", "set", "MY_VAR", "--repo", "myorg/myrepo", "--body", "my-value"}
	if strings.Join(args, " ") != strings.Join(expected, " ") {
		t.Errorf("args: got %v, want %v", args, expected)
	}
}

func TestApplySecretSet(t *testing.T) {
	mock := &gh.MockRunner{}
	proc := NewProcessor(mock, nil)

	repo := newTestRepo("myorg", "myrepo")
	repo.Spec.Secrets = []manifest.Secret{
		{Name: "MY_SECRET", Value: "secret-value"},
	}

	changes := []Change{
		{
			Type:     ChangeCreate,
			Resource: "Secret",
			Name:     "myorg/myrepo",
			Field:    "MY_SECRET",
			NewValue: "secret-value",
		},
	}

	results := proc.Apply(context.Background(), changes, []*manifest.Repository{repo}, noopProgressReporter{})
	if results[0].Err != nil {
		t.Fatalf("unexpected error: %v", results[0].Err)
	}
	args := mock.Called[0]
	expected := []string{"secret", "set", "MY_SECRET", "--repo", "myorg/myrepo"}
	if strings.Join(args, " ") != strings.Join(expected, " ") {
		t.Errorf("args: got %v, want %v", args, expected)
	}
	if got := string(mock.CalledStdin[0]); got != "secret-value" {
		t.Errorf("stdin = %q, want the value alone", got)
	}
}

func TestApplySkipsNoOp(t *testing.T) {
	mock := &gh.MockRunner{}
	proc := NewProcessor(mock, nil)

	repo := newTestRepo("myorg", "myrepo")
	changes := []Change{
		{
			Type:     ChangeNoOp,
			Resource: "Repository",
			Name:     "myorg/myrepo",
			Field:    "description",
		},
	}

	results := proc.Apply(context.Background(), changes, []*manifest.Repository{repo}, noopProgressReporter{})
	if len(results) != 0 {
		t.Fatalf("expected 0 results for noop, got %d", len(results))
	}
	if len(mock.Called) != 0 {
		t.Fatalf("expected 0 calls for noop, got %d", len(mock.Called))
	}
}

func TestApplyBranchProtection(t *testing.T) {
	mock := &gh.MockRunner{Errors: map[string]error{
		"api repos/myorg/myrepo/branches/main/protection": fmt.Errorf("%w: Branch not protected", gh.ErrNotFound),
	}}
	proc := NewProcessor(mock, nil)

	reviews := 2
	enforceAdmins := true
	repo := newTestRepo("myorg", "myrepo")
	repo.Spec.BranchProtection = []manifest.BranchProtection{
		{
			Pattern:         "main",
			RequiredReviews: &reviews,
			EnforceAdmins:   &enforceAdmins,
			RequireStatusChecks: &manifest.StatusChecks{
				Strict:   true,
				Contexts: []string{"ci/test"},
			},
		},
	}

	changes := []Change{
		{
			Type:     ChangeCreate,
			Resource: "BranchProtection[main]",
			Name:     "myorg/myrepo",
			Field:    "branch_protection",
		},
	}

	results := proc.Apply(context.Background(), changes, []*manifest.Repository{repo}, noopProgressReporter{})
	if len(results) != 1 {
		t.Fatalf("expected 1 result, got %d", len(results))
	}
	// The applyBranchProtection method ultimately calls applyBranchProtectionViaAPI
	// which uses "api repos/{owner}/{repo}/branches/{pattern}/protection --method PUT ..."
	// Check that at least one call was made with the correct endpoint
	found := false
	for _, call := range mock.Called {
		joined := strings.Join(call, " ")
		if strings.Contains(joined, "repos/myorg/myrepo/branches/main/protection") &&
			strings.Contains(joined, "PUT") {
			found = true
			break
		}
	}
	if !found {
		t.Errorf("expected API call to branch protection endpoint with PUT, got calls: %v", mock.Called)
	}
}

func TestApplyBranchProtection_Delete(t *testing.T) {
	mock := &gh.MockRunner{}
	proc := NewProcessor(mock, nil)
	repo := newTestRepo("myorg", "myrepo")

	changes := []Change{
		{
			Type:     ChangeDelete,
			Resource: "BranchProtection[main]",
			Name:     "myorg/myrepo",
			Field:    "branch_protection",
			OldValue: "main",
		},
	}

	results := proc.Apply(context.Background(), changes, []*manifest.Repository{repo}, noopProgressReporter{})
	if len(results) != 1 {
		t.Fatalf("expected 1 result, got %d", len(results))
	}
	if results[0].Err != nil {
		t.Fatalf("unexpected error: %v", results[0].Err)
	}
	found := false
	for _, call := range mock.Called {
		joined := strings.Join(call, " ")
		if strings.Contains(joined, "repos/myorg/myrepo/branches/main/protection") &&
			strings.Contains(joined, "DELETE") {
			found = true
			break
		}
	}
	if !found {
		t.Errorf("expected DELETE to branch protection endpoint, got calls: %v", mock.Called)
	}
}

func TestApplyBranchProtection_ChildrenAreDisplayOnly(t *testing.T) {
	mock := &gh.MockRunner{Responses: map[string][]byte{
		"api repos/myorg/myrepo/branches/main/protection": []byte(`{"required_pull_request_reviews":{"required_approving_review_count":1}}`),
	}}
	proc := NewProcessor(mock, nil)

	reviews := 2
	repo := newTestRepo("myorg", "myrepo")
	repo.Spec.BranchProtection = []manifest.BranchProtection{
		{Pattern: "main", RequiredReviews: &reviews},
	}

	changes := []Change{
		{
			Type:     ChangeUpdate,
			Resource: "BranchProtection[main]",
			Name:     "myorg/myrepo",
			Field:    "branch_protection",
			Details: []Change{
				{Type: ChangeUpdate, Field: "required_reviews", OldValue: 1, NewValue: 2},
			},
		},
	}

	results := proc.Apply(context.Background(), changes, []*manifest.Repository{repo}, noopProgressReporter{})
	if len(results) != 1 {
		t.Fatalf("expected 1 result, got %d", len(results))
	}
	if results[0].Err != nil {
		t.Fatalf("unexpected error: %v", results[0].Err)
	}
	puts := 0
	for _, call := range mock.Called {
		if strings.Contains(strings.Join(call, " "), "--method PUT") {
			puts++
		}
	}
	if puts != 1 {
		t.Fatalf("expected parent change to be applied once, got calls: %v", mock.Called)
	}
}

func TestBuildBranchProtectionPayload(t *testing.T) {
	reviews := 2
	dismissStale := true
	codeOwners := true
	enforceAdmins := true
	allowForce := false
	allowDel := false

	bp := &manifest.BranchProtection{
		Pattern:                 "main",
		RequiredReviews:         &reviews,
		DismissStaleReviews:     &dismissStale,
		RequireCodeOwnerReviews: &codeOwners,
		EnforceAdmins:           &enforceAdmins,
		AllowForcePushes:        &allowForce,
		AllowDeletions:          &allowDel,
		RequireStatusChecks: &manifest.StatusChecks{
			Strict:   true,
			Contexts: []string{"ci/test", "ci/lint"},
		},
	}

	payload := buildBranchProtectionPayload(bp)

	// Check enforce_admins
	if payload["enforce_admins"] != true {
		t.Errorf("enforce_admins = %v, want true", payload["enforce_admins"])
	}
	if payload["allow_force_pushes"] != false {
		t.Errorf("allow_force_pushes = %v, want false", payload["allow_force_pushes"])
	}
	if payload["allow_deletions"] != false {
		t.Errorf("allow_deletions = %v, want false", payload["allow_deletions"])
	}

	// Check reviews
	reviewsPayload, ok := payload["required_pull_request_reviews"].(map[string]any)
	if !ok {
		t.Fatalf("required_pull_request_reviews is not a map, got %T", payload["required_pull_request_reviews"])
	}
	if reviewsPayload["required_approving_review_count"] != 2 {
		t.Errorf("required_approving_review_count = %v, want 2", reviewsPayload["required_approving_review_count"])
	}
	if reviewsPayload["dismiss_stale_reviews"] != true {
		t.Errorf("dismiss_stale_reviews = %v, want true", reviewsPayload["dismiss_stale_reviews"])
	}
	if reviewsPayload["require_code_owner_reviews"] != true {
		t.Errorf("require_code_owner_reviews = %v, want true", reviewsPayload["require_code_owner_reviews"])
	}

	// Check status checks
	scPayload, ok := payload["required_status_checks"].(map[string]any)
	if !ok {
		t.Fatalf("required_status_checks is not a map, got %T", payload["required_status_checks"])
	}
	if scPayload["strict"] != true {
		t.Errorf("strict = %v, want true", scPayload["strict"])
	}
	contexts, ok := scPayload["contexts"].([]string)
	if !ok {
		t.Fatalf("contexts is not []string, got %T", scPayload["contexts"])
	}
	if len(contexts) != 2 || contexts[0] != "ci/test" || contexts[1] != "ci/lint" {
		t.Errorf("contexts = %v, want [ci/test ci/lint]", contexts)
	}
}

func TestBuildBranchProtectionPayload_NilReviews(t *testing.T) {
	bp := &manifest.BranchProtection{
		Pattern: "main",
	}

	payload := buildBranchProtectionPayload(bp)

	if payload["required_pull_request_reviews"] != nil {
		t.Errorf("expected nil required_pull_request_reviews, got %v", payload["required_pull_request_reviews"])
	}
	if payload["required_status_checks"] != nil {
		t.Errorf("expected nil required_status_checks, got %v", payload["required_status_checks"])
	}
}

func TestUpdateRepoField(t *testing.T) {
	mock := &gh.MockRunner{}
	proc := NewProcessor(mock, nil)

	err := proc.updateRepoField(context.Background(), "myorg/myrepo", "merge_commit_title", "PR_TITLE")
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if len(mock.Called) != 1 {
		t.Fatalf("expected 1 call, got %d", len(mock.Called))
	}
	if got, want := string(mock.CalledStdin[0]), `{"merge_commit_title":"PR_TITLE"}`; got != want {
		t.Errorf("body = %s, want %s", got, want)
	}
}

func TestDerefBool(t *testing.T) {
	tests := []struct {
		name string
		val  *bool
		want bool
	}{
		{"nil returns false", nil, false},
		{"true returns true", new(true), true},
		{"false returns false", new(false), false},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got := derefBool(tt.val)
			if got != tt.want {
				t.Errorf("derefBool() = %v, want %v", got, tt.want)
			}
		})
	}
}

func TestApplyRuleset_Create(t *testing.T) {
	mock := &gh.MockRunner{}
	proc := NewProcessor(mock, nil)

	repo := newTestRepo("myorg", "myrepo")
	repo.Spec.Rulesets = []manifest.Ruleset{
		{
			Name:        "protect-main",
			Enforcement: manifest.Ptr("active"),
			Target:      manifest.Ptr("branch"),
			Conditions: &manifest.RulesetConditions{
				RefName: &manifest.RulesetRefCondition{
					Include: []string{"refs/heads/main"},
				},
			},
			Rules: manifest.RulesetRules{
				NonFastForward: manifest.Ptr(true),
				Deletion:       manifest.Ptr(true),
			},
		},
	}

	changes := []Change{
		{
			Type:     ChangeCreate,
			Resource: "Ruleset[protect-main]",
			Name:     "myorg/myrepo",
			Field:    "ruleset",
			NewValue: "protect-main",
		},
	}

	results := proc.Apply(context.Background(), changes, []*manifest.Repository{repo}, noopProgressReporter{})
	if len(results) != 1 {
		t.Fatalf("expected 1 result, got %d", len(results))
	}
	if results[0].Err != nil {
		t.Fatalf("unexpected error: %v", results[0].Err)
	}

	found := false
	for _, call := range mock.Called {
		joined := strings.Join(call, " ")
		if strings.Contains(joined, "repos/myorg/myrepo/rulesets") &&
			strings.Contains(joined, "POST") {
			found = true
			break
		}
	}
	if !found {
		t.Errorf("expected POST to rulesets endpoint, got calls: %v", mock.Called)
	}
}

func TestApplyRuleset_Update(t *testing.T) {
	getResp := `{"id":42,"name":"protect-main","target":"branch","enforcement":"active","node_id":"X","bypass_actors":[],"rules":[{"type":"deletion"}]}`
	mock := &gh.MockRunner{
		Responses: map[string][]byte{
			"api repos/myorg/myrepo/rulesets/42": []byte(getResp),
		},
	}
	proc := NewProcessor(mock, nil)

	repo := newTestRepo("myorg", "myrepo")
	repo.Spec.Rulesets = []manifest.Ruleset{
		{
			Name:        "protect-main",
			Enforcement: manifest.Ptr("evaluate"),
			Target:      manifest.Ptr("branch"),
			Rules:       manifest.RulesetRules{},
		},
	}

	changes := []Change{
		{
			Type:     ChangeUpdate,
			Resource: "Ruleset[protect-main]",
			Name:     "myorg/myrepo",
			Field:    "enforcement",
			OldValue: "active",
			NewValue: "evaluate",
			ObjectID: 42,
		},
	}

	results := proc.Apply(context.Background(), changes, []*manifest.Repository{repo}, noopProgressReporter{})
	if len(results) != 1 {
		t.Fatalf("expected 1 result, got %d", len(results))
	}
	if results[0].Err != nil {
		t.Fatalf("unexpected error: %v", results[0].Err)
	}

	var body []byte
	for i, call := range mock.Called {
		joined := strings.Join(call, " ")
		if strings.Contains(joined, "repos/myorg/myrepo/rulesets/42") &&
			strings.Contains(joined, "PUT") {
			body = mock.CalledStdin[i]
			break
		}
	}
	if body == nil {
		t.Fatalf("expected PUT to rulesets/42 endpoint, got calls: %v", mock.Called)
	}
	var sent map[string]any
	if err := json.Unmarshal(body, &sent); err != nil {
		t.Fatal(err)
	}
	if sent["enforcement"] != "evaluate" {
		t.Errorf("enforcement = %v, want evaluate", sent["enforcement"])
	}
	if _, ok := sent["node_id"]; ok {
		t.Error("read-only fields from the GET must not be sent")
	}
	if rules, _ := sent["rules"].([]any); len(rules) != 1 {
		t.Errorf("rules = %v, want the current deletion rule kept", sent["rules"])
	}
}

func TestApplyRuleset_UpdateFailsWhenCurrentCannotBeRead(t *testing.T) {
	mock := &gh.MockRunner{
		Errors: map[string]error{
			"api repos/o/r/rulesets/42": fmt.Errorf("%w: boom", gh.ErrNotFound),
		},
	}
	proc := NewProcessor(mock, nil)
	repo := newTestRepo("o", "r")
	repo.Spec.Rulesets = []manifest.Ruleset{{Name: "main", Enforcement: manifest.Ptr("active")}}
	results := proc.Apply(context.Background(), []Change{{Type: ChangeUpdate, Resource: "Ruleset[main]", Name: "o/r", Field: "ruleset", ObjectID: 42}},
		[]*manifest.Repository{repo}, noopProgressReporter{})
	if len(results) != 1 || results[0].Err == nil {
		t.Fatalf("expected the update to fail, got %+v", results)
	}
	for _, call := range mock.Called {
		if strings.Contains(strings.Join(call, " "), "PUT") {
			t.Fatal("must not PUT without the current ruleset")
		}
	}
}

func TestApplyRuleset_Delete(t *testing.T) {
	mock := &gh.MockRunner{}
	proc := NewProcessor(mock, nil)
	repo := newTestRepo("myorg", "myrepo")

	changes := []Change{
		{
			Type:     ChangeDelete,
			Resource: "Ruleset[old-ruleset]",
			Name:     "myorg/myrepo",
			Field:    "ruleset",
			OldValue: 42,
		},
	}

	results := proc.Apply(context.Background(), changes, []*manifest.Repository{repo}, noopProgressReporter{})
	if len(results) != 1 {
		t.Fatalf("expected 1 result, got %d", len(results))
	}
	if results[0].Err != nil {
		t.Fatalf("unexpected error: %v", results[0].Err)
	}

	found := false
	for _, call := range mock.Called {
		joined := strings.Join(call, " ")
		if strings.Contains(joined, "repos/myorg/myrepo/rulesets/42") &&
			strings.Contains(joined, "DELETE") {
			found = true
			break
		}
	}
	if !found {
		t.Errorf("expected DELETE to rulesets/42 endpoint, got calls: %v", mock.Called)
	}
}

func TestBuildRulesetPayload_PullRequestFillsDefaults(t *testing.T) {
	rs := &manifest.Ruleset{
		Name: "protect-main",
		Rules: manifest.RulesetRules{
			PullRequest: &manifest.RulesetPullRequest{
				RequiredApprovingReviewCount: manifest.Ptr(1),
			},
		},
	}

	payload, err := buildRulesetPayload(context.Background(), rs, nil)
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	rules, ok := payload["rules"].([]map[string]any)
	if !ok || len(rules) != 1 || rules[0]["type"] != "pull_request" {
		t.Fatalf("rules = %v, want one pull_request rule", payload["rules"])
	}
	params, ok := rules[0]["parameters"].(map[string]any)
	if !ok {
		t.Fatalf("parameters is not map[string]any, got %T", rules[0]["parameters"])
	}
	want := map[string]any{
		"required_approving_review_count":   1,
		"dismiss_stale_reviews_on_push":     false,
		"require_code_owner_review":         false,
		"require_last_push_approval":        false,
		"required_review_thread_resolution": false,
	}
	if len(params) != len(want) {
		t.Errorf("parameters = %v, want %v", params, want)
	}
	for k, v := range want {
		if params[k] != v {
			t.Errorf("parameters[%q] = %v, want %v", k, params[k], v)
		}
	}
}

func TestBuildRulesetPayload(t *testing.T) {
	rs := &manifest.Ruleset{
		Name:        "protect-main",
		Target:      manifest.Ptr("branch"),
		Enforcement: manifest.Ptr("active"),
		BypassActors: []manifest.RulesetBypassActor{
			{Role: "admin", BypassMode: "always"},
		},
		Conditions: &manifest.RulesetConditions{
			RefName: &manifest.RulesetRefCondition{
				Include: []string{"refs/heads/main"},
			},
		},
		Rules: manifest.RulesetRules{
			PullRequest: &manifest.RulesetPullRequest{
				RequiredApprovingReviewCount: manifest.Ptr(1),
				DismissStaleReviewsOnPush:    manifest.Ptr(true),
			},
			RequiredStatusChecks: &manifest.RulesetStatusChecks{
				StrictRequiredStatusChecksPolicy: manifest.Ptr(true),
				Contexts: []manifest.RulesetStatusCheck{
					{Context: "ci/test"},
				},
			},
			NonFastForward: manifest.Ptr(true),
			Update: &manifest.RulesetUpdate{
				Enabled:             manifest.Ptr(true),
				AllowsFetchAndMerge: manifest.Ptr(true),
			},
			Deletion:           manifest.Ptr(true),
			Creation:           manifest.Ptr(false),
			RequiredSignatures: manifest.Ptr(true),
		},
	}

	// Use a mock resolver that resolves "admin" → 5
	mockRunner := &gh.MockRunner{}
	resolver := manifest.NewResolver(mockRunner).For("test-owner")
	payload, err := buildRulesetPayload(context.Background(), rs, resolver)
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}

	if payload["name"] != "protect-main" {
		t.Errorf("name: got %v, want %q", payload["name"], "protect-main")
	}
	if payload["target"] != "branch" {
		t.Errorf("target: got %v, want %q", payload["target"], "branch")
	}
	if payload["enforcement"] != "active" {
		t.Errorf("enforcement: got %v, want %q", payload["enforcement"], "active")
	}

	rules, ok := payload["rules"].([]map[string]any)
	if !ok {
		t.Fatalf("rules is not []map[string]any, got %T", payload["rules"])
	}

	// Should have: pull_request, required_status_checks, non_fast_forward, update, deletion, required_signatures
	// NOT creation (false)
	ruleTypes := make(map[string]bool)
	for _, r := range rules {
		if typ, ok := r["type"].(string); ok {
			ruleTypes[typ] = true
		}
	}
	for _, expected := range []string{"pull_request", "required_status_checks", "non_fast_forward", "update", "deletion", "required_signatures"} {
		if !ruleTypes[expected] {
			t.Errorf("expected rule type %q not found in payload", expected)
		}
	}
	if ruleTypes["creation"] {
		t.Error("creation rule should not be in payload when set to false")
	}
	for _, rule := range rules {
		if rule["type"] != "update" {
			continue
		}
		params, ok := rule["parameters"].(map[string]any)
		if !ok {
			t.Fatalf("update parameters type = %T, want map[string]any", rule["parameters"])
		}
		if got := params["update_allows_fetch_and_merge"]; got != true {
			t.Errorf("update_allows_fetch_and_merge = %v, want true", got)
		}
	}
}

func TestBuildRulesetPayload_UpdateWithoutParameters(t *testing.T) {
	// Bool-form update must not send update_allows_fetch_and_merge; sending a
	// default false would silently turn off a setting plan never reported.
	tests := []struct {
		name   string
		target *string
	}{
		{"tag", manifest.Ptr(manifest.RulesetTargetTag)},
		{"branch", manifest.Ptr(manifest.RulesetTargetBranch)},
		{"target unset", nil},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			rs := &manifest.Ruleset{
				Name:   "protect",
				Target: tt.target,
				Rules: manifest.RulesetRules{
					Update: &manifest.RulesetUpdate{Enabled: manifest.Ptr(true)},
				},
			}
			payload, err := buildRulesetPayload(context.Background(), rs, nil)
			if err != nil {
				t.Fatalf("buildRulesetPayload: %v", err)
			}
			rules, ok := payload["rules"].([]map[string]any)
			if !ok {
				t.Fatalf("rules is not []map[string]any, got %T", payload["rules"])
			}
			if len(rules) != 1 {
				t.Fatalf("rules length = %d, want 1", len(rules))
			}
			if _, ok := rules[0]["parameters"]; ok {
				t.Fatalf("update rule should not contain parameters: %#v", rules[0])
			}
		})
	}
}

func TestBuildRulesetPayload_WithResolver(t *testing.T) {
	mock := &gh.MockRunner{
		Responses: map[string][]byte{
			"api apps/github-actions": []byte(`{"id":15368}`),
		},
	}
	resolver := manifest.NewResolver(mock).For("test-owner")

	rs := &manifest.Ruleset{
		Name:        "protect-main",
		Target:      manifest.Ptr("branch"),
		Enforcement: manifest.Ptr("active"),
		BypassActors: []manifest.RulesetBypassActor{
			{Role: "admin", BypassMode: "always"},
		},
		Rules: manifest.RulesetRules{
			RequiredStatusChecks: &manifest.RulesetStatusChecks{
				StrictRequiredStatusChecksPolicy: manifest.Ptr(true),
				Contexts: []manifest.RulesetStatusCheck{
					{Context: "ci/test", App: "github-actions"},
				},
			},
		},
	}

	payload, err := buildRulesetPayload(context.Background(), rs, resolver)
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}

	// Verify bypass_actors resolved correctly
	actors, ok := payload["bypass_actors"].([]map[string]any)
	if !ok {
		t.Fatalf("bypass_actors is %T, want []map[string]any", payload["bypass_actors"])
	}
	if len(actors) != 1 {
		t.Fatalf("expected 1 bypass actor, got %d", len(actors))
	}
	if actors[0]["actor_id"] != 5 {
		t.Errorf("actor_id = %v, want 5", actors[0]["actor_id"])
	}
	if actors[0]["actor_type"] != "RepositoryRole" {
		t.Errorf("actor_type = %v, want RepositoryRole", actors[0]["actor_type"])
	}
	if actors[0]["bypass_mode"] != "always" {
		t.Errorf("bypass_mode = %v, want always", actors[0]["bypass_mode"])
	}

	// Verify status checks resolved correctly
	rules, ok := payload["rules"].([]map[string]any)
	if !ok {
		t.Fatalf("rules is %T, want []map[string]any", payload["rules"])
	}

	var scRule map[string]any
	for _, r := range rules {
		if r["type"] == "required_status_checks" {
			scRule = r
			break
		}
	}
	if scRule == nil {
		t.Fatal("required_status_checks rule not found in payload")
	}

	params, ok := scRule["parameters"].(map[string]any)
	if !ok {
		t.Fatalf("parameters is %T, want map[string]any", scRule["parameters"])
	}

	checks, ok := params["required_status_checks"].([]map[string]any)
	if !ok {
		t.Fatalf("required_status_checks is %T, want []map[string]any", params["required_status_checks"])
	}
	if len(checks) != 1 {
		t.Fatalf("expected 1 status check, got %d", len(checks))
	}
	if checks[0]["context"] != "ci/test" {
		t.Errorf("context = %v, want ci/test", checks[0]["context"])
	}
	if checks[0]["integration_id"] != 15368 {
		t.Errorf("integration_id = %v, want 15368", checks[0]["integration_id"])
	}
}

func TestApplyRepoPatch_BatchesSettings(t *testing.T) {
	mock := &gh.MockRunner{}
	proc := NewProcessor(mock, nil)

	repo := newTestRepo("myorg", "myrepo")
	repo.Spec.Features = &manifest.Features{
		Projects:    manifest.Ptr(false),
		Discussions: manifest.Ptr(false),
	}
	repo.Spec.MergeStrategy = &manifest.MergeStrategy{
		AllowMergeCommit:         manifest.Ptr(true),
		AllowSquashMerge:         manifest.Ptr(true),
		AllowRebaseMerge:         manifest.Ptr(false),
		AllowAutoMerge:           manifest.Ptr(true),
		AllowUpdateBranch:        manifest.Ptr(false),
		AutoDeleteHeadBranches:   manifest.Ptr(true),
		SquashMergeCommitTitle:   manifest.Ptr("COMMIT_OR_PR_TITLE"),
		SquashMergeCommitMessage: manifest.Ptr("COMMIT_MESSAGES"),
		MergeCommitTitle:         manifest.Ptr("MERGE_MESSAGE"),
		MergeCommitMessage:       manifest.Ptr("PR_TITLE"),
	}
	hp := "https://example.com"
	repo.Spec.Homepage = &hp

	err := proc.applyRepoPatch(context.Background(), "myorg/myrepo", repo)
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}

	// Should be exactly 1 API call (batched PATCH)
	if len(mock.Called) != 1 {
		t.Fatalf("expected 1 gh call, got %d", len(mock.Called))
	}

	call := strings.Join(mock.Called[0], " ")
	if !strings.Contains(call, "repos/myorg/myrepo") {
		t.Errorf("expected repos endpoint, got: %s", call)
	}
	if !strings.Contains(call, "--method PATCH") {
		t.Errorf("expected PATCH method, got: %s", call)
	}

	// Verify JSON payload
	body := mock.CalledStdin[0]
	if body == nil {
		t.Fatal("expected stdin body, got nil")
	}
	var payload map[string]any
	if err := json.Unmarshal(body, &payload); err != nil {
		t.Fatalf("failed to parse stdin payload: %v", err)
	}

	// Features
	if payload["has_projects"] != false {
		t.Errorf("has_projects = %v, want false", payload["has_projects"])
	}
	if payload["has_discussions"] != false {
		t.Errorf("has_discussions = %v, want false", payload["has_discussions"])
	}

	// Merge strategy
	if payload["allow_merge_commit"] != true {
		t.Errorf("allow_merge_commit = %v, want true", payload["allow_merge_commit"])
	}
	if payload["allow_squash_merge"] != true {
		t.Errorf("allow_squash_merge = %v, want true", payload["allow_squash_merge"])
	}
	if payload["allow_rebase_merge"] != false {
		t.Errorf("allow_rebase_merge = %v, want false", payload["allow_rebase_merge"])
	}
	if payload["allow_auto_merge"] != true {
		t.Errorf("allow_auto_merge = %v, want true", payload["allow_auto_merge"])
	}
	if payload["allow_update_branch"] != false {
		t.Errorf("allow_update_branch = %v, want false", payload["allow_update_branch"])
	}
	if payload["delete_branch_on_merge"] != true {
		t.Errorf("delete_branch_on_merge = %v, want true", payload["delete_branch_on_merge"])
	}
	if payload["squash_merge_commit_title"] != "COMMIT_OR_PR_TITLE" {
		t.Errorf("squash_merge_commit_title = %v, want COMMIT_OR_PR_TITLE", payload["squash_merge_commit_title"])
	}
	if payload["squash_merge_commit_message"] != "COMMIT_MESSAGES" {
		t.Errorf("squash_merge_commit_message = %v, want COMMIT_MESSAGES", payload["squash_merge_commit_message"])
	}
	if payload["merge_commit_title"] != "MERGE_MESSAGE" {
		t.Errorf("merge_commit_title = %v, want MERGE_MESSAGE", payload["merge_commit_title"])
	}
	if payload["merge_commit_message"] != "PR_TITLE" {
		t.Errorf("merge_commit_message = %v, want PR_TITLE", payload["merge_commit_message"])
	}

	// Homepage
	if payload["homepage"] != "https://example.com" {
		t.Errorf("homepage = %v, want https://example.com", payload["homepage"])
	}
}

// The answer to the PATCH of a create is compared with what was sent. What it
// leaves out, or holds as null, is not.
func TestApplyRepoPatch_ChecksTheAnswer(t *testing.T) {
	repo := newTestRepo("myorg", "myrepo")
	repo.Spec.Homepage = manifest.Ptr("")
	repo.Spec.Features = &manifest.Features{Discussions: manifest.Ptr(true), PullRequests: &manifest.PullRequests{
		Creation: manifest.Ptr(manifest.PullRequestCreationCollaboratorsOnly),
	}}
	repo.Spec.MergeStrategy = &manifest.MergeStrategy{AllowAutoMerge: manifest.Ptr(true), SquashMergeCommitTitle: manifest.Ptr("PR_TITLE")}
	const patch = "api repos/myorg/myrepo --method PATCH --header Content-Type: application/json --input -"
	for _, tt := range []struct {
		name, answer string
		want         []string // none for no error
	}{
		{name: "as sent", answer: `{"homepage":"","has_discussions":true,"pull_request_creation_policy":"collaborators_only","allow_auto_merge":true,"squash_merge_commit_title":"PR_TITLE"}`},
		{name: "left out and null", answer: `{"homepage":null,"has_discussions":true}`},
		{name: "not JSON", answer: ``},
		{name: "two not saved", answer: `{"homepage":"","has_discussions":false,"allow_auto_merge":false}`, want: []string{
			"update myorg/myrepo settings: ", "applied allow_auto_merge=true but GitHub reports allow_auto_merge=false",
			"applied has_discussions=true but GitHub reports has_discussions=false",
		}},
	} {
		t.Run(tt.name, func(t *testing.T) {
			mock := &gh.MockRunner{Responses: map[string][]byte{patch: []byte(tt.answer)}}
			err := NewProcessor(mock, nil).applyRepoPatch(context.Background(), "myorg/myrepo", repo)
			if len(mock.Called) != 1 {
				t.Errorf("%d gh calls, want the PATCH only", len(mock.Called))
			}
			if len(tt.want) == 0 && err != nil {
				t.Errorf("unexpected error: %v", err)
			}
			for _, w := range tt.want {
				if err == nil || !strings.Contains(err.Error(), w) {
					t.Errorf("err = %v, want one containing %q", err, w)
				}
			}
		})
	}
}

func TestApplyRepoPatch_Empty(t *testing.T) {
	mock := &gh.MockRunner{}
	proc := NewProcessor(mock, nil)

	repo := newTestRepo("myorg", "myrepo")
	// No features, merge strategy, or homepage set

	err := proc.applyRepoPatch(context.Background(), "myorg/myrepo", repo)
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if len(mock.Called) != 0 {
		t.Errorf("expected 0 gh calls for empty settings, got %d", len(mock.Called))
	}
}

// mergeCommitSettingsKey is the fetch of the companion of a title or message
// that changes alone: the merge settings query.
var mergeCommitSettingsKey = mergeSettingsCmd("myorg", "myrepo")

func TestApplyMergeStrategyBatch(t *testing.T) {
	// squash_merge_commit_title is present but squash_merge_commit_message is not,
	// so the fix fetches the companion message before issuing the PATCH.
	mock := &gh.MockRunner{
		Responses: map[string][]byte{
			mergeCommitSettingsKey: []byte(`{"autoMergeAllowed":false,"allowUpdateBranch":false,"squashMergeCommitTitle":"COMMIT_OR_PR_TITLE","squashMergeCommitMessage":"COMMIT_MESSAGES","mergeCommitTitle":"MERGE_MESSAGE","mergeCommitMessage":"PR_TITLE"}`),
		},
	}
	proc := NewProcessor(mock, nil)

	repo := newTestRepo("myorg", "myrepo")
	changes := []Change{
		{
			Type:     ChangeUpdate,
			Resource: "Repository",
			Name:     "myorg/myrepo",
			Field:    "merge_strategy",
			Details: []Change{
				{Field: "allow_squash_merge", NewValue: true},
				{Field: "squash_merge_commit_title", NewValue: "PR_TITLE"},
				{Field: "auto_delete_head_branches", NewValue: true},
			},
			Children: []Change{
				{Field: "allow_squash_merge", NewValue: true},
				{Field: "squash_merge_commit_title", NewValue: "PR_TITLE"},
				{Field: "auto_delete_head_branches", NewValue: true},
			},
		},
	}

	results := proc.Apply(context.Background(), changes, []*manifest.Repository{repo}, noopProgressReporter{})
	if len(results) != 1 {
		t.Fatalf("expected 1 result, got %d", len(results))
	}
	if results[0].Err != nil {
		t.Fatalf("unexpected error: %v", results[0].Err)
	}

	// Expect 2 calls: 1 fetch for the missing companion + 1 batched PATCH.
	if len(mock.Called) != 2 {
		t.Fatalf("expected 2 gh calls, got %d", len(mock.Called))
	}

	body := mock.CalledStdin[1]
	if body == nil {
		t.Fatal("expected stdin body on PATCH call, got nil")
	}
	var payload map[string]any
	if err := json.Unmarshal(body, &payload); err != nil {
		t.Fatalf("failed to parse stdin payload: %v", err)
	}
	if payload["allow_squash_merge"] != true {
		t.Errorf("allow_squash_merge = %v, want true", payload["allow_squash_merge"])
	}
	if payload["squash_merge_commit_title"] != "PR_TITLE" {
		t.Errorf("squash_merge_commit_title = %v, want PR_TITLE", payload["squash_merge_commit_title"])
	}
	if payload["squash_merge_commit_message"] != "COMMIT_MESSAGES" {
		t.Errorf("squash_merge_commit_message = %v, want COMMIT_MESSAGES (fetched companion)", payload["squash_merge_commit_message"])
	}
	// auto_delete_head_branches should be mapped to delete_branch_on_merge
	if payload["delete_branch_on_merge"] != true {
		t.Errorf("delete_branch_on_merge = %v, want true", payload["delete_branch_on_merge"])
	}
	if _, ok := payload["auto_delete_head_branches"]; ok {
		t.Error("auto_delete_head_branches should be mapped to delete_branch_on_merge, not sent directly")
	}
}

func TestApplyAllSettings_EmptyActions(t *testing.T) {
	// actions: {} should not panic during new repo creation.
	mock := &gh.MockRunner{}
	proc := NewProcessor(mock, nil)

	repo := newTestRepo("myorg", "myrepo")
	repo.Spec.Actions = &manifest.Actions{} // empty — Enabled is nil

	// applyAllSettings is called after createRepo for new repos.
	err := proc.applyAllSettings(context.Background(), repo)
	if err != nil {
		t.Fatalf("unexpected error for empty actions block: %v", err)
	}
}

func TestApplyActionsPermissions_WithSHAPinningRequired(t *testing.T) {
	mock := &gh.MockRunner{}
	proc := NewProcessor(mock, nil)

	err := proc.applyActionsPermissions(context.Background(), "myorg", "myrepo", &manifest.Actions{
		Enabled:            manifest.Ptr(true),
		AllowedActions:     manifest.Ptr("all"),
		SHAPinningRequired: manifest.Ptr(true),
	})
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if len(mock.Called) != 1 {
		t.Fatalf("expected 1 gh call, got %d", len(mock.Called))
	}
	// Verify args use --input - instead of --body
	call := strings.Join(mock.Called[0], " ")
	if !strings.Contains(call, "actions/permissions") {
		t.Errorf("expected actions/permissions endpoint, got: %s", call)
	}
	if !strings.Contains(call, "--input -") {
		t.Errorf("expected --input - flag, got: %s", call)
	}
	// Verify JSON payload sent via stdin
	body := mock.CalledStdin[0]
	if body == nil {
		t.Fatal("expected stdin body, got nil")
	}
	var payload map[string]any
	if err := json.Unmarshal(body, &payload); err != nil {
		t.Fatalf("failed to parse stdin payload: %v", err)
	}
	if payload["enabled"] != true {
		t.Errorf("enabled = %v, want true", payload["enabled"])
	}
	if payload["allowed_actions"] != "all" {
		t.Errorf("allowed_actions = %v, want all", payload["allowed_actions"])
	}
	if payload["sha_pinning_required"] != true {
		t.Errorf("sha_pinning_required = %v, want true", payload["sha_pinning_required"])
	}
}

func TestApplyActionsPermissions_DisabledSendsOnlyEnabled(t *testing.T) {
	// Fields inherited from defaults must not be sent: GitHub returns 409
	// "You can't specify 'allowed_actions' unless enabled is true".
	mock := &gh.MockRunner{}
	proc := NewProcessor(mock, nil)

	err := proc.applyActionsPermissions(context.Background(), "myorg", "myrepo", &manifest.Actions{
		Enabled:            manifest.Ptr(false),
		AllowedActions:     manifest.Ptr("all"),
		SHAPinningRequired: manifest.Ptr(false),
	})
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if len(mock.Called) != 1 {
		t.Fatalf("expected 1 gh call, got %d", len(mock.Called))
	}
	var payload map[string]any
	if err := json.Unmarshal(mock.CalledStdin[0], &payload); err != nil {
		t.Fatalf("failed to parse stdin payload: %v", err)
	}
	want := map[string]any{"enabled": false}
	if !reflect.DeepEqual(payload, want) {
		t.Errorf("payload = %v, want %v", payload, want)
	}
}

func TestApplyAllSettings_ActionsDisabledSkipsSelectedActions(t *testing.T) {
	// A valid GET response keeps a missing guard from failing on JSON parsing
	// instead of on the assertion below.
	mock := &gh.MockRunner{
		Responses: map[string][]byte{
			"api repos/myorg/myrepo/actions/permissions/selected-actions": []byte(`{"github_owned_allowed":false,"verified_allowed":false,"patterns_allowed":[]}`),
		},
	}
	proc := NewProcessor(mock, nil)

	repo := newTestRepo("myorg", "myrepo")
	repo.Spec.Actions = &manifest.Actions{
		Enabled:        manifest.Ptr(false),
		AllowedActions: manifest.Ptr("selected"),
		SelectedActions: &manifest.SelectedActions{
			GithubOwnedAllowed: manifest.Ptr(true),
		},
	}

	if err := proc.applyAllSettings(context.Background(), repo); err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	for _, args := range mock.Called {
		if call := strings.Join(args, " "); strings.Contains(call, "selected-actions") {
			t.Errorf("unexpected selected-actions call while actions disabled: %s", call)
		}
	}
}

func TestApply_DisablingActionsSendsOnlyEnabled(t *testing.T) {
	// Settings inherited from defaults stay in the manifest when Actions is
	// disabled; plan and apply together must send only enabled: false.
	repo := baseDesired()
	repo.Spec.Actions = &manifest.Actions{
		Enabled:            manifest.Ptr(false),
		AllowedActions:     manifest.Ptr("selected"),
		SHAPinningRequired: manifest.Ptr(true),
		SelectedActions: &manifest.SelectedActions{
			GithubOwnedAllowed: manifest.Ptr(true),
		},
	}
	current := baseState()
	current.Actions = CurrentActions{
		Enabled:            true,
		AllowedActions:     "selected",
		SHAPinningRequired: false,
		SelectedActions:    &CurrentSelectedActions{GithubOwnedAllowed: false},
	}

	changes := Diff(context.Background(), repo, current)

	mock := &gh.MockRunner{}
	proc := NewProcessor(mock, nil)
	results := proc.Apply(context.Background(), changes, []*manifest.Repository{repo}, noopProgressReporter{})
	for _, r := range results {
		if r.Err != nil {
			t.Fatalf("unexpected error applying %s: %v", r.Change.Field, r.Err)
		}
	}
	for _, args := range mock.Called {
		if call := strings.Join(args, " "); strings.Contains(call, "selected-actions") {
			t.Errorf("unexpected selected-actions call while actions disabled: %s", call)
		}
	}
	if len(mock.Called) != 1 {
		t.Fatalf("expected 1 gh call, got %d: %v", len(mock.Called), mock.Called)
	}
	wantArgs := []string{"api", "repos/org/repo/actions/permissions", "--method", "PUT", "--header", "Content-Type: application/json", "--input", "-"}
	if !reflect.DeepEqual(mock.Called[0], wantArgs) {
		t.Errorf("args = %v, want %v", mock.Called[0], wantArgs)
	}
	var payload map[string]any
	if err := json.Unmarshal(mock.CalledStdin[0], &payload); err != nil {
		t.Fatalf("failed to parse stdin payload: %v", err)
	}
	want := map[string]any{"enabled": false}
	if !reflect.DeepEqual(payload, want) {
		t.Errorf("payload = %v, want %v", payload, want)
	}
}

func TestApplyActionsWorkflow(t *testing.T) {
	mock := &gh.MockRunner{}
	proc := NewProcessor(mock, nil)

	err := proc.applyActionsWorkflow(context.Background(), "myorg", "myrepo", &manifest.Actions{
		WorkflowPermissions:    manifest.Ptr("read"),
		CanApprovePullRequests: manifest.Ptr(false),
	})
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if len(mock.Called) != 1 {
		t.Fatalf("expected 1 gh call, got %d", len(mock.Called))
	}
	call := strings.Join(mock.Called[0], " ")
	if !strings.Contains(call, "actions/permissions/workflow") {
		t.Errorf("expected workflow endpoint, got: %s", call)
	}
}

func TestApplyActionsSelectedActions(t *testing.T) {
	const endpoint = "api repos/myorg/myrepo/actions/permissions/selected-actions"
	put := func(t *testing.T, mock *gh.MockRunner) map[string]any {
		t.Helper()
		for i, call := range mock.Called {
			if strings.Contains(strings.Join(call, " "), "--method PUT") {
				var body map[string]any
				if err := json.Unmarshal(mock.CalledStdin[i], &body); err != nil {
					t.Fatal(err)
				}
				return body
			}
		}
		t.Fatalf("no PUT, calls: %v", mock.Called)
		return nil
	}

	t.Run("keeps what the manifest leaves out", func(t *testing.T) {
		mock := &gh.MockRunner{Responses: map[string][]byte{
			endpoint: []byte(`{"github_owned_allowed":false,"verified_allowed":true,"patterns_allowed":["octo/*"]}`),
		}}
		proc := NewProcessor(mock, nil)
		err := proc.applyActionsSelectedActions(context.Background(), "myorg", "myrepo", &manifest.Actions{
			SelectedActions: &manifest.SelectedActions{GithubOwnedAllowed: manifest.Ptr(true)},
		})
		if err != nil {
			t.Fatal(err)
		}
		body := put(t, mock)
		if body["github_owned_allowed"] != true || body["verified_allowed"] != true {
			t.Errorf("body = %v", body)
		}
		if patterns, _ := body["patterns_allowed"].([]any); len(patterns) != 1 {
			t.Errorf("patterns_allowed = %v, want the current patterns kept", body["patterns_allowed"])
		}
	})

	t.Run("409 means nothing to keep", func(t *testing.T) {
		mock := &gh.MockRunner{Errors: map[string]error{endpoint: fmt.Errorf("%w: Conflict", gh.ErrConflict)}}
		proc := NewProcessor(mock, nil)
		err := proc.applyActionsSelectedActions(context.Background(), "myorg", "myrepo", &manifest.Actions{
			SelectedActions: &manifest.SelectedActions{PatternsAllowed: []string{"actions/*"}},
		})
		if err != nil {
			t.Fatal(err)
		}
		if body := put(t, mock); len(body) != 1 {
			t.Errorf("body = %v, want only patterns_allowed", body)
		}
	})

	t.Run("other GET errors fail without a PUT", func(t *testing.T) {
		mock := &gh.MockRunner{Errors: map[string]error{endpoint: fmt.Errorf("%w: no", gh.ErrForbidden)}}
		proc := NewProcessor(mock, nil)
		err := proc.applyActionsSelectedActions(context.Background(), "myorg", "myrepo", &manifest.Actions{
			SelectedActions: &manifest.SelectedActions{PatternsAllowed: []string{"actions/*"}},
		})
		if err == nil {
			t.Fatal("expected an error")
		}
		for _, call := range mock.Called {
			if strings.Contains(strings.Join(call, " "), "PUT") {
				t.Fatal("must not PUT")
			}
		}
	})
}

func TestApplyActionsSelectedActions_NilSelectedActions(t *testing.T) {
	mock := &gh.MockRunner{}
	proc := NewProcessor(mock, nil)

	err := proc.applyActionsSelectedActions(context.Background(), "myorg", "myrepo", &manifest.Actions{})
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if len(mock.Called) != 0 {
		t.Errorf("expected no calls for nil SelectedActions, got %d", len(mock.Called))
	}
}

func TestApplyActionsForkPR(t *testing.T) {
	mock := &gh.MockRunner{}
	proc := NewProcessor(mock, nil)

	err := proc.applyActionsForkPR(context.Background(), "myorg", "myrepo", &manifest.Actions{
		ForkPRApproval: manifest.Ptr("first_time_contributors"),
	}, nil)
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if len(mock.Called) != 1 {
		t.Fatalf("expected 1 gh call, got %d", len(mock.Called))
	}
	call := strings.Join(mock.Called[0], " ")
	if !strings.Contains(call, "fork-pr-contributor-approval") {
		t.Errorf("expected fork-pr endpoint, got: %s", call)
	}
}

func TestApplyActionsForkPR_Nil(t *testing.T) {
	mock := &gh.MockRunner{}
	proc := NewProcessor(mock, nil)

	err := proc.applyActionsForkPR(context.Background(), "myorg", "myrepo", &manifest.Actions{}, nil)
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if len(mock.Called) != 0 {
		t.Errorf("expected no calls for nil ForkPRApproval, got %d", len(mock.Called))
	}
}

func TestApplyActionsForkPR_RejectsPrivateRepo(t *testing.T) {
	mock := &gh.MockRunner{}
	proc := NewProcessor(mock, nil)

	err := proc.applyActionsForkPR(context.Background(), "myorg", "myrepo", &manifest.Actions{
		ForkPRApproval: manifest.Ptr("first_time_contributors"),
	}, manifest.Ptr(manifest.VisibilityPrivate))
	if err == nil {
		t.Fatal("expected error for private repo ForkPRApproval")
	}
	if !strings.Contains(err.Error(), "fork_pr_approval") || !strings.Contains(err.Error(), "private") {
		t.Errorf("expected fork_pr_approval/private error, got: %v", err)
	}
	if len(mock.Called) != 0 {
		t.Errorf("expected no calls for private repo ForkPRApproval, got %d", len(mock.Called))
	}
}

func TestApplyActions_RoutesCorrectly(t *testing.T) {
	tests := []struct {
		name     string
		field    string
		wantCall string
	}{
		{"enabled", "enabled", "actions/permissions"},
		{"allowed_actions", "allowed_actions", "actions/permissions"},
		{"workflow_permissions", "workflow_permissions", "actions/permissions/workflow"},
		{"can_approve_pull_requests", "can_approve_pull_requests", "actions/permissions/workflow"},
		{"fork_pr_approval", "fork_pr_approval", "fork-pr-contributor-approval"},
		{"selected_actions", "selected_actions.github_owned_allowed", "actions/permissions/selected-actions"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			mock := &gh.MockRunner{}
			proc := NewProcessor(mock, nil)

			repo := newTestRepo("myorg", "myrepo")
			repo.Spec.Actions = &manifest.Actions{
				Enabled:             manifest.Ptr(true),
				AllowedActions:      manifest.Ptr("selected"),
				WorkflowPermissions: manifest.Ptr("read"),
				ForkPRApproval:      manifest.Ptr("first_time_contributors"),
				SelectedActions: &manifest.SelectedActions{
					GithubOwnedAllowed: manifest.Ptr(true),
				},
			}

			c := Change{Type: ChangeUpdate, Field: tt.field, Resource: manifest.ResourceActions}
			_ = proc.applyActions(context.Background(), c, repo)

			if len(mock.Called) == 0 {
				t.Fatal("expected at least 1 gh call")
			}
			call := strings.Join(mock.Called[0], " ")
			if !strings.Contains(call, tt.wantCall) {
				t.Errorf("field %q: expected call containing %q, got: %s", tt.field, tt.wantCall, call)
			}
		})
	}
}

func TestApplyMilestone_Create(t *testing.T) {
	mock := &gh.MockRunner{}
	proc := NewProcessor(mock, nil)

	repo := newTestRepo("myorg", "myrepo")
	repo.Spec.Milestones = []manifest.Milestone{
		{Title: "v1.0", Description: manifest.Ptr("First release"), State: manifest.Ptr("open"), DueOn: manifest.Ptr("2026-06-01")},
	}

	changes := []Change{
		{
			Type:     ChangeCreate,
			Resource: manifest.ResourceMilestone,
			Name:     "myorg/myrepo",
			Field:    "v1.0",
		},
	}

	results := proc.Apply(context.Background(), changes, []*manifest.Repository{repo}, noopProgressReporter{})
	if len(results) != 1 {
		t.Fatalf("expected 1 result, got %d", len(results))
	}
	if results[0].Err != nil {
		t.Fatalf("unexpected error: %v", results[0].Err)
	}
	if len(mock.Called) != 1 {
		t.Fatalf("expected 1 call, got %d", len(mock.Called))
	}

	call := strings.Join(mock.Called[0], " ")
	if !strings.Contains(call, "repos/myorg/myrepo/milestones") {
		t.Errorf("expected milestones endpoint, got: %s", call)
	}
	if !strings.Contains(call, "--method POST") {
		t.Errorf("expected POST method, got: %s", call)
	}

	body := mock.CalledStdin[0]
	if body == nil {
		t.Fatal("expected stdin body, got nil")
	}
	var payload map[string]any
	if err := json.Unmarshal(body, &payload); err != nil {
		t.Fatalf("failed to parse payload: %v", err)
	}
	if payload["title"] != "v1.0" {
		t.Errorf("title = %v, want v1.0", payload["title"])
	}
	if payload["state"] != "open" {
		t.Errorf("state = %v, want open", payload["state"])
	}
	if payload["due_on"] != "2026-06-01T00:00:00Z" {
		t.Errorf("due_on = %v, want 2026-06-01T00:00:00Z", payload["due_on"])
	}
}

func TestApplyMilestone_Update(t *testing.T) {
	mock := &gh.MockRunner{
		Responses: map[string][]byte{
			"api repos/myorg/myrepo/milestones?state=all&per_page=100 --paginate": []byte(`[{"number":3,"title":"v1.0"}]`),
		},
	}
	proc := NewProcessor(mock, nil)

	repo := newTestRepo("myorg", "myrepo")
	repo.Spec.Milestones = []manifest.Milestone{
		{Title: "v1.0", State: manifest.Ptr("closed")},
	}

	changes := []Change{
		{
			Type:     ChangeUpdate,
			Resource: manifest.ResourceMilestone,
			Name:     "myorg/myrepo",
			Field:    "v1.0",
		},
	}

	results := proc.Apply(context.Background(), changes, []*manifest.Repository{repo}, noopProgressReporter{})
	if results[0].Err != nil {
		t.Fatalf("unexpected error: %v", results[0].Err)
	}

	// First call is the findMilestoneNumber lookup, second is the PATCH
	if len(mock.Called) != 2 {
		t.Fatalf("expected 2 calls, got %d", len(mock.Called))
	}

	patchCall := strings.Join(mock.Called[1], " ")
	if !strings.Contains(patchCall, "repos/myorg/myrepo/milestones/3") {
		t.Errorf("expected PATCH to milestone 3, got: %s", patchCall)
	}
	if !strings.Contains(patchCall, "--method PATCH") {
		t.Errorf("expected PATCH method, got: %s", patchCall)
	}
}

func TestApplyMilestone_NotFoundInDesired(t *testing.T) {
	mock := &gh.MockRunner{}
	proc := NewProcessor(mock, nil)

	repo := newTestRepo("myorg", "myrepo")
	// No milestones in spec

	changes := []Change{
		{
			Type:     ChangeCreate,
			Resource: manifest.ResourceMilestone,
			Name:     "myorg/myrepo",
			Field:    "v1.0",
		},
	}

	results := proc.Apply(context.Background(), changes, []*manifest.Repository{repo}, noopProgressReporter{})
	if results[0].Err == nil {
		t.Fatal("expected error for missing milestone in desired state")
	}
	if !strings.Contains(results[0].Err.Error(), "not found in desired state") {
		t.Errorf("unexpected error message: %v", results[0].Err)
	}
}

func TestFindMilestoneNumber(t *testing.T) {
	t.Run("found", func(t *testing.T) {
		mock := &gh.MockRunner{
			Responses: map[string][]byte{
				"api repos/myorg/myrepo/milestones?state=all&per_page=100 --paginate": []byte(`[{"number":1,"title":"v0.9"},{"number":5,"title":"v1.0"}]`),
			},
		}
		proc := NewProcessor(mock, nil)
		num, err := proc.findMilestoneNumber(context.Background(), "myorg", "myrepo", "v1.0")
		if err != nil {
			t.Fatalf("unexpected error: %v", err)
		}
		if num != 5 {
			t.Errorf("expected 5, got %d", num)
		}
	})

	t.Run("not found", func(t *testing.T) {
		mock := &gh.MockRunner{
			Responses: map[string][]byte{
				"api repos/myorg/myrepo/milestones?state=all&per_page=100 --paginate": []byte(`[{"number":1,"title":"v0.9"}]`),
			},
		}
		proc := NewProcessor(mock, nil)
		_, err := proc.findMilestoneNumber(context.Background(), "myorg", "myrepo", "v1.0")
		if err == nil {
			t.Fatal("expected error for not found milestone")
		}
	})
}

func TestApplyLabel_UpdateWithChildren(t *testing.T) {
	mock := &gh.MockRunner{}
	proc := NewProcessor(mock, nil)

	repo := newTestRepo("myorg", "myrepo")
	repo.Spec.Labels = []manifest.Label{
		{Name: "enhancement", Color: "eeeeee", Description: manifest.Ptr("New feature")},
	}

	// Label update produces a Change with Children (one per changed field).
	// The apply logic must NOT expand children individually — it should apply
	// the parent change as a single "label edit" call.
	changes := []Change{
		{
			Type:     ChangeUpdate,
			Resource: manifest.ResourceLabel,
			Name:     "myorg/myrepo",
			Field:    "enhancement",
			Details: []Change{
				{Type: ChangeUpdate, Field: "color", OldValue: "a2eeef", NewValue: "eeeeee"},
			},
		},
	}

	results := proc.Apply(context.Background(), changes, []*manifest.Repository{repo}, noopProgressReporter{})
	if results[0].Err != nil {
		t.Fatalf("unexpected error: %v", results[0].Err)
	}
	if len(mock.Called) != 1 {
		t.Fatalf("expected 1 call, got %d", len(mock.Called))
	}
	call := strings.Join(mock.Called[0], " ")
	if !strings.Contains(call, "api repos/myorg/myrepo/labels/enhancement --method PATCH") {
		t.Errorf("expected a PATCH to the enhancement label, got: %s", call)
	}
}

func TestApplyMergeStrategyBatch_Verification(t *testing.T) {
	const patchKey = "api repos/myorg/myrepo --method PATCH --header Content-Type: application/json --input -"

	tests := []struct {
		name      string
		children  []Change
		response  string
		wantErrs  []string
		wantNoErr bool
	}{
		{
			name:     "silently ignored bool",
			children: []Change{{Field: "allow_auto_merge", NewValue: true}},
			response: `{"allow_auto_merge":false}`,
			wantErrs: []string{"allow_auto_merge=true but GitHub reports allow_auto_merge=false"},
		},
		{
			name:     "silently ignored when setting false",
			children: []Change{{Field: "allow_auto_merge", NewValue: false}},
			response: `{"allow_auto_merge":true}`,
			wantErrs: []string{"allow_auto_merge=false but GitHub reports allow_auto_merge=true"},
		},
		{
			name:     "uses API field name",
			children: []Change{{Field: "auto_delete_head_branches", NewValue: true}},
			response: `{"delete_branch_on_merge":false}`,
			wantErrs: []string{"delete_branch_on_merge=true but GitHub reports delete_branch_on_merge=false"},
		},
		{
			name: "reports every mismatch including strings",
			children: []Change{
				{Field: "allow_auto_merge", NewValue: true},
				{Field: "squash_merge_commit_title", NewValue: "PR_TITLE"},
				{Field: "squash_merge_commit_message", NewValue: "PR_BODY"},
			},
			response: `{"allow_auto_merge":false,"squash_merge_commit_title":"COMMIT_OR_PR_TITLE","squash_merge_commit_message":"COMMIT_MESSAGES"}`,
			wantErrs: []string{"allow_auto_merge=true", "squash_merge_commit_title=PR_TITLE", "squash_merge_commit_message=PR_BODY"},
		},
		{
			name: "applied as sent",
			children: []Change{
				{Field: "allow_auto_merge", NewValue: true},
				{Field: "squash_merge_commit_title", NewValue: "PR_TITLE"},
				{Field: "squash_merge_commit_message", NewValue: "PR_BODY"},
			},
			response:  `{"allow_auto_merge":true,"squash_merge_commit_title":"PR_TITLE","squash_merge_commit_message":"PR_BODY"}`,
			wantNoErr: true,
		},
		{
			name:      "unparsable response is skipped",
			children:  []Change{{Field: "allow_auto_merge", NewValue: true}},
			response:  ``,
			wantNoErr: true,
		},
		{
			name:      "field absent from response is skipped",
			children:  []Change{{Field: "allow_auto_merge", NewValue: true}},
			response:  `{}`,
			wantNoErr: true,
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			mock := &gh.MockRunner{
				Responses: map[string][]byte{patchKey: []byte(tt.response)},
			}
			proc := NewProcessor(mock, nil)

			changes := []Change{
				{
					Type:     ChangeUpdate,
					Resource: "Repository",
					Name:     "myorg/myrepo",
					Field:    "merge_strategy",
					Children: tt.children,
				},
			}

			repo := newTestRepo("myorg", "myrepo")
			results := proc.Apply(context.Background(), changes, []*manifest.Repository{repo}, noopProgressReporter{})
			if len(results) != 1 {
				t.Fatalf("expected 1 result, got %d", len(results))
			}
			if len(mock.Called) != 1 {
				t.Errorf("expected 1 gh call (PATCH only), got %d", len(mock.Called))
			}
			if tt.wantNoErr {
				if results[0].Err != nil {
					t.Fatalf("unexpected error: %v", results[0].Err)
				}
				return
			}
			if results[0].Err == nil {
				t.Fatal("expected error for silently ignored setting, got nil")
			}
			for _, want := range tt.wantErrs {
				if !strings.Contains(results[0].Err.Error(), want) {
					t.Errorf("error = %q, want it to contain %q", results[0].Err, want)
				}
			}
		})
	}
}

func TestApplyMergeStrategyBatch_PairedSquashFields(t *testing.T) {
	// When only squash_merge_commit_message changes, GitHub requires the
	// companion squash_merge_commit_title to be sent in the same PATCH.
	// The batch function must fetch the current title and include it.
	mock := &gh.MockRunner{
		Responses: map[string][]byte{
			mergeCommitSettingsKey: []byte(`{"autoMergeAllowed":false,"allowUpdateBranch":false,"squashMergeCommitTitle":"PR_TITLE","squashMergeCommitMessage":"COMMIT_MESSAGES","mergeCommitTitle":"MERGE_MESSAGE","mergeCommitMessage":"PR_TITLE"}`),
		},
	}
	proc := NewProcessor(mock, nil)

	repo := newTestRepo("myorg", "myrepo")
	changes := []Change{
		{
			Type:     ChangeUpdate,
			Resource: "Repository",
			Name:     "myorg/myrepo",
			Field:    "merge_strategy",
			Children: []Change{
				{Field: "squash_merge_commit_message", NewValue: "PR_BODY"},
			},
		},
	}

	results := proc.Apply(context.Background(), changes, []*manifest.Repository{repo}, noopProgressReporter{})
	if len(results) != 1 {
		t.Fatalf("expected 1 result, got %d", len(results))
	}
	if results[0].Err != nil {
		t.Fatalf("unexpected error: %v", results[0].Err)
	}

	// Expect: 1 gh api fetch for the companion title + 1 PATCH
	if len(mock.Called) != 2 {
		t.Fatalf("expected 2 gh calls (fetch companion + PATCH), got %d: %v", len(mock.Called), mock.Called)
	}

	// First call fetches the missing companion.
	if fetchCall := strings.Join(mock.Called[0], " "); fetchCall != mergeCommitSettingsKey {
		t.Errorf("expected merge commit settings fetch, got: %s", fetchCall)
	}

	// Second call is the PATCH; its payload must include both fields.
	body := mock.CalledStdin[1]
	if body == nil {
		t.Fatal("expected stdin body on PATCH call, got nil")
	}
	var payload map[string]any
	if err := json.Unmarshal(body, &payload); err != nil {
		t.Fatalf("failed to parse PATCH payload: %v", err)
	}
	if payload["squash_merge_commit_message"] != "PR_BODY" {
		t.Errorf("squash_merge_commit_message = %v, want PR_BODY", payload["squash_merge_commit_message"])
	}
	if payload["squash_merge_commit_title"] != "PR_TITLE" {
		t.Errorf("squash_merge_commit_title = %v, want PR_TITLE (fetched companion)", payload["squash_merge_commit_title"])
	}
}

func TestApplyMergeStrategyBatch_PairedMergeFields(t *testing.T) {
	// When only merge_commit_title changes, the companion merge_commit_message
	// must be fetched and sent together.
	mock := &gh.MockRunner{
		Responses: map[string][]byte{
			mergeCommitSettingsKey: []byte(`{"autoMergeAllowed":false,"allowUpdateBranch":false,"squashMergeCommitTitle":"COMMIT_OR_PR_TITLE","squashMergeCommitMessage":"COMMIT_MESSAGES","mergeCommitTitle":"MERGE_MESSAGE","mergeCommitMessage":"PR_BODY"}`),
		},
	}
	proc := NewProcessor(mock, nil)

	repo := newTestRepo("myorg", "myrepo")
	changes := []Change{
		{
			Type:     ChangeUpdate,
			Resource: "Repository",
			Name:     "myorg/myrepo",
			Field:    "merge_strategy",
			Children: []Change{
				{Field: "merge_commit_title", NewValue: "PR_TITLE"},
			},
		},
	}

	results := proc.Apply(context.Background(), changes, []*manifest.Repository{repo}, noopProgressReporter{})
	if results[0].Err != nil {
		t.Fatalf("unexpected error: %v", results[0].Err)
	}

	// First call fetches merge_commit_message, second is the PATCH.
	if len(mock.Called) != 2 {
		t.Fatalf("expected 2 gh calls, got %d: %v", len(mock.Called), mock.Called)
	}

	body := mock.CalledStdin[1]
	if body == nil {
		t.Fatal("expected stdin body on PATCH call, got nil")
	}
	var payload map[string]any
	if err := json.Unmarshal(body, &payload); err != nil {
		t.Fatalf("failed to parse PATCH payload: %v", err)
	}
	if payload["merge_commit_title"] != "PR_TITLE" {
		t.Errorf("merge_commit_title = %v, want PR_TITLE", payload["merge_commit_title"])
	}
	if payload["merge_commit_message"] != "PR_BODY" {
		t.Errorf("merge_commit_message = %v, want PR_BODY (fetched companion)", payload["merge_commit_message"])
	}
}

func TestApplyMergeStrategyBatch_BothFieldsPresent_NoExtraFetch(t *testing.T) {
	// When both fields of a pair are present in the diff, no extra fetch is needed.
	mock := &gh.MockRunner{}
	proc := NewProcessor(mock, nil)

	repo := newTestRepo("myorg", "myrepo")
	changes := []Change{
		{
			Type:     ChangeUpdate,
			Resource: "Repository",
			Name:     "myorg/myrepo",
			Field:    "merge_strategy",
			Children: []Change{
				{Field: "squash_merge_commit_title", NewValue: "PR_TITLE"},
				{Field: "squash_merge_commit_message", NewValue: "PR_BODY"},
			},
		},
	}

	results := proc.Apply(context.Background(), changes, []*manifest.Repository{repo}, noopProgressReporter{})
	if results[0].Err != nil {
		t.Fatalf("unexpected error: %v", results[0].Err)
	}

	// Only the PATCH — no extra fetch.
	if len(mock.Called) != 1 {
		t.Fatalf("expected 1 gh call (no extra fetch), got %d: %v", len(mock.Called), mock.Called)
	}
	body := mock.CalledStdin[0]
	var payload map[string]any
	if err := json.Unmarshal(body, &payload); err != nil {
		t.Fatalf("failed to parse payload: %v", err)
	}
	if payload["squash_merge_commit_title"] != "PR_TITLE" {
		t.Errorf("squash_merge_commit_title = %v, want PR_TITLE", payload["squash_merge_commit_title"])
	}
	if payload["squash_merge_commit_message"] != "PR_BODY" {
		t.Errorf("squash_merge_commit_message = %v, want PR_BODY", payload["squash_merge_commit_message"])
	}
}

func TestApplyMilestone_UpdateWithChildren(t *testing.T) {
	mock := &gh.MockRunner{
		Responses: map[string][]byte{
			"api repos/myorg/myrepo/milestones?state=all&per_page=100 --paginate": []byte(`[{"number":1,"title":"v1.0"}]`),
		},
	}
	proc := NewProcessor(mock, nil)

	repo := newTestRepo("myorg", "myrepo")
	repo.Spec.Milestones = []manifest.Milestone{
		{Title: "v1.0", State: manifest.Ptr("open"), DueOn: manifest.Ptr("2026-06-01")},
	}

	changes := []Change{
		{
			Type:     ChangeUpdate,
			Resource: manifest.ResourceMilestone,
			Name:     "myorg/myrepo",
			Field:    "v1.0",
			Details: []Change{
				{Type: ChangeUpdate, Field: "due_on", OldValue: "2026-05-31", NewValue: "2026-06-01"},
			},
		},
	}

	results := proc.Apply(context.Background(), changes, []*manifest.Repository{repo}, noopProgressReporter{})
	if results[0].Err != nil {
		t.Fatalf("unexpected error: %v", results[0].Err)
	}
	// First call: findMilestoneNumber, second call: PATCH
	if len(mock.Called) != 2 {
		t.Fatalf("expected 2 calls, got %d", len(mock.Called))
	}
	patchCall := strings.Join(mock.Called[1], " ")
	if !strings.Contains(patchCall, "milestones/1") {
		t.Errorf("expected PATCH to milestone 1, got: %s", patchCall)
	}
}

func TestApplyMergeStrategyBatch_BothPairsIncomplete_SingleFetch(t *testing.T) {
	// Both pairs are missing a companion; the repository must be fetched only
	// once and both companions filled from that single response.
	mock := &gh.MockRunner{
		Responses: map[string][]byte{
			mergeCommitSettingsKey: []byte(`{"autoMergeAllowed":false,"allowUpdateBranch":false,"squashMergeCommitTitle":"PR_TITLE","squashMergeCommitMessage":"COMMIT_MESSAGES","mergeCommitTitle":"MERGE_MESSAGE","mergeCommitMessage":"PR_TITLE"}`),
		},
	}
	proc := NewProcessor(mock, nil)

	repo := newTestRepo("myorg", "myrepo")
	changes := []Change{
		{
			Type:     ChangeUpdate,
			Resource: "Repository",
			Name:     "myorg/myrepo",
			Field:    "merge_strategy",
			Children: []Change{
				{Field: "squash_merge_commit_message", NewValue: "PR_BODY"},
				{Field: "merge_commit_title", NewValue: "PR_TITLE"},
			},
		},
	}

	results := proc.Apply(context.Background(), changes, []*manifest.Repository{repo}, noopProgressReporter{})
	if results[0].Err != nil {
		t.Fatalf("unexpected error: %v", results[0].Err)
	}
	if len(mock.Called) != 2 {
		t.Fatalf("expected 2 gh calls (single fetch + PATCH), got %d: %v", len(mock.Called), mock.Called)
	}

	var payload map[string]any
	if err := json.Unmarshal(mock.CalledStdin[1], &payload); err != nil {
		t.Fatalf("failed to parse PATCH payload: %v", err)
	}
	want := map[string]any{
		"squash_merge_commit_title":   "PR_TITLE",
		"squash_merge_commit_message": "PR_BODY",
		"merge_commit_title":          "PR_TITLE",
		"merge_commit_message":        "PR_TITLE",
	}
	for k, v := range want {
		if payload[k] != v {
			t.Errorf("%s = %v, want %v", k, payload[k], v)
		}
	}
}

func TestApplyMergeStrategyBatch_UnreadableCompanionFails(t *testing.T) {
	// A companion GitHub does not return is not guessed and not left out:
	// the change fails before the PATCH, saying what could not be read.
	for _, resp := range []string{
		`{"autoMergeAllowed":false,"allowUpdateBranch":false,"squashMergeCommitTitle":null,"squashMergeCommitMessage":"COMMIT_MESSAGES","mergeCommitTitle":"MERGE_MESSAGE","mergeCommitMessage":"PR_TITLE"}`,
		`{"autoMergeAllowed":false,"allowUpdateBranch":false,"squashMergeCommitTitle":"","squashMergeCommitMessage":"COMMIT_MESSAGES","mergeCommitTitle":"MERGE_MESSAGE","mergeCommitMessage":"PR_TITLE"}`,
		`{}`,
		`null`,
	} {
		t.Run(resp, func(t *testing.T) {
			mock := &gh.MockRunner{
				Responses: map[string][]byte{mergeCommitSettingsKey: []byte(resp)},
			}
			proc := NewProcessor(mock, nil)

			repo := newTestRepo("myorg", "myrepo")
			changes := []Change{
				{
					Type:     ChangeUpdate,
					Resource: "Repository",
					Name:     "myorg/myrepo",
					Field:    "merge_strategy",
					Children: []Change{
						{Field: "squash_merge_commit_message", NewValue: "PR_BODY"},
					},
				},
			}

			results := proc.Apply(context.Background(), changes, []*manifest.Repository{repo}, noopProgressReporter{})
			if err := results[0].Err; err == nil || !strings.Contains(err.Error(), "GitHub did not return") || !strings.Contains(err.Error(), "squash_merge_commit_title") {
				t.Fatalf("err = %v, want one that says squash_merge_commit_title was not returned", err)
			}
			if len(mock.Called) != 1 {
				t.Errorf("expected no PATCH after the companion could not be read, got %d calls: %v", len(mock.Called), mock.Called)
			}
		})
	}
}

func TestApplyMergeStrategyBatch_CompanionFetchError(t *testing.T) {
	mock := &gh.MockRunner{
		Errors: map[string]error{mergeCommitSettingsKey: fmt.Errorf("boom")},
	}
	proc := NewProcessor(mock, nil)

	repo := newTestRepo("myorg", "myrepo")
	changes := []Change{
		{
			Type:     ChangeUpdate,
			Resource: "Repository",
			Name:     "myorg/myrepo",
			Field:    "merge_strategy",
			Children: []Change{
				{Field: "merge_commit_title", NewValue: "PR_TITLE"},
			},
		},
	}

	results := proc.Apply(context.Background(), changes, []*manifest.Repository{repo}, noopProgressReporter{})
	if results[0].Err == nil {
		t.Fatal("expected error when companion fetch fails, got nil")
	}
	if len(mock.Called) != 1 {
		t.Errorf("expected no PATCH after failed fetch, got %d calls: %v", len(mock.Called), mock.Called)
	}
}

func TestApplyMergeStrategyBatch_CompanionVerified(t *testing.T) {
	// The fetched companion is part of the PATCH payload and is therefore
	// verified against the response. A response that echoes the stored value
	// must not be reported as a mismatch.
	const patchKey = "api repos/myorg/myrepo --method PATCH --header Content-Type: application/json --input -"
	mock := &gh.MockRunner{
		Responses: map[string][]byte{
			mergeCommitSettingsKey: []byte(`{"autoMergeAllowed":false,"allowUpdateBranch":false,"squashMergeCommitTitle":"PR_TITLE","squashMergeCommitMessage":"COMMIT_MESSAGES","mergeCommitTitle":"MERGE_MESSAGE","mergeCommitMessage":"PR_TITLE"}`),
			patchKey:               []byte(`{"squash_merge_commit_title":"PR_TITLE","squash_merge_commit_message":"PR_BODY"}`),
		},
	}
	proc := NewProcessor(mock, nil)

	repo := newTestRepo("myorg", "myrepo")
	changes := []Change{
		{
			Type:     ChangeUpdate,
			Resource: "Repository",
			Name:     "myorg/myrepo",
			Field:    "merge_strategy",
			Children: []Change{
				{Field: "squash_merge_commit_message", NewValue: "PR_BODY"},
			},
		},
	}

	results := proc.Apply(context.Background(), changes, []*manifest.Repository{repo}, noopProgressReporter{})
	if results[0].Err != nil {
		t.Fatalf("unexpected error: %v", results[0].Err)
	}
}

func TestWrapError_ForbiddenKeepsAPIMessage(t *testing.T) {
	apiErr := fmt.Errorf("%w: %w", gh.ErrForbidden, &gh.ExitError{
		APIError: &gh.APIError{Status: 403, Message: "Upgrade to GitHub Pro or make this repository public to enable this feature."},
	})
	err := wrapError(apiErr, "o/r", "ruleset:main")
	if !strings.Contains(err.Error(), "check token scopes") {
		t.Errorf("error = %q, want the token scope hint", err)
	}
	if !strings.Contains(err.Error(), "Upgrade to GitHub Pro") {
		t.Errorf("error = %q, want GitHub's message", err)
	}
}

func TestApplyBranchProtection_UsesCurrentEvenWhenPlannedAsCreate(t *testing.T) {
	// Plan can miss a protected branch; apply reads the protection itself
	// and keeps what the manifest leaves out.
	mock := &gh.MockRunner{Responses: map[string][]byte{
		"api repos/o/r/branches/main/protection": []byte(`{"enforce_admins":{"enabled":true},"required_status_checks":{"strict":true,"checks":[{"context":"ci","app_id":null}]}}`),
	}}
	proc := NewProcessor(mock, nil)
	repo := newTestRepo("o", "r")
	repo.Spec.BranchProtection = []manifest.BranchProtection{{Pattern: "main", RequiredReviews: manifest.Ptr(1)}}
	results := proc.Apply(context.Background(), []Change{{Type: ChangeCreate, Resource: "BranchProtection[main]", Name: "o/r", Field: "branch_protection"}},
		[]*manifest.Repository{repo}, noopProgressReporter{})
	if results[0].Err != nil {
		t.Fatal(results[0].Err)
	}
	var sent map[string]any
	for i, call := range mock.Called {
		if strings.Contains(strings.Join(call, " "), "--method PUT") {
			if err := json.Unmarshal(mock.CalledStdin[i], &sent); err != nil {
				t.Fatal(err)
			}
		}
	}
	if sent["enforce_admins"] != true || sent["required_status_checks"] == nil {
		t.Errorf("payload = %v, want enforce_admins and status checks kept", sent)
	}
}

func TestApplyBranchProtection_FailsWhenCurrentCannotBeRead(t *testing.T) {
	mock := &gh.MockRunner{Errors: map[string]error{
		"api repos/o/r/branches/main/protection": fmt.Errorf("%w: boom", gh.ErrForbidden),
	}}
	proc := NewProcessor(mock, nil)
	repo := newTestRepo("o", "r")
	repo.Spec.BranchProtection = []manifest.BranchProtection{{Pattern: "main", RequiredReviews: manifest.Ptr(1)}}
	results := proc.Apply(context.Background(), []Change{{Type: ChangeUpdate, Resource: "BranchProtection[main]", Name: "o/r", Field: "branch_protection"}},
		[]*manifest.Repository{repo}, noopProgressReporter{})
	if results[0].Err == nil {
		t.Fatal("expected an error")
	}
	for _, call := range mock.Called {
		if strings.Contains(strings.Join(call, " "), "PUT") {
			t.Fatal("must not PUT without the current protection")
		}
	}
}

func TestApplyMilestone_SendsOnlySetFields(t *testing.T) {
	mock := &gh.MockRunner{Responses: map[string][]byte{
		"api repos/o/r/milestones?state=all&per_page=100 --paginate": []byte(`[{"number":7,"title":"v1"}]`),
	}}
	proc := NewProcessor(mock, nil)
	repo := newTestRepo("o", "r")
	repo.Spec.Milestones = []manifest.Milestone{{Title: "v1", DueOn: manifest.Ptr("")}}
	if err := proc.applyMilestone(context.Background(), Change{Type: ChangeUpdate, Resource: manifest.ResourceMilestone, Field: "v1"}, repo); err != nil {
		t.Fatal(err)
	}
	var body map[string]any
	for i, call := range mock.Called {
		if strings.Contains(strings.Join(call, " "), "PATCH") {
			if err := json.Unmarshal(mock.CalledStdin[i], &body); err != nil {
				t.Fatal(err)
			}
		}
	}
	if len(body) != 2 || body["title"] != "v1" {
		t.Fatalf("body = %v, want only title and due_on", body)
	}
	if v, ok := body["due_on"]; !ok || v != nil {
		t.Errorf("due_on = %v, want null to clear", v)
	}
}

func TestApplyLabel_UpdateSendsDescriptionOnlyWhenSet(t *testing.T) {
	for _, tt := range []struct {
		name        string
		description *string
		want        map[string]any
	}{
		{"omitted", nil, map[string]any{"color": "d73a4a"}},
		{"cleared", manifest.Ptr(""), map[string]any{"color": "d73a4a", "description": ""}},
		{"set", manifest.Ptr("A bug"), map[string]any{"color": "d73a4a", "description": "A bug"}},
	} {
		t.Run(tt.name, func(t *testing.T) {
			mock := &gh.MockRunner{}
			proc := NewProcessor(mock, nil)
			repo := newTestRepo("o", "r")
			repo.Spec.Labels = []manifest.Label{{Name: "kind/bug", Color: "d73a4a", Description: tt.description}}
			if err := proc.applyLabel(context.Background(), Change{Type: ChangeUpdate, Resource: manifest.ResourceLabel, Field: "kind/bug"}, repo); err != nil {
				t.Fatal(err)
			}
			if len(mock.Called) != 1 {
				t.Fatalf("calls = %v", mock.Called)
			}
			call := strings.Join(mock.Called[0], " ")
			if !strings.Contains(call, "api repos/o/r/labels/kind%2Fbug --method PATCH") {
				t.Errorf("call = %s, want a PATCH to the escaped label path", call)
			}
			var body map[string]any
			if err := json.Unmarshal(mock.CalledStdin[0], &body); err != nil {
				t.Fatal(err)
			}
			if !reflect.DeepEqual(body, tt.want) {
				t.Errorf("body = %v, want %v", body, tt.want)
			}
		})
	}
}

func TestApplyLabel_CaseOnlyRenamePatchesCurrentName(t *testing.T) {
	mock := &gh.MockRunner{}
	proc := NewProcessor(mock, nil)
	repo := newTestRepo("o", "r")
	repo.Spec.Labels = []manifest.Label{{Name: "Kind/Bug", Color: "d73a4a"}}
	c := Change{
		Type:     ChangeUpdate,
		Resource: manifest.ResourceLabel,
		Field:    "Kind/Bug",
		Details:  []Change{{Type: ChangeUpdate, Field: "name", OldValue: "kind/bug", NewValue: "Kind/Bug"}},
	}
	if err := proc.applyLabel(context.Background(), c, repo); err != nil {
		t.Fatal(err)
	}
	call := strings.Join(mock.Called[0], " ")
	if !strings.Contains(call, "api repos/o/r/labels/kind%2Fbug --method PATCH") {
		t.Errorf("call = %s, want a PATCH to the current name", call)
	}
	var body map[string]any
	if err := json.Unmarshal(mock.CalledStdin[0], &body); err != nil {
		t.Fatal(err)
	}
	want := map[string]any{"color": "d73a4a", "new_name": "Kind/Bug"}
	if !reflect.DeepEqual(body, want) {
		t.Errorf("body = %v, want %v", body, want)
	}
}

// stepRecorder records what a ProgressReporter is told about each step.
type stepRecorder struct {
	noopProgressReporter
	mu    sync.Mutex
	steps []StepOutcome
}

func (r *stepRecorder) Step(_ string, o StepOutcome) {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.steps = append(r.steps, o)
}

// Each change reports how it ended, so the spinner can count them.
func TestApply_ReportsEachChange(t *testing.T) {
	mock := &gh.MockRunner{Errors: map[string]error{
		"repo edit myorg/myrepo --homepage https://example.com": errors.New("boom"),
	}}
	proc := NewProcessor(mock, nil)
	changes := []Change{
		{Type: ChangeUpdate, Resource: "Repository", Name: "myorg/myrepo", Field: "description", OldValue: "a", NewValue: "b"},
		{Type: ChangeUpdate, Resource: "Repository", Name: "myorg/myrepo", Field: "homepage", OldValue: "", NewValue: "https://example.com"},
	}
	rec := &stepRecorder{}
	proc.Apply(context.Background(), changes, []*manifest.Repository{newTestRepo("myorg", "myrepo")}, rec)
	if want := []StepOutcome{StepApplied, StepFailed}; !slices.Equal(rec.steps, want) {
		t.Errorf("steps = %v, want %v", rec.steps, want)
	}
}

// sentBodies returns the bodies the runner was given on stdin.
func sentBodies(m *gh.MockRunner) []string {
	var out []string
	for _, b := range m.CalledStdin {
		if len(b) > 0 {
			out = append(out, string(b))
		}
	}
	return out
}

func TestApplyForkPRWorkflows(t *testing.T) {
	const get = "api repos/myorg/myrepo/actions/permissions/fork-pr-workflows-private-repos"
	apply := func(mock *gh.MockRunner, vis string, f manifest.ForkPRWorkflows) error {
		repo := newTestRepo("myorg", "myrepo")
		repo.Spec.Visibility = &vis
		repo.Spec.Actions = &manifest.Actions{Enabled: manifest.Ptr(true), ForkPRWorkflows: &f}
		results := NewProcessor(mock, nil).Apply(context.Background(), []Change{{
			Type: ChangeUpdate, Resource: "Actions", Name: "myorg/myrepo",
			Field: "fork_pr_workflows.send_secrets_and_variables", NewValue: true,
		}}, []*manifest.Repository{repo}, noopProgressReporter{})
		return results[0].Err
	}

	t.Run("sends all four, the current ones with the manifest's changed", func(t *testing.T) {
		mock := &gh.MockRunner{Responses: map[string][]byte{
			get: []byte(`{"run_workflows_from_fork_pull_requests":true,"send_write_tokens_to_workflows":true,"send_secrets_and_variables":false,"require_approval_for_fork_pr_workflows":false}`),
		}}
		// The second read is what GitHub saved.
		err := apply(mock, "private", manifest.ForkPRWorkflows{SendSecretsAndVariables: manifest.Ptr(true)})
		// The mock answers the same to both reads: the change is not seen.
		if err == nil || !strings.Contains(err.Error(), "GitHub reports") {
			t.Fatalf("err = %v, want a report that GitHub did not keep it", err)
		}
		want := `{"require_approval_for_fork_pr_workflows":false,"run_workflows_from_fork_pull_requests":true,"send_secrets_and_variables":true,"send_write_tokens_to_workflows":true}`
		if got := sentBodies(mock); len(got) != 1 || got[0] != want {
			t.Errorf("PUT bodies = %q, want [%s]", got, want)
		}
	})

	t.Run("nothing to send when the settings already are", func(t *testing.T) {
		mock := &gh.MockRunner{Responses: map[string][]byte{
			get: []byte(`{"run_workflows_from_fork_pull_requests":true,"send_secrets_and_variables":true}`),
		}}
		if err := apply(mock, "private", manifest.ForkPRWorkflows{SendSecretsAndVariables: manifest.Ptr(true)}); err != nil {
			t.Fatal(err)
		}
		if got := sentBodies(mock); len(got) != 0 {
			t.Errorf("sent %q, want no PUT", got)
		}
	})

	t.Run("a field GitHub would drop is not left unsaid", func(t *testing.T) {
		mock := &gh.MockRunner{Responses: map[string][]byte{get: []byte(`{}`)}}
		err := apply(mock, "private", manifest.ForkPRWorkflows{SendSecretsAndVariables: manifest.Ptr(true)})
		if err == nil || !strings.Contains(err.Error(), "send_secrets_and_variables: true cannot be applied") {
			t.Errorf("err = %v, want one that says it cannot be applied", err)
		}
		if got := sentBodies(mock); len(got) != 0 {
			t.Errorf("sent %q, want no PUT", got)
		}
	})

	t.Run("not on a public repository", func(t *testing.T) {
		err := apply(&gh.MockRunner{}, "public", manifest.ForkPRWorkflows{SendSecretsAndVariables: manifest.Ptr(true)})
		if err == nil || !strings.Contains(err.Error(), "not supported for public repositories") {
			t.Errorf("err = %v, want one that says public repositories are not supported", err)
		}
	})
}
