package infra

import (
	"context"
	"errors"
	"fmt"
	"maps"
	"os"
	"slices"
	"strings"

	"github.com/babarot/gh-infra/internal/fileset"
	"github.com/babarot/gh-infra/internal/manifest"
	"github.com/babarot/gh-infra/internal/parallel"
	"github.com/babarot/gh-infra/internal/repository"
	"github.com/babarot/gh-infra/internal/ui"
)

// ApplyOptions configures the apply phase.
type ApplyOptions struct {
	Stream bool // true = stream output mode instead of spinner
	// PlanCommand is the plan command for what this apply covered, shown
	// after a failed apply in a terminal ("Fix the error above, then run
	// ...").
	PlanCommand string
}

// ApplyOutcome holds the result of each applied change.
type ApplyOutcome struct {
	RepoResults []repository.ApplyResult
	FileResults []fileset.ApplyResult
	Interrupted bool // ctx was canceled before every change was tried and reported
}

// Apply executes planned changes against GitHub. The outcome is returned
// even when some changes failed (with an error), so the caller can report
// each result. Canceling ctx stops it: the outcome then comes with
// context.Canceled, and has a result for every change too, those not tried
// (repository.ErrInterrupted) included.
func Apply(ctx context.Context, result *PlanResult, opts ApplyOptions) (*ApplyOutcome, error) {
	eng := result.engine
	p := eng.printer
	if eng.quiet {
		restore := ui.SetDefaultPrinter(p)
		defer restore()
	}

	if err := checkFileChangesMatched(result.Parsed.FileSets, result.FileChanges); err != nil {
		return nil, err
	}

	work := applyWorkOf(result)
	view, ctx, stop := startApplyView(ctx, opts.Stream, eng, work.tasks, work.totals, work.createOnly)
	defer stop()
	repoResults, fileResults := applySteps(ctx, eng, result, work, view)
	view.wait()
	// Apply-time errors are rendered in full detail by printApplyResults
	// below (per field / per target). Calling tracker.PrintErrors here
	// would repeat the same message in a separate block.
	interrupted := ctx.Err() != nil

	switch {
	case view.tracker == nil:
		// Stream: the progress lines are the result.
	case view.tracker.Interactive() && interrupted:
		printInterruptedResults(p, repoResults, fileResults, view.tracker.Unfinished())
	case view.tracker.Interactive():
		// The spinner's rows are the result per repository; below them
		// goes only what needs a hand: failures and pull requests.
		printApplyFollowUps(p, repoResults, fileResults)
	default:
		// The spinner's fallback (no terminal) shows no results, so list
		// every one, as CI logs need.
		p.Separator()
		printApplyResults(p, repoResults, fileResults)
	}

	succeeded, failed, notApplied := repository.CountApplyResults(repoResults)
	fs, ff, fn := countFileResults(fileResults)
	succeeded += fs
	failed += ff
	notApplied += fn

	p.Summary(applySummary(succeeded, failed, notApplied, interrupted))
	outcome := &ApplyOutcome{RepoResults: repoResults, FileResults: fileResults, Interrupted: interrupted}
	showNext := opts.PlanCommand != "" && view.tracker != nil && view.tracker.Interactive()
	if interrupted {
		printAPIUsage(p, apiCalls(eng.runner))
		if showNext && failed+notApplied > 0 {
			p.Message("\nRun " + ui.Bold.Render(opts.PlanCommand) + " to see what is left.")
		}
		return outcome, context.Canceled
	}
	printAPIUsage(p, apiUsage(eng.runner))
	if failed > 0 && showNext {
		p.Message("\nFix the error above, then run " + ui.Bold.Render(opts.PlanCommand) + " to see what is left.")
	}
	if failed > 0 {
		return outcome, fmt.Errorf("apply had errors")
	}
	return outcome, nil
}

// applySummary is the last line of an apply. failed counts the changes whose
// outcome is unknown too.
func applySummary(succeeded, failed, notApplied int, interrupted bool) string {
	if failed == 0 && !interrupted {
		return fmt.Sprintf("Apply complete! %d changes applied.", succeeded)
	}
	title := "Apply finished with errors:"
	if interrupted {
		title = "Apply interrupted:"
	}
	msg := fmt.Sprintf("%s %d applied", ui.Red.Render(title), succeeded)
	if failed > 0 {
		msg += fmt.Sprintf(", %d failed", failed)
	}
	if notApplied > 0 {
		msg += fmt.Sprintf(", %d not applied", notApplied)
	}
	return msg
}

