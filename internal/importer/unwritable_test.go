package importer

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"reflect"
	"slices"
	"strings"
	"testing"

	"github.com/babarot/gh-infra/internal/fileset"
	"github.com/babarot/gh-infra/internal/manifest"
	"github.com/babarot/gh-infra/internal/repository"
)

const otherRepo = "apiVersion: gh-infra/v1\nkind: Repository\nmetadata:\n  owner: o\n  name: other\nspec:\n"

// importInto imports current into the manifest of o/r at path and writes it.
func importInto(t *testing.T, path string, current *repository.CurrentState) RepoResult {
	t.Helper()
	parsed, err := manifest.ParseAll(path)
	if err != nil {
		t.Fatalf("the manifest cannot be read: %v", err)
	}
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	m := FindMatches(parsed, "o/r")
	input := DiffInput{
		Repos:           append(m.Repositories, m.RepositorySets...),
		Imported:        repository.ToManifest(context.Background(), current, manifest.NewResolver(rtRunner{})),
		ManifestBytes:   map[string][]byte{path: data},
		Unread:          current.Unread,
		DisabledActions: disabledActions(current),
		PlanLeaves:      planLeaves(context.Background(), current, manifest.NewResolver(rtRunner{})),
	}
	diff := DiffRepository
	if len(m.RepositorySets) > 0 {
		diff = DiffRepositorySet
	}
	result, err := diff(input)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := Write(&Result{ManifestEdits: result.ManifestEdits}); err != nil {
		t.Fatal(err)
	}
	return result
}

func tempManifest(t *testing.T, content string) string {
	t.Helper()
	path := filepath.Join(t.TempDir(), "m.yaml")
	if err := os.WriteFile(path, []byte(content), 0o644); err != nil {
		t.Fatal(err)
	}
	return path
}

func warnedFields(r RepoResult) []string {
	var out []string
	for _, w := range r.Warnings {
		out = append(out, w.Field)
	}
	return out
}

