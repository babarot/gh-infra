package fileset

import (
	"bytes"
	"context"
	"errors"
	"strings"
	"testing"

	"github.com/babarot/gh-infra/internal/gh"
	"github.com/babarot/gh-infra/internal/manifest"
	"github.com/babarot/gh-infra/internal/ui"
)

const (
	oldCI = ".github/workflows/ci.yml"
	newCI = ".github/workflows/shared-ci.yml"
)

// planMove plans one FileSet for owner/repo against files that exist with
// the given content (a missing key is a 404) and read errors.
func planMove(t *testing.T, files []manifest.FileEntry, exist map[string]string, readErrs map[string]error) ([]Change, *recordingTracker) {
	t.Helper()
	mock := &gh.MockRunner{Responses: map[string][]byte{}, Errors: map[string]error{}}
	for _, path := range []string{oldCI, newCI, "ci.yml", "dir"} {
		mock.Errors[contentsKey("owner/repo", path)] = gh.ErrNotFound
	}
	for path, content := range exist {
		delete(mock.Errors, contentsKey("owner/repo", path))
		mock.Responses[contentsKey("owner/repo", path)] = contentsJSON(content, "sha-"+path)
	}
	for path, err := range readErrs {
		mock.Errors[contentsKey("owner/repo", path)] = err
	}
	p := NewProcessor(mock, ui.NewStandardPrinterWith(&bytes.Buffer{}, &bytes.Buffer{}))
	tracker := &recordingTracker{}
	changes, err := p.Plan(context.Background(), makeFileSet("owner", "repo", files), "", tracker)
	if err != nil {
		t.Fatalf("Plan: %v", err)
	}
	return changes, tracker
}

// summary renders changes as "type path" lines.
func summary(changes []Change) string {
	var lines []string
	for _, c := range changes {
		lines = append(lines, string(c.Type)+" "+c.Path)
	}
	return strings.Join(lines, "\n")
}

func TestPlan_MovedFrom(t *testing.T) {
	move := manifest.FileEntry{Path: newCI, Content: "ci", MovedFrom: oldCI}
	createOnly := move
	createOnly.Reconcile = manifest.ReconcileCreateOnly
	for _, tt := range []struct {
		name  string
		file  manifest.FileEntry
		exist map[string]string
		want  string
	}{
		{"old path missing", move, nil, "create " + newCI + "\nnoop " + oldCI},
		{"old path only", move, map[string]string{oldCI: "ci"}, "create " + newCI + "\ndelete " + oldCI},
		{"both paths exist", move, map[string]string{oldCI: "ci", newCI: "stale"}, "update " + newCI + "\ndelete " + oldCI},
		{"new path matches", move, map[string]string{oldCI: "ci", newCI: "ci"}, "noop " + newCI + "\ndelete " + oldCI},
		{"done", move, map[string]string{newCI: "ci"}, "noop " + newCI + "\nnoop " + oldCI},
		{"create_only creates", createOnly, map[string]string{oldCI: "ci"}, "create " + newCI + "\ndelete " + oldCI},
		{"create_only keeps", createOnly, map[string]string{oldCI: "ci", newCI: "own"}, "noop " + newCI + "\ndelete " + oldCI},
	} {
		t.Run(tt.name, func(t *testing.T) {
			changes, _ := planMove(t, []manifest.FileEntry{tt.file}, tt.exist, nil)
			if got := summary(changes); got != tt.want {
				t.Fatalf("changes:\n%s\nwant:\n%s", got, tt.want)
			}
			for _, c := range changes {
				if c.Path == oldCI && (c.Entry != newCI || c.EntryIndex != 0) {
					t.Errorf("old path planned by entry %q #%d, want %q #0", c.Entry, c.EntryIndex, newCI)
				}
			}
		})
	}
}

// A repository whose old path cannot be read is left out: writing the new
// path alone could leave both files.
func TestPlan_MovedFrom_ReadErrorSkipsRepo(t *testing.T) {
	changes, tracker := planMove(t, []manifest.FileEntry{{Path: newCI, Content: "ci", MovedFrom: oldCI}}, nil,
		map[string]error{oldCI: gh.ErrForbidden})
	if len(changes) != 0 {
		t.Errorf("changes = %s, want none", summary(changes))
	}
	if errs := tracker.errors["owner/repo"]; len(errs) != 1 || !errors.Is(errs[0], gh.ErrForbidden) {
		t.Errorf("errors = %v, want one ErrForbidden", errs)
	}
}

