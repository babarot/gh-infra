package infra

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"strings"
	"testing"

	"github.com/babarot/gh-infra/internal/fileset"
	"github.com/babarot/gh-infra/internal/gh"
	"github.com/babarot/gh-infra/internal/manifest"
	"github.com/babarot/gh-infra/internal/repository"
	"github.com/babarot/gh-infra/internal/ui"
)

// interruptRunner is a stepsRunner whose run is interrupted by the first
// command that contains at: gh is killed, and ctx ends every later command
// before it starts. It fails the test when the rate limits are asked for.
type interruptRunner struct {
	stepsRunner
	t      *testing.T
	at     string
	cancel context.CancelFunc
}

func (r *interruptRunner) Run(ctx context.Context, args ...string) ([]byte, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	out, err := r.run(args)
	if strings.Contains(strings.Join(args, " "), r.at) {
		r.cancel()
		return nil, &gh.ExitError{ExitCode: -1}
	}
	return out, err
}

func (r *interruptRunner) RunWithStdin(ctx context.Context, _ []byte, args ...string) ([]byte, error) {
	return r.Run(ctx, args...)
}

func (r *interruptRunner) RunOnce(ctx context.Context, _ []byte, args ...string) ([]byte, error) {
	return r.Run(ctx, args...)
}

func (r *interruptRunner) Usage() gh.Usage { return gh.Usage{Calls: 7} }

func (r *interruptRunner) RateLimits(context.Context) (core, graphql gh.RateLimit, ok bool) {
	r.t.Error("asked GitHub for the rate limits after an interrupt")
	return core, graphql, false
}

type interruptedRun struct {
	doc    Document
	json   map[string]any
	out    string
	runner *interruptRunner
}

func applyInterrupted(t *testing.T, at string, stream bool, plan func(*stepsRunner, ui.Printer) *PlanResult) interruptedRun {
	t.Helper()
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	runner := &interruptRunner{t: t, at: at, cancel: cancel}
	var out bytes.Buffer
	printer := ui.NewStandardPrinterWith(&out, &out)
	defer ui.SetDefaultPrinter(printer)()
	result := plan(&runner.stepsRunner, printer)
	result.engine = newEngine(runner, nil, printer)
	result.runner = runner
	outcome, err := Apply(ctx, result, ApplyOptions{Stream: stream})
	if !errors.Is(err, context.Canceled) || outcome == nil {
		t.Fatalf("Apply = %v, %v, want the results with context.Canceled", outcome, err)
	}
	run := interruptedRun{doc: result.ApplyDocument(outcome), out: out.String(), runner: runner}
	var buf bytes.Buffer
	if err := run.doc.Write(&buf); err != nil {
		t.Fatal(err)
	}
	if err := json.Unmarshal(buf.Bytes(), &run.json); err != nil {
		t.Fatal(err)
	}
	return run
}

