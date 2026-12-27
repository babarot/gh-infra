package yamledit

import (
	"bytes"
	"fmt"
	"maps"
	"slices"
	"strconv"
	"strings"
	"unicode"
	"unicode/utf8"

	goyaml "github.com/babarot/go-yaml/v2"
	"github.com/babarot/go-yaml/v2/ast"
	"github.com/babarot/go-yaml/v2/parser"
	"github.com/babarot/go-yaml/v2/token"
)

// Set replaces the node at yamlPath in the given document.
// Comments and formatting in unchanged parts are preserved.
//
// Like every edit of this package, it returns an *EditError instead of a file
// that would not read back as the old one with only this value changed.
func Set(data []byte, docIndex int, yamlPath string, value any, opts ...goyaml.EncodeOption) ([]byte, error) {
	ctx, err := newSimplePathContext(data, docIndex, yamlPath)
	if err != nil {
		return nil, err
	}
	old, err := ctx.path.FilterNode(ctx.targetDoc.Body)
	if err != nil {
		return nil, fmt.Errorf("yamledit: set at %q in doc %d: %w", yamlPath, docIndex, err)
	}
	if old != nil && inFlow(ctx.targetDoc.Body, old, false) {
		opts = flowStyle(opts)
	}
	valueNode, err := marshalToNode(value, opts...)
	if err != nil {
		return nil, err
	}
	want, err := wantedValue(value)
	if err != nil {
		return nil, err
	}
	tmp := ctx.tmpFile()
	if err := ctx.path.ReplaceWithNode(tmp, valueNode); err != nil {
		return nil, fmt.Errorf("yamledit: set at %q in doc %d: %w", yamlPath, docIndex, err)
	}
	ctx.targetDoc = tmp.Docs[0]
	return ctx.checked(data, ctx.bytes(), func(any, bool) (any, bool) { return want, true })
}

// flowStyle adds flow style to opts, for a value inside braces or brackets,
// where a block cannot be written.
func flowStyle(opts []goyaml.EncodeOption) []goyaml.EncodeOption {
	return append(slices.Clone(opts), goyaml.Flow(true))
}