func TestPlan_MovedFrom_TemplatedPath(t *testing.T) {
	changes, _ := planMove(t, []manifest.FileEntry{{Path: newCI, Content: "ci", MovedFrom: `<% if eq .Repo.Name "repo" %>` + oldCI + `<% end %>`}},
		map[string]string{oldCI: "ci"}, nil)
	if got, want := summary(changes), "create "+newCI+"\ndelete "+oldCI; got != want {
		t.Fatalf("changes:\n%s\nwant:\n%s", got, want)
	}
}

// moved_from in an authoritative directory is deleted once.
func TestPlan_MovedFrom_InAuthoritativeDirectory(t *testing.T) {
	mock := &gh.MockRunner{
		Responses: map[string][]byte{
			contentsKey("owner/repo", "dir/new"): contentsJSON("x", "sha-new"),
			contentsKey("owner/repo", "dir/old"): contentsJSON("x", "sha-old"),
			contentsKey("owner/repo", "dir"):     []byte(`[{"path":"dir/new","type":"file"},{"path":"dir/old","type":"file"}]`),
		},
		Errors: map[string]error{},
	}
	p := NewProcessor(mock, ui.NewStandardPrinterWith(&bytes.Buffer{}, &bytes.Buffer{}))
	changes, err := p.Plan(context.Background(), makeFileSet("owner", "repo", []manifest.FileEntry{
		{Path: "dir/new", Content: "x", DirScope: "dir", Reconcile: manifest.ReconcileAuthoritative, MovedFrom: "dir/old"},
	}), "", nil)
	if err != nil {
		t.Fatal(err)
	}
	if got, want := summary(changes), "noop dir/new\ndelete dir/old"; got != want {
		t.Fatalf("changes:\n%s\nwant:\n%s", got, want)
	}
}

func TestPlan_MovedFrom_SameFileSetCollision(t *testing.T) {
	for _, tt := range []struct {
		name  string
		files []manifest.FileEntry
		want  string
	}{
		{"onto itself", []manifest.FileEntry{{Path: newCI, Content: "ci", MovedFrom: `<% "` + newCI + `" %>`}},
			"moved_from " + newCI + " on " + newCI + " names a file the same FileSet writes"},
		{"onto another entry", []manifest.FileEntry{{Path: newCI, Content: "ci", MovedFrom: "ci.yml"}, {Path: "ci.yml", Content: "x"}},
			"moved_from ci.yml on " + newCI + " names a file the same FileSet writes"},
		{"twice", []manifest.FileEntry{{Path: newCI, Content: "ci", MovedFrom: oldCI}, {Path: "ci.yml", Content: "x", MovedFrom: oldCI}},
			"moved_from " + oldCI + " is set on two entries"},
	} {
		t.Run(tt.name, func(t *testing.T) {
			mock := &gh.MockRunner{Responses: map[string][]byte{}, Errors: map[string]error{}}
			for _, path := range []string{oldCI, newCI, "ci.yml"} {
				mock.Errors[contentsKey("owner/repo", path)] = gh.ErrNotFound
			}
			p := NewProcessor(mock, ui.NewStandardPrinterWith(&bytes.Buffer{}, &bytes.Buffer{}))
			_, err := p.Plan(context.Background(), makeFileSet("owner", "repo", tt.files), "", nil)
			if err == nil || !strings.Contains(err.Error(), tt.want) {
				t.Fatalf("err = %v, want %q", err, tt.want)
			}
		})
	}
}

