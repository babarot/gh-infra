package fileset

import (
	"errors"
	"fmt"
	"strings"
	"testing"

	"github.com/babarot/gh-infra/internal/gh"
	"github.com/babarot/gh-infra/internal/manifest"
)

// allConflicts joins the conflicts of every repository, or returns nil.
func allConflicts(changes []Change, describe func(*manifest.FileSet) string) error {
	var errs []error
	for target, err := range Conflicts(changes, describe) {
		if target != "o/r" {
			errs = append(errs, fmt.Errorf("unexpected target %s: %w", target, err))
			continue
		}
		errs = append(errs, err)
	}
	return errors.Join(errs...)
}

func TestConflicts(t *testing.T) {
	a := &manifest.FileSet{Metadata: manifest.FileSetMetadata{Owner: "o", Name: "a"}}
	b := &manifest.FileSet{Metadata: manifest.FileSetMetadata{Owner: "o", Name: "b"}}
	c := &manifest.FileSet{Metadata: manifest.FileSetMetadata{Owner: "o", Name: "c"}}
	describe := func(fs *manifest.FileSet) string { return fs.Identity() }
	write := func(fs *manifest.FileSet, typ ChangeType, desired string) Change {
		return Change{FileSet: fs, Target: "o/r", Path: "f", Type: typ, Desired: desired}
	}
	for _, tt := range []struct {
		name    string
		changes []Change
		want    []string // substrings of the error; none for no error
	}{
		{"different content", []Change{write(a, ChangeNoOp, "x"), write(b, ChangeUpdate, "y")},
			[]string{"two FileSets write different content to f: o/a and o/b", "overrides"}},
		{"same content", []Change{write(a, ChangeCreate, "x\n"), write(b, ChangeCreate, "x")}, nil},
		{"same FileSet twice", []Change{write(a, ChangeCreate, "x"), write(a, ChangeCreate, "y")}, nil},
		{"other repository", []Change{write(a, ChangeCreate, "x"), {FileSet: b, Target: "o/s", Path: "f", Type: ChangeCreate, Desired: "y"}}, nil},
		{"delete against a write", []Change{write(a, ChangeNoOp, "x"), {FileSet: b, Target: "o/r", Path: "f", Type: ChangeDelete}},
			[]string{"a FileSet with reconcile: authoritative deletes f that another writes: deleted by o/b, written by o/a"}},
		{"both delete", []Change{{FileSet: a, Target: "o/r", Path: "f", Type: ChangeDelete}, {FileSet: b, Target: "o/r", Path: "f", Type: ChangeDelete}}, nil},
		{"different executable", []Change{
			{FileSet: a, Target: "o/r", Path: "f", Type: ChangeNoOp, Desired: "x", Mode: ModeFile},
			{FileSet: b, Target: "o/r", Path: "f", Type: ChangeUpdate, Desired: "x", Mode: ModeExecutable},
		}, []string{"two FileSets set a different executable on f: o/a and o/b"}},
		{"executable left unset", []Change{
			{FileSet: a, Target: "o/r", Path: "f", Type: ChangeNoOp, Desired: "x"},
			{FileSet: b, Target: "o/r", Path: "f", Type: ChangeUpdate, Desired: "x", Mode: ModeExecutable},
		}, nil},
		// Whether the file exists or not: which content is left depends on
		// the order of apply, and the create_only content does not last.
		{"create_only on a file that exists", []Change{
			{FileSet: a, Target: "o/r", Path: "f", Type: ChangeNoOp, createOnly: true, createOnlyContent: "x"},
			write(b, ChangeNoOp, "y"),
		}, []string{"write different content"}},
		{"create_only on a missing file", []Change{
			{FileSet: a, Target: "o/r", Path: "f", Type: ChangeCreate, Desired: "x", createOnly: true, createOnlyContent: "x"},
			write(b, ChangeCreate, "y"),
		}, []string{"write different content"}},
		{"create_only with the same content", []Change{
			{FileSet: a, Target: "o/r", Path: "f", Type: ChangeNoOp, createOnly: true, createOnlyContent: "y"},
			{FileSet: b, Target: "o/r", Path: "f", Type: ChangeUpdate, Desired: "y", Mode: ModeExecutable},
		}, nil},
		{"executable among three FileSets", []Change{
			{FileSet: a, Target: "o/r", Path: "f", Type: ChangeNoOp, Desired: "x"},
			{FileSet: b, Target: "o/r", Path: "f", Type: ChangeNoOp, Desired: "x", Mode: ModeFile},
			{FileSet: c, Target: "o/r", Path: "f", Type: ChangeUpdate, Desired: "x", Mode: ModeExecutable},
		}, []string{"two FileSets set a different executable on f: o/b and o/c"}},
		{"reported once per file", []Change{write(a, ChangeCreate, "x"), write(b, ChangeCreate, "y"), write(c, ChangeCreate, "z")},
			[]string{": o/a and o/b;"}},
	} {
		t.Run(tt.name, func(t *testing.T) {
			err := allConflicts(tt.changes, describe)
			if len(tt.want) == 0 {
				if err != nil {
					t.Fatalf("err = %v, want nil", err)
				}
				return
			}
			if err == nil {
				t.Fatalf("err = nil, want %q", tt.want)
			}
			for _, w := range tt.want {
				if !strings.Contains(err.Error(), w) {
					t.Errorf("err = %q, want it to contain %q", err, w)
				}
			}
			if n := strings.Count(err.Error(), "\n"); n != 0 {
				t.Errorf("err has %d more lines than one conflict: %q", n, err)
			}
		})
	}
}

