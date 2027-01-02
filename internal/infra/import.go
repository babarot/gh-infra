package infra

import (
	"context"
	"fmt"
	"io"
	"os"
	"slices"
	"strconv"
	"strings"

	goyaml "github.com/babarot/go-yaml/v2"

	"github.com/babarot/gh-infra/internal/gh"
	"github.com/babarot/gh-infra/internal/importer"
	"github.com/babarot/gh-infra/internal/manifest"
	"github.com/babarot/gh-infra/internal/parallel"
	"github.com/babarot/gh-infra/internal/repository"
	"github.com/babarot/gh-infra/internal/ui"
)

// Import fetches current state of the given repositories and outputs them as YAML to stdout.
// All display is handled internally. runner runs every gh call.
// Canceling ctx stops it with context.Canceled. When repositories could not be
// imported, the others are still output and the error names those that were not.
func Import(ctx context.Context, runner gh.Runner, args, fields []string) error {
	fields, err := validateImportFields(fields)
	if err != nil {
		return err
	}
	targets, err := parseArgs(args)
	if err != nil {
		return err
	}

	p := ui.NewStandardPrinter()

	resolver := manifest.NewResolver(runner)
	eng := newEngine(runner, resolver, p)

	label := "repository"
	if len(targets) != 1 {
		label = "repositories"
	}
	title := fmt.Sprintf("Fetching current state of %d %s from GitHub API", len(targets), label)
	heading := ui.RefreshHeading{Title: title, Phase: title + " ...", Done: "Fetched", Failed: "failed"}

	// Start spinner display
	names := make([]string, len(targets))
	tasks := make([]ui.RefreshTask, len(targets))
	for i, t := range targets {
		names[i] = t.Target.FullName()
		tasks[i] = ui.RefreshTask{
			Name:      names[i],
			FailLabel: names[i],
		}
	}
	// stdout is for the YAML only. Without a terminal the tracker would print
	// each error there as it happens; PrintErrors reports them on stderr.
	restore := ui.SetDefaultPrinter(ui.NewStandardPrinterWith(io.Discard, os.Stderr))
	defer restore()
	tracker, ctx, stop := startRefresh(ctx, runner, heading, tasks)
	defer stop()

	type fetchResult struct {
		name   string
		data   []byte
		unread []string // what could not be read and is left out
		err    error
	}
	results := parallel.Map(ctx, targets, parallel.DefaultConcurrency, func(ctx context.Context, _ int, t importer.TargetMatches) fetchResult {
		fullName := t.Target.FullName()
		onStatus := func(s string) {
			tracker.UpdateStatus(fullName, s)
		}
		current, err := eng.repo.FetchRepository(ctx, t.Target.Owner, t.Target.Name, nil, onStatus)
		if err != nil {
			tracker.Error(fullName, fmt.Errorf("fetch failed: %w", err))
			return fetchResult{err: err}
		}
		if current.IsNew {
			tracker.Error(fullName, fmt.Errorf("repository not found on GitHub"))
			return fetchResult{err: fmt.Errorf("repository %s not found on GitHub", fullName)}
		}
		m := repository.ToManifest(ctx, current, resolver)
		data, err := goyaml.Marshal(m)
		if err == nil && len(fields) > 0 {
			data, err = selectImportFields(data, fields)
		}
		if err != nil {
			tracker.Error(fullName, fmt.Errorf("marshal: %w", err))
		} else {
			tracker.Done(fullName)
		}
		return fetchResult{name: fullName, data: data, unread: selectUnread(importer.UnreadKeys(current.Unread), fields), err: err}
	})
	tracker.Wait()
	// Errors of interrupted work are not reported.
	if ctx.Err() != nil {
		return context.Canceled
	}
	tracker.PrintErrors()

	// What could not be read is left out of the YAML, which cannot tell it
	// from what GitHub does not have, so it is said here, on stderr.
	for _, r := range results {
		if r.err == nil && len(r.unread) > 0 {
			p.Warning(r.name, strings.Join(r.unread, ", ")+" could not be read and are left out")
		}
	}

	// Collect YAML docs for successful targets; failures are already reported
	// by tracker.PrintErrors above.
	var yamlDocs [][]byte
	var succeeded int
	var failed []string
	for i, r := range results {
		if r.err != nil {
			failed = append(failed, names[i])
		} else {
			yamlDocs = append(yamlDocs, r.data)
			succeeded++
		}
	}

	p.Separator()

	out := p.OutWriter()
	for i, doc := range yamlDocs {
		if i > 0 {
			fmt.Fprintln(out, "---")
		}
		fmt.Fprint(out, string(doc))
	}

	if len(failed) > 0 {
		p.Summary(fmt.Sprintf("%s %d exported, %d failed.", importFailedTitle(), succeeded, len(failed)))
	} else {
		p.Summary(fmt.Sprintf("Import complete! %s exported.", ui.Bold.Render(strconv.Itoa(succeeded))))
	}
	printAPIUsage(p, apiUsage(runner))

	return failedTargetsError("import", failed)
}

// importFailedTitle starts the closing line of an import that left
// repositories out, as apply's does after a failure.
func importFailedTitle() string { return ui.Red.Render("Import finished with errors:") }

// parseArgs parses owner/repo arguments into targets. A repository named more
// than once, in any case, is one target, spelled as the first: the spinner
// needs one row per name to end.
func parseArgs(args []string) ([]importer.TargetMatches, error) {
	var targets []importer.TargetMatches
	for _, arg := range args {
		parts := strings.SplitN(arg, "/", 2)
		if len(parts) != 2 || parts[0] == "" || parts[1] == "" {
			return nil, fmt.Errorf("invalid target: %q (expected owner/repo)", arg)
		}
		if slices.ContainsFunc(targets, func(t importer.TargetMatches) bool {
			return manifest.SameRepo(t.Target.FullName(), arg)
		}) {
			continue
		}
		targets = append(targets, importer.TargetMatches{
			Target: importer.Target{Owner: parts[0], Name: parts[1]},
		})
	}
	return targets, nil
}
