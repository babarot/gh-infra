package fileset

import (
	"context"
	"crypto/sha1"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"net/url"
	"os"
	"slices"
	"strings"
	"testing"

	"github.com/babarot/gh-infra/internal/gh"
	"github.com/babarot/gh-infra/internal/manifest"
)

const mib = 1 << 20

// fakeFiles is a GitHub that holds the files of owner/repo and answers for
// them as GitHub does: a file over 1 MB without its content, which the Blobs
// API has. answers has the answer for a path that is not a file. It fails on
// commands it does not know, and on an argument that is too long for the OS.
type fakeFiles struct {
	files   map[string]string
	answers map[string]string
	noBlobs error
	calls   []string
}

func gitSHA(content string) string {
	return fmt.Sprintf("%x", sha1.Sum(fmt.Appendf(nil, "blob %d\x00%s", len(content), content)))
}

func treeSHA(files map[string]string) string {
	var all strings.Builder
	for _, path := range slices.Sorted(maps.Keys(files)) {
		all.WriteString(path + " " + gitSHA(files[path]) + "\n")
	}
	return gitSHA(all.String())
}

func (f *fakeFiles) Run(ctx context.Context, args ...string) ([]byte, error) {
	return f.RunWithStdin(ctx, nil, args...)
}

func (f *fakeFiles) RunOnce(ctx context.Context, body []byte, args ...string) ([]byte, error) {
	return f.RunWithStdin(ctx, body, args...)
}

func (f *fakeFiles) RunWithStdin(_ context.Context, body []byte, args ...string) ([]byte, error) {
	const api = "api repos/owner/repo/"
	for _, a := range args {
		if len(a) >= 128*1024 { // MAX_ARG_STRLEN of Linux
			return nil, errors.New("argument list too long")
		}
	}
	if args[0] == "api" {
		sent, err := gh.MockAPIPath(args[1])
		if err != nil {
			return nil, err
		}
		args = slices.Clone(args)
		args[1] = sent
	}
	cmd := strings.Join(args, " ")
	f.calls = append(f.calls, cmd)
	var in struct {
		Content   string `json:"content"`
		Variables struct {
			Input struct {
				FileChanges struct {
					Additions []struct{ Path, Contents string } `json:"additions"`
				} `json:"fileChanges"`
			} `json:"input"`
		} `json:"variables"`
		Tree []struct{ Path, Content string } `json:"tree"`
	}
	if strings.HasPrefix(cmd, "api graphql --input ") {
		var err error
		if body, err = os.ReadFile(args[3]); err != nil {
			return nil, err
		}
	}
	if body != nil {
		if err := json.Unmarshal(body, &in); err != nil {
			return nil, err
		}
	}
	write := func(path, encoded string) error {
		content, err := base64.StdEncoding.DecodeString(encoded)
		f.files[path] = string(content)
		return err
	}
	switch {
	case cmd == "repo view owner/repo --json isArchived --jq .isArchived":
		return []byte("false"), nil
	case cmd == "repo view owner/repo --json defaultBranchRef --jq .defaultBranchRef.name":
		if len(f.files) == 0 {
			return nil, nil
		}
		return []byte("main"), nil
	case cmd == api+"git/ref/heads/main --jq .object.sha":
		return []byte("head"), nil
	case cmd == api+"git/commits/head --jq .tree.sha":
		return []byte(treeSHA(f.files)), nil
	case cmd == api+"git/trees --method POST --input - --jq .sha":
		files := maps.Clone(f.files)
		for _, e := range in.Tree {
			files[e.Path] = e.Content
		}
		return []byte(treeSHA(files)), nil
	case strings.HasPrefix(cmd, "api graphql --input "):
		for _, a := range in.Variables.Input.FileChanges.Additions {
			if err := write(a.Path, a.Contents); err != nil {
				return nil, err
			}
		}
		return []byte(`{}`), nil
	case strings.HasPrefix(cmd, api+"git/blobs/") && len(args) == 2:
		if f.noBlobs != nil {
			return nil, f.noBlobs
		}
		for _, content := range f.files {
			if strings.HasSuffix(cmd, "/"+gitSHA(content)) {
				return json.Marshal(map[string]any{"encoding": "base64", "size": len(content), "content": base64.StdEncoding.EncodeToString([]byte(content))})
			}
		}
		return nil, gh.ErrNotFound
	case strings.HasPrefix(cmd, api+"contents/"):
		path, _, _ := strings.Cut(strings.TrimPrefix(args[1], "repos/owner/repo/contents/"), "?")
		path, err := url.PathUnescape(path)
		if err != nil {
			return nil, err
		}
		if len(args) > 2 {
			return []byte(`{}`), write(path, in.Content)
		}
		if a, ok := f.answers[path]; ok {
			return []byte(a), nil
		}
		content, ok := f.files[path]
		if !ok {
			return nil, gh.ErrNotFound
		}
		answer := map[string]any{"type": "file", "size": len(content), "sha": gitSHA(content), "encoding": "none", "content": ""}
		if len(content) <= mib {
			answer["encoding"], answer["content"] = "base64", base64.StdEncoding.EncodeToString([]byte(content))
		}
		return json.Marshal(answer)
	}
	return nil, fmt.Errorf("unexpected gh command: %s", cmd)
}

