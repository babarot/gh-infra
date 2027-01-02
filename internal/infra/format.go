package infra

import (
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"strings"

	"github.com/babarot/gh-infra/internal/fileset"
	"github.com/babarot/gh-infra/internal/manifest"
	"github.com/babarot/gh-infra/internal/repository"
	"github.com/babarot/gh-infra/internal/ui"
)

// printPlan prints repository and fileset changes grouped by repo name.
// FileSet changes for a repo are displayed after its repository changes.
func printPlan(p ui.Printer, repoChanges []repository.Change, fileChanges []fileset.Change, showDiff bool) {
	printPlanWithNotes(p, repoChanges, fileChanges, nil, nil, showDiff)
}

// printPlanWithNotes is printPlan with notes shown under each repository,
// such as what its create leaves to the next plan. unseen tells what apply
// does to a repository that the body does not show; nil leaves it out.
func printPlanWithNotes(p ui.Printer, repoChanges []repository.Change, fileChanges []fileset.Change, notes map[string][]string, unseen unseenFunc, showDiff bool) {
	blocks := planBlocks(repoChanges, fileChanges, notes, unseen, showDiff)
	ui.RenderPlanBlocks(p, ui.RewritePlanBlocks(blocks))
}

// unseenFunc returns what apply does to the repository name with the given
// changes that the plan body does not show.
type unseenFunc func(name string, repoChanges []repository.Change, fileChanges []fileset.Change) ui.Unseen

// unseenOf is the unseenFunc of a plan of repos: the spec values apply
// sends that the body summarizes, the file contents, and how the files are
// delivered, each as JSON. A part that cannot be read is the repository's
// name instead, so it always differs.
func unseenOf(repos []*manifest.Repository) unseenFunc {
	specs := make(map[string]manifest.RepositorySpec, len(repos))
	for _, r := range repos {
		specs[r.Metadata.FullName()] = r.Spec
	}
	return func(name string, repoChanges []repository.Change, fileChanges []fileset.Change) ui.Unseen {
		asJSON := func(v any, err error) string {
			b, jerr := json.Marshal(v)
			if err != nil || jerr != nil {
				return name
			}
			return string(b)
		}
		return ui.Unseen{
			Settings: asJSON(repository.ApplyInputs(specs[name], repoChanges), nil),
			Files:    asJSON(fileContents(fileChanges), nil),
			Delivery: asJSON(fileDeliveries(name, fileChanges)),
		}
	}
}

// fileContents is what changes write to a repository, without its name.
func fileContents(changes []fileset.Change) any {
	type content struct {
		Path, Type, Current, Desired, Mode, CurrentMode string
	}
	out := make([]content, len(changes))
	for i, c := range changes {
		out[i] = content{c.Path, string(c.Type), c.Current, c.Desired, c.Mode, c.CurrentMode}
	}
	return out
}

// fileDeliveries is how apply delivers changes to the repository name: per
// FileSet, the files it delivers and how, built as apply builds it
// (fileSetApplyArgs, and the via planned for the repository).
func fileDeliveries(name string, changes []fileset.Change) (any, error) {
	type delivery struct {
		fileset.Delivery
		NoCommits bool
		Paths     []string
	}
	var out []delivery
	index := make(map[*manifest.FileSet]int)
	for _, c := range changes {
		if i, ok := index[c.FileSet]; ok {
			out[i].Paths = append(out[i].Paths, c.Path)
			continue
		}
		index[c.FileSet] = len(out)
		var fsChanges []fileset.Change
		opts := fileset.ApplyOptions{}
		if c.FileSet != nil {
			fsChanges, opts = fileSetApplyArgs(c.FileSet, changes)
		}
		if c.Via != "" {
			opts.Via = c.Via
		}
		d, err := fileset.DeliveryFor(opts, name, fsChanges)
		if err != nil {
			return nil, err
		}
		out = append(out, delivery{d, c.NoCommits, []string{c.Path}})
	}
	return out, nil
}

