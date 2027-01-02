package gh

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"testing"
	"time"
)

func TestIsWrite(t *testing.T) {
	for _, tt := range []struct {
		args  []string
		stdin bool
		want  bool
	}{
		{[]string{"api", "repos/o/r/branches/main/protection"}, false, false},
		{[]string{"api", "orgs/o"}, false, false},
		{[]string{"api", "repos/o/r", "--method", "GET", "-f", "x=1"}, false, false},
		{[]string{"api", "repos/o/r/actions/permissions", "--method", "PUT", "--input", "-"}, true, true},
		{[]string{"api", "repos/o/r/topics", "--method", "PUT", "--header", "Content-Type: application/json", "--input", "-"}, true, true},
		{[]string{"api", "repos/o/r/labels", "-f", "name=bug"}, false, true},
		{[]string{"api", "repos/o/r/vulnerability-alerts", "-X", "DELETE"}, false, true},
		{[]string{"api", "repos/o/r/rulesets", "--input", "-"}, true, true},
		{[]string{"api", "graphql", "-f", "query=query($owner:String!){repository(owner:$owner){id}}", "-f", "owner=o"}, false, false},
		{[]string{"api", "graphql", "-f", "query={viewer{login}}"}, false, false},
		{[]string{"api", "graphql", "-f", "query=mutation{x}"}, false, true},
		{[]string{"api", "graphql", "--input", "file"}, false, true},
		{[]string{"api", "graphql", "--input", "-"}, true, true},
		{[]string{"api", "repos/o/r/labels", "-f", "query=query"}, false, true},
		{[]string{"repo", "edit", "o/r", "--enable-wiki=false"}, false, true},
		{[]string{"repo", "view", "o/r", "--json", "name"}, false, false},
		{[]string{"label", "create", "bug", "--repo", "o/r"}, false, true},
		{[]string{"label", "create", "--repo", "o/r", "--color", "ff0000", "--", "list"}, false, true},
		{[]string{"label", "delete", "--repo", "o/r", "--yes", "--", "--help"}, false, true},
		{[]string{"label", "list", "--repo", "o/r"}, false, false},
		{[]string{"pr", "view", "--repo", "o/r", "--json", "url", "--jq", ".url", "--", "-foo"}, false, false},
		{[]string{"secret", "set", "TOKEN", "--repo", "o/r"}, true, true},
	} {
		if got := IsWrite(tt.args, tt.stdin); got != tt.want {
			t.Errorf("IsWrite(%q, %v) = %v, want %v", tt.args, tt.stdin, got, tt.want)
		}
	}
}

// scriptGH puts a gh that runs script first on PATH.
func scriptGH(t *testing.T, script string) {
	t.Helper()
	dir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, "gh"), []byte("#!/bin/sh\n"+script+"\n"), 0o755); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PATH", dir+string(os.PathListSeparator)+os.Getenv("PATH"))
}

// A process gh started and left behind holds gh's output open. It must not keep
// the run from ending, nor make a success a failure.
func TestRun_DoesNotWaitForWhatGHLeftBehind(t *testing.T) {
	const left = 15 // seconds the process left behind runs
	for _, tt := range []struct {
		name, script string
		cancel       bool
	}{
		{"interrupted", "echo out; sleep 15", true},
		{"gh succeeded", "echo out; sleep 15 &", false},
	} {
		t.Run(tt.name, func(t *testing.T) {
			scriptGH(t, tt.script)
			ctx, cancel := context.WithCancel(context.Background())
			defer cancel()
			if tt.cancel {
				time.AfterFunc(300*time.Millisecond, cancel)
			}
			start := time.Now()
			out, err := NewRunner(false).Run(ctx, "api", "x")
			if took := time.Since(start); took > (left-5)*time.Second {
				t.Errorf("took %v", took)
			}
			if tt.cancel && !Interrupted(err) {
				t.Errorf("err = %v, want one of an interrupt", err)
			}
			if !tt.cancel && (err != nil || string(out) != "out\n") {
				t.Errorf("Run = %q, %v, want gh's output", out, err)
			}
		})
	}
}

// An interrupt between two tries of a write must not hide that the first one
// may have reached GitHub.
func TestRun_InterruptedBetweenTries(t *testing.T) {
	for name, waitErr := range map[string]func(context.Context) error{
		"while waiting":              context.Context.Err,
		"just before the second try": func(context.Context) error { return nil },
	} {
		for _, tt := range []struct {
			stderr string
			wrote  bool
		}{
			{`Patch "https://api.github.com/repos/o/r": EOF`, true},
			{"gh: Server Error (HTTP 502)", true},
			{`Patch "https://api.github.com/repos/o/r": dial tcp: lookup api.github.com: no such host`, false},
		} {
			// The slot and the end of ctx are ready together, and either
			// can be taken: try both ways.
			for range 3 {
				calls := answeringGH(t, "", tt.stderr, false)
				ctx, cancel := context.WithCancel(context.Background())
				r := NewRunner(false)
				r.sleep = func(ctx context.Context, _ time.Duration) error {
					cancel()
					return waitErr(ctx)
				}
				w := WatchWrites(r, IsWrite)
				_, err := w.Run(ctx, "api", "repos/o/r", "--method", "PATCH")
				if !Interrupted(err) || !errors.Is(err, context.Canceled) {
					t.Errorf("%s, %s: err = %v, want context.Canceled", name, tt.stderr, err)
				}
				if w.Wrote() != tt.wrote || calls() != 1 {
					t.Errorf("%s, %s: Wrote = %v after %d calls, want %v after 1", name, tt.stderr, w.Wrote(), calls(), tt.wrote)
				}
			}
		}
	}
}

func TestWriteWatch(t *testing.T) {
	refused := &ExitError{ExitCode: 1, Stderr: "gh: Not Found (HTTP 404)", APIError: &APIError{Status: 404}}
	read, write := []string{"api", "repos/o/r"}, []string{"api", "repos/o/r", "--method", "PATCH"}
	for _, tt := range []struct {
		name string
		args []string
		once bool
		err  error
		want bool
	}{
		{"a read", read, false, nil, false},
		{"a killed read", read, false, &ExitError{ExitCode: -1}, false},
		{"a write", write, false, nil, true},
		{"a killed write", write, false, &ExitError{ExitCode: -1}, true},
		{"a refused write", write, false, refused, false},
		{"a write not started", write, false, context.Canceled, false},
		{"RunOnce is always a write", read, true, &OutcomeUnknownError{Err: &ExitError{ExitCode: -1}}, true},
		{"RunOnce not started", write, true, context.Canceled, false},
	} {
		w := WatchWrites(errRunner{tt.err}, IsWrite)
		if tt.once {
			_, _ = w.RunOnce(context.Background(), nil, tt.args...)
		} else {
			_, _ = w.Run(context.Background(), tt.args...)
		}
		if w.Wrote() != tt.want {
			t.Errorf("%s: Wrote = %v, want %v", tt.name, w.Wrote(), tt.want)
		}
	}
}

type errRunner struct{ err error }

func (r errRunner) Run(context.Context, ...string) ([]byte, error) { return nil, r.err }
func (r errRunner) RunWithStdin(context.Context, []byte, ...string) ([]byte, error) {
	return nil, r.err
}
func (r errRunner) RunOnce(context.Context, []byte, ...string) ([]byte, error) { return nil, r.err }
