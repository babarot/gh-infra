---
paths:
  - "go.mod"
  - "internal/manifest/**"
  - "internal/yamledit/**"
  - "internal/importer/**"
  - "internal/infra/import.go"
  - "internal/ui/printer.go"
---

# The YAML library is a fork

gh-infra reads and writes YAML with `github.com/babarot/go-yaml/v2`, a fork of goccy/go-yaml that babarot maintains ([ADR-010](../../docs/adr/010-depend-on-go-yaml-fork.md)).

- When a manifest value is read or written wrong (a value changes, is truncated or loses its text, a position is off, a file printed back loses its layout), find out first whether the library does it. If it does and ADR-010 point 2 lets the fork take the fix, fix it in the fork, release it, and update `go.mod`. Do not work around it in gh-infra.
- What stays in gh-infra even when the library is involved is ADR-010 point 5: how manifests are written, editing in `yamledit`, validation and messages.
- The fork's own rules (one commit per fix on its `patched` branch, no pull requests to goccy/go-yaml) are in its README, "About this fork".
