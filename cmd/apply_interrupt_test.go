package cmd

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"os"
	"path/filepath"
	"runtime"
	"syscall"
	"testing"
	"time"
)

// An interrupted apply -o json prints its document before it exits as the
// signal says, with what was applied, cut short and not tried.
func TestApplyJSON_Interrupted(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("gh is a shell script here")
	}
	for _, tt := range []struct {
		signal syscall.Signal
		code   int
	}{{syscall.SIGINT, 130}, {syscall.SIGTERM, 143}} {
		dir := t.TempDir()
		started := filepath.Join(dir, "started")
		write := func(name, content string, mode os.FileMode) {
			if err := os.WriteFile(filepath.Join(dir, name), []byte(content), mode); err != nil {
				t.Fatal(err)
			}
		}
		write("gh", `#!/bin/sh
case "$*" in
  "repo edit"*--homepage*) touch "`+started+`"; exec sleep 30 ;;
  "repo view"*) echo '{"description":"old","homepageUrl":"","visibility":"PUBLIC","isArchived":false,"defaultBranchRef":{"name":"main"}}' ;;
  "variable list"*) echo '[]' ;;
  *) echo '{}' ;;
esac
`, 0o755)
		write("repo.yaml", `apiVersion: gh-infra/v1
kind: Repository
metadata: {owner: o, name: r}
spec:
  description: new
  homepage: https://example.com
  variables: [{name: A, value: "1"}]
`, 0o644)
		t.Setenv("PATH", dir+string(os.PathListSeparator)+os.Getenv("PATH"))

		ctx, cancel := context.WithCancelCause(context.Background())
		go func() {
			for deadline := time.Now().Add(20 * time.Second); time.Now().Before(deadline); time.Sleep(10 * time.Millisecond) {
				if _, err := os.Stat(started); err == nil {
					break
				}
			}
			cancel(&InterruptError{Signal: tt.signal})
		}()

		out := captureStdout(t, func() {
			err := runApply(ctx, []string{filepath.Join(dir, "repo.yaml")}, applyCommandOptions{AutoApprove: true, Output: "json"})
			if e, ok := errors.AsType[*ExitError](err); !ok || e.Code != tt.code {
				t.Errorf("%v: err = %v, want exit status %d", tt.signal, err, tt.code)
			}
		})
		var doc struct {
			Interrupted bool
			Changes     []struct{ Status string }
		}
		if err := json.Unmarshal(out, &doc); err != nil {
			t.Fatalf("%v: stdout is not a document: %v\n%s", tt.signal, err, out)
		}
		if len(doc.Changes) != 3 || !doc.Interrupted || doc.Changes[0].Status != "applied" || doc.Changes[1].Status != "failed" || doc.Changes[2].Status != "not_applied" {
			t.Errorf("%v: document:\n%s", tt.signal, out)
		}
	}
}

func captureStdout(t *testing.T, f func()) []byte {
	t.Helper()
	r, w, err := os.Pipe()
	if err != nil {
		t.Fatal(err)
	}
	stdout := os.Stdout
	os.Stdout = w
	defer func() { os.Stdout = stdout }()
	read := make(chan []byte)
	go func() {
		data, _ := io.ReadAll(r)
		read <- data
	}()
	f()
	_ = w.Close()
	return <-read
}
