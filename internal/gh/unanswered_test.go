package gh

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

// answersGH puts a gh first on PATH whose n'th call fails with the n'th of
// stderrs, and every later one with the last. hang as an answer runs until gh
// is stopped. It returns the number of calls so far.
func answersGH(t *testing.T, stderrs ...string) func() int {
	t.Helper()
	dir := t.TempDir()
	for i, s := range stderrs {
		if err := os.WriteFile(fmt.Sprintf("%s/%d", dir, i+1), []byte(s), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	scriptGH(t, fmt.Sprintf(`cd '%s'
echo x >> calls
n=$(grep -c x calls)
[ -f $n ] || n=%d
case $(cat $n) in
%s) exec sleep 60 ;;
ok) echo '{}'; exit 0 ;;
esac
cat $n >&2
exit 1`, dir, len(stderrs), hang))
	return func() int {
		data, _ := os.ReadFile(filepath.Join(dir, "calls"))
		return strings.Count(string(data), "x")
	}
}

const hang = "hang"

// stopWhenCalled makes r stop a gh process as soon as it has run, when stops
// says so for the number of that call, as the time limit does.
func stopWhenCalled(r *GHRunner, calls func() int, stops func(call int) bool) {
	r.limit = func(ctx context.Context) (context.Context, context.CancelFunc) {
		ctx, cancel := context.WithCancel(ctx)
		call := calls() + 1
		if stops(call) {
			go func() {
				for ctx.Err() == nil && calls() < call {
					time.Sleep(time.Millisecond)
				}
				cancel()
			}()
		}
		return ctx, cancel
	}
}

func always(int) bool { return true }

// A write that is sent again and that GitHub never answers may have been made.
func TestWriteWatch_Unanswered(t *testing.T) {
	const (
		eof     = `Patch "https://api.github.com/repos/o/r": EOF`
		refused = `Patch "https://api.github.com/repos/o/r": dial tcp 127.0.0.1:443: connect: connection refused`
		dns     = "error connecting to api.github.com\ncheck your internet connection or https://githubstatus.com"
		server  = "HTTP 502: 502 Bad Gateway (https://api.github.com/repos/o/r)"
		html    = "invalid character '<' looking for beginning of value"
		limited = "HTTP 403: API rate limit exceeded for user ID 1. (https://api.github.com/repos/o/r)"
	)
	write := []string{"repo", "edit", "o/r", "--description", "x"}
	for _, tt := range []struct {
		name    string
		args    []string
		answers []string
		unknown bool
		text    string // in the error
		calls   int
	}{
		{"a 5xx to the end", write, []string{server}, true, "outcome unknown: GitHub may have made this change; run plan to check (502 Bad Gateway (HTTP 502))", 5},
		{"an unreadable answer to the end", write, []string{html}, true, html, 5},
		{"lost, then never connected", write, []string{eof, refused}, true, "connection refused", 5},
		{"lost, then a failure that is not tried again", write, []string{eof, dns}, true, "error connecting", 2},
		{"lost, then a rate limit that resets too late", write, []string{eof, limited}, true, ErrRateLimited.Error(), 2},
		{"never connected", write, []string{refused}, false, "connection refused", 5},
		{"refused at once", write, []string{"HTTP 422: no (https://api.github.com/repos/o/r)"}, false, "no (HTTP 422)", 1},
		{"lost, then refused", write, []string{eof, "HTTP 422: no (https://api.github.com/repos/o/r)"}, false, "no (HTTP 422)", 2},
		{"lost, then refused through GraphQL", write, []string{eof, "GraphQL: no (updateRepository)"}, false, "no (updateRepository)", 2},
		{"a read", []string{"api", "repos/o/r"}, []string{server}, false, "502 Bad Gateway (HTTP 502)", 5},
		{"a GraphQL read", []string{"api", "graphql", "-f", "query=query{x}"}, []string{server}, false, "502 Bad Gateway (HTTP 502)", 5},
	} {
		t.Run(tt.name, func(t *testing.T) {
			calls := answersGH(t, tt.answers...)
			r := NewRunner(false)
			ft := &fakeTime{}
			ft.install(r)
			r.fetchReset = func(context.Context) (time.Time, bool) { return r.clock().Add(time.Hour), true }
			w := WatchWrites(r, IsWrite)
			_, err := w.Run(context.Background(), tt.args...)
			if err == nil || errors.Is(err, ErrOutcomeUnknown) != tt.unknown || !strings.Contains(err.Error(), tt.text) {
				t.Errorf("err = %v, want unknown = %v with %q", err, tt.unknown, tt.text)
			}
			if !tt.unknown && strings.Contains(err.Error(), "may have") {
				t.Errorf("err = %v, want no word of a change", err)
			}
			if calls() != tt.calls {
				t.Errorf("gh ran %d times, want %d", calls(), tt.calls)
			}
		})
	}
}

// Without a WriteWatch nothing says whether the command is a write, so its
// error reads as gh's.
func TestRun_UnansweredReadsAsBefore(t *testing.T) {
	answersGH(t, "HTTP 502: Server Error (https://api.github.com/repos/o/r)")
	r := NewRunner(false)
	(&fakeTime{}).install(r)
	_, err := r.Run(context.Background(), "api", "repos/o/r")
	if err == nil || err.Error() != "Server Error (HTTP 502)" {
		t.Errorf("err = %v", err)
	}
	if e, ok := errors.AsType[*ExitError](err); !ok || e.APIError == nil || e.APIError.Status != 502 {
		t.Errorf("the cause is lost: %#v", err)
	}
}

func TestRun_TimeLimit(t *testing.T) {
	const text = "no answer from GitHub within 5 minutes"
	run := func(r *GHRunner) ([]byte, error) {
		return WatchWrites(r, IsWrite).Run(context.Background(), "api", "repos/o/r", "--method", "PATCH")
	}
	read := func(r *GHRunner) ([]byte, error) {
		return WatchWrites(r, IsWrite).Run(context.Background(), "api", "repos/o/r")
	}
	once := func(r *GHRunner) ([]byte, error) {
		return r.RunOnce(context.Background(), nil, "label", "create", "x")
	}
	server := "HTTP 502: Server Error (https://api.github.com/repos/o/r)"
	for _, tt := range []struct {
		name    string
		run     func(*GHRunner) ([]byte, error)
		answers []string
		ok      bool
		unknown bool
		calls   int
	}{
		{"a read is sent again", read, []string{hang, "ok"}, true, false, 2},
		{"a read is sent again once", read, []string{hang}, false, false, 2},
		{"a write is sent again once", run, []string{hang}, false, true, 2},
		{"other lost answers between two stops", run, []string{hang, server, server, hang, "ok"}, false, true, 4},
		{"RunOnce is not sent again", once, []string{hang, "ok"}, false, true, 1},
	} {
		t.Run(tt.name, func(t *testing.T) {
			calls := answersGH(t, tt.answers...)
			r := NewRunnerWithConcurrency(false, 1)
			(&fakeTime{}).install(r)
			stopWhenCalled(r, calls, func(call int) bool {
				return tt.answers[min(call, len(tt.answers))-1] == hang
			})
			_, err := tt.run(r)
			if (err == nil) != tt.ok || errors.Is(err, ErrOutcomeUnknown) != tt.unknown || err != nil && !strings.Contains(err.Error(), text) {
				t.Errorf("err = %v, want ok = %v, unknown = %v", err, tt.ok, tt.unknown)
			}
			if Interrupted(err) {
				t.Errorf("%v reads as an interrupt", err)
			}
			if calls() != tt.calls {
				t.Errorf("gh ran %d times, want %d", calls(), tt.calls)
			}
			if running, _ := r.Load(); running != 0 {
				t.Errorf("%d slots still taken", running)
			}
		})
	}
}

// An interrupt is not taken for the time limit, and one that comes after the
// limit does not hide it.
func TestRun_TimeLimitAndInterrupt(t *testing.T) {
	t.Run("interrupt", func(t *testing.T) {
		calls := answersGH(t, hang)
		ctx, cancel := context.WithCancel(context.Background())
		defer cancel()
		r := NewRunner(false)
		go func() {
			for calls() == 0 {
				time.Sleep(time.Millisecond)
			}
			cancel()
		}()
		_, err := r.Run(ctx, "api", "x")
		if !Interrupted(err) || strings.Contains(err.Error(), "no answer") {
			t.Errorf("err = %v, want one of an interrupt", err)
		}
	})
	t.Run("interrupt after the last try", func(t *testing.T) {
		calls := answersGH(t, hang)
		ctx, cancel := context.WithCancel(context.Background())
		defer cancel()
		r := NewRunner(false)
		(&fakeTime{}).install(r)
		stopWhenCalled(r, calls, always)
		limit := r.limit
		r.limit = func(c context.Context) (context.Context, context.CancelFunc) {
			c, stop := limit(c)
			return c, func() { // called when gh has ended
				stop()
				if calls() == 2 {
					cancel()
				}
			}
		}
		_, err := WatchWrites(r, IsWrite).Run(ctx, "api", "x", "--method", "PUT")
		if !errors.Is(err, ErrOutcomeUnknown) || Interrupted(err) || !strings.Contains(err.Error(), "no answer") {
			t.Errorf("err = %v, want the time limit with an unknown outcome", err)
		}
	})
}

func TestNewRunner_HasATimeLimit(t *testing.T) {
	start := time.Now()
	ctx, cancel := NewRunner(false).limit(context.Background())
	defer cancel()
	if end, ok := ctx.Deadline(); !ok || end.Sub(start) < callTimeout || end.Sub(start) > callTimeout+time.Minute {
		t.Errorf("deadline = %v, %v", end, ok)
	}
}

// gh api rate_limit runs beside the runner and must not hang either.
func TestRateLimitCommands_TimeLimit(t *testing.T) {
	scriptGH(t, "exec sleep 60")
	old := rateLimitTimeout
	t.Cleanup(func() { rateLimitTimeout = old })
	rateLimitTimeout = 50 * time.Millisecond
	if _, ok := fetchRateLimitReset(context.Background()); ok {
		t.Error("a reset was read")
	}
	if _, _, ok := NewRunner(false).RateLimits(context.Background()); ok {
		t.Error("limits were read")
	}
}
