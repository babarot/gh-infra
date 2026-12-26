package infra

import (
	"strings"
	"testing"

	"github.com/babarot/gh-infra/internal/fileset"
	"github.com/babarot/gh-infra/internal/manifest"
	"github.com/babarot/gh-infra/internal/repository"
)

func renderMarkdown(t *testing.T, doc Document) string {
	t.Helper()
	var b strings.Builder
	if err := doc.WriteMarkdown(&b); err != nil {
		t.Fatal(err)
	}
	return b.String()
}

func TestWriteMarkdown(t *testing.T) {
	out := renderMarkdown(t, testPlanResult().PlanDocument(false))

	for _, want := range []string{
		"### Plan: 3 to create, 3 to update, 1 to destroy\n",
		"This plan is incomplete",
		"<details><summary><code>o/a</code>: 2 to create, 3 to update</summary>",
		"<details><summary><code>o/b</code>: 1 to destroy</summary>",
		"| ~ | Repository |  | <code>description</code> | <code>old</code> | <code>new</code> |",
		"| ~ | Repository |  | <code>features.wiki</code> | <code>true</code> | <code>false</code> |",
		"| + | Ruleset | <code>main</code> | <code>enforcement</code> |  | <code>active</code> |",
		"| + | Secret | <code>TOKEN</code> |  |  | <code>(new)</code> |",
		"| ~ | File | <code>a.sh</code> | +1 -1, mode 100644 -&gt; 100755, via push |  |  |",
		"| + | File | <code>new.txt</code> | +1 -0, via pull&#95;request |  |  |",
		"| - | Label | <code>old-label</code> |  | <code>#ffffff</code> |  |",
		"#### Warnings\n\n- label&#95;sync is deprecated\n- <code>o/a</code>: Changing file modes",
		"#### Errors\n\n- <code>o/d</code>: fetch secrets: forbidden (HTTP 403)",
	} {
		if !strings.Contains(out, want) {
			t.Errorf("markdown does not contain %q\n---\n%s", want, out)
		}
	}

	// Repositories appear in plan order, and every details block is closed.
	if strings.Index(out, "<code>o/a</code>:") > strings.Index(out, "<code>o/c</code>:") {
		t.Error("o/a should come before o/c")
	}
	if strings.Count(out, "<details>") != strings.Count(out, "</details>") {
		t.Errorf("unbalanced details blocks\n%s", out)
	}
	if strings.Contains(out, "Diff of") {
		t.Error("diffs should only appear with showDiff")
	}
}

func TestWriteMarkdown_NoChanges(t *testing.T) {
	out := renderMarkdown(t, (&PlanResult{}).PlanDocument(false))
	if out != "### Plan: no changes\n" {
		t.Errorf("markdown = %q", out)
	}
}

func TestWriteMarkdown_EscapesValues(t *testing.T) {
	result := &PlanResult{
		RepoChanges: []repository.Change{{
			Type: repository.ChangeUpdate, Resource: manifest.ResourceRepository, Name: "o/a",
			Field: "description", OldValue: "a | b <script>", NewValue: "line1\nline2 `x`",
		}},
	}
	out := renderMarkdown(t, result.PlanDocument(false))
	if !strings.Contains(out, "<code>a &#124; b &lt;script&gt;</code>") {
		t.Errorf("pipe and HTML not escaped:\n%s", out)
	}
	if !strings.Contains(out, "<code>line1<br>line2 &#96;x&#96;</code>") {
		t.Errorf("newline not turned into <br>:\n%s", out)
	}
}

