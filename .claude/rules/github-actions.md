---
paths:
  - ".github/workflows/**"
---

# GitHub Actions Workflow Rules

After editing workflow files, always run the following checks and fix any issues before considering the task complete.

## pinact — SHA pinning

[github.com/suzuki-shunsuke/pinact](https://github.com/suzuki-shunsuke/pinact)

Pin third-party actions to full-length commit SHAs to mitigate supply chain attacks. The `-u` flag updates actions to their latest stable version before pinning. `PINACT_MIN_AGE=7` skips releases younger than 7 days as a cooldown window.

```bash
PINACT_MIN_AGE=7 pinact run -u
```
