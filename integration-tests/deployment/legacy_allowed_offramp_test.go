package deployment

import (
	"testing"

	"github.com/gagliardetto/solana-go"
	"github.com/gagliardetto/solana-go/rpc"
	"github.com/stretchr/testify/require"

	solcommon "github.com/smartcontractkit/chainlink-ccip/chains/solana/utils/common"
	"github.com/smartcontractkit/chainlink-common/pkg/logger"
	cldf_solana "github.com/smartcontractkit/chainlink-deployments-framework/chain/solana"
	"github.com/smartcontractkit/chainlink-deployments-framework/operations"

	"github.com/smartcontractkit/chainlink-ccip-solana/contracts/gobindings/v2/latest/ccip_router"
	"github.com/smartcontractkit/chainlink-ccip-solana/contracts/tests/testutils"
	"github.com/smartcontractkit/chainlink-ccip-solana/contracts/utils/common"
	"github.com/smartcontractkit/chainlink-ccip-solana/contracts/utils/state"
	routerops "github.com/smartcontractkit/chainlink-ccip-solana/deployment/v2_0_0/operations/router"
)

// TestLegacyAllowedOfframp backfills discriminator-only AllowedOfframps. No instruction creates them,
// so the validator preloads them.
func TestLegacyAllowedOfframp(t *testing.T) {
	ctx := t.Context()
	admin := testutils.Admin

	const selectorA, selectorB uint64 = 16015286601757825753, 5009297550715157269 // ethereum-testnet-sepolia, ethereum-mainnet
	const madeUpSelector uint64 = 4242                                            // not in chain-selectors
	offRamp16, offRamp20 := solana.NewWallet().PublicKey(), solana.NewWallet().PublicKey()
	legacy := func(selector uint64, offRamp solana.PublicKey) testutils.PreloadedAccount {
		pda, err := state.FindAllowedOfframpPDA(selector, offRamp, ccip_router.ProgramID)
		require.NoError(t, err)
		return testutils.PreloadedAccount{Address: pda, Owner: ccip_router.ProgramID, Data: ccip_router.Account_AllowedOfframp[:]}
	}
	a16, a20, b20 := legacy(selectorA, offRamp16), legacy(selectorA, offRamp20), legacy(selectorB, offRamp20)
	madeUp := legacy(madeUpSelector, offRamp20)
	// Upgraded by AddOffRamp
	viaAddOffRamp := legacy(selectorB, offRamp16)

	client := testutils.DeployAllPrograms(t, testutils.PathToAnchorConfig, admin, a16, a20, b20, madeUp, viaAddOffRamp)
	require.NoError(t, testutils.FundAccounts(ctx, []solana.PrivateKey{admin}, client))
	chain := cldf_solana.Chain{
		Selector:    124615329519749607, // solana-devnet
		Client:      client,
		DeployerKey: &admin,
		Confirm: func(ixs []solana.Instruction, opts ...solcommon.TxModifier) error {
			_, err := solcommon.SendAndConfirm(ctx, client, ixs, admin, rpc.CommitmentConfirmed, opts...)
			return err
		},
	}
	require.NoError(t, exec(t, chain, routerops.Initialize, routerops.Params{
		Router:    ccip_router.ProgramID,
		FeeQuoter: solana.NewWallet().PublicKey(),
		LinkToken: solana.NewWallet().PublicKey(),
		RMNRemote: solana.NewWallet().PublicKey(),
	}))

	requireUpgraded := func(account testutils.PreloadedAccount, selector uint64, offRamp solana.PublicKey) {
		t.Helper()
		var stored ccip_router.AllowedOfframp
		require.NoError(t, common.GetAccountDataBorshIntoAnchor(ctx, client, account.Address, rpc.CommitmentConfirmed, &stored))
		require.Equal(t, ccip_router.AllowedOfframp{SourceChainSelector: selector, Offramp: offRamp}, stored)
	}
	upgrade := func(seeds []routerops.AllowedOfframpSeeds) []routerops.AllowedOfframpSeeds {
		t.Helper()
		bundle := operations.NewBundle(t.Context, logger.Test(t), operations.NewMemoryReporter())
		report, err := operations.ExecuteOperation(bundle, routerops.UpgradeAllowedOfframps, chain, routerops.UpgradeAllowedOfframpsParams{
			Router: ccip_router.ProgramID,
			Seeds:  seeds,
		})
		require.NoError(t, err)
		return report.Output.Upgraded
	}

	require.NoError(t, exec(t, chain, routerops.AddOffRamp, routerops.ConnectChainsParams{
		Router: ccip_router.ProgramID, OffRamp: offRamp16, RemoteChainSelector: selectorB,
	}))
	requireUpgraded(viaAddOffRamp, selectorB, offRamp16)

	// madeUpSelector isn't a candidate yet
	listed, err := routerops.ListLegacyAllowedOfframps(ctx, client, ccip_router.ProgramID)
	require.NoError(t, err)
	require.ElementsMatch(t, []solana.PublicKey{a16.Address, a20.Address, b20.Address, madeUp.Address}, listed)

	matched, unmatched, err := routerops.MatchAllowedOfframps(ccip_router.ProgramID, listed,
		[]uint64{selectorA, selectorB, 1}, []solana.PublicKey{offRamp16, offRamp20})
	require.NoError(t, err)
	require.Len(t, matched, 3)
	require.Equal(t, []solana.PublicKey{madeUp.Address}, unmatched)

	require.ElementsMatch(t, matched, upgrade(matched))
	requireUpgraded(a16, selectorA, offRamp16)
	requireUpgraded(a20, selectorA, offRamp20)
	requireUpgraded(b20, selectorB, offRamp20)

	require.Empty(t, upgrade(matched))

	listed, err = routerops.ListLegacyAllowedOfframps(ctx, client, ccip_router.ProgramID)
	require.NoError(t, err)
	require.Equal(t, []solana.PublicKey{madeUp.Address}, listed)
	matched, unmatched, err = routerops.MatchAllowedOfframps(ccip_router.ProgramID, listed,
		[]uint64{selectorA, madeUpSelector}, []solana.PublicKey{offRamp16, offRamp20})
	require.NoError(t, err)
	require.Empty(t, unmatched)
	require.Len(t, upgrade(matched), 1)
	requireUpgraded(madeUp, madeUpSelector, offRamp20)

	listed, err = routerops.ListLegacyAllowedOfframps(ctx, client, ccip_router.ProgramID)
	require.NoError(t, err)
	require.Empty(t, listed)
}
