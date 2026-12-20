# ADR-013: The binary prints the agent skills unchanged

## Status

Accepted

## Context

gh-infra ships agent skills in [`skills/`](../../skills): Markdown written for
AI agents, which explains what the command help and the schema cannot. It
covers what a manifest leaves out, when a collection deletes, which kind to
use, and how to run plan and apply in CI. An agent reads them only after the
user installs them with `gh skill install babarot/gh-infra` or
`npx skills add babarot/gh-infra`.

Someone who asks an agent to run gh-infra often has not installed them. The
agent then has `--help` and `gh infra schema`. The schema says how to write a
manifest, but not what it means, so the agent proposes changes without
knowing, for example, that apply changes GitHub and should follow a reviewed
plan.

Installed skills, and the copy that `gh skill preview` fetches, come from the
default branch. They can be newer or older than the gh-infra the user runs.

## Decision

1. The binary embeds `skills/` and prints it with `gh infra skill`. The
   Markdown files are the only copy: the command prints them unchanged, and
   there is no second text written for the command. What the command adds
   to them only says how to reach the other files.
2. The command is named `skill`, after what it prints and after
   `gh skill install`, which installs the same files.
   - `docs` was rejected: the documentation site says the same things
     differently, for people, and a command of that name reads as the site.
   - `guide` was rejected: it hides that the text is a skill, and the link to
     `gh skill install`.
   - Help topics (`gh infra help <topic>`) were rejected: cobra registers a
     topic as a command, so each topic would also be a command at the top
     level.
3. The command reads no manifest and calls no API, as `schema` does.
4. A skill links only to the files in its own directory, so the printed text
   can be followed with the same command. The tests in
   [`skills/skills_test.go`](../../skills/skills_test.go) fail when a link
   leaves the directory or names a file that is not embedded, or when a
   skill or a reference on disk is not embedded.
5. The root help says where to read the skills, so an agent that starts
   from `--help` finds them.

## Consequences

- Adding or renaming a skill or a reference changes what the command
  prints, and users and agents may name them. Treat the skill and reference
  names as part of the command.
- A skill's text must stand without the install path or the repository
  around it.
- The embedded files are those of the commit the binary was built from. A
  fix to a skill reaches users who do not install the skills only with a
  release.
- `skills/` holds a Go package, so tools that install skills must keep
  ignoring files outside the skill directories. `gh skill install` copies
  only the skill directories.

## Not decided here

- Searching the skills from the command. They are small enough to list.
- A machine-readable list (`-o json`).
