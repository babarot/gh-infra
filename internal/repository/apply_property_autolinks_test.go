package repository

import (
	"context"
	"strings"
	"testing"

	"github.com/babarot/gh-infra/internal/manifest"
)

func propAutolinks() []fakeAutolink {
	return []fakeAutolink{
		{ID: 1, KeyPrefix: "JIRA-", URLTemplate: "https://jira.example/<num>", IsAlphanumeric: true},
		{ID: 2, KeyPrefix: "TICK", URLTemplate: "https://t.example/<num>", IsAlphanumeric: false},
	}
}

// flattenAutolinks keys the autolinks by lowercase prefix, as GitHub matches
// them; the ID is left out, since a change makes a new one.
func flattenAutolinks(out map[string]string, autolinks []fakeAutolink) {
	for _, a := range autolinks {
		key := "autolinks." + strings.ToLower(a.KeyPrefix) + "."
		out[key+"key_prefix"] = a.KeyPrefix
		out[key+"url_template"] = a.URLTemplate
		if a.IsAlphanumeric {
			out[key+"is_alphanumeric"] = "true"
		} else {
			out[key+"is_alphanumeric"] = "false"
		}
	}
}

func TestApplyPropertiesAutolinks(t *testing.T) {
	bptr := manifest.Ptr[bool]
	authoritative := &manifest.RepositoryReconcile{Autolinks: manifest.Ptr(manifest.CollectionReconcileAuthoritative)}
	for _, tt := range []struct {
		name   string
		state  []fakeAutolink
		spec   []manifest.Autolink
		set    bool // autolinks: [] is written
		recon  *manifest.RepositoryReconcile
		noPlan bool
	}{
		{name: "the same as GitHub", noPlan: true, spec: []manifest.Autolink{
			{KeyPrefix: "JIRA-", URLTemplate: "https://jira.example/<num>"},
			{KeyPrefix: "TICK", URLTemplate: "https://t.example/<num>", IsAlphanumeric: bptr(false)},
		}},
		{name: "created on a repository without any", state: []fakeAutolink{}, spec: []manifest.Autolink{
			{KeyPrefix: "JIRA-", URLTemplate: "https://jira.example/<num>"},
			{KeyPrefix: "GH#", URLTemplate: "https://gh.example/<num>", IsAlphanumeric: bptr(false)},
		}},
		{name: "url changed", spec: []manifest.Autolink{{KeyPrefix: "JIRA-", URLTemplate: "https://new.example/<num>"}}},
		{name: "is_alphanumeric changed", spec: []manifest.Autolink{{KeyPrefix: "JIRA-", URLTemplate: "https://jira.example/<num>", IsAlphanumeric: bptr(false)}}},
		{name: "prefix case changed", spec: []manifest.Autolink{{KeyPrefix: "jira-", URLTemplate: "https://jira.example/<num>"}}},
		{name: "additive leaves the others", spec: []manifest.Autolink{{KeyPrefix: "OPS-", URLTemplate: "https://ops.example/<num>"}}},
		{name: "authoritative deletes the others", recon: authoritative, spec: []manifest.Autolink{{KeyPrefix: "JIRA-", URLTemplate: "https://jira.example/<num>"}}},
		{name: "authoritative deletes all", recon: authoritative, set: true},
		// GitHub refuses TICKET while TICK is there; the deletion goes first.
		{name: "an overlapping prefix replaced", recon: authoritative, spec: []manifest.Autolink{
			{KeyPrefix: "JIRA-", URLTemplate: "https://jira.example/<num>"},
			{KeyPrefix: "TICKET", URLTemplate: "https://t.example/<num>"},
		}},
	} {
		t.Run(tt.name, func(t *testing.T) {
			s := propState()
			s.Autolinks = propAutolinks()
			if tt.state != nil {
				s.Autolinks = tt.state
			}
			checkApplyProperties(t, s, &manifest.Repository{
				Metadata:  manifest.RepositoryMetadata{Owner: "o", Name: "r"},
				Reconcile: tt.recon,
				Spec:      manifest.RepositorySpec{Autolinks: tt.spec, AutolinksSet: tt.set || tt.spec != nil},
			}, tt.noPlan)
		})
	}
}

// An autolink changed with is_alphanumeric left out keeps its value: GitHub
// has no API to change one, and creating it again without the value would
// set GitHub's default, which no plan shows, since it is not compared.
func TestApplyAutolinkKeepsWhatTheManifestLeavesOut(t *testing.T) {
	s := propState()
	s.Autolinks = propAutolinks() // TICK is numeric
	fake := newFakeGitHub("o", "r", s)
	p := NewProcessor(fake, manifest.NewResolver(fake))
	repo := &manifest.Repository{
		Metadata: manifest.RepositoryMetadata{Owner: "o", Name: "r"},
		Spec:     manifest.RepositorySpec{Autolinks: []manifest.Autolink{{KeyPrefix: "TICK", URLTemplate: "https://new.example/<num>"}}},
	}
	ctx := context.Background()
	changes, targets, err := p.Plan(ctx, []*manifest.Repository{repo}, PlanOptions{}, nil)
	if err != nil {
		t.Fatal(err)
	}
	for _, r := range p.Apply(ctx, changes, targets, nil) {
		if r.Err != nil {
			t.Fatalf("apply: %v", r.Err)
		}
	}
	for _, a := range fake.state().Autolinks {
		if a.KeyPrefix == "TICK" {
			if a.URLTemplate != "https://new.example/<num>" || a.IsAlphanumeric {
				t.Errorf("TICK = %+v, want the new URL and still numeric", a)
			}
			return
		}
	}
	t.Error("TICK is gone")
}

// A declared autolink that overlaps one on GitHub the manifest leaves alone
// fails the plan, as other changes GitHub would refuse do: GitHub would
// refuse to create it.
func TestPlanAutolinkOverlappingAnUndeclaredOne(t *testing.T) {
	for _, tt := range []struct {
		name  string
		recon *manifest.RepositoryReconcile
		want  string
	}{
		{name: "additive", want: `"tick-" overlaps the autolink "TICK" on GitHub`},
		{name: "authoritative", recon: &manifest.RepositoryReconcile{Autolinks: manifest.Ptr(manifest.CollectionReconcileAuthoritative)}},
	} {
		t.Run(tt.name, func(t *testing.T) {
			s := propState()
			s.Autolinks = propAutolinks()
			fake := newFakeGitHub("o", "r", s)
			p := NewProcessor(fake, manifest.NewResolver(fake))
			repo := &manifest.Repository{
				Metadata:  manifest.RepositoryMetadata{Owner: "o", Name: "r"},
				Reconcile: tt.recon,
				Spec:      manifest.RepositorySpec{Autolinks: []manifest.Autolink{{KeyPrefix: "tick-", URLTemplate: "https://t.example/<num>"}}},
			}
			tracker := &errorTracker{errors: map[string]error{}}
			changes, _, err := p.Plan(context.Background(), []*manifest.Repository{repo}, PlanOptions{}, tracker)
			if tt.want == "" {
				if err != nil || len(changes) == 0 {
					t.Errorf("err = %v, changes = %v; want the overlap replaced", err, changes)
				}
				return
			}
			if err == nil || !strings.Contains(err.Error(), tt.want) || tracker.errors["o/r"] == nil {
				t.Errorf("err = %v, row error = %v; want %q", err, tracker.errors["o/r"], tt.want)
			}
		})
	}
}
