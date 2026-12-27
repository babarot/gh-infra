package gh

import (
	"context"
	"fmt"
	"net/url"
	"regexp"
	"strings"
	"sync"
)

// MockRunner is a test double for Runner.
// Called[i], CalledStdin[i] and CalledOnce[i] always correspond to the same call.
// CalledStdin[i] is nil for Run calls and contains the body for the others;
// CalledOnce[i] says whether the call was RunOnce.
// Concurrent callers are safe: they are guarded by mu.
//
// A command with no registered response or error succeeds with no output,
// unless Strict is set: then it fails, so a test that calls a command it did
// not expect (a wrong endpoint or argument) does not pass silently. A gh api
// path that GHRunner refuses (ErrUnescapedPath) fails here too.
type MockRunner struct {
	Responses   map[string][]byte
	Errors      map[string]error
	Called      [][]string
	CalledStdin [][]byte
	CalledOnce  []bool
	Strict      bool

	mu sync.Mutex
}

func (m *MockRunner) Run(_ context.Context, args ...string) ([]byte, error) {
	return m.call(nil, args, false)
}

func (m *MockRunner) RunWithStdin(_ context.Context, body []byte, args ...string) ([]byte, error) {
	return m.call(body, args, false)
}

func (m *MockRunner) RunOnce(_ context.Context, body []byte, args ...string) ([]byte, error) {
	return m.call(body, args, true)
}

func (m *MockRunner) call(body []byte, args []string, once bool) ([]byte, error) {
	key := strings.Join(args, " ")
	m.mu.Lock()
	m.Called = append(m.Called, args)
	m.CalledStdin = append(m.CalledStdin, body)
	m.CalledOnce = append(m.CalledOnce, once)
	m.mu.Unlock()
	if err := checkPath(args); err != nil {
		return nil, err
	}
	if err, ok := m.Errors[key]; ok {
		return nil, err
	}
	if resp, ok := m.Responses[key]; ok {
		return resp, nil
	}
	if m.Strict {
		return nil, fmt.Errorf("unexpected gh command: %s", key)
	}
	return nil, nil
}

// placeholder is what gh api (2.103.3) replaces in its path.
var placeholder = regexp.MustCompile(`(:(owner|repo|branch)\b|\{[a-z]+\})`)

// MockAPIPath returns the path that GitHub receives when gh api is given path
// in a clone of cwdowner/cwdrepo on the branch cwdbranch, for the fakes of
// GitHub in tests: gh replaces the placeholders, a "#" ends the path, a "?"
// starts the query, and a "%" that escapes nothing is an error. It does not
// share code with the check of the runner, so that a fake finds what the check
// misses.
func MockAPIPath(path string) (string, error) {
	path = placeholder.ReplaceAllStringFunc(path, func(m string) string {
		switch strings.Trim(m, ":{}") {
		case "owner":
			return "cwdowner"
		case "repo":
			return "cwdrepo"
		case "branch":
			return "cwdbranch"
		}
		return m
	})
	u, err := url.Parse("https://api.github.com/" + path)
	if err != nil {
		return "", err
	}
	sent := strings.TrimPrefix(u.EscapedPath(), "/")
	if u.RawQuery != "" {
		sent += "?" + u.RawQuery
	}
	return sent, nil
}
