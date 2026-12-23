package adapters

import (
	"testing"

	"github.com/gagliardetto/solana-go"
	"github.com/stretchr/testify/require"

	"github.com/smartcontractkit/chainlink-deployments-framework/deployment"

	"github.com/smartcontractkit/chainlink-ccip-solana/deployment/solcommon"
)

func TestResolveDeployAddressesSelectsStagingBuild(t *testing.T) {
	t.Setenv(solcommon.ContractsReleaseEnvVar, "v2.0.0")
	for environment, want := range map[string]struct{ deployer, release string }{
		"staging_testnet":        {"staging_testnet", "v2.0.0-staging"},
		"staging_testnet_solana": {solana.SystemProgramID.String(), "v2.0.0"},
		"prod_mainnet":           {solana.SystemProgramID.String(), "v2.0.0"},
	} {
		resolved, err := (&SolanaDeployChainContractsAdapter{}).ResolveDeployAddresses(deployment.Environment{Name: environment}, 0)
		require.NoError(t, err)
		require.Equal(t, want.deployer, resolved.DeployerContract)
		require.Equal(t, want.release, solcommon.ReleaseForEnvironment(resolved.DeployerContract, ""), environment)
	}
}
