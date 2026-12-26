package gh

import (
	"errors"
	"regexp"
	"strconv"
)

// ErrOutcomeUnknown says that GitHub may or may not have made a change: the
// request may have reached it, but its answer did not come back.
var ErrOutcomeUnknown = errors.New("outcome unknown")

// OutcomeUnknownError is the failure of a RunOnce command that is
// ErrOutcomeUnknown. Err is what gh reported.
type OutcomeUnknownError struct {
	Err error
	// Advice says what may have happened and what to do; empty for what
	// holds for most changes.
	Advice string
}

func (e *OutcomeUnknownError) Error() string {
	advice := e.Advice
	if advice == "" {
		advice = "GitHub may have made this change; run plan to check"
	}
	return "outcome unknown: " + advice + " (" + e.Err.Error() + ")"
}

func (e *OutcomeUnknownError) Unwrap() []error { return []error{ErrOutcomeUnknown, e.Err} }

var (
	statusInOutput = regexp.MustCompile(`\bHTTP (\d{3})\b`)

	// notSentOutput matches the errors of a request that never left: no
	// connection was made. A GET is one of them, since the commands given to
	// RunOnce only read before they write.
	notSentOutput = regexp.MustCompile(`(?i)\bdial tcp\b|\bproxyconnect tcp\b|connection refused|no such host|TLS handshake timeout|\bGet "https?://`)

	// sentRequest matches the error of a request that may have been sent.
	sentRequest = regexp.MustCompile(`\b(?:Post|Put|Patch|Delete) "https?://`)

	// lostAnswer matches the other errors that leave GitHub's answer unknown.
	lostAnswer = regexp.MustCompile(`\bEOF\b|(?i:timeout|timed out|deadline exceeded|connection reset|broken pipe|stream error|\bGOAWAY\b|client connection lost|closed network connection)`)

	// names matches what can hold any of the words above as a name: a
	// Go-quoted string, such as a label in gh's message, and a URL.
	names = regexp.MustCompile(`"(?:[^"\\]|\\.)*"|https?://\S+`)

	// answered matches how gh starts a message that GitHub answered with.
	answered = regexp.MustCompile(`(?m)^gh: |\bGraphQL: `)

	// graphQLTimeout is how GraphQL reports its own timeouts. They come with
	// HTTP 200, or with a 5xx that gh api graphql does not print.
	graphQLTimeout = regexp.MustCompile(`(?i)something went wrong while executing your query|respond to your request in time`)
)

// answeredStatus returns the HTTP status GitHub answered with, 0 without
// one. gh prints it on stderr. The status read from the body does not count
// when the answer was lost: a body cut short can hold any text.
func answeredStatus(e *ExitError) int {
	if m := statusInOutput.FindStringSubmatch(e.Stderr); m != nil {
		status, _ := strconv.Atoi(m[1])
		return status
	}
	if e.APIError != nil && !answerLost(e.Stderr) {
		return e.APIError.Status
	}
	return 0
}

// answerLost reports whether stderr is the error of a request that may have
// been sent and whose answer did not come back.
func answerLost(stderr string) bool {
	if sentRequest.MatchString(stderr) || graphQLTimeout.MatchString(stderr) {
		return true
	}
	text := names.ReplaceAllString(stderr, "")
	return !answered.MatchString(text) && lostAnswer.MatchString(text)
}

// withoutAnswer returns the error of a command whose outcome is unknown. It
// must not read as an answer of GitHub, such as ErrNotFound, which callers
// act on.
func withoutAnswer(err error) error {
	e, ok := errors.AsType[*ExitError](err)
	if !ok {
		return err
	}
	c := *e
	if answeredStatus(e) == 0 {
		c.APIError = nil
	}
	return &c
}

// notSent reports whether err says that no write reached GitHub.
func notSent(err error) bool {
	e, ok := errors.AsType[*ExitError](err)
	return ok && answeredStatus(e) == 0 && notSentOutput.MatchString(e.Stderr)
}

// outcomeUnknown reports whether err leaves open if GitHub made the change.
// GitHub can go on with a request it answered with a 5xx.
func outcomeUnknown(err error) bool {
	e, ok := errors.AsType[*ExitError](err)
	if !ok {
		return false
	}
	if e.ExitCode < 0 { // ended by a signal, for example Ctrl+C
		return true
	}
	if status := answeredStatus(e); status > 0 {
		return status >= 500
	}
	return !notSent(err) && answerLost(e.Stderr)
}
