# ADR-018: import writes only manifests that read back as meant

## Status

Accepted
Partly replaced by ADR-024

## Context

`import --into` edits manifests in place, by changing the parsed YAML and
printing it. For some files and values the printed file was not the old one
with the new value in it: it could not be parsed, had lost its last
documents, or had another value in a place nobody edited. import wrote it,
reported success, and the next apply acted on it. A repository whose document
was gone left management without any message.

The causes known today are mostly bugs of the YAML library, which are fixed in
its fork ([ADR-010](010-depend-on-go-yaml-fork.md)). The next one is not known,
and a user has no reason to check a file that import says it updated.

## Decision

1. An edit of a manifest is used only after it was read back and found right:
   the edited value is the intended one, and every other value and document is
   as before. [`internal/yamledit`](../../internal/yamledit) checks this for
   its edits itself, so no caller can leave it out. An edit that replaces only
   the bytes of one value has to check that value alone, and is refused
   when an alias reads that value too.
2. The check does not share the assumptions of what it checks. It splits the
   file into documents as the manifest parser does, not as the YAML library
   does, and it takes the intended value from the value itself, not from the
   text that was written for it.
3. What fails the check is not written and not worked around: import leaves the
   manifest's own value, and says in the plan what was left out and why. The
   rest is imported, one setting being the unit, and the exit code is that of a
   successful import, as for a setting that cannot be read.
4. A file change whose way of writing fails is skipped. import does not choose
   another way for the user, since writing a shared source changes other
   repositories.
5. No file is written before every edit of the run has been made.

[`internal/importer/unwritable_test.go`](../../internal/importer/unwritable_test.go)
and [`internal/yamledit/check_test.go`](../../internal/yamledit/check_test.go)
guard these rules.

## Alternatives

- Fixing the known causes only: the damage is silent, so the next cause would
  again be found by a user whose repository is no longer managed.
- Comparing the number of documents the YAML library sees before and after: it
  sees the same number when it drops the same documents twice.
- Leaving out the whole file when one setting fails: one variable with a line
  break would block every other setting in the file, and what is written has
  been checked in either case.
- Writing content that an alias reads too, since the anchor is where it
  belongs: another file changes with it, and import does not show that.
- Checking only when the files are written: the plan would show changes that
  are then not made.
- Printing only the edited document and keeping the bytes of the others: this
  hides two of the known bugs for other documents, not for the edited one.

## Consequences

- An edit can be refused although the file it makes would be harmless, since
  the check follows how the manifest parser reads a file. That parser reads a
  block scalar at the end of a document that another one follows without its
  last line break, so adding or removing a key after it is refused.
- The check compares values, and does not run the manifest parser's own rules.
  What that parser refuses in valid YAML, such as a key that a merge key gives
  too, the edit itself has to refuse.
- A new kind of edit in `yamledit` has to say what the document should hold
  afterwards.
- When a bug of the YAML library is fixed in the fork, the tests that expect a
  refusal because of it have to expect the value instead.

## Not decided here

- Whether import should end with another exit code when something was left out,
  for what cannot be read and what cannot be written alike.
