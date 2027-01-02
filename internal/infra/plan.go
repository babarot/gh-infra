package infra

import (
	"context"
	"errors"
	"fmt"
	"maps"
	"slices"
	"strconv"
	"strings"

	"golang.org/x/sync/errgroup"

	"github.com/babarot/gh-infra/internal/fileset"
	"github.com/babarot/gh-infra/internal/gh"
	"github.com/babarot/gh-infra/internal/manifest"
	"github.com/babarot/gh-infra/internal/repository"
	"github.com/babarot/gh-infra/internal/ui"
)

// ErrNoResources is returned by Plan when the paths hold no gh-infra
// manifests, with a result that holds the message, which text output has
// already printed.
var ErrNoResources = errors.New("no resources found")

// ErrAlreadyReported marks an error whose detail was already shown, per
// target, by the progress display: the command fails without printing it
// again.
var ErrAlreadyReported = errors.New("already reported")

// reportedError is err marked with ErrAlreadyReported.
type reportedError struct{ err error }

func (e reportedError) Error() string   { return e.err.Error() }
func (e reportedError) Unwrap() []error { return []error{e.err, ErrAlreadyReported} }

// PlanOptions configures the plan phase.
type PlanOptions struct {
	Paths         []string
	FilterRepo    string
	FailOnUnknown bool
	ForceSecrets  bool   // only meaningful when followed by Apply
	DryRun        bool   // true = plan only (skip secret resolution)
	ShowDiff      bool   // emit unified diff for each file change in plan output
	Output        string // OutputText (default), OutputJSON or OutputMarkdown; the latter two print nothing while planning
	ChangedSince  string // git ref: plan only the manifests changed since it (with the local files they read)

	// Runner runs every gh call of this plan and the apply that follows.
	// The command shares one runner so its concurrency limit covers all of
	// them; nil uses a new default runner.
	Runner gh.Runner
}

// PlanResult holds the outcome of the plan phase.
type PlanResult struct {
	RepoChanges []repository.Change
	FileChanges []fileset.Change
	TargetRepos []*manifest.Repository
	Parsed      *manifest.ParseResult

	Creates int
	Updates int
	Deletes int

	// Notes explains, per repository, what the plan does not show plainly:
	// how the create of a new repository differs from what it shows, such
	// as what a later plan applies, and changes that let more deploy to an
	// environment.
	Notes map[string][]string

	HasChanges bool

	// FailedTargets lists repositories whose current state could not be
	// fetched or planned. Their changes are missing from this result.
	FailedTargets []string

	// TargetErrors are the errors behind FailedTargets.
	TargetErrors []ui.TaskError

	// Warnings are the warnings from parsing the manifests.
	Warnings []string

	// NoManifests is set when the paths hold no manifests (ErrNoResources).
	NoManifests bool

	// ChangedSince is what --changed-since selected; nil without the flag.
	ChangedSince *ChangedSince

	runner gh.Runner // the command's runner, for the API usage

	engine *engine // unexported runtime context for Apply
}

// Printer returns the printer used during this plan session.
func (r *PlanResult) Printer() ui.Printer {
	if r.engine == nil {
		return ui.NewStandardPrinter()
	}
	return r.engine.printer
}

