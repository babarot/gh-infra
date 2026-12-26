package yamledit

import (
	"errors"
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
// The cases marked "library" are refused because the YAML library writes or
// reads them wrong. Once it does not, they are written instead, and move to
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
		{"library: value with a line break", "spec:\n  d: a\n", merge("a\nb"), "would not be valid YAML"},
		{"library: value with a tab", "spec:\n  d: a\n", merge("a\tb"), "spec.d would be read as another value"},
		{"library: empty document", "spec:\n  d: a\n---\n---\nb: 1\n", merge("x"), "the file has 2 documents and would have 1"},
		{"library: other document", "spec:\n  d: a\n---\nb: 'one\n\n  two'\n", merge("x"), "b in document 2 would change"},
		{"library: other value", "spec:\n  d: a\nb: 'one\n\n  two'\n", merge("x"), "b would be read as another value"},
		{"anchor in use", "spec:\n  d: &a x\n  e: *a\n", merge("y"), "would not be valid YAML"},
		{"key a merge key gives", "x: &a\n  d: 1\nspec:\n  <<: *a\n  e: 2\n", func(b []byte) ([]byte, error) { return Merge(b, 0, "$.spec", map[string]any{"d": 2}) }, "spec.d comes from a merge key (<<)"},
		{"key from a merge key", "x: &a\n  d: 1\nspec:\n  <<: *a\n  e: 2\n", func(b []byte) ([]byte, error) { return Delete(b, 0, "$.spec.d") }, "spec.d would be read as another value"},
		{"anchored mapping", "spec: &a\n  d: x\n", merge("y"), "spec is not a plain mapping"},
		{"block scalar no longer last", "spec:\n  k: |\n    l1\n---\nb: 1\n", merge("x"), "spec.k would be read as another value"},
		{"library: set", "spec:\n  d: [a]\n---\n---\nb: 1\n", func(b []byte) ([]byte, error) { return Set(b, 0, "$.spec.d", []string{"x"}) }, "would have 1"},
		{"library: delete", "spec:\n  d: a\n  e: b\n---\n---\nb: 1\n", func(b []byte) ([]byte, error) { return Delete(b, 0, "$.spec.d") }, "would have 1"},
		{"library: document out of the parser's reach", "a: 1\n---\n---\nspec:\n  d: a\n", func(b []byte) ([]byte, error) { return Merge(b, 1, "$.spec", map[string]any{"d": "x"}) }, "document 2 of the file cannot be found"},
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
