package repository

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"strings"
	"time"

	"github.com/babarot/gh-infra/internal/gh"
	"github.com/babarot/gh-infra/internal/manifest"
)

// GitHub creates the default labels of a new repository a few seconds after
// gh repo create returns (seen 2026-12: none right after it, all of them
// two to four seconds later), and none at all after a label with a default's
// name was created first (seen once). deleteDefaultLabels reads the labels
// until the ones the manifest does not declare stop changing.
var (
	// defaultLabelsPoll is the time between two reads.
	defaultLabelsPoll = time.Second
	// defaultLabelsSettledReads is how many reads in a row must find the
	// same undeclared labels: three reads, two seconds apart.
	defaultLabelsSettledReads = 3
	// defaultLabelsReads bounds the reads: twenty seconds.
	defaultLabelsReads = 21
)

// LabelDeletion is a label deleteDefaultLabels deleted, or failed to.
type LabelDeletion struct {
	Name string
	Err  error
}

// errDefaultLabelsOutsideCreate refuses the deletion in a repository this
// apply did not create: it deletes every label the manifest leaves out,
// which the plan shows as one change only for a repository GitHub has just
// made.
var errDefaultLabelsOutsideCreate = errors.New("GitHub's default labels are deleted only in a repository this apply created")

// errDefaultLabelsUnsettled is the result when GitHub was still creating
// labels when the wait ended: what was read is deleted, and the next plan
// shows the rest.
var errDefaultLabelsUnsettled = errors.New("GitHub was still creating its default labels; apply again to delete the rest")

// deleteDefaultLabels deletes the labels GitHub created in the repository
// this apply has just created that the manifest does not declare (compared
// in lower case, as GitHub does). It waits until they stop changing, deletes
// them, and reads once more to delete any that came in meanwhile. It deletes
// nothing when it finds none in twenty seconds: an organization can have no
// default labels, and the manifest can declare all of them.
func (p *Processor) deleteDefaultLabels(ctx context.Context, c Change, repo *manifest.Repository) ApplyResult {
	result := ApplyResult{Change: c}
	if !isNewRepository(ctx) {
		result.Err = errDefaultLabelsOutsideCreate
		return result
	}
	fullName := repo.Metadata.FullName()
	declared := make(map[string]bool, len(repo.Spec.Labels))
	for _, l := range repo.Spec.Labels {
		declared[strings.ToLower(l.Name)] = true
	}
	undeclared := func() ([]string, error) {
		names, err := p.listLabelNames(ctx, fullName)
		if err != nil {
			return nil, err
		}
		var out []string
		for _, n := range names {
			if !declared[strings.ToLower(n)] {
				out = append(out, n)
			}
		}
		slices.Sort(out)
		return out, nil
	}

	names, settled, err := p.waitForDefaultLabels(ctx, undeclared)
	if err != nil {
		result.Err = fmt.Errorf("read the labels of %s: %w", fullName, err)
		return result
	}
	deleted := make(map[string]bool)
	deleteAll := func(names []string) {
		for _, n := range names {
			if deleted[n] {
				continue
			}
			deleted[n] = true
			_, err := p.runner.RunOnce(ctx, nil, "label", "delete", n, "--repo", fullName, "--yes")
			result.LabelDeletions = append(result.LabelDeletions, LabelDeletion{Name: n, Err: wrapError(err, fullName, "label:"+n)})
		}
	}
	deleteAll(names)

	var errs []error
	if len(names) > 0 {
		// Two seconds without a change is what was seen; a creation that
		// paused longer shows up here.
		again, err := undeclared()
		if err != nil {
			errs = append(errs, fmt.Errorf("read the labels of %s again: %w", fullName, err))
		}
		deleteAll(again)
	}
	for _, d := range result.LabelDeletions {
		if d.Err != nil {
			errs = append(errs, fmt.Errorf("%s: %w", d.Name, d.Err))
		}
	}
	if !settled {
		errs = append(errs, errDefaultLabelsUnsettled)
	}
	result.Err = errors.Join(errs...)
	return result
}

// waitForDefaultLabels reads the undeclared labels until the same ones are
// read defaultLabelsSettledReads times in a row. A repository GitHub does not
// know yet reads as no labels. It returns what it read last, and whether it
// settled: no labels at the end of the wait settles as none.
func (p *Processor) waitForDefaultLabels(ctx context.Context, read func() ([]string, error)) ([]string, bool, error) {
	var last []string
	same := 0
	for i := 1; ; i++ {
		names, err := read()
		if err != nil {
			if !gh.IsRepoNotFound(err) {
				return nil, false, err
			}
			names = nil
		}
		if len(names) > 0 && slices.Equal(names, last) {
			same++
		} else {
			same = 1
		}
		last = names
		if len(names) > 0 && same >= defaultLabelsSettledReads {
			return names, true, nil
		}
		if i >= defaultLabelsReads {
			return names, len(names) == 0, nil
		}
		if err := p.sleep(ctx, defaultLabelsPoll); err != nil {
			return nil, false, err
		}
	}
}

// listLabelNames reads the names of the repository's labels through REST:
// GraphQL (gh label list) was seen returning only some of a new repository's
// labels while REST returned all of them.
func (p *Processor) listLabelNames(ctx context.Context, fullName string) ([]string, error) {
	out, err := p.runner.Run(ctx, "api", "repos/"+fullName+"/labels?per_page=100", "--paginate", "--jq", ".[].name")
	if err != nil {
		return nil, err
	}
	var names []string
	for line := range strings.SplitSeq(strings.TrimSpace(string(out)), "\n") {
		if line != "" {
			names = append(names, line)
		}
	}
	return names, nil
}
