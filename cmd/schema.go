package cmd

import (
	"github.com/spf13/cobra"

	"github.com/babarot/gh-infra/internal/manifest"
)

// newSchemaCmd prints the JSON Schema of the manifests. It reads no
// manifest and calls no API, so it prints only the schema, like --version.
func newSchemaCmd() *cobra.Command {
	return &cobra.Command{
		Use:   "schema",
		Short: "Print the JSON Schema of the manifests",
		Long: "Print the JSON Schema (draft-07) of the manifest kinds, for editors such as yaml-language-server and for agents that write manifests.\n" +
			"It matches this version of gh-infra. validate checks what the schema cannot.",
		Example: `  # Point yaml-language-server at the schema
  gh infra schema > gh-infra.schema.json`,
		Args: cobra.NoArgs,
		RunE: func(cmd *cobra.Command, args []string) error {
			s, err := manifest.Schema()
			if err != nil {
				return err
			}
			_, err = cmd.OutOrStdout().Write(s)
			return err
		},
	}
}