// planBlocks builds a block of the plan body per repository with changes,
// in plan order. FileSet changes for a repository come after its
// repository changes.
func planBlocks(repoChanges []repository.Change, fileChanges []fileset.Change, notes map[string][]string, unseen unseenFunc, showDiff bool) []ui.PlanBlock {
	fileChanges = fileset.ForDisplay(fileChanges)
	// Build ordered list of unique repo names (preserving appearance order)
	seen := make(map[string]bool)
	var repoNames []string
	for _, c := range repoChanges {
		if c.Type == repository.ChangeNoOp {
			continue
		}
		if !seen[c.Name] {
			seen[c.Name] = true
			repoNames = append(repoNames, c.Name)
		}
	}
	for _, c := range fileChanges {
		if c.Type == fileset.ChangeNoOp {
			continue
		}
		if !seen[c.Target] {
			seen[c.Target] = true
			repoNames = append(repoNames, c.Target)
		}
	}

	// Index changes by repo name
	fileByTarget := make(map[string][]fileset.Change)
	for _, c := range fileChanges {
		if c.Type == fileset.ChangeNoOp {
			continue
		}
		fileByTarget[c.Target] = append(fileByTarget[c.Target], c)
	}
	repoByName := make(map[string][]repository.Change)
	for _, c := range repoChanges {
		if c.Type == repository.ChangeNoOp {
			continue
		}
		repoByName[c.Name] = append(repoByName[c.Name], c)
	}

	var blocks []ui.PlanBlock
	for _, name := range repoNames {
		rChanges := repoByName[name]
		fChanges := fileByTarget[name]

		b := ui.PlanBlock{
			Names:  []string{name},
			Icon:   ui.IconChange,
			Right:  changeCounts(rChanges, fChanges),
			Groups: repoChangesToDiffGroups(rChanges),
			Notes:  notes[name],
		}
		for _, c := range rChanges {
			if c.Type == repository.ChangeCreate && c.Field == "repository" {
				b.Icon, b.Right = ui.IconAdd, "will be created"
				break
			}
			if c.Type == repository.ChangeDelete && c.Field == "repository" {
				b.Icon, b.Right = ui.IconRemove, "will be destroyed"
				break
			}
		}
		for _, changes := range groupByFileSet(fChanges, func(c fileset.Change) *manifest.FileSet { return c.FileSet }) {
			b.Files = append(b.Files, fileBlock(changes, showDiff))
		}
		if unseen != nil {
			b.Unseen = unseen(name, rChanges, fChanges)
		}
		blocks = append(blocks, b)
	}
	return blocks
}

// groupByFileSet splits the items of one repository by their FileSet, in
// order of appearance. Apply delivers each FileSet on its own, with its own
// via, so the plan and the apply results show each on its own too.
func groupByFileSet[T any](items []T, fileSetOf func(T) *manifest.FileSet) [][]T {
	var groups [][]T
	index := make(map[*manifest.FileSet]int)
	for _, item := range items {
		fs := fileSetOf(item)
		i, ok := index[fs]
		if !ok {
			i = len(groups)
			index[fs] = i
			groups = append(groups, nil)
		}
		groups[i] = append(groups[i], item)
	}
	return groups
}

// fileBlock holds the changes one FileSet makes to one repository, which
// share how they are delivered.
func fileBlock(changes []fileset.Change, showDiff bool) ui.FileBlock {
	f := ui.FileBlock{Via: changes[0].Via}
	unsigned := false
	for _, c := range changes {
		added, removed := fileset.DiffStat(c.Current, c.Desired)
		f.Items = append(f.Items, fileChangeToItem(c, added, removed))
		diff := ""
		if showDiff {
			diff = fileDiff(c)
		}
		f.Diffs = append(f.Diffs, diff)
		unsigned = unsigned || c.ModeChanged()
	}
	if changes[0].NoCommits {
		f.Notes = append(f.Notes, fileset.NoCommitsNote)
	}
	if note := changes[0].PRBranchNote; note != "" {
		f.Notes = append(f.Notes, note)
	}
	if unsigned {
		f.Notes = append(f.Notes, "Changing file modes needs the Git Data API, so this commit will not be signed")
	}
	return f
}

