package repository

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/babarot/gh-infra/internal/gh"
	"github.com/babarot/gh-infra/internal/manifest"
)

// GitHub lists the protected branches to any token that reads the
// repository, and answers 404 for the rule of one both when it has none (a
// ruleset protects it, and it is listed too) and to a token that does not
// administer the repository. A 404 is no rule only for a token that
// administers it: a user's with permissions.admin, or a GitHub App
// installation token with the Administration permission. For any other
// token plan fails and import leaves branch_protection unread, so a rule
// GitHub has is never planned as a create or imported as none.
func TestFetchBranchProtection_Token(t *testing.T) {
	tokens := []struct {
		name  string
		token func(*fakeState)
		read  bool // whether a 404 is read as no rule
	}{
		{name: "admin", token: func(*fakeState) {}, read: true},
		{name: "installation token", token: func(s *fakeState) { s.AppToken = true }, read: true},
		{name: "token without access", token: func(s *fakeState) { s.NotAdmin = true }},
		{name: "installation token without access", token: func(s *fakeState) { s.AppToken, s.NotAdmin = true, true }},
	}
	branches := []struct {
		name  string
		state func(*fakeState)
		rule  bool // whether main has a rule
	}{
		{name: "rule", rule: true, state: func(s *fakeState) {
			s.Protections = map[string]*fakeProtection{"main": {EnforceAdmins: true, Reviews: &fakeReviews{Count: 2}}}
		}},
		{name: "ruleset only", state: func(s *fakeState) { s.RulesetProtected = []string{"main"} }},
	}
	spec := &manifest.Repository{Spec: manifest.RepositorySpec{
		BranchProtection: []manifest.BranchProtection{{Pattern: "main", RequiredReviews: manifest.Ptr(2)}},
	}}
	check := func(t *testing.T, current *CurrentState, rule bool) {
		t.Helper()
		bp := current.BranchProtection["main"]
		switch {
		case !rule && bp != nil:
			t.Errorf("a rule for main, which has none: %+v", bp)
		case rule && (bp == nil || bp.PullRequest == nil || bp.PullRequest.RequiredReviews != 2 || !bp.EnforceAdmins):
			t.Errorf("the rule of main = %+v, want 2 reviews and enforce_admins", bp)
		}
	}
	for _, tok := range tokens {
		for _, br := range branches {
			state := func() fakeState {
				s := propState()
				s.Branches = []string{"main", "develop"}
				br.state(&s)
				tok.token(&s)
				return s
			}
			name := tok.name + "/" + br.name
			t.Run(name+"/plan", func(t *testing.T) {
				current, err := NewProcessor(newFakeGitHub("o", "r", state()), nil).FetchRepository(context.Background(), "o", "r", spec, nil)
				if !tok.read {
					if err == nil || !strings.Contains(err.Error(), "cannot read branch protection of o/r: ") || !errors.Is(err, errNotAdministered) {
						t.Fatalf("err = %v, want one saying it cannot read the branch protection", err)
					}
					return
				}
				if err != nil {
					t.Fatal(err)
				}
				check(t, current, br.rule)
			})
			t.Run(name+"/import", func(t *testing.T) {
				current, err := NewProcessor(newFakeGitHub("o", "r", state()), nil).FetchRepository(context.Background(), "o", "r", nil, nil)
				if err != nil {
					t.Fatal(err)
				}
				_, unread := current.Unread["branch_protection"]
				if unread == tok.read {
					t.Errorf("branch_protection unread = %v, want %v", unread, !tok.read)
				}
				if !tok.read {
					if len(current.BranchProtection) > 0 {
						t.Errorf("rules read with branch_protection unread: %v", current.BranchProtection)
					}
					if spec := ToManifest(context.Background(), current, nil).Spec; spec.BranchProtection != nil {
						t.Errorf("the export writes what could not be read: %+v", spec.BranchProtection)
					}
					return
				}
				check(t, current, br.rule)
			})
		}
	}

	// Without a protected branch nothing answers 404, so a token without
	// access reads that there is no rule, and is not asked what it can do.
	t.Run("token without access/no protected branch", func(t *testing.T) {
		s := propState()
		s.Branches = []string{"main"}
		s.NotAdmin = true
		current, err := NewProcessor(newFakeGitHub("o", "r", s), nil).FetchRepository(context.Background(), "o", "r", spec, nil)
		if err != nil {
			t.Fatal(err)
		}
		if len(current.BranchProtection) > 0 {
			t.Errorf("rules = %v, want none", current.BranchProtection)
		}
	})
}

// countingRunner counts the calls of one command and passes all to Runner.
type countingRunner struct {
	gh.Runner
	cmd string
	n   atomic.Int32
}

func (r *countingRunner) Run(ctx context.Context, args ...string) ([]byte, error) {
	if strings.Join(args, " ") == r.cmd {
		r.n.Add(1)
	}
	return r.Runner.Run(ctx, args...)
}

// Whether the token administers the repository is asked once, however many
// rules and settings answer 404, and an answer that fails is not read as
// either.
func TestFetchBranchProtection_AdministersAsked(t *testing.T) {
	t.Run("once", func(t *testing.T) {
		s := propState()
		s.Branches = []string{"a", "b", "c"}
		s.RulesetProtected = []string{"a", "b", "c"}
		s.VulnerabilityAlerts, s.AutomatedSecurityFixes = false, false
		spec := &manifest.Repository{Spec: manifest.RepositorySpec{
			BranchProtection: []manifest.BranchProtection{{Pattern: "a"}},
			Security:         &manifest.Security{VulnerabilityAlerts: manifest.Ptr(false)},
		}}
		runner := &countingRunner{Runner: newFakeGitHub("o", "r", s), cmd: "api repos/o/r/actions/permissions"}
		current, err := NewProcessor(runner, nil).FetchRepository(context.Background(), "o", "r", spec, nil)
		if err != nil {
			t.Fatal(err)
		}
		if len(current.BranchProtection) > 0 {
			t.Errorf("rules = %v, want none", current.BranchProtection)
		}
		if n := runner.n.Load(); n != 1 {
			t.Errorf("asked %d times, want 1", n)
		}
	})

	const list = "api repos/o/r/branches?protected=true&per_page=100 --paginate --jq .[].name"
	notFound := fmt.Errorf("%w: Not Found", gh.ErrNotFound)
	mock := func() *gh.MockRunner {
		return &gh.MockRunner{
			Responses: map[string][]byte{list: []byte("a\nb\n")},
			Errors: map[string]error{
				"api repos/o/r/branches/a/protection": notFound,
				"api repos/o/r/branches/b/protection": notFound,
			},
		}
	}
	for _, strict := range []bool{true, false} {
		t.Run(fmt.Sprintf("the answer fails/strict=%v", strict), func(t *testing.T) {
			unavailable := errors.New("HTTP 502")
			got, err := NewProcessor(mock(), nil).fetchBranchProtection(context.Background(), "o", "r", strict, func() (bool, error) {
				return false, unavailable
			})
			if !errors.Is(err, unavailable) || errors.Is(err, errNotAdministered) {
				t.Fatalf("rules %v, err = %v, want the 502", got, err)
			}
		})
	}
}
