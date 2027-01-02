package infra

import (
	"context"
	"io"
	"os"
	"strings"
	"testing"

	"github.com/babarot/gh-infra/internal/gh"
	"github.com/babarot/gh-infra/internal/ui"
)

// labelsForbidden answers as importRunner does, except that the labels of
// o/a cannot be read.
type labelsForbidden struct{ importRunner }

func (r *labelsForbidden) Run(ctx context.Context, args ...string) ([]byte, error) {
	if strings.HasPrefix(strings.Join(args, " "), "label list --repo o/a") {
		return nil, gh.ErrForbidden
	}
	return r.importRunner.Run(ctx, args...)
}

// captureOutput runs f with os.Stdout and os.Stderr captured.
func captureOutput(t *testing.T, f func()) (stdout, stderr string) {
	t.Helper()
	read := func(r *os.File, into *string, done chan<- struct{}) {
		b, _ := io.ReadAll(r)
		*into = string(b)
		close(done)
	}
	outR, outW, err := os.Pipe()
	if err != nil {
		t.Fatal(err)
	}
	errR, errW, err := os.Pipe()
	if err != nil {
		t.Fatal(err)
	}
	oldOut, oldErr := os.Stdout, os.Stderr
	os.Stdout, os.Stderr = outW, errW
	// The package printer took the real ones when it was made.
	defer ui.SetDefaultPrinter(ui.NewStandardPrinter())()
	outDone, errDone := make(chan struct{}), make(chan struct{})
	go read(outR, &stdout, outDone)
	go read(errR, &stderr, errDone)
	defer func() {
		os.Stdout, os.Stderr = oldOut, oldErr
	}()
	f()
	_ = outW.Close()
	_ = errW.Close()
	<-outDone
	<-errDone
	return stdout, stderr
}

// import says on stderr what it could not read and left out of the YAML,
// which cannot tell it from what GitHub does not have.
func TestImportWarnsAboutUnread(t *testing.T) {
	var runErr error
	stdout, stderr := captureOutput(t, func() {
		runErr = Import(context.Background(), &labelsForbidden{}, []string{"o/a", "o/b"}, nil)
	})
	if runErr != nil {
		t.Fatal(runErr)
	}
	if !strings.Contains(stderr, "o/a  labels could not be read and are left out") {
		t.Errorf("no warning for o/a on stderr:\n%s", stderr)
	}
	if strings.Contains(stderr, "o/b  ") {
		t.Errorf("a warning for o/b, which was read:\n%s", stderr)
	}
	if strings.Contains(stdout, "could not be read") {
		t.Errorf("the warning is in the YAML on stdout:\n%s", stdout)
	}
	if strings.Count(stdout, "kind: Repository") != 2 {
		t.Errorf("want both repositories exported:\n%s", stdout)
	}
}

func TestImportSelectedFields(t *testing.T) {
	var runErr error
	stdout, stderr := captureOutput(t, func() {
		runErr = Import(context.Background(), &labelsForbidden{}, []string{"o/a", "o/b"}, []string{"description", "security.secret_scanning"})
	})
	if runErr != nil {
		t.Fatal(runErr)
	}
	if strings.Count(stdout, "description: remote") != 2 || strings.Count(stdout, "secret_scanning: false") != 2 || strings.Count(stdout, "kind: Repository") != 2 || !strings.Contains(stdout, "\n---\n") {
		t.Fatalf("expected two selected manifests:\n%s", stdout)
	}
	for _, key := range []string{"visibility:", "features:", "merge_strategy:", "secret_scanning_push_protection:"} {
		if strings.Contains(stdout, key) {
			t.Errorf("unexpected field %q:\n%s", key, stdout)
		}
	}
	if strings.Contains(stderr, "could not be read") {
		t.Errorf("warned about a field that is not selected:\n%s", stderr)
	}

	_, stderr = captureOutput(t, func() {
		runErr = Import(context.Background(), &labelsForbidden{}, []string{"o/a"}, []string{"labels"})
	})
	if runErr != nil {
		t.Fatal(runErr)
	}
	if !strings.Contains(stderr, "labels could not be read and are left out") {
		t.Errorf("no warning about the selected field:\n%s", stderr)
	}
}

// A repository named twice, in any case, is fetched and exported once. Two
// rows of one name would also keep the spinner from ending.
func TestImport_RepositoryNamedTwice(t *testing.T) {
	var runErr error
	stdout, stderr := captureOutput(t, func() {
		runErr = Import(context.Background(), &importRunner{}, []string{"o/a", "o/b", "o/a", "O/A"}, []string{"description"})
	})
	if runErr != nil {
		t.Fatal(runErr)
	}
	if strings.Count(stdout, "kind: Repository") != 2 || strings.Count(stdout, "name: a\n") != 1 || strings.Contains(stdout, "name: A") {
		t.Errorf("want o/a and o/b once each:\n%s", stdout)
	}
	if strings.Count(strings.ToLower(stderr), "o/a...") != 1 || !strings.Contains(stderr, "2 repositories") {
		t.Errorf("want one row for o/a:\n%s", stderr)
	}
}