// Plan parses manifests, fetches current state, computes diffs, and prints the plan.
// Canceling ctx stops it with context.Canceled.
func Plan(ctx context.Context, opts PlanOptions) (*PlanResult, error) {
	var p ui.Printer = ui.NewStandardPrinter()
	if isMachineOutput(opts.Output) {
		// Print nothing but the document: silence this printer, and the
		// package printer that the progress fallback and tracker use.
		p = discardPrinter()
		restore := ui.SetDefaultPrinter(p)
		defer restore()
	}

	paths, err := manifest.ResolvePaths(opts.Paths)
	if err != nil {
		return nil, err
	}

	displayPaths := make([]string, len(paths))
	for i, path := range paths {
		displayPaths[i] = tildePath(path)
	}

	runner := opts.Runner
	if runner == nil {
		runner = gh.NewRunner(false)
	}
	sourceResolver := manifest.NewSourceResolver(func(ctx context.Context, args ...string) ([]byte, error) {
		return runner.Run(ctx, args...)
	})

	parseOpt := manifest.ParseOptions{
		FailOnUnknown: opts.FailOnUnknown,
		Resolver:      sourceResolver,
		Context:       ctx,
	}
	parsed := &manifest.ParseResult{}
	var total, selected int
	var changedSince *ChangedSince
	if opts.ChangedSince != "" {
		var all *manifest.ParseResult
		parsed, all, err = parseChanged(ctx, paths, opts.ChangedSince, opts.FilterRepo, parseOpt)
		if err != nil {
			return nil, err
		}
		total, selected = countResources(all), countResources(parsed)
		changedSince = &ChangedSince{Ref: opts.ChangedSince, Selected: selected, Total: total}
		if selected == 0 && total > 0 {
			p.Message(fmt.Sprintf("No manifests changed since %s.", opts.ChangedSince))
			return &PlanResult{Parsed: parsed, ChangedSince: changedSince, runner: runner}, nil
		}
	} else {
		for _, path := range paths {
			result, err := manifest.ParseAll(path, parseOpt)
			if err != nil {
				return nil, err
			}
			parsed.Merge(result)
		}
		if err := parsed.Validate(); err != nil {
			return nil, err
		}
		if err := checkRepoFilter(opts.FilterRepo, parsed, paths); err != nil {
			return nil, err
		}
	}

	// Print deprecation warnings
	for _, w := range parsed.Warnings {
		p.Warning("warning", w)
	}

	if len(parsed.Repositories) == 0 && len(parsed.FileSets) == 0 {
		msg := "No resources found in " + strings.Join(displayPaths, ", ")
		p.Message(msg)
		return &PlanResult{Parsed: parsed, Warnings: append(parsed.Warnings, msg), NoManifests: true, ChangedSince: changedSince, runner: runner}, ErrNoResources
	}

	if changedSince != nil && opts.FilterRepo != "" && !targetsRepo(parsed, opts.FilterRepo) {
		p.Message(fmt.Sprintf("No manifests for %s changed since %s.", opts.FilterRepo, opts.ChangedSince))
		return &PlanResult{Parsed: parsed, Warnings: parsed.Warnings, ChangedSince: changedSince, runner: runner}, nil
	}

	// A plan checks the references in secret values but not the variables,
	// which only apply needs, and only those of the repositories it applies.
	expandSecrets := manifest.ResolveSecrets
	if opts.DryRun {
		expandSecrets = manifest.CheckSecretRefs
	}
	if err := expandSecrets(repository.FilterRepos(parsed.Repositories, opts.FilterRepo)); err != nil {
		return nil, err
	}

	// Bound to no owner: each repository resolves names against its own.
	resolver := manifest.NewResolver(runner)

	eng := newEngine(runner, resolver, p)
	eng.quiet = isMachineOutput(opts.Output)

	p.Phase(fmt.Sprintf("Reading desired state from %s ...", strings.Join(displayPaths, ", ")))
	if opts.ChangedSince != "" {
		p.Phase(fmt.Sprintf("Planning %d of %d resources changed since %s ...", selected, total, opts.ChangedSince))
	}

	// One spinner line per repository, done when each repository and FileSet
	// unit planning it has reported, and, for a repository FileSets write
	// to, once more when they have been checked (see checkFileSetTargets).
	// A repository spelled two ways has one row, spelled as its first
	// manifest (repositories first) does.
	repoNames := repository.PlanTargetRepoNames(parsed.Repositories, opts.FilterRepo)
	names, spelling := rowNames(slices.Concat(repoNames, fileset.PlanTargetRepoNames(parsed.FileSets, opts.FilterRepo)))
	repoNames, fileNames := names[:len(repoNames)], names[len(repoNames):]
	allTasks := planTasks(slices.Concat(repoNames, fileNames, uniqueStrings(fileNames)))
	tracker, ctx, stop := startRefresh(ctx, runner, fetchHeading("skipped"), allTasks)
	defer stop()
	rows := newPlanRows(tracker, spelling)

	var repoChanges []repository.Change
	var targetRepos []*manifest.Repository
	var fileChanges []fileset.Change

	g := new(errgroup.Group)

	if len(parsed.Repositories) > 0 {
		g.Go(func() error {
			var fetchErr error
			repoChanges, targetRepos, fetchErr = eng.repo.Plan(ctx, parsed.Repositories, repository.PlanOptions{
				FilterRepo:   opts.FilterRepo,
				ForceSecrets: opts.ForceSecrets,
			}, repoPlanRows{rows})
			return fetchErr
		})
	}

	if len(parsed.FileSets) > 0 {
		g.Go(func() error {
			var planErr error
			fileChanges, planErr = eng.file.Plan(ctx, parsed.FileSets, opts.FilterRepo, filePlanRows{rows})
			return planErr
		})
	}

	err = g.Wait()
	var conflicted map[string]bool
	var checkErr error
	if err == nil && ctx.Err() == nil {
		// Every later step ties FileSet changes to repositories by name.
		spellTargetsAsManifests(fileChanges, parsed.Repositories)
		conflicted, checkErr = checkFileSetTargets(paths, parsed, repoChanges, fileChanges, changedSince != nil, parseOpt, rows, uniqueStrings(fileNames))
	} else {
		rows.checked(uniqueStrings(fileNames), nil)
	}
	tracker.Wait()
	// Errors of interrupted work are not reported.
	if ctx.Err() != nil {
		return nil, context.Canceled
	}
	tracker.PrintErrors()
	if checkErr != nil {
		return nil, checkErr
	}
	if err != nil {
		// Planning stops on an error that the tracker has shown for its
		// target. Machine output silences the tracker, so there it is left
		// for the command to print.
		if !isMachineOutput(opts.Output) {
			err = reportedError{err}
		}
		return nil, err
	}

	// A repository with an error is left out whole, its Repository and its
	// FileSet changes alike, whichever of them failed: its row and the
	// errors above say so. Applying the rest could archive a repository
	// whose files were not read, or write files to one whose settings
	// could not be.
	skip := conflicted
	for _, name := range failedTargets(tracker.Errors()) {
		if skip == nil {
			skip = make(map[string]bool)
		}
		skip[strings.ToLower(name)] = true
	}
	repoChanges, fileChanges = withoutRepos(repoChanges, fileChanges, skip)

	// A repository this apply creates has no commits when its FileSets
	// write to it. The FileSet plan cannot know that it is created.
	for name := range createdRepos(repoChanges) {
		fileset.PushToEmpty(fileChanges, name)
	}

	hasRepo := repository.HasChanges(repoChanges)
	hasFile := fileset.HasChanges(fileChanges)

	result := &PlanResult{
		ChangedSince:  changedSince,
		RepoChanges:   repoChanges,
		FileChanges:   fileChanges,
		TargetRepos:   targetRepos,
		Parsed:        parsed,
		HasChanges:    hasRepo || hasFile,
		FailedTargets: failedTargets(tracker.Errors()),
		TargetErrors:  tracker.Errors(),
		Warnings:      parsed.Warnings,
		Notes:         planNotes(repoChanges, targetRepos, eng.repo.DeferredNotes),
		engine:        eng,
		runner:        runner,
	}

	if !result.HasChanges {
		printNotesOfUnchanged(p, result)
		if len(result.FailedTargets) > 0 {
			p.Message("\nNo changes computed. Some repositories were skipped due to errors above.")
		} else {
			p.Message("\nNo changes. Infrastructure is up-to-date.")
		}
		if opts.DryRun {
			printAPIUsage(p, apiUsage(runner))
		}
		return result, nil
	}

	// Count and print unified plan
	repoCreates, repoUpdates, repoDeletes := repository.CountChanges(repoChanges)
	fileCreates, fileUpdates, fileDeletes := fileset.CountChanges(fileChanges)
	result.Creates = repoCreates + fileCreates
	result.Updates = repoUpdates + fileUpdates
	result.Deletes = repoDeletes + fileDeletes

	p.Separator()

	printPlanWithNotes(p, repoChanges, fileChanges, result.Notes, unseenOf(result.TargetRepos), opts.ShowDiff)

	printNotesOfUnchanged(p, result)

	changed := plannedRepos(repoChanges, fileChanges)
	upToDate := countUpToDate(slices.Concat(repoNames, fileNames), changed, result.FailedTargets)
	moves := fileset.CountMoves(fileChanges)
	p.Summary(planSummary(result.Creates-moves, result.Updates, result.Deletes-moves, moves, len(changed), upToDate, len(result.FailedTargets)))

	if opts.DryRun {
		printAPIUsage(p, apiUsage(runner))
	}
	return result, nil
}

