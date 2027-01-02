# ADR-027: A branch a manifest names is reset only when nothing unmerged is lost

## Status

Accepted

## Context

A FileSet with `via: pull_request` resets its branch to the default branch
before each commit, so that the pull request holds exactly what the manifest
says. gh-infra used to reset whatever branch had the name. With a `spec.branch`
that people work on, `apply` took their commits off it and reported success;
with the default branch, the files were committed to it without the review the
plan had announced.

GitHub does not record who made a branch. The author of gh-infra's commits is
the owner of the token, who also commits by hand, and not every run uses the
same token.

## Decision

1. An existing branch that the manifest names is reset only when `plan` has seen
   that nothing unmerged is lost: what is not in the default branch is at most
   one commit that only changes files the FileSet manages, which is what
   gh-infra leaves, or is at the head of a pull request that was merged into the
   default branch.
2. What is guaranteed is that no commits are lost, not that a branch stays where
   it is. When the branch may not be gh-infra's own, as with one that follows
   the default branch, the plan says that it is reset.
3. Anything else fails the repository at plan, and so does a branch that cannot
   be read or compared.
4. `apply` resets the branch only while it is where `plan` saw it. Otherwise it
   fails and leaves the branch alone.
5. The name gh-infra makes when the manifest gives none is its own. That branch
   is always reset, and is not read.
6. The default branch is never the branch of a pull request.

[The tests](../../internal/fileset/pr_branch_test.go) run these cases against a
fake GitHub that holds commits, branches and pull requests.

## Alternatives

- Reset only branches with a fixed prefix in their name. It is the shortest rule,
  but names that worked until then stop working at the second apply, and work
  that somebody puts under the prefix is lost.
- Mark gh-infra's commits with a line in their message. It is the most exact, but
  adds a line nobody asked for to messages the user wrote, which then stays in
  the history of the default branch, and branches made before have no mark.
- Take a branch with an open pull request for gh-infra's. People's branches have
  them too, such as a release from `develop`.
- Compare the author of the commit. See Context.
- Record the last commit in a ref of its own. It writes to the target repository
  something the plan does not show.
- Commit on top of the existing branch without a reset. Somebody's branch gets a
  commit, and their work gets into the pull request.
- Refuse a branch that only follows the default branch too. What an interrupted
  apply or a merged pull request leaves looks the same, and would have to be
  deleted by hand each time.
- Move the branch with the GraphQL mutation that takes the expected commit. It
  would close the moment between the last read and the reset, but which tokens
  may use it is not known.

## Consequences

- One commit by somebody else that only changes files of the FileSet cannot be
  told from gh-infra's own, and is lost.
- If gh-infra leaves more than one commit on a branch, or changes files that the
  manifest does not name, it no longer recognizes its own branch. A change to
  how commits are made has to change the check with it.
- A commit added to an open pull request, or a file taken out of the manifest
  while one is open, stops the repository until the pull request is merged or
  the branch deleted.
- The check relies on GitHub not changing the head commit it reports for a pull
  request after the merge.
- A branch without a common ancestor with the default one is answered with 404
  when compared, as a missing one is. The existence of the branch has to be read
  on its own.
