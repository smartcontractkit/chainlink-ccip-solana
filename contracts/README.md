# Chainlink Solana contracts (programs)

## Prerequisites

Install Rust, Solana & Anchor. See https://solana.com/docs/intro/installation

## Build

To build on the host:

```
anchor build
```

To build inside a docker environment:

```bash
anchor build --verifiable
```

To build for a specific network, specify via a cargo feature:

```bash
anchor build -- --features mainnet
```

Available networks with declared IDs:

- mainnet
- testnet
- devnet
- localnet (default)

### Build shared staging artifacts

Shared staging uses its own program IDs, selected with the `staging-build` cargo feature. The release workflow builds them. To build the same binaries locally (needs Docker and solana-verify):

```bash
./scripts/verify_build.sh staging-build
```

To build a staging IDL, run `anchor idl build -p <program> -o <file> -- --features staging-build`. The tracked IDLs under `target/idl/` carry the production program IDs, so do not commit staging output there.

`lombard_token_pool` has its own `staging` feature for a different environment and is not part of this build.

For a different set of program IDs, use the manual flow:

```bash
# If not reusing program_ids, delete/move existing keypairs first
# rm target/deploy/*-keypair.json
# Generate new IDs
./scripts/regenerate.sh
# Rebuild programs (needs docker and solana-verify)
./scripts/verify_build.sh
```

## Test

Make sure to run `pnpm i` to fetch mocha and other test dependencies.

Start a dockerized shell that contains Solana and Anchor:

```bash
./scripts/anchor-shell.sh
```

Next, generate a keypair for anchor:

```bash
solana-keygen new -o id.json
```

### Run anchor TypeScript tests (automatically tests against a local node)

```bash
anchor test
```

### Run Go contract tests

1. Start Docker.
2. Run `anchor build` in `contracts/` if the programs changed.
3. From the repository root, build the validator image and run the tests.

```bash
make go-tests-contracts
```

#### `anchor-go` bindings generation

Install `https://github.com/smartcontractkit/anchor-go`

To install `anchor-go` locally so that you can use the `anchor-go` command globally, follow these steps:

1. **Clone the repository:**

   ```bash
   git clone https://github.com/smartcontractkit/anchor-go.git
   cd anchor-go
   ```

2. **Install the command globally:**

   Run the following command to install the `anchor-go` command globally:

   ```bash
   go install
   ```

   This will install the `anchor-go` binary to your `$GOPATH/bin` directory. Make sure that this directory is included in your system's `PATH` environment variable.

3. **Then run the following command to generate the Go bindings:**

   ```bash
   make anchor-go-gen
   ```

## Release

Programs are released by release-please as the `contracts` package, tagged `contracts/vX.Y.Z`. All programs share `[workspace.package] version` in `Cargo.toml`, which is the only line release-please bumps. `main` carries the last released version, with no `-dev` suffix.

1. Merging `feat:`/`fix:` PRs that touch `contracts/` opens or updates a "chore: release contracts X.Y.Z" PR.
2. When ready to release, check out that PR's branch and run `make contracts-release-sync`. It updates `Cargo.lock` and the version in `target/idl/*.json` and `target/types/*.ts`. Commit and push; CI's `check artifacts` job fails until this is done.
3. Merge the release PR. release-please rebuilds its branch when `main` moves, so redo step 2 if anything lands on `main` in between.
4. The `contracts/vX.Y.Z` tag triggers `.github/workflows/contract-release.yml`, which checks the versions, builds each program with `scripts/verify_build.sh` and publishes two assets on the release:
   - `artifacts.tar.gz`: the production program IDs.
   - `artifacts-staging.tar.gz`: the same source with the shared staging program IDs.

The deploy and upgrade pipelines take the same version in every environment, for example `v2.2.0`. They use the staging asset in the `staging_testnet` environment and the production asset in all others. Deployment does not register a verified build for the staging asset.

An upgrade reads the version from its `version` input. A first deploy, and an upgrade with no `version`, read it from `SOLANA_CONTRACTS_RELEASE`.

Each push to `main` also replaces both assets on the `latest` prerelease. Use the version `latest` to deploy unreleased code from `main` to a test environment. Mainnet accepts only pinned production versions.

## Notes

### Usage

> [!WARNING]
> Contracts in `dev/` directories or with a typeAndVersion ending in `-dev` are under active development
> and are likely unaudited.
> Please refrain from using these in production applications.
