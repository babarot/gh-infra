package repository

import (
	"context"
	"errors"
	"slices"
	"strings"
	"testing"

	"github.com/babarot/gh-infra/internal/manifest"
)

// GitHub returns the bypass actors of a ruleset only to a token with write
// access to it, and leaves bypass_actors out of the response for any other.
// Left out is not "no actor": a manifest that sets the bypass actors of such
// a ruleset fails at plan instead of planning them as a change, and import
// leaves them unread instead of writing the ruleset as one without any. A
// manifest that leaves them out compares nothing, so it plans as before.
func TestFetchRulesetBypassActors_Token(t *testing.T) {
	ctx := context.Background()
	team := []manifest.RulesetBypassActor{{Team: "platform", BypassMode: "always"}}
	specs := []struct {
		name    string
		ruleset manifest.Ruleset
		needs   bool // whether plan needs the current bypass actors
	}{
		{name: "sets the actors", ruleset: manifest.Ruleset{Name: "protect-main", BypassActors: team}, needs: true},
		{name: "sets no actor", ruleset: manifest.Ruleset{Name: "protect-main", BypassActorsSet: true}, needs: true},
		{name: "leaves the actors out", ruleset: manifest.Ruleset{Name: "protect-main", Enforcement: manifest.Ptr("active")}},
		{name: "a ruleset GitHub does not have", ruleset: manifest.Ruleset{Name: "new", Enforcement: manifest.Ptr("active"), BypassActors: team}},
	}
	tokens := []struct {
		name  string
		token func(*fakeState)
		read  bool // whether GitHub returns the bypass actors
	}{
		{name: "admin", token: func(*fakeState) {}, read: true},
		{name: "token without write access", token: func(s *fakeState) { s.NotAdmin = true }},
	}
	for _, tok := range tokens {
		state := func() fakeState {
			s := propRulesState()
			tok.token(&s)
			return s
		}
		for _, sp := range specs {
			t.Run(tok.name+"/plan/"+sp.name, func(t *testing.T) {
				repo := &manifest.Repository{
					Metadata: manifest.RepositoryMetadata{Owner: "o", Name: "r"},
					Spec:     manifest.RepositorySpec{Rulesets: []manifest.Ruleset{sp.ruleset}},
				}
				current, err := NewProcessor(newFakeGitHub("o", "r", state()), nil).FetchRepository(ctx, "o", "r", repo, nil)
				if !tok.read && sp.needs {
					if err == nil || !strings.Contains(err.Error(), `cannot read bypass_actors of ruleset "protect-main" of o/r`) || !errors.Is(err, errBypassActorsUnreadable) {
						t.Fatalf("err = %v, want one saying it cannot read the bypass actors of protect-main", err)
					}
					return
				}
				if err != nil {
					t.Fatal(err)
				}
				main := current.Rulesets["protect-main"]
				if main == nil {
					t.Fatal("protect-main was not read")
				}
				if main.BypassActorsUnread == tok.read {
					t.Errorf("bypass actors unread = %v, want %v", main.BypassActorsUnread, !tok.read)
				}
				if tok.read && (len(main.BypassActors) != 1 || main.BypassActors[0].ActorID != 11) {
					t.Errorf("bypass actors = %+v, want team 11", main.BypassActors)
				}
				// tags has no actor, which is read as none, not as unread.
				if tags := current.Rulesets["tags"]; tok.read && (tags == nil || tags.BypassActorsUnread || len(tags.BypassActors) > 0) {
					t.Errorf("tags = %+v, want no bypass actor, read", tags)
				}
				if sp.ruleset.Name != "protect-main" || sp.needs {
					return
				}
				// Left out of the manifest, they are not compared.
				for _, c := range Diff(ctx, repo, current, DiffOptions{}) {
					t.Errorf("plans a change with the actors left out: %+v", c)
				}
			})
		}
		t.Run(tok.name+"/import", func(t *testing.T) {
			current, err := NewProcessor(newFakeGitHub("o", "r", state()), nil).FetchRepository(ctx, "o", "r", nil, nil)
			if err != nil {
				t.Fatal(err)
			}
			// The organization's ruleset is not the repository's to manage.
			keys := []string{"rulesets.protect-main.bypass_actors", "rulesets.tags.bypass_actors"}
			for _, key := range keys {
				if _, unread := current.Unread[key]; unread == tok.read {
					t.Errorf("%s unread = %v, want %v", key, unread, !tok.read)
				}
			}
			if _, unread := current.Unread["rulesets.org-wide.bypass_actors"]; unread {
				t.Error("the organization's ruleset is reported as unread")
			}
			if _, unread := current.Unread["rulesets"]; unread {
				t.Errorf("the rulesets are unread as a whole: %v", current.Unread["rulesets"])
			}
			spec := ToManifest(ctx, current, nil).Spec
			i := slices.IndexFunc(spec.Rulesets, func(r manifest.Ruleset) bool { return r.Name == "protect-main" })
			if i < 0 {
				t.Fatalf("the export leaves out protect-main: %+v", spec.Rulesets)
			}
			if got := len(spec.Rulesets[i].BypassActors); (got == 1) != tok.read {
				t.Errorf("the export writes %d bypass actors of protect-main, read = %v", got, tok.read)
			}
			if !tok.read && spec.Rulesets[i].HasBypassActors() {
				t.Errorf("the export writes bypass_actors that could not be read: %+v", spec.Rulesets[i])
			}
		})
	}
}
