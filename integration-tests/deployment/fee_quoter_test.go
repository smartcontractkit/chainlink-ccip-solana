package deployment

import (
	"testing"

	"github.com/Masterminds/semver/v3"
	bin "github.com/gagliardetto/binary"
	"github.com/gagliardetto/solana-go"
	"github.com/gagliardetto/solana-go/rpc"
	"github.com/stretchr/testify/require"

	chainsel "github.com/smartcontractkit/chain-selectors"
	"github.com/smartcontractkit/chainlink-ccip/deployment/fees"
	"github.com/smartcontractkit/chainlink-ccip/deployment/utils"
	"github.com/smartcontractkit/chainlink-common/pkg/logger"
	cldf_chain "github.com/smartcontractkit/chainlink-deployments-framework/chain"
	"github.com/smartcontractkit/chainlink-deployments-framework/datastore"
	cldf "github.com/smartcontractkit/chainlink-deployments-framework/deployment"
	"github.com/smartcontractkit/chainlink-deployments-framework/operations"

	"github.com/smartcontractkit/chainlink-ccip-solana/contracts/gobindings/v2/latest/ccip_offramp"
	"github.com/smartcontractkit/chainlink-ccip-solana/contracts/gobindings/v2/latest/ccip_router"
	"github.com/smartcontractkit/chainlink-ccip-solana/contracts/gobindings/v2/latest/fee_quoter"
	"github.com/smartcontractkit/chainlink-ccip-solana/contracts/tests/testutils"
	"github.com/smartcontractkit/chainlink-ccip-solana/contracts/utils/common"
	"github.com/smartcontractkit/chainlink-ccip-solana/contracts/utils/state"
	"github.com/smartcontractkit/chainlink-ccip-solana/contracts/utils/tokens"
	_ "github.com/smartcontractkit/chainlink-ccip-solana/deployment/v2_0_0/adapters"
	fqops "github.com/smartcontractkit/chainlink-ccip-solana/deployment/v2_0_0/operations/feequoter"
	offrampops "github.com/smartcontractkit/chainlink-ccip-solana/deployment/v2_0_0/operations/offramp"
	routerops "github.com/smartcontractkit/chainlink-ccip-solana/deployment/v2_0_0/operations/router"
)

// newFeeTestDataStore models an in-place Router upgrade: a 1.6.0 and a 2.x ref share one program ID,
// with only a 2.x FeeQuoter ref so no legacy alias exists.
func newFeeTestDataStore(t *testing.T, src uint64) *datastore.MemoryDataStore {
	t.Helper()
	ds := datastore.NewMemoryDataStore()
	for _, version := range []*semver.Version{utils.Version_1_6_0, routerops.Version} {
		require.NoError(t, ds.Addresses().Add(datastore.AddressRef{
			ChainSelector: src, Type: datastore.ContractType(routerops.ContractType), Version: version, Address: ccip_router.ProgramID.String(),
		}))
	}
	require.NoError(t, ds.Addresses().Add(datastore.AddressRef{
		ChainSelector: src, Type: datastore.ContractType(fqops.ContractType), Version: fqops.Version, Address: fee_quoter.ProgramID.String(),
	}))
	return ds
}