// SetLiteral replaces the scalar at yamlPath with content, as a literal block
// scalar (`|`) when content has more than one line and can be held by one,
// and as a plain or quoted scalar otherwise.
//
// The value is replaced in place in the bytes, at the position the parser
// gives for the node, so the rest of the file stays byte for byte as it was:
// re-rendering the document (as Set does) would reformat other values. An
// anchor on the value and a comment after it are kept. A value that cannot be located, that an
// alias reads too, or that cannot be written so that it reads back as
// content, is an error.
func SetLiteral(data []byte, docIndex int, yamlPath string, content string) ([]byte, error) {
	ctx, err := newPathContext(data, docIndex, yamlPath)
	if err != nil {
		return nil, err
	}
	node, err := ctx.path.FilterNode(ctx.targetDoc.Body)
	if err != nil {
		return nil, err
	}
	if node == nil {
		return nil, fmt.Errorf("yamledit: %q not found in doc %d", yamlPath, docIndex)
	}
	flow := inFlow(ctx.targetDoc.Body, node, false)
	for {
		switch n := node.(type) {
		case *ast.AnchorNode:
			if hasAlias(ctx.targetDoc.Body, n) {
				return nil, &EditError{yamlPath, docIndex, fmt.Sprintf("%s is also read through an alias (*%s)", strings.TrimPrefix(yamlPath, "$."), anchorName(n))}
			}
			node = n.Value
			continue
		case *ast.TagNode:
			node = n.Value
			continue
		}
		break
	}
	text := string(data)
	var want string
	switch n := node.(type) {
	case *ast.AliasNode:
		// Writing here would change what every other alias of the anchor
		// reads too.
		return nil, fmt.Errorf("yamledit: %q is an alias", yamlPath)
	case *ast.LiteralNode:
		want = strings.Trim(n.GetToken().Origin, yamlSpace)
	default:
		if _, ok := node.(ast.ScalarNode); !ok {
			return nil, fmt.Errorf("yamledit: %q is not a scalar", yamlPath)
		}
		want = strings.Trim(node.GetToken().Origin, yamlSpace)
	}
	start, err := locate(text, node.GetToken(), want)
	if err != nil {
		return nil, fmt.Errorf("yamledit: %q: %w", yamlPath, err)
	}
	lineStart := strings.LastIndex(text[:start], "\n") + 1

	// The old value runs from start to end, which is past the newline
	// ending its last line (or the end of the file). rest is the remainder
	// of its first line after it (a comment), and blank is the number of
	// blank lines a block scalar ends with, written back as empty lines.
	var end, blank int
	rest := ""
	switch n := node.(type) {
	case *ast.LiteralNode:
		header := want
		headerEnd := lineEnd(text, start)
		rest = text[start+len(header) : headerEnd]
		end = min(headerEnd+1, len(text))
		lines, blankLines := blockLines(n.Value.GetToken().Origin)
		if !strings.HasPrefix(text[end:], lines) {
			return nil, fmt.Errorf("yamledit: %q: cannot locate block scalar", yamlPath)
		}
		end += len(lines)
		blank = blankLines
		// Spaces at the end of the file are a last blank line of the
		// block, not the indentation of a line after it.
		if end < len(text) && strings.Trim(text[end:], " \t") == "" {
			end = len(text)
			blank++
		}
	default:
		value := want
		rest = text[start+len(value) : lineEnd(text, start+len(value))]
		end = min(start+len(value)+len(rest)+1, len(text))
	}
	after := strings.Repeat("\n", blank) + text[end:]

	var out string
	if block, ok := literalBlockFor(content, flow); ok {
		header, body := block(strings.Repeat(" ", keyColumn(text[lineStart:start])+2))
		out = text[:start] + header + rest + "\n" + body + after
	} else {
		scalar, err := scalarFor(content, flow)
		if err != nil {
			return nil, fmt.Errorf("yamledit: %q: %w", yamlPath, err)
		}
		out = text[:start] + scalar + rest + "\n" + after
	}
	// What was written must read back as content; never leave a file that
	// does not.
	if got, err := readValue([]byte(out), docIndex, ctx.path); err != nil || got != content {
		return nil, fmt.Errorf("yamledit: %q: cannot write the value so that it reads back the same", yamlPath)
	}
	if err := checkOthers(data, []byte(out), docIndex); err != nil {
		return nil, &EditError{yamlPath, docIndex, err.Error()}
	}
	return []byte(out), nil
}

func anchorName(n *ast.AnchorNode) string { return n.Name.GetToken().Value }

// hasAlias reports whether an alias in doc reads the value of anchor. An
// alias reads the last anchor of its name before it.
func hasAlias(doc ast.Node, anchor *ast.AnchorNode) bool {
	v := &aliasFinder{anchor: anchor}
	ast.Walk(v, doc)
	return v.found
}

type aliasFinder struct {
	anchor        *ast.AnchorNode
	active, found bool // active: an alias of the name reads anchor here
}

func (f *aliasFinder) Visit(node ast.Node) ast.Visitor {
	switch n := node.(type) {
	case *ast.AnchorNode:
		if anchorName(n) == anchorName(f.anchor) {
			f.active = n == f.anchor
		}
	case *ast.AliasNode:
		if f.active && n.Value.GetToken().Value == anchorName(f.anchor) {
			f.found = true
		}
	}
	return f
}

// readValue reads the value at path in document docIndex of data.
func readValue(data []byte, docIndex int, path *goyaml.Path) (any, error) {
	file, at, err := parseDocument(data, docIndex)
	if err != nil {
		return nil, err
	}
	node, err := path.FilterNode(file.Docs[at].Body)
	if err != nil || node == nil {
		return nil, fmt.Errorf("not found")
	}
	var v any
	if err := goyaml.NodeToValue(node, &v); err != nil {
		return nil, err
	}
	return v, nil
}

// yamlSpace is the white space YAML separates tokens with: unlike
// strings.TrimSpace, it leaves other Unicode spaces, which are content.
const yamlSpace = " \t\r\n"

// blockLines returns the lines of a block scalar's text in the file, each
// with its newline, and how many of them are blank (spaces only) at the end.
// The parser's text runs on to the indentation of the line after the block,
// which is not one of its lines.
func blockLines(origin string) (string, int) {
	if i := strings.LastIndex(origin, "\n"); i >= 0 && strings.Trim(origin[i+1:], " \t") == "" {
		origin = origin[:i+1]
	}
	blank := 0
	for line := range strings.SplitSeq(strings.TrimSuffix(origin, "\n"), "\n") {
		if strings.Trim(line, " \t") == "" {
			blank++
		} else {
			blank = 0
		}
	}
	if origin == "" {
		blank = 0
	}
	return origin, blank
}

