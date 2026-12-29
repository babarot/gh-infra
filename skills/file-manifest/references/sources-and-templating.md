# Sources And Templating

## Source Types

Each entry of `files` needs exactly one of `content` and `source`. Neither (also `content:` with no value) is an error; write `content: ""` for an empty file. In `overrides` both can be left out.

Inline content:

```yaml
files:
  - path: .github/CODEOWNERS
    content: |
      * @username
```

Local file:

```yaml
files:
  - path: LICENSE
    source: ./templates/LICENSE
```

Local directory:

```yaml
files:
  - path: .github/workflows
    source: ./templates/workflows/
```

A directory without files is an error.

GitHub source:

```text
github://<owner>/<repo>/<path>
github://<owner>/<repo>/<path>/
github://<owner>/<repo>/<path>@<ref>
```

Write `<path>` and `<ref>` as they are on GitHub, not escaped as in a URL: `my file.md`, not `my%20file.md`.

Pin GitHub sources in production.

- Files up to 100 MB; over 1 MB costs one more API call per read, and a text with many changed lines makes `plan` slow
- A submodule, a symlink that leads to no file, or a symlink to a file of 1 MB or more is an error, also inside a source directory; a symlink to a smaller file is read as that file

## Templating

gh-infra uses `<% %>`.

Built-in variables:

- `<% .Repo.Name %>`
- `<% .Repo.Owner %>`
- `<% .Repo.FullName %>`

Custom vars:

```yaml
files:
  - path: Makefile
    source: ./templates/Makefile
    vars:
      binary_name: "<% .Repo.Name %>"
```

Two-pass expansion:

1. `vars` values may reference `.Repo`
2. file content may reference `.Repo` and `.Vars`

Undefined variables are errors.
