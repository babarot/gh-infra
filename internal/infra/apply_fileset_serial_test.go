package infra

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/babarot/gh-infra/internal/fileset"
	"github.com/babarot/gh-infra/internal/manifest"
	"github.com/babarot/gh-infra/internal/ui"
)

// branchRunner answers the gh commands of a FileSet apply the way GitHub
// does for the default branch "main" of each repository: a repository with
// no commits has no default branch, the Contents API creates the first
// commit, and a commit whose expected HEAD is not the branch's fails. A
// write holds for hold, so writes to one repository that overlap are seen:
// GitHub refuses the later one, and so does branchRunner. Repository names
// are compared without case, as GitHub does.
type branchRunner struct {
	hold     time.Duration
	onWrite  func(repo, path string) // called as each write starts
	mu       sync.Mutex
	commits  map[string]int // per repository; 0 is no commits
	writing  map[string]int // writes in progress per repository
	overlaps []string       // repositories written to by two writes at once
	inFlight int            // writes in progress, all repositories
	maxConc  int
	written  []string // "repo path" of each file, in the order written
	branches []string // branches created
	prs      int
	// deliveries is each commit as "repo via files": push to main,
	// pull_request to another branch.
	deliveries []string
}

func newBranchRunner(withCommits ...string) *branchRunner {
	r := &branchRunner{commits: map[string]int{}, writing: map[string]int{}}
	for _, repo := range withCommits {
		r.commits[strings.ToLower(repo)] = 1
	}
	return r
}

func (r *branchRunner) Run(_ context.Context, args ...string) ([]byte, error) {
	return r.run(args)
}

func (r *branchRunner) RunWithStdin(_ context.Context, _ []byte, args ...string) ([]byte, error) {
	return r.run(args)
}

func (r *branchRunner) RunOnce(ctx context.Context, body []byte, args ...string) ([]byte, error) {
	return r.RunWithStdin(ctx, body, args...)
}

func (r *branchRunner) head(repo string) string {
	return fmt.Sprintf("c%d", r.commits[strings.ToLower(repo)])
}

func (r *branchRunner) run(args []string) ([]byte, error) {
	cmd := strings.Join(args, " ")
	switch {
	case len(args) > 2 && args[0] == "repo" && args[1] == "view":
		r.mu.Lock()
		defer r.mu.Unlock()
		if r.commits[strings.ToLower(args[2])] == 0 {
			return []byte(""), nil
		}
		return []byte("main"), nil
	case strings.Contains(cmd, "/git/ref/heads/"):
		r.mu.Lock()
		defer r.mu.Unlock()
		return []byte(r.head(repoOf(cmd))), nil
	case strings.Contains(cmd, "/git/commits/") && strings.Contains(cmd, ".tree.sha"):
		return []byte("base-tree"), nil
	case strings.Contains(cmd, "/git/trees --method POST"):
		return []byte("new-tree"), nil
	case strings.Contains(cmd, "/contents/") && strings.Contains(cmd, "--method PUT"):
		repo := repoOf(cmd)
		path := strings.TrimPrefix(args[1], "repos/"+repo+"/contents/")
		return nil, r.write(repo, "", []string{path})
	case len(args) > 1 && args[0] == "api" && args[1] == "graphql":
		return r.graphql(args[len(args)-1])
	case strings.Contains(cmd, "/git/refs --method POST"):
		r.mu.Lock()
		defer r.mu.Unlock()
		r.branches = append(r.branches, cmd)
		return nil, nil
	case len(args) > 1 && args[0] == "pr" && args[1] == "create":
		r.mu.Lock()
		defer r.mu.Unlock()
		r.prs++
		return fmt.Appendf(nil, "https://github.com/o/r/pull/%d", r.prs), nil
	}
	return nil, errors.New("branchRunner: unknown command: " + cmd)
}

