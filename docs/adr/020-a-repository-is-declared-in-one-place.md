# ADR-020: A repository is declared in one place

## Status

Accepted

## Context

A repository can be declared by a `Repository` manifest or by an entry of a
`RepositorySet`, and commands read any number of files together. Nothing kept
two of them from naming the same repository, in particular with names that
differ only in case, which GitHub treats as one.

Each declaration was then planned against GitHub on its own. A plan listed the
same field twice with two values, and which one GitHub ended up with depended
on the order the changes were applied in. Everything an apply looks up by
repository (the values of its secrets, for one) came from the declaration read
last, for the changes of both. No plan said so, and no apply converged where
the two differed.

## Decision

1. A repository is declared once in everything a command reads: by one
   `Repository`, or by one entry of one `RepositorySet`. Names are compared as
   GitHub compares them, without case.
2. A second declaration is an error of `validate` and `plan`, which names both
   places, whether or not the two agree. Selecting some repositories or
   manifests does not turn the check off.
3. Settings that several repositories share go in the `defaults` of a
   `RepositorySet`. That is the only place where two sources are combined into
   one repository.

This is about the settings of a repository. Several `File` and `FileSet`
manifests may write to one repository, under rules of their own.

## Alternatives

- Merge the declarations. Rejected: where they differ, the winner would depend
  on the order the files are read in, or on a precedence between files that
  the manifests do not show. `defaults` has an order that is written down.
- Let the later declaration win. Rejected for the same reason, and because the
  settings only the earlier one has would be dropped without a word.
- Allow two declarations that set different fields. Rejected: adding a line to
  one of them would break the other, and a reader of either could not tell
  that it is not the whole. Collections with authoritative reconcile would
  delete what the other one declares.
- Warn. Rejected: a warning does not stop an apply that runs on merge, and the
  result is still not what the plan shows.

## Consequences

- Manifests that split one repository's settings over several files stop
  working and have to be joined.
- Code after the check may key anything by repository name. A new way to
  declare a repository has to go through the same check.
- A command that reads manifests without this check cannot rely on it.
  `import --into` is one.
