package gh

import (
	"errors"
	"fmt"
	"net/url"
	"strings"
)

// gh api replaces ":owner", ":repo", ":branch" and "{owner}", "{repo}",
// "{branch}" anywhere in its path with values of the repository of the current
// directory. A name put in a path goes through one of the functions below, so
// that it reaches GitHub as it is (ADR-026).

// ErrUnescapedPath is the error of a gh api command whose path gh could
// change. It was not run.
var ErrUnescapedPath = errors.New("gh-infra stopped a request that could reach the wrong place")

// EscapeSegment escapes name as one segment of a gh api path: a "/" in it is
// escaped too.
func EscapeSegment(name string) string {
	// PathEscape escapes the braces, but not the colon.
	return strings.ReplaceAll(url.PathEscape(name), ":", "%3A")
}

// EscapePath escapes a name whose "/" separates segments of a gh api path: the
// path of a file, or a branch.
func EscapePath(path string) string {
	segments := strings.Split(path, "/")
	for i, s := range segments {
		segments[i] = EscapeSegment(s)
	}
	return strings.Join(segments, "/")
}

// ContentsPath is the path of the Contents API for a file or a directory. An
// empty ref is the default branch.
func ContentsPath(repo, path, ref string) string {
	endpoint := fmt.Sprintf("repos/%s/contents/%s", repo, EscapePath(path))
	if ref != "" {
		endpoint += "?ref=" + url.QueryEscape(ref)
	}
	return endpoint
}

// checkPath refuses a gh api command with a path that gh could change. It asks
// for more than gh replaces today: no path of gh-infra needs these characters.
func checkPath(args []string) error {
	if len(args) < 2 || args[0] != "api" || !strings.ContainsAny(args[1], ":{}") {
		return nil
	}
	return fmt.Errorf(`%w: the path %q has a ":", "{" or "}" that is not escaped, which gh may replace. Unless the owner or the name of a repository has it, this is a bug in gh-infra: please report it`, ErrUnescapedPath, args[1])
}