// printNotesOfUnchanged prints the notes of the repositories that the plan
// body does not show, since it has no changes for them: a repository can be
// waiting for its first commit with nothing else to apply.
func printNotesOfUnchanged(p ui.Printer, r *PlanResult) {
	changed := plannedRepos(r.RepoChanges, r.FileChanges)
	for _, name := range slices.Sorted(maps.Keys(r.Notes)) {
		if slices.Contains(changed, name) {
			continue
		}
		for _, n := range r.Notes[name] {
			p.Warning(name, n)
		}
	}
}

// planSummary returns the plan's closing lines: the counts of each kind of
// change, marked with the symbols the plan uses for them, and which of the
// planned repositories have changes, are up to date, or were skipped.
func planSummary(creates, updates, deletes, moves, changed, upToDate, skipped int) string {
	count := func(n int) string { return ui.Bold.Render(strconv.Itoa(n)) }
	var b strings.Builder
	fmt.Fprintf(&b, "Plan: %s %s to create   %s %s to update   %s %s to destroy",
		ui.Green.Render(ui.IconAdd), count(creates),
		ui.Yellow.Render(ui.IconChange), count(updates),
		ui.Red.Render(ui.IconRemove), count(deletes))
	if moves > 0 {
		fmt.Fprintf(&b, "   %s %s to move", ui.Yellow.Render(ui.IconChange), count(moves))
	}
	b.WriteString("\n")
	b.WriteString("      " + ui.Dim.Render("in "+repositories(changed)))
	if upToDate > 0 {
		b.WriteString(ui.Dim.Render(fmt.Sprintf(" · %d up to date", upToDate)))
	}
	if skipped > 0 {
		b.WriteString(ui.Dim.Render(" · ") + ui.Red.Render(fmt.Sprintf("%d skipped", skipped)))
	}
	return b.String()
}