// graphql answers a createCommitOnBranch mutation read from file.
func (r *branchRunner) graphql(file string) ([]byte, error) {
	data, err := os.ReadFile(file)
	if err != nil {
		return nil, err
	}
	var body struct {
		Variables struct {
			Input struct {
				Branch struct {
					Repo   string `json:"repositoryNameWithOwner"`
					Branch string `json:"branchName"`
				} `json:"branch"`
				ExpectedHeadOid string `json:"expectedHeadOid"`
				FileChanges     struct {
					Additions []struct {
						Path string `json:"path"`
					} `json:"additions"`
				} `json:"fileChanges"`
			} `json:"input"`
		} `json:"variables"`
	}
	if err := json.Unmarshal(data, &body); err != nil {
		return nil, err
	}
	in := body.Variables.Input
	var paths []string
	for _, a := range in.FileChanges.Additions {
		paths = append(paths, a.Path)
	}
	via := manifest.ViaPush
	if in.Branch.Branch != "main" {
		via = manifest.ViaPullRequest
	}
	r.mu.Lock()
	created := slices.ContainsFunc(r.branches, func(cmd string) bool { return strings.Contains(cmd, "refs/heads/"+in.Branch.Branch) })
	r.deliveries = append(r.deliveries, in.Branch.Repo+" "+via+" "+strings.Join(paths, ","))
	r.mu.Unlock()
	if via == manifest.ViaPullRequest {
		if !created {
			return nil, errors.New("branchRunner: commit to a branch that does not exist: " + in.Branch.Branch)
		}
		return []byte(`{"data":{}}`), nil
	}
	return []byte(`{"data":{}}`), r.write(in.Branch.Repo, in.ExpectedHeadOid, paths)
}

// write commits paths to main of repo. expected is the HEAD the commit is
// made on, or "" for the Contents API, which is made on the HEAD at the
// time it is stored.
func (r *branchRunner) write(repo, expected string, paths []string) error {
	key := strings.ToLower(repo)
	r.mu.Lock()
	start := r.head(repo)
	r.writing[key]++
	overlap := r.writing[key] > 1
	if overlap {
		r.overlaps = append(r.overlaps, repo)
	}
	r.inFlight++
	r.maxConc = max(r.maxConc, r.inFlight)
	onWrite := r.onWrite
	r.mu.Unlock()
	if onWrite != nil {
		for _, p := range paths {
			onWrite(repo, p)
		}
	}

	time.Sleep(r.hold)

	r.mu.Lock()
	defer r.mu.Unlock()
	r.writing[key]--
	r.inFlight--
	if expected == "" {
		expected = start
	}
	if overlap || r.head(repo) != expected {
		return fmt.Errorf("HTTP 409: refs/heads/main is at %s but expected %s", r.head(repo), expected)
	}
	r.commits[key]++
	for _, p := range paths {
		r.written = append(r.written, repo+" "+p)
	}
	return nil
}

func repoOf(cmd string) string {
	_, rest, ok := strings.Cut(cmd, "repos/")
	if !ok {
		return ""
	}
	parts := strings.SplitN(rest, "/", 3)
	if len(parts) < 2 {
		return ""
	}
	return parts[0] + "/" + parts[1]
}

// serialFileSet is a FileSet named name that writes paths to each of repos
// with via, as the plan gives it: changes to a repository with no commits
// are delivered as a push (PushToEmpty).
type serialFileSet struct {
	name  string
	via   string
	repos []string
	paths []string
}

func serialPlan(runner *branchRunner, printer ui.Printer, sets ...serialFileSet) *PlanResult {
	var fileSets []*manifest.FileSet
	var changes []fileset.Change
	for _, s := range sets {
		fs := &manifest.FileSet{
			Metadata: manifest.FileSetMetadata{Owner: "o", Name: s.name},
			Spec:     manifest.FileSetSpec{Via: s.via},
		}
		for _, repo := range s.repos {
			fs.Spec.Repositories = append(fs.Spec.Repositories, manifest.FileSetRepository{Name: strings.TrimPrefix(repo, "o/")})
		}
		fileSets = append(fileSets, fs)
		for _, repo := range s.repos {
			for _, p := range s.paths {
				changes = append(changes, fileset.Change{
					FileSet: fs, FileSetID: fs.Identity(), Target: repo, Path: p,
					Type: fileset.ChangeCreate, Desired: p + "\n", Via: s.via,
				})
			}
			if runner.commits[strings.ToLower(repo)] == 0 {
				fileset.PushToEmpty(changes, repo)
			}
		}
	}
	return &PlanResult{
		FileChanges: changes,
		Parsed:      &manifest.ParseResult{FileSets: fileSets},
		engine:      newEngine(runner, nil, printer),
	}
}

