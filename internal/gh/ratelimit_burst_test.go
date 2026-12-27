package gh

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"testing/synctest"
	"time"
)

// limitedGH puts a gh script first on PATH that answers with a secondary
// rate limit until the returned directory has a file "open". The first
// DefaultConcurrency calls fail only once all of them run. It returns the
// number of calls so far too.
func limitedGH(t *testing.T) (dir string, calls func() int) {
	t.Helper()
	dir = t.TempDir()
	script := fmt.Sprintf(`#!/bin/sh
cd %s
[ -e open ] && limited=no
echo x >> calls
[ "$limited" = no ] && { echo '{}'; exit 0; }
while [ $(wc -l < calls) -lt %d ]; do sleep 0.02; done
echo "gh: You have exceeded a secondary rate limit. (HTTP 403)" >&2
exit 1
`, dir, DefaultConcurrency)
	if err := os.WriteFile(filepath.Join(dir, "gh"), []byte(script), 0o755); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PATH", dir+string(os.PathListSeparator)+os.Getenv("PATH"))
	return dir, func() int {
		data, _ := os.ReadFile(filepath.Join(dir, "calls"))
		return strings.Count(string(data), "x")
	}
}

// One limit met by many calls at once is one wait, also for the calls that
// were waiting for a slot.
func TestRunner_SecondaryRateLimitHitByManyCallsWaitsOnce(t *testing.T) {
	for _, n := range []int{DefaultConcurrency, 20} {
		t.Run(fmt.Sprint(n), func(t *testing.T) {
			dir, calls := limitedGH(t)
			synctest.Test(t, func(t *testing.T) {
				r := NewRunner(false)
				start := time.Now()
				var mu sync.Mutex
				var shown []time.Duration // since start; -1 for the end of a wait
				r.SetOnWait(func(until time.Time) {
					mu.Lock()
					defer mu.Unlock()
					if until.IsZero() {
						shown = append(shown, -1)
						return
					}
					shown = append(shown, until.Sub(start))
				})
				time.AfterFunc(time.Second, func() { // while all calls wait
					if got := calls(); got != DefaultConcurrency {
						t.Errorf("gh ran %d times before the wait was over, want %d", got, DefaultConcurrency)
					}
					if err := os.WriteFile(filepath.Join(dir, "open"), nil, 0o600); err != nil {
						t.Error(err)
					}
				})
				var wg sync.WaitGroup
				for range n {
					wg.Go(func() {
						if _, err := r.Run(context.Background(), "api", "x"); err != nil {
							t.Error(err)
						}
						if got := time.Since(start); got != time.Minute {
							t.Errorf("done after %v, want 1m", got)
						}
					})
				}
				wg.Wait()
				if fmt.Sprint(shown) != fmt.Sprint([]time.Duration{time.Minute, -1}) {
					t.Errorf("waits shown = %v, want one until 1m and its end", shown)
				}
			})
		})
	}
}

// A limit that stays is waited for 1, 2, 4 and 8 minutes, by all calls.
func TestRunner_SecondaryRateLimitThatStays(t *testing.T) {
	limitedGH(t)
	synctest.Test(t, func(t *testing.T) {
		r := NewRunner(false)
		start := time.Now()
		var waits []time.Duration // since start; SetOnWait calls one at a time
		r.SetOnWait(func(until time.Time) {
			if !until.IsZero() {
				waits = append(waits, until.Sub(start))
			}
		})
		var wg sync.WaitGroup
		for range DefaultConcurrency {
			wg.Go(func() {
				if _, err := r.Run(context.Background(), "api", "x"); !errors.Is(err, ErrRateLimited) {
					t.Errorf("err = %v, want ErrRateLimited", err)
				}
				if got := time.Since(start); got != maxRateLimitWait {
					t.Errorf("failed after %v, want %v", got, maxRateLimitWait)
				}
			})
		}
		wg.Wait()
		want := []time.Duration{time.Minute, 3 * time.Minute, 7 * time.Minute, 15 * time.Minute}
		if fmt.Sprint(waits) != fmt.Sprint(want) {
			t.Errorf("waited until %v, want %v", waits, want)
		}
	})
}

// Rate limits do not use up the tries for network errors.
func TestRunner_RateLimitsAreNotTries(t *testing.T) {
	dir := t.TempDir()
	script := `#!/bin/sh
echo x >> ` + dir + `/calls
case $(wc -l < ` + dir + `/calls | tr -d ' ') in
1|2|3) echo "gh: You have exceeded a secondary rate limit. (HTTP 403)" >&2; exit 1;;
4|5|6|7) echo "gh: HTTP 502" >&2; exit 1;;
esac
echo '{}'
`
	if err := os.WriteFile(filepath.Join(dir, "gh"), []byte(script), 0o755); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PATH", dir+string(os.PathListSeparator)+os.Getenv("PATH"))
	r := NewRunner(false)
	ft := &fakeTime{}
	ft.install(r)
	if _, err := r.RunWithStdin(context.Background(), []byte("{}"), "api", "x"); err != nil {
		t.Fatal(err)
	}
	want := []time.Duration{time.Minute, 2 * time.Minute, 4 * time.Minute, time.Second, 2 * time.Second, 4 * time.Second, 8 * time.Second}
	if fmt.Sprint(ft.sleeps) != fmt.Sprint(want) {
		t.Errorf("sleeps = %v, want %v", ft.sleeps, want)
	}
}
