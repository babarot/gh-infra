package cmd

import (
	"errors"
	"strings"

	"github.com/spf13/cobra"
)

// checkRepoFlag returns an error when --repo is given without a value, as
// --repo "$REPO" does when the variable is unset: taken as no filter, the
// command would cover every repository.
func checkRepoFlag(cmd *cobra.Command) error {
	f := cmd.Flags().Lookup("repo")
	if f.Changed && strings.TrimSpace(f.Value.String()) == "" {
		return errors.New("--repo is empty; give it as owner/name, or leave the flag out to target every repository")
	}
	return nil
}
