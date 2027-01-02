package fileset

import (
	"cmp"
	"context"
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

// fakeCommit is a commit with all the files of its tree.
type fakeCommit struct {
	parents []string
	files   map[string]string
}

// fakePR is a pull request. oid is where its branch was when it was closed or
// merged; an open one follows its branch.
type fakePR struct {
	url, head, base string
	state           string // open, closed or merged
	oid             string
	fork            bool
}

// fakeBranches is a GitHub that holds the commits, branches and pull requests
// of owner/repo and answers for them as GitHub does, and gh as gh does.
type fakeBranches struct {
	commits       map[string]fakeCommit
	branches      map[string]string
	defaultBranch string
	prs           []fakePR
	fail          map[string]error // by the start of the command
	calls         []string
}

// newFakeBranches returns a repository whose main has one commit.
func newFakeBranches() *fakeBranches {
	return &fakeBranches{
		commits:       map[string]fakeCommit{"c0": {files: map[string]string{"README.md": "hi\n"}}},
		branches:      map[string]string{"main": "c0"},
		defaultBranch: "main",
	}
}

// commit adds a commit that writes files to branch, creating it from main.
func (f *fakeBranches) commit(branch string, files map[string]string) string {
	head, ok := f.branches[branch]
	if !ok {
		head = f.branches["main"]
	}
	all := maps.Clone(f.commits[head].files)
	maps.Copy(all, files)
	return f.add(branch, fakeCommit{parents: []string{head}, files: all})
}

func (f *fakeBranches) add(branch string, c fakeCommit) string {
	sha := fmt.Sprintf("c%d", len(f.commits))
	f.commits[sha] = c
	f.branches[branch] = sha
	return sha
}

// merge merges branch into another one with a merge commit.
func (f *fakeBranches) merge(branch, into string) {
	all := maps.Clone(f.commits[f.branches[into]].files)
	maps.Copy(all, f.commits[f.branches[branch]].files)
	f.add(into, fakeCommit{parents: []string{f.branches[into], f.branches[branch]}, files: all})
}

// endPR closes the last pull request, or merges it as how says: with a merge
// commit, or with a squash, which does not put the commits of its branch in
// the base branch.
func (f *fakeBranches) endPR(how string) {
	p := &f.prs[len(f.prs)-1]
	p.state, p.oid = "merged", f.branches[p.head]
	switch how {
	case "close":
		p.state = "closed"
	case "merge":
		f.merge(p.head, p.base)
	case "squash":
		files := f.commits[f.branches[p.head]].files
		f.add(p.base, fakeCommit{parents: []string{f.branches[p.base]}, files: maps.Clone(files)})
	}
}

func (f *fakeBranches) history(sha string) map[string]bool {
	seen := map[string]bool{}
	for next := []string{sha}; len(next) > 0; next = next[1:] {
		if !seen[next[0]] {
			seen[next[0]] = true
			next = append(next, f.commits[next[0]].parents...)
		}
	}
	return seen
}

// compare answers with what the --jq of the command makes of the answer.
func (f *fakeBranches) compare(base, head string) ([]byte, error) {
	b, okB := f.branches[base]
	h := head // a branch or a commit
	if sha, ok := f.branches[head]; ok {
		h = sha
	}
	if _, okH := f.commits[h]; !okB || !okH {
		return nil, gh.ErrNotFound
	}
	inBase := f.history(b)
	mergeBase := ""
	type commit struct {
		Parents []string `json:"parents"`
	}
	commits := []commit{}
	for _, sha := range slices.SortedFunc(maps.Keys(f.history(h)), func(a, b string) int {
		return cmp.Or(cmp.Compare(len(a), len(b)), cmp.Compare(a, b))
	}) {
		if inBase[sha] {
			mergeBase = sha // the newest common one, as commits are numbered in order
			continue
		}
		commits = append(commits, commit{f.commits[sha].parents})
	}
	if mergeBase == "" {
		return nil, fmt.Errorf("%w: No common ancestor between %s and %s. (HTTP 404)", gh.ErrNotFound, base, head)
	}
	type file struct {
		Filename string `json:"filename"`
		Previous string `json:"previous_filename,omitempty"`
	}
	files := []file{}
	from, to := f.commits[mergeBase].files, f.commits[h].files
	for _, p := range slices.Sorted(maps.Keys(to)) {
		if old, ok := from[p]; !ok || old != to[p] {
			files = append(files, file{Filename: p})
		}
	}
	for _, p := range slices.Sorted(maps.Keys(from)) {
		if _, ok := to[p]; !ok {
			files = append(files, file{Filename: p})
		}
	}
	// A file deleted and created with the same content is one renamed file.
	for i := range files {
		old, deleted := from[files[i].Filename]
		if _, ok := to[files[i].Filename]; ok {
			deleted = false
		}
		for j := range files {
			if _, existed := from[files[j].Filename]; deleted && !existed && to[files[j].Filename] == old {
				files[j].Previous = files[i].Filename
				files[i].Filename = ""
			}
		}
	}
	files = slices.DeleteFunc(files, func(f file) bool { return f.Filename == "" })
	ahead := len(commits)
	commits = commits[:min(len(commits), 250)]
	return json.Marshal(map[string]any{"ahead_by": ahead, "commits": commits, "files": files})
}

func (f *fakeBranches) Run(ctx context.Context, args ...string) ([]byte, error) {
	return f.RunWithStdin(ctx, nil, args...)
}

func (f *fakeBranches) RunOnce(ctx context.Context, body []byte, args ...string) ([]byte, error) {
	return f.RunWithStdin(ctx, body, args...)
}

// flag returns the value of the flag name, or of the -f field name=.
func flag(args []string, name string) string {
	for i, a := range args[:len(args)-1] {
		if a == name {
			return args[i+1]
		}
		if v, ok := strings.CutPrefix(args[i+1], name+"="); ok && (a == "-f" || a == "-F") {
			return v
		}
	}
	return ""
}

func (f *fakeBranches) RunWithStdin(_ context.Context, _ []byte, args ...string) ([]byte, error) {
	cmd := strings.Join(args, " ")
	f.calls = append(f.calls, cmd)
	for start, err := range f.fail {
		if strings.HasPrefix(cmd, start) {
			return nil, err
		}
	}
	switch {
	case strings.HasPrefix(cmd, "repo view owner/repo --json isArchived "):
		return []byte("false"), nil
	case strings.HasPrefix(cmd, "repo view owner/repo --json defaultBranchRef "):
		return []byte(f.defaultBranch), nil
	case strings.HasPrefix(cmd, "pr "):
		return f.pr(args)
	case strings.HasPrefix(cmd, "api graphql --input "):
		return f.createCommit(args[3])
	case args[0] != "api":
		return nil, fmt.Errorf("unexpected gh command: %s", cmd)
	}
	sent, err := gh.MockAPIPath(args[1])
	if err != nil {
		return nil, err
	}
	sent, _, _ = strings.Cut(sent, "?")
	path, err := url.PathUnescape(strings.TrimPrefix(sent, "repos/owner/repo/"))
	if err != nil {
		return nil, err
	}
	kind, name, _ := strings.Cut(path, "/")
	switch method := flag(args, "--method"); {
	case kind == "contents" && method == "":
		content, ok := f.commits[f.branches[f.defaultBranch]].files[name]
		if !ok {
			return nil, gh.ErrNotFound
		}
		return contentsJSON(content, gitSHA(content)), nil
	case strings.HasPrefix(path, "git/ref/heads/") && method == "":
		sha, ok := f.branches[strings.TrimPrefix(path, "git/ref/heads/")]
		if !ok {
			return nil, gh.ErrNotFound
		}
		return []byte(sha), nil
	case kind == "compare" && method == "":
		base, head, _ := strings.Cut(name, "...")
		return f.compare(base, head)
	case strings.HasPrefix(path, "git/commits/") && method == "":
		return []byte("tree of " + strings.TrimPrefix(path, "git/commits/")), nil
	case path == "git/trees" && method == "POST":
		return []byte("a new tree"), nil
	case path == "git/refs" && method == "POST":
		branch := strings.TrimPrefix(flag(args, "ref"), "refs/heads/")
		if _, ok := f.branches[branch]; ok {
			return nil, fmt.Errorf("%w: Reference already exists (HTTP 422)", gh.ErrValidation)
		}
		f.branches[branch] = flag(args, "sha")
		return nil, nil
	case strings.HasPrefix(path, "git/refs/heads/") && method == "PATCH" && flag(args, "force") == "true":
		f.branches[strings.TrimPrefix(path, "git/refs/heads/")] = flag(args, "sha")
		return nil, nil
	}
	return nil, fmt.Errorf("unexpected gh command: %s", cmd)
}

func (f *fakeBranches) createCommit(input string) ([]byte, error) {
	body, err := os.ReadFile(input)
	if err != nil {
		return nil, err
	}
	var in struct {
		Variables struct {
			Input struct {
				Branch          struct{ BranchName string }
				ExpectedHeadOid string
				FileChanges     struct {
					Additions []struct{ Path, Contents string }
					Deletions []struct{ Path string }
				}
			}
		}
	}
	if err := json.Unmarshal(body, &in); err != nil {
		return nil, err
	}
	branch := in.Variables.Input.Branch.BranchName
	if head := f.branches[branch]; head != in.Variables.Input.ExpectedHeadOid {
		return nil, fmt.Errorf("is at %s but expected %s", head, in.Variables.Input.ExpectedHeadOid)
	}
	files := map[string]string{}
	for _, a := range in.Variables.Input.FileChanges.Additions {
		content, err := base64.StdEncoding.DecodeString(a.Contents)
		if err != nil {
			return nil, err
		}
		files[a.Path] = string(content)
	}
	sha := f.commit(branch, files)
	for _, d := range in.Variables.Input.FileChanges.Deletions {
		delete(f.commits[sha].files, d.Path)
	}
	return []byte(`{}`), nil
}

// pr answers gh pr create, view and list. view reads a number as that of a
// pull request, before it looks for a branch.
func (f *fakeBranches) pr(args []string) ([]byte, error) {
	head, base := flag(args, "--head"), flag(args, "--base")
	in := func(p fakePR, state string) bool { return p.head == head && p.base == base && p.state == state }
	switch args[1] {
	case "create":
		if head == base {
			return nil, fmt.Errorf("head branch %q is the same as base branch %q, cannot create a pull request", head, base)
		}
		for _, p := range f.prs {
			if in(p, "open") && !p.fork {
				return nil, fmt.Errorf("a pull request for branch %q into branch %q already exists:\n%s", head, base, p.url)
			}
		}
		p := fakePR{url: fmt.Sprintf("https://github.com/owner/repo/pull/%d", len(f.prs)+1), head: head, base: base, state: "open"}
		f.prs = append(f.prs, p)
		return []byte(p.url + "\n"), nil
	case "view":
		branch := args[len(args)-1]
		for i, p := range f.prs {
			if fmt.Sprint(i+1) == branch {
				return []byte(p.url), nil
			}
		}
		for _, p := range f.prs {
			if p.head == branch {
				return []byte(p.url), nil
			}
		}
		return nil, errors.New("no pull requests found for branch")
	case "list":
		type listed struct {
			URL               string `json:"url"`
			HeadRefOid        string `json:"headRefOid"`
			IsCrossRepository bool   `json:"isCrossRepository"`
		}
		out := []listed{}
		for _, p := range f.prs {
			if !in(p, flag(args, "--state")) {
				continue
			}
			if p.state == "open" && !p.fork {
				p.oid = f.branches[p.head]
			}
			out = append(out, listed{p.url, p.oid, p.fork})
		}
		return json.Marshal(out)
	}
	return nil, fmt.Errorf("unexpected gh command: %q", args)
}

// prFileSet is a pull_request FileSet that writes ci.yml from branch.
func prFileSet(branch string) *manifest.FileSet {
	fs := makeFileSet("owner", "repo", []manifest.FileEntry{{Path: "ci.yml", Content: "new\n"}})[0]
	fs.Metadata.Name = "ci"
	fs.Spec.Via, fs.Spec.Branch = manifest.ViaPullRequest, branch
	return fs
}

func planPR(t *testing.T, f *fakeBranches, fs *manifest.FileSet) ([]Change, error) {
	t.Helper()
	tracker := &recordingTracker{}
	changes, err := NewProcessor(f, nil).Plan(context.Background(), []*manifest.FileSet{fs}, "", tracker)
	if err != nil {
		t.Fatal(err)
	}
	return changes, errors.Join(tracker.errors["owner/repo"]...)
}

func applyPR(t *testing.T, f *fakeBranches, fs *manifest.FileSet, changes []Change) ApplyResult {
	t.Helper()
	results := NewProcessor(f, nil).Apply(context.Background(), changes, ApplyOptions{
		Via: fs.Spec.Via, Branch: fs.Spec.Branch, FileSetID: fs.Identity(),
	}, nil)
	if len(results) == 0 {
		t.Fatal("nothing was applied")
	}
	return results[0]
}

// openWithGHInfra plans and applies fs, which leaves its pull request open.
func openWithGHInfra(t *testing.T, f *fakeBranches, fs *manifest.FileSet) {
	t.Helper()
	changes, err := planPR(t, f, fs)
	if err != nil {
		t.Fatal(err)
	}
	if r := applyPR(t, f, fs, changes); r.Err != nil || r.PRURL == "" {
		t.Fatalf("apply: %q, %v", r.PRURL, r.Err)
	}
}

const mergedNote = "resets the existing branch sync, whose commits are all merged into main"

// Plan tells the branches gh-infra made from those somebody works on, and
// apply resets only the former. Whatever plan lets through loses no commit
// that is not gh-infra's.
func TestPRBranch_Existing(t *testing.T) {
	dirFile := func(reconcile, path string) manifest.FileEntry {
		return manifest.FileEntry{Path: path, Content: "new\n", DirScope: "wf", Reconcile: reconcile}
	}
	for _, tt := range []struct {
		name  string
		setup func(t *testing.T, f *fakeBranches)
		files []manifest.FileEntry // besides ci.yml
		note  string
		err   string // in the error of plan; "" when apply opens the pull request
		// lost is set when the reset may leave commits on no branch.
		lost bool
	}{
		{name: "no such branch", setup: func(*testing.T, *fakeBranches) {}},
		{name: "open pull request of gh-infra", lost: true, setup: func(t *testing.T, f *fakeBranches) {
			openWithGHInfra(t, f, prFileSet("sync"))
		}},
		{name: "closed pull request of gh-infra", lost: true, setup: func(t *testing.T, f *fakeBranches) {
			openWithGHInfra(t, f, prFileSet("sync"))
			f.endPR("close")
		}},
		{name: "main merged into it", lost: true, setup: func(t *testing.T, f *fakeBranches) {
			openWithGHInfra(t, f, prFileSet("sync"))
			f.commit("main", map[string]string{"app.go": "x"})
			f.merge("main", "sync")
		}},
		{name: "merged with a merge commit", note: mergedNote, setup: func(t *testing.T, f *fakeBranches) {
			openWithGHInfra(t, f, prFileSet("sync"))
			f.endPR("merge")
			f.commit("main", map[string]string{"ci.yml": "changed again\n"})
		}},
		{name: "merged with a squash, with a commit of a reviewer", note: mergedNote, lost: true, setup: func(t *testing.T, f *fakeBranches) {
			openWithGHInfra(t, f, prFileSet("sync"))
			f.commit("sync", map[string]string{"app.go": "fix"})
			f.endPR("squash")
			f.commit("main", map[string]string{"ci.yml": "changed again\n"})
		}},
		{name: "follows main", note: mergedNote, setup: func(_ *testing.T, f *fakeBranches) {
			f.branches["sync"] = "c0"
			f.commit("main", map[string]string{"app.go": "x"})
		}},
		{name: "renames a file with moved_from", lost: true,
			files: []manifest.FileEntry{{Path: "new.yml", Content: "same\n", MovedFrom: "old.yml"}},
			setup: func(_ *testing.T, f *fakeBranches) {
				f.commit("main", map[string]string{"old.yml": "same\n"})
				sha := f.commit("sync", map[string]string{"new.yml": "same\n"})
				delete(f.commits[sha].files, "old.yml")
			}},
		{name: "a file in an authoritative directory", lost: true,
			files: []manifest.FileEntry{dirFile(manifest.ReconcileAuthoritative, "wf/a.yml")},
			setup: func(_ *testing.T, f *fakeBranches) { f.commit("sync", map[string]string{"wf/mine.yml": "x"}) }},

		{name: "a file in another directory", err: "changes wf/mine.yml, which this FileSet does not manage",
			files: []manifest.FileEntry{dirFile("", "wf/a.yml")},
			setup: func(_ *testing.T, f *fakeBranches) { f.commit("sync", map[string]string{"wf/mine.yml": "x"}) }},
		{name: "renames a file the FileSet does not manage", err: "changes app.go, which this FileSet does not manage",
			setup: func(_ *testing.T, f *fakeBranches) {
				f.commit("main", map[string]string{"app.go": "same\n"})
				sha := f.commit("sync", map[string]string{"ci.yml": "same\n"})
				delete(f.commits[sha].files, "app.go")
			}},
		{name: "one commit of somebody", err: `spec.branch "sync" is an existing branch that changes app.go, which this FileSet does not manage; apply would reset it to main and lose that`,
			setup: func(_ *testing.T, f *fakeBranches) { f.commit("sync", map[string]string{"app.go": "work"}) }},
		{name: "several commits of somebody", err: "has 2 commits that are not in main", setup: func(_ *testing.T, f *fakeBranches) {
			f.commit("sync", map[string]string{"ci.yml": "work"})
			f.commit("sync", map[string]string{"ci.yml": "more work"})
		}},
		{name: "a reviewer's commit on an open pull request", err: "has 2 commits that are not in main", setup: func(t *testing.T, f *fakeBranches) {
			openWithGHInfra(t, f, prFileSet("sync"))
			f.commit("sync", map[string]string{"ci.yml": "fix"})
		}},
		{name: "more commits than GitHub lists", err: "has 3 commits that are not in main", setup: func(t *testing.T, f *fakeBranches) {
			openWithGHInfra(t, f, prFileSet("sync"))
			for i := range 250 {
				f.commit("main", map[string]string{"app.go": fmt.Sprint(i)})
				f.merge("main", "sync")
			}
			f.commit("sync", map[string]string{"ci.yml": "fix"})
		}},
		{name: "no common history", err: "shares no history with main", setup: func(_ *testing.T, f *fakeBranches) {
			f.add("sync", fakeCommit{files: map[string]string{"index.html": "x"}})
		}},
		{name: "a commit after the merge", err: "has 2 commits that are not in main", setup: func(t *testing.T, f *fakeBranches) {
			openWithGHInfra(t, f, prFileSet("sync"))
			f.endPR("squash")
			f.commit("main", map[string]string{"ci.yml": "changed again\n"})
			f.commit("sync", map[string]string{"app.go": "work"})
		}},
		{name: "merged into another branch", err: "changes app.go", setup: func(_ *testing.T, f *fakeBranches) {
			sha := f.commit("sync", map[string]string{"app.go": "work"})
			f.prs = []fakePR{{head: "sync", base: "develop", state: "merged", oid: sha}}
		}},
		{name: "merged from a fork", err: "changes app.go", setup: func(_ *testing.T, f *fakeBranches) {
			sha := f.commit("sync", map[string]string{"app.go": "work"})
			f.prs = []fakePR{{head: "sync", base: "main", state: "merged", oid: sha, fork: true}}
		}},
		{name: "closed without a merge", err: "changes app.go", setup: func(_ *testing.T, f *fakeBranches) {
			sha := f.commit("sync", map[string]string{"app.go": "work"})
			f.prs = []fakePR{{head: "sync", base: "main", state: "closed", oid: sha}}
		}},
		{name: "branch not readable", err: "read branch sync: HTTP 502", setup: func(_ *testing.T, f *fakeBranches) {
			f.fail = map[string]error{"api repos/owner/repo/git/ref/heads/sync": errString("HTTP 502")}
		}},
		{name: "commits not readable", err: "compare branch sync with main: HTTP 502", setup: func(_ *testing.T, f *fakeBranches) {
			f.commit("sync", map[string]string{"app.go": "work"})
			f.fail = map[string]error{"api repos/owner/repo/compare/": errString("HTTP 502")}
		}},
		{name: "pull requests not readable", err: "look for a merged pull request from branch sync: HTTP 502", setup: func(_ *testing.T, f *fakeBranches) {
			f.commit("sync", map[string]string{"app.go": "work"})
			f.fail = map[string]error{"pr list": errString("HTTP 502")}
		}},
	} {
		t.Run(tt.name, func(t *testing.T) {
			f := newFakeBranches()
			tt.setup(t, f)
			before, existed := f.branches["sync"]
			fs := prFileSet("sync")
			fs.Spec.Files = append(fs.Spec.Files, tt.files...)
			changes, err := planPR(t, f, fs)
			if tt.err != "" {
				if err == nil || !strings.Contains(err.Error(), tt.err) || len(changes) > 0 {
					t.Fatalf("plan: %d changes, error %v, want %q", len(changes), err, tt.err)
				}
				return
			}
			if err != nil {
				t.Fatalf("plan: %v", err)
			}
			for _, c := range changes {
				if c.PRBranchNote != tt.note {
					t.Errorf("%s: note %q, want %q", c.Path, c.PRBranchNote, tt.note)
				}
			}
			main := f.branches["main"]
			if r := applyPR(t, f, fs, changes); r.Err != nil || r.PRURL == "" {
				t.Fatalf("apply: %q, %v", r.PRURL, r.Err)
			}
			if f.branches["main"] != main {
				t.Error("apply committed to main")
			}
			if got := f.commits[f.branches["sync"]].parents; !slices.Equal(got, []string{main}) {
				t.Errorf("the branch is on top of %v, want main (%s)", got, main)
			}
			if existed && !tt.lost && !f.history(f.branches["sync"])[before] {
				t.Errorf("commit %s is on no branch", before)
			}
		})
	}
}

// Without spec.branch the branch is gh-infra's own: it is reset whatever is on
// it, and plan does not read it.
func TestPRBranch_DefaultName(t *testing.T) {
	name := manifest.DefaultPRBranch(prFileSet("").Identity())
	for _, branch := range []string{"", name} {
		f := newFakeBranches()
		fs := prFileSet(branch)
		openWithGHInfra(t, f, fs)
		f.commit(name, map[string]string{"app.go": "a fix on the pull request"})
		f.calls = nil
		changes, err := planPR(t, f, fs)
		if err != nil || changes[0].PRBranchNote != "" {
			t.Fatalf("plan: note %q, error %v", changes[0].PRBranchNote, err)
		}
		if i := slices.IndexFunc(f.calls, func(c string) bool { return strings.Contains(c, "git/ref/") || strings.Contains(c, "compare") }); i >= 0 {
			t.Errorf("plan read the branch: %s", f.calls[i])
		}
		if r := applyPR(t, f, fs, changes); r.Err != nil {
			t.Fatal(r.Err)
		}
		if got := f.commits[f.branches[name]].parents; !slices.Equal(got, []string{"c0"}) {
			t.Errorf("the branch is on top of %v, want main", got)
		}
	}
}

// The default branch is refused by plan, and by apply when it became the
// default one after the plan. Nothing is written.
func TestPRBranch_DefaultBranch(t *testing.T) {
	const want = `spec.branch "%s" is the default branch, which apply would commit to without a pull request`
	f := newFakeBranches()
	for _, executable := range []*bool{nil, new(true)} { // which reads the default branch earlier
		fs := prFileSet("main")
		fs.Spec.Files[0].Executable = executable
		if changes, err := planPR(t, f, fs); len(changes) > 0 || err == nil || !strings.Contains(err.Error(), fmt.Sprintf(want, "main")) {
			t.Errorf("plan: %d changes, error %v", len(changes), err)
		}
	}

	f.branches["develop"] = "c0"
	fs := prFileSet("develop")
	changes, err := planPR(t, f, fs)
	if err != nil {
		t.Fatal(err)
	}
	f.defaultBranch = "develop"
	if r := applyPR(t, f, fs, changes); r.Err == nil || !strings.Contains(r.Err.Error(), fmt.Sprintf(want, "develop")) {
		t.Errorf("apply: %v", r.Err)
	}
	if f.branches["develop"] != "c0" || f.branches["main"] != "c0" {
		t.Errorf("branches = %v, want none moved", f.branches)
	}
}

// A repository with no commits gets a push, as the plan shows, and the branch
// is not used.
func TestPRBranch_NoCommits(t *testing.T) {
	f := newFakeBranches()
	f.defaultBranch = ""
	changes, err := planPR(t, f, prFileSet("main"))
	if err != nil || len(changes) != 1 || changes[0].Via != manifest.ViaPush {
		t.Errorf("changes = %+v, error %v, want a push", changes, err)
	}
}

// Apply leaves a branch alone that is not where plan saw it.
func TestPRBranch_ChangedAfterPlan(t *testing.T) {
	for name, setup := range map[string]func(t *testing.T, f *fakeBranches){
		"created": func(*testing.T, *fakeBranches) {},
		"moved":   func(t *testing.T, f *fakeBranches) { openWithGHInfra(t, f, prFileSet("sync")) },
	} {
		t.Run(name, func(t *testing.T) {
			f := newFakeBranches()
			setup(t, f)
			fs := prFileSet("sync")
			changes, err := planPR(t, f, fs)
			if err != nil {
				t.Fatal(err)
			}
			work := f.commit("sync", map[string]string{"app.go": "work"})
			if r := applyPR(t, f, fs, changes); r.Err == nil || !strings.Contains(r.Err.Error(), "run plan again") {
				t.Errorf("apply: %v, want run plan again", r.Err)
			}
			if f.branches["sync"] != work {
				t.Errorf("sync is at %s, want %s", f.branches["sync"], work)
			}
		})
	}
}

// When gh pr create fails, the open pull request from the branch is the
// result, and a failure is reported when there is none or it cannot be read.
func TestOpenPR_Failed(t *testing.T) {
	const url = "https://github.com/owner/repo/pull/2"
	other := fakePR{url: "https://github.com/owner/repo/pull/1", head: "other", base: "main", state: "open"}
	for _, tt := range []struct {
		name, branch string
		prs          []fakePR
		fail         map[string]error
		want         string
		errs         []string
	}{
		{name: "already open", branch: "sync", want: url, prs: []fakePR{other, {url: url, head: "sync", base: "main", state: "open"}}},
		{name: "branch named as another pull request", branch: "1", want: url, prs: []fakePR{other, {url: url, head: "1", base: "main", state: "open"}}},
		{name: "another failure, none open", branch: "sync", errs: []string{"HTTP 403"}, fail: map[string]error{"pr create": errString("HTTP 403")},
			prs: []fakePR{{url: url, head: "sync", base: "main", state: "closed"}, {url: url, head: "sync", base: "main", state: "open", fork: true}}},
		{name: "the open one cannot be read", branch: "sync", errs: []string{"already exists", "HTTP 502"}, fail: map[string]error{"pr list": errString("HTTP 502"), "pr view": errString("HTTP 502")},
			prs: []fakePR{other, {url: url, head: "sync", base: "main", state: "open"}}},
	} {
		t.Run(tt.name, func(t *testing.T) {
			f := newFakeBranches()
			fs := prFileSet(tt.branch)
			changes, err := planPR(t, f, fs)
			if err != nil {
				t.Fatal(err)
			}
			f.prs, f.fail = tt.prs, tt.fail
			r := applyPR(t, f, fs, changes)
			if r.PRURL != tt.want || (r.Err != nil) != (len(tt.errs) > 0) {
				t.Errorf("url %q, error %v, want %q and %q", r.PRURL, r.Err, tt.want, tt.errs)
			}
			for _, want := range tt.errs {
				if r.Err != nil && !strings.Contains(r.Err.Error(), want) {
					t.Errorf("error %v lacks %q", r.Err, want)
				}
			}
		})
	}
}
