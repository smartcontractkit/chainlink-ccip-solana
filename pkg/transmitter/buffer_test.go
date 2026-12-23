package transmitter

import (
	"context"
	"errors"
	"math"
	"testing"
	"time"

	"github.com/gagliardetto/solana-go"
	"github.com/gagliardetto/solana-go/rpc"
	"github.com/stretchr/testify/mock"
	"github.com/stretchr/testify/require"

	"github.com/smartcontractkit/chainlink-ccv/executor"
	"github.com/smartcontractkit/chainlink-common/pkg/config"
	"github.com/smartcontractkit/chainlink-common/pkg/logger"
	commontypes "github.com/smartcontractkit/chainlink-common/pkg/types"
	txmmocks "github.com/smartcontractkit/chainlink-solana/pkg/solana/txm/mocks"
	txmutils "github.com/smartcontractkit/chainlink-solana/pkg/solana/txm/utils"

	"github.com/smartcontractkit/chainlink-ccip-solana/contracts/gobindings/v2/latest/ccip_offramp"
	"github.com/smartcontractkit/chainlink-ccip-solana/contracts/utils/ccip"
	solcommon "github.com/smartcontractkit/chainlink-ccip-solana/contracts/utils/common"
	"github.com/smartcontractkit/chainlink-ccip-solana/contracts/utils/state"
)

func TestExtractChunks(t *testing.T) {
	t.Parallel()

	emptyTxSize := 200
	chunkSize := solcommon.MaxSolanaTxSize - emptyTxSize - 1

	t.Run("exact multiple", func(t *testing.T) {
		t.Parallel()
		raw := make([]byte, chunkSize*3)
		chunks, err := splitAndBuildReportChunks(raw, emptyTxSize)
		require.NoError(t, err)
		require.Len(t, chunks, 3)
		for _, c := range chunks {
			require.Len(t, c, chunkSize)
		}
	})

	t.Run("remainder chunk", func(t *testing.T) {
		t.Parallel()
		raw := make([]byte, chunkSize*2+50)
		chunks, err := splitAndBuildReportChunks(raw, emptyTxSize)
		require.NoError(t, err)
		require.Len(t, chunks, 3)
		require.Len(t, chunks[0], chunkSize)
		require.Len(t, chunks[1], chunkSize)
		require.Len(t, chunks[2], 50)
	})

	t.Run("rejects empty tx overhead", func(t *testing.T) {
		t.Parallel()
		_, err := splitAndBuildReportChunks([]byte{1}, solcommon.MaxSolanaTxSize)
		require.Error(t, err)
	})
}

func TestExtractChunks_MaxChunks(t *testing.T) {
	t.Parallel()
	emptyTxSize := 200
	chunkSize := solcommon.MaxSolanaTxSize - emptyTxSize - 1
	raw := make([]byte, chunkSize*maxNumChunks+1)
	chunks, err := splitAndBuildReportChunks(raw, emptyTxSize)
	require.NoError(t, err)
	require.Greater(t, len(chunks), maxNumChunks)
}

func TestFindExecutionInputsBufferPDA(t *testing.T) {
	t.Parallel()
	var bufferID [32]byte
	copy(bufferID[:], []byte("test-buffer-id-fixed-32-bytes!!"))
	authority := solana.NewWallet().PublicKey()

	pda, _, err := state.FindExecutionInputsBufferPDA(bufferID, authority, ccip_offramp.ProgramID)
	require.NoError(t, err)

	expected, _, err := solana.FindProgramAddress(
		[][]byte{[]byte("execution_inputs_buffer"), bufferID[:], authority.Bytes()},
		ccip_offramp.ProgramID,
	)
	require.NoError(t, err)
	require.Equal(t, expected, pda)
}

func TestCalculateTxSize_NilTx(t *testing.T) {
	t.Parallel()
	_, err := calculateTxSizeInBytes(nil)
	require.Error(t, err)
}