// offsetOf returns the byte offset in text of a parser position (1-based
// line, and column in characters).
func offsetOf(text string, pos *token.Position) (int, error) {
	at := 0
	for line := 1; line < pos.Line; line++ {
		i := strings.IndexByte(text[at:], '\n')
		if i < 0 {
			return 0, fmt.Errorf("line %d is past the end", pos.Line)
		}
		at += i + 1
	}
	for col := 1; col < pos.Column; col++ {
		if at >= len(text) || text[at] == '\n' {
			return 0, fmt.Errorf("column %d is past the end of line %d", pos.Column, pos.Line)
		}
		_, size := utf8.DecodeRuneInString(text[at:])
		at += size
	}
	return at, nil
}

// locate returns the byte offset in text of the token tk, whose source text
// is want. The parser's column has been off for some layouts: goccy/go-yaml
// reports a plain scalar followed by spaces at its end, a value after a tab
// at the tab, and a value after a tag one column short. The fork this module
// uses fixes those, and this stays for any layout still off: when want is
// not at that position, it is looked for right after the token before it on
// the same line (the ':' of the key, the '-' of the entry, or the tag), past the
// spaces and tabs between them. That token's position is right in these
// layouts, and taking the first thing after it never finds a key or another
// value that happens to have the same text.
func locate(text string, tk *token.Token, want string) (int, error) {
	start, err := offsetOf(text, tk.Position)
	if err == nil && strings.HasPrefix(text[start:], want) {
		return start, nil
	}
	if prev := tk.Prev; prev != nil && prev.Position != nil && prev.Position.Line == tk.Position.Line {
		if at, perr := offsetOf(text, prev.Position); perr == nil && strings.HasPrefix(text[at:], prev.Value) {
			at += len(prev.Value)
			for at < len(text) && (text[at] == ' ' || text[at] == '\t') {
				at++
			}
			if strings.HasPrefix(text[at:], want) {
				return at, nil
			}
		}
	}
	if err != nil {
		return 0, err
	}
	return 0, fmt.Errorf("cannot locate the value")
}

// lineEnd returns the offset of the newline ending the line at i, or the
// end of text.
func lineEnd(text string, i int) int {
	if j := strings.IndexByte(text[i:], '\n'); j >= 0 {
		return i + j
	}
	return len(text)
}

// inFlow reports whether target is inside a flow mapping or sequence
// under node, where a block scalar cannot be written.
func inFlow(node, target ast.Node, flow bool) bool {
	if node == nil {
		return false
	}
	if node == target {
		return flow
	}
	switch n := node.(type) {
	case *ast.MappingNode:
		for _, v := range n.Values {
			if inFlow(v, target, flow || n.IsFlowStyle) {
				return true
			}
		}
	case *ast.MappingValueNode:
		return inFlow(n.Value, target, flow)
	case *ast.SequenceNode:
		for _, v := range n.Values {
			if inFlow(v, target, flow || n.IsFlowStyle) {
				return true
			}
		}
	case *ast.AnchorNode:
		return inFlow(n.Value, target, flow)
	case *ast.TagNode:
		return inFlow(n.Value, target, flow)
	}
	return false
}

// keyColumn returns the column of the key on a line up to its value, e.g.
// 4 for "  - content: " and 6 for "      content: ".
func keyColumn(line string) int {
	i := 0
	for i < len(line) {
		switch {
		case line[i] == ' ':
			i++
		case line[i] == '-' && i+1 < len(line) && line[i+1] == ' ':
			i += 2
		default:
			return i
		}
	}
	return i
}

