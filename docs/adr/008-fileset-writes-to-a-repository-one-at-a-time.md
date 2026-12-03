# ADR-008: FileSets write to a repository one at a time

## Status

Accepted

## Context

Several FileSets can target one repository: a FileSet shared by many
repositories and a `kind: File` for one of them is a common setup, and nothing
in `validate` or `plan` stops it. `apply` applied FileSets in parallel with
each other, so two of them could write to the same branch at once.

GitHub refuses the later of two commits made on the same HEAD
(`is at <sha> but expected <sha>`). The GraphQL commit path retries a few times
on that error, but a repository with no commits, including one the same
`apply` creates, is written through the Contents API, which has no retry. Two
FileSets for a new repository therefore failed one of them, and the second
`apply` was needed to finish: against the principle that one `apply`
converges.

## Decision

1. Within the FileSet step, the FileSets that target one repository are
   applied one at a time, in manifest order. Different repositories are still
   applied in parallel.
2. Repositories are told apart without case, as GitHub does: `Owner/Repo` and
   `owner/repo` are one repository.
3. A FileSet that fails does not stop the next FileSet for the same
   repository; FileSets stay independent of each other. Canceling the apply
   stops before the next one starts.

The guarantee is checked by
[apply_fileset_serial_test.go](../../internal/infra/apply_fileset_serial_test.go).

## Alternatives

- Create only the first file of an empty repository through the Contents API
  and commit the rest through the GraphQL path. Two FileSets that both see an
  empty repository still race on that first file, and the commit message, the
  skipped state and the commit-per-file behavior documented for empty
  repositories would change.
- Retry the Contents API on a conflict. Updating a file needs its blob SHA, so
  resending the same request does not recover, and retrying hides a conflict
  that `apply` causes itself.
- A per-repository lock inside the FileSet processor. It serializes writes,
  but the order in which FileSets take the lock varies from run to run.

## Consequences

- The time a repository takes in the FileSet step is the sum of its FileSets'
  times, not the longest. Across many repositories the limit on concurrent gh
  processes dominates, so the total changes little.
- In a repository with no commits, only the first FileSet to write gets a
  commit per file. The later ones find commits and commit through the normal
  path, still to the default branch, as the plan shows.
- A change that runs FileSets in parallel again, or splits a FileSet's writes
  to one repository across workers, must keep this guarantee.

## Not decided here

- Two FileSets that write different content to the same path. Running them
  one at a time does not make the apply converge; `plan` should report the
  conflict, which is a separate change.
- Writes by other processes (another CI run, a person, a bot) to the same
  branch.