// However a manifest is laid out and whatever GitHub holds, import leaves a
// manifest that can be read, with every other repository as it was, and a
// second import finds nothing but what the first one said it left out.
func TestImport_NeverDamagesAManifest(t *testing.T) {
	const head = "apiVersion: gh-infra/v1\nkind: Repository\nmetadata: {owner: o, name: r}\n"
	const set = "apiVersion: gh-infra/v1\nkind: RepositorySet\nmetadata: {owner: o}\ndefaults:\n  spec:\n    visibility: public\nrepositories:\n  - name: s\n"
	layouts := map[string]string{
		"block":                  head + "spec:\n  description: old\n  variables:\n    - name: K\n      value: v\n",
		"flow":                   head + "spec: {description: old, variables: [{name: K, value: v}]}\n",
		"flow inside block":      head + "spec:\n  features: {wiki: false}\n",
		"empty braces":           head + "spec: {}\n",
		"no spec value":          head + "spec:\n",
		"no value":               head + "spec:\n  merge_strategy:\n  features:\n",
		"quoted keys":            head + "\"spec\":\n  \"description\": old\n  'features':\n    \"wiki\": false\n",
		"anchored spec":          head + "spec: &s\n  description: old\n",
		"anchored value":         head + "spec:\n  description: &d old\n  homepage: *d\n",
		"merge key":              head + "spec:\n  <<: &c\n    description: old\n    features:\n      wiki: false\n  topics: [a]\n",
		"set entry, merge key":   set + "    spec: &c\n      description: old\n      features:\n        wiki: false\n  - name: r\n    spec:\n      <<: *c\n      topics: [a]\n",
		"ends with block scalar": head + "spec:\n  variables:\n    - name: K\n      value: |\n        l1\n        l2\n",
		"set entry":              set + "  - name: r\n    spec:\n      description: old\n",
		"set entry, braces":      set + "  - name: r\n    spec: {}\n",
		"set entry, no spec":     set + "  - name: r\n",
	}
	others := map[string]string{
		"alone":                   "%s",
		"before another":          "%s---\n" + otherRepo + "  description: two\n",
		"empty document":          "%s---\n---\n" + otherRepo + "  description: two\n",
		"single quotes":           "%s---\n" + otherRepo + "  description: 'one\n\n    two'\n",
		"no final line break":     "%s---\n" + otherRepo + "  variables:\n    - name: A\n      value: |\n        l1\n        l2",
		"after another":           otherRepo + "  description: two\n---\n%s",
		"after an empty document": otherRepo + "  description: two\n---\n---\n%s",
	}
	values := map[string]string{
		"plain": "x", "lines": "l1\nl2", "lines, final break": "l1\nl2\n", "tab": "a\tb", "crlf": "a\r\nb",
		"comma": "x, y", "brackets": "a [b] {c}", "question mark": "? x", "number": "1.10", "comment": "a # b",
	}
	for layoutName, layout := range layouts {
		for otherName, other := range others {
			for valueName, value := range values {
				// Every value next to one document is enough; the others
				// get one of each kind.
				if otherName != "before another" && !slices.Contains([]string{"plain", "lines", "tab"}, valueName) {
					continue
				}
				t.Run(layoutName+"/"+otherName+"/"+valueName, func(t *testing.T) {
					t.Parallel()
					path := tempManifest(t, fmt.Sprintf(other, layout))
					before, err := manifest.ParseAll(path)
					if err != nil {
						t.Fatal(err)
					}
					current := rtState()
					current.Variables = map[string]string{"K": value}

					first := importInto(t, path, current)
					// Nothing can be written under an anchor, nor, as the last
					// of a document that another follows, a value that ends
					// with a line break. Everything else is written.
					refused := layoutName == "anchored spec" || valueName == "lines, final break"
					if !refused && slices.Contains(warnedFields(first), "variables") {
						t.Errorf("the variable was not written: %+v", first.Warnings)
					}
					after, err := manifest.ParseAll(path)
					if err != nil {
						t.Fatalf("the manifest cannot be read after the import: %v", err)
					}
					if len(after.Repositories) != len(before.Repositories) {
						t.Fatalf("%d repositories, was %d", len(after.Repositories), len(before.Repositories))
					}
					for i, repo := range before.Repositories {
						if repo.Metadata.Name != "r" && !reflect.DeepEqual(repo, after.Repositories[i]) {
							t.Errorf("%s changed: %+v, was %+v", repo.Metadata.Name, after.Repositories[i].Spec, repo.Spec)
						}
					}

					second := importInto(t, path, current)
					if len(second.Diffs) > 0 {
						t.Errorf("a second import still writes %+v", second.Diffs)
					}
					for _, field := range warnedFields(second) {
						if !slices.Contains(warnedFields(first), field) {
							t.Errorf("only the second import says that %s could not be written", field)
						}
					}
				})
			}
		}
	}
}

// A setting that cannot be written is left as it is and named, with a
// reason, and the others are written.
func TestDiffRepository_LeavesOutWhatCannotBeWritten(t *testing.T) {
	path := tempManifest(t, "apiVersion: gh-infra/v1\nkind: Repository\nmetadata: {owner: o, name: r}\nspec:\n  description: old\n  variables:\n    - name: K\n      value: v\n")
	current := rtState()
	// Refused only while the YAML library writes such a value wrong (its
	// README lists it). Once it does not, this test needs another value that
	// cannot be written.
	current.Variables = map[string]string{"K": "l1\nl2  \n"}
	result := importInto(t, path, current)

	if len(result.Warnings) != 1 || result.Warnings[0].Field != "variables" ||
		result.Warnings[0].Message != "could not be written (spec.variables[0].value would be read as another value); left as in the manifest" ||
		result.Warnings[0].Target != "o/r" || result.Warnings[0].SourcePath != path {
		t.Errorf("warnings = %+v", result.Warnings)
	}
	for _, d := range result.Diffs {
		if strings.HasPrefix(d.Field, "variables") {
			t.Errorf("the plan shows %s, which is not written", d.Field)
		}
	}
	data, _ := os.ReadFile(path)
	if got := string(data); !strings.Contains(got, "description: a repository\n") || !strings.Contains(got, "    - name: K\n      value: v\n") {
		t.Errorf("got\n%s", got)
	}
}

