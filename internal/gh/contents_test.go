package gh

import (
	"context"
	"encoding/base64"
	"errors"
	"fmt"
	"strings"
	"testing"
)

const (
	contentsCmd = "api repos/o/r/contents/dir/f"
	blobCmd     = "api repos/o/r/git/blobs/abc"
)

func b64(s string) string { return base64.StdEncoding.EncodeToString([]byte(s)) }

// The answers have the shapes GitHub gave when they were read in 2026-12.
func TestReadFile(t *testing.T) {
	const mib = 1 << 20
	large := strings.Repeat("0123456\xff", mib/8) + "end"
	exact := strings.Repeat("a", mib)
	none := fmt.Sprintf(`{"type":"file","encoding":"none","content":"","size":%d,"sha":"abc"}`, len(large))
	inline := func(content, sha string) string {
		return fmt.Sprintf(`{"type":"file","encoding":"base64","content":%q,"size":%d,"sha":%q}`, b64(content), len(content), sha)
	}
	blob := func(content string) string {
		return fmt.Sprintf(`{"encoding":"base64","content":%q,"size":%d}`, b64(content), len(content))
	}
	for name, tt := range map[string]struct {
		contents, blob string
		blobErr        error
		want           string
		reason         string // of a NotRegularError
		err            string // of any other error
	}{
		"file":                       {contents: inline("hello\n", "x"), want: "hello\n"},
		"line breaks in base64":      {contents: `{"type":"file","encoding":"base64","content":"aGVs\nbG8=\n"}`, want: "hello"},
		"empty file":                 {contents: inline("", "x"), want: ""},
		"symlink to a small file":    {contents: inline("target", "sha-of-the-link"), want: "target"},
		"over 1 MB, not UTF-8":       {contents: none, blob: blob(large), want: large},
		"exactly 1 MiB":              {contents: inline(exact, blobSHA(exact)), want: exact},
		"symlink to a large file":    {contents: inline(large[:mib], "sha-of-the-link"), reason: "is a symlink on GitHub to a file of 1 MB or more, which cannot be read through the link"},
		"symlink to no file":         {contents: `{"type":"symlink","size":11,"sha":"abc","target":"../include/"}`, reason: "is a symlink on GitHub that does not lead to a file"},
		"submodule":                  {contents: `{"type":"submodule","size":0,"sha":"abc"}`, reason: "is a submodule on GitHub, not a file"},
		"directory":                  {contents: `[{"type":"file","path":"dir/f/a"}]`, reason: "is a directory on GitHub, not a file"},
		"no encoding":                {contents: `{"content":"text"}`, err: "unexpected answer of the Contents API"},
		"not JSON":                   {contents: "nope", err: "parse file response"},
		"bad base64":                 {contents: `{"type":"file","encoding":"base64","content":"%"}`, err: "decode base64"},
		"blob shorter than the file": {contents: none, blob: blob("short"), err: "read blob: got 5 bytes of 1048579"},
		"blob without base64":        {contents: none, blob: `{"encoding":"utf-8","content":"x"}`, err: `read blob: unexpected encoding "utf-8"`},
		"blob not readable":          {contents: none, blobErr: ErrForbidden, err: "read blob: "},
		"blob not found":             {contents: none, blobErr: ErrNotFound, err: "read blob: "},
	} {
		t.Run(name, func(t *testing.T) {
			m := &MockRunner{Strict: true, Responses: map[string][]byte{contentsCmd: []byte(tt.contents)}, Errors: map[string]error{}}
			if tt.blob != "" {
				m.Responses[blobCmd] = []byte(tt.blob)
			}
			if tt.blobErr != nil {
				m.Errors[blobCmd] = tt.blobErr
			}
			f, err := ReadFile(context.Background(), m.Run, "o/r", "dir/f", "")
			notRegular, isNotRegular := errors.AsType[*NotRegularError](err)
			switch {
			case tt.reason != "":
				if !isNotRegular || notRegular.Error() != tt.reason {
					t.Errorf("err = %v, want a NotRegularError %q", err, tt.reason)
				}
			case tt.err != "":
				if err == nil || isNotRegular || !strings.Contains(err.Error(), tt.err) {
					t.Errorf("err = %v, want %q", err, tt.err)
				}
				if errors.Is(err, ErrNotFound) {
					t.Errorf("%v passes for a missing file", err)
				}
			case err != nil:
				t.Error(err)
			case f.Content != tt.want:
				t.Errorf("read %d bytes, want %d", len(f.Content), len(tt.want))
			}
		})
	}
}

func TestReadFile_MissingFileAndRef(t *testing.T) {
	m := &MockRunner{Strict: true,
		Responses: map[string][]byte{contentsCmd + "?ref=v1": []byte(`{"type":"file","encoding":"base64","content":"eA=="}`)},
		Errors:    map[string]error{contentsCmd: ErrNotFound}}
	if _, err := ReadFile(context.Background(), m.Run, "o/r", "dir/f", ""); !errors.Is(err, ErrNotFound) {
		t.Errorf("err = %v, want ErrNotFound", err)
	}
	if f, err := ReadFile(context.Background(), m.Run, "o/r", "dir/f", "v1"); err != nil || f.Content != "x" {
		t.Errorf("at v1: %+v, %v", f, err)
	}
}

// Whether a large file exists is known without its content.
func TestStatFile(t *testing.T) {
	m := &MockRunner{Strict: true, Responses: map[string][]byte{contentsCmd: []byte(`{"type":"file","encoding":"none","content":"","size":2000000,"sha":"abc"}`)}}
	if err := StatFile(context.Background(), m.Run, "o/r", "dir/f"); err != nil || len(m.Called) != 1 {
		t.Errorf("err = %v after %d calls, want none after 1", err, len(m.Called))
	}
	m.Responses[contentsCmd] = []byte("[]")
	if _, ok := errors.AsType[*NotRegularError](StatFile(context.Background(), m.Run, "o/r", "dir/f")); !ok {
		t.Error("a directory passes for a file")
	}
}