// changeCounts describes a repository's changes for its header, such as
// "2 to create · 5 to update". It counts as the plan summary does, so the
// headers add up to the summary. fileChanges are as ForDisplay shows them.
func changeCounts(repoChanges []repository.Change, fileChanges []fileset.Change) string {
	rc, ru, rd := repository.CountChanges(repoChanges)
	fc, fu, fd := fileset.CountChanges(fileChanges)
	fm := fileset.CountMoves(fileChanges)
	var parts []string
	for _, n := range []struct {
		count int
		verb  string
	}{{rc + fc, "create"}, {ru + fu, "update"}, {rd + fd, "destroy"}, {fm, "move"}} {
		if n.count > 0 {
			parts = append(parts, fmt.Sprintf("%d to %s", n.count, n.verb))
		}
	}
	return strings.Join(parts, " · ")
}

// plannedRepos returns the repositories with changes, in plan order.
func plannedRepos(repoChanges []repository.Change, fileChanges []fileset.Change) []string {
	var names []string
	for _, c := range repoChanges {
		if c.Type != repository.ChangeNoOp {
			names = append(names, c.Name)
		}
	}
	for _, c := range fileChanges {
		if c.Type != fileset.ChangeNoOp {
			names = append(names, c.Target)
		}
	}
	return uniqueStrings(names)
}

const maxDiffLines = 500

// printFileDiff emits a colored unified diff block for a single file change.
func printFileDiff(p ui.Printer, c fileset.Change) {
	if diff := fileDiff(c); diff != "" {
		p.PrintDiffBlock(diff)
	}
}

// fileDiff returns the unified diff for a single file change, capped at
// maxDiffLines to prevent flooding, or "" when there is nothing to show.
// For creates, it diffs empty string against desired content.
// For deletes, it diffs current content against empty string.
// For updates, it diffs current against desired.
func fileDiff(c fileset.Change) string {
	var current, desired string
	switch c.Type {
	case fileset.ChangeCreate:
		desired = c.Desired
	case fileset.ChangeUpdate:
		current = c.Current
		desired = c.Desired
	case fileset.ChangeDelete:
		current = c.Current
	case fileset.ChangeMove:
		current, desired = c.Current, c.Desired
	default:
		return ""
	}
	diff := ui.GenerateDiff(current, desired, c.Path)
	if diff == "" {
		return ""
	}
	return ui.TruncateDiff(diff, maxDiffLines)
}

// printApplyResults prints apply results grouped by repo name,
// mirroring the hierarchical structure of PrintPlan.
func printApplyResults(p ui.Printer, repoResults []repository.ApplyResult, fileResults []fileset.ApplyResult) {
	// Build ordered list of unique repo names (preserving appearance order)
	seen := make(map[string]bool)
	var repoNames []string
	for _, r := range repoResults {
		name := r.Change.Name
		if !seen[name] {
			seen[name] = true
			repoNames = append(repoNames, name)
		}
	}
	for _, r := range fileResults {
		name := r.Change.Target
		if !seen[name] {
			seen[name] = true
			repoNames = append(repoNames, name)
		}
	}

	// Index results by repo name
	repoByName := make(map[string][]repository.ApplyResult)
	for _, r := range repoResults {
		repoByName[r.Change.Name] = append(repoByName[r.Change.Name], r)
	}
	fileByTarget := make(map[string][]fileset.ApplyResult)
	for _, r := range fileResults {
		fileByTarget[r.Change.Target] = append(fileByTarget[r.Change.Target], r)
	}

	for _, name := range repoNames {
		printRepoResults(p, name, repoByName[name], fileByTarget[name], nil)
	}
	p.SetColumnWidth(0)
}