// The defaults of a set may leave a variable empty for the entries to fill
// in. An entry that no longer did would make the manifest invalid, so its
// variables are left as they are when GitHub lacks that one.
func TestDiffRepositorySet_KeepsVariablesTheDefaultsLeaveEmpty(t *testing.T) {
	const head = "apiVersion: gh-infra/v1\nkind: RepositorySet\nmetadata: {owner: o}\ndefaults:\n  spec:\n"
	const variables = head + "    variables:\n      - {name: A, value: \"\"}\nrepositories:\n  - name: r\n    spec:\n      variables:\n        - {name: A, value: v}\n"
	const environments = head + "    environments:\n      - name: e\n        variables:\n          - {name: A, value: \"\"}\nrepositories:\n  - name: r\n    spec:\n      environments:\n        - name: E\n          variables:\n            - {name: A, value: v}\n"
	env := func(name string, vars map[string]string) func(*repository.CurrentState) {
		return func(s *repository.CurrentState) {
			s.Environments = map[string]*repository.CurrentEnvironment{
				name: {Name: name, CanAdminsBypass: true, BranchPolicy: manifest.DeploymentBranchesAll, Variables: vars}}
		}
	}
	vars := func(vars map[string]string) func(*repository.CurrentState) {
		return func(s *repository.CurrentState) { s.Variables = vars }
	}
	for _, tt := range []struct {
		name, content, field string
		state                func(*repository.CurrentState)
		kept                 bool
	}{
		{"another variable", variables, "variables", vars(map[string]string{"B": "y"}), true},
		{"the variable", variables, "variables", vars(map[string]string{"A": "x", "B": "y"}), false},
		{"no variable", variables, "variables", vars(nil), false},
		{"another variable of an environment", environments, "environments", env("e", map[string]string{"B": "y"}), true},
		{"the variable of an environment", environments, "environments", env("e", map[string]string{"A": "x"}), false},
		{"another environment", environments, "environments", env("f", nil), true},
		{"no environment", environments, "environments", func(s *repository.CurrentState) { s.Environments = map[string]*repository.CurrentEnvironment{} }, false},
	} {
		t.Run(tt.name, func(t *testing.T) {
			path := tempManifest(t, tt.content)
			current := rtState()
			tt.state(current)

			result := importInto(t, path, current)

			if _, err := manifest.ParseAll(path); err != nil {
				t.Fatalf("the manifest cannot be read after the import: %v", err)
			}
			said := slices.ContainsFunc(result.Warnings, func(w RepoWarning) bool {
				return w.Field == tt.field && w.Target == "o/r" && w.SourcePath == path &&
					strings.Contains(w.Message, "could not be written (") && strings.Contains(w.Message, "A is empty in the defaults")
			})
			if said != tt.kept {
				t.Errorf("warnings = %+v, want one about A: %v", result.Warnings, tt.kept)
			}
			wrote := slices.ContainsFunc(result.Diffs, func(d FieldDiff) bool { return settingOf(d) == tt.field })
			if wrote == tt.kept {
				t.Errorf("diffs = %+v, want one of %s: %v", result.Diffs, tt.field, !tt.kept)
			}
			if !slices.ContainsFunc(result.Diffs, func(d FieldDiff) bool { return d.Field == "description" }) {
				t.Errorf("the description was not imported: %+v", result.Diffs)
			}
		})
	}
}

// When nothing can be written, no manifest is.
func TestDiffRepository_NothingWritable(t *testing.T) {
	path := tempManifest(t, "apiVersion: gh-infra/v1\nkind: Repository\nmetadata: {owner: o, name: r}\nspec: &s\n  description: old\n")
	result := importInto(t, path, rtState())
	if len(result.Diffs) > 0 || len(result.ManifestEdits) > 0 || !slices.Contains(warnedFields(result), "description") {
		t.Errorf("diffs = %+v, edits = %d, warnings = %v", result.Diffs, len(result.ManifestEdits), warnedFields(result))
	}
}