func TestCalculateTxSize_SimpleTx(t *testing.T) {
	t.Parallel()
	authority := solana.NewWallet().PublicKey()
	ix := solana.NewInstruction(
		solana.SystemProgramID,
		solana.AccountMetaSlice{
			solana.Meta(authority).WRITE().SIGNER(),
			solana.Meta(solana.MustPublicKeyFromBase58("11111111111111111111111111111111")),
		},
		[]byte{2, 0, 0, 0, 0, 0, 0, 0, 0},
	)
	tx, err := solana.NewTransaction(
		[]solana.Instruction{ix},
		solana.Hash{},
		solana.TransactionPayer(authority),
	)
	require.NoError(t, err)

	size, err := calculateTxSizeInBytes(tx)
	require.NoError(t, err)
	require.Positive(t, size)
	require.LessOrEqual(t, size, solcommon.MaxSolanaTxSize)
}

// blockhashRPC returns a new (blockhash, lastValid) pair on each call and fails on call failOn (0 = never).
type blockhashRPC struct {
	RPCClient
	calls  byte
	failOn byte
}

func (f *blockhashRPC) GetLatestBlockhash(context.Context) (*rpc.GetLatestBlockhashResult, error) {
	f.calls++
	if f.calls == f.failOn {
		return nil, errors.New("rpc down")
	}
	return &rpc.GetLatestBlockhashResult{Value: &rpc.LatestBlockhashResult{
		Blockhash:            solana.Hash{f.calls},
		LastValidBlockHeight: 100 + uint64(f.calls),
	}}, nil
}

type changingPrice uint64

func (p *changingPrice) BaseComputeUnitPrice() uint64 {
	*p += 10_000
	return uint64(*p)
}

func TestWriteChunks_NewBlockhashPerChunk(t *testing.T) {
	t.Parallel()
	chunks := [][]byte{{1}, {2}, {3}}

	type enqueued struct {
		blockhash solana.Hash
		lastValid uint64
		price     uint64
	}
	run := func(t *testing.T, failOn byte) ([]enqueued, error) {
		fakeRPC := &blockhashRPC{failOn: failOn}
		txm := txmmocks.NewTxManager(t)
		var got []enqueued
		txm.EXPECT().Enqueue(mock.Anything, mock.Anything, mock.Anything, mock.Anything, mock.Anything, mock.Anything, mock.Anything).
			RunAndReturn(func(_ context.Context, _ string, tx *solana.Transaction, _ *string, lastValid uint64, opts ...txmutils.SetTxConfig) error {
				var cfg txmutils.TxConfig
				for _, opt := range opts {
					opt(&cfg)
				}
				got = append(got, enqueued{tx.Message.RecentBlockhash, lastValid, cfg.BaseComputeUnitPrice})
				return nil
			})
		txm.EXPECT().GetTransactionStatus(mock.Anything, mock.Anything).Return(commontypes.Finalized, nil).Maybe()

		tr := &SolanaContractTransmitter{
			lggr:         logger.Sugared(logger.Nop()),
			rpcClient:    fakeRPC,
			txm:          txm,
			feeEstimator: new(changingPrice),
			cfg:          Config{BufferedConfig: BufferedConfig{TxStatusPollInterval: *config.MustNewDuration(time.Millisecond)}},
		}
		b := &bufferedExecution{t: tr}
		return got, b.writeChunks(t.Context(), []byte{1, 2, 3}, chunks)
	}

	t.Run("each chunk gets its own blockhash", func(t *testing.T) {
		t.Parallel()
		got, err := run(t, 0)
		require.NoError(t, err)
		require.Equal(t, []enqueued{
			{solana.Hash{1}, 101, 10_000},
			{solana.Hash{2}, 102, 20_000},
			{solana.Hash{3}, 103, 30_000},
		}, got)
	})

	t.Run("refresh failure on a later chunk stops enqueueing", func(t *testing.T) {
		t.Parallel()
		got, err := run(t, 2)
		require.ErrorContains(t, err, "refresh blockhash for chunk 1")
		require.Equal(t, []enqueued{{solana.Hash{1}, 101, 10_000}}, got)
	})
}