// applyWork is what an apply of a plan does, split into its steps, and
// what its progress counts.
type applyWork struct {
	repoChanges []repository.Change // the repository changes but archives
	archives    []repository.Change
	repoNames   []string // repositories with repoChanges
	fileSets    []fileSetWork
	totals      map[string]int // changes to apply per repository
	tasks       []ui.RefreshTask
	createOnly  map[string]bool
}

func applyWorkOf(result *PlanResult) applyWork {
	w := applyWork{fileSets: fileSetWorkOf(result)}
	w.repoChanges, w.archives = splitArchives(result.RepoChanges)
	w.repoNames = changedRepoNames(w.repoChanges)
	w.totals = applyTotals(result.RepoChanges, result.FileChanges)
	w.tasks = applyTasks(w.repoNames, w.fileSets, changedRepoNames(w.archives), w.totals)
	w.createOnly = createOnlyRepos(result.RepoChanges, result.FileChanges)
	return w
}

// applySteps applies work, reporting its progress to view, and returns the
// results. The steps run in this order in every mode; a mode only changes
// how progress is shown and whether the results are listed at the end.
//
// A failure in step 1 keeps the FileSets and the archive of its repository
// from being applied, and one in step 2 keeps the archive (ADR-023): each step
// of the plan may count on the ones before it, as a file meant for a private
// repository does on the change of visibility.
//
// Every change has a result: once ctx is canceled, the steps left report theirs
// as repository.ErrInterrupted without trying them.
func applySteps(ctx context.Context, eng *engine, result *PlanResult, work applyWork, view applyView) ([]repository.ApplyResult, []fileset.ApplyResult) {
	// Step 1: repositories. A FileSet may write to a repository this apply
	// creates, so they go first.
	var repoResults []repository.ApplyResult
	if len(work.repoNames) > 0 {
		repoResults = eng.repo.Apply(ctx, work.repoChanges, result.TargetRepos, view.repoProgress())
	}

	// Step 2: FileSets. Repositories run in parallel, and the FileSets for
	// one repository one at a time (see applyFileSets).
	held := repository.HeldRepos(repoResults)
	fileResults := applyFileSets(ctx, eng, withVisibilityChanged(work.fileSets, repoResults), held, view)

	// Step 3: archives. An archived repository is read-only, so archiving
	// waits for everything else applied to the repository.
	if len(work.archives) > 0 {
		holdAfterFiles(held, fileResults)
		if ctx.Err() != nil {
			held = nil // each is reported as interrupted
		}
		repoResults = append(repoResults, applyArchives(ctx, eng, work.archives, result.TargetRepos, held, view)...)
	}
	return repoResults, fileResults
}

// withVisibilityChanged returns fileSets with the repositories whose
// visibility repoResults changed, which GitHub needs a moment to settle.
func withVisibilityChanged(fileSets []fileSetWork, repoResults []repository.ApplyResult) []fileSetWork {
	changed := make(map[string]bool)
	for _, r := range repoResults {
		if r.Err == nil && r.Change.Resource == manifest.ResourceRepository && r.Change.Field == "visibility" {
			changed[r.Change.Name] = true
		}
	}
	if len(changed) == 0 {
		return fileSets
	}
	out := slices.Clone(fileSets)
	for i := range out {
		out[i].opts.VisibilityChanged = changed
	}
	return out
}

// applyView is how apply shows progress: the spinner, or with stream a line
// per event.
type applyView struct {
	tracker *ui.RefreshTracker // nil with stream
	rows    *applyRows         // nil with stream
	stream  *ui.StreamReporter
}

