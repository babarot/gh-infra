# ADR-010: Depend on a fork of goccy/go-yaml that fixes only YAML

## Status

Accepted

## Context

gh-infra reads and writes every manifest with goccy/go-yaml, and
[`internal/yamledit`](../../internal/yamledit) edits manifests in place on
top of its parser and printer. goccy/go-yaml has had no commit since
2026-04-07, and pull requests that fix bugs gh-infra hits wait without an
answer (#338):

- Printing a parsed file drops the white space before a line comment and the
  blank lines at the end of a document, so `import --into` moved every
  aligned comment in a manifest it wrote settings to.
- Strings such as `.inf`, `1e5` and `08542` are written unquoted, so
  `import` wrote values that gh-infra and other YAML tools read back as
  numbers (#334).
- An unquoted scalar in a string field is read as a number or a boolean
  first and then turned into a string: `1.10` became `"1.1"`, `010` became
  `"8"`, `True` became `"true"`.
- Token positions are off in some layouts, which made `SetLiteral` fail.

No other Go YAML library keeps a file's layout as well. Parsing and printing
63 real manifests unchanged moved 17 lines with goccy/go-yaml and about
3,000 with go.yaml.in/yaml v3 and v4, whose nodes also lack the end
positions `yamledit` needs.

gh-infra forked goccy/go-yaml once before, to call `BytesUnmarshaler` on
null values for deletion markers. [ADR-003](003-nullable-deletion-markers.md)
and [ADR-004](004-deletable-deletion-markers.md) rejected that, as it put
gh-infra's manifest semantics into a general YAML decoder.

## Decision

1. gh-infra depends on [babarot/go-yaml](https://github.com/babarot/go-yaml),
   a fork of goccy/go-yaml with the module path
   `github.com/babarot/go-yaml/v2`, and no longer on goccy/go-yaml. This is
   the lasting policy, not a stopgap until goccy/go-yaml merges the fixes.
2. The fork carries only changes that a user of goccy/go-yaml with no tie to
   gh-infra would want: each fixes the YAML spec (the 1.2 core schema), or a
   promise goccy/go-yaml makes as a library (what it writes reads back as
   the same value; a string gets a scalar's text as written; a token's
   position points at the token; printing a parsed file unchanged gives the
   file back). Each is one commit on top of goccy/go-yaml's `master`,
   explained and tested without gh-infra. Besides them, the fork has only
   the changes that make it a fork (the module path, its CI and README).
3. The fork takes in goccy/go-yaml's changes: when goccy/go-yaml moves, the
   fork's commits are moved onto it, and a fix goccy/go-yaml has made itself
   is dropped. The fork's fixes are not sent to goccy/go-yaml; contributing
   to it is not part of maintaining the fork.
4. gh-infra goes back to goccy/go-yaml only when goccy/go-yaml is active and
   maintained again, to the point that the fork is no longer needed: the
   fixes gh-infra relies on are there, and bugs reported there get fixed.
   One fix merged there is not enough.
5. What gh-infra needs beyond what point 2 allows stays in gh-infra: how manifests are
   written (quoting a label's color, and its name or description when other
   YAML tools would read it as a number), in-place editing in `yamledit`,
   validation and messages, and whether and how gh-infra users move over
   when a fix in the fork changes how a manifest is read. A fork change
   needed only for a gh-infra feature, like the one ADR-003 made, is not
   made.
6. gh-infra's own requirements on the library are its own tests, not the
   fork's: values that look like numbers or booleans survive `import` and a
   read back ([`internal/repository/roundtrip_test.go`](../../internal/repository/roundtrip_test.go)),
   an edit keeps the layout of the rest of the file
   ([`internal/yamledit/yamledit_test.go`](../../internal/yamledit/yamledit_test.go)),
   and how unquoted values are read and warned about
   ([`internal/manifest/unquoted_test.go`](../../internal/manifest/unquoted_test.go)).
   Moving to a new version of the fork, or away from it, has to keep them
   passing.
7. An unquoted value in a string field that YAML reads as a number or a
   boolean whose string form is not its text (`1.10`, not `2024`), which
   v0.23.0 and earlier may have read differently, is warned about by
   `validate` and `plan`
   ([`internal/manifest/unquoted.go`](../../internal/manifest/unquoted.go)).
   The value as written is what `plan` and `apply` use; the warning only
   says so, and quoting the value silences it.

## Alternatives

- Keep goccy/go-yaml and work around each bug in gh-infra. The printer bug
  could be avoided only by making `Set` and `Merge` edit bytes, and #334 by
  having gh-infra decide which strings YAML reads as numbers. Both move YAML
  rules into gh-infra, and the dependency would stay on a library nobody
  fixes.
- Move to go.yaml.in/yaml. It changes far more of a file's layout when
  printing, lacks the positions `yamledit` uses, and would mean rewriting the
  `UnmarshalYAML(func(any) error)` methods and `MapSlice` uses.
- Use the fork through a `replace` in `go.mod`. `go install
  github.com/babarot/gh-infra/cmd/gh-infra@latest` rejects a module with a
  `replace`.
- Keep the fork at `github.com/babarot/go-yaml` (v1). The module proxy
  already lists that path at upstream's versions, whose `go.mod` declares
  goccy/go-yaml, and they cannot be removed, so `@latest` and update tools
  would point at versions that do not build.

## Consequences

- babarot maintains the fork for as long as point 4 does not hold: changes
  to goccy/go-yaml, and security advisories filed against it, have to be
  brought in by hand. Dependabot matches
  advisories by module path and no longer reports goccy/go-yaml's to
  gh-infra.
- A manifest that converged with v0.23.0 or earlier can plan a change after
  the switch, where it relied on an unquoted value being read as a number
  or a boolean; for a label name with `reconcile.labels: authoritative`
  that is a create and a delete. `plan` shows it and `validate` warns, but
  nothing changes it back.
- Fixes stay in the fork alone, since none is sent to goccy/go-yaml, and
  each one is carried over every time goccy/go-yaml moves.
- A change wanted in the fork is first judged by point 2. If it fails, it
  goes in gh-infra, even when the fork would be the easier place.

## Not decided here

- Which of the fork's known round-trip limits (listed in its README) are
  fixed next.
