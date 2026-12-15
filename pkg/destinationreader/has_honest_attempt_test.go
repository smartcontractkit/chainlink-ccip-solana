package destinationreader

import (
	"context"
	"testing"

	"github.com/gagliardetto/solana-go"
	"github.com/stretchr/testify/require"

	"github.com/smartcontractkit/chainlink-ccv/protocol"

	"github.com/smartcontractkit/chainlink-ccip-solana/contracts/utils/ccip"
	"github.com/smartcontractkit/chainlink-ccip-solana/contracts/utils/common"
)

// Failed-attempt arm of HasHonestAttempt: classified from cached tx logs, no RPC.
// Only a receiver-caused failure is terminal.

// seedFailedAttempt caches a failed attempt; a zero failingProg means unattributed.
func seedFailedAttempt(t *testing.T, dr *DestinationReader, msg protocol.Message, ccvs []protocol.UnknownAddress, ccvData [][]byte, failingProg solana.PublicKey, extra ...protocol.ExecutionAttempt) {
	t.Helper()
	msgID, err := msg.MessageID()
	require.NoError(t, err)
	cache := make([]protocol.ExecutionAttempt, 0, 1+len(extra))
	cache = append(cache, newAttemptFor(t, msg, ccvs, ccvData))
	cache[0].Failed = true
	if !failingProg.IsZero() {
		cache[0].FailureData = failingProg.Bytes()
	}
	cache = append(cache, extra...)
	dr.executionAttemptPoller.failedAttemptCache.Add(msgID, cache)
}

func TestHasHonestAttempt_FailedAttemptClassification(t *testing.T) {
	t.Parallel()
	const destSel = protocol.ChainSelector(9837465928374658293)

	ccvA, err := protocol.NewUnknownAddressFromHex("0x" + hex32('a'))
	require.NoError(t, err)
	dataA := []byte("verifier-a-blob")

	receiver := solana.NewWallet().PublicKey()
	otherProgram := solana.NewWallet().PublicKey()

	tests := []struct {
		name    string
		failing solana.PublicKey
		mutate  func(*protocol.Message)
		want    bool
	}{
		{name: "receiver failure is terminal", failing: receiver, want: true},
		{name: "offramp failure stays retryable", failing: otherProgram, want: false},
		{name: "unattributed failure stays retryable", failing: solana.PublicKey{}, want: false},
		{
			name:    "no callback stays retryable",
			failing: receiver,
			mutate: func(msg *protocol.Message) {
				msg.Data = nil
				msg.DataLength = 0
			},
			want: false,
		},
		{
			name:    "callback gas without data is terminal",
			failing: receiver,
			mutate: func(msg *protocol.Message) {
				msg.Data = nil
				msg.DataLength = 0
				msg.CcipReceiveGasLimit = 1
			},
			want: true,
		},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			msg := buildTestMessage(t, destSel)
			msg.Receiver = receiver.Bytes()
			msg.ExecutionGasLimit = 200_000
			if tc.mutate != nil {
				tc.mutate(&msg)
			}

			rpcClient, calls := newSimClient(t)
			dr := newReaderWithRPC(t, rpcClient, true)
			seedFailedAttempt(t, dr, msg, []protocol.UnknownAddress{ccvA}, [][]byte{dataA}, tc.failing)

			got, hErr := dr.HasHonestAttempt(context.Background(), msg, []protocol.VerifierResult{{VerifierDestAddress: ccvA, CCVData: dataA}},
				protocol.CCVAddressInfo{RequiredCCVs: []protocol.UnknownAddress{ccvA}})
			require.NoError(t, hErr)
			require.Equal(t, tc.want, got.Honest)
			require.Equal(t, tc.want, got.HonestAttemptFailed)
			require.Equal(t, !tc.want, got.NotHonestAttemptExists)
			require.Zero(t, calls.Load(), "classification must not touch the RPC")
		})
	}
}

// A message without a receiver program (token transfer) can never classify as terminal.
func TestHasHonestAttempt_NoReceiverNotTerminal(t *testing.T) {
	t.Parallel()
	const destSel = protocol.ChainSelector(9837465928374658293)

	ccvA, err := protocol.NewUnknownAddressFromHex("0x" + hex32('a'))
	require.NoError(t, err)
	msg := buildTestMessage(t, destSel) // Receiver is 32 zero bytes
	msg.ExecutionGasLimit = 200_000

	rpcClient, _ := newSimClient(t)
	dr := newReaderWithRPC(t, rpcClient, true)
	seedFailedAttempt(t, dr, msg, []protocol.UnknownAddress{ccvA}, [][]byte{[]byte("verifier-a-blob")}, solana.NewWallet().PublicKey())

	got, hErr := dr.HasHonestAttempt(context.Background(), msg, []protocol.VerifierResult{{VerifierDestAddress: ccvA, CCVData: []byte("verifier-a-blob")}},
		protocol.CCVAddressInfo{RequiredCCVs: []protocol.UnknownAddress{ccvA}})
	require.NoError(t, hErr)
	require.False(t, got.Honest)
	require.True(t, got.NotHonestAttemptExists)
}