// startApplyView starts showing progress for tasks. Like startRefresh, it
// shows the runner's rate limit waits and returns a context that is
// canceled with ctx (and with the spinner's Ctrl+C). Call stop when done.
// totals counts the changes per repository; createOnly names the
// repositories whose only change is creating them.
func startApplyView(ctx context.Context, stream bool, eng *engine, tasks []ui.RefreshTask, totals map[string]int, createOnly map[string]bool) (applyView, context.Context, func()) {
	const phase = "Applying changes to GitHub API ..."
	if !stream {
		changes := 0
		for _, n := range totals {
			changes += n
		}
		heading := ui.RefreshHeading{
			Title:   fmt.Sprintf("Applying %s to %s", plural(changes, "change"), repositories(len(tasks))),
			Phase:   phase,
			Done:    "Applied",
			Failed:  "failed",
			Changes: changes,
		}
		tracker, ctx, stop := startRefresh(ctx, eng.runner, heading, tasks)
		return applyView{tracker: tracker, rows: newApplyRows(tracker, totals, createOnly)}, ctx, stop
	}
	p := eng.printer
	p.Phase(phase)
	p.BlankLine()
	stopWaits := showRateLimitWaits(eng.runner, func(text string) {
		if text != "" {
			p.Progress(text)
		}
	})
	return applyView{stream: ui.NewStreamReporter(p, "Applying", "Applied")}, ctx, stopWaits
}

// repoProgress and fileProgress report the progress of the targets of one
// step. Every step of the spinner shares one applyRows, which adds up what
// each applied.
func (v applyView) repoProgress() repository.ProgressReporter {
	return repoApplyProgress{ProgressReporter: v.base(), rows: v.rows}
}

func (v applyView) fileProgress() fileset.ProgressReporter {
	return fileApplyProgress{ProgressReporter: v.base(), rows: v.rows}
}

func (v applyView) base() ui.ProgressReporter {
	if v.rows == nil {
		return v.stream
	}
	return v.rows
}

// hold reports n changes (or files, by noun) of one step as not applied to
// name, with err saying why.
func (v applyView) hold(name string, n int, noun string, err error) {
	if v.rows == nil {
		v.stream.Error(name, 0, repository.CountNotApplied(n, noun, err))
		return
	}
	for range n {
		v.rows.step(name, ui.StepNotApplied)
	}
	// Not Error: without a terminal, the results list has each of them.
	v.rows.end(name, true)
}

func (v applyView) wait() {
	if v.tracker != nil {
		v.tracker.Wait()
	}
}

// splitArchives separates the changes that archive a repository from the
// others, keeping their order.
func splitArchives(changes []repository.Change) (others, archives []repository.Change) {
	for _, c := range changes {
		if repository.IsArchive(c) {
			archives = append(archives, c)
		} else {
			others = append(others, c)
		}
	}
	return others, archives
}

// holdAfterFiles adds to held, by lowercase name, the repositories a FileSet
// failed for.
func holdAfterFiles(held map[string]error, fileResults []fileset.ApplyResult) {
	for _, r := range fileResults {
		name := strings.ToLower(r.Change.Target)
		if r.Err != nil && held[name] == nil {
			held[name] = repository.NotApplied("file "+r.Change.Path, r.Err)
		}
	}
}

// applyArchives archives the repositories that had no failure in the earlier
// steps, and reports the others, in held with the reason, as not applied: once
// archived, a repository would refuse the next apply's fix.
func applyArchives(ctx context.Context, eng *engine, archives []repository.Change, repos []*manifest.Repository,
	held map[string]error, view applyView) []repository.ApplyResult {
	var ready, notReady []repository.Change
	for _, c := range archives {
		if held[strings.ToLower(c.Name)] != nil {
			notReady = append(notReady, c)
		} else {
			ready = append(ready, c)
		}
	}

	var results []repository.ApplyResult
	if len(ready) > 0 {
		results = eng.repo.Apply(ctx, ready, repos, view.repoProgress())
	}
	for _, c := range notReady {
		err := held[strings.ToLower(c.Name)]
		view.hold(c.Name, 1, "change", err)
		results = append(results, repository.ApplyResult{Change: c, Err: err})
	}
	return results
}

// changedRepoNames returns the repositories with changes to apply, in order.
func changedRepoNames(changes []repository.Change) []string {
	var names []string
	for _, c := range changes {
		if c.Type != repository.ChangeNoOp {
			names = append(names, c.Name)
		}
	}
	return uniqueStrings(names)
}

