# CI Scripts and Automation

This directory contains scripts and configuration for managing the `chainlink-ccv` dependency and automating its updates.

## Core Components

### 1. `ccv-ref.yaml`

```yaml
version: vX.Y.Z
pinned: <commit-sha>
tracking: main
module: github.com/smartcontractkit/chainlink-ccv
submodules:
  - build/devenv
```

The source of truth for the pinned `chainlink-ccv` dependency. It stores:

- `module`: The root Go module name.
- `version`: The chainlink-ccv root release tag that this repository uses. It must be a `vX.Y.Z` tag.
- `pinned`: The commit SHA of `version`. CI checks out chainlink-ccv at this SHA.
- `tracking`: The upstream branch for the informational nightly E2E run (e.g., `main`).
- `submodules`: A list of internal packages within the module that must be pinned in sync.

### 2. `ccv-ref.sh`

A utility for reading and updating the CCV reference across the entire project.

- **`read <key>...`**: Emits metadata (tracking, pinned, module) to `GITHUB_OUTPUT` or stdout.
- **`pin <ref>`**: Accepts a root release tag (`vX.Y.Z`) or a commit SHA. Updates `ccv-ref.yaml` and pins the root module and all submodules in every `go.mod` file found in the repo. Pinning resolves each module's pseudo-version with `go list -m` and sets it via `go mod edit -require` (never `go get`), deferring `go mod tidy` until after every ccv module is pinned — `go get`'s eager import loading deadlocks against a half-updated module graph when an upstream dependency moved packages between the old and new pins.
- **`validate`**: Ensures all `go.mod` files are synchronized with `ccv-ref.yaml`. The root module must match `version`, and each submodule must match `pinned`. It fails when `version` is not a release tag, unless `CCV_ALLOW_UNRELEASED=1` is set. Only the nightly tracking run sets it.

### 3. `ci-helpers.sh`

A collection of "workflow-shaped" helpers used primarily by GitHub Actions.

- **`check-upstream`**: Resolves the latest root release tag (`vX.Y.Z`) on the remote repository. Module tags such as `deployment/vX.Y.Z` are ignored.
- **`changelogs`**: Summarizes new changelog entries between the pinned and latest SHAs.
- **`manual-commit-guard`**: Protects the auto-bump branch from being force-pushed if a human has added commits to an open PR.

## Automation: Auto-bump pinned ccv

The `.github/workflows/auto-bump-ccv.yml` workflow runs daily. It opens a PR when chainlink-ccv publishes a new root release.

### Workflow Diagram

 ```mermaid
   graph TD
      Start([Daily Schedule]) --> Check[Check Upstream]
      Check --> Match{Latest release<br/>= ccv-ref.yaml version?}
 
      Match -- Yes --> Done
      Match -- No --> Guard[Manual Commit Check]
 
      Guard --> PRState{Open PR with<br/>Human Commits?}
 
      PRState -- Yes --> Skip[Comment, Skip Force-push]
      Skip --> Done
 
      PRState -- No --> Pin[Run pin-ccv]
      Pin --> GoMod[Update all go.mod files]
      GoMod --> Changelog[Fetch Upstream Changelogs]
      Changelog --> Push[Force-push, Upsert PR]
      Push --> Done
 ```

### How it works

1. **Check**: It compares `version` in `ccv-ref.yaml` with the latest upstream root release tag.
2. **Guard**: If an update is needed, it checks for an existing open PR on `auto/bump-ccv-pinned`.
   - If a human has added commits to that PR, the workflow **skips** the update to avoid overwriting manual work.
   - If no human commits are found (or no PR exists), it proceeds.
3. **Bump**: It runs `make pin-ccv REF=<latest_tag>`, which updates all `go.mod` files.
4. **PR**: It force-pushes the changes to `auto/bump-ccv-pinned` and creates/updates a draft PR with a summary of the upstream changelog entries.

## Common Tasks

### Manually pinning to a release

```bash
make pin-ccv REF=vX.Y.Z
```

A fix that is only on chainlink-ccv `main` needs an upstream release first. Ask the chainlink-ccv team to cut one.

### Validating synchronization

```bash
make validate-ccv
```
