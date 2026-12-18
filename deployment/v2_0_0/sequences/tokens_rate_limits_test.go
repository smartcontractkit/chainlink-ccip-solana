package sequences

import (
	"testing"

	"github.com/stretchr/testify/require"

	tokenapi "github.com/smartcontractkit/chainlink-ccip/deployment/tokens"
	cldf_chain "github.com/smartcontractkit/chainlink-deployments-framework/chain"
	"github.com/smartcontractkit/chainlink-deployments-framework/datastore"
	"github.com/smartcontractkit/chainlink-deployments-framework/operations"
	"github.com/smartcontractkit/chainlink-deployments-framework/operations/optest"
)

// TestSetTokenPoolRateLimitsSkipsWithoutDefaultBucket checks the v1.6 parity skip: when the
// caller provides no default bucket, the sequence is a no-op and touches no chain state.
func TestSetTokenPoolRateLimitsSkipsWithoutDefaultBucket(t *testing.T) {
	report, err := operations.ExecuteSequence(
		optest.NewBundle(t),
		(&SolanaAdapter{}).SetTokenPoolRateLimits(),
		cldf_chain.NewBlockChains(nil),
		tokenapi.TPRLRemotes{
			ChainSelector: 1,
			TokenPoolRef:  datastore.AddressRef{Address: "11111111111111111111111111111111"},
		},
	)
	require.NoError(t, err)
	require.Empty(t, report.Output.BatchOps)
}