// fileSetWork is what one FileSet applies.
type fileSetWork struct {
	changes []fileset.Change
	opts    fileset.ApplyOptions
	targets []string // repositories with changes, each reported once
}

// fileSetWorkOf returns the work of each FileSet with changes to apply, in
// manifest order.
func fileSetWorkOf(result *PlanResult) []fileSetWork {
	var work []fileSetWork
	for _, fs := range result.Parsed.FileSets {
		changes, opts := fileSetApplyArgs(fs, result.FileChanges)
		if len(changes) == 0 {
			continue
		}
		var targets []string
		for _, c := range changes {
			targets = append(targets, c.Target)
		}
		work = append(work, fileSetWork{changes: changes, opts: opts, targets: uniqueStrings(targets)})
	}
	return work
}

// repoFileSets is the FileSets that write to one repository, in manifest
// order: each with its index in the work and its changes to the repository.
type repoFileSets struct {
	name    string // the target as the first FileSet spells it
	indexes []int
	changes [][]fileset.Change
}

// applyFileSets applies the FileSets and returns their results in the order
// of work, each FileSet's by target repository name. Repositories run in
// parallel; the FileSets for one repository run one at a time in manifest
// order, since two writes to one branch at once conflict, and the Contents
// API used for a repository with no commits does not retry. GitHub compares
// repository names without case, and so does the grouping. held has, by
// lowercase name, why nothing more is applied to a repository.
func applyFileSets(ctx context.Context, eng *engine, work []fileSetWork, held map[string]error, view applyView) []fileset.ApplyResult {
	byRepo := make(map[string]*repoFileSets)
	for i, w := range work {
		perTarget := make(map[string][]fileset.Change)
		var targets []string
		for _, c := range w.changes {
			if _, ok := perTarget[c.Target]; !ok {
				targets = append(targets, c.Target)
			}
			perTarget[c.Target] = append(perTarget[c.Target], c)
		}
		for _, target := range targets {
			key := strings.ToLower(target)
			g := byRepo[key]
			if g == nil {
				g = &repoFileSets{name: target}
				byRepo[key] = g
			}
			g.indexes = append(g.indexes, i)
			g.changes = append(g.changes, perTarget[target])
		}
	}
	groups := slices.Collect(maps.Values(byRepo))
	slices.SortFunc(groups, func(a, b *repoFileSets) int { return strings.Compare(a.name, b.name) })

	type indexed struct {
		index   int
		results []fileset.ApplyResult
	}
	hold := func(changes []fileset.Change, err error) []fileset.ApplyResult {
		// By the FileSet's own spelling of the repository, which names its
		// row.
		view.hold(changes[0].Target, len(changes), "file", err)
		return notDelivered(changes, err)
	}
	perRepo := parallel.Map(ctx, groups, parallel.DefaultConcurrency, func(ctx context.Context, _ int, g *repoFileSets) []indexed {
		var out []indexed
		for j, i := range g.indexes {
			err := held[strings.ToLower(g.name)]
			if ctx.Err() != nil {
				err = repository.ErrInterrupted
			}
			if err != nil {
				out = append(out, indexed{i, hold(g.changes[j], err)})
				continue
			}
			results := eng.file.Apply(ctx, g.changes[j], work[i].opts, view.fileProgress())
			if len(results) == 0 { // interrupted before it began
				results = hold(g.changes[j], repository.ErrInterrupted)
			}
			for k := range results {
				if errors.Is(results[k].Err, fileset.ErrInterrupted) {
					results[k].Err = repository.ErrInterrupted
				}
			}
			out = append(out, indexed{i, results})
		}
		return out
	})
	for k, g := range groups {
		if perRepo[k] != nil {
			continue
		}
		// An interrupt came before the repository.
		for j, i := range g.indexes {
			perRepo[k] = append(perRepo[k], indexed{i, hold(g.changes[j], repository.ErrInterrupted)})
		}
	}

	// perRepo is in the order of groups, by repository name, so each
	// FileSet's results come out by target repository name.
	results := make([][]fileset.ApplyResult, len(work))
	for _, rs := range perRepo {
		for _, r := range rs {
			results[r.index] = append(results[r.index], r.results...)
		}
	}
	return slices.Concat(results...)
}

