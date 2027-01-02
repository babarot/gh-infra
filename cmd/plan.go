package cmd

import (
	"context"
	"errors"
	"os"
	"strings"
	"unicode"

	"github.com/spf13/cobra"

	"github.com/babarot/gh-infra/internal/infra"
	"github.com/babarot/gh-infra/internal/ui"
)

func newPlanCmd() *cobra.Command {
	var (
		repo          string
		ci            bool
		failOnUnknown bool
		showDiff      bool
		output        string
		changedSince  string
		detailedExit  bool
	)

	cmd := &cobra.Command{
		Use:   "plan [path...]",
		Short: "Show changes between desired state and current GitHub state",
		Long: "Show the changes apply would make: the differences between the manifests and the current GitHub state.\n" +
			"plan reads GitHub and changes nothing. With no path, it reads the manifests in the current directory.",
		Example: `  # Plan every manifest in the current directory
  gh infra plan

  # Plan one directory, for one repository
  gh infra plan repos/ --repo babarot/my-cli

  # Machine-readable plan, exiting 2 when there are changes
  gh infra plan -o json --detailed-exitcode`,
		RunE: func(cmd *cobra.Command, args []string) error {
			if err := checkRepoFlag(cmd); err != nil {
				return err
			}
			return runPlan(cmd.Context(), args, planCommandOptions{
				FilterRepo:       repo,
				CI:               ci,
				FailOnUnknown:    failOnUnknown,
				ShowDiff:         showDiff,
				Output:           output,
				ChangedSince:     changedSince,
				DetailedExitCode: detailedExit,
			})
		},
	}

	cmd.Flags().StringVarP(&repo, "repo", "r", "", "Target one repository only (owner/name)")
	cmd.Flags().BoolVar(&ci, "ci", false, "Exit with code 1 if changes are detected")
	cmd.Flags().BoolVar(&detailedExit, "detailed-exitcode", false, "Exit 2 if changes are detected, 1 on error, 0 otherwise")
	_ = cmd.Flags().MarkDeprecated("ci", "use --detailed-exitcode instead (exits 2 on changes, 1 on errors)")
	cmd.Flags().BoolVar(&failOnUnknown, "fail-on-unknown", false, "Error on YAML files with unknown Kind")
	cmd.Flags().BoolVar(&showDiff, "diff", false, "Show unified diff for FileSet file changes (prints full content)")
	cmd.Flags().StringVarP(&output, "output", "o", infra.OutputText, "Output format: text, json, or markdown")
	cmd.Flags().StringVar(&changedSince, "changed-since", "", "Only manifests changed since this git ref, with the local files they read (e.g. origin/main)")

	return cmd
}

type planCommandOptions struct {
	Paths         []string // as given on the command line, for the apply hint
	FilterRepo    string
	CI            bool
	FailOnUnknown bool
	ShowDiff      bool
	Output        string
	ChangedSince  string

	DetailedExitCode bool
}

func runPlan(ctx context.Context, paths []string, opts planCommandOptions) error {
	if err := infra.ValidateOutput(opts.Output, infra.OutputJSON, infra.OutputMarkdown); err != nil {
		return err
	}
	if opts.CI {
		ui.DisableStyles()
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
		DryRun:        true,
		ShowDiff:      opts.ShowDiff,
		Output:        opts.Output,
		ChangedSince:  opts.ChangedSince,
	})
	opts.Paths = paths
	return finishPlan(ctx, result, err, opts)
}

// applyCommand returns the apply command for what this plan covered: the
// same paths, --repo and --changed-since.
func applyCommand(opts planCommandOptions) string {
	return infraCommand("apply", opts.Paths, opts.FilterRepo, opts.ChangedSince)
}

// infraCommand returns a gh infra command line for verb over the same
// paths, --repo and --changed-since, quoted for a shell.
func infraCommand(verb string, paths []string, repo, changedSince string) string {
	args := []string{"gh", "infra", verb}
	for _, p := range paths {
		args = append(args, shellQuote(p))
	}
	if repo != "" {
		args = append(args, "--repo", shellQuote(repo))
	}
	if changedSince != "" {
		args = append(args, "--changed-since", shellQuote(changedSince))
	}
	return strings.Join(args, " ")
}

// shellQuote quotes s for a POSIX shell when it holds anything but letters,
// digits and the punctuation common in paths and git refs.
func shellQuote(s string) string {
	safe := func(r rune) bool {
		return unicode.IsLetter(r) || unicode.IsDigit(r) || strings.ContainsRune("-_./:@%+=,~^", r)
	}
	if s != "" && !strings.ContainsFunc(s, func(r rune) bool { return !safe(r) }) {
		return s
	}
	return "'" + strings.ReplaceAll(s, "'", `'\''`) + "'"
}

// finishPlan prints the machine-readable document and turns the outcome into
// the command's exit status. With --detailed-exitcode: 0 no changes, 1 error
// (including no manifests found), 2 changes. With the
// deprecated --ci: 1 for changes or errors. Otherwise 1 only for errors.
// An error always wins over changes. An interrupted plan exits 130 (SIGINT
// or Ctrl+C) or 143 (SIGTERM), with any of them.
func finishPlan(ctx context.Context, result *infra.PlanResult, err error, opts planCommandOptions) error {
	if err != nil {
		switch {
		case interrupted(ctx, err):
			return interruptedExit(ctx)
		case errors.Is(err, infra.ErrNoResources):
			// Already reported; an empty path is not "no changes".
			if err := writePlanDocument(result, opts); err != nil {
				return err
			}
			if opts.DetailedExitCode {
				return &ExitError{Code: 1}
			}
			return nil
		}
		return err
	}

	if err := writePlanDocument(result, opts); err != nil {
		return err
	}

	// A plan that skipped repositories is incomplete, so fail even when the
	// remaining repositories have no changes.
	if err := result.FailedTargetsError(); err != nil {
		return err
	}

	if !result.HasChanges {
		return nil
	}
	if opts.Output == infra.OutputText || opts.Output == "" {
		result.Printer().Summary("To apply, run: " + ui.Bold.Render(applyCommand(opts)))
	}
	switch {
	case opts.DetailedExitCode:
		return &ExitError{Code: 2}
	case opts.CI:
		return &ExitError{Code: 1}
	}
	return nil
}

// writePlanDocument prints the document of a machine-readable output, and
// nothing for text.
func writePlanDocument(result *infra.PlanResult, opts planCommandOptions) error {
	switch opts.Output {
	case infra.OutputJSON:
		return result.PlanDocument(opts.ShowDiff).Write(os.Stdout)
	case infra.OutputMarkdown:
		return result.PlanDocument(opts.ShowDiff).WriteMarkdown(os.Stdout)
	}
	return nil
}
