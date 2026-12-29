package importer

import (
	"context"
	"encoding/base64"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/babarot/gh-infra/internal/fileset"
	"github.com/babarot/gh-infra/internal/gh"
	"github.com/babarot/gh-infra/internal/manifest"
)

const largeFileSet = `apiVersion: gh-infra/v1
kind: FileSet
metadata: {owner: o, name: s}
spec:
  repositories: [r]
  files:
    - {path: big, source: ./big.txt}
    - {path: small, source: ./small.txt}
`

func largeRunner(big, blob string, blobErr error) *gh.MockRunner {
	m := &gh.MockRunner{Strict: true, Errors: map[string]error{}, Responses: map[string][]byte{
		"api repos/o/r/contents/big":   []byte(big),
		"api repos/o/r/contents/small": []byte(`{"type":"file","encoding":"base64","content":"bmV3Cg=="}`),
		"api repos/o/r/git/blobs/abc":  []byte(blob),
	}}
	if blobErr != nil {
		m.Errors["api repos/o/r/git/blobs/abc"] = blobErr
	}
	return m
}

func diffLarge(t *testing.T, runner gh.Runner) ([]Change, error) {
	t.Helper()
	dir := t.TempDir()
	for name, content := range map[string]string{"fs.yaml": largeFileSet, "big.txt": "local\n", "small.txt": "old\n"} {
		if err := os.WriteFile(filepath.Join(dir, name), []byte(content), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	parsed, err := manifest.ParseAll(filepath.Join(dir, "fs.yaml"), manifest.ParseOptions{Resolver: &manifest.SourceResolver{}})
	if err != nil {
		t.Fatal(err)
	}
	return DiffFiles(context.Background(), runner, parsed.FileDocs, DiffFilesOptions{Shares: mustShares(t, parsed.FileDocs)})
}

func noneAnswer(size int) string {
	return fmt.Sprintf(`{"type":"file","encoding":"none","content":"","size":%d,"sha":"abc"}`, size)
}

// A file over 1 MB is imported with its content, not as an empty file.
func TestDiffFiles_LargeFile(t *testing.T) {
	large := strings.Repeat("a line\n", 200_000)
	blob := fmt.Sprintf(`{"encoding":"base64","content":%q}`, base64.StdEncoding.EncodeToString([]byte(large)))
	changes, err := diffLarge(t, largeRunner(noneAnswer(len(large)), blob, nil))
	if err != nil {
		t.Fatal(err)
	}
	if c := changes[0]; c.Type != fileset.ChangeUpdate || c.WriteMode != WriteSource || c.contentToWrite() != large {
		t.Errorf("%s by %s of %d bytes, want an update of the source with %d", c.Type, c.WriteMode, len(c.contentToWrite()), len(large))
	}
}

// What is not a file has nothing to import: it is skipped with the reason,
// and the other files are imported.
func TestDiffFiles_NotRegularIsSkipped(t *testing.T) {
	cut := `{"type":"file","encoding":"base64","size":1048576,"sha":"link","content":"` + base64.StdEncoding.EncodeToString(make([]byte, 1<<20)) + `"}`
	for answer, reason := range map[string]string{
		`{"type":"submodule"}`: "is a submodule on GitHub, not a file",
		`{"type":"symlink"}`:   "is a symlink on GitHub that does not lead to a file",
		`[]`:                   "is a directory on GitHub, not a file",
		cut:                    "is a symlink on GitHub to a file of 1 MB or more, which cannot be read through the link",
	} {
		t.Run(reason, func(t *testing.T) {
			changes, err := diffLarge(t, largeRunner(answer, "", nil))
			if err != nil {
				t.Fatal(err)
			}
			if c := changes[0]; c.Type != fileset.ChangeNoOp || c.WriteMode != WriteSkip || !c.Unwritable || c.Reason != reason {
				t.Errorf("%s by %s, unwritable %v, reason %q", c.Type, c.WriteMode, c.Unwritable, c.Reason)
			}
			if c := changes[1]; c.Type != fileset.ChangeUpdate || c.Desired != "new\n" {
				t.Errorf("the other file: %s to %q", c.Type, c.Desired)
			}
		})
	}
}

// A large file whose content cannot be read is an error, also on a 404: it
// must not pass for a file that GitHub does not have.
func TestDiffFiles_LargeFileUnreadable(t *testing.T) {
	for _, blobErr := range []error{gh.ErrForbidden, gh.ErrNotFound} {
		_, err := diffLarge(t, largeRunner(noneAnswer(2_000_000), "", blobErr))
		if err == nil || errors.Is(err, context.Canceled) || !strings.Contains(err.Error(), "fetch big from o/r: read blob: ") {
			t.Errorf("%v: err = %v", blobErr, err)
		}
	}
}
