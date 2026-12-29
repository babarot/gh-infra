package manifest

import (
	"context"
	"errors"
	"strings"
	"testing"

	"github.com/babarot/gh-infra/internal/gh"
)

// lookupRunner answers a command with what is set for it, and counts them.
type lookupRunner struct {
	gh.Runner
	out  map[string]string
	err  error
	runs int
}

func (r *lookupRunner) Run(_ context.Context, args ...string) ([]byte, error) {
	r.runs++
	if r.err != nil {
		return nil, r.err
	}
	return []byte(r.out[strings.Join(args, " ")]), nil
}

const rolesOfOrg = "api orgs/org/custom-repository-roles"

// Only a name GitHub answered that it does not have is ErrNameNotFound; a
// lookup that failed or made no sense is not.
func TestResolver_NameNotFound(t *testing.T) {
	team, app, role := RulesetBypassActor{Team: "x"}, RulesetBypassActor{App: "x"}, RulesetBypassActor{CustomRole: "x"}
	for _, tt := range []struct {
		name  string
		actor RulesetBypassActor
		out   string
		err   error
		want  bool
	}{
		{"team 404", team, "", gh.ErrNotFound, true},
		{"team 403", team, "", gh.ErrForbidden, false},
		{"team 5xx", team, "", errors.New("HTTP 503"), false},
		{"team without an ID", team, "{}", nil, false},
		{"team not JSON", team, "<html>", nil, false},
		{"app 404", app, "", gh.ErrNotFound, true},
		{"app 403", app, "", gh.ErrForbidden, false},
		{"app without an ID", app, "{}", nil, false},
		{"custom role not in the list", role, `{"custom_roles":[{"id":1,"name":"y"}]}`, nil, true},
		{"custom role without an ID", role, `{"custom_roles":[{"name":"x"}]}`, nil, false},
		// No list for this token does not say that the role is missing.
		{"custom roles 404", role, "", gh.ErrNotFound, false},
	} {
		t.Run(tt.name, func(t *testing.T) {
			r := &lookupRunner{err: tt.err, out: map[string]string{
				"api orgs/org/teams/x": tt.out, "api apps/x": tt.out, rolesOfOrg: tt.out}}
			_, err := NewResolver(r).For("org").ResolveBypassActors(context.Background(), []RulesetBypassActor{tt.actor})
			if err == nil || errors.Is(err, ErrNameNotFound) != tt.want {
				t.Errorf("err = %v, want one with ErrNameNotFound = %v", err, tt.want)
			}
		})
	}
}

// gh api would replace the ":owner" of these names. GitHub has no such name,
// but a manifest can hold one, and its lookup must not find another.
func TestResolver_NamesInPaths(t *testing.T) {
	ctx := context.Background()
	r := &lookupRunner{out: map[string]string{
		"api orgs/org/teams/a%3Aowner": `{"id":1}`,
		"api apps/a%3Aowner":           `{"id":2}`,
		"api users/a%3Aowner":          `{"id":3,"type":"User"}`,
	}}
	res := NewResolver(r).For("org")
	for want, lookup := range map[int]func() (int, error){
		1: func() (int, error) { return res.resolveTeamID(ctx, "a:owner") },
		2: func() (int, error) { return res.ResolveAppID(ctx, "a:owner") },
		3: func() (int, error) { return res.resolveUserID(ctx, "a:owner") },
	} {
		if id, err := lookup(); err != nil || id != want {
			t.Errorf("ID = %d, %v, want %d", id, err, want)
		}
	}
	if a, err := res.resolvePolicyUser(ctx, "a:owner"); err != nil || a.ID != 3 {
		t.Errorf("policy user = %+v, %v, want 3", a, err)
	}
}

// An ID stays the same for the run, so apply sends the one plan compared. A
// lookup that failed is made again, and an owner has names of its own.
func TestResolver_KeepsIDs(t *testing.T) {
	for name, tt := range map[string]struct {
		actor RulesetBypassActor
		path  string
		body  string
		other string
	}{
		"team":        {RulesetBypassActor{Team: "x"}, "api orgs/org/teams/x", `{"id":%}`, "api orgs/other/teams/x"},
		"custom role": {RulesetBypassActor{CustomRole: "X"}, rolesOfOrg, `{"custom_roles":[{"id":%,"name":"x"}]}`, "api orgs/other/custom-repository-roles"},
	} {
		t.Run(name, func(t *testing.T) {
			body := func(id string) string { return strings.ReplaceAll(tt.body, "%", id) }
			r := &lookupRunner{err: errors.New("HTTP 503"), out: map[string]string{tt.path: body("1"), tt.other: body("3")}}
			root := NewResolver(r)
			resolve := func(owner string) (int, error) {
				ids, err := root.For(owner).ResolveBypassActors(context.Background(), []RulesetBypassActor{tt.actor})
				if err != nil {
					return 0, err
				}
				return ids[0].ActorID, nil
			}
			if _, err := resolve("org"); err == nil {
				t.Fatal("no error for a failed lookup")
			}
			r.err = nil
			for range 2 {
				if id, err := resolve("org"); id != 1 || err != nil {
					t.Errorf("ID = %d, %v; want 1", id, err)
				}
				r.out[tt.path] = body("2")
			}
			if id, err := resolve("other"); id != 3 || err != nil {
				t.Errorf("ID of the other owner = %d, %v; want 3", id, err)
			}
			if r.runs != 3 {
				t.Errorf("%d lookups, want 3", r.runs)
			}
		})
	}
}
