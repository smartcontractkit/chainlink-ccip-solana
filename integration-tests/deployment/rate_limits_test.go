package deployment

import (
	"bytes"
	"math/big"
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
	deploysolcommon "github.com/smartcontractkit/chainlink-ccip-solana/deployment/solcommon"
	tokenpoolops "github.com/smartcontractkit/chainlink-ccip-solana/deployment/v2_0_0/operations/tokenpools"
	solseq "github.com/smartcontractkit/chainlink-ccip-solana/deployment/v2_0_0/sequences"
)

// TestSetTokenPoolRateLimits runs the v2 SetTokenPoolRateLimits sequence against a BurnMint and
// a LockRelease pool on a local validator: enable, update, disable, the idempotent skip, and the
// v1.6-parity skip when no default bucket is supplied.
func TestSetTokenPoolRateLimits(t *testing.T) {
	const remoteSelector = uint64(5009297550715157269)

	ctx := t.Context()

	chain, sent := newLocalChain(t)
	admin := testutils.Admin
	sel := chain.Selector

	type pool struct {
		name         string
		program      solana.PublicKey
		poolType     datastore.ContractType
		initialize   *operations.Operation[tokenpoolops.Params, tokenpoolops.PoolInitializeOut, cldf_solana.Chain]
		upsertRemote *operations.Operation[tokenpoolops.RemoteChainConfig, sequences.OnChainOutput, cldf_solana.Chain]
		mint         solana.PublicKey
	}
	pools := []*pool{
		{name: "lockrelease", program: lockrelease_token_pool.ProgramID, poolType: datastore.ContractType(common_utils.LockReleaseTokenPool), initialize: tokenpoolops.InitializeLockRelease, upsertRemote: tokenpoolops.UpsertRemoteChainConfigLockRelease},
		{name: "burnmint", program: burnmint_token_pool.ProgramID, poolType: datastore.ContractType(common_utils.BurnMintTokenPool), initialize: tokenpoolops.InitializeBurnMint, upsertRemote: tokenpoolops.UpsertRemoteChainConfigBurnMint},
	}

	rmnRemote := solana.NewWallet().PublicKey()
	ds := datastore.NewMemoryDataStore()
	for _, p := range pools {
		// associate the pool program with a token mint
		mint := solana.NewWallet().PrivateKey
		p.mint = mint.PublicKey()
		ixs, err := tokens.CreateToken(ctx, solana.TokenProgramID, p.mint, admin.PublicKey(), 9, chain.Client, rpc.CommitmentConfirmed)
		require.NoError(t, err)
		testutils.SendAndConfirm(ctx, t, chain.Client, ixs, admin, rpc.CommitmentConfirmed, common.AddSigners(mint))

		// initialize the pool and create its global config
		bundle := operations.NewBundle(t.Context, logger.Test(t), operations.NewMemoryReporter())
		_, err = operations.ExecuteOperation(bundle, p.initialize, chain, tokenpoolops.Params{
			TokenPool: p.program, TokenMint: p.mint, TokenProgramID: solana.TokenProgramID,
			Router: ccip_router.ProgramID, RMNRemote: rmnRemote,
		})
		require.NoError(t, err, "initialize %s pool", p.name)

		// set_chain_rate_limit requires the remote chain config account to already exist.
		_, err = operations.ExecuteOperation(bundle, p.upsertRemote, chain, tokenpoolops.RemoteChainConfig{
			RemotePoolAddress: bytes.Repeat([]byte{2}, 32), RemoteDecimals: 18,
			RemoteSelector: remoteSelector, RemoteTokenAddress: bytes.Repeat([]byte{1}, 32),
			TokenPool: p.program, TokenMint: p.mint, TokenProgramID: solana.TokenProgramID,
		})
		require.NoError(t, err, "init %s remote chain config", p.name)

		// add the pool and its mint to the data store so the sequence can find them
		require.NoError(t, ds.Addresses().Add(datastore.AddressRef{
			ChainSelector: sel, Type: p.poolType, Version: deploysolcommon.Version2_0_0,
			Qualifier: deploysolcommon.PoolProgramQualifier, Address: p.program.String(),
		}))
		require.NoError(t, ds.Addresses().Add(datastore.AddressRef{
			ChainSelector: sel, Type: datastore.ContractType(deploysolcommon.SPLTokens), Version: deploysolcommon.Version2_0_0, Qualifier: p.name, Address: p.mint.String(),
		}))
	}
	sealed := ds.Seal()

	// The on-chain account is a ChainConfig (discriminator + BaseChain); the layout is
	// shared across pool types, so the BurnMint binding decodes any pool's account.
	readRemoteChainConfig := func(p *pool) *burnmint_token_pool.ChainConfig {
		t.Helper()
		pda, _, err := tokens.TokenPoolChainConfigPDA(remoteSelector, p.mint, p.program)
		require.NoError(t, err)
		cfg, err := common.GetInitializedAccount(ctx, chain.Client, pda, p.program, cldf_solana.SolDefaultCommitment, burnmint_token_pool.ParseAccount_ChainConfig)
		require.NoError(t, err)
		return cfg
	}

	setRateLimits := func(p *pool, buckets ...tokenapi.TPRLRateLimitBucket) {
		t.Helper()
		_, err := operations.ExecuteSequence(
			operations.NewBundle(t.Context, logger.Test(t), operations.NewMemoryReporter()),
			(&solseq.SolanaAdapter{}).SetTokenPoolRateLimits(),
			cldf_chain.NewBlockChains(map[uint64]cldf_chain.BlockChain{sel: chain}),
			tokenapi.TPRLRemotes{
				ChainSelector: sel, RemoteChainSelector: remoteSelector,
				TokenRef:          datastore.AddressRef{ChainSelector: sel, Type: datastore.ContractType(deploysolcommon.SPLTokens), Qualifier: p.name, Address: p.mint.String()},
				TokenPoolRef:      datastore.AddressRef{ChainSelector: sel, Type: p.poolType, Version: deploysolcommon.Version2_0_0, Qualifier: deploysolcommon.PoolProgramQualifier, Address: p.program.String()},
				ExistingDataStore: sealed,
				RateLimitBuckets:  buckets,
			},
		)
		require.NoError(t, err, "%s pool: run rate limit update", p.name)
	}

	assertRateLimits := func(p *pool, enabled bool, capacity, rate uint64) {
		t.Helper()
		cfg := readRemoteChainConfig(p)
		require.NotNil(t, cfg, "%s pool: chain config exists", p.name)
		require.Equal(t, enabled, cfg.Base.InboundRateLimit.Cfg.Enabled, "%s pool: inbound enabled", p.name)
		require.Equal(t, capacity, cfg.Base.InboundRateLimit.Cfg.Capacity, "%s pool: inbound capacity", p.name)
		require.Equal(t, rate, cfg.Base.InboundRateLimit.Cfg.Rate, "%s pool: inbound rate", p.name)
		require.Equal(t, enabled, cfg.Base.OutboundRateLimit.Cfg.Enabled, "%s pool: outbound enabled", p.name)
		require.Equal(t, capacity, cfg.Base.OutboundRateLimit.Cfg.Capacity, "%s pool: outbound capacity", p.name)
		require.Equal(t, rate, cfg.Base.OutboundRateLimit.Cfg.Rate, "%s pool: outbound rate", p.name)
	}

	makeBucket := func(enabled bool, capacity, rate int64) tokenapi.TPRLRateLimitBucket {
		cfg := tokenapi.RateLimiterConfig{IsEnabled: enabled, Capacity: big.NewInt(capacity), Rate: big.NewInt(rate)}
		return tokenapi.TPRLRateLimitBucket{FastFinality: false, OutboundRateLimiterConfig: cfg, InboundRateLimiterConfig: cfg}
	}

	for _, p := range pools {
		// Enable.
		setRateLimits(p, makeBucket(true, 1000, 100))
		assertRateLimits(p, true, 1000, 100)

		// Update.
		setRateLimits(p, makeBucket(true, 2000, 200))
		assertRateLimits(p, true, 2000, 200)

		// No default bucket: the sequence is a no-op and the live limit survives.
		before := *sent
		setRateLimits(p)
		require.Equal(t, before, *sent, "%s pool: no default bucket sends no transaction", p.name)
		assertRateLimits(p, true, 2000, 200)

		// Re-running the same config is an idempotent skip.
		before = *sent
		setRateLimits(p, makeBucket(true, 2000, 200))
		require.Equal(t, before, *sent, "%s pool: unchanged limits send no transaction", p.name)

		// Disable.
		setRateLimits(p, makeBucket(false, 0, 0))
		assertRateLimits(p, false, 0, 0)
	}
}
