package cmd

import (
	"context"
	"encoding/base64"
	"fmt"
	"strings"
	"testing"

	"github.com/babarot/gh-infra/internal/fileset"
	"github.com/babarot/gh-infra/internal/gh"
	"github.com/babarot/gh-infra/internal/manifest"
	"github.com/babarot/gh-infra/internal/ui"
)

// planFiles plans fileSets, each for o/r, against the files that exist there.
func planFiles(t *testing.T, exist map[string]string, fileSets ...*manifest.FileSet) []fileset.Change {
	t.Helper()
	mock := &gh.MockRunner{Responses: map[string][]byte{}, Errors: map[string]error{}}
	const contents = "api repos/o/r/contents/"
	for _, path := range []string{"a", "old", "new", "new2", "z"} {
		if content, ok := exist[path]; ok {
			mock.Responses[contents+path] = fmt.Appendf(nil, `{"content":%q,"encoding":"base64","sha":"s"}`, base64.StdEncoding.EncodeToString([]byte(content)))
		} else {
			mock.Errors[contents+path] = gh.ErrNotFound
		}
	}
	changes, err := fileset.NewProcessor(mock, nil).Plan(context.Background(), fileSets, "", nil)
	if err != nil {
		t.Fatalf("Plan: %v", err)
	}
	return changes
}

func fileSetOf(via string, files ...manifest.FileEntry) *manifest.FileSet {
	return &manifest.FileSet{
		Metadata: manifest.FileSetMetadata{Owner: "o"},
		Spec:     manifest.FileSetSpec{Via: via, Repositories: []manifest.FileSetRepository{{Name: "r"}}, Files: files},
	}
}

// skipEntries marks the viewer's entries at the given positions as skipped,
// writes the selection back, and returns what apply is left with.
func skipEntries(t *testing.T, changes []fileset.Change, positions ...int) string {
	t.Helper()
	shown := shownChanges(changes)
	entries := buildDiffEntries(shown)
	if len(entries) != len(shown) {
		t.Fatalf("%d entries for %d shown changes", len(entries), len(shown))
	}
	for _, i := range positions {
		entries[i].Action = "skip"
	}
	applySkipSelections(changes, shown, entries)
	var left []string
	for _, c := range changes {
		if c.Type != fileset.ChangeNoOp {
			left = append(left, string(c.Type)+" "+c.Path)
		}
	}
	return strings.Join(left, ", ")
}

func entryList(entries []ui.DiffEntry) string {
	var out []string
	for _, e := range entries {
		name := e.Path
		if e.From != "" {
			name = e.From + ">" + name
		}
		out = append(out, e.Icon+" "+name)
	}
	return strings.Join(out, ", ")
}

// A move is applied or skipped whole: its create and its delete never go one
// without the other.
func TestSkipMove(t *testing.T) {
	files := []manifest.FileEntry{
		{Path: "a", Content: "a\n"},
		{Path: "new", Content: "x\n", MovedFrom: "old"},
		{Path: "z", Content: "z\n"},
	}
	for _, tt := range []struct {
		name    string
		exist   map[string]string
		entries string
		left    []string // what is left after skipping each entry alone
	}{
		{"same content", map[string]string{"old": "x\n"}, "+ a, ~ old>new, + z",
			[]string{"create new, create z, delete old", "create a, create z", "create a, create new, delete old"}},
		{"changed content", map[string]string{"old": "before\n"}, "+ a, ~ old>new, + z",
			[]string{"create new, create z, delete old", "create a, create z", "create a, create new, delete old"}},
		// The plan shows two changes, and no selection loses the file.
		{"new path exists", map[string]string{"old": "x\n", "new": "stale\n"}, "+ a, ~ new, + z, - old",
			[]string{"update new, create z, delete old", "create a, create z, delete old", "create a, update new, delete old", "create a, update new, create z"}},
		{"old path gone", nil, "+ a, + new, + z",
			[]string{"create new, create z", "create a, create z", "create a, create new"}},
	} {
		for _, via := range []string{manifest.ViaPush, manifest.ViaPullRequest} {
			t.Run(tt.name+" via "+via, func(t *testing.T) {
				plan := func() []fileset.Change { return planFiles(t, tt.exist, fileSetOf(via, files...)) }
				if got := entryList(buildDiffEntries(shownChanges(plan()))); got != tt.entries {
					t.Fatalf("entries = %s, want %s", got, tt.entries)
				}
				if e := buildDiffEntries(shownChanges(plan()))[1]; e.Desired != "x\n" || (e.From != "" && e.Current != tt.exist["old"]) {
					t.Errorf("entry diffs %q to %q", e.Current, e.Desired)
				}
				for i, want := range tt.left {
					if got := skipEntries(t, plan(), i); got != want {
						t.Errorf("skip entry %d: left %s, want %s", i, got, want)
					}
				}
			})
		}
	}
}

// Two FileSets may move the same old path away. Skipping one's move leaves
// the other's whole.
func TestSkipMove_SharedOldPath(t *testing.T) {
	for i, want := range []string{"create new2, delete old", "create new, delete old"} {
		changes := planFiles(t, map[string]string{"old": "x\n"},
			fileSetOf(manifest.ViaPush, manifest.FileEntry{Path: "new", Content: "x\n", MovedFrom: "old"}),
			fileSetOf(manifest.ViaPush, manifest.FileEntry{Path: "new2", Content: "x\n", MovedFrom: "old"}))
		if got := skipEntries(t, changes, i); got != want {
			t.Errorf("skip entry %d: left %s, want %s", i, got, want)
		}
	}
}

// Two entries of a FileSet can render to one path. Skipping the one that
// does not move must not take the create from the other's move.
func TestSkipMove_SameRenderedPath(t *testing.T) {
	changes := planFiles(t, map[string]string{"old": "x\n"}, fileSetOf(manifest.ViaPush,
		manifest.FileEntry{Path: "new", Content: "x\n"},
		manifest.FileEntry{Path: "new", Content: "x\n", MovedFrom: "old"}))
	if got, want := skipEntries(t, changes, 0), "create new, delete old"; got != want {
		t.Errorf("left %s, want %s", got, want)
	}
}