func updateChange(path string, suggested WriteMode, available ...WriteMode) Change {
	entry := manifest.FileEntry{}
	c := Change{
		Target: "o/r", Path: "a.txt", Type: fileset.ChangeUpdate,
		WriteCurrent: "old\n", PatchCurrent: "old\n", Desired: "new\n",
		ManifestPath: path, YAMLPath: "$.spec.files[0].content", PatchYAMLPath: "$.spec.files[0]",
		PatchContent: "--- a\n+++ b\n", PatchEntry: &entry, LocalTarget: "a.txt",
	}
	setWriteMetadata(&c, suggested, available...)
	return c
}

// An edit of the manifest that cannot be made is not offered. The change is
// then skipped by default, or for good when nothing is left to choose.
func TestDropUnwritableModes(t *testing.T) {
	// A patch cannot be added to an entry under an anchor, nor content
	// written that an alias reads too.
	bad := []byte("a: 1\n---\nspec:\n  files:\n    - &e\n      path: a.txt\n      content: &c old\n  commit_message: *c\n")
	good := []byte("a: 1\n---\n---\nspec:\n  files:\n    - path: a.txt\n      content: old\n")

	run := func(data []byte, c Change) Change {
		c.DocIndex = 1
		changes := []Change{c}
		dropUnwritableModes(changes, map[string][]byte{"m.yaml": data})
		return changes[0]
	}

	if c := run(good, updateChange("m.yaml", WritePatch, WriteInline, WritePatch)); c.Unwritable || c.DefaultSkipReason != "" || !c.SupportsMode(WriteInline) || !c.SupportsMode(WritePatch) {
		t.Errorf("writable change = %+v", c)
	}

	const reason = "the patch could not be written to the manifest: spec.files[0] is not a plain mapping"
	c := run(bad, updateChange("m.yaml", WritePatch, WriteSource, WritePatch))
	if c.Unwritable || c.DefaultSkipReason != reason || !c.SupportsMode(WriteSource) || c.SupportsMode(WritePatch) || c.Type != fileset.ChangeUpdate {
		t.Errorf("change with a mode left = %+v", c)
	}

	c = run(bad, updateChange("m.yaml", WritePatch, WriteInline, WritePatch))
	if !c.Unwritable || c.Reason != reason || c.EffectiveWriteMode() != WriteSkip || c.Type != fileset.ChangeNoOp {
		t.Errorf("change with no mode left = %+v", c)
	}

	// The mode left would change nothing, so there is nothing to choose.
	same := updateChange("m.yaml", WritePatch, WriteSource, WritePatch)
	same.WriteCurrent = same.Desired
	if c = run(bad, same); !c.Unwritable || c.Reason != reason {
		t.Errorf("change with a mode that changes nothing = %+v", c)
	}
}

// An edit that fails leaves every file as it was, also those before it.
func TestWrite_FailedEditWritesNothing(t *testing.T) {
	path := tempManifest(t, "spec:\n  files:\n    - path: a.txt\n")
	source := filepath.Join(filepath.Dir(path), "a.txt")
	if err := os.WriteFile(source, []byte("old\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	other := filepath.Join(filepath.Dir(path), "other.yaml")
	src := updateChange(path, WriteSource, WriteSource)
	src.LocalTarget = source
	inline := updateChange(path, WriteInline, WriteInline) // the entry has no content

	written, err := Write(&Result{
		ManifestEdits: map[string][]byte{other: []byte("a: 1\n")},
		FileChanges:   []Change{src, inline},
	})
	if err == nil || written.Wrote() {
		t.Fatalf("written = %+v, err = %v, want an error", written, err)
	}
	if data, _ := os.ReadFile(source); string(data) != "old\n" {
		t.Errorf("the source was written: %q", data)
	}
	if _, err := os.Stat(other); !os.IsNotExist(err) {
		t.Errorf("the other manifest was written")
	}
}
