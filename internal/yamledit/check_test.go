package yamledit

import (
	"errors"
	"fmt"
	"strings"
	"testing"
)

// An edit returns the file with only its value changed, in every form a
// mapping can be written in.
func TestMerge_WritesIntoEveryForm(t *testing.T) {
	list := map[string]any{"topics": []string{"x"}, "features": map[string]any{"wiki": true}}
	for _, tt := range []struct {
		name, src, path string
		value           map[string]any
		want            string
	}{
		{"empty braces", "kind: R\nspec: {}\n", "$.spec", list, "kind: R\nspec:\n  features:\n    wiki: true\n  topics:\n  - x\n"},
		{"empty braces in a list entry", "repositories:\n  - name: a\n    spec: {}\n  - name: b\n", "$.repositories[0].spec", map[string]any{"d": "x"}, "repositories:\n  - name: a\n    spec:\n      d: x\n  - name: b\n"},
		{"no value", "spec:\n  merge_strategy:\n  wiki: true\n", "$.spec.merge_strategy", map[string]any{"a": true}, "spec:\n  merge_strategy:\n    a: true\n  wiki: true\n"},
		{"null", "spec:\n  merge_strategy: null\n", "$.spec.merge_strategy", map[string]any{"a": true}, "spec:\n  merge_strategy:\n    a: true\n"},
		{"flow", "spec: {d: a}\n", "$.spec", list, "spec: {d: a, features: {wiki: true}, topics: [x]}\n"},
		{"flow, a value with a comma", "spec: {d: a, e: 1}\n", "$.spec", map[string]any{"d": "x, y"}, "spec: {d: \"x, y\", e: 1}\n"},
		{"quoted key", "spec:\n  \"d\": a\n  'e': b\n", "$.spec", map[string]any{"d": "x", "e": "z"}, "spec:\n  \"d\": x\n  'e': z\n"},
		{"quoted parent", "\"spec\":\n  d: a\n", "$.spec", map[string]any{"d": "x"}, "\"spec\":\n  d: x\n"},
		{"value with a line break", "spec:\n  d: a\n", "$.spec", map[string]any{"d": "a\nb"}, "spec:\n  d: |-\n    a\n    b\n"},
		{"value with a line break, flow", "spec: {d: a}\n", "$.spec", map[string]any{"d": "a\nb"}, "spec: {d: \"a\\nb\"}\n"},
		{"value with a carriage return", "spec:\n  d: a\n", "$.spec", map[string]any{"d": "a\r\nb"}, "spec:\n  d: \"a\\r\\nb\"\n"},
		{"value with a tab", "spec:\n  d: a\n", "$.spec", map[string]any{"d": "a\tb"}, "spec:\n  d: a\tb\n"},
		{"quoted line breaks in another document", "spec:\n  d: a\n---\nb: 'one\n\n  two'\n", "$.spec", map[string]any{"d": "x"}, "spec:\n  d: x\n---\nb: 'one\n\n    two'\n"},
		{"quoted line breaks in another value", "spec:\n  d: a\nb: 'one\n\n  two'\n", "$.spec", map[string]any{"d": "x"}, "spec:\n  d: x\nb: 'one\n\n    two'\n"},
		{"tab in another value", "spec:\n  d: a\nb: one\ttwo\n", "$.spec", map[string]any{"d": "x"}, "spec:\n  d: x\nb: one\ttwo\n"},
		{"no final line break", "spec:\n  d: a\n---\nk: |\n  l1\n  l2", "$.spec", map[string]any{"d": "x"}, "spec:\n  d: x\n---\nk: |\n  l1\n  l2"},
	} {
		t.Run(tt.name, func(t *testing.T) {
			got, err := Merge([]byte(tt.src), 0, tt.path, tt.value)
			if err != nil {
				t.Fatal(err)
			}
			if string(got) != tt.want {
				t.Errorf("got\n%s\nwant\n%s", got, tt.want)
			}
		})
	}
}