// countUpToDate returns how many of the planned repositories (named once per
// repository and FileSet target, so possibly more than once) neither have
// changes nor were skipped.
func countUpToDate(planned, changed, skipped []string) int {
	n := 0
	for _, name := range uniqueStrings(planned) {
		if !slices.Contains(changed, name) && !slices.Contains(skipped, name) {
			n++
		}
	}
	return n
}

// repositories returns n with "repository" or "repositories".
func repositories(n int) string {
	if n == 1 {
		return "1 repository"
	}
	return fmt.Sprintf("%d repositories", n)
}

// ChangeCount returns the number of changes the plan makes.
func (r *PlanResult) ChangeCount() int {
	return r.Creates + r.Updates + r.Deletes
}

// ChangedRepoCount returns the number of repositories the plan changes.
func (r *PlanResult) ChangedRepoCount() int {
	return len(plannedRepos(r.RepoChanges, r.FileChanges))
}

// ConfirmTitle is the question asked before applying the plan, such as
// "Apply 13 changes to 3 repositories?".
func (r *PlanResult) ConfirmTitle() string {
	return fmt.Sprintf("Apply %s to %s?", plural(r.ChangeCount(), "change"), repositories(r.ChangedRepoCount()))
}

// failedTargets returns the unique task names that reported an error.
func failedTargets(errs []ui.TaskError) []string {
	names := make([]string, len(errs))
	for i, e := range errs {
		names[i] = e.Name
	}
	return uniqueStrings(names)
}

// FailedTargetsError returns an error naming the repositories that could not
// be planned, or nil if every repository was planned.
func (r *PlanResult) FailedTargetsError() error {
	if r == nil {
		return nil
	}
	return failedTargetsError("plan", r.FailedTargets)
}

// failedTargetsError returns the error that ends a command which could not
// do verb ("plan", "import") for the repositories names, or nil without any.
func failedTargetsError(verb string, names []string) error {
	if len(names) == 0 {
		return nil
	}
	return fmt.Errorf("could not %s %s: %s", verb, repositories(len(names)), strings.Join(names, ", "))
}

// PrintAPIUsage prints the API usage line for an apply that had nothing to
// apply (Apply prints it otherwise).
func (r *PlanResult) PrintAPIUsage() {
	if r == nil || (r.engine != nil && r.engine.quiet) {
		return
	}
	printAPIUsage(r.Printer(), apiUsage(r.runner))
}

// spellTargetsAsManifests spells the target of each FileSet change as its
// kind: Repository manifest does, or, for a repository without one, as the
// first FileSet change for it does. GitHub compares repository names without
// case, so My-Repo and my-repo are one repository, and the steps after the
// plan (pushing to a repository the apply creates, waiting after a
// visibility change, holding back an archive, counting changes per
// repository) can then compare names as they are. File content, rendered
// before this, keeps the FileSet's spelling; commit messages, pull request
// titles and file descriptions, rendered at apply, take the new one.
func spellTargetsAsManifests(changes []fileset.Change, repos []*manifest.Repository) {
	spelling := make(map[string]string)
	for _, r := range repos {
		name := r.Metadata.FullName()
		if _, ok := spelling[strings.ToLower(name)]; !ok {
			spelling[strings.ToLower(name)] = name
		}
	}
	for i := range changes {
		key := strings.ToLower(changes[i].Target)
		if name, ok := spelling[key]; ok {
			changes[i].Target = name
		} else {
			spelling[key] = changes[i].Target
		}
	}
}

