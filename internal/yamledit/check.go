package yamledit

import (
	"bytes"
	"fmt"
	"maps"
	"reflect"
	"slices"
	"strings"

	goyaml "github.com/babarot/go-yaml/v2"
)

// EditError is the error of an edit that is not made, since the file would
// not hold what it should afterwards: the edited value as given, and every
// other value and document as before.
type EditError struct {
	Path     string // YAML path of the edit
	DocIndex int
	Reason   string // one line, without any value of the file
}

func (e *EditError) Error() string {
	return fmt.Sprintf("yamledit: edit at %q in doc %d: %s", e.Path, e.DocIndex, e.Reason)
}

// checkEdit reports whether after is before with only document docIndex
// changed, to what change makes of its value. It reads the documents one by
// one, as the manifest parser does, and not as the YAML parser splits them,
// which would not notice a document that parser leaves out.
func checkEdit(before, after []byte, docIndex int, change func(doc any) (any, error)) error {
	old, updated := documents(before), documents(after)
	if len(old) != len(updated) {
		return fmt.Errorf("the file has %d documents and would have %d", len(old), len(updated))
	}
	if docIndex >= len(old) {
		return fmt.Errorf("document %d is not where the YAML parser has it", docIndex+1)
	}
	for i := range old {
		if i != docIndex && bytes.Equal(old[i].text, updated[i].text) {
			continue
		}
		want, err := decode(old[i].text)
		if err != nil {
			return fmt.Errorf("document %d cannot be read", i+1)
		}
		if i == docIndex {
			if want, err = change(want); err != nil {
				return err
			}
		}
		got, err := decode(updated[i].text)
		if err != nil {
			return fmt.Errorf("document %d would not be valid YAML", i+1)
		}
		if at, same := firstDifference("", want, got); !same {
			if i == docIndex {
				return fmt.Errorf("%s would be read as another value", at)
			}
			return fmt.Errorf("%s in document %d would change", at, i+1)
		}
	}
	return nil
}

// checkOthers reports whether after has every document but docIndex exactly as
// before has it, for an edit that replaces bytes in that one.
func checkOthers(before, after []byte, docIndex int) error {
	old, updated := documents(before), documents(after)
	if len(old) != len(updated) {
		return fmt.Errorf("the file has %d documents and would have %d", len(old), len(updated))
	}
	for i := range old {
		if i != docIndex && !bytes.Equal(old[i].text, updated[i].text) {
			return fmt.Errorf("document %d would change", i+1)
		}
	}
	return nil
}

// document is a document of a file, and how many separators are before it.
type document struct {
	text       []byte
	separators int
}

// documents splits data into its documents as the manifest parser does
// (splitDocuments): at each line starting with "---", leaving blank ones out.
// A document keeps its last line break, which a block scalar at its end is
// read with.
func documents(data []byte) []document {
	var docs []document
	separators := 0
	for start := 0; start < len(data); separators++ {
		end := len(data)
		if i := bytes.Index(data[start:], []byte("\n---")); i >= 0 {
			end = start + i + 1
		}
		part := data[start:end]
		if start > 0 {
			part = part[len("---"):]
		}
		if len(bytes.TrimSpace(part)) > 0 {
			docs = append(docs, document{part, separators})
		}
		start = end
	}
	return docs
}

func decode(data []byte) (any, error) {
	var v any
	err := goyaml.Unmarshal(data, &v)
	return v, err
}

// wantedValue returns value as it should read back. It goes through JSON
// style, which quotes and escapes every string, so that it does not share
// what plain and block scalars may lose.
func wantedValue(value any) (any, error) {
	b, err := goyaml.MarshalWithOptions(value, goyaml.JSON())
	if err != nil {
		return nil, err
	}
	return decode(b)
}

// firstDifference returns the path of the first value that differs.
func firstDifference(at string, want, got any) (string, bool) {
	switch w := want.(type) {
	case map[string]any:
		g, ok := got.(map[string]any)
		if !ok {
			return at, false
		}
		keys := maps.Clone(w)
		maps.Copy(keys, g)
		for _, k := range slices.Sorted(maps.Keys(keys)) {
			wv, inWant := w[k]
			gv, inGot := g[k]
			key := strings.TrimPrefix(at+"."+k, ".")
			if inWant != inGot {
				return key, false
			}
			if p, same := firstDifference(key, wv, gv); !same {
				return p, false
			}
		}
		return "", true
	case []any:
		g, ok := got.([]any)
		if !ok || len(w) != len(g) {
			return at, false
		}
		for i := range w {
			if p, same := firstDifference(fmt.Sprintf("%s[%d]", at, i), w[i], g[i]); !same {
				return p, false
			}
		}
		return "", true
	}
	return at, reflect.DeepEqual(want, got)
}

// changeAt returns doc with the value at segs replaced by what change makes
// of it, or removed when change returns false. It copies what it changes,
// since an alias shares its value with the anchor. exists is false for a key
// that is not there.
func changeAt(doc any, segs []pathSegment, change func(v any, exists bool) (any, bool)) (any, error) {
	if len(segs) == 0 {
		v, _ := change(doc, true)
		return v, nil
	}
	m, ok := doc.(map[string]any)
	if !ok {
		return nil, fmt.Errorf("%s is not in a mapping", segs[0].key)
	}
	m = maps.Clone(m)
	seg, rest := segs[0], segs[1:]
	child, exists := m[seg.key]
	if seg.hasIndex {
		seq, ok := child.([]any)
		if !ok || seg.index >= len(seq) {
			return nil, fmt.Errorf("%s has no item %d", seg.key, seg.index)
		}
		seq = slices.Clone(seq)
		v, err := changeAt(seq[seg.index], rest, change)
		if err != nil {
			return nil, err
		}
		seq[seg.index] = v
		m[seg.key] = seq
		return m, nil
	}
	if len(rest) > 0 {
		v, err := changeAt(child, rest, change)
		if err != nil {
			return nil, err
		}
		m[seg.key] = v
		return m, nil
	}
	if v, keep := change(child, exists); keep {
		m[seg.key] = v
	} else {
		delete(m, seg.key)
	}
	return m, nil
}
