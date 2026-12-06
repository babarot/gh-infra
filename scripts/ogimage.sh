#!/usr/bin/env bash
# Draw the share images of the docs site (og:image) from
# scripts/ogimage/og.html with headless Chrome:
# docs/public/ogimage/PATTERN.png, 1200x630 each. The site uses one of them
# as its og:image (see docs/astro.config.mjs).
#
# Usage: ogimage.sh [PATTERN ...]
#   PATTERN  mark or plan; both when none
# CHROME names the Chrome or Chromium to run when it is not found.
set -euo pipefail

root="$(cd "$(dirname "$0")/.." && pwd)"
out_dir="$root/docs/public/ogimage"
patterns=("$@")
[[ ${#patterns[@]} -gt 0 ]] || patterns=(mark plan)

chrome="${CHROME:-}"
if [[ -z "$chrome" ]]; then
  for c in "/Applications/Google Chrome.app/Contents/MacOS/Google Chrome" \
    "/Applications/Chromium.app/Contents/MacOS/Chromium" \
    google-chrome chromium chromium-browser; do
    if command -v "$c" >/dev/null 2>&1 || [[ -x "$c" ]]; then
      chrome="$c"
      break
    fi
  done
fi
if [[ -z "$chrome" ]]; then
  echo "ogimage: no Chrome found; set CHROME to the browser to run" >&2
  exit 1
fi

# a profile of its own, so that a Chrome already open does not take the run
profile="$(mktemp -d)"
trap 'rm -rf "$profile"' EXIT
mkdir -p "$out_dir"

for pattern in "${patterns[@]}"; do
  case "$pattern" in
    mark | plan) ;;
    *) echo "ogimage: no pattern $pattern; mark or plan" >&2; exit 1 ;;
  esac
  # the time budget lets the web fonts come in
  "$chrome" --headless=new --disable-gpu --hide-scrollbars --no-first-run \
    --allow-file-access-from-files \
    --user-data-dir="$profile" --force-device-scale-factor=1 \
    --window-size=1200,630 --virtual-time-budget=6000 \
    --screenshot="$out_dir/$pattern.png" \
    "file://$root/scripts/ogimage/og.html?v=$pattern" 2>/dev/null
  echo "ogimage: wrote docs/public/ogimage/$pattern.png"
done
