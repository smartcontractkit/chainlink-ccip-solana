package solcommon

import (
	"testing"

	"github.com/stretchr/testify/require"
)

func TestValidateReleaseTag(t *testing.T) {
	for _, tag := range []string{
		"v2.0.0", "v0.1.2", "v2.1.0-rc.1", "v2.1.1-staging",
		"contracts/v2.0.0", "contracts/v0.1.2", "contracts/v2.1.0-rc.1", "contracts/v2.1.1-staging",
		"latest", "latest-staging",
	} {
		require.NoError(t, ValidateReleaseTag(tag), tag)
	}
	for _, tag := range []string{"contracts/latest", "main", "2.0.0", "v2.0", "contracts/2.0.0", "contracts/v2.0", "b1241a47", ""} {
		require.Error(t, ValidateReleaseTag(tag), tag)
	}
}

func TestReleaseVersion(t *testing.T) {
	for release, want := range map[string]string{
		"contracts/v2.0.1":         "2.0.1",
		"contracts/v2.0.1-rc.1":    "2.0.1-rc.1",
		"contracts/v2.0.1-staging": "2.0.1",
	} {
		got, err := ReleaseVersion(release)
		require.NoError(t, err, release)
		require.Equal(t, want, got.String(), release)
	}
}

func TestReleaseForEnvironment(t *testing.T) {
	t.Setenv(ContractsReleaseEnvVar, "")
	for _, tc := range []struct{ environment, version, want string }{
		{"staging_testnet", "v2.0.0", "v2.0.0-staging"},
		{"staging_testnet", "contracts/v2.0.0", "contracts/v2.0.0-staging"},
		{"staging_testnet", "latest", "latest-staging"},
		{"staging_testnet", "local", "local"},
		{"staging_testnet", "", ""},
		{"staging_testnet_solana", "v2.0.0", "v2.0.0"},
		{"prod_testnet", "v2.0.0", "v2.0.0"},
		{"prod_mainnet", "v2.0.0", "v2.0.0"},
	} {
		require.Equal(t, tc.want, ReleaseForEnvironment(tc.environment, tc.version), "%s %s", tc.environment, tc.version)
	}

	for _, tc := range []struct{ environment, envVar, want string }{
		{"staging_testnet", "v2.0.0", "v2.0.0-staging"},
		{"staging_testnet", "v2.0.0-staging", "v2.0.0-staging"},
		{"staging_testnet", "local", "local"},
		{"prod_testnet", "v2.0.0", "v2.0.0"},
	} {
		t.Setenv(ContractsReleaseEnvVar, tc.envVar)
		require.Equal(t, tc.want, ReleaseForEnvironment(tc.environment, ""), "%s %s", tc.environment, tc.envVar)
	}
}

func TestReleaseAsset(t *testing.T) {
	tag, asset := ReleaseAsset("contracts/v2.0.1")
	require.Equal(t, "contracts/v2.0.1", tag)
	require.Equal(t, "artifacts.tar.gz", asset)

	tag, asset = ReleaseAsset("contracts/v2.0.1-staging")
	require.Equal(t, "contracts/v2.0.1", tag)
	require.Equal(t, "artifacts-staging.tar.gz", asset)
}

func TestResolveArtifactSource(t *testing.T) {
	t.Run("unset fails", func(t *testing.T) {
		t.Setenv(ContractsReleaseEnvVar, "")
		_, _, err := ResolveArtifactSource()
		require.ErrorContains(t, err, ContractsReleaseEnvVar)
	})

	t.Run("local", func(t *testing.T) {
		t.Setenv(ContractsReleaseEnvVar, LocalArtifactsValue)
		_, local, err := ResolveArtifactSource()
		require.NoError(t, err)
		require.True(t, local)
	})

	t.Run("pinned contracts tag", func(t *testing.T) {
		t.Setenv(ContractsReleaseEnvVar, "contracts/v2.0.0")
		release, local, err := ResolveArtifactSource()
		require.NoError(t, err)
		require.False(t, local)
		require.Equal(t, "contracts/v2.0.0", release)
	})

	t.Run("bare version becomes contracts tag", func(t *testing.T) {
		t.Setenv(ContractsReleaseEnvVar, "v2.0.0")
		release, local, err := ResolveArtifactSource()
		require.NoError(t, err)
		require.False(t, local)
		require.Equal(t, "contracts/v2.0.0", release)
	})

	t.Run("staging tag becomes contracts tag", func(t *testing.T) {
		t.Setenv(ContractsReleaseEnvVar, "v2.1.1-staging")
		release, local, err := ResolveArtifactSource()
		require.NoError(t, err)
		require.False(t, local)
		require.Equal(t, "contracts/v2.1.1-staging", release)
	})

	t.Run("explicit pipeline version overrides environment", func(t *testing.T) {
		t.Setenv(ContractsReleaseEnvVar, "v1.6.0")
		release, local, err := ResolveArtifactSource("v2.0.0")
		require.NoError(t, err)
		require.False(t, local)
		require.Equal(t, "contracts/v2.0.0", release)
	})

	t.Run("the rolling release keeps its name", func(t *testing.T) {
		for _, version := range []string{"latest", "latest-staging"} {
			release, local, err := ResolveArtifactSource(version)
			require.NoError(t, err)
			require.False(t, local)
			require.Equal(t, version, release)
		}
	})

	t.Run("non-semver fails", func(t *testing.T) {
		t.Setenv(ContractsReleaseEnvVar, "main")
		_, _, err := ResolveArtifactSource()
		require.Error(t, err)
	})
}
