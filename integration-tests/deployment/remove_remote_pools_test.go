package deployment

import (
	"bytes"
	"testing"

	"github.com/gagliardetto/solana-go"
	"github.com/gagliardetto/solana-go/rpc"
	"github.com/stretchr/testify/require"

	tokenapi "github.com/smartcontractkit/chainlink-ccip/deployment/tokens"
	common_utils "github.com/smartcontractkit/chainlink-ccip/deployment/utils"
	"github.com/smartcontractkit/chainlink-ccip/deployment/utils/sequences"
	"github.com/smartcontractkit/chainlink-common/pkg/logger"
	cldf_chain "github.com/smartcontractkit/chainlink-deployments-framework/chain"
	cldf_solana "github.com/smartcontractkit/chainlink-deployments-framework/chain/solana"
	"github.com/smartcontractkit/chainlink-deployments-framework/datastore"
	"github.com/smartcontractkit/chainlink-deployments-framework/operations"

	"github.com/smartcontractkit/chainlink-ccip-solana/contracts/gobindings/v2/latest/burnmint_token_pool"
	"github.com/smartcontractkit/chainlink-ccip-solana/contracts/gobindings/v2/latest/ccip_router"
	"github.com/smartcontractkit/chainlink-ccip-solana/contracts/gobindings/v2/latest/lockrelease_token_pool"
	"github.com/smartcontractkit/chainlink-ccip-solana/contracts/tests/testutils"
	"github.com/smartcontractkit/chainlink-ccip-solana/contracts/utils/common"
	"github.com/smartcontractkit/chainlink-ccip-solana/contracts/utils/tokens"
	tokenpoolops "github.com/smartcontractkit/chainlink-ccip-solana/deployment/v2_0_0/operations/tokenpools"
	solseq "github.com/smartcontractkit/chainlink-ccip-solana/deployment/v2_0_0/sequences"
)

