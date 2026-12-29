package fileset

import (
	"strings"
	"testing"
)

func TestApplyPatches(t *testing.T) {
	tests := []struct {
		name    string
		content string
		patches []string
		want    string
		wantErr bool
		errText string // part of the error, which wantErr need not repeat
	}{
		{
			name:    "no patches",
			content: "hello\n",
			patches: nil,
			want:    "hello\n",
		},
		{
			name:    "empty patch string",
			content: "hello\n",
			patches: []string{""},
			errText: "patches[0]: has no change to apply",
		},
		{
			name: "single patch replacing lines",
			content: `[tagpr]
	releaseBranch = main
	vPrefix = true
	versionFile = VERSION
	changelog = true
`,
			patches: []string{
				`--- a/.tagpr
+++ b/.tagpr
@@ -1,5 +1,5 @@
 [tagpr]
 	releaseBranch = main
-	vPrefix = true
-	versionFile = VERSION
+	vPrefix = false
+	versionFile = src/version.ts,deno.json,package.json
 	changelog = true
`,
			},
			want: `[tagpr]
	releaseBranch = main
	vPrefix = false
	versionFile = src/version.ts,deno.json,package.json
	changelog = true
`,
		},
		{
			// As the manifest parser reads a patch at the end of a document.
			name:    "no line break at the end",
			content: "one\ntwo\n",
			patches: []string{"--- a/f\n+++ b/f\n@@ -1,2 +1,2 @@\n-one\n+ONE\n two"},
			want:    "ONE\ntwo\n",
		},
		{
			name:    "patch adding lines",
			content: "line1\nline3\n",
			patches: []string{
				"--- a/f\n+++ b/f\n@@ -1,2 +1,3 @@\n line1\n+line2\n line3\n",
			},
			want: "line1\nline2\nline3\n",
		},
		{
			name:    "patch removing lines",
			content: "line1\nline2\nline3\n",
			patches: []string{
				"--- a/f\n+++ b/f\n@@ -1,3 +1,2 @@\n line1\n-line2\n line3\n",
			},
			want: "line1\nline3\n",
		},
		{
			name:    "multiple patches applied in sequence",
			content: "aaa\nbbb\nccc\n",
			patches: []string{
				"--- a/f\n+++ b/f\n@@ -1,3 +1,3 @@\n aaa\n-bbb\n+bbb2\n ccc\n",
				"--- a/f\n+++ b/f\n@@ -1,3 +1,3 @@\n aaa\n bbb2\n-ccc\n+ccc2\n",
			},
			want: "aaa\nbbb2\nccc2\n",
		},
		{
			name:    "text that is not a patch",
			content: "hello\n",
			patches: []string{"--- a/f\n+++ b/f\n@@ -1 +1 @@\n-hello\n+bye\n", "not a valid patch"},
			errText: "patches[1]: has no change to apply",
		},
		{
			name:    "headers without a hunk",
			content: "hello\n",
			patches: []string{"--- a/f\n+++ b/f\n"},
			errText: "patches[0]: has no change to apply",
		},
		{
			name:    "only a mode change",
			content: "hello\n",
			patches: []string{"diff --git a/f b/f\nold mode 100644\nnew mode 100755\n"},
			errText: "patches[0]: has no change to apply",
		},
		{
			name:    "two files",
			content: "hello\n",
			patches: []string{"--- a/f\n+++ b/f\n@@ -1 +1 @@\n-hello\n+bye\n--- a/g\n+++ b/g\n@@ -1 +1 @@\n-x\n+y\n"},
			errText: "patches[0]: changes 2 files (b/f, b/g)",
		},
		{
			name:    "two files, the second deleted",
			content: "hello\n",
			patches: []string{"diff --git a/f b/f\n--- a/f\n+++ b/f\n@@ -1 +1 @@\n-hello\n+bye\ndiff --git a/g b/g\ndeleted file mode 100644\n--- a/g\n+++ /dev/null\n@@ -1 +0,0 @@\n-x\n"},
			errText: "patches[0]: changes 2 files (f, g)",
		},
		{
			name:    "git format-patch of one file",
			content: "hello\n",
			patches: []string{"From 0123 Mon Sep 17 00:00:00 2001\nSubject: [PATCH] bye\n\n---\n f | 2 +-\n\ndiff --git a/f b/f\nindex 1..2 100644\n--- a/f\n+++ b/f\n@@ -1 +1 @@\n-hello\n+bye\n-- \n2.50.0\n"},
			want:    "bye\n",
		},
		{
			name:    "context mismatch returns error",
			content: "wrong content\n",
			patches: []string{
				"--- a/f\n+++ b/f\n@@ -1,1 +1,1 @@\n-expected line\n+new line\n",
			},
			wantErr: true,
		},
		{
			name:    "second patch fails after first succeeds",
			content: "aaa\nbbb\n",
			patches: []string{
				"--- a/f\n+++ b/f\n@@ -1,2 +1,2 @@\n aaa\n-bbb\n+ccc\n",
				"--- a/f\n+++ b/f\n@@ -1,1 +1,1 @@\n-nonexistent\n+xxx\n",
			},
			wantErr: true,
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got, err := ApplyPatches(tt.content, tt.patches)
			if wantErr := tt.wantErr || tt.errText != ""; (err != nil) != wantErr {
				t.Fatalf("ApplyPatches() error = %v, wantErr %v", err, wantErr)
			}
			if err != nil && !strings.Contains(err.Error(), tt.errText) {
				t.Fatalf("ApplyPatches() error = %v, want %q", err, tt.errText)
			}
			if err == nil && got != tt.want {
				t.Errorf("ApplyPatches() =\n%q\nwant:\n%q", got, tt.want)
			}
		})
	}
}

func TestGeneratePatch(t *testing.T) {
	tests := []struct {
		name    string
		base    string
		desired string
		path    string
		wantErr bool
		empty   bool // expect empty patch (no diff)
	}{
		{
			name:    "identical content returns empty",
			base:    "hello\nworld\n",
			desired: "hello\nworld\n",
			path:    "test.txt",
			empty:   true,
		},
		{
			name:    "basic diff",
			base:    "line1\nline2\nline3\n",
			desired: "line1\nmodified\nline3\n",
			path:    "config.yaml",
		},
		{
			name:    "addition at end",
			base:    "line1\nline2\n",
			desired: "line1\nline2\nline3\n",
			path:    "file.txt",
		},
		{
			name:    "handles missing trailing newline",
			base:    "hello",
			desired: "hello\nworld",
			path:    "f.txt",
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			patch, err := GeneratePatch(tt.base, tt.desired, tt.path)
			if (err != nil) != tt.wantErr {
				t.Fatalf("GeneratePatch() error = %v, wantErr %v", err, tt.wantErr)
			}
			if tt.wantErr {
				return
			}
			if tt.empty {
				if patch != "" {
					t.Errorf("expected empty patch, got:\n%s", patch)
				}
				return
			}
			if patch == "" {
				t.Fatal("expected non-empty patch")
			}

			// Round-trip: apply the patch to base and verify it matches desired
			base := EnsureTrailingNewline(tt.base)
			desired := EnsureTrailingNewline(tt.desired)
			result, err := ApplyPatches(base, []string{patch})
			if err != nil {
				t.Fatalf("round-trip apply failed: %v", err)
			}
			if result != desired {
				t.Errorf("round-trip mismatch:\ngot:  %q\nwant: %q", result, desired)
			}
		})
	}
}