// GitHub interprets Markdown inside <code> as well, and turns URLs into links
// whose text shows character references undecoded.
func TestCell_EscapesMarkdown(t *testing.T) {
	tests := []struct{ name, in, want string }{
		{"asterisk", "refs/heads/*-stable refs/tags/v*", "refs/heads/&#42;-stable refs/tags/v&#42;"},
		{"underscore", "Matches __init__", "Matches &#95;&#95;init&#95;&#95;"},
		{"backslash and brackets", `^v[0-9]+\.[0-9]+$`, "^v&#91;0-9&#93;+&#92;.&#91;0-9&#93;+$"},
		{"tilde", "~~x~~", "&#126;&#126;x&#126;&#126;"},
		{"backtick", "`x`", "&#96;x&#96;"},
		{"link", "[a](b)", "&#91;a&#93;(b)"},
		{"pipe", "a|b", "a&#124;b"},
		{"character reference", "&#42; &amp;", "&amp;#42; &amp;amp;"},
		{"URL", "https://example.com/a_b?x=1&y=2", "https&#58;//example.com/a&#95;b?x=1&amp;y=2"},
		{"www", "see www.example.com/a&b", "see www&#46;example.com/a&amp;b"},
		{"line endings", "a\r\nb\nc\rd", "a<br>b<br>c<br>d"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if got := cell(tt.in); got != tt.want {
				t.Errorf("cell(%q) = %q, want %q", tt.in, got, tt.want)
			}
		})
	}
}

func TestValueCell(t *testing.T) {
	tests := []struct {
		name string
		in   any
		want string
	}{
		{"no value", nil, ""},
		{"nil list", []string(nil), "<code>&#91;&#93;</code>"},
		{"empty list", []string{}, "<code>&#91;&#93;</code>"},
		{"list", []string{"actions/*", "a&b"}, "<code>&#91;&#34;actions/&#42;&#34;,&#34;a&amp;b&#34;&#93;</code>"},
		{"bool", false, "<code>false</code>"},
		{"empty string", "", "<code></code>"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if got := valueCell(tt.in); got != tt.want {
				t.Errorf("valueCell(%#v) = %q, want %q", tt.in, got, tt.want)
			}
		})
	}
}

// Every place that shows a name or a value escapes it.
func TestWriteMarkdown_EscapesEverywhere(t *testing.T) {
	doc := Document{
		Changes: []ChangeEntry{
			{Target: "o/a_b", Resource: "Ruleset", Action: "update", Name: "v_*", Details: []Detail{
				{Field: "non_fast_forward", Action: "update", Before: "x_*", After: "y_*"},
			}},
			{Target: "o/a_b", Resource: fileResource, Action: "update", Path: "__init__.py", Diff: "-a_*\n+b_*\n"},
		},
		Warnings: []Message{{Target: "o/a_b", Message: "warn *x*"}},
		Errors:   []Message{{Message: "err *x*"}},
	}
	out := renderMarkdown(t, doc)
	for _, want := range []string{
		"<summary><code>o/a&#95;b</code>: 2 to update</summary>",
		"| ~ | Ruleset | <code>v&#95;&#42;</code> | <code>non&#95;fast&#95;forward</code> | <code>x&#95;&#42;</code> | <code>y&#95;&#42;</code> |",
		"| ~ | File | <code>&#95;&#95;init&#95;&#95;.py</code> |",
		"<summary>Diff of <code>&#95;&#95;init&#95;&#95;.py</code></summary>",
		"- <code>o/a&#95;b</code>: warn &#42;x&#42;\n",
		"- err &#42;x&#42;\n",
		"```diff\n-a_*\n+b_*\n```", // a fenced block is shown as it is
	} {
		if !strings.Contains(out, want) {
			t.Errorf("markdown does not contain %q\n---\n%s", want, out)
		}
	}
}

func TestWriteMarkdown_DiffFence(t *testing.T) {
	result := &PlanResult{
		FileChanges: []fileset.Change{{
			Type: fileset.ChangeUpdate, Target: "o/a", Path: "README.md",
			Current: "old\n", Desired: "````\ncode\n````\n",
		}},
	}
	out := renderMarkdown(t, result.PlanDocument(true))
	if !strings.Contains(out, "<details><summary>Diff of <code>README.md</code></summary>\n\n`````diff\n") {
		t.Errorf("diff block should use a fence longer than the content's backticks:\n%s", out)
	}
	if !strings.Contains(out, "+````\n") || !strings.HasSuffix(strings.TrimSpace(out), "</details>") {
		t.Errorf("unexpected diff block:\n%s", out)
	}
}

func TestCellTruncatesLongValues(t *testing.T) {
	got := cell(strings.Repeat("a", 500))
	if n := len([]rune(got)); n != maxCellRunes {
		t.Errorf("cell length = %d, want %d", n, maxCellRunes)
	}
}
