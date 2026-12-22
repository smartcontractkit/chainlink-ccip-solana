package main

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/smartcontractkit/chainlink-ccv/bootstrap"
	cmd "github.com/smartcontractkit/chainlink-ccv/cmd/verifier"
)

const validAppConfig = `
disable_finality_checkers = ["16423721717087811551"]

[on_ramp_addresses]
16423721717087811551 = "0xac972dc1d6f34583deb1d7b614a6c6387a756c4dd5affff3398ceee5f27a1f71"

[rmn_remote_addresses]
16423721717087811551 = "0x06589532369518c4cab9289d4566d6046e2da2e4b066464ec986e40301a7088e"
16015286601757825753 = "0xCA76dfFA5855546B98Fd5fD5823Fc771aAd8C161"

[[token_verifiers]]
verifier_id = "cctp-CCTPVerifier"
type = "cctp"
version = "2.0"
verifier_version = "0x91b3338e"
attestation_api = "https://iris-api-sandbox.circle.com"
attestation_api_timeout = "3s"
attestation_api_interval = "100ms"
attestation_api_cooldown = "5m0s"

[token_verifiers.verifier_addresses]
16423721717087811551 = "0x1c7283d45b49957afb150fedd003d8d5cecd20915936bee9a9b9cf085e1bdfb4"

[token_verifiers.verifier_resolver_addresses]
16015286601757825753 = "0xea2363e5903d94Ff32a4cEC0D69d23eea473Df17"
16423721717087811551 = "0xa65f74c5048f35bc43029ac5a063f0861ca69027bf567ccb35061058c4c03c14"

[[token_verifiers]]
verifier_id = "lombard_2.0.0"
type = "lombard"
version = "1.0"
verifier_version = "0x5b9253ce"
attestation_api = "https://gastald-testnet.prod.lombard.finance/api/"
attestation_api_timeout = "3s"
attestation_api_interval = "100ms"
attestation_api_batch_size = 20

[token_verifiers.verifier_resolver_addresses]
16015286601757825753 = "0x3162012041baaF4739cb99ddbC70765f4581f54b"
16423721717087811551 = "0x0512ea01b4936b9d86d6ed35a4dc10d47d8ca8719a549297a9af1b324c984015"
`

func validateAppConfig(t *testing.T, appConfig string) error {
	dir := t.TempDir()
	appPath := filepath.Join(dir, "token-verifier.toml")
	require.NoError(t, os.WriteFile(appPath, []byte(appConfig), 0o600))
	bootstrapPath := filepath.Join(dir, "bootstrap.toml")
	bootstrapConfig := "app_config_mode = \"local_app_config\"\nlocal_app_config_path = \"" + appPath + "\"\n"
	require.NoError(t, os.WriteFile(bootstrapPath, []byte(bootstrapConfig), 0o600))

	validator, ok := cmd.NewTokenVerifierServiceFactory().(bootstrap.ServiceFactoryValidator)
	require.True(t, ok)
	return bootstrap.ValidateLocalAppConfig(bootstrapPath, validator)
}

func TestValidateConfig(t *testing.T) {
	t.Run("valid", func(t *testing.T) {
		require.NoError(t, validateAppConfig(t, validAppConfig))
	})

	t.Run("unknown field", func(t *testing.T) {
		err := validateAppConfig(t, "attestation_api_timeoutt = \"3s\"\n"+validAppConfig)
		require.ErrorContains(t, err, "undecoded keys: [attestation_api_timeoutt]")
	})

	t.Run("unknown verifier type", func(t *testing.T) {
		err := validateAppConfig(t, strings.Replace(validAppConfig, `type = "cctp"`, `type = "cctpp"`, 1))
		require.ErrorContains(t, err, "cctpp")
	})

	t.Run("cctp chain without domain", func(t *testing.T) {
		err := validateAppConfig(t, strings.Replace(validAppConfig,
			`16423721717087811551 = "0x1c7283d45b49957afb150fedd003d8d5cecd20915936bee9a9b9cf085e1bdfb4"`,
			`16574839267584930184 = "0x1c7283d45b49957afb150fedd003d8d5cecd20915936bee9a9b9cf085e1bdfb4"`, 1))
		require.ErrorContains(t, err, "no CCTP domain for chain selectors [16574839267584930184]")
	})

	t.Run("bad address", func(t *testing.T) {
		err := validateAppConfig(t, strings.Replace(validAppConfig, `"0xea2363e5903d94Ff32a4cEC0D69d23eea473Df17"`, `"0xzz"`, 1))
		require.ErrorContains(t, err, "verifier_resolver_addresses")
	})
}
