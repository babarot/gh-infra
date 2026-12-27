# ADR-024: import compares an entry of a set as plan sees it

## Status

Accepted

## Context

An entry of a RepositorySet says only what differs from the defaults of the
set. `import --into` has to work back from the state of a repository to what
the entry should say.

It compared the entry with the difference it had computed, and took a setting
left out, one that is off and an empty one as the same. A setting the defaults
turn on and GitHub has off was therefore reported as no change, and the next
apply turned it on again. In the other direction, a ruleset GitHub had as the
defaults describe it was copied into the entry, because GitHub returns more
fields than a manifest has to write. Some differences cannot be said in an
entry at all, and for some of those import wrote a manifest that could not be
read any more.

## Decision

1. Whether an entry has to change is decided on the entry merged over the
   defaults, compared with GitHub as plan compares it: what plan reports as no
   change, import does not write. Where plan has rules of its own for what is
   left out or named in another way, as for rulesets and Actions policies,
   import asks plan's code instead of repeating them.
2. When they differ, the entry says GitHub's value, off and empty included. It
   goes back to the defaults only where they give the same value.
3. That plan reports no change is a reason to leave an entry alone, never a
   reason to remove something from it. An item the entry declares is removed
   only when the defaults declare all that GitHub has, since the entry may
   declare more than they do. What could not be read counts as different here.
4. An entry that already has the right result is not tidied: a value that
   repeats the defaults stays.
5. What an entry cannot say is not written, and import names it in a warning.
   The defaults are never changed for it, since other repositories receive
   them ([ADR-021](021-import-leaves-what-other-repositories-receive.md)).
6. An edit of a set is used only when the manifest parser accepts the result.

[`internal/importer/roundtrip_set_test.go`](../../internal/importer/roundtrip_set_test.go)
guards these rules: it combines the values of a setting in the defaults, in the
entry and on GitHub, imports, and plans again.

This adds to
[ADR-018](018-import-writes-only-manifests-that-read-back-as-meant.md) and
replaces one sentence of its consequences for a RepositorySet: "The check
compares values, and does not run the manifest parser's own rules." It adds to
ADR-021 and replaces nothing there.

## Alternatives

- Telling off from left out in the old comparison only: it still compares the
  wrong two things, so values that fall back to the defaults, copied rulesets
  and differences an entry cannot say would remain.
- Comparing rulesets in import by rules of its own: a team or an app written
  by its ID was already enough to make the two disagree, and every change of
  plan would have to be repeated.
- Importing a rule that was added on GitHub to a ruleset the defaults declare
  without it: plan does not report it, and import cannot tell it from the
  values GitHub fills in.
- Removing what repeats the defaults: a value can be there to stay when the
  defaults change, and import would show a change that changes nothing.
- Writing GitHub's whole state into the entry: it would no longer follow the
  defaults.

## Consequences

- A rule added on GitHub to a ruleset that only the defaults declare is not
  imported. Who wants it in the manifest writes it by hand.
- A copy of a ruleset that an earlier import left in an entry stays there.
- A change to how plan compares rulesets or Actions policies changes what
  import writes.
- A new setting needs a case in the test above, with the states that an entry
  cannot say.
- A difference an entry cannot say is shown by every import and every plan
  until the defaults change or the repository gets a manifest of its own.

## Not decided here

- What import does for a repository without commits, whose branch protection
  and Pages plan leaves to a later plan
  ([ADR-023](023-after-a-failed-change-the-rest-of-its-repository-is-not-applied.md)). Today
  it compares them, and can write `branch_protection: []` where plan reports no
  change.
- Whether an edit of a single Repository should also be refused when the
  manifest parser does not accept the result.
