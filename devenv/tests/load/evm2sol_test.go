package loadtest

import (
	"context"
	"errors"
	"strconv"
	"testing"
	"time"

	"github.com/ethereum/go-ethereum/common"
	"github.com/ethereum/go-ethereum/common/hexutil"
	"github.com/gagliardetto/solana-go"
	"github.com/gagliardetto/solana-go/rpc"
	"github.com/stretchr/testify/require"

	devenvcommon "github.com/smartcontractkit/chainlink-ccv/build/devenv/common"
	ccve2e "github.com/smartcontractkit/chainlink-ccv/build/devenv/tests/e2e"
	"github.com/smartcontractkit/chainlink-ccv/build/devenv/tests/e2e/load"

	"github.com/smartcontractkit/chainlink-ccip-solana/contracts/utils/state"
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

	defer func() {
		if err := gun.ReleaseWETH(ctx); err != nil {
			t.Logf("release WETH: %v", err)
		}
	}()

	// The constructor does no pool I/O; fund-check and wrap the wallets here, before sending.
	require.NoError(t, gun.PrepareSignerPools(ctx))

	solChain, ok := env.impls[env.solSelector].(*soldevenv.Chain)
	require.True(t, ok, "Solana chain impl not found for selector %d", env.solSelector)

	// Pool senders need per-sender receiver args and an approved_sender PDA each;
	// approval is security-managed, so verify and fail fast before sending.
	if poolAddrs := gun.SignerPoolAddresses(); len(poolAddrs) > 0 {
		perSenderArgs := make(map[common.Address]any, len(poolAddrs))
		senders := make([][]byte, 0, len(poolAddrs))
		for _, addr := range poolAddrs {
			args, err := devenvutils.BuildV2ReceiverExecutorArgs(env.evmSelector, addr.Bytes(), receiverProgramID)
			require.NoError(t, err)
			perSenderArgs[addr] = args
			senders = append(senders, addr.Bytes())
		}
		gun.SetExecutorArgsForSenders(perSenderArgs)
		requireApprovedSenderPDAs(ctx, t, solChain.RPCClient(), receiverProgramID, env.evmSelector, senders...)
	} else {
		requireApprovedSenderPDAs(ctx, t, solChain.RPCClient(), receiverProgramID, env.evmSelector, evmSender)
	}

	runLoadProfile(ctx, t, env.impls, gun, cfg,
		withExecTimeout(60*time.Second),
		// EVMTXGun picks profiles at random per send so actual counts may differ slightly
		withMessageProfileMix(messageProfiles, testProfile.Messages),
	)
}

// requireApprovedSenderPDAs fails the test if any sender lacks an approved_sender PDA on the receiver.
func requireApprovedSenderPDAs(ctx context.Context, t *testing.T, client *rpc.Client, receiverProgram solana.PublicKey, sourceSelector uint64, senders ...[]byte) {
	t.Helper()
	var missing []string
	for _, sender := range senders {
		padded := make([]byte, solana.PublicKeyLength)
		copy(padded[solana.PublicKeyLength-len(sender):], sender)
		pda, err := state.FindApprovedSenderV2(sourceSelector, padded, receiverProgram)
		require.NoError(t, err)
		_, err = client.GetAccountInfoWithOpts(ctx, pda, &rpc.GetAccountInfoOpts{Commitment: rpc.CommitmentConfirmed})
		if errors.Is(err, rpc.ErrNotFound) {
			missing = append(missing, hexutil.Encode(sender))
			continue
		}
		require.NoError(t, err, "look up approved_sender PDA for %s", hexutil.Encode(sender))
	}
	if len(missing) > 0 {
		t.Fatalf("receiver %s has no approved_sender PDA on source selector %d for senders %v; have these addresses added via the approve-v2-test-receiver-sender pipeline",
			receiverProgram, sourceSelector, missing)
	}
}
