package gh

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

// answeringGH puts a gh script first on PATH that fails its first call with
// the given stdout and stderr, as gh prints them, and succeeds after it. With
// kill, the first call ends by a signal. It returns the number of calls so far.
func answeringGH(t *testing.T, stdout, stderr string, kill bool) func() int {
	t.Helper()
	dir := t.TempDir()
	for name, data := range map[string]string{"out": stdout, "err": stderr} {
		if err := os.WriteFile(filepath.Join(dir, name), []byte(data), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	end := "exit 1"
	if kill {
		end = "kill -KILL $$"
	}
	script := "#!/bin/sh\necho x >> " + dir + "/calls\n" +
		"if [ $(wc -l < " + dir + "/calls) -eq 1 ]; then cat " + dir + "/out; cat " + dir + "/err >&2; " + end + "; fi\n" +
		"echo '{}'\n"
	if err := os.WriteFile(filepath.Join(dir, "gh"), []byte(script), 0o755); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PATH", dir+string(os.PathListSeparator)+os.Getenv("PATH"))
	return func() int {
		data, _ := os.ReadFile(filepath.Join(dir, "calls"))
		return strings.Count(string(data), "x")
	}
}

// The messages are what gh 2.103.3 prints, taken from a server that breaks
// its answers.
func TestRunOnce(t *testing.T) {
	const url = "https://api.github.com/repos/o/r/labels"
	const reset = "read tcp 127.0.0.1:63535->127.0.0.1:443: read: connection reset by peer"
	const (
		resent  = "sent again"
		unknown = "outcome unknown"
		failed  = "failed"
	)
	for _, tt := range []struct {
		name           string
		stdout, stderr string
		kill           bool
		want           string
	}{
		{name: "closed after the request", stderr: `Post "` + url + `": EOF`, want: unknown},
		{name: "a DELETE closed after the request", stderr: `Delete "` + url + `/bug": EOF`, want: unknown},
		{name: "reset after the request", stderr: `Post "` + url + `": ` + reset, want: unknown},
		{name: "reset while reading the answer", stdout: `{"i`, stderr: reset, want: unknown},
		{name: "closed while reading the answer", stderr: "unexpected EOF", want: unknown},
		{name: "closed while reading an answer that names a status", stdout: `{"description":"shows HTTP 404 (Not Found)`, stderr: "unexpected EOF", want: unknown},
		{name: "timed out waiting for the answer", stderr: `Post "` + url + `": net/http: timeout awaiting response headers`, want: unknown},
		{name: "an unlisted error of a request that may have been sent", stderr: `Post "` + url + `": something new`, want: unknown},
		{name: "with gh's words before it", stderr: `pull request create failed: Post "https://api.github.com/graphql": EOF`, want: unknown},
		{name: "a repository named like a rate limit", stderr: `Post "https://api.github.com/repos/o/rate_limited/labels": EOF`, want: unknown},
		{name: "a GraphQL timeout", stderr: "GraphQL: Something went wrong while executing your query. This may be the result of a timeout, or it could be a GitHub bug. Please include `A:1` when reporting this issue.", want: unknown},
		{name: "a GraphQL timeout without its status", stdout: `{"data":null,"errors":[{"message":"We couldn't respond to your request in time."}]}`, stderr: "gh: We couldn't respond to your request in time.", want: unknown},
		{name: "502 without a status in the body", stdout: `{"message":"Server Error"}`, stderr: "gh: Server Error (HTTP 502)", want: unknown},
		{name: "503 with a status in the body", stdout: `{"message":"Service unavailable","status":"503"}`, stderr: "gh: Service unavailable (HTTP 503)", want: unknown},
		{name: "502 of a gh command", stderr: "HTTP 502: Server Error (" + url + ")", want: unknown},
		{name: "504 of a gh command", stderr: "HTTP 504: 504 Gateway Timeout (" + url + ")", want: unknown},
		{name: "killed by a signal", kill: true, want: unknown},
		{name: "a 5xx that is HTML", stderr: "invalid character '<' looking for beginning of value", want: unknown},
		{name: "a 5xx with nothing in it", stderr: "unexpected end of JSON input", want: unknown},
		{name: "a 5xx of another type", stderr: "json: cannot unmarshal array into Go value of type struct { Message string; Errors jsontext.Value }", want: unknown},
		{name: "a 5xx with more after the JSON", stderr: "invalid character '<' after top-level value", want: unknown},
		{name: "an unreadable answer after a page that names a status", stdout: `{"message":"Not Found","status":"404"}`, stderr: "invalid character '<' looking for beginning of value", want: unknown},
		{name: "an unreadable answer with gh's words before it", stderr: `failed to set variable "V": invalid character '<' looking for beginning of value`, want: unknown},

		{name: "connection refused", stderr: `Post "` + url + `": dial tcp 127.0.0.1:443: connect: connection refused`, want: resent},
		{name: "connecting timed out", stderr: `Post "` + url + `": dial tcp 127.0.0.1:443: i/o timeout`, want: resent},
		{name: "no such host", stderr: `Post "` + url + `": dial tcp: lookup api.github.com: no such host`, want: resent},
		{name: "TLS handshake", stderr: `Post "` + url + `": net/http: TLS handshake timeout`, want: resent},
		{name: "a read before the write", stderr: `Get "https://api.github.com/users/o": EOF`, want: resent},
		{name: "rate limit", stderr: "gh: You have exceeded a secondary rate limit. (HTTP 403)", want: resent},
		{name: "GraphQL rate limit", stderr: "GraphQL: API rate limit exceeded for user ID 1.", want: resent},

		{name: "HTTP/2 connection lost by a read before the write", stderr: `Get "https://api.github.com/users/o": http2: client connection lost`, want: resent},
		{name: "429", stderr: "HTTP 429: 429 Too Many Requests (" + url + ")", want: resent},

		{name: "validation failed", stdout: `{"message":"Validation Failed","status":"422"}`, stderr: "gh: Validation Failed (HTTP 422)", want: failed},
		{name: "refused with timeout in the message", stdout: `{"message":"timeout is not a number","status":"422"}`, stderr: "gh: timeout is not a number (HTTP 422)", want: failed},
		{name: "a label named like an unreadable answer exists", stderr: `label with name "x: invalid character 'a' after b" already exists`, want: failed},
		{name: "gh's own failure ends like an unreadable answer", stderr: "could not use a file:\ninvalid character '<' looking for beginning of value", want: failed},
		{name: "GitHub's words are like an unreadable answer", stderr: "gh: unexpected end of JSON input", want: failed},
		{name: "a label named timeout exists", stderr: "label with name \"timeout\" already exists; use `--force` to update its color and description", want: failed},
		{name: "a label named EOF exists", stderr: `label with name "a \"EOF\" b" already exists`, want: failed},
		{name: "a label named HTTP 502 exists", stderr: `label with name "HTTP 502" already exists`, want: failed},
		{name: "a label named like a rate limit exists", stderr: `label with name "API rate limit exceeded" already exists`, want: failed},
		{name: "a pull request is open in a repository named timeout", stderr: "a pull request for branch \"x\" into branch \"main\" already exists:\nhttps://github.com/o/http-timeout/pull/12", want: failed},
		{name: "GraphQL refused a branch named timeout", stderr: "pull request create failed: GraphQL: No commits between main and gh-infra/sync-o-http-timeout (createPullRequest)", want: failed},
		{name: "GraphQL refused through gh api", stdout: `{"errors":[{"message":"timeout.yml is not a file"}]}`, stderr: "gh: timeout.yml is not a file", want: failed},
		{name: "DNS as gh prints it", stderr: "error connecting to api.github.com\ncheck your internet connection or https://githubstatus.com", want: failed},
	} {
		t.Run(tt.name, func(t *testing.T) {
			calls := answeringGH(t, tt.stdout, tt.stderr, tt.kill)
			r := NewRunner(false)
			(&fakeTime{}).install(r)
			r.fetchReset = func(context.Context) (time.Time, bool) { return time.Time{}, false }
			_, err := r.RunOnce(context.Background(), []byte("{}"), "api", "x")

			got := failed
			switch {
			case err == nil:
				got = resent
			case errors.Is(err, ErrOutcomeUnknown):
				got = unknown
			}
			if got != tt.want {
				t.Errorf("%s (%v), want %s", got, err, tt.want)
			}
			if got == unknown && (errors.Is(err, ErrNotFound) || IsRepoNotFound(err)) {
				t.Errorf("%v reads as an answer of GitHub", err)
			}
			if n, want := calls(), map[string]int{resent: 2, unknown: 1, failed: 1}[tt.want]; n != want {
				t.Errorf("gh ran %d times, want %d", n, want)
			}
		})
	}
}

// Run still sends again what RunOnce does not.
func TestRunResendsAfterALostAnswer(t *testing.T) {
	for _, stderr := range []string{`Put "https://api.github.com/x": EOF`, "invalid character '<' looking for beginning of value"} {
		calls := answeringGH(t, "", stderr, false)
		r := NewRunner(false)
		(&fakeTime{}).install(r)
		if _, err := r.Run(context.Background(), "api", "x", "--method", "PUT"); err != nil || calls() != 2 {
			t.Errorf("%s: err = %v after %d calls, want success on the second", stderr, err, calls())
		}
	}
}

func TestRunOnceNotStarted(t *testing.T) {
	calls := answeringGH(t, "", "", false)
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	_, err := NewRunner(false).RunOnce(ctx, nil, "api", "x")
	if err == nil || errors.Is(err, ErrOutcomeUnknown) || calls() != 0 {
		t.Errorf("err = %v after %d calls, want a plain failure without a call", err, calls())
	}
}

func TestOutcomeUnknownError(t *testing.T) {
	cause := &ExitError{Stderr: `Post "https://api.github.com/x": EOF`}
	err := error(&OutcomeUnknownError{Err: cause})
	if want := `outcome unknown: GitHub may have made this change; run plan to check (Post "https://api.github.com/x": EOF)`; err.Error() != want {
		t.Errorf("got  %s\nwant %s", err, want)
	}
	if got, ok := errors.AsType[*ExitError](err); !ok || got != cause {
		t.Error("the cause is lost")
	}
}
