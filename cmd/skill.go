package cmd

import (
	"errors"
	"fmt"
	"io"
	"strings"

	"github.com/spf13/cobra"

	"github.com/babarot/gh-infra/skills"
)

// newSkillCmd prints the agent skills embedded in the binary. Like schema,
// it reads no manifest and calls no API, so it prints only the skills.
func newSkillCmd() *cobra.Command {
	var all bool
	cmd := &cobra.Command{
		Use:   "skill [name] [reference]",
		Short: "Print the agent skills that explain how to use gh-infra",
		Long: "Print the agent skills bundled with this version of gh-infra: how to write manifests, what each command does,\n" +
			"and how to run gh-infra in CI. They are written for AI agents, and only printed here; to have an agent load\n" +
			"them on its own, install them with \"gh skill install babarot/gh-infra\".\n\n" +
			"With no argument, it lists the skills and their references.",
		Example: `  # List the skills
  gh infra skill

  # Print a skill, then one of its references
  gh infra skill repository-manifest
  gh infra skill repository-manifest labels

  # Print every skill and reference
  gh infra skill --all`,
		Args: cobra.MaximumNArgs(2),
		ValidArgsFunction: func(cmd *cobra.Command, args []string, toComplete string) ([]string, cobra.ShellCompDirective) {
			return completeSkill(args), cobra.ShellCompDirectiveNoFileComp
		},
		RunE: func(cmd *cobra.Command, args []string) error {
			w := cmd.OutOrStdout()
			switch {
			case all && len(args) > 0:
				return errors.New("--all takes no arguments")
			case all:
				return printAllSkills(w)
			case len(args) == 0:
				return printSkillList(w)
			}
			s, err := skills.Get(args[0])
			if err != nil {
				return err
			}
			if len(args) == 2 {
				body, err := s.ReadReference(args[1])
				if err != nil {
					return err
				}
				_, err = w.Write(body)
				return err
			}
			body, err := s.Read()
			if err != nil {
				return err
			}
			if _, err := w.Write(body); err != nil {
				return err
			}
			if len(s.References) > 0 {
				_, err = fmt.Fprintf(w, "\nReferences of this skill: %s\nRead one with: gh infra skill %s <reference>\n",
					strings.Join(s.References, ", "), s.Name)
			}
			return err
		},
	}
	cmd.Flags().BoolVar(&all, "all", false, "Print every skill and reference")
	return cmd
}

func printSkillList(w io.Writer) error {
	list, err := skills.List()
	if err != nil {
		return err
	}
	var b strings.Builder
	b.WriteString("Agent skills for this version of gh-infra:\n")
	for _, s := range list {
		fmt.Fprintf(&b, "\n%s\n", s.Name)
		writeIndented(&b, s.Description)
		if len(s.References) > 0 {
			writeIndented(&b, "References: "+strings.Join(s.References, ", "))
		}
	}
	b.WriteString("\nRead a skill:      gh infra skill <name>\n")
	b.WriteString("Read a reference:  gh infra skill <name> <reference>\n")
	b.WriteString("Read everything:   gh infra skill --all\n")
	b.WriteString("Install for an agent to load on its own: gh skill install babarot/gh-infra\n")
	_, err = io.WriteString(w, b.String())
	return err
}

// skillListWidth is where the list wraps. It does not follow the terminal,
// so the output is the same for a person and for an agent reading a pipe.
const skillListWidth = 80

// writeIndented writes text indented by two spaces, wrapped at word
// boundaries to skillListWidth.
func writeIndented(b *strings.Builder, text string) {
	const indent = "  "
	line := indent
	for word := range strings.FieldsSeq(text) {
		if line != indent && len(line)+1+len(word) > skillListWidth {
			b.WriteString(line + "\n")
			line = indent
		}
		if line != indent {
			line += " "
		}
		line += word
	}
	b.WriteString(line + "\n")
}

// printAllSkills prints every SKILL.md and reference, each under a line
// naming its file, as head does for several files.
func printAllSkills(w io.Writer) error {
	list, err := skills.List()
	if err != nil {
		return err
	}
	first := true
	section := func(name string, body []byte) error {
		if !first {
			if _, err := io.WriteString(w, "\n"); err != nil {
				return err
			}
		}
		first = false
		if _, err := fmt.Fprintf(w, "==> %s <==\n", name); err != nil {
			return err
		}
		_, err := w.Write(body)
		return err
	}
	for _, s := range list {
		body, err := s.Read()
		if err != nil {
			return err
		}
		if err := section(s.Name+"/SKILL.md", body); err != nil {
			return err
		}
		for _, r := range s.References {
			body, err := s.ReadReference(r)
			if err != nil {
				return err
			}
			if err := section(s.Name+"/references/"+r+".md", body); err != nil {
				return err
			}
		}
	}
	return nil
}

func completeSkill(args []string) []string {
	switch len(args) {
	case 0:
		list, err := skills.List()
		if err != nil {
			return nil
		}
		out := make([]string, 0, len(list))
		for _, s := range list {
			out = append(out, s.Name)
		}
		return out
	case 1:
		s, err := skills.Get(args[0])
		if err != nil {
			return nil
		}
		return s.References
	}
	return nil
}
