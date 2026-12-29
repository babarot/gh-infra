package cmd

import (
	"context"
	"fmt"

	"github.com/spf13/cobra"

	"github.com/babarot/gh-infra/internal/fileset"
	"github.com/babarot/gh-infra/internal/manifest"
	"github.com/babarot/gh-infra/internal/ui"
)

func newValidateCmd() *cobra.Command {
	var failOnUnknown bool

	cmd := &cobra.Command{
		Use:   "validate [path...]",
		Short: "Validate YAML syntax and schema",
		Long: "Check the manifests without reading the repositories on GitHub: YAML syntax, the schema, and rules the schema cannot express.\n" +
			"It calls GitHub only to fetch file sources given as github://. With no path, it reads the manifests in the current directory.",
		Example: `  gh infra validate repos/ files/`,
		RunE: func(cmd *cobra.Command, args []string) error {
			err := runValidate(cmd.Context(), args, failOnUnknown)
			if interrupted(cmd.Context(), err) {
				return interruptedExit(cmd.Context())
			}
			return err
		},
	}

	cmd.Flags().BoolVar(&failOnUnknown, "fail-on-unknown", false, "Error on YAML files with unknown Kind")

	return cmd
}

func runValidate(ctx context.Context, args []string, failOnUnknown bool) error {
	paths, err := manifest.ResolvePaths(args)
	if err != nil {
		return err
	}

	p := ui.NewStandardPrinter()

	runner, err := newRunner()
	if err != nil {
		return err
	}
	sourceResolver := manifest.NewSourceResolver(func(ctx context.Context, args ...string) ([]byte, error) {
		return runner.Run(ctx, args...)
	})

	parsed := &manifest.ParseResult{}
	for _, path := range paths {
		result, err := manifest.ParseAll(path, manifest.ParseOptions{
			FailOnUnknown: failOnUnknown,
			Resolver:      sourceResolver,
			Context:       ctx,
		})
		if err != nil {
			return err
		}
		parsed.Merge(result)
	}
	if err := parsed.Validate(); err != nil {
		return err
	}
	if err := manifest.CheckSecretRefs(parsed.Repositories); err != nil {
		return err
	}
	for _, fs := range parsed.FileSets {
		for _, target := range fs.Spec.Repositories {
			if err := fileset.CheckFiles(fs, target); err != nil {
				return err
			}
			if err := fileset.CheckMessages(fs, target, nil); err != nil {
				return err
			}
		}
	}

	// Print deprecation warnings
	for _, w := range parsed.Warnings {
		p.Warning("warning", w)
	}

	p.Success("Valid", fmt.Sprintf("%d repositories, %d filesets defined", len(parsed.Repositories), len(parsed.FileSets)))
	for _, r := range parsed.Repositories {
		p.Message("  - Repository: " + r.Metadata.FullName())
	}
	for _, fs := range parsed.FileSets {
		p.Message(fmt.Sprintf("  - FileSet: %s (%d files → %d repositories)", fs.Metadata.Owner, len(fs.Spec.Files), len(fs.Spec.Repositories)))
	}
	return nil
}
