package cmd

import (
	"context"
	"errors"
	"os"

	"github.com/spf13/cobra"

	"github.com/babarot/gh-infra/internal/fileset"
	"github.com/babarot/gh-infra/internal/infra"
	"github.com/babarot/gh-infra/internal/ui"
)

func newApplyCmd() *cobra.Command {
	var (
		repo          string
		autoApprove   bool
		forceSecrets  bool
		failOnUnknown bool
		output        string
		changedSince  string
	)

	cmd := &cobra.Command{
		Use:   "apply [path...]",
		Short: "Apply desired state to GitHub",
		Long: "Change GitHub to match the manifests. apply shows the plan, asks for confirmation, and makes exactly the changes the plan shows.\n" +
			"Run plan first and review its changes. --auto-approve skips the confirmation and is meant for CI,\n" +
			"where the plan was reviewed on the pull request.",
		Example: `  # Show the plan, then apply it after confirmation
  gh infra apply repos/

  # In CI, after the plan was reviewed
  gh infra apply repos/ --auto-approve`,
		RunE: func(cmd *cobra.Command, args []string) error {
			if err := checkRepoFlag(cmd); err != nil {
				return err
			}
			return runApply(cmd.Context(), args, applyCommandOptions{
				FilterRepo:    repo,
				AutoApprove:   autoApprove,
				ForceSecrets:  forceSecrets,
				FailOnUnknown: failOnUnknown,
				Output:        output,
				ChangedSince:  changedSince,
			})
		},
	}

	cmd.Flags().StringVarP(&repo, "repo", "r", "", "Target one repository only (owner/name)")
	cmd.Flags().BoolVar(&autoApprove, "auto-approve", false, "Skip confirmation prompt")
	cmd.Flags().BoolVar(&forceSecrets, "force-secrets", false, "Always re-set all secrets (even if they already exist)")
	cmd.Flags().BoolVar(&failOnUnknown, "fail-on-unknown", false, "Error on YAML files with unknown Kind")
	cmd.Flags().StringVarP(&output, "output", "o", infra.OutputText, "Output format: text or json (json requires --auto-approve)")
	cmd.Flags().StringVar(&changedSince, "changed-since", "", "Only manifests changed since this git ref, with the local files they read (e.g. origin/main)")

	return cmd
}

type applyCommandOptions struct {
	FilterRepo    string
	AutoApprove   bool
	ForceSecrets  bool
	FailOnUnknown bool
	Output        string
	ChangedSince  string
}

func runApply(ctx context.Context, paths []string, opts applyCommandOptions) error {
	if err := infra.ValidateOutput(opts.Output, infra.OutputJSON); err != nil {
		return err
	}
	jsonOutput := opts.Output == infra.OutputJSON
	if jsonOutput && !opts.AutoApprove {
		return errors.New("--output json requires --auto-approve, since the confirmation prompt cannot be shown")
	}

	runner, err := newRunner()
	if err != nil {
		return err
	}
	result, err := infra.Plan(ctx, infra.PlanOptions{
		Runner:        runner,
		Paths:         paths,
		FilterRepo:    opts.FilterRepo,
		FailOnUnknown: opts.FailOnUnknown,
		ForceSecrets:  opts.ForceSecrets,
		DryRun:        false,
		Output:        opts.Output,
		ChangedSince:  opts.ChangedSince,
	})
	if err != nil {
		if interrupted(ctx, err) {
			return interruptedExit(ctx)
		}
		if errors.Is(err, infra.ErrNoResources) {
			if jsonOutput {
				return result.ApplyDocument(nil).Write(os.Stdout)
			}
			return nil
		}
		return err
	}

	if !result.HasChanges {
		if jsonOutput {
			if err := result.ApplyDocument(nil).Write(os.Stdout); err != nil {
				return err
			}
		} else {
			result.PrintAPIUsage()
		}
		return result.FailedTargetsError()
	}

	p := result.Printer()

	// Confirm
	if !opts.AutoApprove {
		shown := shownChanges(result.FileChanges)
		diffEntries := buildDiffEntries(shown)
		confirmed, err := p.ConfirmWithDiff(result.ConfirmTitle(), diffEntries)
		// Ctrl+C at the prompt interrupts the run (ctx) without an error.
		if interrupted(ctx, err) {
			return interruptedExit(ctx)
		}
		if err != nil {
			return err
		}
		if !confirmed {
			p.Message("Apply canceled.")
			return nil
		}
		applySkipSelections(result.FileChanges, shown, diffEntries)
	}

	outcome, err := infra.Apply(ctx, result, infra.ApplyOptions{
		Stream:      ui.OutputMode() == "stream" && !jsonOutput,
		PlanCommand: infraCommand("plan", paths, opts.FilterRepo, opts.ChangedSince),
	})
	if jsonOutput {
		if werr := result.ApplyDocument(outcome).Write(os.Stdout); werr != nil {
			return werr
		}
	}
	if err != nil && interrupted(ctx, err) {
		// Not a success, even when every change was applied before it.
		return interruptedExit(ctx)
	}
	if err != nil {
		return err
	}

	// Repositories that could not be planned were not applied either.
	return result.FailedTargetsError()
}

// shownChanges returns the changes the diff viewer lists: as the plan shows
// them, so a move is one change.
func shownChanges(changes []fileset.Change) []fileset.Change {
	var shown []fileset.Change
	for _, c := range fileset.ForDisplay(changes) {
		if c.Type != fileset.ChangeNoOp {
			shown = append(shown, c)
		}
	}
	return shown
}

// applySkipSelections writes skip selections from the diff viewer back to
// changes, so that what was skipped is not applied. entries are what
// buildDiffEntries returned for shown.
func applySkipSelections(changes, shown []fileset.Change, entries []ui.DiffEntry) {
	for i, e := range entries {
		if e.Action == "skip" {
			fileset.Skip(changes, shown[i])
		}
	}
}

// buildDiffEntries returns the diff viewer's entry for each of shown, in the
// same order.
func buildDiffEntries(shown []fileset.Change) []ui.DiffEntry {
	entries := make([]ui.DiffEntry, 0, len(shown))
	for _, c := range shown {
		var icon string
		switch c.Type {
		case fileset.ChangeCreate:
			icon = ui.IconAdd
		case fileset.ChangeUpdate, fileset.ChangeMove:
			icon = ui.IconChange
		case fileset.ChangeDelete:
			icon = ui.IconRemove
		}
		entries = append(entries, ui.DiffEntry{
			Path:           c.Path,
			From:           c.From,
			Target:         c.Target,
			Icon:           icon,
			Current:        c.Current,
			Desired:        c.Desired,
			Action:         "apply",
			DefaultAction:  "apply",
			AllowedActions: []string{"apply", "skip"},
		})
	}
	return entries
}