func (f *fakeFiles) count(part string) int {
	n := 0
	for _, c := range f.calls {
		if strings.Contains(c, part) {
			n++
		}
	}
	return n
}

func planFiles(t *testing.T, f *fakeFiles, entries ...manifest.FileEntry) ([]Change, []error) {
	t.Helper()
	tracker := &recordingTracker{}
	changes, err := NewProcessor(f, nil).Plan(context.Background(), makeFileSet("owner", "repo", entries), "", tracker)
	if err != nil {
		t.Fatal(err)
	}
	return changes, tracker.errors["owner/repo"]
}

// One apply converges for a file over 1 MB: it is compared with what GitHub
// has, not with nothing.
func TestLargeFile_PlanApplyPlan(t *testing.T) {
	text := strings.Repeat("a line of a large file\n", 60_000)
	binary := strings.Repeat("\x00\xff\xfe\x80", 300_000)
	for name, tt := range map[string]struct {
		before  map[string]string
		content string
		first   ChangeType
	}{
		"text, update":           {map[string]string{"big": text + "old\n"}, text, ChangeUpdate},
		"text, create":           {map[string]string{"other": "x"}, text, ChangeCreate},
		"text, no commits":       {map[string]string{}, text, ChangeCreate},
		"not UTF-8, update":      {map[string]string{"big": binary + "old"}, binary, ChangeUpdate},
		"not UTF-8, no commits":  {map[string]string{}, binary, ChangeCreate},
		"grows over 1 MB":        {map[string]string{"big": "small\n"}, text, ChangeUpdate},
		"shrinks to a small one": {map[string]string{"big": text}, "small\n", ChangeUpdate},
	} {
		t.Run(name, func(t *testing.T) {
			f := &fakeFiles{files: tt.before}
			old := tt.before["big"]
			entry := manifest.FileEntry{Path: "big", Content: tt.content}
			changes, errs := planFiles(t, f, entry)
			if len(errs) > 0 || len(changes) != 1 || changes[0].Type != tt.first || changes[0].Current != old {
				t.Fatalf("errors %v, %d changes, want one %s from the %d bytes on GitHub", errs, len(changes), tt.first, len(old))
			}
			for _, r := range NewProcessor(f, nil).Apply(context.Background(), changes, ApplyOptions{Via: manifest.ViaPush}, nil) {
				if r.Err != nil || r.Skipped {
					t.Fatalf("apply: err %v, skipped %v", r.Err, r.Skipped)
				}
			}
			if f.files["big"] != tt.content {
				t.Fatalf("GitHub has %d bytes, want %d", len(f.files["big"]), len(tt.content))
			}
			if changes, errs := planFiles(t, f, entry); len(errs) > 0 || HasChanges(changes) {
				t.Errorf("the second plan has changes, or errors %v", errs)
			}
		})
	}
}