// One receiver-caused attempt among several failed attempts is terminal evidence.
func TestHasHonestAttempt_MultipleFailedAttemptsOneReceiverFailureIsTerminal(t *testing.T) {
	t.Parallel()
	const destSel = protocol.ChainSelector(9837465928374658293)

	ccvA, err := protocol.NewUnknownAddressFromHex("0x" + hex32('a'))
	require.NoError(t, err)
	dataA := []byte("verifier-a-blob")
	msg := buildTestMessage(t, destSel)
	msg.Receiver = solana.NewWallet().PublicKey().Bytes()
	msg.ExecutionGasLimit = 200_000

	rpcClient, _ := newSimClient(t)
	dr := newReaderWithRPC(t, rpcClient, true)
	seedFailedAttempt(t, dr, msg, []protocol.UnknownAddress{ccvA}, [][]byte{dataA}, testOfframpProgramID,
		func() protocol.ExecutionAttempt {
			atReceiver := newAttemptFor(t, msg, []protocol.UnknownAddress{ccvA}, [][]byte{dataA})
			atReceiver.Failed = true
			atReceiver.FailureData = solana.PublicKeyFromBytes(msg.Receiver).Bytes()
			return atReceiver
		}())

	got, hErr := dr.HasHonestAttempt(context.Background(), msg, []protocol.VerifierResult{{VerifierDestAddress: ccvA, CCVData: dataA}},
		protocol.CCVAddressInfo{RequiredCCVs: []protocol.UnknownAddress{ccvA}})
	require.NoError(t, hErr)
	require.True(t, got.Honest)
	require.True(t, got.HonestAttemptFailed)
}

// A committed successful transaction stays terminal evidence without touching the RPC.
func TestHasHonestAttempt_SuccessfulAttemptNeedsNoRPC(t *testing.T) {
	t.Parallel()
	const destSel = protocol.ChainSelector(9837465928374658293)

	ccvA, err := protocol.NewUnknownAddressFromHex("0x" + hex32('a'))
	require.NoError(t, err)
	dataA := []byte("verifier-a-blob")
	msg := buildTestMessage(t, destSel)
	msg.ExecutionGasLimit = 200_000

	rpcClient, calls := newSimClient(t)
	dr := newReaderWithRPC(t, rpcClient, true)

	msgID, err := msg.MessageID()
	require.NoError(t, err)
	dr.executionAttemptPoller.attemptCache.Add(msgID, []protocol.ExecutionAttempt{newAttemptFor(t, msg, []protocol.UnknownAddress{ccvA}, [][]byte{dataA})})

	got, hErr := dr.HasHonestAttempt(context.Background(), msg, []protocol.VerifierResult{{VerifierDestAddress: ccvA, CCVData: dataA}},
		protocol.CCVAddressInfo{RequiredCCVs: []protocol.UnknownAddress{ccvA}})
	require.NoError(t, hErr)
	require.True(t, got.Honest)
	require.Zero(t, calls.Load())
}

// TestBuildExecutionInputsV2 covers the shared input assembly guards directly.
func TestBuildExecutionInputsV2(t *testing.T) {
	t.Parallel()
	t.Run("invalid_ccv_address_length", func(t *testing.T) {
		t.Parallel()
		_, err := ccip.BuildExecutionInputsV2([]byte("msg"), []protocol.UnknownAddress{{0x01}}, [][]byte{[]byte("x")})
		require.ErrorContains(t, err, "invalid CCV address length")
	})
	t.Run("ccv_and_verifier_result_count_mismatch", func(t *testing.T) {
		t.Parallel()
		addr := solana.PublicKey(common.MakeRandom32ByteArray())
		_, err := ccip.BuildExecutionInputsV2([]byte("msg"), []protocol.UnknownAddress{protocol.UnknownAddress(addr.Bytes())}, nil)
		require.ErrorContains(t, err, "1 CCVs but 0 verifier results")
	})
	t.Run("addresses_and_blobs_are_positionally_aligned", func(t *testing.T) {
		t.Parallel()
		addr := solana.PublicKey(common.MakeRandom32ByteArray())
		blob := []byte("blob")
		inputs, err := ccip.BuildExecutionInputsV2([]byte("msg"), []protocol.UnknownAddress{protocol.UnknownAddress(addr.Bytes())}, [][]byte{blob})
		require.NoError(t, err)
		require.Equal(t, addr, inputs.Ccvs[0])
		require.Equal(t, blob, inputs.VerifierResults[0])
	})
}
