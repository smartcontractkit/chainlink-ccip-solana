package tokenpools

import (
	"testing"

	"github.com/stretchr/testify/require"

	common_utils "github.com/smartcontractkit/chainlink-ccip/deployment/utils"
	"github.com/smartcontractkit/chainlink-deployments-framework/datastore"

	"github.com/smartcontractkit/chainlink-ccip-solana/deployment/solcommon"
)

// solcommon cannot import this package (it would close a cycle), so the Lombard type is repeated there.
// A drift would make every address-only Lombard pool ref resolve to nothing.
func TestSolcommonKnowsEveryPoolType(t *testing.T) {
	for _, poolType := range []datastore.ContractType{
		datastore.ContractType(common_utils.BurnMintTokenPool),
		datastore.ContractType(common_utils.LockReleaseTokenPool),
		datastore.ContractType(common_utils.CCTPTokenPool),
		datastore.ContractType(LombardTokenPool),
	} {
		require.True(t, solcommon.IsTokenPoolContractType(poolType), poolType.String())
	}
}