// An edit whose result would hold something else is not returned.
//
// The cases marked "library" are refused because the YAML library writes them
// wrong (its README lists it). Once it does not, they are written instead, and
// move to
// TestMerge_WritesIntoEveryForm.
func TestEdits_RefuseWhatWouldNotReadBack(t *testing.T) {
	merge := func(v any) func([]byte) ([]byte, error) {
		return func(b []byte) ([]byte, error) { return Merge(b, 0, "$.spec", map[string]any{"d": v}) }
	}
	for _, tt := range []struct {
		name, src string
		edit      func([]byte) ([]byte, error)
		reason    string
	}{
		{"library: last line ends with spaces", "spec:\n  d: a\n", merge("a\nb  \n"), "spec.d would be read as another value"},
		{"library: only line ends with spaces", "spec:\n  d: a\n", merge("a  \n"), "spec.d would be read as another value"},
		{"anchor in use", "spec:\n  d: &a x\n  e: *a\n", merge("y"), "would not be valid YAML"},
		{"key a merge key gives", "x: &a\n  d: 1\nspec:\n  <<: *a\n  e: 2\n", func(b []byte) ([]byte, error) { return Merge(b, 0, "$.spec", map[string]any{"d": 2}) }, "spec.d comes from a merge key (<<)"},
		{"key from a merge key", "x: &a\n  d: 1\nspec:\n  <<: *a\n  e: 2\n", func(b []byte) ([]byte, error) { return Delete(b, 0, "$.spec.d") }, "spec.d would be read as another value"},
		{"anchored mapping", "spec: &a\n  d: x\n", merge("y"), "spec is not a plain mapping"},
		{"separator only the manifest parser sees", "spec:\n  d: a\n---\n----\n", merge("x"), "document 1 of the file cannot be found"},
		{"no such document", "spec:\n  d: a\n---\n---\n", func(b []byte) ([]byte, error) { return Merge(b, 1, "$.spec", map[string]any{"d": "x"}) }, "document 2 of the file cannot be found"},
	} {
		t.Run(tt.name, func(t *testing.T) {
			out, err := tt.edit([]byte(tt.src))
			var refused *EditError
			if !errors.As(err, &refused) {
				t.Fatalf("err = %v, want an EditError; got\n%s", err, out)
			}
			if out != nil || !strings.Contains(refused.Reason, tt.reason) || strings.Contains(refused.Reason, "\n") {
				t.Errorf("reason = %q, want %q in one line, and no file", refused.Reason, tt.reason)
			}
		})
	}
}

// A key with a comment after it is found.
func TestDelete_KeyWithComment(t *testing.T) {
	got, err := Delete([]byte("spec:\n  features: # c\n    wiki: true\n  d: a\n"), 0, "$.spec.features")
	if err != nil {
		t.Fatal(err)
	}
	if want := "spec:\n  d: a\n"; string(got) != want {
		t.Errorf("got %q, want %q", got, want)
	}
}

