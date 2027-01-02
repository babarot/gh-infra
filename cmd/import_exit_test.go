package cmd

import (
	"context"
	"io"
	"os"
	"path/filepath"
	"regexp"
	"runtime"
	"strings"
	"testing"

	"github.com/babarot/gh-infra/internal/manifest"
	"github.com/babarot/gh-infra/internal/ui"
)

var ansi = regexp.MustCompile("\x1b\\[[0-9;]*m")

// importGh answers as gh does for repositories with the description
// "remote" and nothing else, except that o/gone and o/lost do not exist and
// the labels of o/unread cannot be read.
const importGh = `#!/bin/sh
case "$*" in
  *o/gone*|*o/lost*) echo "GraphQL: Could not resolve to a Repository with the name 'o/gone'. (repository)" >&2; exit 1 ;;
  "label list --repo o/unread"*) echo "gh: Resource not accessible (HTTP 403)" >&2; exit 1 ;;
  "repo view"*) echo '{"description":"remote","visibility":"PUBLIC","mergeCommitAllowed":true}' ;;
  "api graphql"*) echo '{"autoMergeAllowed":false,"allowUpdateBranch":false,"squashMergeCommitTitle":"COMMIT_OR_PR_TITLE","squashMergeCommitMessage":"COMMIT_MESSAGES","mergeCommitTitle":"MERGE_MESSAGE","mergeCommitMessage":"PR_TITLE"}' ;;
  */environments*) echo '[{"total_count":0,"environments":[]}]' ;;
  */pages) echo "gh: Not Found (HTTP 404)" >&2; exit 1 ;;
  */rulesets*|*/milestones*|*/autolinks) echo '[]' ;;
  *"--jq {admin: "*) echo '{"admin":true,"security_and_analysis":{"secret_scanning":{"status":"disabled"},"secret_scanning_push_protection":{"status":"disabled"}}}' ;;
  */code-scanning/default-setup) echo '{"state":"not-configured"}' ;;
  *"--jq {"*) echo '{}' ;;
  *--jq*) ;;
  *" list"*) echo '[]' ;;
  *) echo '{}' ;;
esac
`

// runImportCmd runs import with args against importGh, without a terminal,
// and returns what it printed and the exit status main would use. The error
// main would print is added to stderr.
func runImportCmd(t *testing.T, args ...string) (stdout, stderr string, code int) {
	t.Helper()
	dir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, "gh"), []byte(importGh), 0o755); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PATH", dir+string(os.PathListSeparator)+os.Getenv("PATH"))

	errFile, err := os.Create(filepath.Join(dir, "stderr"))
	if err != nil {
		t.Fatal(err)
	}
	defer errFile.Close()
	oldErr := os.Stderr
	os.Stderr = errFile
	defer func() { os.Stderr = oldErr }()

	stdout = string(captureStdout(t, func() {
		// The package printer took the real stdout when it was made.
		defer ui.SetDefaultPrinter(ui.NewStandardPrinter())()
		c := newImportCmd()
		c.SetArgs(args)
		c.SilenceErrors, c.SilenceUsage = true, true
		if err := c.ExecuteContext(context.Background()); err != nil {
			var shown bool
			if code, shown = ExitCode(err); !shown {
				ui.FatalError(err)
				code = 1
			}
		}
	}))
	if _, err := errFile.Seek(0, io.SeekStart); err != nil {
		t.Fatal(err)
	}
	b, err := io.ReadAll(errFile)
	if err != nil {
		t.Fatal(err)
	}
	return ansi.ReplaceAllString(stdout, ""), ansi.ReplaceAllString(string(b), ""), code
}

