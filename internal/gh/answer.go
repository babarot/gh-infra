package gh

import (
	"encoding/json"
	"regexp"
	"strconv"
	"strings"
)

// answer is what GitHub answered with, as gh prints it on stderr (seen with
// gh 2.103.3). Errors are told apart by it, never by a search of the whole
// output: the name of a repository, a branch or a label can hold any word
// (ADR-022).
type answer struct {
	status  int    // 0 when gh does not print it, as for GraphQL
	message string // GitHub's words, from the first on
}

var (
	// names matches what can hold any word as a name: a Go-quoted string,
	// such as a label in gh's message, and a URL.
	names = regexp.MustCompile(`"(?:[^"\\]|\\.)*"|https?://\S+`)

	// answerStart matches what gh puts before GitHub's words: "gh: " for
	// gh api, "HTTP 403: " (or "HTTP 502 (<url>)") and "GraphQL: " for the
	// other commands, after words of their own.
	answerStart = regexp.MustCompile(`(?m)^gh: |\bGraphQL: |\bHTTP (\d{3})(?:: | \(|$)`)

	// apiStatus matches the status in the message of gh api, which comes
	// after GitHub's words or instead of them.
	apiStatus = regexp.MustCompile(`(?m)^gh: HTTP (\d{3})$|\(HTTP (\d{3})\)$`)
)

// parseAnswer reads GitHub's answer from the stderr of gh. It returns false
// when there is none: the request got no answer, or the message is gh's own.
func parseAnswer(stderr string) (answer, bool) {
	text := names.ReplaceAllString(stderr, "")
	m := answerStart.FindStringSubmatchIndex(text)
	if m == nil {
		return answer{}, false
	}
	a := answer{message: text[m[1]:]}
	switch {
	case m[2] >= 0:
		a.status, _ = strconv.Atoi(text[m[2]:m[3]])
	case strings.HasPrefix(text[m[0]:], "gh: "):
		if s := apiStatus.FindStringSubmatch(stderr); s != nil {
			a.status, _ = strconv.Atoi(s[1] + s[2])
		}
	}
	return a, true
}

type rateLimitKind int

const (
	notRateLimited rateLimitKind = iota
	primaryRateLimit
	secondaryRateLimit
)

// GitHub's words for a rate limit, at the start of its message.
var (
	primaryMessage   = regexp.MustCompile(`(?i)^API rate limit\b`)
	secondaryMessage = regexp.MustCompile(`(?i)^You have (?:exceeded a secondary rate limit|triggered an abuse detection mechanism)\b`)
)

// rateLimitOf tells whether a rate limit refused the request. REST answers
// with 403 or 429, GraphQL with 200 (no status here) or 403.
func rateLimitOf(stdout, stderr string) rateLimitKind {
	a, ok := parseAnswer(stderr)
	if !ok {
		return notRateLimited
	}
	if a.status == 0 {
		// gh api leaves the status out for errors that are a string.
		if body := tryParseAPIErrorJSON(stdout); body != nil {
			a.status = body.Status
		}
	}
	if a.status != 0 && a.status != 403 && a.status != 429 {
		return notRateLimited
	}
	switch {
	case secondaryMessage.MatchString(a.message):
		return secondaryRateLimit
	case primaryMessage.MatchString(a.message), a.status == 0 && graphQLRateLimited(stdout):
		return primaryRateLimit
	case a.status == 429:
		return secondaryRateLimit
	}
	return notRateLimited
}

// graphQLRateLimited reads the type of the errors gh api graphql prints on
// stdout.
func graphQLRateLimited(stdout string) bool {
	var resp struct {
		Errors []struct {
			Type string `json:"type"`
		} `json:"errors"`
	}
	if json.Unmarshal([]byte(stdout), &resp) != nil {
		return false
	}
	for _, e := range resp.Errors {
		if e.Type == "RATE_LIMIT" || e.Type == "RATE_LIMITED" {
			return true
		}
	}
	return false
}