// TestRemoveRemotePools runs the v2 RemoveRemotePools and RemoveRemoteChainConfigs sequences against
// a BurnMint and a LockRelease pool on a local validator: remove the remote pool, repeat (idempotent
// no-op), then wipe the whole chain config.
func TestRemoveRemotePools(t *testing.T) {
	const remoteSelector uint64 = 16423721717087811551 // solana-devnet

	chain, sent := newLocalChain(t)
	admin := testutils.Admin
	sel := chain.Selector
	ctx := t.Context()

	type pool struct {
		name         string
		program      solana.PublicKey
		poolType     datastore.ContractType
		upsertRemote *operations.Operation[tokenpoolops.RemoteChainConfig, sequences.OnChainOutput, cldf_solana.Chain]
		initialize   *operations.Operation[tokenpoolops.Params, tokenpoolops.PoolInitializeOut, cldf_solana.Chain]
		remotePool   solana.PublicKey
		mint         solana.PublicKey
	}
	pools := []*pool{
		{name: "burnmint", program: burnmint_token_pool.ProgramID, poolType: datastore.ContractType(common_utils.BurnMintTokenPool), initialize: tokenpoolops.InitializeBurnMint, upsertRemote: tokenpoolops.UpsertRemoteChainConfigBurnMint},
		{name: "lockrelease", program: lockrelease_token_pool.ProgramID, poolType: datastore.ContractType(common_utils.LockReleaseTokenPool), initialize: tokenpoolops.InitializeLockRelease, upsertRemote: tokenpoolops.UpsertRemoteChainConfigLockRelease},
	}

	rmnRemote := solana.NewWallet().PublicKey()
	chains := cldf_chain.NewBlockChains(map[uint64]cldf_chain.BlockChain{sel: chain})
	adp := &solseq.SolanaAdapter{}

	for _, p := range pools {
		mint := solana.NewWallet().PrivateKey
		p.remotePool = solana.NewWallet().PublicKey()
		p.mint = mint.PublicKey()

		// Deploy a test token
		ixs, err := tokens.CreateToken(ctx, solana.TokenProgramID, p.mint, admin.PublicKey(), 9, chain.Client, rpc.CommitmentConfirmed)
		require.NoError(t, err)
		testutils.SendAndConfirm(ctx, t, chain.Client, ixs, admin, rpc.CommitmentConfirmed, common.AddSigners(mint))

		// Initialize the pool
		bundle := operations.NewBundle(t.Context, logger.Test(t), operations.NewMemoryReporter())
		_, err = operations.ExecuteOperation(bundle, p.initialize, chain, tokenpoolops.Params{
			TokenPool: p.program, TokenMint: p.mint, TokenProgramID: solana.TokenProgramID,
			Router: ccip_router.ProgramID, RMNRemote: rmnRemote,
		})
		require.NoError(t, err, "initialize %s pool", p.name)

		// Configure a remote chain on the pool
		_, err = operations.ExecuteOperation(bundle, p.upsertRemote, chain, tokenpoolops.RemoteChainConfig{
			TokenPool: p.program, TokenMint: p.mint, TokenProgramID: solana.TokenProgramID,
			RemoteSelector: remoteSelector, RemoteTokenAddress: bytes.Repeat([]byte{1}, 32),
			RemotePoolAddress: p.remotePool.Bytes(), RemoteDecimals: 18,
		})
		require.NoError(t, err, "init %s remote chain config", p.name)

		// A helper to read the token pool's remote pool addresses for a given remote selector. Returns nil
		// if the chain config is not initialized, or an empty slice if it is initialized but has no remote
		// pools.
		readRemotePools := func() [][]byte {
			pda, _, readErr := tokens.TokenPoolChainConfigPDA(remoteSelector, p.mint, p.program)
			require.NoError(t, readErr)
			cfg, readErr := common.GetInitializedAccount(ctx, chain.Client, pda, p.program, cldf_solana.SolDefaultCommitment, burnmint_token_pool.ParseAccount_ChainConfig)
			require.NoError(t, readErr)
			if cfg == nil {
				return nil
			}
			out := make([][]byte, 0, len(cfg.Base.Remote.PoolAddresses))
			for _, a := range cfg.Base.Remote.PoolAddresses {
				out = append(out, a.Address)
			}
			return out
		}

		// Confirm that the pool has the remote pool configured
		require.Equal(t, [][]byte{p.remotePool.Bytes()}, readRemotePools(), "%s pool: remote pool is configured", p.name)
		tokenPoolRef := datastore.AddressRef{ChainSelector: sel, Type: p.poolType, Address: p.program.String()}
		tokenRef := datastore.AddressRef{ChainSelector: sel, Address: p.mint.String()}

		// Remove the remote pool
		b := operations.NewBundle(t.Context, logger.Test(t), operations.NewMemoryReporter())
		_, err = operations.ExecuteSequence(b, adp.RemoveRemotePools(), chains, tokenapi.RemoveRemotePoolsSequenceInput{
			Selector: sel, TokenPoolRef: tokenPoolRef, TokenRef: tokenRef,
			RemotePoolsToRemove: []tokenapi.RemotePoolToRemove{{Selector: remoteSelector, Remote: datastore.AddressRef{Address: p.remotePool.String()}}},
		})
		require.NoError(t, err, "%s pool: remove remote pools", p.name)
		require.Empty(t, readRemotePools(), "%s pool: remote pool removed", p.name)

		// A repeat run is a no-op
		before := *sent
		b = operations.NewBundle(t.Context, logger.Test(t), operations.NewMemoryReporter())
		_, err = operations.ExecuteSequence(b, adp.RemoveRemotePools(), chains, tokenapi.RemoveRemotePoolsSequenceInput{
			Selector: sel, TokenPoolRef: tokenPoolRef, TokenRef: tokenRef,
			RemotePoolsToRemove: []tokenapi.RemotePoolToRemove{{Selector: remoteSelector, Remote: datastore.AddressRef{Address: p.remotePool.String()}}},
		})
		require.NoError(t, err, "%s pool: repeat removal", p.name)
		require.Equal(t, before, *sent, "%s pool: repeat removal sends no transaction", p.name)

		// Wipe the whole chain config
		b = operations.NewBundle(t.Context, logger.Test(t), operations.NewMemoryReporter())
		_, err = operations.ExecuteSequence(b, adp.RemoveRemoteChainConfigs(), chains, tokenapi.RemoveRemoteChainConfigsSequenceInput{
			Selector: sel, TokenPoolRef: tokenPoolRef, TokenRef: tokenRef, RemoteChainSelectors: []uint64{remoteSelector},
		})
		require.NoError(t, err, "%s pool: wipe chain config", p.name)
		require.Nil(t, readRemotePools(), "%s pool: chain config removed", p.name)
	}
}
