# CCIP Solana

- `contracts/` - Solana programs (Rust) + integration tests (Go) built on Anchor
  - `programs/` - Solana programs (15 programs including router, offramp, fee quoter, token pools, etc.)
  - `crates/` - Shared Rust crates (`anchor_discriminator`, `arrayvec`, `build-commit`,
    `suffix-eater-allocator`, `probing-bump-allocator`) and `allocator-demo`, a standalone
    demo of the allocator
  - `tests/` - Go integration tests (CCIP, CCTP, examples, test utilities)
  - `gobindings/v2/` - Auto-generated Go bindings for contracts using `anchor-go` (Go module `…/contracts/gobindings/v2`, versioned with the contracts)
  - `utils/` - Go utility packages (ccip, common, eth, fees, state, tokens)
  - `target/` - Build output (IDLs, types, deployed artifacts, vendor)
- `pkg/` - Go packages (devenv)
- [`docs/`](docs/README.md) - Guides for contracts, the executor, and the devenv.
- `scripts/` - Utility scripts for generating artifacts

## Dependencies

- [Rust](https://www.rust-lang.org/tools/install) (edition 2021)
- [Go](https://go.dev/doc/install) >= 1.27.1
- [Solana CLI](https://docs.anza.xyz/cli/install) 3.1.10 (recommended version for Anchor 1.0.0, see [release notes](https://www.anchor-lang.com/docs/updates/release-notes/1-0-0#recommended-solana-version))
- [Anchor](https://www.anchor-lang.com/docs/installation) 1.0.0

## Development

```bash
# install anchor-go if needed
go install github.com/smartcontractkit/anchor-go@v1.0.0

# build contracts + IDL
make build-contracts

# go bindings need to be regenerated if contract changes were made
make anchor-go-gen

# test contracts
make rust-tests go-tests-contracts

# run the Go integration suites
make go-integration-tests
```

Both Go test targets build the native Agave validator image with Docker.
Before running individual tests with `go test`, run `make build-solana-validator-image` from the repository root once and again when the pinned version changes.

The custom heap allocators have extra verification that is too slow for CI and is run by
hand:

- `probing-bump-allocator`, the non-reclaiming one installed in every production and
  example program and in `test-ccip-receiver`: `make miri-probing-bump` and
  `make fuzz-probing-bump`. See
  [`contracts/crates/probing-bump-allocator/README.md`](contracts/crates/probing-bump-allocator/README.md).
- `suffix-eater-allocator`, the reclaiming alternative, kept for comparison:
  `make miri-allocator`, `make fuzz-allocator` and `make test-allocator-surfpool`. See
  [`contracts/crates/suffix-eater-allocator/README.md`](contracts/crates/suffix-eater-allocator/README.md).

## Agent Skills

Reusable agent skills live under `.agents/skills/` (e.g. `solana-ccip-invariants`,
`solana-devenv-e2e`, `debug-devenv`) so they are version-controlled and shared across agent
tools. Claude Code only auto-discovers skills from `.claude/skills/`, which is gitignored, so
each developer links them in locally once:

```bash
# Symlink every skill in .agents/skills/ into Claude Code's discovery path
mkdir -p .claude/skills
for skill in .agents/skills/*/; do
  name=$(basename "$skill")
  ln -sfn "../../.agents/skills/$name" ".claude/skills/$name"
done
```

The symlinks are local-only (gitignored) and Claude Code loads the skills automatically in every
session in this repo. Re-run the loop after cloning or when new skills are added.

## CI

The main workflows live under `.github/workflows/`:

- `solana-ci.yml` — runs on every PR and push to main. `contracts-build` produces the `.so` cache, then five siblings fan out in parallel: `contracts-rust-tests`, `contracts-go-tests`, `verify-gobindings`, `integration-tests` (matrix), `devenv-pinned`. Per-job paths-filter gating skips work that doesn't apply to the change. The `ci-result` job aggregates all six and is the single required status check.
- `solana-ci-nightly.yml` — moves root and devenv to one chainlink-ccv `main` commit on a cron. Informational only; never required for branch protection. A failure posts a Slack notification.
- `ccv-release-warning.yml`: runs on the root and `deployment` release PRs. Informational only; see [Release check for chainlink-ccv](#release-check-for-chainlink-ccv).

The `devenv-test` composite action (`.github/actions/devenv-test/`) is shared by the two `solana-ci` workflows: it gets the ccv images, spins up devenv, and runs the e2e test.

### Release check for chainlink-ccv

Release the root module and `deployment` with released chainlink-ccv versions.
The check reads `go.mod` and `deployment/go.mod`, and adds a warning to the release PR for each unreleased version.
It does not check `devenv` or `integration-tests`, because they are not released.

| chainlink-ccv version | Result |
| --- | --- |
| Release tag, such as `v0.24.0` | Pass |
| Pseudo-version of a nested module, at the commit of the root release tag | Pass |
| Any other pseudo-version or prerelease | Warning |

To run the check locally:

```bash
make check-ccv-versions
```

To remove a warning, move chainlink-ccv to a release on `main`. See "Bumping" in [`devenv/README.md`](devenv/README.md).
The release PR then updates, and the check runs again.

## Devenv

Local development environment for running CCIP across Solana (and optionally EVM) chains. Builds the chainlink-ccv images from the commit that the root `go.mod` selects; no local chainlink-ccv checkout is necessary.

```bash
# Build CCV Docker images (verifier, aggregator, indexer, etc.) with :latest tags
make build-ccv-images

# Build the Solana-specific verifier Docker image
make build-solana-verifier-image

# Start Solana-to-Solana devenv (builds images first, then brings up the environment)
make start-devenv

# Tear down the devenv
make stop-devenv
```
