# Template Safety

## Reverse Mapping

Template-backed files are not compared as raw template text.

gh-infra:

1. renders the local template for the target repository
2. compares rendered content with the GitHub file
3. if they differ, attempts to reconstruct safe local source while preserving placeholders

This is for `write`. `patch` is made against the rendered content, so it works for any template.

## Importable Cases

Usually safe:

- literal version bumps near preserved placeholders
- punctuation or neighboring text changes around placeholder-backed values

## Cases Without `write`

Unsafe, so `write` is not offered (shared content and entries with `patches:` default to `patch`; a local source of one repository is skipped by default, with `patch` on `Tab`; inline content of one repository and files of a directory source are hard-skipped):

- placeholder-derived lines were removed entirely
- placeholder-derived content was rewritten ambiguously, or its value could be in more than one place
- the remote file has `<%` in it (also for a file that is not a template)
- the template uses structure gh-infra cannot safely reverse

## Decision Rule

- if the remote file still clearly matches the local template shape, `write` is possible
- if the remote file no longer resembles the template structure, expect `patch` or a skip