// What cannot be read leaves the repository out: it is not an empty or a
// missing file.
func TestLargeFile_UnreadableLeavesTheRepositoryOut(t *testing.T) {
	large := strings.Repeat("x", mib+1)
	cut := `{"type":"file","encoding":"base64","size":1048576,"sha":"link","content":"` + base64.StdEncoding.EncodeToString([]byte(large[:mib])) + `"}`
	f := manifest.FileEntry{Path: "f", Content: "new\n"}
	moved := manifest.FileEntry{Path: "g", Content: "new\n", MovedFrom: "f"}
	for name, tt := range map[string]struct {
		entry   manifest.FileEntry
		answer  string
		noBlobs error
		want    string
	}{
		"submodule":                  {entry: f, answer: `{"type":"submodule"}`, want: "fetch f: is a submodule on GitHub, not a file"},
		"symlink":                    {entry: f, answer: `{"type":"symlink"}`, want: "fetch f: is a symlink on GitHub that does not lead to a file"},
		"symlink to a large file":    {entry: f, answer: cut, want: "fetch f: is a symlink on GitHub to a file of 1 MB or more, which cannot be read through the link"},
		"moved_from is a submodule":  {entry: moved, answer: `{"type":"submodule"}`, want: "fetch f: is a submodule on GitHub, not a file"},
		"create_only, a directory":   {entry: manifest.FileEntry{Path: "f", Reconcile: manifest.ReconcileCreateOnly}, answer: `[]`, want: "fetch f: is a directory on GitHub, not a file"},
		"blob not found":             {entry: f, noBlobs: gh.ErrNotFound, want: "fetch f: read blob: "},
		"blob over 100 MB":           {entry: f, noBlobs: gh.ErrForbidden, want: "fetch f: read blob: "},
		"moved_from, blob not found": {entry: moved, noBlobs: gh.ErrNotFound, want: "fetch f: read blob: "},
	} {
		t.Run(name, func(t *testing.T) {
			fake := &fakeFiles{files: map[string]string{"f": large, "ok": "old\n"}, noBlobs: tt.noBlobs, answers: map[string]string{}}
			if tt.answer != "" {
				fake.answers["f"] = tt.answer
			}
			changes, errs := planFiles(t, fake, manifest.FileEntry{Path: "ok", Content: "new\n"}, tt.entry)
			if len(changes) != 0 {
				t.Errorf("%d changes planned, want none", len(changes))
			}
			if len(errs) != 1 || !strings.HasPrefix(errs[0].Error(), tt.want) {
				t.Errorf("errors = %v, want %q", errs, tt.want)
			}
		})
	}
}

// create_only asks only whether the path exists.
func TestLargeFile_CreateOnlyReadsNoContent(t *testing.T) {
	for name, answer := range map[string]string{"large file": "", "submodule": `{"type":"submodule"}`, "symlink": `{"type":"symlink"}`} {
		t.Run(name, func(t *testing.T) {
			f := &fakeFiles{files: map[string]string{"f": strings.Repeat("x", mib+1)}, answers: map[string]string{}}
			if answer != "" {
				f.answers["f"] = answer
			}
			changes, errs := planFiles(t, f, manifest.FileEntry{Path: "f", Content: "new\n", Reconcile: manifest.ReconcileCreateOnly})
			if len(errs) > 0 || len(changes) != 1 || changes[0].Type != ChangeNoOp || f.count("/git/blobs") != 0 {
				t.Errorf("errors %v, changes %d, %d blobs read", errs, len(changes), f.count("/git/blobs"))
			}
		})
	}
}

// The old content of a moved large file is what the plan shows as deleted.
func TestLargeFile_MovedFrom(t *testing.T) {
	large := strings.Repeat("x", mib+1)
	changes, errs := planFiles(t, &fakeFiles{files: map[string]string{"old": large}},
		manifest.FileEntry{Path: "new", Content: large, MovedFrom: "old"})
	if len(errs) > 0 || len(changes) != 2 || changes[1].Type != ChangeDelete || changes[1].Current != large {
		t.Errorf("errors %v, %d changes, want the delete of the old file with its content", errs, len(changes))
	}
}
