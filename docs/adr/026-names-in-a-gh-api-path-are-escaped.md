# ADR-026: Names in a gh api path are escaped, and a path gh could change is not run

## Status

Accepted

## Context

gh-infra calls the REST API with `gh api <path>`, and puts names from the
manifests and from GitHub into the path: labels, environments, branches,
files, directories, users, teams, apps.

`gh api` replaces `:owner`, `:repo`, `:branch` and `{owner}`, `{repo}`,
`{branch}` anywhere in the path with values of the repository of the current
directory. These are parts of valid names. The update of a label
`type:owner` went to the label `type` followed by the owner's name, and
the plan of a file `{repo}/x.md` compared it with another file. Nothing said
so when the other name existed. gh has no option that turns the replacement
off, but it leaves percent-escaped characters alone, and GitHub reads them as
the characters they stand for.

`url.PathEscape` escapes the braces and not the colon. File paths and
branches were not escaped at all, so a `#`, `?` or `%` in them cut or broke
the path as well.

## Decision

1. A name that a manifest or GitHub supplies goes into a `gh api` path only
   through the functions of [`internal/gh/path.go`](../../internal/gh/path.go),
   which escape the colon and the braces besides what a URL needs. A name is
   given to them as it is on GitHub, not escaped.
2. The runner refuses a `gh api` path that still has a colon or a brace, and
   does not run gh. A forgotten escape then fails instead of reading or
   writing the wrong place. The error is one of a request that was never sent,
   and is never read as a missing object.
3. The check refuses these characters wherever they stand, not only the words
   gh replaces today. A path that needs one, such as `<commit>:<directory>`,
   has it escaped.
4. The names of owners and repositories are not escaped: GitHub allows none of
   these characters in them. The check covers a manifest that has one anyway.

Rejected:

- Escaping at each call: the next call forgets it, and nothing tells.
- The check alone: valid names could not be used.
- The runner escaping what is left: it cannot tell a `#`, `?` or `%` of a
  name from one of the path.
- Checking with gh's own pattern: a word that a later gh replaces would go
  through.
- Running gh outside a Git repository: the names would fail instead, and with
  `GH_REPO` set they would still be replaced.
- Refusing such names in `validate`: they are valid on GitHub.

## Consequences

- A new call that puts a name in a path must escape it. A test that uses such
  a name finds a forgotten one.
- A fake GitHub in the tests reads a path as gh and GitHub do, the replacement
  included, and does not share code with the check.
- A name that a user wrote escaped, as in a URL, is read literally.
- The check covers the path only. gh also replaces the words in the values of
  `-F`, so a name must not go there; `-f` and a JSON body are safe.
