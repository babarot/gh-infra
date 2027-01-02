package fileset

import (
	"context"
	"errors"
	"maps"
	"net/url"
	"slices"
	"strings"
	"testing"

	"github.com/babarot/gh-infra/internal/gh"
	"github.com/babarot/gh-infra/internal/manifest"
)

// oddNames are names that gh api would change in a path: it replaces
// ":owner" and "{repo}" with values of the repository of the current
// directory, drops what follows a "#", takes what follows a "?" for the query
// and refuses a "%" that escapes nothing.
var oddNames = []string{"{repo}/x.md", "a:owner.md", "repo/日 本.md", "a#b.md", "a?b.md", "100%.md", "a%20b.md"}

// decoys are the files that would be read in place of oddNames.
var decoys = map[string]string{"cwdrepo/x.md": "no\n", "acwdowner.md": "no\n", "a": "no\n", "a b.md": "no\n"}

func TestOddNames_PlanApplyPlan(t *testing.T) {
	for name, before := range map[string]func() map[string]string{
		"no commits": func() map[string]string { return map[string]string{} },
		"create":     func() map[string]string { return maps.Clone(decoys) },
		"update": func() map[string]string {
			files := maps.Clone(decoys)
			for _, n := range oddNames {
				files[n] = "old\n"
			}
			return files
		},
	} {
		t.Run(name, func(t *testing.T) {
			f := &fakeFiles{files: before()}
			want := maps.Clone(f.files)
			var entries []manifest.FileEntry
			for _, n := range oddNames {
				entries = append(entries, manifest.FileEntry{Path: n, Content: "new\n"})
				want[n] = "new\n"
			}
			old := maps.Clone(f.files)
			changes, errs := planFiles(t, f, entries...)
			if len(errs) > 0 || len(changes) != len(oddNames) {
				t.Fatalf("errors %v, %d changes, want %d", errs, len(changes), len(oddNames))
			}
			for _, c := range changes {
				if c.Current != old[c.Path] {
					t.Errorf("%s is compared with %q, want %q", c.Path, c.Current, old[c.Path])
				}
			}
			for _, r := range NewProcessor(f, nil).Apply(context.Background(), changes, ApplyOptions{Via: manifest.ViaPush}, nil) {
				if r.Err != nil || r.Skipped {
					t.Fatalf("apply %s: err %v, skipped %v", r.Change.Path, r.Err, r.Skipped)
				}
			}
			if !maps.Equal(f.files, want) {
				t.Errorf("GitHub has %q, want %q", f.files, want)
			}
			if changes, errs := planFiles(t, f, entries...); len(errs) > 0 || HasChanges(changes) {
				t.Errorf("the second plan has changes, or errors %v", errs)
			}
		})
	}
}

// pathRunner records the paths GitHub receives, with their escapes read, and
// answers from out by path.
type pathRunner struct {
	gh.Runner
	out  map[string]string
	errs map[string]error // by method and path
	got  []string
}

func (r *pathRunner) Run(_ context.Context, args ...string) ([]byte, error) {
	sent, err := gh.MockAPIPath(args[1])
	if err != nil {
		return nil, err
	}
	path, err := url.PathUnescape(sent)
	if err != nil {
		return nil, err
	}
	path = strings.TrimPrefix(path, "repos/owner/repo/")
	method := "GET"
	if i := slices.Index(args, "--method"); i > 0 {
		method = args[i+1]
	}
	r.got = append(r.got, method+" "+path)
	if out, ok := r.out[path]; ok {
		return []byte(out), nil
	}
	if err := r.errs[method+" "+path]; err != nil {
		return nil, err
	}
	return []byte("{}"), nil
}

func (r *pathRunner) RunWithStdin(ctx context.Context, _ []byte, args ...string) ([]byte, error) {
	return r.Run(ctx, args...)
}

func (r *pathRunner) RunOnce(ctx context.Context, _ []byte, args ...string) ([]byte, error) {
	return r.Run(ctx, args...)
}

func TestOddNames_Branches(t *testing.T) {
	ctx := context.Background()
	exists := map[string]error{"POST git/refs": errors.New("Reference already exists")}
	change := []Change{{Target: "owner/repo", Path: "x", Type: ChangeCreate, Desired: "x\n", Mode: ModeExecutable}}
	for _, branch := range []string{"main", "feat/x", "{repo}/x", "{branch}", "fix#1", "100%", "a%20b"} {
		for want, call := range map[string]func(*Processor) error{
			"GET git/ref/heads/":    func(p *Processor) error { _, err := p.getRefSHA(ctx, "owner/repo", branch); return err },
			"PATCH git/refs/heads/": func(p *Processor) error { return p.createBranchAt(ctx, "owner/repo", prBranch{name: branch}, "abc") },
			"PATCH git/refs/heads/ of a mode change": func(p *Processor) error {
				return p.commitViaGitDataAPI(ctx, "owner/repo", branch, "abc", "message", change)
			},
		} {
			r := &pathRunner{errs: exists}
			want, _, _ := strings.Cut(want, " of ")
			if err := call(NewProcessor(r, nil)); err != nil {
				t.Errorf("%s%s: %v", want, branch, err)
			}
			if !slices.Contains(r.got, want+branch) {
				t.Errorf("GitHub got %q, want %q", r.got, want+branch)
			}
		}
	}
}

func TestOddNames_Directories(t *testing.T) {
	ctx := context.Background()
	for _, dir := range []string{"bin", "repo", "owner/x", "{repo}/a:owner", "日 #?%"} {
		r := &pathRunner{out: map[string]string{
			"git/trees/head123:" + dir: string(treeJSON("tool", ModeExecutable)),
			"contents/" + dir:          `[{"path":"` + dir + `/sub","type":"dir"}]`,
			"contents/" + dir + "/sub": `[{"path":"` + dir + `/sub/f","type":"file"}]`,
		}}
		p := NewProcessor(r, nil)
		if mode, err := p.modeLookupAt("owner/repo", "head123").mode(ctx, dir+"/tool"); err != nil || mode != ModeExecutable {
			t.Errorf("mode of %s/tool = %q, %v; GitHub got %q", dir, mode, err, r.got)
		}
		files, err := p.fetchDirectoryContents(ctx, "owner/repo", dir)
		if err != nil || !slices.Equal(files, []string{dir + "/sub/f"}) {
			t.Errorf("files of %s = %q, %v; GitHub got %q", dir, files, err, r.got)
		}
	}
}
