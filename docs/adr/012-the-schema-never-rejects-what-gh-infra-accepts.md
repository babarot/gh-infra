# ADR-012: The schema never rejects what gh-infra accepts

## Status

Accepted

## Context

`gh infra schema` prints a JSON Schema of the manifest kinds (#198), for
editors that use yaml-language-server and for AI agents that write
manifests. An editor shows every schema error as a problem in the file, so a
schema that is stricter than gh-infra marks manifests that plan and apply
fine, and teaches users and agents to ignore it.

gh-infra accepts more than its types suggest:

- An unquoted number or boolean in a string field is taken as its text
  (`color: 0e8216`, `value: 1`, `metadata.name: 123`). YAML tools, editors
  included, read it as a number or a boolean.
- Several types take another shape than their fields through
  `UnmarshalYAML`: a bool or an object, `false` or an object, a string or an
  object.
- A key with no value (null) is accepted almost everywhere, as if left out.
- A document of an unknown kind is skipped.
- Rules across fields of a spec (`actions.enabled` with any other `actions`
  field, `pages.source` only with a legacy build) are checked after a
  `RepositorySet` entry is merged with its `defaults`, so an entry can leave
  half of the pair to the defaults.

A schema written by hand would drift from the types with each new field.

## Decision

1. The schema is generated from the manifest types in
   [`internal/manifest`](../../internal/manifest) each time it is printed,
   so it always matches the installed version. No schema file is kept in the
   repository other than the test's golden copy, which exists so a change to
   the schema is seen in review.
2. The schema does not reject a manifest gh-infra accepts. The exceptions
   are only these:
   - a key with no value: allowing null in every field would put it into the
     completion and hover of every field, and an editor flagging a key that
     is still being written is expected;
   - a quoted number or boolean in a number or boolean field;
   - a kind other than the four: a file that uses the schema is meant to be
     a gh-infra manifest, and a misspelled kind is worth flagging.
3. The schema may accept what gh-infra rejects: `validate` and `plan` have
   the final word. A rule across fields goes into the schema only where it
   holds for the document as written. Rules on a spec are applied to a
   `Repository`, never to the definition a `RepositorySet` shares for its
   `defaults` and entries.
4. When gh-infra accepts something it should reject (a validation it lacks),
   the fix is in gh-infra, not a looser schema. The test lists each such case
   until gh-infra rejects it.
5. The schema is JSON Schema draft-07, the draft editors support best.

## Alternatives

- A schema file written by hand: drifts from the types, and nothing would
  catch it.
- A general reflection library: each type with its own `UnmarshalYAML`,
  the `validate` tags and the fields kept out of YAML would all need code of
  gh-infra's own anyway, so it adds a dependency for little.
- `type: string` for string fields: rejects unquoted numbers and booleans,
  which manifests use often (label colors, variable values).
- Null in every field: gives up completion quality for keys with no value.

## Consequences

- [`internal/manifest/schema_test.go`](../../internal/manifest/schema_test.go)
  guards decision 2: it changes one place of each fixture at a time and
  fails when gh-infra accepts the result and the schema does not. The
  fixtures must set every field of every manifest type, which the test also
  checks, so a new field needs a value in a fixture.
- A new type whose `UnmarshalYAML` accepts another shape than its fields
  needs its schema written in the generator; the test fails until the type
  is listed either there or as keeping the shape of its fields.
- A new validation rule across fields stays out of the schema unless it holds
  for a `Repository` as written and is plain in JSON Schema.

## Not decided here

- Whether the schema carries descriptions of the fields.
- Whether releases publish the schema at a URL.