// printRepoResults prints the results of one repository, then one line for
// held, the errors of changes not applied that are not listed one by one.
func printRepoResults(p ui.Printer, name string, repoResults []repository.ApplyResult, fileResults []fileset.ApplyResult, held []error) {
	// Compute column width for this group
	w := 0
	for _, r := range repoResults {
		// The deletion of GitHub's default labels is a long sentence:
		// its labels set the column, not its field.
		if repository.IsDefaultLabelsDeletion(r.Change) {
			for _, d := range r.LabelDeletions {
				w = max(w, len(d.Name))
			}
			continue
		}
		w = max(w, len(applyResultField(r.Change)))
	}
	for _, r := range fileResults {
		if len(r.Change.Path) > w {
			w = len(r.Change.Path)
		}
	}
	// One line per reason: a failure, then an interrupt, can leave changes out.
	var reasons []string
	heldBy := make(map[string]int)
	for _, err := range held {
		if heldBy[err.Error()]++; heldBy[err.Error()] == 1 {
			reasons = append(reasons, err.Error())
		}
	}
	for _, n := range heldBy {
		w = max(w, len(plural(n, "change")))
	}
	p.SetColumnWidth(w)

	icon := resultsIcon(repoResults, fileResults)
	if len(held) > 0 && icon == ui.IconSuccess {
		icon = ui.IconNotApplied
	}
	p.GroupHeader(icon, name)

	// Partition results into regular and groupable (Label, Milestone, Autolink)
	var regularResults []repository.ApplyResult
	groupedResults := make(map[string][]repository.ApplyResult)
	var groupResultOrder []string
	for _, r := range repoResults {
		if isGroupableResource(r.Change.Resource) {
			if _, seen := groupedResults[r.Change.Resource]; !seen {
				groupResultOrder = append(groupResultOrder, r.Change.Resource)
			}
			groupedResults[r.Change.Resource] = append(groupedResults[r.Change.Resource], r)
		} else {
			regularResults = append(regularResults, r)
		}
	}
	for _, r := range regularResults {
		field := applyResultField(r.Change)
		if r.Err != nil {
			p.PrintResult(ui.ResultItem{Icon: errorIcon(r.Err), Field: field, Detail: r.Err.Error()})
		} else {
			p.PrintResult(ui.ResultItem{Icon: ui.IconSuccess, Field: field, Detail: fmt.Sprintf("%sd", r.Change.Type)})
		}
	}
	for _, resource := range groupResultOrder {
		icon := ui.IconSuccess
		if !slices.ContainsFunc(groupedResults[resource], func(r repository.ApplyResult) bool { return !r.NotApplied() }) {
			icon = ui.IconNotApplied
		}
		p.SubGroupHeader(icon, strings.ToLower(resource)+"s")
		for _, r := range groupedResults[resource] {
			if repository.IsDefaultLabelsDeletion(r.Change) {
				printDefaultLabelsResult(p, r)
				continue
			}
			if r.Err != nil {
				p.PrintResult(ui.ResultItem{Icon: errorIcon(r.Err), Field: r.Change.Field, Detail: r.Err.Error(), Level: ui.IndentSub})
			} else {
				p.PrintResult(ui.ResultItem{Icon: ui.IconSuccess, Field: r.Change.Field, Detail: fmt.Sprintf("%sd", r.Change.Type), Level: ui.IndentSub})
			}
		}
	}

	for _, results := range groupByFileSet(fileResults, func(r fileset.ApplyResult) *manifest.FileSet { return r.Change.FileSet }) {
		printFileSetResults(p, results)
	}

	for _, reason := range reasons {
		p.PrintResult(ui.ResultItem{Icon: ui.IconNotApplied, Field: plural(heldBy[reason], "change"), Detail: reason})
	}
	p.GroupEnd()
}

// resultsIcon is the icon of a repository's results: a failure's if any
// failed, or else ○ if any was not applied.
func resultsIcon(repoResults []repository.ApplyResult, fileResults []fileset.ApplyResult) string {
	icon := ui.IconSuccess
	for _, r := range repoResults {
		if r.Err != nil && icon != ui.IconError {
			icon = errorIcon(r.Err)
		}
	}
	for _, r := range fileResults {
		if r.Err != nil && icon != ui.IconError {
			icon = errorIcon(r.Err)
		}
	}
	return icon
}