// literalBlockFor returns a function writing content as a literal block
// with its lines indented by indent, or false when a literal block cannot
// hold content as it is: in a flow collection, without a newline, with a
// first line starting with whitespace (it would be read as indentation), with
// a carriage return or another control character YAML does not keep, with
// more than one trailing newline (keeping them would also take in blank
// lines that follow the value), or without a trailing newline but with
// whitespace at the end.
func literalBlockFor(content string, flow bool) (func(indent string) (string, string), bool) {
	text := strings.TrimSuffix(content, "\n")
	if flow || text == "" || !strings.Contains(content, "\n") || strings.HasSuffix(text, "\n") {
		return nil, false
	}
	if first := strings.TrimLeft(text, "\n"); strings.HasPrefix(first, " ") || strings.HasPrefix(first, "\t") {
		return nil, false
	}
	for _, r := range text {
		if r != '\n' && r != '\t' && r != ' ' && !unicode.IsPrint(r) {
			return nil, false
		}
	}
	if !utf8.ValidString(text) {
		return nil, false
	}
	header := "|"
	if text == content {
		// go-yaml strips trailing spaces from the last line of a
		// strip-chomped block when it reads it back.
		if strings.HasSuffix(text, " ") || strings.HasSuffix(text, "\t") {
			return nil, false
		}
		header = "|-"
	}
	return func(indent string) (string, string) {
		var b strings.Builder
		for line := range strings.SplitSeq(text, "\n") {
			if line != "" {
				b.WriteString(indent + line)
			}
			b.WriteString("\n")
		}
		return header, b.String()
	}, true
}

// scalarFor returns content as a plain scalar when go-yaml writes one
// that reads back as content, and as a double-quoted scalar otherwise.
func scalarFor(content string, flow bool) (string, error) {
	if !utf8.ValidString(content) {
		return "", fmt.Errorf("content is not valid UTF-8")
	}
	// go-yaml writes control characters unquoted, which YAML does not allow.
	// A tab is allowed, and quoted too: as it is, it looks like spaces, and
	// gh-infra v0.26.0 and earlier read the value without it.
	plain := !flow && !strings.ContainsFunc(content, func(r rune) bool { return !unicode.IsPrint(r) && r != ' ' })
	if plain {
		if b, err := goyaml.Marshal(content); err == nil {
			s := strings.TrimSuffix(string(b), "\n")
			var back any
			if !strings.Contains(s, "\n") && goyaml.Unmarshal([]byte(s), &back) == nil && back == content {
				return s, nil
			}
		}
	}
	return strconv.Quote(content), nil
}

// Merge merges a mapping node at yamlPath in the given document. This is useful
// for updating only changed fields while preserving untouched siblings.
// A key with no value, or with {}, is taken as an empty mapping.
func Merge(data []byte, docIndex int, yamlPath string, value any, opts ...goyaml.EncodeOption) ([]byte, error) {
	ctx, err := newSimplePathContext(data, docIndex, yamlPath)
	if err != nil {
		return nil, err
	}
	base, err := ctx.path.FilterNode(ctx.targetDoc.Body)
	if err != nil {
		return nil, fmt.Errorf("yamledit: merge at %q in doc %d: %w", yamlPath, docIndex, err)
	}
	if parent, key, ok := splitLastKey(yamlPath); ok && isEmptyMapping(base) {
		// Nothing is there to merge into or to take the layout from, so
		// the value is written anew under its key.
		return Merge(data, docIndex, parent, goyaml.MapSlice{{Key: key, Value: value}}, opts...)
	}
	target, ok := base.(*ast.MappingNode)
	if !ok {
		return nil, &EditError{yamlPath, docIndex, strings.TrimPrefix(yamlPath, "$.") + " is not a plain mapping"}
	}
	if target.IsFlowStyle {
		// A block cannot be written inside braces.
		opts = flowStyle(opts)
	}
	valueNode, err := marshalToNode(value, opts...)
	if err != nil {
		return nil, err
	}
	own := map[string]bool{}
	for _, v := range target.Values {
		own[mappingKeyName(v)] = true
	}
	if src, ok := valueNode.(*ast.MappingNode); ok {
		// ast.Merge matches keys by their text, quotes included.
		for _, v := range src.Values {
			matchQuotes(v, findMappingValue(target, mappingKeyName(v)))
		}
	}
	if err := ast.Merge(target, valueNode); err != nil {
		return nil, fmt.Errorf("yamledit: merge at %q in doc %d: %w", yamlPath, docIndex, err)
	}
	want, err := wantedValue(value)
	if err != nil {
		return nil, err
	}
	fields, ok := want.(map[string]any)
	if !ok {
		return nil, fmt.Errorf("yamledit: merge at %q: value is not a mapping", yamlPath)
	}
	var inherited string // a key to write that a merge key gives already
	out, err := ctx.checked(data, ctx.bytes(), func(old any, _ bool) (any, bool) {
		merged := maps.Clone(fields)
		if old, ok := old.(map[string]any); ok {
			for _, k := range slices.Sorted(maps.Keys(fields)) {
				if _, exists := old[k]; exists && !own[k] {
					inherited = k
				}
			}
			merged = maps.Clone(old)
			maps.Copy(merged, fields)
		}
		return merged, true
	})
	if inherited != "" {
		// The check reads into a map, which takes such a key twice. The
		// manifest parser reads into a struct, which refuses it.
		at := strings.TrimPrefix(strings.TrimPrefix(yamlPath+"."+inherited, "$"), ".")
		return nil, &EditError{yamlPath, docIndex, at + " comes from a merge key (<<)"}
	}
	return out, err
}

