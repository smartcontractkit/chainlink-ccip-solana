package solcommon

import (
	"fmt"
	"os"
	"strings"

	"github.com/Masterminds/semver/v3"
)

const (
	// ContractsReleaseEnvVar selects which artifacts a deploy or upgrade uses on a
	// real network. It accepts a pinned version such as "v2.0.0" or its full
	// release tag "contracts/v2.0.0"; a "-staging" suffix ("v2.0.0-staging")
	// selects the shared staging build of the same release. A version always
	// resolves to the contracts-prefixed GitHub tag.
	ContractsReleaseEnvVar = "SOLANA_CONTRACTS_RELEASE"

	// LocalArtifactsValue selects the local build in ProgramsPath instead of a
	// downloaded release.
	LocalArtifactsValue = "local"

	// ContractsTagPrefix prefixes versioned contracts release tags.
	ContractsTagPrefix = "contracts/v"

	stagingSuffix = "-staging"
)

// IsStagingRelease reports whether a release selects the shared staging build
// ("contracts/v2.0.0-staging").
func IsStagingRelease(release string) bool {
	return strings.HasSuffix(release, stagingSuffix)
}

// ReleaseAsset returns the GitHub tag and the asset that hold a release's artifacts.
// The production and staging builds are two assets of one tag.
func ReleaseAsset(release string) (tag, asset string) {
	if base, ok := strings.CutSuffix(release, stagingSuffix); ok {
		return base, "artifacts-staging.tar.gz"
	}
	return release, "artifacts.tar.gz"
}

// ValidateReleaseTag accepts either a bare semantic version (for example
// "v2.0.0") or the corresponding contracts release tag ("contracts/v2.0.0"),
// with an optional "-staging" suffix.
func ValidateReleaseTag(release string) error {
	version := release
	if after, ok := strings.CutPrefix(release, ContractsTagPrefix); ok {
		version = after
	} else if after, ok := strings.CutPrefix(version, "v"); ok {
		version = after
	} else {
		return fmt.Errorf(
			"%s must be a version like \"v2.0.0\", a contracts release tag like \"contracts/v2.0.0\", or either with a \"-staging\" suffix (got %q); the rolling \"latest\" prerelease is never a deploy target",
			ContractsReleaseEnvVar, release)
	}
	if _, err := semver.StrictNewVersion(version); err != nil {
		return fmt.Errorf("%s must be a valid version like \"v2.0.0\" (got %q): %w",
			ContractsReleaseEnvVar, release, err)
	}
	return nil
}

// ReleaseVersion returns the semantic version of a release resolved by ResolveArtifactSource
// ("contracts/v2.0.1" gives 2.0.1; "contracts/v2.0.1-staging" also gives 2.0.1).
func ReleaseVersion(release string) (*semver.Version, error) {
	tag, _ := ReleaseAsset(release)
	version, err := semver.StrictNewVersion(strings.TrimPrefix(tag, ContractsTagPrefix))
	if err != nil {
		return nil, fmt.Errorf("release %q is not a contracts release tag like %q: %w", release, ContractsTagPrefix+"2.0.0", err)
	}
	return version, nil
}

// ResolveArtifactSource uses an explicit pipeline version when supplied,
// otherwise it reads ContractsReleaseEnvVar. A real network deploy or upgrade
// must resolve to a pinned contracts release tag or the explicit local build
// option.
func ResolveArtifactSource(explicitVersion ...string) (release string, local bool, err error) {
	version := os.Getenv(ContractsReleaseEnvVar)
	if len(explicitVersion) > 0 && explicitVersion[0] != "" {
		version = explicitVersion[0]
	}
	switch version {
	case LocalArtifactsValue:
		return "", true, nil
	case "":
		return "", false, fmt.Errorf(
			"%s must be set: a pinned version (e.g. \"v2.0.0\") for production, or %q to use the local build in ProgramsPath (staging)",
			ContractsReleaseEnvVar, LocalArtifactsValue)
	default:
		if tagErr := ValidateReleaseTag(version); tagErr != nil {
			return "", false, tagErr
		}
		if strings.HasPrefix(version, ContractsTagPrefix) {
			return version, false, nil
		}
		return ContractsTagPrefix + strings.TrimPrefix(version, "v"), false, nil
	}
}