// printInterruptedResults prints, after the spinner of an interrupted apply,
// what its rows do not show: the results of the repositories in unfinished,
// whose rows only say that they were canceled, and of those with a change that
// failed or was not applied. The changes not applied are one line per
// repository, and the repositories nothing was tried for are one line in all.
func printInterruptedResults(p ui.Printer, repoResults []repository.ApplyResult, fileResults []fileset.ApplyResult, unfinished []string) {
	type results struct {
		repo       []repository.ApplyResult
		file       []fileset.ApplyResult
		notApplied []error
	}
	byName := make(map[string]*results)
	var names []string
	of := func(name string) *results {
		if byName[name] == nil {
			byName[name] = &results{}
			names = append(names, name)
		}
		return byName[name]
	}
	for _, r := range repoResults {
		if rs := of(r.Change.Name); r.NotApplied() {
			rs.notApplied = append(rs.notApplied, r.Err)
		} else {
			rs.repo = append(rs.repo, r)
		}
	}
	for _, r := range fileResults {
		if rs := of(r.Change.Target); isNotApplied(r.Err) {
			rs.notApplied = append(rs.notApplied, r.Err)
		} else {
			rs.file = append(rs.file, r)
		}
	}

	p.Separator()
	var untouched []string
	for _, name := range names {
		rs := byName[name]
		tried := len(rs.repo)+len(rs.file) > 0
		if !tried {
			untouched = append(untouched, name)
			continue
		}
		if len(rs.notApplied) == 0 && resultsIcon(rs.repo, rs.file) == ui.IconSuccess && !slices.Contains(unfinished, name) {
			continue // its row shows it
		}
		printRepoResults(p, name, rs.repo, rs.file, rs.notApplied)
	}
	if len(untouched) == 1 {
		printRepoResults(p, untouched[0], nil, nil, byName[untouched[0]].notApplied)
	} else if len(untouched) > 1 {
		changes := 0
		for _, name := range untouched {
			changes += len(byName[name].notApplied)
		}
		p.RepoGroupHeader(ui.IconNotApplied, untouched, plural(changes, "change")+" "+repository.ErrInterrupted.Error(), nil)
		p.GroupEnd()
	}
	p.SetColumnWidth(0)
}

// errorIcon is the icon of a result with an error: one that was not tried is
// not shown as a failure.
func errorIcon(err error) string {
	if isNotApplied(err) {
		return ui.IconNotApplied
	}
	return ui.IconError
}

// printFileSetResults prints what one FileSet applied to one repository: a
// line per file, then how they were delivered.
func printFileSetResults(p ui.Printer, results []fileset.ApplyResult) {
	var prURL string
	var commitStrategy string
	for _, r := range results {
		switch {
		case isNotApplied(r.Err):
			// Nothing was delivered, so there is no delivery to report.
			p.PrintResult(ui.ResultItem{Icon: ui.IconNotApplied, Field: r.Change.Path, Detail: r.Err.Error()})
			continue
		case r.Err != nil:
			p.PrintResult(ui.ResultItem{Icon: ui.IconError, Field: r.Change.Path, Detail: r.Err.Error()})
		case r.Skipped:
			// No commit was made, so there is no delivery method to report.
			p.PrintResult(ui.ResultItem{Icon: ui.IconSuccess, Field: r.Change.Path, Detail: "skipped (no content change on GitHub)"})
			continue
		default:
			p.PrintResult(ui.ResultItem{Icon: ui.IconSuccess, Field: r.Change.Path, Detail: fmt.Sprintf("%sd", r.Change.Type)})
		}
		if r.Via != "" {
			commitStrategy = r.Via
		}
		if r.PRURL != "" {
			prURL = r.PRURL
		}
	}
	if commitStrategy != "" {
		label := "via " + commitStrategy
		if prURL != "" {
			label += " → " + prURL
		}
		p.Detail(label)
	}
}

