package importer

import (
	"reflect"
	"strings"
	"testing"

	"github.com/babarot/gh-infra/internal/manifest"
)

// A RepositorySet entry for a repository whose branch does not require pull
// requests, which import leaves out of the rule.
func TestMinimalOverride_PullRequestsNotRequired(t *testing.T) {
	on, off := manifest.Ptr(true), manifest.Ptr(false)
	for _, tt := range []struct {
		name     string
		defaults manifest.BranchProtection
		want     *manifest.BranchProtection // nil: no override
		warn     bool
	}{
		{name: "defaults without them", defaults: manifest.BranchProtection{}},
		{name: "defaults with the settings off", defaults: manifest.BranchProtection{DismissStaleReviews: off, RequireCodeOwnerReviews: off}},
		{name: "defaults with required_reviews", defaults: manifest.BranchProtection{RequiredReviews: manifest.Ptr(1), DismissStaleReviews: on}, warn: true},
		{name: "defaults with 0 required_reviews", defaults: manifest.BranchProtection{RequiredReviews: manifest.Ptr(0)}, warn: true},
		{name: "defaults with a setting on", defaults: manifest.BranchProtection{DismissStaleReviews: on, RequireCodeOwnerReviews: off},
			want: &manifest.BranchProtection{Pattern: "main", DismissStaleReviews: off}},
	} {
		t.Run(tt.name, func(t *testing.T) {
			tt.defaults.Pattern, tt.defaults.EnforceAdmins = "main", off
			defaults := manifest.RepositorySpec{BranchProtection: []manifest.BranchProtection{tt.defaults}}
			imported := manifest.RepositorySpec{BranchProtection: []manifest.BranchProtection{{Pattern: "main", EnforceAdmins: off}}}

			var want []manifest.BranchProtection
			if tt.want != nil {
				want = []manifest.BranchProtection{*tt.want}
			}
			if got := minimalOverride(defaults, manifest.RepositorySpec{}, imported, itemsOf(imported)).BranchProtection; !reflect.DeepEqual(got, want) {
				t.Errorf("override = %+v, want %+v", got, want)
			}
			warnings := missingDefaultsWarnings(defaults, imported)
			if tt.warn != (len(warnings) == 1) {
				t.Fatalf("warnings = %+v, want one: %v", warnings, tt.warn)
			}
			if tt.warn && (warnings[0].Field != "branch_protection.main" || !strings.Contains(warnings[0].Message, "pull requests are not required on GitHub")) {
				t.Errorf("warning = %+v", warnings[0])
			}
		})
	}

	// Requiring them with 0 approvals is not the same as defaults that say
	// nothing about them.
	zero := manifest.BranchProtection{Pattern: "main", RequiredReviews: manifest.Ptr(0)}
	got := minimalOverride(
		manifest.RepositorySpec{BranchProtection: []manifest.BranchProtection{{Pattern: "main"}}},
		manifest.RepositorySpec{},
		manifest.RepositorySpec{BranchProtection: []manifest.BranchProtection{zero}},
		nil,
	).BranchProtection
	if !reflect.DeepEqual(got, []manifest.BranchProtection{zero}) {
		t.Errorf("override = %+v, want required_reviews: 0", got)
	}

	// A repository that requires pull requests gets no warning.
	bp := manifest.RepositorySpec{BranchProtection: []manifest.BranchProtection{{Pattern: "main", RequiredReviews: manifest.Ptr(0)}}}
	defaults := manifest.RepositorySpec{BranchProtection: []manifest.BranchProtection{{Pattern: "main", RequiredReviews: manifest.Ptr(1)}}}
	if w := missingDefaultsWarnings(defaults, bp); len(w) > 0 {
		t.Errorf("warnings for a repository with the rule: %+v", w)
	}
}

// import --into takes the pull request fields out of a manifest whose branch
// does not require pull requests, such as one an older import wrote.
func TestCompareBranchProtection_PullRequestsNotRequired(t *testing.T) {
	off := manifest.Ptr(false)
	diffs := compareBranchProtection(
		[]manifest.BranchProtection{{Pattern: "main", RequiredReviews: manifest.Ptr(0), DismissStaleReviews: off, RequireCodeOwnerReviews: off, EnforceAdmins: off}},
		[]manifest.BranchProtection{{Pattern: "main", EnforceAdmins: off}},
	)
	if len(diffs) != 3 {
		t.Fatalf("diffs = %+v, want the three fields removed", diffs)
	}
	for _, d := range diffs {
		if d.Old == nil || d.New != nil {
			t.Errorf("%s: %v → %v, want it removed", d.Field, d.Old, d.New)
		}
	}
}