// A FileSet that moves a path away conflicts with another that writes it,
// whether or not the path exists now, and so with one that is not planned
// (--changed-since, see DesiredChanges).
func TestConflicts_MovedFrom(t *testing.T) {
	mover := &manifest.FileSet{
		Metadata: manifest.FileSetMetadata{Owner: "o", Name: "mover"},
		Spec: manifest.FileSetSpec{
			Repositories: []manifest.FileSetRepository{{Name: "r"}},
			Files:        []manifest.FileEntry{{Path: "new", Content: "x", MovedFrom: "old"}},
		},
	}
	writer := &manifest.FileSet{
		Metadata: manifest.FileSetMetadata{Owner: "o", Name: "writer"},
		Spec: manifest.FileSetSpec{
			Repositories: []manifest.FileSetRepository{{Name: "r"}},
			Files:        []manifest.FileEntry{{Path: "old", Content: "y"}},
		},
	}
	describe := func(fs *manifest.FileSet) string { return fs.Identity() }
	want := "a FileSet moves old away with moved_from that another writes: moved by o/mover, written by o/writer"
	unplanned, err := DesiredChanges(writer, func(string) bool { return true })
	if err != nil {
		t.Fatal(err)
	}
	moved, err := DesiredChanges(mover, func(string) bool { return true })
	if err != nil {
		t.Fatal(err)
	}
	for _, tt := range []struct {
		name    string
		changes []Change
	}{
		{"old path missing", []Change{{FileSet: mover, Target: "o/r", Path: "old", Type: ChangeNoOp, movedAway: true}, {FileSet: writer, Target: "o/r", Path: "old", Type: ChangeCreate, Desired: "y"}}},
		{"old path exists", []Change{{FileSet: mover, Target: "o/r", Path: "old", Type: ChangeDelete, movedAway: true}, {FileSet: writer, Target: "o/r", Path: "old", Type: ChangeNoOp, Desired: "y"}}},
		{"writer not planned", append([]Change{{FileSet: mover, Target: "o/r", Path: "old", Type: ChangeNoOp, movedAway: true}}, unplanned...)},
		{"mover not planned", append([]Change{{FileSet: writer, Target: "o/r", Path: "old", Type: ChangeCreate, Desired: "y"}}, moved...)},
	} {
		t.Run(tt.name, func(t *testing.T) {
			err := allConflicts(tt.changes, describe)
			if err == nil || !strings.Contains(err.Error(), want) {
				t.Fatalf("err = %v, want %q", err, want)
			}
		})
	}
	both := []Change{{FileSet: mover, Target: "o/r", Path: "old", Type: ChangeDelete, movedAway: true}, {FileSet: writer, Target: "o/r", Path: "old", Type: ChangeNoOp, movedAway: true}}
	if err := allConflicts(both, describe); err != nil {
		t.Errorf("two FileSets moving the same path away: err = %v, want nil", err)
	}
}

func TestForDisplay(t *testing.T) {
	move := []manifest.FileEntry{{Path: newCI, Content: "ci", MovedFrom: oldCI}}
	for _, tt := range []struct {
		name  string
		exist map[string]string
		want  string
	}{
		{"same content", map[string]string{oldCI: "ci"}, "move " + newCI},
		{"changed content", map[string]string{oldCI: "old"}, "move " + newCI},
		{"new path exists", map[string]string{oldCI: "ci", newCI: "stale"}, "update " + newCI + "\ndelete " + oldCI},
		{"old path missing", nil, "create " + newCI + "\nnoop " + oldCI},
	} {
		t.Run(tt.name, func(t *testing.T) {
			changes, _ := planMove(t, move, tt.exist, nil)
			shown := ForDisplay(changes)
			if got := summary(shown); got != tt.want {
				t.Fatalf("shown:\n%s\nwant:\n%s", got, tt.want)
			}
			if c := shown[0]; c.Type == ChangeMove && (c.From != oldCI || c.Current != tt.exist[oldCI] || c.Desired != "ci") {
				t.Errorf("move = %+v", c)
			}
			if n := len(changes); tt.exist[newCI] == "" && tt.exist[oldCI] != "" && n != 2 {
				t.Errorf("ForDisplay changed the planned changes: %d", n)
			}
		})
	}
}

// Skip leaves out what one shown change stands for: a move whole, and
// nothing of another entry.
func TestSkip(t *testing.T) {
	files := []manifest.FileEntry{{Path: "ci.yml", Content: "a"}, {Path: newCI, Content: "ci", MovedFrom: oldCI}}
	for _, tt := range []struct {
		name  string
		exist map[string]string
		want  []string // the changes left after skipping each shown change alone
	}{
		{"move", map[string]string{oldCI: "ci"}, []string{
			"noop ci.yml\ncreate " + newCI + "\ndelete " + oldCI,
			"create ci.yml\nnoop " + newCI + "\nnoop " + oldCI,
		}},
		{"new path exists", map[string]string{oldCI: "ci", newCI: "stale"}, []string{
			"noop ci.yml\nupdate " + newCI + "\ndelete " + oldCI,
			"create ci.yml\nnoop " + newCI + "\ndelete " + oldCI,
			"create ci.yml\nupdate " + newCI + "\nnoop " + oldCI,
		}},
	} {
		t.Run(tt.name, func(t *testing.T) {
			for i, want := range tt.want {
				changes, _ := planMove(t, files, tt.exist, nil)
				shown := ForDisplay(changes)
				if len(shown) != len(tt.want) {
					t.Fatalf("%d shown changes, want %d", len(shown), len(tt.want))
				}
				Skip(changes, shown[i])
				if got := summary(changes); got != want {
					t.Errorf("skip %s:\n%s\nwant:\n%s", shown[i].Path, got, want)
				}
			}
		})
	}
}
