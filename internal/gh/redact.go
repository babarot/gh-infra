package gh

import (
	"slices"
	"strings"
)

// CommandString returns a gh command as logs and errors show it: the value of
// --body is replaced by ***, whatever the command. Write arguments with this
// and never by joining them, so that a value passed there does not reach a
// log. Secrets are not passed as arguments at all (ps shows them).
func CommandString(args []string) string {
	shown := slices.Clone(args)
	for i := 0; i < len(shown); i++ {
		switch {
		case shown[i] == "--body" || shown[i] == "-b":
			if i+1 < len(shown) {
				i++
				shown[i] = "***"
			}
		case strings.HasPrefix(shown[i], "--body="):
			shown[i] = "--body=***"
		}
	}
	return "gh " + strings.Join(shown, " ")
}