func TestPrepareChunksLimit(t *testing.T) {
	t.Parallel()
	b := &bufferedExecution{t: &SolanaContractTransmitter{lggr: logger.Sugared(logger.Nop())}}
	overhead, err := getBaseBufferTxSize(b.t.offrampProgramID, b.bufferID, b.bufferPDA, b.configPDA, b.authority, b.eventAuthorityPDA)
	require.NoError(t, err)
	payload := make([]byte, (solcommon.MaxSolanaTxSize-overhead-1)*maxNumChunks)
	chunks, err := b.prepareChunks(payload)
	require.NoError(t, err)
	require.Len(t, chunks, maxNumChunks)
	_, err = b.prepareChunks(append(payload, 0))
	require.ErrorIs(t, err, executor.ErrMessageRejectedByTransmitter)
}

func TestBufferIxsTargetTransmitterOfframp(t *testing.T) {
	t.Parallel()
	programID := solana.NewWallet().PublicKey()
	var bufferID [32]byte

	bufferIx, err := buildBufferIx(bufferID, 3, []byte{1, 2, 3}, 0, 1, programID, programID, programID, programID, programID)
	require.NoError(t, err)
	closeIx, err := buildCloseBufferIx(bufferID, programID, programID, programID, programID, programID)
	require.NoError(t, err)

	require.Equal(t, programID, bufferIx.ProgramID())
	require.Equal(t, programID, closeIx.ProgramID())
}

func TestExecuteAndWaitOversized(t *testing.T) {
	t.Parallel()
	b := &bufferedExecution{t: &SolanaContractTransmitter{lggr: logger.Sugared(logger.Nop())}}
	ix := solana.NewInstruction(ccip_offramp.ProgramID, solana.AccountMetaSlice{solana.Meta(solana.NewWallet().PublicKey()).SIGNER()}, make([]byte, solcommon.MaxSolanaTxSize))
	err := b.executeAndWait(t.Context(), ccip.ResolveAccountsResult{Ix: ix}, nil)
	require.ErrorIs(t, err, executor.ErrMessageRejectedByTransmitter)
}

// TestExecuteAndWaitFailedTx pins that a program error is sent and comes back as a retryable error.
func TestExecuteAndWaitFailedTx(t *testing.T) {
	t.Parallel()
	txm := txmmocks.NewTxManager(t)
	txm.EXPECT().Enqueue(mock.Anything, mock.Anything, mock.Anything, mock.Anything, mock.Anything, mock.Anything, mock.Anything).Return(nil)
	txm.EXPECT().GetTransactionStatus(mock.Anything, mock.Anything).Return(commontypes.Fatal, nil)
	b := &bufferedExecution{
		t: &SolanaContractTransmitter{
			lggr:         logger.Sugared(logger.Nop()),
			txm:          txm,
			feeEstimator: testPrice(50_000),
			cfg:          Config{BufferedConfig: BufferedConfig{TxStatusPollInterval: *config.MustNewDuration(time.Millisecond)}},
		},
		authority:    solana.NewWallet().PublicKey(),
		computeUnits: 300_000,
	}
	ix := solana.NewInstruction(ccip_offramp.ProgramID, solana.AccountMetaSlice{solana.Meta(b.authority).SIGNER()}, []byte{1})

	err := b.executeAndWait(t.Context(), ccip.ResolveAccountsResult{Ix: ix}, nil)
	require.ErrorContains(t, err, "failed with status")
	require.NotErrorIs(t, err, executor.ErrMessageRejectedByTransmitter)
	require.Len(t, b.inFlightTxs, 1, "the failed exec tx must stay tracked for cleanup")
}

// chainRPC is a fake chain whose block height goes up by one on each read.
type chainRPC struct {
	RPCClient
	height uint64
}

func (f *chainRPC) GetLatestBlockHeight(context.Context) (uint64, error) {
	f.height++
	return f.height, nil
}

func (f *chainRPC) GetLatestBlockhash(context.Context) (*rpc.GetLatestBlockhashResult, error) {
	return &rpc.GetLatestBlockhashResult{Value: &rpc.LatestBlockhashResult{LastValidBlockHeight: f.height + 5}}, nil
}

func newChainTransmitter(fake RPCClient, txm *txmmocks.TxManager) *SolanaContractTransmitter {
	return &SolanaContractTransmitter{
		lggr:         logger.Sugared(logger.Nop()),
		rpcClient:    fake,
		txm:          txm,
		feeEstimator: testPrice(50_000),
		cfg: Config{BufferedConfig: BufferedConfig{
			TxStatusPollInterval: *config.MustNewDuration(time.Millisecond),
			BufferedFlowTimeout:  *config.MustNewDuration(time.Minute),
		}},
	}
}

