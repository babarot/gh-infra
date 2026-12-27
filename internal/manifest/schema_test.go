package manifest

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"maps"
	"os"
	"path/filepath"
	"reflect"
	"slices"
	"sort"
	"strings"
	"testing"

	"github.com/babarot/go-yaml/v2"
	"github.com/santhosh-tekuri/jsonschema/v6"
)

var updateSchemaGolden = flag.Bool("update", false, "rewrite testdata/schema.golden.json")

const schemaFixtures = "testdata/schema"

func compileSchema(t *testing.T) *jsonschema.Schema {
	t.Helper()
	data, err := Schema()
	if err != nil {
		t.Fatal(err)
	}
	doc, err := jsonschema.UnmarshalJSON(bytes.NewReader(data))
	if err != nil {
		t.Fatal(err)
	}
	c := jsonschema.NewCompiler()
	c.DefaultDraft(jsonschema.Draft7)
	if err := c.AddResource("schema.json", doc); err != nil {
		t.Fatal(err)
	}
	s, err := c.Compile("schema.json")
	if err != nil {
		t.Fatalf("the schema is not valid draft-07: %v", err)
	}
	return s
}

// schemaValid validates a YAML document as an editor reads it: YAML types,
// so an unquoted 1 is a number even in a string field.
func schemaValid(t *testing.T, s *jsonschema.Schema, data []byte) error {
	t.Helper()
	var v any
	if err := yaml.Unmarshal(data, &v); err != nil {
		t.Fatalf("decode: %v", err)
	}
	j, err := json.Marshal(v)
	if err != nil {
		t.Fatalf("to JSON: %v\n%s", err, data)
	}
	inst, err := jsonschema.UnmarshalJSON(bytes.NewReader(j))
	if err != nil {
		t.Fatal(err)
	}
	return s.Validate(inst)
}

// parseAccepts reports whether gh-infra accepts the document, as validate
// does, with its local sources next to the fixtures.
func parseAccepts(t *testing.T, data []byte) error {
	t.Helper()
	return newParseDir(t).accepts(data)
}

// parseDir is a directory to parse documents in, one at a time.
type parseDir struct {
	t    *testing.T
	path string
}

func newParseDir(t *testing.T) parseDir {
	t.Helper()
	dir := t.TempDir()
	// Sources are relative to the manifest: link them in.
	src, err := filepath.Abs(filepath.Join(schemaFixtures, "src"))
	if err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(src, filepath.Join(dir, "src")); err != nil {
		t.Fatal(err)
	}
	return parseDir{t, filepath.Join(dir, "m.yaml")}
}

func (d parseDir) accepts(data []byte) error {
	d.t.Helper()
	if err := os.WriteFile(d.path, data, 0o644); err != nil {
		d.t.Fatal(err)
	}
	r := NewSourceResolver(func(context.Context, ...string) ([]byte, error) {
		return nil, errors.New("no GitHub in this test")
	})
	res, err := ParseAll(d.path, ParseOptions{Resolver: r, FailOnUnknown: true})
	if err != nil {
		return err
	}
	return res.Validate()
}

func fixtures(t *testing.T) map[string][]byte {
	t.Helper()
	paths, err := filepath.Glob(filepath.Join(schemaFixtures, "*.yaml"))
	if err != nil || len(paths) == 0 {
		t.Fatalf("no fixtures: %v", err)
	}
	out := map[string][]byte{}
	for _, p := range paths {
		data, err := os.ReadFile(p)
		if err != nil {
			t.Fatal(err)
		}
		out[filepath.Base(p)] = data
	}
	return out
}

func TestSchema_Golden(t *testing.T) {
	got, err := Schema()
	if err != nil {
		t.Fatal(err)
	}
	path := filepath.Join("testdata", "schema.golden.json")
	if *updateSchemaGolden {
		if err := os.WriteFile(path, got, 0o644); err != nil {
			t.Fatal(err)
		}
	}
	want, err := os.ReadFile(path)
	if err != nil {
		t.Fatalf("%v (run with -update to create it)", err)
	}
	if !bytes.Equal(got, want) {
		t.Errorf("schema differs from %s (run go test ./internal/manifest -run TestSchema_Golden -update to accept)", path)
	}
}

