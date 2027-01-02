package infra

import (
	"context"
	"encoding/base64"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"

	"github.com/babarot/gh-infra/internal/gh"
)

// importRunner answers import --into for repositories o/a and o/b: each
// has description "remote" and nothing else, and fetching its file f.txt
// returns what contents says (an error, or content when nil).
type importRunner struct {
	contents map[string]error // "o/a" → error from the contents API
	onFile   func(repo string)
	mu       sync.Mutex
}

func (r *importRunner) Run(ctx context.Context, args ...string) ([]byte, error) {
	cmd := strings.Join(args, " ")
	switch {
	case strings.HasPrefix(cmd, "repo view"):
		return []byte(`{"description":"remote","visibility":"PUBLIC"}`), nil
	case strings.Contains(cmd, "/contents/f.txt"):
		for _, repo := range []string{"o/a", "o/b"} {
			if !strings.Contains(strings.ToLower(cmd), "repos/"+repo+"/") {
				continue
			}
			if r.onFile != nil {
				r.onFile(repo)
			}
			r.mu.Lock()
			err := r.contents[repo]
			r.mu.Unlock()
			if err != nil {
				return nil, err
			}
			enc := base64.StdEncoding.EncodeToString([]byte("remote\n"))
			return fmt.Appendf(nil, `{"content":%q,"encoding":"base64"}`, enc), nil
		}
	}
	// Everything else of the repository is empty, in the shape GitHub
	// answers: a list that does not parse is read as unreadable.
	switch {
	case strings.Contains(cmd, "/environments"):
		return []byte(`[{"total_count":0,"environments":[]}]`), nil
	case strings.Contains(cmd, "/rulesets") || strings.Contains(cmd, "/milestones") || strings.HasSuffix(cmd, "/autolinks"):
		return []byte("[]"), nil
	case strings.HasSuffix(cmd, "--jq {admin: .permissions.admin, security_and_analysis}"):
		return []byte(`{"admin":true,"security_and_analysis":{"secret_scanning":{"status":"disabled"},"secret_scanning_push_protection":{"status":"disabled"}}}`), nil
	case strings.HasSuffix(cmd, "/code-scanning/default-setup"):
		return []byte(`{"state":"not-configured"}`), nil
	case strings.HasPrefix(cmd, "api graphql"):
		// The merge settings, which GitHub's GraphQL API always returns.
		return []byte(`{"autoMergeAllowed":false,"allowUpdateBranch":false,"squashMergeCommitTitle":"COMMIT_OR_PR_TITLE","squashMergeCommitMessage":"COMMIT_MESSAGES","mergeCommitTitle":"MERGE_MESSAGE","mergeCommitMessage":"PR_TITLE"}`), nil
	case strings.Contains(cmd, "--jq {"):
		return []byte("{}"), nil
	case strings.Contains(cmd, "--jq"):
		return nil, nil
	case strings.Contains(cmd, " list"):
		return []byte("[]"), nil
	case args[0] == "api":
		return []byte("{}"), nil
	}
	return nil, nil
}

func (r *importRunner) RunWithStdin(ctx context.Context, _ []byte, args ...string) ([]byte, error) {
	return r.Run(ctx, args...)
}

func (r *importRunner) RunOnce(ctx context.Context, body []byte, args ...string) ([]byte, error) {
	return r.RunWithStdin(ctx, body, args...)
}

func writeImportManifests(t *testing.T) string {
	t.Helper()
	dir := t.TempDir()
	var docs []string
	for _, name := range []string{"a", "b"} {
		docs = append(docs, fmt.Sprintf("apiVersion: gh-infra/v1\nkind: Repository\nmetadata:\n  owner: o\n  name: %s\nspec:\n  description: local\n", name))
	}
	docs = append(docs, "apiVersion: gh-infra/v1\nkind: FileSet\nmetadata:\n  owner: o\nspec:\n  repositories: [a, b]\n  files:\n    - path: f.txt\n      content: local\n")
	if err := os.WriteFile(filepath.Join(dir, "m.yaml"), []byte(strings.Join(docs, "---\n")), 0o644); err != nil {
		t.Fatal(err)
	}
	return dir
}

// diffTargets returns the targets with repository diffs and with file changes.
func diffTargets(d *ImportDiff) (repos, files []string) {
	for _, fd := range d.Plan.RepoDiffs {
		repos = append(repos, fd.Target)
	}
	for _, c := range d.Plan.FileChanges {
		files = append(files, c.Target)
	}
	return uniqueStrings(repos), uniqueStrings(files)
}