func TestWaitUntilNoTxCanLand(t *testing.T) {
	t.Parallel()
	const lastValid = 10
	wait := func(ctx context.Context, fake *chainRPC, txm *txmmocks.TxManager) []inFlightTx {
		b := &bufferedExecution{t: newChainTransmitter(fake, txm), inFlightTxs: []inFlightTx{{id: "a", lastValid: lastValid}}}
		b.waitUntilNoTxCanLand(ctx, "test")
		return b.inFlightTxs
	}

	t.Run("finalized returns at once", func(t *testing.T) {
		t.Parallel()
		txm := txmmocks.NewTxManager(t)
		txm.EXPECT().GetTransactionStatus(mock.Anything, "a").Return(commontypes.Finalized, nil).Once()
		fake := &chainRPC{}
		require.Empty(t, wait(t.Context(), fake, txm))
		require.Equal(t, uint64(1), fake.height, "done on the first poll")
	})

	type result struct {
		status commontypes.TransactionStatus
		err    error
	}
	for name, status := range map[string]result{
		"failed":       {commontypes.Failed, nil},
		"fatal":        {commontypes.Fatal, nil},
		"unknown":      {commontypes.Unknown, nil},
		"status error": {commontypes.Unknown, errors.New("not found")},
	} {
		t.Run(name+" waits past the last valid height", func(t *testing.T) {
			t.Parallel()
			txm := txmmocks.NewTxManager(t)
			txm.EXPECT().GetTransactionStatus(mock.Anything, "a").Return(status.status, status.err)
			fake := &chainRPC{}
			require.Empty(t, wait(t.Context(), fake, txm))
			require.Equal(t, uint64(lastValid+1), fake.height)
		})
	}

	for name, status := range map[string]commontypes.TransactionStatus{
		"pending":     commontypes.Pending,
		"unconfirmed": commontypes.Unconfirmed,
	} {
		t.Run(name+" is kept past the last valid height", func(t *testing.T) {
			t.Parallel()
			txm := txmmocks.NewTxManager(t)
			txm.EXPECT().GetTransactionStatus(mock.Anything, "a").Return(status, nil)
			ctx, cancel := context.WithTimeout(t.Context(), 20*time.Millisecond)
			defer cancel()
			fake := &chainRPC{}
			b := &bufferedExecution{t: newChainTransmitter(fake, txm), inFlightTxs: []inFlightTx{{id: "a", lastValid: lastValid}}}
			b.waitUntilNoTxCanLand(ctx, "test")
			require.Len(t, b.inFlightTxs, 1)
			require.Greater(t, fake.height, uint64(lastValid))
		})
	}

	t.Run("deadline keeps the tx", func(t *testing.T) {
		t.Parallel()
		txm := txmmocks.NewTxManager(t)
		txm.EXPECT().GetTransactionStatus(mock.Anything, "a").Return(commontypes.Pending, nil)
		ctx, cancel := context.WithTimeout(t.Context(), 20*time.Millisecond)
		defer cancel()
		b := &bufferedExecution{t: newChainTransmitter(&chainRPC{}, txm), inFlightTxs: []inFlightTx{{id: "a", lastValid: math.MaxUint64}}}
		b.waitUntilNoTxCanLand(ctx, "test")
		require.Len(t, b.inFlightTxs, 1)
	})
}

func TestEnqueueDisablesFeeBump(t *testing.T) {
	t.Parallel()
	txm := txmmocks.NewTxManager(t)
	got := txmutils.TxConfig{FeeBumpPeriod: time.Second, ComputeUnitPriceMax: 1000}
	txm.EXPECT().Enqueue(mock.Anything, mock.Anything, mock.Anything, mock.Anything, mock.Anything, mock.Anything, mock.Anything).
		RunAndReturn(func(_ context.Context, _ string, _ *solana.Transaction, _ *string, _ uint64, opts ...txmutils.SetTxConfig) error {
			for _, opt := range opts {
				opt(&got)
			}
			return nil
		})
	b := &bufferedExecution{t: newChainTransmitter(&chainRPC{}, txm)}
	require.NoError(t, b.enqueue(t.Context(), nil, "a"))
	require.Zero(t, got.FeeBumpPeriod)
	require.Equal(t, uint64(50_000), got.BaseComputeUnitPrice)
	require.Equal(t, got.BaseComputeUnitPrice, got.ComputeUnitPriceMax)
	require.Len(t, b.inFlightTxs, 1)
}