// TestSetTokenTransferFeeV2 runs the shared SetTokenTransferFee changeset against a v2 FeeQuoter
// on a local validator. The datastore models an in-place Router upgrade: a 1.6.0 and a 2.x ref
// share one program ID with only a 2.x FeeQuoter ref, so the v2 adapter must be selected without a
// legacy alias. It checks the per-chain-per-token PDA after enabling, explicitly
// disabling, re-enabling and resetting the config, and that a repeated reset sends no transaction.
func TestSetTokenTransferFeeV2(t *testing.T) {
	chain, sent := newLocalChain(t)
	src, dst := chain.Selector, chainsel.ETHEREUM_MAINNET_BASE_1.Selector

	token := solana.NewWallet().PrivateKey
	admin := testutils.Admin

	ixs, err := tokens.CreateToken(t.Context(), solana.TokenProgramID, token.PublicKey(), admin.PublicKey(), 9, chain.Client, rpc.CommitmentConfirmed)
	require.NoError(t, err)
	testutils.SendAndConfirm(t.Context(), t, chain.Client, ixs, admin, rpc.CommitmentConfirmed, common.AddSigners(token))
	require.NoError(t, exec(t, chain, fqops.Initialize, fqops.Params{
		FeeQuoter: fee_quoter.ProgramID, Router: ccip_router.ProgramID, LinkToken: token.PublicKey(),
		MaxFeeJuelsPerMsg: bin.Uint128{Lo: 1_000_000},
	}))

	env := cldf.Environment{
		BlockChains: cldf_chain.NewBlockChains(map[uint64]cldf_chain.BlockChain{src: chain}),
		GetContext:  t.Context,
		DataStore:   newFeeTestDataStore(t, src).Seal(),
		Logger:      logger.Test(t),
	}

	applyTokenTransferFeeConfig := func(args fees.UnresolvedTokenTransferFeeArgs, reset bool) {
		t.Helper()
		env.OperationsBundle = operations.NewBundle(t.Context, env.Logger, operations.NewMemoryReporter())
		_, applyErr := fees.SetTokenTransferFee().Apply(env, fees.SetTokenTransferFeeInput{Args: []fees.TokenTransferFeeForSrc{{
			Selector: src,
			Settings: []fees.TokenTransferFeeForDst{{Selector: dst, Settings: []fees.TokenTransferFee{{
				Address: token.PublicKey().String(), FeeArgs: args, IsReset: reset,
			}}}},
		}}})
		require.NoError(t, applyErr)
	}

	pda, _, err := state.FindFqPerChainPerTokenConfigPDA(dst, token.PublicKey(), fee_quoter.ProgramID)
	require.NoError(t, err)

	assertFeeConfig := func(want fees.TokenTransferFeeArgs) {
		t.Helper()
		var account fee_quoter.PerChainPerTokenConfig
		require.NoError(t, common.GetAccountDataBorshIntoAnchor(t.Context(), chain.Client, pda, rpc.CommitmentConfirmed, &account))
		require.Equal(t, dst, account.ChainSelector)
		require.Equal(t, token.PublicKey(), account.Mint)
		require.Equal(t, fee_quoter.TokenTransferFeeConfig{
			DestBytesOverhead: want.DestBytesOverhead,
			DestGasOverhead:   fee_quoter.CrossChainGas{V0: want.DestGasOverhead},
			MinFee:            fee_quoter.UsdCents{V0: want.MinFeeUSDCents},
			MaxFee:            fee_quoter.UsdCents{V0: want.MaxFeeUSDCents},
			DeciBps:           want.DeciBps,
			IsEnabled:         want.IsEnabled,
		}, account.TokenTransferConfig)
	}

	// This lane has no DestChainCcipV2 account, so it charges no token network fee and keeps the
	// 1.x lane default. The expected value is computed independently of the adapter under test.
	defaults := fees.GetDefaultChainAgnosticTokenTransferFeeConfig(src, dst)
	disabled := defaults
	disabled.IsEnabled = false
	enabled := fees.UnresolvedTokenTransferFeeArgs{
		DestGasOverhead: utils.NewOptional(uint32(120_000)),
		IsEnabled:       utils.NewOptional(true),
	}

	// The fee config is initially unset, if only one field is set, the rest should be filled in with defaults.
	applyTokenTransferFeeConfig(enabled, false)
	assertFeeConfig(*enabled.Resolve(defaults))

	// IsEnabled is false, so the fee config should be disabled even though the other fields are set.
	disable := fees.UnresolvedTokenTransferFeeArgs{
		MinFeeUSDCents: utils.NewOptional(uint32(100)),
		MaxFeeUSDCents: utils.NewOptional(uint32(1)),
		IsEnabled:      utils.NewOptional(false),
	}
	applyTokenTransferFeeConfig(disable, false)
	assertFeeConfig(disabled)

	// Reapplying the same explicit disable is a no-op and sends no transaction.
	beforeDisable := *sent
	applyTokenTransferFeeConfig(disable, false)
	require.Equal(t, beforeDisable, *sent)

	// Re-enable the fee config, and check that the other fields are automatically filled in with defaults.
	applyTokenTransferFeeConfig(enabled, false)
	assertFeeConfig(*enabled.Resolve(defaults))

	// Reset the fee config, which should disable it and clear all other fields.
	applyTokenTransferFeeConfig(fees.UnresolvedTokenTransferFeeArgs{}, true)
	assertFeeConfig(disabled)

	// Test that applying a config that is the same as the current one does not send any transaction.
	before := *sent
	applyTokenTransferFeeConfig(fees.UnresolvedTokenTransferFeeArgs{}, true)
	require.Equal(t, before, *sent)
}