// Append adds value at the end of the sequence at yamlPath.
func Append(data []byte, docIndex int, yamlPath string, value any, opts ...goyaml.EncodeOption) ([]byte, error) {
	ctx, err := newSimplePathContext(data, docIndex, yamlPath)
	if err != nil {
		return nil, err
	}
	node, err := ctx.path.FilterNode(ctx.targetDoc.Body)
	if err != nil {
		return nil, fmt.Errorf("yamledit: append at %q in doc %d: %w", yamlPath, docIndex, err)
	}
	target, ok := node.(*ast.SequenceNode)
	if !ok {
		return nil, &EditError{yamlPath, docIndex, strings.TrimPrefix(yamlPath, "$.") + " is not a plain list"}
	}
	if target.IsFlowStyle {
		opts = flowStyle(opts)
	}
	valueNode, err := marshalToNode([]any{value}, opts...)
	if err != nil {
		return nil, err
	}
	want, err := wantedValue(value)
	if err != nil {
		return nil, err
	}
	if err := ast.Merge(target, valueNode); err != nil {
		return nil, fmt.Errorf("yamledit: append at %q in doc %d: %w", yamlPath, docIndex, err)
	}
	return ctx.checked(data, ctx.bytes(), func(old any, _ bool) (any, bool) {
		items, _ := old.([]any)
		return append(slices.Clone(items), want), true
	})
}

// checked returns out, the file after the edit, when it holds what it
// should: see checkEdit. change makes the new value at the path of the edit.
func (c *simplePathContext) checked(data, out []byte, change func(old any, exists bool) (any, bool)) ([]byte, error) {
	check := func(out []byte) error {
		return checkEdit(data, out, c.docIndex, func(doc any) (any, error) {
			return changeAt(doc, c.segs, change)
		})
	}
	if !bytes.HasSuffix(data, []byte("\n")) {
		// The printer adds a line break at the end of the file, which a
		// block scalar there would gain. It stays only where it is needed.
		if trimmed := bytes.TrimSuffix(out, []byte("\n")); check(trimmed) == nil {
			return trimmed, nil
		}
	}
	if err := check(out); err != nil {
		return nil, &EditError{c.yamlPath, c.docIndex, err.Error()}
	}
	return out, nil
}

// matchQuotes gives the key of v the quotes of old's.
func matchQuotes(v, old *ast.MappingValueNode) {
	if old == nil {
		return
	}
	key, ok := v.Key.(*ast.StringNode)
	oldKey, okOld := old.Key.(*ast.StringNode)
	if !ok || !okOld {
		return
	}
	k, tk := *key, *key.Token
	tk.Type = oldKey.Token.Type
	k.Token = &tk
	v.Key = &k
}

// isEmptyMapping reports whether node is {} or a value left out.
func isEmptyMapping(node ast.Node) bool {
	switch n := node.(type) {
	case *ast.NullNode:
		return true
	case *ast.MappingNode:
		return len(n.Values) == 0
	}
	return false
}

// splitLastKey splits a path into its parent's and its last key.
func splitLastKey(yamlPath string) (parent, key string, ok bool) {
	i := strings.LastIndex(yamlPath, ".")
	if i < 0 || strings.HasSuffix(yamlPath, "]") {
		return "", "", false
	}
	return yamlPath[:i], yamlPath[i+1:], true
}

