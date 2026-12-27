package infra

import "github.com/babarot/gh-infra/internal/manifest"

// tildePath returns path as it is shown to the user, with the home directory
// as "~" (see manifest.DisplayPath).
func tildePath(path string) string {
	return manifest.DisplayPath(path)
}
