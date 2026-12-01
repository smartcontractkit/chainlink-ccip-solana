package transmitter

import (
	"context"
	"fmt"
	"strings"

	"github.com/gagliardetto/solana-go"
	"github.com/gagliardetto/solana-go/rpc"

	"github.com/smartcontractkit/chainlink-ccip-solana/contracts/utils/ccip"
	solcommon "github.com/smartcontractkit/chainlink-ccip-solana/contracts/utils/common"
	"github.com/smartcontractkit/chainlink-ccv/executor"
)

// Input-deterministic Anchor errors; everything else stays retryable.
var terminalReceiverErrors = []string{
	"Error Code: " + solcommon.ConstraintSeeds_AnchorError.String(),
	"Error Code: " + solcommon.AccountNotInitialized_AnchorError.String(),
}

func isTerminalReceiverRevert(logs []string) bool {
	joined := strings.Join(logs, " ")
	for _, code := range terminalReceiverErrors {
		if strings.Contains(joined, code) {
			return true
		}
	}
	return false
}

// A deterministic receiver revert aborts submission; anything else fails open.
func (t *SolanaContractTransmitter) simulateExecutionTx(ctx context.Context, rpcClient ccip.AccountResolutionRPC, tx *solana.Transaction, msgID string) error {
	res, err := rpcClient.SimulateTransactionWithOpts(ctx, tx, &rpc.SimulateTransactionOpts{
		ReplaceRecentBlockhash: true,
		SigVerify:              false,
		Commitment:             rpc.CommitmentFinalized,
	})
	if err != nil {
		t.lggr.Warnw("execute_v2 simulation could not run, proceeding with submission",
			"messageID", msgID, "err", err)
		return nil
	}
	if res == nil || res.Value == nil || res.Value.Err == nil {
		return nil
	}
	if isTerminalReceiverRevert(res.Value.Logs) {
		return fmt.Errorf("execute_v2 simulation reverted deterministically, message %s: %v, logs: %q: %w",
			msgID, res.Value.Err, res.Value.Logs, executor.ErrMessageRejectedByTransmitter)
	}
	t.lggr.Warnw("execute_v2 simulation reverted without a terminal code, proceeding with submission",
		"messageID", msgID, "err", res.Value.Err, "logs", res.Value.Logs)
	return nil
}
