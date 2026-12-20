---
title: skill
sidebar:
  order: 5
---

Print the agent skills bundled with gh-infra.

```bash
gh infra skill [name] [reference]
```

The [agent skills](https://github.com/babarot/gh-infra/tree/main/skills) explain gh-infra to an AI agent: which kind to use, how each field behaves, what each command does, and how to run gh-infra in CI. They are built into the binary, so they always match the installed version. The command only prints them. To have an agent load them on its own, install them with `gh skill install babarot/gh-infra` (see the [README](https://github.com/babarot/gh-infra#agent-skills-optional)).

An agent that has not installed the skills can still find this command in `gh infra --help` and read what it needs. It does not contact GitHub.

| Command | Prints |
|---|---|
| `gh infra skill` | Each skill with its description and the names of its references |
| `gh infra skill <name>` | The skill's `SKILL.md` as it is, then how to read its references |
| `gh infra skill <name> <reference>` | One reference. Takes the name (`labels`) or the link in `SKILL.md` (`./references/labels.md`) |
| `gh infra skill --all` | Every `SKILL.md` and reference, each after a `==> <path> <==` line |

## Examples

```bash
# List the skills
gh infra skill

# Read how labels are written and reconciled
gh infra skill repository-manifest
gh infra skill repository-manifest labels
```