func TestSchema_FixturesAreValid(t *testing.T) {
	s := compileSchema(t)
	for name, data := range fixtures(t) {
		if err := parseAccepts(t, data); err != nil {
			t.Errorf("%s: gh-infra rejects the fixture: %v", name, err)
		}
		if err := schemaValid(t, s, data); err != nil {
			t.Errorf("%s: schema rejects the fixture: %v", name, err)
		}
	}
}

// TestSchema_FixturesCoverEveryField makes the fixtures set every field of
// every manifest type, so that TestSchema_NeverRejectsWhatGHInfraAccepts
// mutates each of them. A new field needs a value in a fixture.
func TestSchema_FixturesCoverEveryField(t *testing.T) {
	seen := map[string]bool{}
	for name, data := range fixtures(t) {
		var doc map[string]any
		if err := yaml.Unmarshal(data, &doc); err != nil {
			t.Fatal(err)
		}
		root := slices.IndexFunc(schemaRoots, func(r struct {
			kind string
			typ  reflect.Type
		}) bool {
			return r.kind == doc["kind"]
		})
		if root < 0 {
			t.Fatalf("%s: unknown kind %v", name, doc["kind"])
		}
		markFields(doc, schemaRoots[root].typ, seen)
	}
	var missing []string
	for _, root := range schemaRoots {
		walkFields(root.typ, map[reflect.Type]bool{}, func(key string) {
			if !seen[key] {
				missing = append(missing, key)
			}
		})
	}
	sort.Strings(missing)
	if missing = slices.Compact(missing); len(missing) > 0 {
		t.Errorf("no fixture in %s sets these fields:\n  %s", schemaFixtures, strings.Join(missing, "\n  "))
	}
}

func markFields(node any, t reflect.Type, seen map[string]bool) {
	for t.Kind() == reflect.Pointer {
		t = t.Elem()
	}
	switch t.Kind() {
	case reflect.Struct:
		m, ok := node.(map[string]any)
		if !ok {
			return
		}
		for f := range t.Fields() {
			name := yamlFieldName(f)
			if f.Tag.Get("yaml") == "-" {
				continue
			}
			if v, ok := m[name]; ok {
				seen[t.Name()+"."+name] = true
				markFields(v, f.Type, seen)
			}
		}
	case reflect.Slice:
		if l, ok := node.([]any); ok {
			for _, v := range l {
				markFields(v, t.Elem(), seen)
			}
		}
	}
}

func walkFields(t reflect.Type, visited map[reflect.Type]bool, fn func(string)) {
	for t.Kind() == reflect.Pointer || t.Kind() == reflect.Slice || t.Kind() == reflect.Map {
		t = t.Elem()
	}
	if t.Kind() != reflect.Struct || visited[t] {
		return
	}
	visited[t] = true
	for f := range t.Fields() {
		if f.Tag.Get("yaml") == "-" {
			continue
		}
		fn(t.Name() + "." + yamlFieldName(f))
		walkFields(f.Type, visited, fn)
	}
}

// TestSchema_NeverRejectsWhatGHInfraAccepts changes one place of a fixture
// at a time (a key left out, a scalar of another type or value, a block in
// another shape) and checks that the schema accepts every result gh-infra
// accepts. It leaves out what ADR-012 excepts: null values, quoted numbers
// and booleans, and the kind.
func TestSchema_NeverRejectsWhatGHInfraAccepts(t *testing.T) {
	s := compileSchema(t)
	for name, data := range fixtures(t) {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			var doc any
			if err := yaml.Unmarshal(data, &doc); err != nil {
				t.Fatal(err)
			}
			dir := newParseDir(t)
			var checked, accepted int
			for _, m := range mutations(doc, "") {
				out, err := yaml.Marshal(m.doc)
				if err != nil {
					t.Fatal(err)
				}
				checked++
				if dir.accepts(out) != nil || parserGap(m.desc) {
					continue
				}
				accepted++
				if err := schemaValid(t, s, out); err != nil {
					t.Errorf("with %s: gh-infra accepts it, the schema does not: %v\n%s", m.desc, err, out)
				}
			}
			t.Logf("%d mutations, %d accepted by gh-infra", checked, accepted)
		})
	}
}

// parserGap reports a mutation that gh-infra accepts but should reject, and
// the schema rightly rejects. TestSchema_ParserGaps pins each; remove an
// entry when gh-infra rejects it. None is left now.
func parserGap(string) bool {
	return false
}

type mutation struct {
	desc string
	doc  any
}