// Every change of an interrupted apply is reported: in the document, and
// without a terminal in the list of results. What was not tried says that the
// run was interrupted, whatever step it is in.
func TestApply_InterruptedReportsEveryChange(t *testing.T) {
	const cut = "outcome unknown: GitHub may have made this change, or a part of it; run plan to check (interrupted)"
	const cutPR = "outcome unknown: the branch or the pull request may have been made; run apply again to finish it (interrupted)"
	const cutFile = "outcome unknown: GitHub may have made this change; run plan to check (interrupted)"
	const left = "not applied: interrupted"
	// heldResult's changes of o/r in the order of the document: visibility,
	// A, archived, INTERNAL.md (push), ci.yml and CODEOWNERS (pull
	// request); then INTERNAL.md of o/other.
	for _, tt := range []struct {
		at      string
		want    []string // the errors of o/r's changes
		summary string
	}{
		{"repo edit o/r --visibility", []string{cut, left, left, left, left, left}, "0 applied, 1 failed, 6 not applied"},
		{"variable set A", []string{"", cut, left, left, left, left}, "1 applied, 1 failed, 5 not applied"},
		{"api repos/o/r/git/ref/heads/main", []string{"", "", left, left, left, left}, ""},
		{"api repos/o/r/git/trees", []string{"", "", left, left, left, left}, ""},
		{"api repos/o/r/git/refs --method POST", []string{"", "", left, "", cutPR, cutPR}, ""},
		{"pr create", []string{"", "", left, "", cutPR, cutPR}, ""},
		{"repo archive", []string{"", "", cut, "", "", ""}, "6 applied, 1 failed"},
	} {
		for _, stream := range []bool{false, true} {
			t.Run(fmt.Sprintf("%s stream=%v", tt.at, stream), func(t *testing.T) {
				run := applyInterrupted(t, tt.at, stream, heldResult)
				var got []string
				for _, c := range run.doc.Changes {
					want := map[bool]string{true: statusApplied, false: statusFailed}[c.Error == ""]
					if c.Error == left {
						want = statusNotApplied
					}
					if c.Status != want {
						t.Errorf("%s%s: status = %q with error %q", c.Field, c.Path, c.Status, c.Error)
					}
					if c.Target == "o/r" {
						got = append(got, c.Error)
					}
				}
				if !slices.Equal(got, tt.want) {
					t.Errorf("errors =\n%q\nwant\n%q", got, tt.want)
				}
				if run.json["interrupted"] != true {
					t.Errorf("interrupted = %v, want true", run.json["interrupted"])
				}
				if !strings.Contains(run.out, "Apply interrupted: "+tt.summary) {
					t.Errorf("output lacks the summary %q:\n%s", tt.summary, run.out)
				}
				if !stream {
					// After the progress, one line per change.
					if n := strings.Count(run.out, "○ ") - strings.Count(run.out, "○ o/"); n != *run.doc.Summary.NotApplied {
						t.Errorf("%d lines for %d changes not applied:\n%s", n, *run.doc.Summary.NotApplied, run.out)
					}
				}
			})
		}
	}

	t.Run("a push", func(t *testing.T) {
		run := applyInterrupted(t, "api graphql --input", false, func(r *stepsRunner, p ui.Printer) *PlanResult {
			return stepsPlan(r, p, false, false, []string{"a", "b"})
		})
		for i, want := range []string{"", "", cutFile, cutFile} {
			if got := run.doc.Changes[i].Error; got != want {
				t.Errorf("change %d: error = %q, want %q", i, got, want)
			}
		}
	})
}

// interruptedMany plans two variables for each of n repositories.
func interruptedMany(n int) func(*stepsRunner, ui.Printer) *PlanResult {
	return func(runner *stepsRunner, printer ui.Printer) *PlanResult {
		result := &PlanResult{Parsed: &manifest.ParseResult{}, engine: newEngine(runner, nil, printer)}
		fs := &manifest.FileSet{Metadata: manifest.FileSetMetadata{Owner: "o", Name: "files"}, Spec: manifest.FileSetSpec{Via: manifest.ViaPush}}
		result.Parsed.FileSets = []*manifest.FileSet{fs}
		for i := range n {
			name := fmt.Sprintf("r%02d", i)
			repo := &manifest.Repository{Metadata: manifest.RepositoryMetadata{Owner: "o", Name: name},
				Spec: manifest.RepositorySpec{Variables: []manifest.Variable{{Name: "A", Value: "1"}, {Name: "B", Value: "2"}}}}
			result.TargetRepos = append(result.TargetRepos, repo)
			for _, v := range repo.Spec.Variables {
				result.RepoChanges = append(result.RepoChanges, repository.Change{Type: repository.ChangeCreate, Resource: manifest.ResourceVariable, Name: "o/" + name, Field: v.Name, NewValue: v.Value})
			}
			result.FileChanges = append(result.FileChanges, fileset.Change{FileSet: fs, FileSetID: fs.Identity(), Target: "o/" + name, Path: "f", Type: fileset.ChangeCreate, Desired: "x", Via: manifest.ViaPush})
		}
		return result
	}
}