// printApplyFollowUps prints, after the spinner, what of an apply needs a
// hand: each failed change with its error, by repository, with one line for
// the changes not applied after it, and the pull requests opened. The spinner's rows already showed every repository's
// result, so nothing is printed when nothing failed and no pull request
// was opened.
func printApplyFollowUps(p ui.Printer, repoResults []repository.ApplyResult, fileResults []fileset.ApplyResult) {
	type failure struct{ field, err string }
	var names []string // repositories to mention, in result order
	seen := make(map[string]bool)
	failures := make(map[string][]failure)
	// By lowercase name: a FileSet can spell the repository its own way.
	notApplied := make(map[string][]error)
	noteNotApplied := func(name string, err error) {
		key := strings.ToLower(name)
		notApplied[key] = append(notApplied[key], err)
	}
	pullRequests := make(map[string][]string) // one per FileSet that opened one
	note := func(name string) {
		if !seen[name] {
			seen[name] = true
			names = append(names, name)
		}
	}
	for _, r := range repoResults {
		if r.NotApplied() {
			noteNotApplied(r.Change.Name, r.Err)
		} else if r.Err != nil {
			note(r.Change.Name)
			failures[r.Change.Name] = append(failures[r.Change.Name], failure{applyResultField(r.Change), r.Err.Error()})
		}
	}
	for _, r := range fileResults {
		switch {
		case isNotApplied(r.Err):
			noteNotApplied(r.Change.Target, r.Err)
		case r.Err != nil:
			note(r.Change.Target)
			failures[r.Change.Target] = append(failures[r.Change.Target], failure{r.Change.Path, r.Err.Error()})
		case r.PRURL != "":
			note(r.Change.Target)
			// Every file of a pull request has its URL.
			if urls := pullRequests[r.Change.Target]; !slices.Contains(urls, r.PRURL) {
				pullRequests[r.Change.Target] = append(urls, r.PRURL)
			}
		}
	}
	if len(names) == 0 {
		return
	}

	p.Separator()
	for _, name := range names {
		fs := failures[name]
		if len(fs) == 0 {
			continue
		}
		w := 0
		for _, f := range fs {
			w = max(w, len(f.field))
		}
		held := notApplied[strings.ToLower(name)]
		heldCount := plural(len(held), "change")
		if len(held) > 0 {
			w = max(w, len(heldCount))
		}
		p.SetColumnWidth(w)
		p.GroupHeader(ui.IconError, name)
		for _, f := range fs {
			p.PrintResult(ui.ResultItem{Icon: ui.IconError, Field: f.field, Detail: f.err})
		}
		if len(held) > 0 {
			p.PrintResult(ui.ResultItem{Icon: ui.IconNotApplied, Field: heldCount, Detail: held[0].Error()})
		}
		p.GroupEnd()
	}
	p.SetColumnWidth(0)
	var links []ui.PullRequestLink
	for _, name := range names {
		for _, url := range pullRequests[name] {
			links = append(links, ui.PullRequestLink{Name: name, URL: url})
		}
	}
	p.PullRequests(links)
}

// changeGroup represents either a single regular change (resource=="")
// or a batch of same-resource Label/Milestone changes.
type changeGroup struct {
	resource string // "" for regular, "Label"/"Milestone" for grouped
	changes  []repository.Change
}

// isGroupableResource returns true for resources that should be grouped
// under a sub-header (e.g. labels, milestones).
func isGroupableResource(resource string) bool {
	return resource == manifest.ResourceLabel || resource == manifest.ResourceMilestone || resource == manifest.ResourceAutolink
}

// groupRepoChanges partitions changes into groups, collapsing consecutive
// Label or Milestone changes into a single group while preserving order.
func groupRepoChanges(changes []repository.Change) []changeGroup {
	var groups []changeGroup
	for _, c := range changes {
		if isGroupableResource(c.Resource) {
			// Append to last group if same resource, else start new group
			if n := len(groups); n > 0 && groups[n-1].resource == c.Resource {
				groups[n-1].changes = append(groups[n-1].changes, c)
			} else {
				groups = append(groups, changeGroup{resource: c.Resource, changes: []repository.Change{c}})
			}
		} else {
			groups = append(groups, changeGroup{changes: []repository.Change{c}})
		}
	}
	return groups
}

// groupIcon returns the aggregate icon for a group of changes.
// If all are creates → "+", all deletes → "-", otherwise "~".
func groupIcon(changes []repository.Change) string {
	allCreate, allDelete := true, true
	for _, c := range changes {
		if c.Type != repository.ChangeCreate {
			allCreate = false
		}
		if c.Type != repository.ChangeDelete {
			allDelete = false
		}
	}
	switch {
	case allCreate:
		return ui.IconAdd
	case allDelete:
		return ui.IconRemove
	default:
		return ui.IconChange
	}
}