// mutationValues replace a scalar or a block. Each is a value gh-infra may
// accept in some field: an unquoted number or boolean in a string field, a
// bool for a block with a bool form, a string for a repository name.
var mutationValues = []any{7, 1.5, true, false, "", "zzz", "~ALL", map[string]any{}, []any{}}

func mutations(node any, path string) []mutation {
	var out []mutation
	switch n := node.(type) {
	case map[string]any:
		keys := make([]string, 0, len(n))
		for k := range n {
			keys = append(keys, k)
		}
		sort.Strings(keys)
		for _, k := range keys {
			p := path + "." + k
			if p == ".kind" {
				continue
			}
			without := cloneMap(n)
			delete(without, k)
			out = append(out, mutation{p + " left out", without})
			for _, v := range mutationValues {
				with := cloneMap(n)
				with[k] = v
				out = append(out, mutation{fmt.Sprintf("%s: %v", p, v), with})
			}
			for _, sub := range mutations(n[k], p) {
				with := cloneMap(n)
				with[k] = sub.doc
				out = append(out, mutation{sub.desc, with})
			}
		}
	case []any:
		for i := range n {
			p := fmt.Sprintf("%s[%d]", path, i)
			for _, v := range mutationValues {
				with := slices.Clone(n)
				with[i] = v
				out = append(out, mutation{fmt.Sprintf("%s: %v", p, v), with})
			}
			for _, sub := range mutations(n[i], p) {
				with := slices.Clone(n)
				with[i] = sub.doc
				out = append(out, mutation{sub.desc, with})
			}
		}
	}
	return out
}

func cloneMap(m map[string]any) map[string]any {
	return maps.Clone(m)
}

// TestSchema_Rejects checks that the schema catches common mistakes before
// validate does.
func TestSchema_Rejects(t *testing.T) {
	s := compileSchema(t)
	repo := func(spec string) string {
		return "apiVersion: gh-infra/v1\nkind: Repository\nmetadata: {name: a, owner: o}\nspec:\n" + spec
	}
	tests := map[string]string{
		"unknown kind":                     "apiVersion: gh-infra/v1\nkind: Repo\n",
		"no kind":                          "apiVersion: gh-infra/v1\n",
		"unknown field":                    repo("  homepag: x\n"),
		"unknown nested field":             repo("  features: {issue: true}\n"),
		"value outside the enum":           repo("  visibility: secret\n"),
		"actions without enabled":          repo("  actions: {allowed_actions: all}\n"),
		"selected_actions without allowed": repo("  actions: {enabled: true, selected_actions: {verified_allowed: true}}\n"),
		"pages source without legacy":      repo("  pages: {build_type: workflow, source: {branch: main}}\n"),
		"legacy pages without source":      repo("  pages: {build_type: legacy}\n"),
		"pull_request rule true":           repo("  rulesets: [{name: r, rules: {pull_request: true}}]\n"),
		"bypass actor without bypass_mode": repo("  rulesets: [{name: r, bypass_actors: [{role: admin}], rules: {}}]\n"),
		"unknown kind of FileSet field":    "kind: FileSet\nmetadata: {owner: o}\nspec: {repositories: [a], files: [{path: a, content: a}], via: email}\n",
		"unknown reconcile of an override": "kind: FileSet\nmetadata: {owner: o}\nspec: {repositories: [{name: a, overrides: [{path: a, reconcile: create-only}]}], files: [{path: a, content: a}]}\n",
	}
	for name, doc := range tests {
		t.Run(name, func(t *testing.T) {
			if parseAccepts(t, []byte(doc)) == nil && name != "unknown kind" && name != "no kind" {
				t.Fatalf("gh-infra accepts it; the case is wrong")
			}
			if schemaValid(t, s, []byte(doc)) == nil {
				t.Errorf("the schema accepts it")
			}
		})
	}
}