// Delete removes the node at yamlPath in the specified document.
// If the deletion leaves parent mappings empty, those parents are pruned too.
func Delete(data []byte, docIndex int, yamlPath string) ([]byte, error) {
	ctx, err := newSimplePathContext(data, docIndex, yamlPath)
	if err != nil {
		return nil, err
	}
	if len(ctx.segs) == 0 {
		return nil, fmt.Errorf("yamledit: invalid path %q", yamlPath)
	}

	type parentRef struct {
		node  *ast.MappingNode
		key   string
		child ast.Node
	}

	current := ctx.targetDoc.Body
	var parents []parentRef

	for i, seg := range ctx.segs[:len(ctx.segs)-1] {
		mapping, ok := current.(*ast.MappingNode)
		if !ok {
			return nil, fmt.Errorf("yamledit: path %q traverses non-mapping node at segment %d", yamlPath, i)
		}
		mv := findMappingValue(mapping, seg.key)
		if mv == nil {
			return data, nil
		}
		child := mv.Value
		if seg.hasIndex {
			seq, ok := child.(*ast.SequenceNode)
			if !ok || seg.index >= len(seq.Values) {
				return data, nil
			}
			child = seq.Values[seg.index]
		}
		parents = append(parents, parentRef{node: mapping, key: seg.key, child: child})
		current = child
	}

	last := ctx.segs[len(ctx.segs)-1]
	mapping, ok := current.(*ast.MappingNode)
	if !ok {
		return nil, fmt.Errorf("yamledit: path %q traverses non-mapping node at final parent", yamlPath)
	}
	remove := func(any, bool) (any, bool) { return nil, false }
	if !deleteMappingKey(mapping, last.key) {
		// The key may still come from a merge key (<<), which is refused.
		return ctx.checked(data, data, remove)
	}

	for i, p := range slices.Backward(parents) {
		if childMap, ok := p.child.(*ast.MappingNode); ok && len(childMap.Values) == 0 {
			deleteMappingKey(parents[i].node, parents[i].key)
			ctx.segs = ctx.segs[:len(ctx.segs)-1]
			continue
		}
		break
	}

	return ctx.checked(data, ctx.bytes(), remove)
}

// Exists reports whether yamlPath exists in the given document.
func Exists(data []byte, docIndex int, yamlPath string) (bool, error) {
	ctx, err := newSimplePathContext(data, docIndex, yamlPath)
	if err != nil {
		return false, err
	}

	current := ctx.targetDoc.Body
	for _, seg := range ctx.segs {
		mapping, ok := current.(*ast.MappingNode)
		if !ok {
			return false, nil
		}
		mv := findMappingValue(mapping, seg.key)
		if mv == nil {
			return false, nil
		}
		current = mv.Value
		if seg.hasIndex {
			seq, ok := current.(*ast.SequenceNode)
			if !ok || seg.index >= len(seq.Values) {
				return false, nil
			}
			current = seq.Values[seg.index]
		}
	}
	return true, nil
}

type pathContext struct {
	file      *ast.File
	targetDoc *ast.DocumentNode
	path      *goyaml.Path
	yamlPath  string
	docIndex  int // as the manifest parser counts
	fileIndex int // of targetDoc in file.Docs
}

func newPathContext(data []byte, docIndex int, yamlPath string) (*pathContext, error) {
	file, at, err := parseDocument(data, docIndex)
	if err != nil {
		return nil, err
	}
	path, err := goyaml.PathString(yamlPath)
	if err != nil {
		return nil, fmt.Errorf("yamledit: invalid path %q: %w", yamlPath, err)
	}
	return &pathContext{
		file:      file,
		targetDoc: file.Docs[at],
		path:      path,
		yamlPath:  yamlPath,
		docIndex:  docIndex,
		fileIndex: at,
	}, nil
}

func (c *pathContext) tmpFile() *ast.File {
	return &ast.File{Docs: []*ast.DocumentNode{c.targetDoc}}
}

func (c *pathContext) bytes() []byte {
	c.file.Docs[c.fileIndex] = c.targetDoc
	return []byte(c.file.String())
}

type simplePathContext struct {
	*pathContext
	segs []pathSegment
}

func newSimplePathContext(data []byte, docIndex int, yamlPath string) (*simplePathContext, error) {
	ctx, err := newPathContext(data, docIndex, yamlPath)
	if err != nil {
		return nil, err
	}
	segs, err := parseSimplePath(yamlPath)
	if err != nil {
		return nil, err
	}
	return &simplePathContext{pathContext: ctx, segs: segs}, nil
}