// repoChangesToDiffGroups converts repository.Change slice to the unified
// DiffGroup model for rendering. It reuses the existing groupRepoChanges logic.
func repoChangesToDiffGroups(changes []repository.Change) []ui.DiffGroup {
	grouped := groupRepoChanges(changes)
	var result []ui.DiffGroup

	for _, g := range grouped {
		if g.resource != "" {
			// Grouped sub-resource (labels, milestones)
			dg := ui.DiffGroup{
				Header: strings.ToLower(g.resource) + "s",
				Icon:   groupIcon(g.changes),
			}
			for _, c := range g.changes {
				if len(c.Details) > 0 {
					for _, child := range c.Details {
						item := changeToDiffItem(child)
						item.Field = c.Field + "." + child.Field
						dg.Items = append(dg.Items, item)
					}
				} else {
					dg.Items = append(dg.Items, changeToDiffItem(c))
				}
			}
			result = append(result, dg)
		} else {
			c := g.changes[0]
			if len(c.Details) > 0 {
				var icon string
				switch c.Type {
				case repository.ChangeCreate:
					icon = ui.IconAdd
				case repository.ChangeDelete:
					icon = ui.IconRemove
				default:
					icon = ui.IconChange
				}
				header := repoChangeGroupHeader(c)
				// A header that is the change's own field (features,
				// merge_strategy) is part of its children's path; a ruleset
				// or branch protection header names the item instead.
				dg := ui.DiffGroup{Header: header, Icon: icon, Path: header == c.Field}
				for _, child := range c.Details {
					dg.Items = append(dg.Items, changeToDiffItem(child))
				}
				result = append(result, dg)
			} else {
				result = append(result, ui.DiffGroup{
					Items: []ui.DiffItem{changeToDiffItem(c)},
				})
			}
		}
	}
	return result
}

func repoChangeGroupHeader(c repository.Change) string {
	if named, ok := namedItem(c); ok {
		return named
	}
	header := c.Field
	if s, ok := c.NewValue.(string); ok && s != "" {
		header = fmt.Sprintf("%s[%s]", c.Field, s)
	}
	return header
}

// namedItem names the item a change to a ruleset, branch protection rule or
// environment is for (`environment "production"`), taken from its resource
// (`Environment[production]`). Changes to other resources have none.
func namedItem(c repository.Change) (string, bool) {
	resource, key, ok := splitBracketResource(c.Resource)
	if !ok {
		return "", false
	}
	switch resource {
	case manifest.ResourceRuleset:
		return fmt.Sprintf("ruleset %q", key), true
	case manifest.ResourceBranchProtection:
		return fmt.Sprintf("branch protection %q", key), true
	case manifest.ResourceEnvironment:
		return fmt.Sprintf("environment %q", key), true
	case manifest.ResourceActionsPolicy:
		return fmt.Sprintf("actions policy %q", key), true
	}
	return "", false
}

// applyResultField is what an apply result's line shows for a change: the
// item's name, as the plan shows it, for a ruleset, branch protection rule
// or environment, and the change's field otherwise.
// printDefaultLabelsResult prints the deletion of GitHub's default labels:
// its line, with how many it deleted, then each label it deleted or failed
// to delete. An error that is not about one label (the labels could not be
// read, GitHub was still creating them) is on its line.
func printDefaultLabelsResult(p ui.Printer, r repository.ApplyResult) {
	deleted, failed := 0, 0
	for _, d := range r.LabelDeletions {
		if d.Err != nil {
			failed++
		} else {
			deleted++
		}
	}
	if r.NotApplied() {
		p.PrintResult(ui.ResultItem{Icon: ui.IconNotApplied, Field: r.Change.Field, Detail: r.Err.Error(), Level: ui.IndentSub})
		return
	}
	icon, detail := ui.IconSuccess, fmt.Sprintf("deleted %d", deleted)
	switch {
	case r.Err == nil && len(r.LabelDeletions) == 0:
		detail = "none found"
	case r.Err != nil:
		icon = ui.IconError
		var msgs []string
		if failed > 0 {
			msgs = append(msgs, fmt.Sprintf("%d failed", failed))
		}
		// The errors of single labels are on their own lines.
		for _, e := range unwrapJoined(r.Err) {
			if !labelDeletionError(r.LabelDeletions, e) {
				msgs = append(msgs, e.Error())
			}
		}
		if len(r.LabelDeletions) > 0 {
			msgs = append([]string{detail}, msgs...)
		}
		detail = strings.Join(msgs, "; ")
	}
	p.PrintResult(ui.ResultItem{Icon: icon, Field: r.Change.Field, Detail: detail, Level: ui.IndentSub})
	for _, d := range r.LabelDeletions {
		if d.Err != nil {
			p.PrintResult(ui.ResultItem{Icon: ui.IconError, Field: d.Name, Detail: d.Err.Error(), Level: ui.IndentDetail})
		} else {
			p.PrintResult(ui.ResultItem{Icon: ui.IconSuccess, Field: d.Name, Detail: "deleted", Level: ui.IndentDetail})
		}
	}
}