func quietPrinter() ui.Printer {
	return ui.NewStandardPrinterWith(&bytes.Buffer{}, &bytes.Buffer{})
}

func TestApply_FileSetsWriteToARepositoryOneAtATime(t *testing.T) {
	runner := newBranchRunner("o/a", "o/b")
	runner.hold = 50 * time.Millisecond
	result := serialPlan(runner, quietPrinter(),
		serialFileSet{name: "one", via: manifest.ViaPush, repos: []string{"o/a", "o/b"}, paths: []string{"one.txt"}},
		serialFileSet{name: "two", via: manifest.ViaPush, repos: []string{"o/a", "o/b"}, paths: []string{"two.txt"}},
	)
	outcome, err := Apply(context.Background(), result, ApplyOptions{})
	if err != nil {
		t.Fatalf("Apply: %v (results %+v)", err, outcome)
	}
	if len(runner.overlaps) > 0 {
		t.Errorf("writes to %v overlapped, want one FileSet at a time per repository", runner.overlaps)
	}
	if runner.maxConc < 2 {
		t.Errorf("at most %d write at once, want repositories written in parallel", runner.maxConc)
	}
}

func TestApply_FileSetsForOneRepositoryKeepManifestOrder(t *testing.T) {
	runner := newBranchRunner("o/a")
	result := serialPlan(runner, quietPrinter(),
		serialFileSet{name: "one", via: manifest.ViaPush, repos: []string{"o/a"}, paths: []string{"one.txt"}},
		serialFileSet{name: "two", via: manifest.ViaPush, repos: []string{"o/a"}, paths: []string{"two.txt"}},
		serialFileSet{name: "three", via: manifest.ViaPush, repos: []string{"o/a"}, paths: []string{"three.txt"}},
	)
	outcome, err := Apply(context.Background(), result, ApplyOptions{})
	if err != nil {
		t.Fatalf("Apply: %v", err)
	}
	want := []string{"o/a one.txt", "o/a two.txt", "o/a three.txt"}
	if !slices.Equal(runner.written, want) {
		t.Errorf("written = %v, want %v", runner.written, want)
	}
	var got []string
	for _, r := range outcome.FileResults {
		got = append(got, r.Change.FileSet.Metadata.Name+" "+r.Change.Target)
	}
	if want := []string{"one o/a", "two o/a", "three o/a"}; !slices.Equal(got, want) {
		t.Errorf("results = %v, want %v", got, want)
	}
}

func TestApply_FileSetResultsKeepFileSetThenRepositoryOrder(t *testing.T) {
	runner := newBranchRunner("o/a", "o/b", "o/c")
	result := serialPlan(runner, quietPrinter(),
		serialFileSet{name: "one", via: manifest.ViaPush, repos: []string{"o/c", "o/a"}, paths: []string{"one.txt"}},
		serialFileSet{name: "two", via: manifest.ViaPush, repos: []string{"o/b", "o/a"}, paths: []string{"two.txt"}},
	)
	outcome, err := Apply(context.Background(), result, ApplyOptions{})
	if err != nil {
		t.Fatalf("Apply: %v", err)
	}
	var got []string
	for _, r := range outcome.FileResults {
		got = append(got, r.Change.FileSet.Metadata.Name+" "+r.Change.Target)
	}
	if want := []string{"one o/a", "one o/c", "two o/a", "two o/b"}; !slices.Equal(got, want) {
		t.Errorf("results = %v, want %v", got, want)
	}
}

func TestApply_FileSetsForOneRepositoryIgnoreCase(t *testing.T) {
	runner := newBranchRunner("o/r")
	runner.hold = 50 * time.Millisecond
	result := serialPlan(runner, quietPrinter(),
		serialFileSet{name: "one", via: manifest.ViaPush, repos: []string{"o/R"}, paths: []string{"one.txt"}},
		serialFileSet{name: "two", via: manifest.ViaPush, repos: []string{"o/r"}, paths: []string{"two.txt"}},
	)
	if _, err := Apply(context.Background(), result, ApplyOptions{}); err != nil {
		t.Fatalf("Apply: %v", err)
	}
	if len(runner.overlaps) > 0 {
		t.Errorf("writes to %v overlapped, want o/R and o/r treated as one repository", runner.overlaps)
	}
}

