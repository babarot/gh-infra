package gh

import (
	"context"
	"errors"
	"net/url"
	"strings"
	"testing"
)

func TestEscapePath(t *testing.T) {
	for _, tt := range []struct{ name, segment, path string }{
		{"bug", "bug", "bug"},
		{".github/workflows/ci_1.yml", ".github%2Fworkflows%2Fci_1.yml", ".github/workflows/ci_1.yml"},
		{"type:owner", "type%3Aowner", "type%3Aowner"},
		{"{repo}/x.md", "%7Brepo%7D%2Fx.md", "%7Brepo%7D/x.md"},
		{"日 本.md", "%E6%97%A5%20%E6%9C%AC.md", "%E6%97%A5%20%E6%9C%AC.md"},
		{"fix#1?a%20b", "fix%231%3Fa%2520b", "fix%231%3Fa%2520b"},
		{"a+b", "a+b", "a+b"},
		{"dependabot[bot]", "dependabot%5Bbot%5D", "dependabot%5Bbot%5D"},
		{"", "", ""},
	} {
		if got := EscapeSegment(tt.name); got != tt.segment {
			t.Errorf("EscapeSegment(%q) = %q, want %q", tt.name, got, tt.segment)
		}
		if got := EscapePath(tt.name); got != tt.path {
			t.Errorf("EscapePath(%q) = %q, want %q", tt.name, got, tt.path)
		}
		// gh sends the escaped name as it is, and GitHub reads the name.
		for _, escaped := range []string{tt.segment, tt.path} {
			sent, err := MockAPIPath("repos/o/r/labels/" + escaped)
			if err != nil || sent != "repos/o/r/labels/"+escaped {
				t.Errorf("gh sends %q as %q, %v", escaped, sent, err)
			}
			if name, err := url.PathUnescape(escaped); err != nil || name != tt.name {
				t.Errorf("%q reads as %q, %v, want %q", escaped, name, err, tt.name)
			}
		}
	}
}

func TestContentsPath(t *testing.T) {
	for _, tt := range []struct{ path, ref, want string }{
		{"a/b.md", "", "repos/o/r/contents/a/b.md"},
		{"", "", "repos/o/r/contents/"},
		{"a:owner/{repo}.md", "v1.0", "repos/o/r/contents/a%3Aowner/%7Brepo%7D.md?ref=v1.0"},
		{"x", "feat/{branch}#1+2&c", "repos/o/r/contents/x?ref=feat%2F%7Bbranch%7D%231%2B2%26c"},
	} {
		if got := ContentsPath("o/r", tt.path, tt.ref); got != tt.want {
			t.Errorf("ContentsPath(%q, %q) = %q, want %q", tt.path, tt.ref, got, tt.want)
		}
	}
}

// The paths on the left were given to gh 2.103.3 in a repository
// cwdowner/cwdrepo on the branch cwdbranch, and those on the right are what it
// sent.
func TestMockAPIPath(t *testing.T) {
	for path, want := range map[string]string{
		"labels/type:owner":            "labels/typecwdowner",
		"labels/kind:repo-x":           "labels/kindcwdrepo-x",
		"labels/a:ownership":           "labels/a:ownership",
		"labels/type%3Aowner":          "labels/type%3Aowner",
		"contents/{repo}/x.md":         "contents/cwdrepo/x.md",
		"contents/%7Brepo%7D/x.md":     "contents/%7Brepo%7D/x.md",
		"contents/{Repo}/{other}":      "contents/%7BRepo%7D/%7Bother%7D",
		"git/trees/abc:repo/x":         "git/trees/abccwdrepo/x",
		"contents/x?ref=feat/a:branch": "contents/x?ref=feat/acwdbranch",
		"contents/a#b.md":              "contents/a",
		"contents/a?b.md":              "contents/a?b.md",
		"contents/日本 語.md":             "contents/%E6%97%A5%E6%9C%AC%20%E8%AA%9E.md",
		"labels?per_page=100":          "labels?per_page=100",
	} {
		if got, err := MockAPIPath(path); err != nil || got != want {
			t.Errorf("MockAPIPath(%q) = %q, %v, want %q", path, got, err, want)
		}
	}
	if got, err := MockAPIPath("contents/100%.md"); err == nil {
		t.Errorf("a wrong escape was sent as %q", got)
	}
}

// A path that gh could change is refused before gh runs.
func TestUnescapedPathIsRefused(t *testing.T) {
	ctx := context.Background()
	calls := answeringGH(t, "", "", false)
	for _, path := range []string{
		"repos/o/r/labels/type:owner", "repos/o/r/contents/{repo}/x.md", "repos/{owner}/r",
		"repos/o/r/git/trees/abc:dir", "repos/o/r/contents/x?ref={branch}", "repos/o/r/labels/a}",
	} {
		args := []string{"api", path, "--method", "PATCH"}
		for name, run := range map[string]func(r Runner) error{
			"Run":          func(r Runner) error { _, err := r.Run(ctx, args...); return err },
			"RunWithStdin": func(r Runner) error { _, err := r.RunWithStdin(ctx, []byte("{}"), args...); return err },
			"RunOnce":      func(r Runner) error { _, err := r.RunOnce(ctx, nil, args...); return err },
		} {
			for kind, runner := range map[string]Runner{"gh": NewRunner(false), "dry run": NewRunner(true), "mock": &MockRunner{}} {
				w := WatchWrites(runner, IsWrite)
				err := run(w)
				if !errors.Is(err, ErrUnescapedPath) || !strings.Contains(err.Error(), path) {
					t.Errorf("%s of %s with %s: err = %v, want ErrUnescapedPath with the path", name, path, kind, err)
				}
				if errors.Is(err, ErrOutcomeUnknown) || errors.Is(err, ErrNotFound) || w.Wrote() {
					t.Errorf("%s of %s with %s: %v, Wrote = %v: nothing was sent", name, path, kind, err, w.Wrote())
				}
			}
		}
	}
	if n := calls(); n != 0 {
		t.Errorf("gh ran %d times", n)
	}

	// Only the path of gh api is read for placeholders.
	r := &MockRunner{}
	for _, args := range [][]string{
		{"api", "repos/o/r/labels/type%3Aowner", "--jq", "{a: .b}"},
		{"api", "graphql", "-f", "query={x}"},
		{"label", "create", "--repo", "o/r", "--", "type:owner"},
		{"api"},
	} {
		if _, err := r.Run(ctx, args...); err != nil {
			t.Errorf("%q: %v", args, err)
		}
	}
}
