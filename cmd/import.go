package cmd

import (
	"context"
	"errors"
	"fmt"

	"github.com/spf13/cobra"

	"github.com/babarot/gh-infra/internal/infra"
	"github.com/babarot/gh-infra/internal/ui"
)

func newImportCmd() *cobra.Command {
	var (
		intoPath    string
		autoApprove bool
		fields      []string
	)

	cmd := &cobra.Command{
		Use:   "import <owner/repo> [owner/repo ...]",
		Short: "Export existing repository settings as YAML",
		Long: "Fetch current GitHub repository settings and output them as gh-infra YAML.\n" +
			"With --into, pull GitHub state back into existing local manifests.\n" +
			"When --into is used without specifying repositories, all repositories\n" +
			"defined in the manifests are targeted.",
		Example: `  # Write the settings of a repository as a new manifest
  gh infra import babarot/my-cli > repos/my-cli.yaml

  # Pull changes made on GitHub back into existing manifests
  gh infra import --into=repos/`,
		Args: cobra.ArbitraryArgs,
		RunE: func(cmd *cobra.Command, args []string) error {
			if autoApprove && intoPath == "" {
				return errors.New("--auto-approve requires --into")
			}
			if cmd.Flags().Changed("fields") {
				if cmd.Flags().Changed("into") {
					return errors.New("--fields cannot be used with --into")
				}
				if len(fields) == 0 {
					return errors.New("--fields requires at least one field")
				}
			}
			if intoPath != "" {
				return runImportInto(cmd.Context(), args, intoPath, autoApprove)
			}
			if len(args) == 0 {
				return fmt.Errorf("requires at least 1 arg when --into is not used")
			}
			return runImport(cmd.Context(), args, fields)
		},
	}

	cmd.Flags().StringSliceVar(&fields, "fields", nil,
		"Export only these spec fields (comma-separated, dotted paths supported)")
	cmd.Flags().StringVar(&intoPath, "into", "",
		"Pull GitHub state into existing local manifests (dir or file path)")
	cmd.Flags().BoolVar(&autoApprove, "auto-approve", false,
		"With --into, write the changes without asking, using the default action for each file")

	return cmd
}

func runImport(ctx context.Context, args, fields []string) error {
	runner, err := newRunner()
	if err != nil {
		return err
	}
	err = infra.Import(ctx, runner, args, fields)
	if err != nil {
		if interrupted(ctx, err) {
			return interruptedExit(ctx)
		}
		return err
	}
	return nil
}

func runImportInto(ctx context.Context, args []string, intoPath string, autoApprove bool) error {
	runner, err := newRunner()
	if err != nil {
		return err
	}
	diff, err := infra.ImportInto(ctx, runner, args, intoPath)
	if err != nil {
		if interrupted(ctx, err) {
			return interruptedExit(ctx)
		}
		return err
	}

	if !diff.Matched {
		return nil
	}

	if !diff.HasChanges() {
		if diff.HasWarnings() {
			diff.Printer().Message("\nNo changes to write. See the warnings above.")
			return diff.FailedTargetsError()
		}
		if len(diff.FailedTargets) > 0 {
			diff.Printer().Message("\nNo changes detected. Some repositories were skipped due to errors above.")
		} else {
			diff.Printer().Message("\nNo changes detected")
		}
		return diff.FailedTargetsError()
	}

	p := diff.Printer()

	ok, err := confirmImport(p, diff, autoApprove)
	// Ctrl+C at the prompt interrupts the run (ctx) without an error.
	if interrupted(ctx, err) {
		return interruptedExit(ctx)
	}
	if err != nil {
		return err
	}
	if !ok {
		return nil
	}

	// Writing local files is not stopped midway: an interrupt during it is
	// reported once everything is written.
	written, err := diff.Write()
	if err != nil {
		return err
	}
	if !written.Wrote() {
		p.Message("\n" + written.Summary())
	} else {
		p.Summary(written.Summary())
	}
	if ctx.Err() != nil {
		return interruptedExit(ctx)
	}
	// The repositories that were left out fail the command, although the
	// others were written, as for plan and apply.
	return diff.FailedTargetsError()
}

// confirmImport asks before writing, applying the file actions chosen in the
// diff viewer. With autoApprove it asks nothing and uses each file's default
// action, as confirming the viewer without changes would.
func confirmImport(p ui.Printer, diff importDiff, autoApprove bool) (bool, error) {
	fileEntries := diff.DiffEntries()
	if autoApprove {
		diff.ApplySelections(fileEntries)
		return true, nil
	}

	var ok bool
	var err error
	if len(fileEntries) > 0 {
		ok, err = p.ConfirmWithDiff("Apply import changes?", fileEntries)
		if err == nil {
			diff.ApplySelections(fileEntries)
		}
	} else {
		ok, err = p.Confirm("Apply import changes?")
	}
	if err != nil {
		return false, fmt.Errorf("import --into needs a terminal to confirm; use --auto-approve to write without asking: %w", err)
	}
	return ok, nil
}

// importDiff is the part of *infra.ImportDiff that confirmImport uses.
type importDiff interface {
	DiffEntries() []ui.DiffEntry
	ApplySelections([]ui.DiffEntry)
}