// An edit is made in the document that has its number in the manifest parser,
// which leaves out empty documents and does not end one at "...". The YAML
// parser counts otherwise, and an edit in its document of that number would
// change another repository's.
func TestEdits_FindTheDocument(t *testing.T) {
	type gap struct {
		text    string
		docs    int  // documents of its own, as the manifest parser counts
		printed bool // the YAML library prints it as it is
	}
	leads := []gap{
		{"", 0, true}, {"---\n", 0, true}, {"---\n---\n", 1, true}, {"# c\n---\n", 1, true},
		{"\n---\n", 0, false}, {"\n---\n---\n", 0, false}, {"# c\n# c\n# c\n", 0, true}, {"# c\n...\n", 0, false},
	}
	gaps := []gap{
		{"---\n", 0, true}, {"---\n---\n", 0, true}, {"---\n---\n---\n", 0, true}, {"---\n# c\n---\n", 1, true},
		{"...\n---\n", 0, true}, {"---   \n---\n", 0, false}, {"--- # c\n---\n", 1, false}, {"...\nz: 1\n---\n", 0, true},
	}
	doc := func(k int) string { return fmt.Sprintf("k%d:\n  d: a # c\n  l: [a]\n  e: b\n", k) }
	for _, lead := range leads {
		for _, g1 := range gaps {
			for _, g2 := range gaps {
				src := lead.text + doc(0) + g1.text + doc(1) + g2.text + doc(2)
				index := []int{lead.docs, lead.docs + 1 + g1.docs, lead.docs + 2 + g1.docs + g2.docs}
				for k, at := range index {
					key := fmt.Sprintf("$.k%d", k)
					edited := func(old, updated string) string {
						return strings.Replace(src, doc(k), strings.Replace(doc(k), old, updated, 1), 1)
					}
					for name, tt := range map[string]struct {
						edit func([]byte) ([]byte, error)
						want string
					}{
						"SetLiteral": {func(b []byte) ([]byte, error) { return SetLiteral(b, at, key+".d", "x") }, edited("d: a", "d: x")},
						"Merge":      {func(b []byte) ([]byte, error) { return Merge(b, at, key, map[string]any{"e": "x"}) }, edited("e: b", "e: x")},
						"Set":        {func(b []byte) ([]byte, error) { return Set(b, at, key+".e", "x") }, edited("e: b", "e: x")},
						"Append":     {func(b []byte) ([]byte, error) { return Append(b, at, key+".l", "x") }, edited("[a]", "[a, x]")},
						"Delete":     {func(b []byte) ([]byte, error) { return Delete(b, at, key+".e") }, edited("  e: b\n", "")},
					} {
						if printed := lead.printed && g1.printed && g2.printed; name != "SetLiteral" && !printed {
							continue
						}
						if got, err := tt.edit([]byte(src)); err != nil || string(got) != tt.want {
							t.Errorf("%s in document %d of %q: err = %v, got %q", name, at, src, err, got)
						}
					}
					// The YAML parser counts the line break of a comment
					// twice in a file with CRLF.
					if found, err := Exists([]byte(strings.ReplaceAll(src, "\n", "\r\n")), at, key); err != nil || !found {
						t.Errorf("document %d of %q with CRLF: found = %v, err = %v", at, src, found, err)
					}
				}
			}
		}
	}
}

// checkOthers does not rely on how the edited document was found.
func TestCheckOthers(t *testing.T) {
	const before = "a: 1\n---\n---\nb: 1\n---\nc: 1\n"
	for _, tt := range []struct{ name, after, want string }{
		{"the document", "a: 1\n---\n---\nb: 2\n---\nc: 1\n", ""},
		{"the one before", "a: 2\n---\n---\nb: 1\n---\nc: 1\n", "document 1 would change"},
		{"the one after", "a: 1\n---\n---\nb: 1\n---\nc: 2\n", "document 3 would change"},
		{"one more", "a: 1\n---\n---\nb: 1\n---\nx: 1\n---\nc: 1\n", "the file has 3 documents and would have 4"},
	} {
		got := ""
		if err := checkOthers([]byte(before), []byte(tt.after), 1); err != nil {
			got = err.Error()
		}
		if got != tt.want {
			t.Errorf("%s: %q, want %q", tt.name, got, tt.want)
		}
	}
}

// A value that ends with a line break can end a document that another one
// follows.
func TestMerge_LastValueOfADocument(t *testing.T) {
	out, err := Merge([]byte("spec:\n  d: a\n---\nb: 1\n"), 0, "$.spec", map[string]any{"d": "a\nb\n"})
	if err != nil {
		t.Fatal(err)
	}
	if want := "spec:\n  d: |\n    a\n    b\n---\nb: 1\n"; string(out) != want {
		t.Errorf("got %q, want %q", out, want)
	}
}