// A FileSet deletes the files in its authoritative directory that it does
// not write, so another FileSet writing one there conflicts with it even
// before the file exists.
func TestConflicts_AuthoritativeDirectory(t *testing.T) {
	owner := &manifest.FileSet{
		Metadata: manifest.FileSetMetadata{Owner: "o", Name: "owner"},
		Spec: manifest.FileSetSpec{
			Repositories: []manifest.FileSetRepository{{Name: "R"}},
			Files: []manifest.FileEntry{
				{Path: "policy/a", DirScope: "policy", Reconcile: manifest.ReconcileAuthoritative},
				{Path: "other/x", DirScope: "other"},
			},
		},
	}
	other := &manifest.FileSet{Metadata: manifest.FileSetMetadata{Owner: "o", Name: "other"}}
	describe := func(fs *manifest.FileSet) string { return fs.Identity() }
	ownerA := Change{FileSet: owner, Target: "o/r", Path: "policy/a", Type: ChangeNoOp, Desired: "a"}
	for _, tt := range []struct {
		name    string
		change  Change
		wantErr bool
	}{
		{"a missing file in the directory", Change{FileSet: other, Target: "o/r", Path: "policy/b", Type: ChangeCreate, Desired: "b"}, true},
		{"create_only in the directory", Change{FileSet: other, Target: "o/r", Path: "policy/sub/b", Type: ChangeCreate, Desired: "b", createOnly: true, createOnlyContent: "b"}, true},
		{"the owner's file with the same content", Change{FileSet: other, Target: "o/r", Path: "policy/a", Type: ChangeNoOp, Desired: "a"}, false},
		{"a directory of the same prefix", Change{FileSet: other, Target: "o/r", Path: "policy2/b", Type: ChangeCreate, Desired: "b"}, false},
		{"a directory that is not authoritative", Change{FileSet: other, Target: "o/r", Path: "other/y", Type: ChangeCreate, Desired: "y"}, false},
		{"another repository", Change{FileSet: other, Target: "o/s", Path: "policy/b", Type: ChangeCreate, Desired: "b"}, false},
	} {
		t.Run(tt.name, func(t *testing.T) {
			err := allConflicts([]Change{ownerA, tt.change}, describe)
			if (err != nil) != tt.wantErr {
				t.Fatalf("err = %v, want error %v", err, tt.wantErr)
			}
			if err != nil && !strings.Contains(err.Error(), "a FileSet with reconcile: authoritative deletes "+tt.change.Path+" that another writes: deleted by o/owner, written by o/other") {
				t.Errorf("err = %q", err)
			}
		})
	}
}

// planCreateOnly marks both of its changes, so a file it leaves alone is not
// compared.
func TestPlanCreateOnly_MarksChanges(t *testing.T) {
	for _, exists := range []bool{false, true} {
		runner := &gh.MockRunner{Errors: map[string]error{"api repos/o/r/contents/f": gh.ErrNotFound}}
		if exists {
			runner = &gh.MockRunner{Responses: map[string][]byte{"api repos/o/r/contents/f": []byte(`{"content":"eQ==","encoding":"base64","sha":"s"}`)}}
		}
		p := &Processor{runner: runner}
		c, err := p.planCreateOnly(t.Context(), "o/a", "o/r", manifest.FileEntry{Path: "f", Content: "x"})
		if err != nil {
			t.Fatalf("exists=%v: %v", exists, err)
		}
		if !c.createOnly || c.createOnlyContent != "x" {
			t.Errorf("exists=%v: createOnly not set on %+v", exists, c)
		}
	}
}