// TestCleanupOrder checks that the close is enqueued only after every write can no longer land,
// and that cleanup returns only after the close can no longer land.
func TestCleanupOrder(t *testing.T) {
	t.Parallel()
	fake := &chainRPC{}
	txm := txmmocks.NewTxManager(t)
	// The txm dropped both writes (for example on its confirm timeout), and later the close.
	txm.EXPECT().GetTransactionStatus(mock.Anything, mock.Anything).Return(commontypes.Failed, nil)
	var closeHeight, closeLastValid uint64
	txm.EXPECT().Enqueue(mock.Anything, mock.Anything, mock.Anything, mock.Anything, mock.Anything, mock.Anything, mock.Anything).
		RunAndReturn(func(_ context.Context, _ string, _ *solana.Transaction, _ *string, lastValid uint64, _ ...txmutils.SetTxConfig) error {
			closeHeight, closeLastValid = fake.height, lastValid
			return nil
		}).Once()

	b := &bufferedExecution{
		t:           newChainTransmitter(fake, txm),
		authority:   solana.NewWallet().PublicKey(),
		inFlightTxs: []inFlightTx{{id: "w0", lastValid: 10}, {id: "w1", lastValid: 20}},
	}
	b.fail(t.Context(), "write chunks", errors.New("dropped"))

	require.Equal(t, uint64(20+1), closeHeight, "the close went out before the last write could no longer land")
	require.Greater(t, fake.height, closeLastValid, "cleanup returned while the close could still land")
	require.Empty(t, b.inFlightTxs)
}

// bufferAccount encodes a Buffer account: Anchor discriminator followed by the borsh body.
func bufferAccount(t *testing.T, bitmap uint64, numChunks uint8) []byte {
	t.Helper()
	body, err := ccip_offramp.Buffer{ChunkBitmap: bitmap, NumChunks: numChunks}.Marshal()
	require.NoError(t, err)
	return append(ccip_offramp.Account_Buffer[:], body...)
}

// writeChunksRPC answers get-account-info from a fixed set; a missing address yields nil Value,
// like a closed account. GetLatestBlockhash delegates to disambiguate blockhashRPC vs RPCClient.
type writeChunksRPC struct {
	RPCClient
	*blockhashRPC
	accounts map[solana.PublicKey]*rpc.GetAccountInfoResult
}

func (f *writeChunksRPC) GetLatestBlockhash(ctx context.Context) (*rpc.GetLatestBlockhashResult, error) {
	return f.blockhashRPC.GetLatestBlockhash(ctx)
}

func (f *writeChunksRPC) GetAccountInfoWithOpts(_ context.Context, addr solana.PublicKey, _ *rpc.GetAccountInfoOpts) (*rpc.GetAccountInfoResult, error) {
	if acc, ok := f.accounts[addr]; ok {
		return acc, nil
	}
	return &rpc.GetAccountInfoResult{}, nil
}

// MaxUint64: past every blockhash this fake hands out, so the post-recovery drain finishes at once.
func (f *writeChunksRPC) GetLatestBlockHeight(context.Context) (uint64, error) {
	return math.MaxUint64, nil
}

