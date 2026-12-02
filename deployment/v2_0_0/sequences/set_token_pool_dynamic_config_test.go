package sequences

import (
	"testing"

	"github.com/gagliardetto/solana-go"
	"github.com/stretchr/testify/require"

	tokenapi "github.com/smartcontractkit/chainlink-ccip/deployment/tokens"
	common_utils "github.com/smartcontractkit/chainlink-ccip/deployment/utils"
	cldf_chain "github.com/smartcontractkit/chainlink-deployments-framework/chain"
	cldf_solana "github.com/smartcontractkit/chainlink-deployments-framework/chain/solana"
	"github.com/smartcontractkit/chainlink-deployments-framework/datastore"
	"github.com/smartcontractkit/chainlink-deployments-framework/operations"
	"github.com/smartcontractkit/chainlink-deployments-framework/operations/optest"
)

// TestSetTokenPoolDynamicConfigRejectsBadInput covers the paths that fail before any RPC: zero and
// malformed routers, zero rate limit admins, fee admin, unsupported pool type, the empty no-op, and
// that both inputs are validated before anything is sent.
func TestSetTokenPoolDynamicConfigRejectsBadInput(t *testing.T) {
	const sel = uint64(1)
	chains := cldf_chain.NewBlockChains(map[uint64]cldf_chain.BlockChain{sel: cldf_solana.Chain{Selector: sel}})
	pool := solana.NewWallet().PublicKey()
	mint := solana.NewWallet().PublicKey()

	run := func(poolType datastore.ContractType, input tokenapi.SetTokenPoolDynamicConfigSequenceInput) error {
		input.Selector = sel
		input.TokenPoolRef = datastore.AddressRef{ChainSelector: sel, Type: poolType, Address: pool.String()}
		input.TokenRef = datastore.AddressRef{ChainSelector: sel, Address: mint.String()}
		_, err := operations.ExecuteSequence(optest.NewBundle(t), (&SolanaAdapter{}).SetTokenPoolDynamicConfig(), chains, input)
		return err
	}
	t.Run("zero router is rejected", func(t *testing.T) {
		require.ErrorContains(t, run(datastore.ContractType(common_utils.BurnMintTokenPool), tokenapi.SetTokenPoolDynamicConfigSequenceInput{Router: new(solana.PublicKey{}.String())}), "must not be the zero address")
	})
	t.Run("invalid base58 router is rejected", func(t *testing.T) {
		require.ErrorContains(t, run(datastore.ContractType(common_utils.BurnMintTokenPool), tokenapi.SetTokenPoolDynamicConfigSequenceInput{Router: new("!")}), "invalid router address")
	})
	t.Run("zero rate limit admin is rejected", func(t *testing.T) {
		require.ErrorContains(t, run(datastore.ContractType(common_utils.BurnMintTokenPool), tokenapi.SetTokenPoolDynamicConfigSequenceInput{RateLimitAdmin: new(solana.PublicKey{}.String())}), "cannot clear the rate limit admin")
	})
	t.Run("bad rate limit admin is rejected before the router op runs", func(t *testing.T) {
		// A valid router with a bad admin: if the admin were parsed after the router op, the
		// router op would hit the missing RPC client instead of returning this error.
		require.ErrorContains(t, run(datastore.ContractType(common_utils.BurnMintTokenPool), tokenapi.SetTokenPoolDynamicConfigSequenceInput{Router: new(pool.String()), RateLimitAdmin: new(solana.PublicKey{}.String())}), "cannot clear the rate limit admin")
	})
	t.Run("fee admin is rejected", func(t *testing.T) {
		require.ErrorContains(t, run(datastore.ContractType(common_utils.BurnMintTokenPool), tokenapi.SetTokenPoolDynamicConfigSequenceInput{FeeAdmin: new(pool.String())}), "fee admin is not supported")
	})
	t.Run("unsupported pool type is rejected", func(t *testing.T) {
		require.ErrorContains(t, run(datastore.ContractType("NotAPool"), tokenapi.SetTokenPoolDynamicConfigSequenceInput{Router: new(pool.String())}), "unsupported token pool type")
	})
	t.Run("no fields is a no-op", func(t *testing.T) {
		require.NoError(t, run(datastore.ContractType(common_utils.BurnMintTokenPool), tokenapi.SetTokenPoolDynamicConfigSequenceInput{}))
	})
}
