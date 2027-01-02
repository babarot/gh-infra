package fileset

import (
	"context"
	"errors"
	"strings"
	"testing"

	"github.com/babarot/gh-infra/internal/gh"
	"github.com/babarot/gh-infra/internal/manifest"
)

func graphQLCommit(args []string) bool {
	return len(args) > 2 && args[0] == "api" && args[1] == "graphql" && args[2] == "--input"
}

// The writes GitHub would refuse a second time are sent with RunOnce, and the
// others, the reads among them, may be sent again.
func TestApply_WritesSentOnce(t *testing.T) {
	once := func(args []string) bool {
		cmd := strings.Join(args, " ")
		return graphQLCommit(args) || strings.HasPrefix(cmd, "pr create ") ||
			strings.HasPrefix(cmd, "api repos/owner/repo/git/refs --method POST ") ||
			strings.HasPrefix(cmd, "api repos/owner/repo/contents/") && strings.Contains(cmd, "--method PUT")
	}
	for _, tt := range []struct {
		name   string
		via    string
		change Change
		empty  bool
		// want are the starts of the writes that must be seen.
		want []string
	}{
		{name: "pull request", via: manifest.ViaPullRequest, change: Change{Type: ChangeUpdate, Desired: "x"},
			want: []string{"api repos/owner/repo/git/refs --method POST", "api graphql --input", "pr create", "api repos/owner/repo/git/trees --method POST"}},
		{name: "a file mode and bytes", via: manifest.ViaPush, change: Change{Type: ChangeUpdate, Desired: "\xff", Mode: ModeExecutable, CurrentMode: ModeFile},
			want: []string{"api repos/owner/repo/git/blobs --method POST", "api repos/owner/repo/git/trees --method POST", "api repos/owner/repo/git/commits --method POST", "api repos/owner/repo/git/refs/heads/main --method PATCH"}},
		{name: "no commits", via: manifest.ViaPush, empty: true, change: Change{Type: ChangeCreate, Desired: "x"},
			want: []string{"api repos/owner/repo/contents/f --method PUT"}},
	} {
		t.Run(tt.name, func(t *testing.T) {
			mock := newNoopGuardMock("new-tree")
			if tt.empty {
				mock.Responses["repo view owner/repo --json defaultBranchRef --jq .defaultBranchRef.name"] = nil
			}
			tt.change.Target, tt.change.Path = "owner/repo", "f"
			applyChanges(t, mock, []Change{tt.change}, ApplyOptions{FileSetID: "test", Via: tt.via})
			for i, args := range mock.Called {
				if want := once(args); mock.CalledOnce[i] != want {
					t.Errorf("%s: RunOnce = %v, want %v", gh.CommandString(args), mock.CalledOnce[i], want)
				}
			}
			for _, w := range tt.want {
				if countCalls(mock.Called, w) == 0 {
					t.Errorf("%s was not sent: %q", w, flattenCalls(mock.Called))
				}
			}
		})
	}
}

// lostAnswerRunner loses the answer of the RunOnce commands lose picks.
type lostAnswerRunner struct {
	*gh.MockRunner
	lose func(args []string) bool
}

func (r *lostAnswerRunner) RunOnce(ctx context.Context, body []byte, args ...string) ([]byte, error) {
	out, err := r.MockRunner.RunOnce(ctx, body, args...)
	if r.lose(args) {
		return nil, &gh.OutcomeUnknownError{Err: errors.New("EOF")}
	}
	return out, err
}

func TestApply_LostAnswer(t *testing.T) {
	for _, tt := range []struct {
		name string
		lose func(args []string) bool
		want string // in the error
		prs  int    // pull requests asked for
	}{
		{name: "commit", lose: graphQLCommit, want: "GitHub may have made this change; run plan to check"},
		{name: "pull request", lose: func(a []string) bool { return a[0] == "pr" }, prs: 1,
			want: "outcome unknown: the pull request may be open; run apply again to find or open it (EOF)"},
	} {
		t.Run(tt.name, func(t *testing.T) {
			runner := &lostAnswerRunner{MockRunner: newNoopGuardMock("new-tree"), lose: tt.lose}
			results := NewProcessor(runner, nil).Apply(context.Background(),
				[]Change{{Target: "owner/repo", Path: "f", Type: ChangeUpdate, Desired: "x"}},
				ApplyOptions{FileSetID: "test", Via: manifest.ViaPullRequest}, nil)
			if len(results) != 1 || !errors.Is(results[0].Err, gh.ErrOutcomeUnknown) || !strings.Contains(results[0].Err.Error(), tt.want) {
				t.Fatalf("results = %+v, want outcome unknown with %q", results, tt.want)
			}
			if n := countCalls(runner.Called, "api graphql --input"); n != 1 {
				t.Errorf("%d commits sent, want 1", n)
			}
			if n := countCalls(runner.Called, "pr create"); n != tt.prs {
				t.Errorf("%d pull requests asked for, want %d", n, tt.prs)
			}
		})
	}
}

// openPRRunner answers gh pr create as gh does when the pull request is open.
type openPRRunner struct{ *gh.MockRunner }

func (r openPRRunner) RunOnce(ctx context.Context, body []byte, args ...string) ([]byte, error) {
	out, err := r.MockRunner.RunOnce(ctx, body, args...)
	if args[0] == "pr" {
		return nil, errors.New("a pull request for this branch already exists")
	}
	return out, err
}

// gh takes an argument that starts with a hyphen for a flag, and shows its
// help for --help, unless it is the value of a flag.
func TestApply_OpenPullRequestOfABranchThatStartsWithAHyphen(t *testing.T) {
	const url = "https://github.com/owner/repo/pull/1"
	for _, branch := range []string{"sync", "-foo", "--help"} {
		mock := newNoopGuardMock("new-tree")
		mock.Responses["pr list --repo owner/repo --base main --head "+branch+" --state open --json url,headRefOid,isCrossRepository"] = []byte(`[{"url":"` + url + `"}]`)
		results := applyChanges(t, openPRRunner{mock},
			[]Change{{Target: "owner/repo", Path: "f", Type: ChangeUpdate, Desired: "x"}},
			ApplyOptions{FileSetID: "test", Via: manifest.ViaPullRequest, Branch: branch})
		if results[0].PRURL != url {
			t.Errorf("branch %q: PRURL = %q, want %q", branch, results[0].PRURL, url)
		}
	}
}
