# ADR-019: A write is sent again only if GitHub accepts it twice

## Status

Accepted

## Context

A timeout or a closed connection looks the same whether the request never
reached GitHub or GitHub finished it and the answer was lost. gh-infra used to
run every `gh` command again after such an error, reads and writes alike. When
the first try had been made, the second one of a create failed with `already
exists` and that of a delete with 404, so `apply` reported a change GitHub had
made as failed. After a lost `gh repo create` it left out the rest of the
changes, saying that the repository was not created.

`apply` runs on merge with nobody watching, so what it reports has to be what
happened on GitHub. Nothing in the error tells the two cases apart.

## Decision

1. A write is sent again after a lost answer only when the answer to the same
   command sent a second time is a success too: setting the same value again,
   or a `gh` command that first checks whether there is anything to do. The
   HTTP method does not decide it: some POSTs qualify (a Git blob, whose
   content decides its name), and some PUTs do not (creating a file through
   the Contents API).
2. A write whose second answer was not seen, documented or read in the source
   of `gh` is not sent again. One exception: the PUTs that turn on a security
   setting or immutable releases are, as they only set what is already set.
3. The caller decides, by the method of
   [`gh.Runner`](../../internal/gh/runner.go) it calls: `RunOnce` for a write
   that is not sent again.
4. A `RunOnce` write that may have reached GitHub and has no answer fails as
   `gh.ErrOutcomeUnknown`, which callers can tell from other failures, and the
   message says that the change may have been made and how to check. A 5xx
   answer counts as no answer, since GitHub can still finish the request, and
   so does a `gh` process ended by a signal.
5. When it is certain that the write did not reach GitHub (no connection was
   made, or a rate limit refused it), it is sent again as any other command.

Rejected:

- Deciding in the runner from the arguments: a subcommand such as `gh label
  create` does not show its method, and the method would not be enough.
- Reading the state from GitHub after a lost answer: `apply` does not read
  state back, and a read right after a write may not show it yet.
- Sending no write again: settings that are safe to set twice would fail on
  every short network error.
- Sending the commit and the pull request of a FileSet again, which mostly
  ended well: a commit that was made was reported as skipped.

## Consequences

- A new write has to be classified by its caller. The fake GitHub of the
  [property tests](../../internal/repository/fakegithub_test.go) makes every
  write not sent with `RunOnce` twice, and fails it when the second answer or
  the second change differs; it has to learn how GitHub answers a new write
  the second time. FileSet writes have no such fake:
  [their test](../../internal/fileset/lost_answer_test.go) lists them.
- A command given to `RunOnce` must not read after it writes: the failure of
  a read is taken to mean that nothing was written.
- A short network error during a create, a delete or a FileSet's commit fails
  the run, where a second try used to hide it in part.
- A wrapper of `gh.Runner` must handle `RunOnce` too, as the one that waits
  for a new repository does.

## Not decided here

- A write that is sent again and still has no answer after the last try, or
  is answered with a 5xx, fails without saying that it may have been made.
  Applying it again sets the same value. ADR-028 decides this.
