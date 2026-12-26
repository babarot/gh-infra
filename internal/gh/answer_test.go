package gh

import (
	"errors"
	"testing"
)

// The outputs are what gh 2.103.3 prints, taken from a local server that
// answers as GitHub does.
func TestErrorsAreJudgedByGitHubsAnswer(t *testing.T) {
	const (
		url       = "https://api.github.com/repos/o/r/labels"
		primary   = "API rate limit exceeded for user ID 1. If you reach out to GitHub Support for help, please include the request ID X."
		secondary = "You have exceeded a secondary rate limit. Please wait a few minutes before you try again."
	)
	for _, tt := range []struct {
		name           string
		stdout, stderr string
		limit          rateLimitKind
		status         int
		retry          bool
	}{
		// Rate limits.
		{name: "gh api, primary", stdout: `{"message":"` + primary + `","status":"403"}`, stderr: "gh: " + primary + " (HTTP 403)", limit: primaryRateLimit, status: 403},
		{name: "gh api, secondary", stdout: `{"message":"` + secondary + `","status":"403"}`, stderr: "gh: " + secondary + " (HTTP 403)", limit: secondaryRateLimit, status: 403},
		{name: "gh api, secondary with 429", stderr: "gh: " + secondary + " (HTTP 429)", limit: secondaryRateLimit, status: 429},
		{name: "gh api, primary with 429", stderr: "gh: " + primary + " (HTTP 429)", limit: primaryRateLimit, status: 429},
		{name: "gh api, old secondary", stderr: "gh: You have triggered an abuse detection mechanism. Please wait a few minutes before you try again. (HTTP 403)", limit: secondaryRateLimit, status: 403},
		{name: "gh api, content creation", stderr: "gh: You have exceeded a secondary rate limit and have been temporarily blocked from content creation. Please retry your request again later. (HTTP 403)", limit: secondaryRateLimit, status: 403},
		{name: "gh api, 429 without GitHub's words", stdout: "<html>", stderr: "gh: HTTP 429", limit: secondaryRateLimit, status: 429},
		{name: "a gh command, 429 without GitHub's words", stderr: "HTTP 429: 429 Too Many Requests (" + url + ")", limit: secondaryRateLimit, status: 429},
		{name: "the second page", stdout: `[{"id":1,"name":"a"}{"message":"` + primary + `","status":"403"}`, stderr: "gh: " + primary + " (HTTP 403)", limit: primaryRateLimit, status: 403},
		{name: "gh api graphql", stdout: `{"errors":[{"type":"RATE_LIMIT","code":"graphql_rate_limit","message":"API rate limit already exceeded for user ID 1."}]}`, stderr: "gh: API rate limit already exceeded for user ID 1.", limit: primaryRateLimit},
		{name: "gh api graphql, by its type", stdout: `{"errors":[{"type":"RATE_LIMITED","message":"Other words."}]}`, stderr: "gh: Other words.", limit: primaryRateLimit},
		{name: "GraphQL of a gh command", stderr: "GraphQL: API rate limit already exceeded for user ID 1.", limit: primaryRateLimit},
		{name: "GraphQL of a gh command, secondary", stderr: "GraphQL: " + secondary, limit: secondaryRateLimit},
		{name: "a gh command", stderr: "HTTP 403: " + primary + " (" + url + ")", limit: primaryRateLimit, status: 403},
		{name: "a gh command with words before it", stderr: `failed to set variable "A": HTTP 403: ` + secondary + " (" + url + ")", limit: secondaryRateLimit, status: 403},
		{name: "gh pr create", stderr: "pull request create failed: GraphQL: API rate limit already exceeded for user ID 1.", limit: primaryRateLimit},

		// Names that hold the words of another error.
		{name: "a repository named rate_limited", stderr: "GraphQL: Could not resolve to a Repository with the name 'o/rate_limited'. (repository)"},
		{name: "a repository named rate_limited, REST", stderr: "HTTP 404: Not Found (https://api.github.com/repos/o/rate_limited/labels)", status: 404},
		{name: "a repository named http-timeout", stderr: "GraphQL: Could not resolve to a Repository with the name 'o/http-timeout'. (repository)"},
		{name: "a repository named geoforce", stderr: "GraphQL: Could not resolve to a Repository with the name 'o/geoforce'. (repository)"},
		{name: "a repository named Forbidden", stderr: "HTTP 404: Not Found (https://api.github.com/repos/o/Forbidden/labels)", status: 404},
		{name: "a label named API rate limit", stderr: `label with name "API rate limit exceeded" already exists`},
		{name: "a label named like a rate limit of gh", stderr: `label with name "HTTP 403: API rate limit exceeded" already exists`},
		{name: "a label named HTTP 502", stderr: `label with name "HTTP 502" already exists`},
		{name: "a label named with Not Found", stderr: `label with name "x (Not Found)" already exists`},
		{name: "a branch named timeout", stderr: `no pull requests found for branch "gh-infra/sync-o-timeout"`},
		{name: "a 403 that quotes a rate limit", stderr: "gh: Resource x: API rate limit exceeded (HTTP 403)", status: 403},
		{name: "a 422 that starts like a rate limit", stdout: `{"message":"Validation Failed","errors":"API rate limit is not a number","status":"422"}`, stderr: "gh: API rate limit is not a number (Validation Failed)", status: 422},
		{name: "a 422 with timeout in its words", stdout: `{"message":"timeout is not a number","status":"422"}`, stderr: "gh: timeout is not a number (HTTP 422)", status: 422},

		// Server errors.
		{name: "gh api, 502", stdout: `{"message":"Server Error"}`, stderr: "gh: Server Error (HTTP 502)", status: 502, retry: true},
		{name: "gh api, 502 without JSON", stdout: "<html>", stderr: "gh: HTTP 502", status: 502, retry: true},
		{name: "a gh command, 502", stderr: "failed to get secrets: HTTP 502: 502 Bad Gateway (" + url + ")", status: 502, retry: true},
		{name: "a gh command, 502 without words", stderr: "HTTP 502 (" + url + ")", status: 502, retry: true},
		{name: "a gh command, 502 for a repository named Unauthorized", stderr: "HTTP 502: Server Error (https://api.github.com/repos/o/Unauthorized/labels)", status: 502, retry: true},
		{name: "a GraphQL timeout", stderr: "GraphQL: Something went wrong while executing your query. This may be the result of a timeout, or it could be a GitHub bug.", retry: true},

		// No answer.
		{name: "closed", stderr: `Get "` + url + `": EOF`, retry: true},
		{name: "closed while reading the answer", stderr: "unexpected EOF", retry: true},
		{name: "closed while reading a commit", stdout: `{"message":"Fix HTTP 404: Not Found"`, stderr: "unexpected EOF", retry: true},
		{name: "HTTP/2 connection lost", stderr: `Get "` + url + `": http2: client connection lost`, retry: true},
		{name: "TLS handshake", stderr: `Get "` + url + `": net/http: TLS handshake timeout`, retry: true},
		{name: "a certificate error for a repository named timeout", stderr: `Get "https://api.github.com/repos/o/timeout": tls: failed to verify certificate`},
		{name: "DNS as gh prints it", stderr: "error connecting to api.github.com\ncheck your internet connection or https://githubstatus.com"},
	} {
		t.Run(tt.name, func(t *testing.T) {
			err := buildCommandError("gh x", 1, tt.stdout, tt.stderr)
			e, ok := errors.AsType[*ExitError](err)
			if !ok {
				t.Fatalf("%v is not an ExitError", err)
			}
			if got := classifyRateLimit(err); got != tt.limit {
				t.Errorf("rate limit = %d, want %d", got, tt.limit)
			}
			if got := answeredStatus(e); got != tt.status {
				t.Errorf("status = %d, want %d", got, tt.status)
			}
			if got := isRetryable(err); got != tt.retry {
				t.Errorf("retryable = %v, want %v", got, tt.retry)
			}
			for status, sentinel := range map[int]error{401: ErrUnauthorized, 403: ErrForbidden, 404: ErrNotFound, 422: ErrValidation} {
				want := tt.status == status && tt.limit == notRateLimited
				if errors.Is(err, sentinel) != want {
					t.Errorf("errors.Is(%v) = %v, want %v", sentinel, !want, want)
				}
			}
		})
	}
}