// parseDocument parses data and returns where in the file's Docs document
// docIndex is. The YAML parser counts documents otherwise than the manifest
// parser: it counts empty ones, and ends one at "..." too. Both split at
// "---", so the document is found by how many of these are before it. Lines
// would not do, as the YAML parser counts some CRLF line breaks twice.
func parseDocument(data []byte, docIndex int) (*ast.File, int, error) {
	file, err := parser.ParseBytes(data, parser.ParseComments)
	if err != nil {
		return nil, 0, fmt.Errorf("yamledit: parse: %w", err)
	}
	if docs := documents(data); docIndex >= 0 && docIndex < len(docs) {
		if at := docAfter(file, data, docs[docIndex].separators); at >= 0 {
			return file, at, nil
		}
	}
	return nil, 0, &EditError{DocIndex: docIndex, Reason: fmt.Sprintf("document %d of the file cannot be found", docIndex+1)}
}

// docAfter returns where in file.Docs the first document with content after n
// separators is, or -1. It finds none when the YAML parser does not see the
// same separators as the manifest parser, which also splits at "----".
func docAfter(file *ast.File, data []byte, n int) int {
	seen, found := 0, -1
	if bytes.HasPrefix(data, []byte("---")) {
		seen = -1 // it starts the first document, and separates nothing
	}
	for i, d := range file.Docs {
		if d.Start != nil {
			seen++
		}
		if _, comment := d.Body.(*ast.CommentGroupNode); seen == n && found < 0 && d.Body != nil && !comment {
			found = i
		}
	}
	if seen != bytes.Count(data, []byte("\n---")) {
		return -1
	}
	return found
}

func marshalToNode(value any, opts ...goyaml.EncodeOption) (ast.Node, error) {
	valueBytes, err := goyaml.MarshalWithOptions(value, opts...)
	if err != nil {
		return nil, fmt.Errorf("yamledit: marshal value: %w", err)
	}
	valueFile, err := parser.ParseBytes(valueBytes, 0)
	if err != nil {
		return nil, &EditError{Reason: "the new value cannot be written as YAML there"}
	}
	if len(valueFile.Docs) == 0 || valueFile.Docs[0].Body == nil {
		return nil, fmt.Errorf("yamledit: marshaled value produced empty AST")
	}
	return valueFile.Docs[0].Body, nil
}

type pathSegment struct {
	key      string
	hasIndex bool
	index    int
}

func parseSimplePath(yamlPath string) ([]pathSegment, error) {
	if yamlPath == "$" {
		return nil, nil
	}
	if !strings.HasPrefix(yamlPath, "$.") {
		return nil, fmt.Errorf("yamledit: unsupported path %q", yamlPath)
	}
	parts := strings.Split(strings.TrimPrefix(yamlPath, "$."), ".")
	segs := make([]pathSegment, 0, len(parts))
	for _, part := range parts {
		if part == "" {
			return nil, fmt.Errorf("yamledit: invalid path %q", yamlPath)
		}
		seg := pathSegment{key: part}
		if idx := strings.Index(part, "["); idx >= 0 {
			if !strings.HasSuffix(part, "]") {
				return nil, fmt.Errorf("yamledit: invalid indexed path segment %q", part)
			}
			n, err := strconv.Atoi(part[idx+1 : len(part)-1])
			if err != nil {
				return nil, fmt.Errorf("yamledit: invalid index in path segment %q: %w", part, err)
			}
			seg.key = part[:idx]
			seg.hasIndex = true
			seg.index = n
		}
		segs = append(segs, seg)
	}
	return segs, nil
}

func findMappingValue(node *ast.MappingNode, key string) *ast.MappingValueNode {
	for _, value := range node.Values {
		if mappingKeyName(value) == key {
			return value
		}
	}
	return nil
}

func deleteMappingKey(node *ast.MappingNode, key string) bool {
	for i, value := range node.Values {
		if mappingKeyName(value) != key {
			continue
		}
		node.Values = append(node.Values[:i], node.Values[i+1:]...)
		return true
	}
	return false
}

func mappingKeyName(value *ast.MappingValueNode) string {
	if s, ok := value.Key.(*ast.StringNode); ok {
		return s.Value
	}
	s := strings.TrimSpace(value.Key.String())
	return strings.TrimSuffix(s, ":")
}