func TestWriteChunks_ProceedsOnCompleteBuffer(t *testing.T) {
	t.Parallel()

	// All writes report Failed, as when a duplicate chunk write fails 9016 on-chain.
	run := func(t *testing.T, data []byte) error {
		t.Helper()
		pda := solana.NewWallet().PublicKey()
		fake := &writeChunksRPC{
			blockhashRPC: &blockhashRPC{},
			accounts:     map[solana.PublicKey]*rpc.GetAccountInfoResult{pda: {Value: &rpc.Account{Data: rpc.DataBytesOrJSONFromBytes(data)}}},
		}
		txm := txmmocks.NewTxManager(t)
		txm.EXPECT().Enqueue(mock.Anything, mock.Anything, mock.Anything, mock.Anything, mock.Anything, mock.Anything, mock.Anything).Return(nil)
		txm.EXPECT().GetTransactionStatus(mock.Anything, mock.Anything).Return(commontypes.Failed, nil)
		b := &bufferedExecution{
			t:         newChainTransmitter(fake, txm),
			bufferPDA: pda,
		}
		return b.writeChunks(t.Context(), []byte{1, 2}, [][]byte{{1}, {2}})
	}

	t.Run("complete buffer proceeds to execution", func(t *testing.T) {
		t.Parallel()
		require.NoError(t, run(t, bufferAccount(t, 0b11, 2)))
	})

	t.Run("incomplete buffer still fails", func(t *testing.T) {
		t.Parallel()
		err := run(t, bufferAccount(t, 0b01, 2))
		require.ErrorContains(t, err, "wait for finalized buffer tx")
	})
}

// drainRPC fakes the chain for the recovered-failure drain: every blockhash carries the same
// lastValid, each height poll advances the chain by one block, and the buffer reads complete.
type drainRPC struct {
	RPCClient
	lastValid uint64
	height    uint64
	account   *rpc.GetAccountInfoResult
}

func (f *drainRPC) GetLatestBlockhash(context.Context) (*rpc.GetLatestBlockhashResult, error) {
	return &rpc.GetLatestBlockhashResult{Value: &rpc.LatestBlockhashResult{
		Blockhash:            solana.Hash{1},
		LastValidBlockHeight: f.lastValid,
	}}, nil
}

func (f *drainRPC) GetLatestBlockHeight(context.Context) (uint64, error) {
	f.height++
	return f.height, nil
}

func (f *drainRPC) GetAccountInfoWithOpts(context.Context, solana.PublicKey, *rpc.GetAccountInfoOpts) (*rpc.GetAccountInfoResult, error) {
	return f.account, nil
}

// TestWriteChunks_DrainsRecoveredFailures pins that a recovered failure still waits for the
// failed writes to become unlandable: a write landing after execution would recreate the
// buffer PDA that execute_v2 closes.
func TestWriteChunks_DrainsRecoveredFailures(t *testing.T) {
	t.Parallel()

	type runResult struct {
		fake *drainRPC
		exec *bufferedExecution
	}
	run := func(t *testing.T, ctx context.Context, lastValid uint64) (runResult, error) {
		pda := solana.NewWallet().PublicKey()
		fake := &drainRPC{
			lastValid: lastValid,
			account:   &rpc.GetAccountInfoResult{Value: &rpc.Account{Data: rpc.DataBytesOrJSONFromBytes(bufferAccount(t, 0b11, 2))}},
		}
		txm := txmmocks.NewTxManager(t)
		txm.EXPECT().Enqueue(mock.Anything, mock.Anything, mock.Anything, mock.Anything, mock.Anything, mock.Anything, mock.Anything).Return(nil)
		txm.EXPECT().GetTransactionStatus(mock.Anything, mock.Anything).Return(commontypes.Failed, nil)
		b := &bufferedExecution{
			t:         newChainTransmitter(fake, txm),
			bufferPDA: pda,
		}
		return runResult{fake: fake, exec: b}, b.writeChunks(ctx, []byte{1, 2}, [][]byte{{1}, {2}})
	}

	t.Run("waits until the failed writes can no longer land", func(t *testing.T) {
		t.Parallel()
		const lastValid = 3
		res, err := run(t, t.Context(), lastValid)
		require.NoError(t, err)
		require.Equal(t, uint64(lastValid+1), res.fake.height, "returned while a failed write could still land")
	})

	t.Run("flow timeout fails the run while failed writes can still land", func(t *testing.T) {
		t.Parallel()
		ctx, cancel := context.WithTimeout(t.Context(), 20*time.Millisecond)
		defer cancel()
		res, err := run(t, ctx, math.MaxUint64)
		require.ErrorContains(t, err, "can still land")
		require.Len(t, res.exec.inFlightTxs, 2)
		require.Positive(t, res.fake.height)
	})
}