// notDelivered returns the results of changes that err kept from being applied.
func notDelivered(changes []fileset.Change, err error) []fileset.ApplyResult {
	results := make([]fileset.ApplyResult, len(changes))
	for i, c := range changes {
		results[i] = fileset.ApplyResult{Change: c, Err: err}
	}
	return results
}

// applyTasks returns the spinner tasks of an apply: a repository is done once
// per step that reports it (its changes, each FileSet changing it, its
// archive), and counts totals[name] changes.
func applyTasks(repoNames []string, fileSets []fileSetWork, archiveNames []string, totals map[string]int) []ui.RefreshTask {
	names := slices.Clone(repoNames)
	for _, w := range fileSets {
		names = append(names, w.targets...)
	}
	names = append(names, archiveNames...)
	tasks := refreshTasks(names, "")
	for i := range tasks {
		tasks[i].WaitLabel = "waiting for the next step..."
		tasks[i].Total = totals[tasks[i].Name]
	}
	return tasks
}

// refreshTasks returns a spinner task per name, in order of first
// appearance. A name given n times is done after n reports.
func refreshTasks(names []string, doneLabel string) []ui.RefreshTask {
	pending := make(map[string]int)
	var order []string
	for _, n := range names {
		if pending[n] == 0 {
			order = append(order, n)
		}
		pending[n]++
	}
	tasks := make([]ui.RefreshTask, 0, len(order))
	for _, n := range order {
		tasks = append(tasks, ui.RefreshTask{Name: n, DoneLabel: doneLabel, Pending: pending[n]})
	}
	return tasks
}

// checkFileChangesMatched returns an error if a change with work to do was not
// planned by one of fileSets. Apply hands each FileSet only its own changes, so
// such a change would otherwise be dropped without a word.
func checkFileChangesMatched(fileSets []*manifest.FileSet, changes []fileset.Change) error {
	planned := make(map[*manifest.FileSet]bool, len(fileSets))
	for _, fs := range fileSets {
		planned[fs] = true
	}
	for _, c := range changes {
		if c.Type != fileset.ChangeNoOp && !planned[c.FileSet] {
			return fmt.Errorf("internal error: planned %s of %s in %s belongs to no parsed FileSet", c.Type, c.Path, c.Target)
		}
	}
	return nil
}

func fileSetApplyArgs(fs *manifest.FileSet, allChanges []fileset.Change) ([]fileset.Change, fileset.ApplyOptions) {
	var fsChanges []fileset.Change
	for _, c := range allChanges {
		// Plan and Apply share the *FileSet pointers in parsed.FileSets.
		// A target with nothing to apply is left out, so each target
		// reports once per FileSet that changes it.
		if c.FileSet == fs && c.Type != fileset.ChangeNoOp {
			fsChanges = append(fsChanges, c)
		}
	}
	opts := fileset.ApplyOptions{
		CommitMessage: fs.Spec.CommitMessage,
		Via:           fs.Spec.Via,
		Branch:        fs.Spec.Branch,
		FileSetID:     fs.Identity(),
		PRTitle:       fs.Spec.PRTitle,
		PRBody:        fs.Spec.PRBody,
		SourceURL:     os.Getenv("GH_INFRA_SOURCE_URL"),
	}
	return fsChanges, opts
}

// isNotApplied reports whether err is of a change that was not applied because
// an earlier change to its repository failed, or the run was interrupted.
func isNotApplied(err error) bool { return errors.Is(err, repository.ErrNotApplied) }

// countFileResults counts applied and failed file results, and those not tried
// after a failure. Skipped results (no commit was needed) count as none.
func countFileResults(results []fileset.ApplyResult) (succeeded, failed, notApplied int) {
	for _, r := range results {
		switch {
		case isNotApplied(r.Err):
			notApplied++
		case r.Err != nil:
			failed++
		case r.Skipped:
		default:
			succeeded++
		}
	}
	return
}

func uniqueStrings(s []string) []string {
	seen := make(map[string]bool)
	var out []string
	for _, v := range s {
		if !seen[v] {
			seen[v] = true
			out = append(out, v)
		}
	}
	return out
}