// A file that cannot be read is not "no change": its repository is
// reported and left out as a whole, while the others are imported.
func TestImportInto_FileFetchErrorSkipsTarget(t *testing.T) {
	for _, err := range []error{errors.New("HTTP 502"), fmt.Errorf("contents: %w", gh.ErrForbidden), gh.ErrRateLimited} {
		runner := &importRunner{contents: map[string]error{"o/a": err}}
		d, ierr := ImportInto(context.Background(), runner, nil, writeImportManifests(t))
		if ierr != nil {
			t.Fatalf("%v: ImportInto: %v", err, ierr)
		}
		if strings.Join(d.FailedTargets, ",") != "o/a" {
			t.Errorf("%v: FailedTargets = %v, want o/a", err, d.FailedTargets)
		}
		repos, files := diffTargets(d)
		if strings.Join(repos, ",") != "o/b" || strings.Join(files, ",") != "o/b" {
			t.Errorf("%v: repo diffs for %v, file changes for %v; want o/b only", err, repos, files)
		}
	}
}

func TestImportInto_MissingFileIsNoChange(t *testing.T) {
	runner := &importRunner{contents: map[string]error{"o/a": gh.ErrNotFound}}
	d, err := ImportInto(context.Background(), runner, nil, writeImportManifests(t))
	if err != nil {
		t.Fatal(err)
	}
	if len(d.FailedTargets) != 0 {
		t.Errorf("FailedTargets = %v, want none", d.FailedTargets)
	}
	repos, _ := diffTargets(d)
	if strings.Join(repos, ",") != "o/a,o/b" {
		t.Errorf("repo diffs for %v, want both", repos)
	}
}

func TestImportInto_UnauthorizedStops(t *testing.T) {
	runner := &importRunner{contents: map[string]error{"o/a": gh.ErrUnauthorized}}
	_, err := ImportInto(context.Background(), runner, nil, writeImportManifests(t))
	if !errors.Is(err, gh.ErrUnauthorized) {
		t.Fatalf("err = %v, want unauthorized", err)
	}
}

// Canceled while fetching the last target's file, by a gh process that
// fails with an error of its own.
func TestImportInto_CanceledWhileFetchingFiles(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	runner := &importRunner{contents: map[string]error{"o/a": nil, "o/b": errors.New("signal: killed")}}
	runner.onFile = func(repo string) {
		if repo == "o/b" {
			cancel()
		}
	}
	_, err := ImportInto(ctx, runner, nil, writeImportManifests(t))
	if !errors.Is(err, context.Canceled) {
		t.Fatalf("err = %v, want context.Canceled", err)
	}
}

// Names are compared without case, as GitHub does: the argument with the
// manifests, and a Repository with the FileSets that write to it. The output
// has one block, named as the Repository is.
func TestImportInto_NamesInAnotherCase(t *testing.T) {
	for _, args := range [][]string{nil, {"O/A"}, {"o/a", "O/a"}} {
		dir := t.TempDir()
		docs := "apiVersion: gh-infra/v1\nkind: Repository\nmetadata: {owner: o, name: a}\nspec:\n  description: local\n" +
			"---\napiVersion: gh-infra/v1\nkind: FileSet\nmetadata: {owner: O}\nspec:\n  repositories: [a]\n  files:\n    - path: f.txt\n      content: local\n"
		if err := os.WriteFile(filepath.Join(dir, "m.yaml"), []byte(docs), 0o644); err != nil {
			t.Fatal(err)
		}
		var d *ImportDiff
		var err error
		stdout, stderr := captureOutput(t, func() {
			d, err = ImportInto(context.Background(), &importRunner{}, args, dir)
		})
		if err != nil {
			t.Fatalf("%v: %v", args, err)
		}
		if !d.Matched {
			t.Errorf("%v: matched nothing", args)
			continue
		}
		repos, files := diffTargets(d)
		if strings.Join(repos, ",") != "o/a" || strings.Join(files, ",") != "o/a" {
			t.Errorf("%v: repo diffs for %v, file changes for %v; want o/a for both", args, repos, files)
		}
		if strings.Count(stdout, "will be updated") != 1 {
			t.Errorf("%v: want one block:\n%s", args, stdout)
		}
		if strings.Count(stderr, "...\n") != 3 || !strings.Contains(stderr, "  o/a...\n") {
			t.Errorf("%v: want the one row o/a:\n%s", args, stderr)
		}
	}
}
