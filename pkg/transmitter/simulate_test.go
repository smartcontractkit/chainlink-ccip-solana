package transmitter

import (
	"context"
	"errors"
	"testing"

	"github.com/gagliardetto/solana-go"
	"github.com/gagliardetto/solana-go/rpc"
	"github.com/stretchr/testify/require"

	"github.com/smartcontractkit/chainlink-ccv/executor"
	"github.com/smartcontractkit/chainlink-common/pkg/logger"

	"github.com/smartcontractkit/chainlink-ccip-solana/contracts/utils/ccip"
)

func TestIsTerminalReceiverRevert(t *testing.T) {
	cases := []struct {
		name string
		logs []string
		want bool
	}{
		{
			name: "constraint seeds",
			logs: []string{
				"Program CbYiUaBi... invoke [2]",
				"Program log: AnchorError occurred. Error Code: ConstraintSeeds. Error Number: 2006. Error Message: A seeds constraint was violated.",
			},
			want: true,
		},
		{
			name: "account not initialized",
			logs: []string{"Program log: AnchorError occurred. Error Code: AccountNotInitialized. Error Number: 3012."},
			want: true,
		},
		{
			name: "other anchor code",
			logs: []string{"Program log: AnchorError occurred. Error Code: SomeRace. Error Number: 6000."},
			want: false,
		},
		{
			name: "cu exceeded",
			logs: []string{"Program log: exceeded CUs limit at instruction #1"},
			want: false,
		},
		{
			name: "no anchor error",
			logs: []string{"Program F2ZYgyh... invoke [2]", "Program F2ZYgyh... success"},
			want: false,
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			require.Equal(t, tc.want, isTerminalReceiverRevert(tc.logs))
		})
	}
}

type stubSimRPC struct {
	res *rpc.SimulateTransactionResponse
	err error
}

func (s *stubSimRPC) SimulateTransactionWithOpts(context.Context, *solana.Transaction, *rpc.SimulateTransactionOpts) (*rpc.SimulateTransactionResponse, error) {
	return s.res, s.err
}

var _ ccip.AccountResolutionRPC = (*stubSimRPC)(nil)

func newSimLogger() logger.SugaredLogger {
	return logger.Sugared(logger.Nop())
}

func TestSimulateExecutionTx_TerminalRevert(t *testing.T) {
	tr := &SolanaContractTransmitter{lggr: newSimLogger()}
	rpcClient := &stubSimRPC{res: &rpc.SimulateTransactionResponse{Value: &rpc.SimulateTransactionResult{
		Err:  map[string]any{"InstructionError": []any{1.0, map[string]any{"Custom": 3012.0}}},
		Logs: []string{"Program log: AnchorError occurred. Error Code: AccountNotInitialized. Error Number: 3012."},
	}}}
	err := tr.simulateExecutionTx(t.Context(), rpcClient, &solana.Transaction{}, "0xabc")
	require.ErrorIs(t, err, executor.ErrMessageRejectedByTransmitter)
}

func TestSimulateExecutionTx_FailOpen(t *testing.T) {
	tr := &SolanaContractTransmitter{lggr: newSimLogger()}

	rpcErr := &stubSimRPC{err: errors.New("rpc hung up")}
	require.NoError(t, tr.simulateExecutionTx(t.Context(), rpcErr, &solana.Transaction{}, "0xabc"))

	cuExceeded := &stubSimRPC{res: &rpc.SimulateTransactionResponse{Value: &rpc.SimulateTransactionResult{
		Err: "exceeded CUs limit at instruction #1",
	}}}
	require.NoError(t, tr.simulateExecutionTx(t.Context(), cuExceeded, &solana.Transaction{}, "0xabc"))

	passed := &stubSimRPC{res: &rpc.SimulateTransactionResponse{Value: &rpc.SimulateTransactionResult{}}}
	require.NoError(t, tr.simulateExecutionTx(t.Context(), passed, &solana.Transaction{}, "0xabc"))

	require.NoError(t, tr.simulateExecutionTx(t.Context(), &stubSimRPC{res: nil}, &solana.Transaction{}, "0xabc"))
}
