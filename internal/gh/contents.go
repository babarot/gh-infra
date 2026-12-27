package gh

import (
	"bytes"
	"context"
	"crypto/sha1"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
)

// RunFunc runs a gh command that only reads, as Runner.Run does.
type RunFunc func(ctx context.Context, args ...string) ([]byte, error)

// File is a file of a repository as GitHub has it.
type File struct {
	Content string
	SHA     string
}

// NotRegularError says that a path exists on GitHub but has no file content
// to compare or to deliver. It is not an empty file.
type NotRegularError struct {
	Reason string // for example "is a submodule on GitHub, not a file"
}

func (e *NotRegularError) Error() string { return e.Reason }

// contents is the answer of the Contents API for one path. A submodule and
// a symlink that leads to no file have no encoding; a file over 1 MB has
// the encoding "none" and no content.
// Behind a symlink, a file over 1 MB is cut to its first 1 MiB without a word.
type contents struct {
	Type     string `json:"type"`
	Content  string `json:"content"`
	Encoding string `json:"encoding"`
	Size     int    `json:"size"`
	SHA      string `json:"sha"`
}

// maxInline is the most content the Contents API answers with.
const maxInline = 1 << 20

// ReadFile reads a file through the Contents API, and through the Blobs API
// when it is over 1 MB (up to 100 MB). An empty ref is the default branch.
// A missing file is ErrNotFound, and what is not a file a NotRegularError.
func ReadFile(ctx context.Context, run RunFunc, repo, path, ref string) (File, error) {
	c, err := getContents(ctx, run, repo, path, ref)
	if err != nil {
		return File{}, err
	}
	if c.Encoding == "base64" {
		content, err := decodeBase64(c.Content)
		if err != nil {
			return File{}, err
		}
		// The SHA of an answer through a symlink is that of the link, so a
		// content of this length that has another SHA may be cut.
		if len(content) >= maxInline && blobSHA(content) != c.SHA {
			return File{}, &NotRegularError{"is a symlink on GitHub to a file of 1 MB or more, which cannot be read through the link"}
		}
		return File{Content: content, SHA: c.SHA}, nil
	}
	switch c.Type {
	case "file":
	case "symlink":
		return File{}, &NotRegularError{"is a symlink on GitHub that does not lead to a file"}
	case "submodule":
		return File{}, &NotRegularError{"is a submodule on GitHub, not a file"}
	default:
		return File{}, fmt.Errorf("unexpected answer of the Contents API: type %q, encoding %q", c.Type, c.Encoding)
	}

	// Not with "Accept: application/vnd.github.raw+json" instead: gh takes
	// the answer for JSON and breaks bytes that are not UTF-8.
	out, err := run(ctx, "api", fmt.Sprintf("repos/%s/git/blobs/%s", repo, c.SHA))
	if errors.Is(err, ErrNotFound) {
		// The file exists, so this must not pass for a missing file.
		return File{}, fmt.Errorf("read blob: %s", err.Error())
	}
	if err != nil {
		return File{}, fmt.Errorf("read blob: %w", err)
	}
	var blob contents
	if err := json.Unmarshal(out, &blob); err != nil {
		return File{}, fmt.Errorf("parse blob: %w", err)
	}
	if blob.Encoding != "base64" {
		return File{}, fmt.Errorf("read blob: unexpected encoding %q", blob.Encoding)
	}
	content, err := decodeBase64(blob.Content)
	if err != nil {
		return File{}, err
	}
	if len(content) != c.Size {
		return File{}, fmt.Errorf("read blob: got %d bytes of %d", len(content), c.Size)
	}
	return File{Content: content, SHA: c.SHA}, nil
}

// StatFile returns nil when path exists and is not a directory, without
// reading a content that takes a second call.
func StatFile(ctx context.Context, run RunFunc, repo, path string) error {
	_, err := getContents(ctx, run, repo, path, "")
	return err
}

func getContents(ctx context.Context, run RunFunc, repo, path, ref string) (contents, error) {
	endpoint := fmt.Sprintf("repos/%s/contents/%s", repo, path)
	if ref != "" {
		endpoint += "?ref=" + ref
	}
	var c contents
	out, err := run(ctx, "api", endpoint)
	if err != nil {
		return c, err
	}
	if bytes.HasPrefix(bytes.TrimSpace(out), []byte("[")) {
		return c, &NotRegularError{"is a directory on GitHub, not a file"}
	}
	if err := json.Unmarshal(out, &c); err != nil {
		return c, fmt.Errorf("parse file response: %w", err)
	}
	return c, nil
}

// blobSHA returns the SHA that Git gives a file with this content.
func blobSHA(content string) string {
	sum := sha1.Sum(fmt.Appendf(nil, "blob %d\x00%s", len(content), content))
	return hex.EncodeToString(sum[:])
}

func decodeBase64(s string) (string, error) {
	decoded, err := base64.StdEncoding.DecodeString(strings.ReplaceAll(s, "\n", ""))
	if err != nil {
		return "", fmt.Errorf("decode base64: %w", err)
	}
	return string(decoded), nil
}
