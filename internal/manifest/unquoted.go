package manifest

import (
	"bytes"
	"fmt"

	"github.com/babarot/go-yaml/v2"
	"github.com/babarot/go-yaml/v2/ast"
	"github.com/babarot/go-yaml/v2/parser"
	"github.com/babarot/go-yaml/v2/token"
)

// unquotedScalarWarnings warns about each unquoted value in a string field
// that YAML reads as a number or a boolean written in another way: 1.10,
// 010, True, 1e3. gh-infra uses such a value as written ("1.10"). v0.23.0
// and earlier, before the switch to github.com/babarot/go-yaml, read many of
// them as a number or boolean first and used its string form ("1.1", "8",
// "true"), so a manifest that converged then can plan a change now; other
// YAML tools read them as numbers too. Quoting the value says which string
// is meant and silences the warning.
//
// The document is decoded a second time into a fresh value of the same type
// as target, so that the decoder itself says which values land in string
// fields; the decode that the manifest is built from is left as it is.
// Errors are ignored here, as that decode reports them.
func unquotedScalarWarnings(data []byte, path string, target any) []string {
	var warnings []string
	seen := map[string]bool{}
	check := yaml.CustomUnmarshaler[string](func(s *string, b []byte) error {
		if err := yaml.Unmarshal(b, s); err != nil {
			return err
		}
		text, ok := plainScalarText(b)
		if !ok {
			return nil
		}
		var v any
		if err := yaml.Unmarshal([]byte(text), &v); err != nil {
			return nil
		}
		switch v.(type) {
		case bool, int, int64, uint64, float64:
		default:
			return nil
		}
		if fmt.Sprint(v) == *s || seen[text] {
			return nil
		}
		seen[text] = true
		warnings = append(warnings, fmt.Sprintf(
			"%s: unquoted %s is a number or a boolean in YAML, but gh-infra uses it as the string %q, and v0.23.0 and earlier may have used another; quote it to say which string you mean",
			path, text, *s))
		return nil
	})
	_ = yaml.NewDecoder(bytes.NewReader(data), check).Decode(target)
	return warnings
}

// plainScalarText returns the text of the value in b when it is an unquoted
// scalar, with any anchor and tag taken off: v0.23.0 and earlier read
// !!str 1.0 as "1" too.
func plainScalarText(b []byte) (string, bool) {
	file, err := parser.ParseBytes(b, 0)
	if err != nil || len(file.Docs) == 0 {
		return "", false
	}
	node := file.Docs[0].Body
	for {
		switch n := node.(type) {
		case *ast.AnchorNode:
			node = n.Value
			continue
		case *ast.TagNode:
			node = n.Value
			continue
		}
		break
	}
	if node == nil {
		return "", false
	}
	tk := node.GetToken()
	if tk == nil || tk.Type == token.DoubleQuoteType || tk.Type == token.SingleQuoteType {
		return "", false
	}
	if _, ok := node.(ast.ScalarNode); !ok {
		return "", false
	}
	return tk.Value, true
}
