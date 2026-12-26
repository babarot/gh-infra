package manifest

import "strings"

// SameRepo reports whether a and b, each an owner/name, are the same
// repository: GitHub compares owner and repository names without case.
func SameRepo(a, b string) bool { return strings.EqualFold(a, b) }