// unwrapJoined returns the errors errors.Join put together in err, or err.
func unwrapJoined(err error) []error {
	if j, ok := err.(interface{ Unwrap() []error }); ok {
		return j.Unwrap()
	}
	return []error{err}
}

// labelDeletionError reports whether e is the error of one of deletions.
func labelDeletionError(deletions []repository.LabelDeletion, e error) bool {
	for _, d := range deletions {
		if d.Err != nil && errors.Is(e, d.Err) {
			return true
		}
	}
	return false
}

func applyResultField(c repository.Change) string {
	if named, ok := namedItem(c); ok {
		return named
	}
	return c.Field
}

func splitBracketResource(resource string) (name, key string, ok bool) {
	prefix, rest, found := strings.Cut(resource, "[")
	if !found || !strings.HasSuffix(rest, "]") {
		return "", "", false
	}
	key = strings.TrimSuffix(rest, "]")
	if prefix == "" || key == "" {
		return "", "", false
	}
	return prefix, key, true
}

func changeToDiffItem(c repository.Change) ui.DiffItem {
	switch c.Type {
	case repository.ChangeCreate:
		return ui.DiffItem{Icon: ui.IconAdd, Field: c.Field, Value: c.NewValue}
	case repository.ChangeUpdate:
		return ui.DiffItem{Icon: ui.IconChange, Field: c.Field, Old: ui.FormatValue(c.OldValue), New: ui.FormatValue(c.NewValue)}
	case repository.ChangeDelete:
		return ui.DiffItem{Icon: ui.IconRemove, Field: c.Field, Value: c.OldValue}
	default:
		return ui.DiffItem{Field: c.Field}
	}
}

// repoFieldWidth returns the max field width across repo changes (for repo section alignment).
func repoFieldWidth(changes []repository.Change) int {
	w := 0
	for _, c := range changes {
		if len(c.Details) > 0 {
			for _, child := range c.Details {
				if len(child.Field) > w {
					w = len(child.Field)
				}
			}
		} else {
			if len(c.Field) > w {
				w = len(c.Field)
			}
		}
	}
	return w
}

// filePathWidth returns the max path width across file changes (for file section alignment).
func filePathWidth(changes []fileset.Change) int {
	w := 0
	for _, c := range changes {
		if len(c.Path) > w {
			w = len(c.Path)
		}
	}
	return w
}

// fileChangeToItem converts a fileset.FileChange to a ui.FileItem.
func fileChangeToItem(c fileset.Change, added, removed int) ui.FileItem {
	item := changeTypeToItem(c, added, removed)
	if c.ModeChanged() {
		item.OldMode = c.CurrentMode
		item.NewMode = c.Mode
	}
	return item
}

func changeTypeToItem(c fileset.Change, added, removed int) ui.FileItem {
	switch c.Type {
	case fileset.ChangeCreate:
		return ui.FileItem{Icon: ui.IconAdd, Path: c.Path, Added: added}
	case fileset.ChangeUpdate:
		return ui.FileItem{Icon: ui.IconChange, Path: c.Path, Added: added, Removed: removed}
	case fileset.ChangeDelete:
		return ui.FileItem{Icon: ui.IconRemove, Path: c.Path, Removed: removed}
	case fileset.ChangeMove:
		return ui.FileItem{Icon: ui.IconChange, Path: c.From + " " + ui.IconArrow + " " + c.Path + " (moved)", Added: added, Removed: removed}
	default:
		return ui.FileItem{Path: c.Path}
	}
}
