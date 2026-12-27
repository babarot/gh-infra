# ADR-021: import leaves what other repositories receive as it is

## Status

Accepted

## Context

One file entry can serve many repositories: a FileSet delivers it to each of
its repositories, and several entries can use one local source, which can be a
template. `import --into` takes the state of one repository and has to put it
somewhere in there.

It wrote to the shared place in several cases, and reported success. The next
plan then changed repositories nobody had imported. Storing the difference as a
patch did not prevent it either, since the patches of an entry apply to every
repository of its FileSet. A template was compared as written and rebuilt from
the first place its values appeared in, so importing a file that was in sync
could move a placeholder: right for the imported repository, wrong for others.

## Decision

1. Unless the user chooses otherwise, importing a repository does not change
   what any other repository receives. Content is shared when more than one
   file receives it, in one repository or in several, counted after overrides
   and across all manifests that were read.
2. The difference of one repository is stored where it reaches that repository
   only. When the entry serves others too, that is an override of the
   repository, with a patch.
3. import compares what plan compares: the path and content after templates
   and patches, through the same code. A patch is made against the content
   plan applies it to.
4. A placeholder is put back into a template only where it is known to have
   been. When there is more than one possible place, the template is not
   written.
5. Writing shared content is the user's choice, never a default, and choices
   that undo each other are refused before any file is written.

This replaces parts of ADR-002. In its table of allowed actions, the row
"Template-based" no longer holds, and the row "Inline content" holds only for
content that is not shared. Of its consequences, "Template and `github://`
entries remain read-only" holds only for `github://`. The other rows and the
actions themselves stay.

[`internal/importer/files_roundtrip_test.go`](../../internal/importer/files_roundtrip_test.go)
guards these rules: it imports into many kinds of manifests and compares what
every repository receives before and after.

## Alternatives

- Skipping shared content by default: nothing would be imported without a
  terminal, and what is left to choose in the viewer changes every repository.
- Storing the patch in the entry with a warning: the next plan still changes
  the others.
- Writing the whole content into the override: later changes of the shared
  content would no longer reach the repository.
- Never writing templates back, only patching them: a template used by one
  repository could not be updated by import at all.
- Writing the shared content when all its repositories have the same new
  content on GitHub: it needs all of them to be imported and in sync, and the
  user can choose it for one of them.

## Consequences

- import adds overrides to manifests, and a repository listed by its name alone
  becomes a mapping.
- A file of a directory source has no patches of its own, so when it is shared
  it is skipped, and every import shows it again.
- A new way for repositories to share content has to be counted as sharing.
- A change to how plan renders a file has to stay in the code that import
  uses too.
- GitHub's content does not always tell where a placeholder was. When lines
  with the same text as the one it was in are added or moved, the wrong one can
  be taken. This reaches other repositories only when the user chose to write the shared
  template.

## Not decided here

- Whether a file of a shared directory source should be patched through an
  override of that single file.
