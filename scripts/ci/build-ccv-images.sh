#!/usr/bin/env bash
# Build the devenv chainlink-ccv images (:latest) at the pinned commit. CCV_SRC=<dir> builds from a local checkout.
set -euo pipefail

REPO_DIR="$(cd "$(dirname "${BASH_SOURCE[0]}")/../.." && pwd)"
CCV_REF_FILE="$REPO_DIR/scripts/ci/ccv-ref.yaml"
CCV_GIT_URL="${CCV_GIT_URL:-https://github.com/smartcontractkit/chainlink-ccv.git}"

if [[ -n "${CCV_SRC:-}" ]]; then
  context="$CCV_SRC"
  # Local context: docker resolves -f from the working directory, not the context.
  file_prefix="$CCV_SRC/"
  sha="$(git -C "$CCV_SRC" rev-parse HEAD)"
  version="local"
else
  file_prefix=""
  sha="$(yq -r '.pinned' "$CCV_REF_FILE")"
  version="$(yq -r '.version' "$CCV_REF_FILE")"
  context="${CCV_GIT_URL}#${sha}"
fi

echo "Building chainlink-ccv images from ${context} (${version})"

build() {
  local tag="$1" dockerfile="$2"
  shift 2
  docker build \
    -f "${file_prefix}${dockerfile}" \
    --build-arg VERSION="$version" \
    --build-arg COMMIT_SHA="$sha" \
    "$@" \
    -t "$tag" \
    "$context"
}

build verifier:latest verifier/Dockerfile
build token-verifier:latest verifier/Dockerfile --build-arg VERIFIER_TYPE=token
build executor:latest executor/Dockerfile
build indexer:latest indexer/Dockerfile
build aggregator:latest aggregator/Dockerfile
build ccv-fakes:latest build/devenv/fakes/Dockerfile