// checkFileSetTargets checks the repositories the FileSets write to, and
// reports each that fails as an error on its row; the other rows of names
// are done. It returns the repositories that fail, by lowercase name.
//
//   - FileSets conflict (fileset.Conflicts): two FileSets that leave one
//     file different would overwrite each other on every apply. With
//     --changed-since, the FileSets left out are compared too. The paths are
//     known only after sources and templates are expanded, so this is not in
//     validate.
//   - The repository is archived and repoChanges do not unarchive it first
//     (fileset.ArchivedErrors).
//
// Every row of names is reported, whatever the outcome, since the spinner
// waits for them.
func checkFileSetTargets(paths []string, parsed *manifest.ParseResult, repoChanges []repository.Change, fileChanges []fileset.Change, changedSince bool,
	opt manifest.ParseOptions, rows *planRows, names []string) (map[string]bool, error) {
	checked, docs := fileChanges, parsed.FileDocs
	if changedSince {
		extra, others, err := unplannedFileSetChanges(paths, parsed, fileChanges, opt)
		if err != nil {
			rows.checked(names, nil)
			return nil, err
		}
		checked = append(slices.Clone(fileChanges), extra...)
		spellTargetsAsManifests(checked, parsed.Repositories)
		docs = append(slices.Clone(docs), others.FileDocs...)
	}
	byName := make(map[string]error)
	for target, err := range fileset.Conflicts(checked, describeFileSet(docs)) {
		byName[strings.ToLower(target)] = err
	}
	unarchived := make(map[string]bool)
	for _, c := range repoChanges {
		if repository.IsUnarchive(c) {
			unarchived[strings.ToLower(c.Name)] = true
		}
	}
	for name, err := range fileset.ArchivedErrors(fileChanges, func(target string) bool { return unarchived[strings.ToLower(target)] }) {
		byName[name] = errors.Join(byName[name], err)
	}
	rows.checked(names, byName)
	conflicted := make(map[string]bool, len(byName))
	for name := range byName {
		conflicted[name] = true
	}
	return conflicted, nil
}

// withoutRepos returns the changes but those to the repositories of skip,
// named in lowercase.
func withoutRepos(repoChanges []repository.Change, fileChanges []fileset.Change, skip map[string]bool) ([]repository.Change, []fileset.Change) {
	if len(skip) == 0 {
		return repoChanges, fileChanges
	}
	repoChanges = slices.DeleteFunc(repoChanges, func(c repository.Change) bool { return skip[strings.ToLower(c.Name)] })
	fileChanges = slices.DeleteFunc(fileChanges, func(c fileset.Change) bool { return skip[strings.ToLower(c.Target)] })
	return repoChanges, fileChanges
}

// describeFileSet returns a function that names a FileSet by its Identity
// and the document of docs it was parsed from.
func describeFileSet(docs []*manifest.FileDocument) func(*manifest.FileSet) string {
	return func(fs *manifest.FileSet) string {
		for _, doc := range docs {
			if doc.Resource == fs {
				return fmt.Sprintf("%q (%s, document %d)", fs.Identity(), tildePath(doc.SourcePath), doc.DocIndex+1)
			}
		}
		return fmt.Sprintf("%q", fs.Identity())
	}
}

// createdRepos returns the repositories that the changes create.
func createdRepos(changes []repository.Change) map[string]bool {
	created := make(map[string]bool)
	for _, c := range changes {
		if c.Type == repository.ChangeCreate && c.Resource == manifest.ResourceRepository && c.Field == "repository" {
			created[c.Name] = true
		}
	}
	return created
}

// planNotes returns the notes on each repository: on the create of a new
// one, and on changes that let more deploy to an environment.
func planNotes(changes []repository.Change, repos []*manifest.Repository, deferred func(repo string) []string) map[string][]string {
	created := createdRepos(changes)
	byRepo := make(map[string][]repository.Change)
	for _, c := range changes {
		byRepo[c.Name] = append(byRepo[c.Name], c)
	}
	var out map[string][]string
	for _, r := range repos {
		name := r.Metadata.FullName()
		var notes []string
		if created[name] {
			notes = repository.CreateNotes(r)
		} else if deferred != nil {
			notes = slices.Clone(deferred(name))
		}
		notes = append(notes, repository.ChangeNotes(byRepo[name])...)
		if len(notes) > 0 {
			if out == nil {
				out = make(map[string][]string)
			}
			out[name] = notes
		}
	}
	return out
}
