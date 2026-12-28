package sequences

import (
	"context"
	"testing"

	"github.com/stretchr/testify/require"

	chainsel "github.com/smartcontractkit/chain-selectors"
	cldf_solana "github.com/smartcontractkit/chainlink-deployments-framework/chain/solana"
)

func TestStageLatestArtifacts(t *testing.T) {
	mainnet := cldf_solana.Chain{Selector: chainsel.SOLANA_MAINNET.Selector, URL: "https://rpc.example", ProgramsPath: t.TempDir()}
	for _, version := range []string{"latest", "latest-staging"} {
		_, err := StageLatestArtifacts(context.Background(), mainnet, version)
		require.ErrorContains(t, err, "cannot be used on mainnet")
	}
	for _, version := range []string{"local", "v2.0.0", "v2.0.0-staging"} {
		got, err := StageLatestArtifacts(context.Background(), mainnet, version)
		require.NoError(t, err)
		require.Equal(t, version, got)
	}
}

func TestStageReleaseArtifactsRejectsStagingOnMainnet(t *testing.T) {
	mainnet := cldf_solana.Chain{Selector: chainsel.SOLANA_MAINNET.Selector, ProgramsPath: t.TempDir()}
	err := stageReleaseArtifacts(context.Background(), mainnet, "contracts/v2.0.0-staging")
	require.ErrorContains(t, err, "cannot be used on mainnet")
}