// A repository that could not be imported fails the import, which still
// prints the others: only YAML, on stdout.
func TestImport_ExitStatus(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("gh is a shell script here")
	}
	for _, tt := range []struct {
		name     string
		args     []string
		code     int
		exported int
		stderr   []string
	}{
		{"all exported", []string{"o/a", "o/b"}, 0, 2, []string{"Import complete! 2 exported."}},
		{"a setting could not be read", []string{"o/unread"}, 0, 1, []string{"labels could not be read", "Import complete! 1 exported."}},
		{"one failed", []string{"o/gone", "o/a"}, 1, 1, []string{"Import finished with errors: 1 exported, 1 failed.", "Error: could not import 1 repository: o/gone\n"}},
		{"all failed", []string{"o/gone", "o/lost"}, 1, 0, []string{"Import finished with errors: 0 exported, 2 failed.", "Error: could not import 2 repositories: o/gone, o/lost\n"}},
	} {
		t.Run(tt.name, func(t *testing.T) {
			stdout, stderr, code := runImportCmd(t, tt.args...)
			if code != tt.code {
				t.Errorf("exit status %d, want %d", code, tt.code)
			}
			for _, want := range tt.stderr {
				if !strings.Contains(stderr, want) {
					t.Errorf("stderr lacks %q:\n%s", want, stderr)
				}
			}
			if tt.code != 0 {
				if n := strings.Count(stderr, "repository not found on GitHub"); n != len(tt.args)-tt.exported {
					t.Errorf("the reason is shown %d times on stderr, want once per failed repository:\n%s", n, stderr)
				}
			}
			if tt.exported == 0 {
				if stdout != "" {
					t.Errorf("stdout is not empty:\n%s", stdout)
				}
				return
			}
			path := filepath.Join(t.TempDir(), "out.yaml")
			if err := os.WriteFile(path, []byte(stdout), 0o644); err != nil {
				t.Fatal(err)
			}
			parsed, err := manifest.ParseAll(path, manifest.ParseOptions{Resolver: manifest.NewSourceResolver(nil)})
			if err != nil {
				t.Fatalf("stdout is not a manifest: %v\n%s", err, stdout)
			}
			if len(parsed.Repositories) != tt.exported {
				t.Errorf("%d repositories exported, want %d:\n%s", len(parsed.Repositories), tt.exported, stdout)
			}
		})
	}
}

// import --into writes what it could fetch, and fails when a repository was
// left out. A setting left as in the manifest is not a failure (ADR-018).
func TestImportInto_ExitStatus(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("gh is a shell script here")
	}
	const leftOut = "Error: could not import 1 repository: o/gone\n"
	for _, tt := range []struct {
		name   string
		repos  []string
		code   int
		first  string // the closing line of the run that writes
		second string // what the next run, with nothing to write, says on stdout
	}{
		{"all imported", []string{"a"}, 0, "Import complete! Updated 1 manifest.", "No changes detected\n"},
		{"a setting could not be read", []string{"unread"}, 0, "Import complete! Updated 1 manifest.", "No changes to write. See the warnings above."},
		{"one left out", []string{"a", "gone"}, 1, "Import finished with errors: updated 1 manifest, 1 repository skipped.", "No changes detected. Some repositories were skipped due to errors above."},
		{"both", []string{"unread", "gone"}, 1, "Import finished with errors: updated 1 manifest, 1 repository skipped.", "No changes to write. See the warnings above."},
	} {
		t.Run(tt.name, func(t *testing.T) {
			dir := t.TempDir()
			for _, name := range tt.repos {
				doc := "apiVersion: gh-infra/v1\nkind: Repository\nmetadata: {owner: o, name: " + name + "}\nspec:\n  description: local\n"
				if err := os.WriteFile(filepath.Join(dir, name+".yaml"), []byte(doc), 0o644); err != nil {
					t.Fatal(err)
				}
			}
			check := func(stderr string, code int) {
				t.Helper()
				if code != tt.code || strings.Contains(stderr, leftOut) != (tt.code == 1) {
					t.Errorf("exit status %d, want %d, and the repository named only then:\n%s", code, tt.code, stderr)
				}
			}

			_, stderr, code := runImportCmd(t, "--into="+dir, "--auto-approve")
			check(stderr, code)
			if !strings.Contains(stderr, tt.first) {
				t.Errorf("stderr lacks %q:\n%s", tt.first, stderr)
			}
			written, err := os.ReadFile(filepath.Join(dir, tt.repos[0]+".yaml"))
			if err != nil {
				t.Fatal(err)
			}
			if !strings.Contains(string(written), "description: remote") {
				t.Errorf("the fetched repository was not written:\n%s", written)
			}

			stdout, stderr, code := runImportCmd(t, "--into="+dir, "--auto-approve")
			check(stderr, code)
			if !strings.Contains(stdout, tt.second) {
				t.Errorf("stdout lacks %q:\n%s", tt.second, stdout)
			}
		})
	}
}
