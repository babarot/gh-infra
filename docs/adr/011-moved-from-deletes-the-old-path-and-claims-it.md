# ADR-011: moved_from deletes the old path and claims it

## Status

Accepted

## Context

Renaming a file a FileSet manages left the old one behind: changing `path`
writes the new path, and nothing deletes the old. The only way to delete a
file was `reconcile: authoritative` on a directory source, which deletes
every file in the directory that the FileSet does not declare, including
files the repository keeps for itself. For a workflow, both copies ran until
someone removed the old one by hand.

#378 added `moved_from` to a file entry: the path the entry wrote before.
FileSets are applied to many repositories that move at different times, so
the old path exists in some and not in others, and a manifest keeps
`moved_from` until every repository has moved.

## Decision

1. Where the old path exists, plan deletes it as a change of the same entry,
   and `apply` delivers the delete with the write to `path`, in one commit
   (`via: push`) or one pull request (`via: pull_request`). A repository
   never has both files, and never neither.
2. The delete does not depend on the entry's `reconcile`. It is made under
   `additive` and under `create_only`, including when `create_only` leaves an
   existing `path` alone. `reconcile` says what to do with the content at
   `path`; `moved_from` says the old path must go, and a rename that kept the
   old file would leave both, which is the problem it exists to solve.
3. While a manifest declares `moved_from`, the old path is claimed as a path
   that must be absent in that repository, whether it exists now or not:
   - The same FileSet writing it, or moving it away from two entries, is an
     error at plan.
   - Another FileSet writing it to the same repository is a conflict, also
     when that FileSet is not planned (`--changed-since`).
   - Two FileSets moving the same path away do not conflict: both ask for it
     to be absent.
4. `moved_from` is for a single file. It is an error on a directory source.

The guarantees are checked by
[moved_from_test.go](../../internal/fileset/moved_from_test.go). The
user-facing description is in
[reconcile.mdx](../../docs/src/content/docs/resources/file/reconcile.mdx).

## Alternatives

- `reconcile: authoritative`. It deletes every undeclared file in the
  directory, not the one renamed, and does not apply to a single file.
- Leave the old path alone under `create_only`. The repository would keep
  both files, and the old one is not the content `create_only` hands over to
  the repository.
- Claim the old path only while it exists. Once one FileSet deleted it,
  another could write it again, and the next plan would delete it again:
  `apply` would not converge.

## Consequences

- A path in a `moved_from` cannot be written by any FileSet to that
  repository until the `moved_from` is removed. Reusing an old path means
  removing `moved_from` first, once every repository has moved.
- Each plan reads the old path in every repository the entry targets for as
  long as `moved_from` is declared.
- A later way of deleting files, or a new `reconcile` mode, must not stop or
  duplicate a `moved_from` delete, and must treat the old path as claimed.

## Not decided here

- Whether the manifest should have a general way to delete a path that is not
  a rename.
- Whether an override can drop an inherited `moved_from`. Today an empty value
  inherits it.
