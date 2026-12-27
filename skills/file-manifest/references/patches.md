# Patches

Use `patches` when a repo mostly follows a shared template but needs small local deltas.

```yaml
files:
  - path: .gitignore
    source: ./templates/common/.gitignore
    patches:
      - ./patches/frontend-gitignore.patch
```

## Rules

- Each patch entry can be a file path or inline diff content, for `content` and `source` entries and in `overrides`
- Errors of `validate` and `plan`: a patch that does not match the content, one without a hunk (not a diff, rename or mode only), one with changes to more than one file (split it, one per entry), a patch file that does not exist
- In an override, `patches: []` drops the base patches; an override with content of its own inherits them otherwise
- Prefer file paths; they preserve tabs and are easier to review
- Patches apply after template expansion
- Multiple patches apply in order

Processing order:

```text
source/content -> template expansion -> patches -> sync
```

## Use Patches When

- a file is mostly shared
- only a few lines differ per repo
- you want upstream template updates to keep flowing through

Use a separate source file instead when the patch is large or the target diverges heavily.