// Repositories the interrupt came before are reported too, though nothing ran
// for them.
func TestApply_InterruptedReportsRepositoriesNotStarted(t *testing.T) {
	for _, stream := range []bool{false, true} {
		run := applyInterrupted(t, "variable set A", stream, interruptedMany(30))
		if len(run.doc.Changes) != 90 {
			t.Fatalf("%d changes, want 90", len(run.doc.Changes))
		}
		for _, c := range run.doc.Changes {
			if c.Status == "" {
				t.Errorf("stream=%v: %s %s%s has no status", stream, c.Target, c.Name, c.Path)
			}
		}
		for i := range 30 {
			if name := fmt.Sprintf("o/r%02d", i); !strings.Contains(run.out, name) {
				t.Errorf("stream=%v: the output does not name %s", stream, name)
			}
		}
	}
}

func TestApplyDocument_NotInterrupted(t *testing.T) {
	var buf bytes.Buffer
	if err := testPlanResult().ApplyDocument(&ApplyOutcome{}).Write(&buf); err != nil {
		t.Fatal(err)
	}
	if strings.Contains(buf.String(), "interrupted") {
		t.Errorf("a run that was not interrupted says so:\n%s", buf.String())
	}
}

// Under the spinner's rows, an interrupted apply lists what they do not show.
func TestPrintInterruptedResults(t *testing.T) {
	unknown := &gh.OutcomeUnknownError{Err: errors.New("interrupted")}
	repo := func(name, field string, err error) repository.ApplyResult {
		return repository.ApplyResult{Change: repository.Change{Type: repository.ChangeUpdate, Resource: manifest.ResourceRepository, Name: name, Field: field}, Err: err}
	}
	left := repository.ErrInterrupted
	repos := []repository.ApplyResult{
		repo("o/whole", "description", nil),
		repo("o/canceled", "homepage", nil),
		repo("o/cut", "description", nil), repo("o/cut", "topics", unknown), repo("o/cut", "features", left), repo("o/cut", "security", left),
		repo("o/part", "description", nil), repo("o/part", "topics", left),
		repo("o/none1", "description", left), repo("o/none1", "topics", left), repo("o/none2", "description", left),
	}
	files := []fileset.ApplyResult{{Change: fileset.Change{Target: "o/cut", Path: "f", Type: fileset.ChangeCreate}, Err: left}}
	show := func(repos []repository.ApplyResult) string {
		var buf bytes.Buffer
		printInterruptedResults(ui.NewStandardPrinterWith(&buf, &buf), repos, files, []string{"o/canceled", "o/cut", "o/part", "o/none1", "o/none2"})
		return buf.String()
	}
	out := show(repos)
	if strings.Contains(out, "o/whole") {
		t.Errorf("lists a repository its row shows as applied:\n%s", out)
	}
	for _, want := range []string{"✓ o/canceled\n", "✗ o/cut\n", "○ 3 changes", "○ o/part\n", "○ 1 change ", "○ 2 repositories", "3 changes not applied: interrupted", "o/none1  o/none2"} {
		if !strings.Contains(out, want) {
			t.Errorf("lacks %q:\n%s", want, out)
		}
	}
	if strings.Contains(out, "features") || strings.Contains(out, "security") {
		t.Errorf("lists changes not tried one by one:\n%s", out)
	}
	if one := show(repos[:len(repos)-1]); !strings.Contains(one, "○ o/none1\n") || strings.Contains(one, "repositories") {
		t.Errorf("a single repository not started has no block of its own:\n%s", one)
	}
	failed := []repository.ApplyResult{
		repo("o/r", "visibility", errors.New("boom")),
		repo("o/r", "topics", fmt.Errorf("%w: visibility failed", repository.ErrNotApplied)),
		repo("o/r", "features", left), repo("o/r", "security", left),
	}
	if out := show(failed); !strings.Contains(out, "not applied: visibility failed") || !strings.Contains(out, "○ 2 changes ") {
		t.Errorf("does not give both reasons:\n%s", out)
	}
}
