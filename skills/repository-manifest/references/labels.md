# Labels

## Basic Shape

```yaml
spec:
  labels:
    - name: kind/bug
      color: d73a4a
      description: "A bug; unintended behavior"
```

- `name` must be unique in the list, ignoring case (GitHub label names are case-insensitive; `Bug` and `bug` in one list fail validation)
- a manifest name that differs from the GitHub one only in case is the same label; plan/apply rename it to the manifest's casing
- `color` is exactly 6 hex digits (required); a leading `#` is dropped; `fff` or `red` fails validation
- `description` left out keeps the current description of an existing label; `""` clears it

## Reconcile Mode

```yaml
reconcile:
  labels: authoritative

spec:
  labels:
    - name: kind/bug
      color: d73a4a
```

Modes:

- `additive`: create/update only; unmanaged labels remain
- `authoritative`: create/update/delete; unmanaged labels are removed

Use `authoritative` only when the manifest is authoritative. `plan` includes label usage info for pending deletions.

`spec.label_sync: mirror` is still accepted for compatibility, but it is deprecated.