// TestSchema_EveryUnmarshalerIsKnown makes each manifest type whose
// UnmarshalYAML may accept another shape than its fields say which it is:
// one schemaOverride writes, or one that keeps the shape of its fields.
func TestSchema_EveryUnmarshalerIsKnown(t *testing.T) {
	known := map[reflect.Type]bool{}
	for _, typ := range append(slices.Clone(schemaOverridden), schemaPlainUnmarshalers...) {
		known[typ] = true
	}
	visited := map[reflect.Type]bool{}
	var visit func(reflect.Type)
	visit = func(typ reflect.Type) {
		for typ.Kind() == reflect.Pointer || typ.Kind() == reflect.Slice || typ.Kind() == reflect.Map {
			typ = typ.Elem()
		}
		if visited[typ] {
			return
		}
		visited[typ] = true
		for _, m := range []string{"UnmarshalYAML", "UnmarshalText", "UnmarshalJSON"} {
			if _, ok := reflect.PointerTo(typ).MethodByName(m); ok && !known[typ] {
				t.Errorf("%s has %s: add it to schemaOverride or schemaPlainUnmarshalers", typ, m)
			}
		}
		if typ.Kind() == reflect.Struct {
			for f := range typ.Fields() {
				if f.Tag.Get("yaml") != "-" {
					visit(f.Type)
				}
			}
		}
	}
	for _, root := range schemaRoots {
		visit(root.typ)
	}
	g := &schemaGen{defs: map[string]any{}, names: map[string]reflect.Type{}}
	for _, typ := range schemaOverridden {
		if _, ok := g.schemaOverride(typ); !ok {
			t.Errorf("%s is in schemaOverridden but schemaOverride does not write it", typ)
		}
	}
	for typ := range known {
		if !visited[typ] {
			t.Errorf("%s is listed but no manifest uses it", typ)
		}
	}
}

// TestSchema_ParserGaps pins what gh-infra accepts but should reject, and
// the schema rejects (ADR-012, decision 4). When gh-infra starts rejecting
// one, this test fails: remove the case, and its entry in parserGap.
func TestSchema_ParserGaps(t *testing.T) {
	s := compileSchema(t)
	tests := map[string]string{} // none is left now
	for name, doc := range tests {
		t.Run(name, func(t *testing.T) {
			if err := parseAccepts(t, []byte(doc)); err != nil {
				t.Fatalf("gh-infra rejects it now (%v): remove this case and its entry in parserGap", err)
			}
			if schemaValid(t, s, []byte(doc)) == nil {
				t.Errorf("the schema accepts it")
			}
		})
	}
}

// TestSchema_DeprecatedFieldsAreWarned keeps the deprecated tag the one
// place that says a field is deprecated: the schema marks it, and parsing
// warns about it with the tag's message. A tag on a type nothing warns for
// would mark a field the parser accepts silently.
func TestSchema_DeprecatedFieldsAreWarned(t *testing.T) {
	warned := map[reflect.Type]bool{
		reflect.TypeFor[RepositorySpec](): true, // repositoryWarnings
		reflect.TypeFor[FileSpec]():       true, // MigrateDeprecated
		reflect.TypeFor[FileSetSpec]():    true, // MigrateDeprecated
		reflect.TypeFor[FileEntry]():      true, // MigrateDeprecated
	}
	visited := map[reflect.Type]bool{}
	var visit func(reflect.Type)
	visit = func(typ reflect.Type) {
		for typ.Kind() == reflect.Pointer || typ.Kind() == reflect.Slice || typ.Kind() == reflect.Map {
			typ = typ.Elem()
		}
		if typ.Kind() != reflect.Struct || visited[typ] {
			return
		}
		visited[typ] = true
		for f := range typ.Fields() {
			if f.Tag.Get("yaml") == "-" {
				continue
			}
			if _, ok := f.Tag.Lookup("deprecated"); ok && !warned[typ] {
				t.Errorf("%s.%s has a deprecated tag, but nothing warns about it in %s", typ.Name(), yamlFieldName(f), typ.Name())
			}
			visit(f.Type)
		}
	}
	for _, root := range schemaRoots {
		visit(root.typ)
	}

	// label_sync is warned about with the tag's message.
	doc := "apiVersion: gh-infra/v1\nkind: Repository\nmetadata: {name: a, owner: o}\nspec:\n  label_sync: mirror\n"
	path := filepath.Join(t.TempDir(), "m.yaml")
	if err := os.WriteFile(path, []byte(doc), 0o644); err != nil {
		t.Fatal(err)
	}
	res, err := ParseAll(path)
	if err != nil {
		t.Fatal(err)
	}
	want := `"label_sync" is deprecated, use top-level "reconcile.labels" instead`
	if !slices.Contains(res.Warnings, want) {
		t.Errorf("warnings = %q, want %q", res.Warnings, want)
	}
}