// TestSetTokenTransferFeeV2LaneKeepsDefault runs the shared SetTokenTransferFee changeset against a
// lane that charges the Router's token network fee. The default FeeQuoter min fee must stay the 1.x
// lane default: the 1.6 send path shares the same per-token config and charges no network fee, and on
// the v2 path the FeeQuoter fee stacks with the network fee.
func TestSetTokenTransferFeeV2LaneKeepsDefault(t *testing.T) {
	chain, _ := newLocalChain(t)
	src, dst := chain.Selector, chainsel.ETHEREUM_MAINNET_BASE_1.Selector

	token := solana.NewWallet().PrivateKey
	admin := testutils.Admin

	ixs, err := tokens.CreateToken(t.Context(), solana.TokenProgramID, token.PublicKey(), admin.PublicKey(), 9, chain.Client, rpc.CommitmentConfirmed)
	require.NoError(t, err)
	testutils.SendAndConfirm(t.Context(), t, chain.Client, ixs, admin, rpc.CommitmentConfirmed, common.AddSigners(token))

	rmnRemote := solana.NewWallet().PublicKey()
	require.NoError(t, exec(t, chain, routerops.Initialize, routerops.Params{
		Router: ccip_router.ProgramID, FeeQuoter: fee_quoter.ProgramID, LinkToken: token.PublicKey(), RMNRemote: rmnRemote,
	}))
	require.NoError(t, exec(t, chain, offrampops.Initialize, offrampops.Params{
		FeeQuoter: fee_quoter.ProgramID, Router: ccip_router.ProgramID, OffRamp: ccip_offramp.ProgramID, RMNRemote: rmnRemote,
	}))
	require.NoError(t, exec(t, chain, fqops.Initialize, fqops.Params{
		FeeQuoter: fee_quoter.ProgramID, Router: ccip_router.ProgramID, LinkToken: token.PublicKey(), MaxFeeJuelsPerMsg: bin.Uint128{Lo: 1_000_000},
	}))

	laneConfig := testutils.DefaultV2DestChainConfig()
	require.NoError(t, exec(t, chain, routerops.ConnectChains, routerops.ConnectChainsParams{
		Router: ccip_router.ProgramID, OffRamp: ccip_offramp.ProgramID, RemoteChainSelector: dst,
		RemoteAddressBytesLength: laneConfig.AddressBytesLength, DestOffRamp: laneConfig.Offramp,
		DefaultExecutor: laneConfig.DefaultExecutor, DefaultCcvs: laneConfig.DefaultCcvs,
		TokenTransferNetworkFeeUSDCents: testutils.V2LaneTokenTransferNetworkFeeUsdCents,
		MessageNetworkFeeUSDCents:       testutils.V2LaneMessageNetworkFeeUsdCents,
		MaxFeePerMessageUSDCents:        testutils.V2LaneMaxFeePerMessageUsdCents,
		BaseExecutionGasCost:            laneConfig.BaseExecutionGasCost.V0,
		TokenReceiverAllowed:            laneConfig.TokenReceiverAllowed,
	}))

	env := cldf.Environment{
		OperationsBundle: operations.NewBundle(t.Context, logger.Test(t), operations.NewMemoryReporter()),
		BlockChains:      cldf_chain.NewBlockChains(map[uint64]cldf_chain.BlockChain{src: chain}),
		GetContext:       t.Context,
		DataStore:        newFeeTestDataStore(t, src).Seal(),
		Logger:           logger.Test(t),
	}
	_, err = fees.SetTokenTransferFee().Apply(env, fees.SetTokenTransferFeeInput{Args: []fees.TokenTransferFeeForSrc{{
		Selector: src,
		Settings: []fees.TokenTransferFeeForDst{{Selector: dst, Settings: []fees.TokenTransferFee{{
			Address: token.PublicKey().String(),
			FeeArgs: fees.UnresolvedTokenTransferFeeArgs{DestGasOverhead: utils.NewOptional(uint32(120_000)), IsEnabled: utils.NewOptional(true)},
		}}}},
	}}})
	require.NoError(t, err)

	pda, _, err := state.FindFqPerChainPerTokenConfigPDA(dst, token.PublicKey(), fee_quoter.ProgramID)
	require.NoError(t, err)

	var account fee_quoter.PerChainPerTokenConfig
	require.NoError(t, common.GetAccountDataBorshIntoAnchor(t.Context(), chain.Client, pda, rpc.CommitmentConfirmed, &account))
	require.Equal(t, fees.GetDefaultChainAgnosticTokenTransferFeeConfig(src, dst).MinFeeUSDCents, account.TokenTransferConfig.MinFee.V0)
}
