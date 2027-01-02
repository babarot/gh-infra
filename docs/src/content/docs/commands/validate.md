---
title: validate
sidebar:
  order: 1
---

Check YAML syntax and schema without reading the repositories on GitHub. GitHub is called only to fetch file sources given as `github://`.

```bash
gh infra validate [path...]
```

## Path

One or more paths can be given. When multiple paths are provided, manifests from all paths are validated together.

| Argument | Example | Behavior |
|----------|---------|----------|
| *(none)* or `.` | `gh infra validate` | All `*.yaml` / `*.yml` in the current directory |
| File | `gh infra validate repos/my-cli.yaml` | That file only |
| Directory | `gh infra validate repos/` | All `*.yaml` / `*.yml` directly under it (subdirectories are ignored) |
| Multiple | `gh infra validate repos/ files/` | Manifests from all listed paths combined |

Overlapping paths (e.g., `.` and `./repos/`) are rejected to prevent duplicate processing.

Checks that span manifests run on the combined set:

- A repository declared twice is rejected (see [One manifest per repository](../../resources/repository/#one-manifest-per-repository)).
- Two `pull_request` FileSets that would use the same branch on one repository are rejected (see [Pull request branch](../../resources/file/delivery/#pull-request-branch)).

Values GitHub does not accept, such as a label color that is not 6 hexadecimal digits or a file path that starts with `/`, are errors too. The page of each resource has its rules.

Files are rendered as `plan` renders them, templates and [patches](../../resources/file/patches/#error-handling) included, so a patch that does not apply is found here. What would not take effect as written is an error too: an entry of `files` without `content` or `source` (write `content: ""` for an empty file), a source directory without files, or a patch without changes.

The references in secret values are checked for their form, not for whether the variables are set (see [Secrets](../../resources/repository/secrets-variables/#secrets)).

YAML files that are not gh-infra manifests are silently skipped, whether they hold a mapping, a list or something else. A list with a gh-infra manifest in it is an error, since a manifest is a document of its own. Use `--fail-on-unknown` to treat every such file as an error.

## Flags

| Flag | Description |
|------|-------------|
| `--fail-on-unknown` | Error on YAML files with unknown Kind (default: silently skip) |

## Examples

```bash
# Validate all files in a directory
gh infra validate ./repos/

# Validate multiple directories at once
gh infra validate ./repos/ ./files/

# Validate a single file
gh infra validate ./repos/my-cli.yaml
```

Exits with code 0 if all files are valid, non-zero otherwise.
