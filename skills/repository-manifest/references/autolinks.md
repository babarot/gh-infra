# Autolinks

## Basic Shape

```yaml
reconcile:
  autolinks: additive   # authoritative deletes undeclared autolinks

spec:
  autolinks:
    - key_prefix: JIRA-
      url_template: https://jira.example.com/browse/JIRA-<num>
    - key_prefix: TICKET-
      url_template: https://tickets.example.com/?id=<num>
      is_alphanumeric: false
```

- `key_prefix` (required): 1 to 32 letters, numbers or `.-_+=:/#`; quote one that starts with `#` (`"#1"`), which YAML otherwise reads as a comment
- `url_template` (required): an absolute URL containing `<num>`
- `is_alphanumeric`: `false` makes `<num>` match digits only; left out, it is not compared, and a new autolink gets GitHub's default `true`
- prefixes are matched ignoring case, as on GitHub; a prefix differing only in case is a change of that autolink

## Gotchas

- GitHub refuses two prefixes where one starts with the other, ignoring case (`TICK` and `TICKET`, `JIRA-` and `jira-`): validation rejects them in one manifest (also after a RepositorySet merges defaults and entry), and plan fails when a declared prefix overlaps an undeclared autolink on GitHub under additive reconcile. Declare it, or use `reconcile.autolinks: authoritative`, whose deletions apply before creates
- GitHub cannot change an autolink: a change is applied as delete then create (plan notes it). The recreate keeps the current `is_alphanumeric` when the manifest leaves it out. If the create fails, the autolink is missing until the next apply
- `apply` changes or deletes the autolink `plan` read, by ID: one deleted or created again since fails the change; run plan again
- `autolinks: []` with `authoritative` deletes all; `[]` without it plans nothing and is not read; `autolinks:` / `null` is invalid
- reading and writing need the Administration permission; a managed list that cannot be read fails the repo
- `import` writes `is_alphanumeric: false` only; `true` is left out
