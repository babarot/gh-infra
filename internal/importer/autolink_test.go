package importer

import (
	"slices"
	"testing"

	"github.com/babarot/gh-infra/internal/manifest"
)

func autolink(prefix, url string, alphanumeric *bool) manifest.Autolink {
	return manifest.Autolink{KeyPrefix: prefix, URLTemplate: url, IsAlphanumeric: alphanumeric}
}

func TestCompareAutolinks(t *testing.T) {
	yes, no := manifest.Ptr(true), manifest.Ptr(false)
	// is_alphanumeric left out is GitHub's default, true.
	if d := compareAutolinks(
		[]manifest.Autolink{autolink("A-", "https://a/<num>", nil), autolink("B-", "https://b/<num>", yes)},
		[]manifest.Autolink{autolink("A-", "https://a/<num>", yes), autolink("B-", "https://b/<num>", nil)}); len(d) != 0 {
		t.Errorf("an omitted is_alphanumeric made a diff: %+v", d)
	}

	diffs := compareAutolinks(
		[]manifest.Autolink{autolink("A-", "https://a/<num>", nil), autolink("case-", "https://c/<num>", nil), autolink("gone-", "https://g/<num>", nil)},
		[]manifest.Autolink{autolink("A-", "https://a/<num>", no), autolink("CASE-", "https://c/<num>", nil), autolink("new-", "https://n/<num>", nil)})
	got := map[string]FieldDiff{}
	for _, d := range diffs {
		got[d.Field] = d
	}
	want := map[string][2]any{
		"autolinks.A-":    {"https://a/<num>", "https://a/<num> (numeric)"},
		"autolinks.CASE-": {"case- https://c/<num>", "CASE- https://c/<num>"},
		"autolinks.new-":  {nil, "https://n/<num>"},
		"autolinks.gone-": {"https://g/<num>", nil},
	}
	if len(got) != len(want) {
		t.Errorf("diffs = %+v", diffs)
	}
	for field, w := range want {
		if d, ok := got[field]; !ok || d.Old != w[0] || d.New != w[1] {
			t.Errorf("%s = %+v, want %v -> %v", field, d, w[0], w[1])
		}
	}
}

func TestMinimalAutolinks(t *testing.T) {
	defaults := []manifest.Autolink{autolink("A-", "https://a/<num>", nil), autolink("B-", "https://b/<num>", nil)}
	imported := []manifest.Autolink{autolink("a-", "https://a/<num>", manifest.Ptr(true)), autolink("B-", "https://new/<num>", nil), autolink("C-", "https://c/<num>", nil)}
	var prefixes []string
	for _, a := range minimalOverride(manifest.RepositorySpec{Autolinks: defaults}, manifest.RepositorySpec{}, manifest.RepositorySpec{Autolinks: imported}, nil).Autolinks {
		prefixes = append(prefixes, a.KeyPrefix)
	}
	// a- differs from A- only in case, which the entry must write to keep.
	if !slices.Equal(prefixes, []string{"a-", "B-", "C-"}) {
		t.Errorf("minimal = %v", prefixes)
	}
}