// Two pull request FileSets for a repository with no commits (one the same
// apply creates) are both pushed, as the plan shows: the first creates the
// first commits, the second commits on top of them.
func TestApply_FileSetsForARepositoryWithNoCommits(t *testing.T) {
	runner := newBranchRunner()
	runner.hold = 50 * time.Millisecond
	result := serialPlan(runner, quietPrinter(),
		serialFileSet{name: "one", via: manifest.ViaPullRequest, repos: []string{"o/new"}, paths: []string{"a.txt", "b.txt"}},
		serialFileSet{name: "two", via: manifest.ViaPullRequest, repos: []string{"o/new"}, paths: []string{"c.txt"}},
	)
	outcome, err := Apply(context.Background(), result, ApplyOptions{})
	if err != nil {
		t.Fatalf("Apply: %v (results %+v)", err, outcome.FileResults)
	}
	if want := []string{"o/new a.txt", "o/new b.txt", "o/new c.txt"}; !slices.Equal(runner.written, want) {
		t.Errorf("written = %v, want %v", runner.written, want)
	}
	for _, r := range outcome.FileResults {
		if r.Via != manifest.ViaPush {
			t.Errorf("%s: via %q, want push", r.Change.Path, r.Via)
		}
	}
	if len(runner.branches) > 0 || runner.prs > 0 {
		t.Errorf("branches %v and %d pull requests, want none", runner.branches, runner.prs)
	}
}

func TestApply_CanceledFileSetsForOneRepositoryStopBetween(t *testing.T) {
	runner := newBranchRunner("o/a")
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	runner.onWrite = func(_, path string) {
		if path == "one.txt" {
			cancel()
		}
	}
	result := serialPlan(runner, quietPrinter(),
		serialFileSet{name: "one", via: manifest.ViaPush, repos: []string{"o/a"}, paths: []string{"one.txt"}},
		serialFileSet{name: "two", via: manifest.ViaPush, repos: []string{"o/a"}, paths: []string{"two.txt"}},
	)
	if _, err := Apply(ctx, result, ApplyOptions{}); !errors.Is(err, context.Canceled) {
		t.Errorf("err = %v, want context.Canceled", err)
	}
	for _, w := range runner.written {
		if strings.HasSuffix(w, "two.txt") {
			t.Errorf("the second FileSet wrote after the cancel: %v", runner.written)
		}
	}
}

// The plan body lists the files of a repository in the groups apply
// delivers them in, each with how it is delivered: one group per commit or
// pull request.
func TestApply_DeliversTheGroupsThePlanShows(t *testing.T) {
	runner := newBranchRunner("o/a", "o/b")
	result := serialPlan(runner, quietPrinter(),
		serialFileSet{name: "one", via: manifest.ViaPullRequest, repos: []string{"o/a", "o/b"}, paths: []string{"a.txt", "b.txt"}},
		serialFileSet{name: "two", via: manifest.ViaPush, repos: []string{"o/a"}, paths: []string{"c.txt"}},
		serialFileSet{name: "three", via: manifest.ViaPullRequest, repos: []string{"o/a", "o/b"}, paths: []string{"d.txt"}},
		serialFileSet{name: "four", via: manifest.ViaPush, repos: []string{"o/a"}, paths: []string{"e.txt"}},
	)
	var shown []string
	for _, b := range planBlocks(nil, result.FileChanges, nil, nil, false) {
		for _, f := range b.Files {
			var paths []string
			for _, item := range f.Items {
				paths = append(paths, item.Path)
			}
			shown = append(shown, b.Names[0]+" "+f.Via+" "+strings.Join(paths, ","))
		}
	}
	if _, err := Apply(context.Background(), result, ApplyOptions{}); err != nil {
		t.Fatalf("Apply: %v", err)
	}
	// Repositories are applied in parallel; within one, order matters.
	byRepo := func(a, b string) int { return strings.Compare(a[:len("o/a")], b[:len("o/a")]) }
	slices.SortStableFunc(runner.deliveries, byRepo)
	slices.SortStableFunc(shown, byRepo)
	if len(shown) != 6 || !slices.Equal(shown, runner.deliveries) {
		t.Errorf("plan shows\n%s\napply delivered\n%s", strings.Join(shown, "\n"), strings.Join(runner.deliveries, "\n"))
	}
}
