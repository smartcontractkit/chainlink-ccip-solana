package adapters

import (
	"testing"

	"github.com/Masterminds/semver/v3"
	"github.com/stretchr/testify/require"

	"github.com/smartcontractkit/chainlink-ccip/deployment/fees"
	cldf_chain "github.com/smartcontractkit/chainlink-deployments-framework/chain"
	cldf_solana "github.com/smartcontractkit/chainlink-deployments-framework/chain/solana"
	"github.com/smartcontractkit/chainlink-deployments-framework/datastore"
	"github.com/smartcontractkit/chainlink-deployments-framework/operations"
	"github.com/smartcontractkit/chainlink-deployments-framework/operations/optest"
)

func TestSetTokenTransferFeeRejectsInvalidRef(t *testing.T) {
	const src, dst = uint64(1), uint64(2)
	chains := cldf_chain.NewBlockChains(map[uint64]cldf_chain.BlockChain{src: cldf_solana.Chain{Selector: src}})
	token := "FeeQPGkKDeRV1MgoYfMH6L8o3KeuYjwUZrgn4LRKfjHi"
	tests := []struct {
		name string
		ref  datastore.AddressRef
		want string
	}{
		{"wrong type", datastore.AddressRef{Type: "Router"}, "unexpected contract type"},
		{"wrong major", datastore.AddressRef{Type: "FeeQuoter", Version: semver.MustParse("1.6.0")}, "unexpected FeeQuoter contract version"},
		{"wrong chain", datastore.AddressRef{Type: "FeeQuoter", Version: semver.MustParse("2.1.0"), ChainSelector: dst}, "FeeQuoter chain selector mismatch"},
		{"unparseable address", datastore.AddressRef{Type: "FeeQuoter", Version: semver.MustParse("2.1.0"), ChainSelector: src, Address: "!"}, "failed to parse FeeQuoter address"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			adapter := &FeesAdapter{}
			_, err := operations.ExecuteSequence(optest.NewBundle(t), adapter.SetTokenTransferFee(nil, tt.ref), chains, fees.SetTokenTransferFeeSequenceInput{Selector: src})
			require.ErrorContains(t, err, tt.want)
			_, err = adapter.GetOnchainTokenTransferFeeConfig(optest.NewBundle(t), chains, tt.ref, src, dst, token)
			require.ErrorContains(t, err, tt.want)
		})
	}
}
