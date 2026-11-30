package loadtest

import (
	"strconv"
	"testing"
	"time"

	"github.com/ethereum/go-ethereum/common"
	"github.com/gagliardetto/solana-go"
	"github.com/stretchr/testify/require"

	"github.com/smartcontractkit/chainlink-deployments-framework/operations"

	devenvcommon "github.com/smartcontractkit/chainlink-ccv/build/devenv/common"
	ccve2e "github.com/smartcontractkit/chainlink-ccv/build/devenv/tests/e2e"
	"github.com/smartcontractkit/chainlink-ccv/build/devenv/tests/e2e/load"

	testreceiverops "github.com/smartcontractkit/chainlink-ccip-solana/deployment/v2_0_0/operations/testreceiver"
	soldevenv "github.com/smartcontractkit/chainlink-ccip-solana/devenv"
	devenvutils "github.com/smartcontractkit/chainlink-ccip-solana/devenv/tests/utils"
)

// TestEVM2SolanaLoad fires sustained EVM→Solana arbitrary messages with the
// chainlink-ccv EVMTransactionGun in fire-and-forget mode: EVM txs are submitted
// without waiting for confirmation (SentTime = block timestamp of the block
// containing the tx), avoiding RPC-throttling timeouts on public testnets under load.
func TestEVM2SolanaLoad(t *testing.T) {
	cfg := loadTestConfigFromEnv()
	runEVMLoadTest(t, cfg)
}

func runEVMLoadTest(t *testing.T, cfg loadTestConfig) {
	t.Helper()

	ctx, env := setupCrossFamilyLoadEnv(t)

	evmChains := env.deployEnv.BlockChains.EVMChains()
	srcChain, ok := evmChains[env.evmSelector]
	require.True(t, ok, "EVM chain (selector %d) not found in CLDF environment", env.evmSelector)

	solReceiver, err := soldevenv.NewAddressResolver().GetContractReceiver(
		env.deployEnv.DataStore, env.solSelector, devenvcommon.DefaultReceiverQualifier,
	)
	require.NoError(t, err)

	receiverProgramID := solana.PublicKeyFromBytes(solReceiver)
	evmSender, err := env.impls[env.evmSelector].GetSenderAddress()
	require.NoError(t, err)
	arbExecutorArgs, err := devenvutils.BuildV2ReceiverExecutorArgs(env.evmSelector, evmSender, receiverProgramID)
	require.NoError(t, err)

	// EVMTXGun pays fees in WETH.
	ccve2e.EnsureWETHBalanceAndApproval(ctx, t, env.logger, env.deployEnv, srcChain)

	// When a non-zero payload size is configured, select a data profile so the
	// EVMTXGun exercises the destination's buffered execution path for large messages.
	messageProfileName := "small"
	messageProfiles := make([]load.MessageProfileConfig, 0)
	if cfg.msgSize > 0 {
		messageProfileName = "large"
		messageProfiles = append(messageProfiles, load.MessageProfileConfig{
			Name:          messageProfileName,
			Finality:      1,
			HasData:       true,
			DataSizeBytes: int(cfg.msgSize),
		})
	} else {
		messageProfiles = append(messageProfiles, load.MessageProfileConfig{
			Name:     messageProfileName,
			Finality: 1,
		})
	}
	testProfile := &load.TestProfileConfig{
		ChainsAsSource: []load.ChainProfileConfig{{
			Selector: strconv.FormatUint(env.evmSelector, 10),
			Ratio:    1,
		}},
		ChainsAsDest: []load.ChainProfileConfig{{
			Selector: strconv.FormatUint(env.solSelector, 10),
			Ratio:    1,
		}},
		Messages: []load.MessageTestRatio{
			{Ratio: 1, MessageProfile: messageProfileName},
		},
	}

	opts := []ccve2e.EVMTXGunOption{ccve2e.WithExecutorArgsParams(arbExecutorArgs), ccve2e.WithFireAndForget()}

	gun, err := ccve2e.NewEVMTransactionGunFromTestConfig(
		env.cfg, testProfile, messageProfiles, env.deployEnv, env.impls, opts...,
	)
	require.NoError(t, err)

	// Approve pool wallets on the receiver; each needs its own executor args.
	if poolAddrs := gun.SignerPoolAddresses(); len(poolAddrs) > 0 {
		gun.SetExecutorArgsForSenders(approvePoolSenders(t, env, receiverProgramID, poolAddrs))
	}

	runLoadProfile(ctx, t, env.impls, gun, cfg,
		withExecTimeout(60*time.Second),
		// EVMTXGun picks profiles at random per send so actual counts may differ slightly
		withMessageProfileMix(messageProfiles, testProfile.Messages),
	)
}

// approvePoolSenders approves each pool wallet on the v2 receiver — the receiver checks
// the approved-sender PDA of the actual message sender — and builds its executor args.
func approvePoolSenders(t *testing.T, env *crossFamilyLoadEnv, receiverProgramID solana.PublicKey, senders []common.Address) map[common.Address]any {
	t.Helper()

	solChain, ok := env.deployEnv.BlockChains.SolanaChains()[env.solSelector]
	require.True(t, ok, "Solana chain (selector %d) not found in CLDF environment", env.solSelector)
	require.NotNil(t, solChain.DeployerKey, "Solana deployer key not set")

	argsBySender := make(map[common.Address]any, len(senders))
	for _, addr := range senders {
		_, err := operations.ExecuteOperation(env.deployEnv.OperationsBundle, testreceiverops.ApproveSender, solChain, testreceiverops.ApproveSenderParams{
			Receiver:            receiverProgramID,
			SourceChainSelector: env.evmSelector,
			RemoteSender:        addr.Hex(),
		})
		require.NoError(t, err, "approve pool sender %s", addr)

		args, err := devenvutils.BuildV2ReceiverExecutorArgs(env.evmSelector, addr.Bytes(), receiverProgramID)
		require.NoError(t, err, "build executor args for pool sender %s", addr)
		argsBySender[addr] = args
	}
	env.logger.Info().Int("senders", len(senders)).Msg("Approved EVM pool wallets on the receiver")
	return argsBySender
}
