#!/usr/bin/env bash
# Warn when a go.mod selects an unreleased chainlink-ccv module.
# A nested module may use a pseudo-version of the root release commit.
set -euo pipefail

cd "$(git rev-parse --show-toplevel)"
ccv="github.com/smartcontractkit/chainlink-ccv"

for file in go.mod deployment/go.mod; do
  root="$(awk -v m="$ccv" '$1 == m && $2 ~ /^v/ { print $2; exit }' "$file")"
  commit="none"
  if [[ -n "$root" && "$root" != *-* ]]; then
    commit="$(go list -m -f '{{.Origin.Hash}}' "$ccv@$root")"
  fi
  { grep -oE "$ccv(/[^ ]+)? v[^ ]+-[^ ]+" "$file" || true; } | while read -r mod version; do
    [[ "$mod" != "$ccv" && "${version##*-}" == "${commit:0:12}" ]] && continue
    echo "::warning file=$file,title=Unreleased chainlink-ccv module::$mod@$version is not a release"
  done
done
